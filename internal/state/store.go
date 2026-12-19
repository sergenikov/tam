package state

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/sergenikov/tam/internal/claudefs"
	"github.com/sergenikov/tam/internal/git"
	"github.com/sergenikov/tam/internal/proc"
	"github.com/sergenikov/tam/internal/summarize"
	"github.com/sergenikov/tam/internal/textutil"
	"github.com/sergenikov/tam/internal/tmux"
)

// Options configures a Store. Zero-valued function fields use the real OS.
type Options struct {
	Roots []string

	// Summarizer is nil when summaries are disabled or unavailable;
	// SummarizerState then explains why.
	Summarizer      summarize.Summarizer
	SummarizerState string
	SchedConfig     summarize.SchedConfig
	CachePath       string
	// SummarizerDir: sessions whose cwd is this directory are tam's own.
	SummarizerDir string
	// Spawned reports pids tam started (excluded from discovery).
	Spawned func(pid int) bool

	Tmux         tmux.Client
	TmuxSockets  []string // extra sockets from config
	TmuxInterval time.Duration
	TmuxEnabled  bool

	ProcessScan bool

	// Commands is CommandsLabels (default), CommandsArgs or CommandsOff.
	Commands string

	Logger *slog.Logger

	// Test hooks.
	IsLive    func(pid int, procStart string, startedAt time.Time) bool
	Proc      tmux.ProcView
	Now       func() time.Time
	NoWatch   bool // disable fsnotify (polling only)
	SelfPID   int
	HostIDs   []string
	HostPidNS string
	// Process table and argv for command scans; nil ProcTable uses the OS
	// (when proc.CommandsSupported).
	ProcTable func() ([]proc.Proc, error)
	ProcArgv  func(pid int) ([]string, error)
	ProcExe   func(pid int) (string, error)
}

type sess struct {
	key  string
	file claudefs.SessionFile

	tail           *claudefs.Tail
	transcriptPath string
	nextTry        time.Time // retry for a missing transcript
	gitBranch      string

	envRead bool
	env     map[string]string
	loc     *TmuxLoc

	result     summarize.Result
	hasResult  bool
	noSummary  bool
	summaryAt  time.Time
	scanned    bool // from process scan, no session file
	scanCwd    string
	transDirty bool

	cmds    []Command
	helpers int
	agents  *agentTracker
}

// Store owns session state. Create with New, call Load once, then Run.
type Store struct {
	o Options

	sessions map[string]*sess  // by key
	byPath   map[string]string // session file path -> key
	byTrans  map[string]string // transcript path -> key

	cache *summarize.Cache
	sched *summarize.Scheduler
	pool  *summarize.Pool

	tmuxSnap tmux.Snapshot
	ownSock  string
	own      tmux.Own

	watcher     *fsnotify.Watcher
	watchedDirs map[string]bool
	polling     bool

	out  chan Snapshot
	cmds chan func()

	focused   bool
	lastScan  time.Time
	tick      int
	visible   map[string]bool
	dirtyFlag bool

	byAgentDir map[string]string // watched subagents dir -> session key
	wrappers   map[int]int       // Bash wrappers seen alive -> session pid
	argvCache  map[procKey]*argvEntry
	// pairs is the current fold (anchor key -> bg key); folded anchors
	// aren't summarized. memberSeen records when each parked job was last
	// seen live (root|job).
	pairs      map[string]string
	memberSeen map[string]time.Time
	lastSig    string
}

