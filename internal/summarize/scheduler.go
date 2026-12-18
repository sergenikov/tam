package summarize

import (
	"context"
	"sort"
	"time"
)

// SchedConfig holds the scheduling thresholds (§5.4).
type SchedConfig struct {
	Quiet       time.Duration // activity settled after this much quiet (debounce)
	MinInterval time.Duration // re-summarize settled sessions at most this often without new items
	MaxWait     time.Duration // force a refresh this long after the last summary
	FirstQuiet  time.Duration // first summary after this much quiet
	NewItems    int           // items that count as "enough new activity"
	BackoffMin  time.Duration
	BackoffMax  time.Duration
	Concurrency int
}

// DefaultSchedConfig returns the spec defaults.
func DefaultSchedConfig() SchedConfig {
	return SchedConfig{
		Quiet:       20 * time.Second,
		MinInterval: 90 * time.Second,
		MaxWait:     120 * time.Second,
		FirstQuiet:  5 * time.Second,
		NewItems:    3,
		BackoffMin:  30 * time.Second,
		BackoffMax:  10 * time.Minute,
		Concurrency: 1,
	}
}

// Job is one summary to run.
type Job struct {
	Key   string
	Input Input
	Hash  string
}

type entry struct {
	key        string
	input      Input
	hash       string
	status     string
	lastChange time.Time // when the input last changed
	newItems   int       // items since the last summary

	summarizedHash string    // hash of the last successful or no-summary run
	lastAt         time.Time // when that run finished
	hasSummary     bool

	statusTrigger bool // status just changed to waiting/idle
	force         bool

	failures  int
	nextRetry time.Time
	lastErr   error

	running  bool
	dueSince time.Time
	visible  bool
}

// Scheduler decides when each session is summarized. It is not safe for
// concurrent use; the state store goroutine owns it.
type Scheduler struct {
	cfg     SchedConfig
	entries map[string]*entry
	running int
}

// NewScheduler returns a scheduler with cfg (zero fields take defaults).
func NewScheduler(cfg SchedConfig) *Scheduler {
	d := DefaultSchedConfig()
	if cfg.Quiet <= 0 {
		cfg.Quiet = d.Quiet
	}
	if cfg.MinInterval <= 0 {
		cfg.MinInterval = d.MinInterval
	}
	if cfg.MaxWait <= 0 {
		cfg.MaxWait = d.MaxWait
	}
	if cfg.MaxWait < cfg.MinInterval {
		cfg.MaxWait = cfg.MinInterval
	}
	if cfg.FirstQuiet <= 0 {
		cfg.FirstQuiet = d.FirstQuiet
	}
	if cfg.NewItems <= 0 {
		cfg.NewItems = d.NewItems
	}
	if cfg.BackoffMin <= 0 {
		cfg.BackoffMin = d.BackoffMin
	}
	if cfg.BackoffMax <= 0 {
		cfg.BackoffMax = d.BackoffMax
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = d.Concurrency
	}
	return &Scheduler{cfg: cfg, entries: map[string]*entry{}}
}

func (s *Scheduler) get(key string) *entry {
	e := s.entries[key]
	if e == nil {
		e = &entry{key: key}
		s.entries[key] = e
	}
	return e
}

// Seed records a cached summary (from disk) so unchanged input isn't re-sent.
func (s *Scheduler) Seed(key, hash string, at time.Time) {
	e := s.get(key)
	e.summarizedHash, e.lastAt, e.hasSummary = hash, at, true
}

// Observe records the current input for key. newItems is the number of
// activity items added since the previous Observe.
func (s *Scheduler) Observe(key string, in Input, now time.Time, newItems int) {
	e := s.get(key)
	h := in.Hash()
	if e.status != "" && in.Status != e.status && (in.Status == "waiting" || in.Status == "idle") {
		e.statusTrigger = true
	}
	e.status = in.Status
	e.newItems += newItems
	if h != e.hash {
		e.hash = h
		e.input = in
		e.lastChange = now
		if e.failures > 0 && h != e.summarizedHash {
			// New input: retry sooner than a long backoff would allow.
			if e.nextRetry.Sub(now) > s.cfg.BackoffMin {
				e.nextRetry = now.Add(s.cfg.BackoffMin)
			}
		}
	}
}

// SetVisible marks which keys are on screen (prioritized).
func (s *Scheduler) SetVisible(keys map[string]bool) {
	for k, e := range s.entries {
		e.visible = keys[k]
	}
}

// Force queues key now (the `r` key), bypassing dedupe and backoff.
func (s *Scheduler) Force(key string) {
	if e, ok := s.entries[key]; ok {
		e.force = true
		e.nextRetry = time.Time{}
	}
}

// Remove forgets key.
func (s *Scheduler) Remove(key string) {
	if e, ok := s.entries[key]; ok {
		if e.running {
			s.running--
		}
		delete(s.entries, key)
	}
}

