package state

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sergenikov/tam/internal/summarize"
	"github.com/sergenikov/tam/internal/tmux"
)

// Synthetic fixtures only.

type fixture struct {
	t    *testing.T
	root string
	live map[int]bool
	mu   sync.Mutex
}

func newFixture(t *testing.T) *fixture {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "sessions"), 0o755)
	return &fixture{t: t, root: root, live: map[int]bool{}}
}

func (f *fixture) isLive(pid int, _ string, _ time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live[pid]
}

func (f *fixture) setLive(pid int, v bool) {
	f.mu.Lock()
	f.live[pid] = v
	f.mu.Unlock()
}

func (f *fixture) session(pid int, sid, cwd string, extra map[string]any) {
	f.t.Helper()
	m := map[string]any{"pid": pid, "sessionId": sid, "cwd": cwd, "startedAt": 1700000000000,
		"procStart": fmt.Sprint(1000 + pid), "status": "idle", "kind": "interactive", "entrypoint": "cli",
		"name": "name-" + sid}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	p := filepath.Join(f.root, "sessions", fmt.Sprintf("%d.json", pid))
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Rename(tmp, p); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) transcript(sid string, prompts ...string) string {
	f.t.Helper()
	dir := filepath.Join(f.root, "projects", "-w-"+sid)
	_ = os.MkdirAll(dir, 0o755)
	p := filepath.Join(dir, sid+".jsonl")
	var b strings.Builder
	for _, pr := range prompts {
		line, _ := json.Marshal(map[string]any{"type": "user", "gitBranch": "feat/x", "timestamp": "2026-01-01T00:00:00Z",
			"message": map[string]any{"role": "user", "content": pr}})
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) store(sum summarize.Summarizer, cache string, mod func(*Options)) *Store {
	o := Options{
		Roots:      []string{f.root},
		Summarizer: sum,
		CachePath:  cache,
		IsLive:     f.isLive,
		HostIDs:    []string{"host"},
		HostPidNS:  "pid:[1]",
		SelfPID:    1,
		SchedConfig: summarize.SchedConfig{
			FirstQuiet: time.Millisecond, Quiet: time.Millisecond, Concurrency: 1,
		},
	}
	if mod != nil {
		mod(&o)
	}
	return New(o)
}

func byID(snap Snapshot) map[string]Session {
	m := map[string]Session{}
	for _, s := range snap.Sessions {
		m[s.ID] = s
	}
	return m
}

func TestLoadLiveOnlyAndExclusions(t *testing.T) {
	f := newFixture(t)
	sumDir := filepath.Join(t.TempDir(), "summarizer-cwd")
	f.session(10, "live-a", "/w/alpha", nil)
	f.session(11, "dead-b", "/w/beta", nil)
	f.session(12, "other-host", "/w/gamma", map[string]any{"pidDomain": "linux:elsewhere:pid:[1]"})
	f.session(13, "tam-own", sumDir, nil)
	f.session(14, "spawned", "/w/delta", nil)
	f.session(15, "old-version", "/w/old", map[string]any{"procStart": nil, "status": nil, "kind": nil})
	_ = os.WriteFile(filepath.Join(f.root, "sessions", "16.json"), []byte("{broken"), 0o600)
	_ = os.WriteFile(filepath.Join(f.root, "sessions", "10.abc.key"), []byte("x"), 0o600)
	for _, pid := range []int{10, 12, 13, 14, 15, 16} {
		f.setLive(pid, true)
	}
	s := f.store(nil, "", func(o *Options) {
		o.SummarizerDir = sumDir
		o.Spawned = func(pid int) bool { return pid == 14 }
	})
	snap := s.Load(context.Background())
	got := byID(snap)
	if len(got) != 2 || got["live-a"].PID != 10 || got["old-version"].PID != 15 {
		t.Fatalf("sessions = %v", got)
	}
	a := got["live-a"]
	if a.Project != "alpha" || a.Status != Idle || a.Title != "name-live-a" || a.SummaryState != SummaryDisabled {
		t.Fatalf("live-a = %+v", a)
	}
	if got["old-version"].Status != Unknown {
		t.Fatalf("old version status = %v", got["old-version"].Status)
	}
}

func TestFallbackTitlesAndTranscript(t *testing.T) {
	f := newFixture(t)
	f.session(20, "s20", "/w/proj", map[string]any{"name": nil})
	f.transcript("s20", "first prompt here", "latest prompt here")
	f.setLive(20, true)
	s := f.store(nil, "", nil)
	s.Load(context.Background())
	s.LoadTranscripts()
	x := byID(s.Snapshot())["s20"]
	if x.Title != "proj" || x.Summary != "latest prompt here" || x.Branch != "feat/x" {
		t.Fatalf("fallback = %+v", x)
	}
}

type countingSum struct {
	calls atomic.Int32
}

func (c *countingSum) Summarize(ctx context.Context, in summarize.Input) (summarize.Result, error) {
	c.calls.Add(1)
	return summarize.Result{Title: "Haiku title " + in.Project, Summary: "doing things"}, nil
}

func waitFor(t *testing.T, ch <-chan Snapshot, d time.Duration, ok func(Snapshot) bool) Snapshot {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case snap := <-ch:
			if ok(snap) {
				return snap
			}
		case <-deadline:
			t.Fatal("timed out waiting for snapshot")
			return Snapshot{}
		}
	}
}