// New returns a Store.
func New(o Options) *Store {
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.IsLive == nil {
		o.IsLive = proc.IsLive
	}
	if o.Proc == nil {
		o.Proc = tmux.OSProc{}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Spawned == nil {
		o.Spawned = func(int) bool { return false }
	}
	if o.SelfPID == 0 {
		o.SelfPID = os.Getpid()
	}
	if o.HostIDs == nil && o.HostPidNS == "" {
		o.HostIDs, o.HostPidNS = proc.HostDomain()
	}
	if o.TmuxInterval <= 0 {
		o.TmuxInterval = 2 * time.Second
	}
	if o.Commands == "" {
		o.Commands = CommandsLabels
	}
	if o.ProcTable == nil && proc.CommandsSupported() {
		o.ProcTable = proc.Table
	}
	if o.ProcArgv == nil {
		o.ProcArgv = proc.Cmdline
	}
	if o.ProcExe == nil {
		o.ProcExe = proc.Exe
	}
	if o.SummarizerState == "" {
		if o.Summarizer != nil {
			o.SummarizerState = "on"
		} else {
			o.SummarizerState = "disabled"
		}
	}
	s := &Store{
		o:           o,
		sessions:    map[string]*sess{},
		byPath:      map[string]string{},
		byTrans:     map[string]string{},
		cache:       summarize.LoadCache(o.CachePath),
		sched:       summarize.NewScheduler(o.SchedConfig),
		out:         make(chan Snapshot, 1),
		cmds:        make(chan func(), 16),
		watchedDirs: map[string]bool{},
		focused:     true,
		own:         tmux.OwnFromEnv(),
		visible:     map[string]bool{},
		byAgentDir:  map[string]string{},
		argvCache:   map[procKey]*argvEntry{},
		pairs:       map[string]string{},
		memberSeen:  map[string]time.Time{},
	}
	s.ownSock = s.own.Socket
	if o.Summarizer != nil {
		s.pool = summarize.NewPool(o.Summarizer)
	}
	return s
}

// Updates delivers snapshots; only the latest unread one is kept.
func (s *Store) Updates() <-chan Snapshot { return s.out }

// Load does the synchronous startup work for first paint: session files,
// liveness, summary cache and one tmux listing. Transcripts are not read.
func (s *Store) Load(ctx context.Context) Snapshot {
	for _, root := range s.o.Roots {
		paths, err := claudefs.ListSessionFiles(root)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				s.o.Logger.Warn("list sessions", "root", root, "err", err)
			}
			continue
		}
		for _, p := range paths {
			s.readSessionFile(root, p)
		}
	}
	if s.o.ProcessScan {
		s.processScan()
	}
	s.scanCommands()
	s.refreshTmux(ctx)
	return s.snapshot()
}