// Rekey moves state from old to new (a process's sessionId changed).
func (s *Scheduler) Rekey(oldKey, newKey string) {
	if e, ok := s.entries[oldKey]; ok && oldKey != newKey {
		delete(s.entries, oldKey)
		e.key = newKey
		s.entries[newKey] = e
	}
}

// Running reports whether key has a job in flight.
func (s *Scheduler) Running(key string) bool {
	e, ok := s.entries[key]
	return ok && e.running
}

// LastError returns the last error for key and when the next retry is.
func (s *Scheduler) LastError(key string) (error, time.Time) {
	if e, ok := s.entries[key]; ok {
		return e.lastErr, e.nextRetry
	}
	return nil, time.Time{}
}

func (s *Scheduler) due(e *entry, now time.Time) bool {
	if e.running || e.hash == "" {
		return false
	}
	if e.force {
		return true
	}
	if e.hash == e.summarizedHash {
		return false
	}
	if now.Before(e.nextRetry) {
		return false
	}
	quiet := now.Sub(e.lastChange)
	if !e.hasSummary {
		return quiet >= s.cfg.FirstQuiet || e.statusTrigger
	}
	sinceLast := now.Sub(e.lastAt)
	switch {
	case e.statusTrigger:
		return true
	case quiet >= s.cfg.Quiet && (e.newItems >= s.cfg.NewItems || sinceLast >= s.cfg.MinInterval):
		return true
	case sinceLast >= s.cfg.MaxWait:
		return true
	}
	return false
}

// Next returns jobs to start now, up to the concurrency limit, and marks
// them running. Waiting sessions go first, then visible ones, then FIFO.
func (s *Scheduler) Next(now time.Time) []Job {
	var due []*entry
	for _, e := range s.entries {
		if s.due(e, now) {
			if e.dueSince.IsZero() {
				e.dueSince = now
			}
			due = append(due, e)
		} else if !e.running {
			e.dueSince = time.Time{}
		}
	}
	free := s.cfg.Concurrency - s.running
	if free <= 0 || len(due) == 0 {
		return nil
	}
	sort.Slice(due, func(i, j int) bool {
		a, b := due[i], due[j]
		if a.force != b.force {
			return a.force
		}
		if (a.status == "waiting") != (b.status == "waiting") {
			return a.status == "waiting"
		}
		if a.visible != b.visible {
			return a.visible
		}
		if !a.dueSince.Equal(b.dueSince) {
			return a.dueSince.Before(b.dueSince)
		}
		return a.key < b.key
	})
	if len(due) > free {
		due = due[:free]
	}
	jobs := make([]Job, 0, len(due))
	for _, e := range due {
		e.running = true
		e.force = false
		e.statusTrigger = false
		s.running++
		jobs = append(jobs, Job{Key: e.key, Input: e.input, Hash: e.hash})
	}
	return jobs
}

// Done records a finished job. ErrNoSummary counts as done (no retry until
// the input changes); other errors back off exponentially.
func (s *Scheduler) Done(key, hash string, now time.Time, err error) {
	e, ok := s.entries[key]
	if !ok {
		return
	}
	if e.running {
		e.running = false
		s.running--
	}
	e.dueSince = time.Time{}
	if err != nil && err != ErrNoSummary {
		e.failures++
		e.lastErr = err
		back := s.cfg.BackoffMin << (e.failures - 1)
		if back > s.cfg.BackoffMax || back <= 0 {
			back = s.cfg.BackoffMax
		}
		e.nextRetry = now.Add(back)
		return
	}
	e.failures, e.lastErr, e.nextRetry = 0, nil, time.Time{}
	e.summarizedHash = hash
	e.lastAt = now
	e.hasSummary = true
	e.newItems = 0
}

// JobResult is a finished job delivered by Pool.
type JobResult struct {
	Job    Job
	Result Result
	Err    error
	At     time.Time
}

// Pool runs jobs on goroutines and delivers results on a channel. The
// scheduler bounds how many run at once.
type Pool struct {
	sum     Summarizer
	results chan JobResult
	now     func() time.Time
}

// NewPool returns a pool delivering to a buffered results channel.
func NewPool(sum Summarizer) *Pool {
	return &Pool{sum: sum, results: make(chan JobResult, 16), now: time.Now}
}

// Results is the channel results are delivered on.
func (p *Pool) Results() <-chan JobResult { return p.results }

// Start runs job in the background.
func (p *Pool) Start(ctx context.Context, job Job) {
	go func() {
		r, err := p.sum.Summarize(ctx, job.Input)
		select {
		case p.results <- JobResult{Job: job, Result: r, Err: err, At: p.now()}:
		case <-ctx.Done():
		}
	}()
}