func TestSummariesCachedAcrossRestart(t *testing.T) {
	f := newFixture(t)
	f.session(30, "s30", "/w/proj", nil)
	f.transcript("s30", "do the thing")
	f.setLive(30, true)
	cache := filepath.Join(t.TempDir(), "summaries.json")

	sum := &countingSum{}
	s := f.store(sum, cache, func(o *Options) { o.NoWatch = true })
	s.Load(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	waitFor(t, s.Updates(), 5*time.Second, func(sn Snapshot) bool {
		return byID(sn)["s30"].SummaryState == SummaryOK
	})
	cancel()
	<-done
	if sum.calls.Load() != 1 {
		t.Fatalf("calls = %d", sum.calls.Load())
	}

	// Restart: cached summary shows at Load with no new calls.
	sum2 := &countingSum{}
	s2 := f.store(sum2, cache, func(o *Options) { o.NoWatch = true })
	first := s2.Load(context.Background())
	if x := byID(first)["s30"]; x.Title != "Haiku title proj" || x.SummaryState != SummaryOK {
		t.Fatalf("cached = %+v", x)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { s2.Run(ctx2); close(done2) }()
	time.Sleep(2500 * time.Millisecond)
	cancel2()
	<-done2
	if sum2.calls.Load() != 0 {
		t.Fatalf("restart made %d summarizer calls", sum2.calls.Load())
	}
}

func TestWatcherPicksUpNewAndDeadSessions(t *testing.T) {
	f := newFixture(t)
	s := f.store(nil, "", nil)
	s.Load(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	<-s.Updates() // initial

	f.setLive(40, true)
	f.session(40, "s40", "/w/new", map[string]any{"status": "busy"})
	waitFor(t, s.Updates(), 3*time.Second, func(sn Snapshot) bool {
		return byID(sn)["s40"].Status == Working
	})
	// Status change via file rewrite.
	f.session(40, "s40", "/w/new", map[string]any{"status": "waiting", "waitingFor": "approve Bash"})
	waitFor(t, s.Updates(), 3*time.Second, func(sn Snapshot) bool {
		x := byID(sn)["s40"]
		return x.Status == Waiting && x.WaitingFor == "approve Bash"
	})
	// sessionId changes (/clear): same process, new id and transcript.
	f.transcript("s40b", "after clear")
	f.session(40, "s40b", "/w/new", nil)
	waitFor(t, s.Updates(), 3*time.Second, func(sn Snapshot) bool {
		x, ok := byID(sn)["s40b"]
		return ok && len(sn.Sessions) == 1 && x.LastPrompt == "after clear"
	})
	// Process dies: dropped by the liveness check (file stays).
	f.setLive(40, false)
	waitFor(t, s.Updates(), 5*time.Second, func(sn Snapshot) bool { return len(sn.Sessions) == 0 })
}

func TestTranscriptAppendUpdates(t *testing.T) {
	f := newFixture(t)
	f.session(50, "s50", "/w/p", nil)
	p := f.transcript("s50", "one")
	f.setLive(50, true)
	s := f.store(nil, "", nil)
	s.Load(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	waitFor(t, s.Updates(), 3*time.Second, func(sn Snapshot) bool { return byID(sn)["s50"].LastPrompt == "one" })
	fh, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"content": "two"}})
	fh.Write(append(line, '\n'))
	fh.Close()
	waitFor(t, s.Updates(), 3*time.Second, func(sn Snapshot) bool { return byID(sn)["s50"].LastPrompt == "two" })
}

func TestSameSnapshotComparesClientsAndLinks(t *testing.T) {
	base := func() tmux.Snapshot {
		return tmux.Snapshot{Servers: []tmux.Server{{Socket: "/s",
			Panes:   []tmux.Pane{{Socket: "/s", PaneID: "%1"}},
			Links:   []tmux.WinLink{{SessionID: "$0", WindowID: "@0"}},
			Clients: []tmux.ClientInfo{{Socket: "/s", Name: "/dev/pts/1", PaneID: "%1"}}}}}
	}
	if !sameSnapshot(base(), base()) {
		t.Fatal("identical snapshots differ")
	}
	moved := base()
	moved.Servers[0].Clients[0].PaneID = "%2"
	gone := base()
	gone.Servers[0].Clients = nil
	linked := base()
	linked.Servers[0].Links = append(linked.Servers[0].Links, tmux.WinLink{SessionID: "$1", WindowID: "@0"})
	for name, s := range map[string]tmux.Snapshot{"moved": moved, "gone": gone, "linked": linked} {
		if sameSnapshot(base(), s) {
			t.Errorf("%s: change not detected", name)
		}
	}
}

func TestSnapshotOldestFirst(t *testing.T) {
	f := newFixture(t)
	// Status and activity don't matter: start time decides.
	f.session(30, "newest", "/w/c", map[string]any{"startedAt": 1700000300000, "status": "waiting"})
	f.session(31, "oldest", "/w/a", map[string]any{"startedAt": 1700000100000, "status": "idle"})
	f.session(32, "middle", "/w/b", map[string]any{"startedAt": 1700000200000, "status": "busy"})
	for _, pid := range []int{30, 31, 32} {
		f.setLive(pid, true)
	}
	snap := f.store(nil, "", nil).Load(context.Background())
	var ids []string
	for _, s := range snap.Sessions {
		ids = append(ids, s.ID)
	}
	if strings.Join(ids, ",") != "oldest,middle,newest" {
		t.Fatalf("order = %v", ids)
	}
	zero := []Session{{Key: "z"}, {Key: "b", StartedAt: time.Unix(2, 0)}, {Key: "a", StartedAt: time.Unix(2, 0)}, {Key: "o", StartedAt: time.Unix(1, 0)}}
	SortStarted(zero)
	if zero[0].Key != "o" || zero[1].Key != "a" || zero[2].Key != "b" || zero[3].Key != "z" {
		t.Fatalf("ties and zero: %v", zero)
	}
}

// A session file that briefly fails to parse (a partial write) keeps its
// session; a removed file or a dead process still drops it.
func TestUnreadableSessionFileKeepsSession(t *testing.T) {
	f := newFixture(t)
	f.session(60, "s60", "/w/p", nil)
	f.setLive(60, true)
	s := f.store(nil, "", nil)
	s.Load(context.Background())
	p := filepath.Join(f.root, "sessions", "60.json")
	if err := os.WriteFile(p, []byte(`{"pid": 6`), 0o600); err != nil {
		t.Fatal(err)
	}
	if s.readSessionFile(f.root, p) || len(s.snapshot().Sessions) != 1 {
		t.Fatal("a parse error dropped the session")
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if !s.readSessionFile(f.root, p) || len(s.snapshot().Sessions) != 0 {
		t.Fatal("a removed file kept the session")
	}
}