// LoadTranscripts reads every live session's transcript tail synchronously
// (used by `tam list` and right after first paint).
func (s *Store) LoadTranscripts() {
	now := s.o.Now()
	// Resolve paths serially (mutates store maps), read tails in parallel
	// (each Tail is independent), then feed the scheduler serially.
	var todo []*sess
	for _, x := range s.sessions {
		if x.tail == nil && !x.scanned && x.file.SessionID != "" {
			if p := claudefs.FindTranscript(x.file.Root, x.file.SessionID); p != "" {
				x.transcriptPath = p
				x.tail = claudefs.NewTail(p)
				s.byTrans[p] = x.key
				s.watchDir(filepath.Dir(p))
			} else {
				x.nextTry = now.Add(5 * time.Second)
			}
		}
		if x.tail != nil {
			todo = append(todo, x)
		}
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, x := range todo {
		wg.Add(1)
		sem <- struct{}{}
		go func(t *claudefs.Tail) {
			defer wg.Done()
			defer func() { <-sem }()
			_, _ = t.Update()
			// The first prompt is part of the summary input; scanning it
			// here keeps inputs identical for every caller (TUI, list).
			if t.NeedsFirstPromptScan() {
				t.ScanFirstPrompt()
			}
		}(x.tail)
	}
	wg.Wait()
	for _, x := range todo {
		s.observe(x, now, x.tail.TakeNewItems())
	}
	for _, x := range s.sessions {
		s.refreshAgents(x)
	}
}

// Snapshot returns the current state (only call from the owning goroutine
// or before Run).
func (s *Store) Snapshot() Snapshot { return s.snapshot() }

// Run is the store loop. It returns when ctx is done.
func (s *Store) Run(ctx context.Context) {
	defer s.saveCache()
	s.startWatcher()
	if s.watcher != nil {
		defer s.watcher.Close()
	}
	// Transcripts load after first paint.
	s.LoadTranscripts()
	s.emit()

	liveT := time.NewTicker(2 * time.Second)
	defer liveT.Stop()
	// The scheduler only needs a clock when summaries are on.
	var schedC <-chan time.Time
	if s.pool != nil {
		schedT := time.NewTicker(time.Second)
		defer schedT.Stop()
		schedC = schedT.C
	}
	tmuxT := time.NewTimer(s.tmuxInterval())
	defer tmuxT.Stop()
	debounce := time.NewTimer(time.Hour)
	debounce.Stop()
	debouncing := false

	var events <-chan fsnotify.Event
	var errs <-chan error
	if s.watcher != nil {
		events, errs = s.watcher.Events, s.watcher.Errors
	}
	var results <-chan summarize.JobResult
	if s.pool != nil {
		results = s.pool.Results()
	}

	for {
		changed := false
		select {
		case <-ctx.Done():
			return
		case fn := <-s.cmds:
			fn()
			changed = true
		case ev := <-events:
			if s.handleEvent(ev) && !debouncing {
				debounce.Reset(250 * time.Millisecond)
				debouncing = true
			}
			changed = s.takeDirty()
		case err := <-errs:
			s.o.Logger.Warn("fsnotify", "err", err)
		case <-debounce.C:
			debouncing = false
			changed = s.flushTranscripts()
		case <-liveT.C:
			changed = s.periodic()
		case <-tmuxT.C:
			changed = s.refreshTmux(ctx)
			tmuxT.Reset(s.tmuxInterval())
		case <-schedC:
			changed = s.schedule(ctx)
		case r := <-results:
			s.handleResult(r)
			changed = true
			s.schedule(ctx)
		}
		if changed {
			s.emit()
		}
	}
}

// Commands from the UI (safe to call from any goroutine).

// Resummarize forces a summary of key now.
func (s *Store) Resummarize(key string) {
	s.send(func() { s.sched.Force(key) })
}

// SetVisible tells the scheduler which sessions are on screen.
func (s *Store) SetVisible(keys []string) {
	s.send(func() {
		m := make(map[string]bool, len(keys))
		for _, k := range keys {
			m[k] = true
		}
		s.visible = m
		s.sched.SetVisible(m)
	})
}

// SetFocused slows tmux polling while the terminal is unfocused.
func (s *Store) SetFocused(f bool) { s.send(func() { s.focused = f }) }

// RefreshTmux re-lists panes now.
func (s *Store) RefreshTmux() {
	s.send(func() { s.refreshTmux(context.Background()) })
}

func (s *Store) send(fn func()) {
	select {
	case s.cmds <- fn:
	default:
	}
}

func (s *Store) tmuxInterval() time.Duration {
	if !s.focused {
		return 10 * time.Second
	}
	return s.o.TmuxInterval
}

func (s *Store) emit() {
	snap := s.snapshot()
	s.lastSig = sessionsSig(snap.Sessions)
	select {
	case <-s.out:
	default:
	}
	s.out <- snap
}

// --- session files ---

func keyFor(f claudefs.SessionFile) string {
	start := f.ProcStart
	if start == "" {
		start = strconv.FormatInt(f.StartedAt.UnixMilli(), 10)
	}
	return f.Root + "|" + strconv.Itoa(f.PID) + "|" + start
}

func (s *Store) excluded(f claudefs.SessionFile) bool {
	if f.PID == s.o.SelfPID || s.o.Spawned(f.PID) {
		return true
	}
	if s.o.SummarizerDir != "" && f.Cwd != "" && samePath(f.Cwd, s.o.SummarizerDir) {
		return true
	}
	return false
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

// readSessionFile (re)reads one session file; returns whether state changed.
func (s *Store) readSessionFile(root, path string) bool {
	f, err := claudefs.ReadSessionFile(root, path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.o.Logger.Debug("session file skipped", "path", path, "err", err)
			if _, known := s.byPath[path]; known {
				// A half-written or briefly unreadable file: keep the
				// session (and its place in the list). The liveness sweep
				// still drops it when its process exits.
				return false
			}
		}
		return s.dropPath(path)
	}
	if !claudefs.DomainMatches(f.PidDomain, s.o.HostIDs, s.o.HostPidNS) || s.excluded(f) ||
		!s.o.IsLive(f.PID, f.ProcStart, f.StartedAt) {
		return s.dropPath(path)
	}
	key := keyFor(f)
	if old, ok := s.byPath[path]; ok && old != key {
		s.drop(old)
	}
	x, ok := s.sessions[key]
	if !ok {
		x = &sess{key: key}
		s.sessions[key] = x
		s.byPath[path] = key
		x.file = f
		x.gitBranch = git.Branch(f.Cwd)
		s.applyCache(x)
		return true
	}
	prev := x.file
	x.file = f
	if prev.SessionID != f.SessionID {
		// /clear or /resume: new transcript and cache entry.
		s.o.Logger.Debug("session id changed", "key", key)
		if x.transcriptPath != "" {
			delete(s.byTrans, x.transcriptPath)
		}
		x.tail, x.transcriptPath, x.nextTry = nil, "", time.Time{}
		x.hasResult, x.noSummary = false, false
		s.sched.Remove(key)
		s.applyCache(x)
		s.updateTranscript(x, s.o.Now())
	}
	if prev.Cwd != f.Cwd {
		x.gitBranch = git.Branch(f.Cwd)
	}
	if prev.Status != f.Status && x.tail != nil {
		s.observe(x, s.o.Now(), 0)
	}
	if prev.Tmux != f.Tmux {
		x.loc = nil
		s.locate(x)
	}
	return prev != f
}

func (s *Store) applyCache(x *sess) {
	if e, ok := s.cache.Get(x.file.SessionID); ok {
		x.result = summarize.Result{Title: e.Title, Summary: e.Summary}
		x.hasResult = e.Title != "" || e.Summary != ""
		x.noSummary = e.NoSummary
		x.summaryAt = e.At
		s.sched.Seed(x.key, e.Hash, e.At)
	}
}

func (s *Store) dropPath(path string) bool {
	if key, ok := s.byPath[path]; ok {
		s.drop(key)
		return true
	}
	return false
}

func (s *Store) drop(key string) {
	x, ok := s.sessions[key]
	if !ok {
		return
	}
	if x.transcriptPath != "" {
		delete(s.byTrans, x.transcriptPath)
	}
	for p, k := range s.byPath {
		if k == key {
			delete(s.byPath, p)
		}
	}
	s.sched.Remove(key)
	s.dropAgents(x)
	delete(s.sessions, key)
}

// --- transcripts ---

func (s *Store) updateTranscript(x *sess, now time.Time) bool {
	if x.scanned || x.file.SessionID == "" {
		return false
	}
	if x.tail == nil {
		if now.Before(x.nextTry) {
			return false
		}
		p := claudefs.FindTranscript(x.file.Root, x.file.SessionID)
		if p == "" {
			x.nextTry = now.Add(5 * time.Second)
			return false
		}
		x.transcriptPath = p
		x.tail = claudefs.NewTail(p)
		s.byTrans[p] = x.key
		s.watchDir(filepath.Dir(p))
	}
	changed, err := x.tail.Update()
	if err == nil && x.tail.NeedsFirstPromptScan() {
		x.tail.ScanFirstPrompt()
		changed = true
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			delete(s.byTrans, x.transcriptPath)
			x.tail, x.transcriptPath = nil, ""
			x.nextTry = now.Add(5 * time.Second)
		}
		return false
	}
	if changed {
		s.observe(x, now, x.tail.TakeNewItems())
	}
	return changed
}

