package state

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sergenikov/tam/internal/proc"
	"github.com/sergenikov/tam/internal/summarize"
	"github.com/sergenikov/tam/internal/tmux"
)

// Synthetic fixtures only.

func ms(t time.Time) int64 { return t.UnixMilli() }

func rowKeys(snap Snapshot) []string { return keys(snap.Sessions) }

func (f *fixture) path(pid int) string {
	return filepath.Join(f.root, "sessions", itoa(pid)+".json")
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// TestParkingMovesNoRow feeds the two file writes of a parking in both
// orders and checks the rows in every snapshot.
func TestParkingMovesNoRow(t *testing.T) {
	T := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for _, bgFirst := range []bool{false, true} {
		f := newFixture(t)
		now := T
		f.session(10, "plain-a", "/w/a", map[string]any{"startedAt": ms(T.Add(-3 * time.Hour))})
		f.session(20, "anchor", "/w/tam", map[string]any{"startedAt": ms(T.Add(-2 * time.Hour)), "updatedAt": ms(T.Add(-time.Hour)), "status": "busy"})
		f.session(30, "plain-c", "/w/c", map[string]any{"startedAt": ms(T.Add(-time.Hour))})
		for _, pid := range []int{10, 20, 30, 21} {
			f.setLive(pid, true)
		}
		s := f.store(nil, "", func(o *Options) { o.Now = func() time.Time { return now } })
		want := []string{"/r|10|1010", "/r|20|1020", "/r|30|1030"}
		for i := range want {
			want[i] = strings.Replace(want[i], "/r", f.root, 1)
		}
		check := func(step string, folded bool) {
			t.Helper()
			snap := s.Snapshot()
			var got []string
			for _, x := range snap.Sessions {
				got = append(got, x.Key)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("bgFirst=%v %s: rows %v", bgFirst, step, rowKeys(snap))
			}
			a := snap.Sessions[1]
			if folded != (a.Bg != nil) || a.Parked {
				t.Fatalf("bgFirst=%v %s: anchor %+v", bgFirst, step, a)
			}
		}
		s.Load(context.Background())
		check("start", false)
		writeBg := func() {
			now = now.Add(200 * time.Millisecond)
			// Job id deliberately not the session id's prefix.
			f.session(21, "5ab6e6d8-bg", "/w/tam", map[string]any{"kind": "bg", "jobId": "448e95a9", "startedAt": ms(now), "status": "idle"})
			s.readSessionFile(f.root, f.path(21))
		}
		park := func() {
			now = now.Add(200 * time.Millisecond)
			f.session(20, "anchor", "/w/tam", map[string]any{"startedAt": ms(T.Add(-2 * time.Hour)), "updatedAt": ms(now), "status": "busy", "parkedJobId": "448e95a9"})
			s.readSessionFile(f.root, f.path(20))
		}
		if bgFirst {
			writeBg()
			check("bg written", false)
			park()
		} else {
			park()
			check("parked", false)
			writeBg()
		}
		check("folded", true)
		now = now.Add(10 * time.Second)
		check("later", true)
		a := s.Snapshot().Sessions[1]
		if a.Status != Idle || a.StatusRaw != "idle" || a.Bg.PID != 21 || a.Bg.JobID != "448e95a9" || a.SummaryKey != a.Bg.Key || a.ID != "anchor" {
			t.Fatalf("folded row: %+v", a)
		}

		// The bg half ends: after the grace the anchor is [parked], idle.
		f.setLive(21, false)
		s.periodic()
		now = now.Add(10 * time.Second)
		if a := s.Snapshot().Sessions[1]; !a.Parked || a.Status != Idle || a.StatusRaw != "busy" || a.Bg != nil {
			t.Fatalf("parked: %+v", a)
		}
	}
}

func TestSparesHiddenAndStandaloneBg(t *testing.T) {
	T := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	f := newFixture(t)
	f.session(10, "plain", "/w/a", map[string]any{"startedAt": ms(T.Add(-3 * time.Hour))})
	f.session(40, "spare", "/w/a", map[string]any{"kind": "bg", "jobId": "7e143627", "spare": true, "unwatched": true, "agent": "claude", "name": "7e143627", "startedAt": ms(T.Add(-time.Hour))})
	f.session(50, "standalone", "/w/b", map[string]any{"kind": "bg", "jobId": "0a0b0c0d", "startedAt": ms(T.Add(-2 * time.Hour))})
	f.session(60, "two-bg-old", "/w/b", map[string]any{"kind": "bg", "jobId": "11112222", "startedAt": ms(T.Add(-90 * time.Minute))})
	f.session(61, "two-bg-new", "/w/b", map[string]any{"kind": "bg", "jobId": "11112222", "startedAt": ms(T.Add(-80 * time.Minute))})
	f.session(70, "nonhex", "/w/b", map[string]any{"kind": "bg", "jobId": "not-hex!", "startedAt": ms(T.Add(-70 * time.Minute))})
	for _, pid := range []int{10, 40, 50, 60, 61, 70} {
		f.setLive(pid, true)
	}
	s := f.store(nil, "", func(o *Options) { o.Now = func() time.Time { return T } })
	snap := s.Load(context.Background())
	var ids []string
	for _, x := range snap.Sessions {
		ids = append(ids, x.ID)
	}
	if !reflect.DeepEqual(ids, []string{"plain", "standalone", "two-bg-new", "nonhex"}) {
		t.Fatalf("rows = %v", ids)
	}
	if snap.Sessions[1].JobID != "0a0b0c0d" || snap.Sessions[3].JobID != "" {
		t.Fatalf("job ids: %+v", snap.Sessions)
	}
}

type fakeProcView struct{ ppid map[int]int }

func (f fakeProcView) Environ(int) (map[string]string, error) { return nil, os.ErrNotExist }
func (f fakeProcView) Info(pid int) (proc.Info, error) {
	return proc.Info{PID: pid, PPID: f.ppid[pid]}, nil
}
func (f fakeProcView) TTYDevice(string) (uint64, error) { return 0, os.ErrNotExist }
func (f fakeProcView) SameTTY(uint64, uint64) bool      { return false }

// TestBgNeverLocated: a bg session's parent chain reaches the pane of the
// interactive session that started Claude's daemon; it must get no pane.
func TestBgNeverLocated(t *testing.T) {
	f := newFixture(t)
	f.session(21, "bg", "/w/a", map[string]any{"kind": "bg"})
	f.session(22, "interactive", "/w/a", nil)
	f.setLive(21, true)
	f.setLive(22, true)
	pv := fakeProcView{ppid: map[int]int{21: 901, 901: 900, 900: 22, 22: 999}}
	s := f.store(nil, "", func(o *Options) { o.Proc = pv })
	s.Load(context.Background())
	s.tmuxSnap = tmux.Snapshot{Servers: []tmux.Server{{Socket: "/s", Panes: []tmux.Pane{{Socket: "/s", SessionName: "w", PaneID: "%3", PanePID: 999}}}}}
	for _, x := range s.sessions {
		s.locate(x)
	}
	got := byID(s.Snapshot())
	if got["bg"].Tmux != nil {
		t.Fatalf("bg located: %+v", got["bg"].Tmux)
	}
	if got["interactive"].Tmux == nil || got["interactive"].Tmux.Method != "ppid-walk" {
		t.Fatalf("interactive: %+v", got["interactive"].Tmux)
	}
}

const fakeWrapper = "source /h/.claude/shell-snapshots/snapshot-bash-1.sh 2>/dev/null || true && eval 'curl' && pwd -P"

func TestStoreCommands(t *testing.T) {
	secretArgv := []string{"curl", "-H", "Authorization: Bearer sk-test12345678", "https://user:hunter2@example.invalid/?token=abc123"}
	table := []proc.Proc{
		{PID: 10, PPID: 1, Start: 1},
		{PID: 50, PPID: 10, Session: 50, Start: 5},
		{PID: 51, PPID: 50, Session: 50, Start: 6, Elapsed: 72 * time.Second},
		{PID: 60, PPID: 10, Start: 7},
	}
	argvs := map[int][]string{10: {"claude"}, 50: {"/bin/bash", "-c", fakeWrapper}, 51: secretArgv, 60: {"node", "/opt/mcp/server.js"}}
	for _, mode := range []string{CommandsLabels, CommandsArgs, CommandsOff} {
		f := newFixture(t)
		f.session(10, "s10", "/w/a", nil)
		f.setLive(10, true)
		var reads, tables atomic.Int32
		var logBuf bytes.Buffer
		s := f.store(nil, "", func(o *Options) {
			o.Commands = mode
			o.Logger = slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			o.ProcTable = func() ([]proc.Proc, error) { tables.Add(1); return table, nil }
			o.ProcArgv = func(pid int) ([]string, error) { reads.Add(1); return argvs[pid], nil }
			o.ProcExe = func(int) (string, error) { return "", nil }
		})
		snap := s.Load(context.Background())
		x := snap.Sessions[0]
		if mode == CommandsOff {
			if len(x.Commands) != 0 || tables.Load() != 0 {
				t.Fatalf("off: %+v, %d scans", x.Commands, tables.Load())
			}
			continue
		}
		if len(x.Commands) != 1 || x.HelperProcs != 1 {
			t.Fatalf("%s: %+v helpers %d", mode, x.Commands, x.HelperProcs)
		}
		c := x.Commands[0]
		if c.Label != "curl" || c.PID != 51 || c.ElapsedS != 72 || c.Processes != 1 {
			t.Fatalf("%s: %+v", mode, c)
		}
		if mode == CommandsLabels && c.Args != "" {
			t.Fatalf("labels mode has args: %q", c.Args)
		}
		if mode == CommandsArgs && (!strings.Contains(c.Args, "Authorization: ***") || !strings.Contains(c.Args, "user:***@") || !strings.Contains(c.Args, "token=***")) {
			t.Fatalf("args: %q", c.Args)
		}
		// Unchanged: no change reported, no argv re-read.
		r := reads.Load()
		if s.scanCommands() || reads.Load() != r {
			t.Fatalf("%s: rescan changed=true or re-read argv", mode)
		}
		js, _ := json.Marshal(s.Snapshot().Sessions)
		for _, out := range []string{logBuf.String(), string(js)} {
			for _, secret := range []string{"sk-test", "hunter2", "abc123", "shell-snapshots"} {
				if strings.Contains(out, secret) {
					t.Fatalf("%s: %q leaked into %s", mode, secret, out)
				}
			}
		}
		if !strings.Contains(logBuf.String(), "command scan") {
			t.Fatalf("debug log not captured: %s", logBuf.String())
		}
		// Scans run every poll even while tam is unfocused (viewer mode).
		s.SetFocused(false)
		(<-s.cmds)()
		before := tables.Load()
		s.periodic()
		if tables.Load() != before+1 {
			t.Fatalf("%s: no scan while unfocused", mode)
		}
		// The command ends: one change.
		table = table[:1:1]
		if !s.scanCommands() || len(s.Snapshot().Sessions[0].Commands) != 0 {
			t.Fatalf("%s: ended command still shown", mode)
		}
		table = []proc.Proc{{PID: 10, PPID: 1, Start: 1}, {PID: 50, PPID: 10, Session: 50, Start: 5}, {PID: 51, PPID: 50, Session: 50, Start: 6, Elapsed: 72 * time.Second}, {PID: 60, PPID: 10, Start: 7}}
	}
}

func writeAgent(t *testing.T, dir, id, meta string, metaMod, jsonlMod time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		name, data string
		mod        time.Time
	}{{"agent-" + id + ".meta.json", meta, metaMod}, {"agent-" + id + ".jsonl", "{}\n", jsonlMod}} {
		p := filepath.Join(dir, x.name)
		if err := os.WriteFile(p, []byte(x.data), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, x.mod, x.mod); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStoreSubagents(t *testing.T) {
	f := newFixture(t)
	T := time.Now().Truncate(time.Second)
	now := T
	f.session(70, "s70", "/w/a", nil)
	tr := f.transcript("s70", "hello")
	f.setLive(70, true)
	dir := filepath.Join(strings.TrimSuffix(tr, ".jsonl"), "subagents")
	writeAgent(t, dir, "a1", `{"agentType":"general-purpose","description":"Review \u001b[31mthe spec","spawnDepth":1}`, T.Add(-time.Minute), T.Add(-5*time.Second))
	writeAgent(t, dir, "b2", `{"agentType":"Explore","description":"Old","finished":true}`, T.Add(-time.Hour), T.Add(-time.Hour))
	s := f.store(nil, "", func(o *Options) { o.Now = func() time.Time { return now } })
	s.Load(context.Background())
	s.LoadTranscripts()
	x := s.Snapshot().Sessions[0]
	if len(x.Subagents) != 1 || x.Subagents[0].State != AgentRunning || x.Subagents[0].Description != "Review the spec" ||
		x.RunningAgents() != 1 || x.SubagentsFinished != 1 || !x.LastActivity.Equal(T.Add(-5*time.Second)) {
		t.Fatalf("running: %+v finished %d activity %v", x.Subagents, x.SubagentsFinished, x.LastActivity)
	}
	s.emit()
	<-s.Updates()

	// It finishes: shown as done, then gone after AgentLinger; each change
	// produces a snapshot through periodic.
	now = T.Add(time.Second)
	writeAgent(t, dir, "a1", `{"agentType":"general-purpose","description":"Review the spec","finished":true}`, now, now)
	if !s.periodic() {
		t.Fatal("finish not reported")
	}
	s.emit()
	if x := s.Snapshot().Sessions[0]; len(x.Subagents) != 1 || x.Subagents[0].State != AgentDone || x.RunningAgents() != 0 || x.SubagentsFinished != 2 {
		t.Fatalf("done: %+v", x.Subagents)
	}
	now = T.Add(30 * time.Second)
	if s.periodic() {
		t.Fatal("change reported while nothing changed")
	}
	now = T.Add(62 * time.Second)
	if !s.periodic() {
		t.Fatal("expiry not reported")
	}
	if x := s.Snapshot().Sessions[0]; len(x.Subagents) != 0 {
		t.Fatalf("expired: %+v", x.Subagents)
	}
}

// TestFoldedSummaries: a folded conversation is summarized once, on its bg
// half; until then it keeps the anchor's cached title.
func TestFoldedSummaries(t *testing.T) {
	f := newFixture(t)
	now := time.Now()
	f.session(20, "anchor-sid", "/w/anchorproj", map[string]any{"startedAt": ms(now.Add(-time.Hour)), "updatedAt": ms(now.Add(-time.Minute)), "parkedJobId": "0000beef"})
	f.session(21, "bg-sid", "/w/bgproj", map[string]any{"kind": "bg", "jobId": "0000beef", "startedAt": ms(now.Add(-time.Minute))})
	f.transcript("anchor-sid", "anchor prompt")
	f.transcript("bg-sid", "bg prompt")
	f.setLive(20, true)
	f.setLive(21, true)
	cache := filepath.Join(t.TempDir(), "summaries.json")
	c := summarize.LoadCache(cache)
	c.Put("anchor-sid", summarize.CacheEntry{Title: "Anchor title", Summary: "s", Hash: "h", At: now, Seen: now})
	if err := c.Save(now); err != nil {
		t.Fatal(err)
	}
	sum := &countingSum{}
	s := f.store(sum, cache, func(o *Options) { o.NoWatch = true })
	first := s.Load(context.Background())
	if len(first.Sessions) != 1 || first.Sessions[0].Title != "Anchor title" || first.Sessions[0].Bg == nil {
		t.Fatalf("first: %+v", first.Sessions)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	waitFor(t, s.Updates(), 5*time.Second, func(sn Snapshot) bool {
		return len(sn.Sessions) == 1 && sn.Sessions[0].Title == "Haiku title bgproj"
	})
	time.Sleep(300 * time.Millisecond)
	cancel()
	<-done
	if n := sum.calls.Load(); n != 1 {
		t.Fatalf("summarize calls = %d", n)
	}
}