func (s *Store) input(x *sess) summarize.Input {
	in := summarize.Input{
		Project: project(x.file.Cwd),
		Branch:  s.branch(x),
		Status:  x.file.Status,
	}
	if x.tail != nil {
		in.FirstPrompt = x.tail.FirstPrompt()
		in.Items = x.tail.Items()
	}
	return in
}

func (s *Store) observe(x *sess, now time.Time, newItems int) {
	if s.pool == nil || x.tail == nil {
		return
	}
	if _, folded := s.pairs[x.key]; folded {
		// The bg half is summarized instead (Session.SummaryKey).
		return
	}
	s.sched.Observe(x.key, s.input(x), now, newItems)
}

func (s *Store) flushTranscripts() bool {
	now := s.o.Now()
	changed := false
	for _, x := range s.sessions {
		if x.transDirty {
			x.transDirty = false
			if s.updateTranscript(x, now) {
				changed = true
			}
		}
		if x.agents != nil && x.agents.dirty && s.refreshAgents(x) {
			changed = true
		}
	}
	return changed
}

// --- watcher ---

func (s *Store) startWatcher() {
	if s.o.NoWatch {
		s.polling = true
		return
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		s.o.Logger.Warn("fsnotify unavailable; polling", "err", err)
		s.polling = true
		return
	}
	s.watcher = w
	for _, root := range s.o.Roots {
		if err := w.Add(claudefs.SessionsDir(root)); err != nil {
			s.o.Logger.Warn("watch sessions dir failed; polling", "root", root, "err", err)
			s.polling = true
		}
	}
	for p := range s.byTrans {
		s.watchDir(filepath.Dir(p))
	}
}

func (s *Store) watchDir(dir string) {
	if s.watcher == nil || s.watchedDirs[dir] {
		return
	}
	if err := s.watcher.Add(dir); err != nil {
		s.o.Logger.Warn("watch transcript dir failed; polling", "err", err)
		s.polling = true
		return
	}
	s.watchedDirs[dir] = true
}

// handleEvent returns true when a transcript needs a debounced re-read.
func (s *Store) handleEvent(ev fsnotify.Event) bool {
	dir, name := filepath.Split(ev.Name)
	dir = filepath.Clean(dir)
	for _, root := range s.o.Roots {
		if dir == filepath.Clean(claudefs.SessionsDir(root)) {
			if claudefs.IsSessionFileName(name) {
				if s.readSessionFile(root, ev.Name) {
					s.markDirty()
					if key, ok := s.byPath[ev.Name]; ok {
						s.locate(s.sessions[key])
					}
				}
			}
			return false
		}
	}
	if key, ok := s.byTrans[ev.Name]; ok {
		if x := s.sessions[key]; x != nil {
			x.transDirty = true
			return true
		}
	}
	if key, ok := s.byAgentDir[dir]; ok {
		if x := s.sessions[key]; x != nil && x.agents != nil {
			x.agents.dirty = true
			return true
		}
	}
	if key, ok := s.byAgentDir[filepath.Clean(ev.Name)]; ok && ev.Has(fsnotify.Remove|fsnotify.Rename) {
		// The subagents directory itself went away; look for it again.
		if x := s.sessions[key]; x != nil && x.agents != nil {
			x.agents.watched, x.agents.dirty = false, true
			delete(s.byAgentDir, filepath.Clean(ev.Name))
		}
	}
	return false
}

func (s *Store) markDirty() { s.dirtyFlag = true }

func (s *Store) takeDirty() bool {
	d := s.dirtyFlag
	s.dirtyFlag = false
	return d
}

// --- periodic work ---

// periodic runs every 2 s: liveness, polling fallback, transcript retries,
// git branch refresh and the optional process scan.
func (s *Store) periodic() bool {
	s.tick++
	now := s.o.Now()
	changed := false
	if s.polling {
		for _, root := range s.o.Roots {
			paths, _ := claudefs.ListSessionFiles(root)
			seen := map[string]bool{}
			for _, p := range paths {
				seen[p] = true
				if s.readSessionFile(root, p) {
					changed = true
				}
			}
			for p := range s.byPath {
				if strings.HasPrefix(p, claudefs.SessionsDir(root)) && !seen[p] {
					changed = s.dropPath(p) || changed
				}
			}
		}
	}
	for key, x := range s.sessions {
		if x.scanned {
			continue
		}
		if !s.o.IsLive(x.file.PID, x.file.ProcStart, x.file.StartedAt) {
			s.drop(key)
			changed = true
			continue
		}
		if x.tail == nil || s.polling {
			if s.updateTranscript(x, now) {
				changed = true
			}
		}
		if s.tick%5 == 0 && x.tail == nil {
			if b := git.Branch(x.file.Cwd); b != x.gitBranch {
				x.gitBranch = b
				changed = true
			}
		}
	}
	if s.o.ProcessScan && now.Sub(s.lastScan) >= 10*time.Second {
		if s.processScan() {
			changed = true
		}
	}
	// Commands every 2 s whatever the focus: in viewer mode tam is
	// unfocused by design (one scan costs well under a millisecond).
	if s.scanCommands() {
		changed = true
	}
	for _, x := range s.sessions {
		if s.refreshAgents(x) {
			changed = true
		}
	}
	// Graces and agent states change with time alone.
	if !changed && sessionsSig(s.snapshot().Sessions) != s.lastSig {
		changed = true
	}
	if s.tick%30 == 0 {
		var ids []string
		for _, x := range s.sessions {
			ids = append(ids, x.file.SessionID)
		}
		s.cache.Touch(ids, now)
		if s.cache.Dirty() {
			s.saveCache()
		}
	}
	return changed
}

func (s *Store) processScan() bool {
	s.lastScan = s.o.Now()
	pids, err := proc.List()
	if err != nil {
		return false
	}
	live := map[int]bool{}
	for _, x := range s.sessions {
		if !x.scanned {
			live[x.file.PID] = true
		}
	}
	found := map[string]bool{}
	changed := false
	for _, pid := range pids {
		if live[pid] || pid == s.o.SelfPID || s.o.Spawned(pid) {
			continue
		}
		args, err := proc.Cmdline(pid)
		if err != nil {
			continue
		}
		exe, _ := proc.Exe(pid)
		if !proc.IsClaudeSessionCmd(args, exe) {
			continue
		}
		info, err := proc.Get(pid)
		if err != nil {
			continue
		}
		key := "scan|" + strconv.Itoa(pid) + "|" + info.StartTicks + strconv.FormatInt(info.StartTime.Unix(), 10)
		found[key] = true
		if _, ok := s.sessions[key]; ok {
			continue
		}
		cwd, _ := proc.Cwd(pid)
		if s.o.SummarizerDir != "" && cwd != "" && samePath(cwd, s.o.SummarizerDir) {
			continue
		}
		s.sessions[key] = &sess{key: key, scanned: true, scanCwd: cwd, gitBranch: git.Branch(cwd),
			file: claudefs.SessionFile{PID: pid, Cwd: cwd, StartedAt: info.StartTime}}
		changed = true
	}
	for key, x := range s.sessions {
		if x.scanned && !found[key] {
			delete(s.sessions, key)
			changed = true
		}
	}
	return changed
}

// --- tmux ---

func (s *Store) sockets() []string {
	socks := []string{tmux.DefaultSocket()}
	socks = append(socks, s.o.TmuxSockets...)
	if s.ownSock != "" {
		socks = append(socks, s.ownSock)
	}
	for _, x := range s.sessions {
		if x.file.Kind == "bg" {
			continue // bg sessions run in Claude's daemon pty, never a pane
		}
		s.readEnv(x)
		if sock := tmux.SocketFromEnv(x.env["TMUX"]); sock != "" {
			socks = append(socks, sock)
		}
	}
	return socks
}

func (s *Store) readEnv(x *sess) {
	if x.envRead {
		return
	}
	x.envRead = true
	env, err := s.o.Proc.Environ(x.file.PID)
	if err == nil {
		x.env = map[string]string{"TMUX": env["TMUX"], "TMUX_PANE": env["TMUX_PANE"]}
	}
}

func (s *Store) refreshTmux(ctx context.Context) bool {
	if !s.o.TmuxEnabled || !tmux.Supported() {
		return false
	}
	snap := s.o.Tmux.Snapshot(ctx, s.sockets())
	changed := !sameSnapshot(s.tmuxSnap, snap)
	s.tmuxSnap = snap
	for _, x := range s.sessions {
		old := x.loc
		x.loc = nil
		s.locate(x)
		if !sameLoc(old, x.loc) {
			changed = true
		}
	}
	return changed
}

func (s *Store) locate(x *sess) {
	if x == nil || s.tmuxSnap.Empty() {
		return
	}
	if x.file.Kind == "bg" {
		// bg sessions run in Claude's daemon pty. Their parent chain leads
		// through the daemon to whichever interactive session started it,
		// so a ppid walk would find that session's pane.
		x.loc = nil
		return
	}
	s.readEnv(x)
	p, m, ok := tmux.Locate(s.tmuxSnap, x.file.PID, x.env, x.file.Tmux, s.o.Proc)
	if !ok {
		x.loc = nil
		return
	}
	x.loc = &TmuxLoc{Socket: p.Socket, SessionName: textutil.Sanitize(p.SessionName), SessionID: p.SessionID,
		WindowID: p.WindowID, PaneID: p.PaneID, WindowIndex: p.WindowIndex, PaneIndex: p.PaneIndex,
		WindowName: textutil.Sanitize(p.WindowName), Method: string(m)}
}

func sameLoc(a, b *TmuxLoc) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// sameSnapshot compares panes, window links and clients, so a viewer
// moving or detaching also produces a new UI snapshot.
func sameSnapshot(a, b tmux.Snapshot) bool {
	if len(a.Servers) != len(b.Servers) {
		return false
	}
	for i := range a.Servers {
		sa, sb := a.Servers[i], b.Servers[i]
		if sa.Socket != sb.Socket || !slices.Equal(sa.Panes, sb.Panes) ||
			!slices.Equal(sa.Links, sb.Links) || !slices.Equal(sa.Clients, sb.Clients) {
			return false
		}
	}
	return true
}

// --- summaries ---

func (s *Store) schedule(ctx context.Context) bool {
	if s.pool == nil {
		return false
	}
	jobs := s.sched.Next(s.o.Now())
	for _, j := range jobs {
		s.o.Logger.Debug("summarize", "key", j.Key)
		s.pool.Start(ctx, j)
	}
	return len(jobs) > 0
}

func (s *Store) handleResult(r summarize.JobResult) {
	s.sched.Done(r.Job.Key, r.Job.Hash, r.At, r.Err)
	x, ok := s.sessions[r.Job.Key]
	if !ok {
		return
	}
	switch {
	case r.Err == nil:
		x.result, x.hasResult, x.noSummary, x.summaryAt = r.Result, true, false, r.At
	case errors.Is(r.Err, summarize.ErrNoSummary):
		x.hasResult, x.noSummary, x.summaryAt = false, true, r.At
	default:
		s.o.Logger.Warn("summary failed", "key", r.Job.Key, "err", r.Err)
		return
	}
	s.cache.Put(x.file.SessionID, summarize.CacheEntry{
		Title: x.result.Title, Summary: x.result.Summary, Hash: r.Job.Hash,
		At: r.At, Seen: r.At, NoSummary: x.noSummary,
	})
	s.saveCache()
}

func (s *Store) saveCache() {
	if !s.cache.Dirty() {
		return
	}
	if err := s.cache.Save(s.o.Now()); err != nil {
		s.o.Logger.Warn("save summary cache", "err", err)
	}
}

// SummarizeNow synchronously summarizes every session whose input changed
// since its cached summary (`tam list --summarize`).
func (s *Store) SummarizeNow(ctx context.Context) {
	if s.o.Summarizer == nil {
		return
	}
	for _, x := range s.sessions {
		if _, folded := s.pairs[x.key]; x.tail == nil || folded {
			continue
		}
		in := s.input(x)
		h := in.Hash()
		if e, ok := s.cache.Get(x.file.SessionID); ok && e.Hash == h {
			continue
		}
		r, err := s.o.Summarizer.Summarize(ctx, in)
		now := s.o.Now()
		s.handleResult(summarize.JobResult{Job: summarize.Job{Key: x.key, Input: in, Hash: h}, Result: r, Err: err, At: now})
		if err != nil && !errors.Is(err, summarize.ErrNoSummary) {
			s.o.Logger.Warn("summarize", "err", err)
		}
	}
	s.saveCache()
}

// --- snapshot ---

func project(cwd string) string {
	if cwd == "" {
		return ""
	}
	return filepath.Base(filepath.Clean(cwd))
}

func (s *Store) branch(x *sess) string {
	if x.tail != nil && x.tail.Branch() != "" {
		return x.tail.Branch()
	}
	return x.gitBranch
}

func (s *Store) snapshot() Snapshot {
	snap := Snapshot{
		Tmux:          s.tmuxSnap,
		TmuxAvailable: s.o.TmuxEnabled && tmux.Supported() && !s.tmuxSnap.Empty(),
		OwnSocket:     s.ownSock,
		OwnPane:       s.own.PaneID,
		OwnNoPane:     s.own.NoPane,
		Summarizer:    s.o.SummarizerState,
		At:            s.o.Now(),
	}
	views := make([]Session, 0, len(s.sessions))
	for _, x := range s.sessions {
		views = append(views, s.view(x, snap.At))
	}
	SortStarted(views)
	rows, pairs := Fold(views, snap.At, func(root, job string) time.Time { return s.memberSeen[root+"|"+job] })
	s.setPairs(pairs, snap.At)
	snap.Sessions = rows
	SortStarted(snap.Sessions)
	SortTmuxFirst(snap.Sessions)
	return snap
}

// setPairs updates which anchors are folded: a newly folded anchor leaves
// the scheduler (its bg half is summarized), an unfolded one rejoins it.
func (s *Store) setPairs(pairs map[string]string, now time.Time) {
	for a, m := range pairs {
		if _, was := s.pairs[a]; !was {
			s.sched.Remove(a)
		}
		if x := s.sessions[m]; x != nil {
			s.memberSeen[x.file.Root+"|"+x.file.JobID] = now
		}
	}
	old := s.pairs
	s.pairs = pairs
	for a := range old {
		if _, still := pairs[a]; !still {
			if x := s.sessions[a]; x != nil {
				s.applyCache(x)
				s.observe(x, now, 0)
			}
		}
	}
	if len(s.memberSeen) > 0 {
		parked := map[string]bool{}
		for _, x := range s.sessions {
			parked[x.file.Root+"|"+x.file.ParkedJobID] = true
		}
		for k := range s.memberSeen {
			if !parked[k] {
				delete(s.memberSeen, k)
			}
		}
	}
}

// sessionsSig captures what of a snapshot changes with time alone: rows,
// [parked] tags and subagent states.
func sessionsSig(ss []Session) string {
	var b strings.Builder
	for _, x := range ss {
		b.WriteString(x.Key)
		if x.Parked {
			b.WriteString("+p")
		}
		for _, a := range x.Subagents {
			b.WriteString("," + a.ID + a.State)
		}
		b.WriteByte(';')
	}
	return b.String()
}

func (s *Store) view(x *sess, now time.Time) Session {
	f := x.file
	v := Session{
		JobID: f.JobID, ParkedJobID: f.ParkedJobID, Spare: f.Spare, UpdatedAt: f.UpdatedAt,
		SummaryKey: x.key, hasSummary: x.hasResult, HelperProcs: x.helpers,
		Key: x.key, ID: f.SessionID, PID: f.PID, Root: f.Root,
		Kind: f.Kind, Entrypoint: f.Entrypoint, Version: f.Version,
		Cwd: textutil.Sanitize(f.Cwd), Project: textutil.Sanitize(project(f.Cwd)),
		Branch:    textutil.Sanitize(s.branch(x)),
		Status:    StatusFrom(f.Status),
		StatusRaw: f.Status, WaitingFor: textutil.Sanitize(f.WaitingFor),
		StartedAt: f.StartedAt, TranscriptPath: x.transcriptPath,
		NoTranscript: x.scanned,
	}
	if x.loc != nil {
		l := *x.loc
		v.Tmux = &l
	}
	last := f.StatusUpdatedAt
	if f.UpdatedAt.After(last) && last.IsZero() {
		last = f.UpdatedAt
	}
	aiTitle := ""
	if x.tail != nil {
		if t := x.tail.LastActivity(); t.After(last) {
			last = t
		}
		aiTitle = x.tail.AITitle()
		v.FirstPrompt = x.tail.FirstPrompt()
		v.LastPrompt = x.tail.LastUserPrompt()
		for _, it := range x.tail.LastToolCalls(5) {
			v.ToolCalls = append(v.ToolCalls, it.String())
		}
	}
	if len(x.cmds) > 0 {
		v.Commands = append([]Command(nil), x.cmds...)
	}
	agents, done, agentLast := agentViews(x, now)
	v.Subagents, v.finishedIDs, v.SubagentsFinished = agents, done, len(done)
	if agentLast.After(last) {
		// The parent transcript isn't written while background agents work.
		last = agentLast
	}
	if last.IsZero() {
		last = f.StartedAt
	}
	v.LastActivity = last
	v.ClaudeName = textutil.Sanitize(f.Name)
	if v.ClaudeName == "" {
		v.ClaudeName = aiTitle
	}

	prompt := v.LastPrompt
	if prompt == "" {
		prompt = v.FirstPrompt
	}
	fb := summarize.Fallback(v.ClaudeName, aiTitle, v.Project, prompt)
	switch {
	case x.hasResult:
		v.Title, v.Summary = x.result.Title, x.result.Summary
		v.SummaryAt = x.summaryAt
		v.SummaryState = SummaryOK
	default:
		v.Title, v.Summary = fb.Title, fb.Summary
		switch {
		case s.pool == nil:
			v.SummaryState = SummaryDisabled
		case x.noSummary:
			v.SummaryState = SummaryNone
		default:
			v.SummaryState = SummaryPending
		}
	}
	if v.Title == "" {
		v.Title = fb.Title
	}
	if s.pool != nil {
		if err, next := s.sched.LastError(x.key); err != nil {
			v.SummaryErr = textutil.Sanitize(err.Error())
			if !next.IsZero() {
				v.SummaryErr += " (retry " + next.Format("15:04:05") + ")"
			}
			if !x.hasResult {
				v.SummaryState = SummaryError
			}
		}
		if s.sched.Running(x.key) {
			v.SummaryState = SummaryRunning
		}
	}
	if x.scanned {
		v.Kind = "unknown"
	}
	return v
}
