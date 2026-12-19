package state

import (
	"reflect"
	"testing"
	"time"
)

// Synthetic fixtures only. Job ids differ from the session id prefix, as
// they do once a bg session's id changes.

var t0 = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func interactive(key, job string, started time.Time) Session {
	return Session{Key: key, ID: "id-" + key, PID: len(key), Root: "/r", Kind: "interactive", ParkedJobID: job,
		StartedAt: started, UpdatedAt: started, Status: Working, StatusRaw: "busy", Title: "title " + key,
		SummaryState: SummaryOK, hasSummary: true, SummaryKey: key, Project: "anchorproj", Cwd: "/w/anchorproj",
		LastActivity: started}
}

func bg(key, job string, started time.Time) Session {
	return Session{Key: key, ID: "id-" + key, PID: 100 + len(key), Root: "/r", Kind: "bg", JobID: job,
		StartedAt: started, UpdatedAt: started, Status: Idle, StatusRaw: "idle", Title: "fallback " + key,
		SummaryState: SummaryPending, SummaryKey: key, Project: "bgproj", Cwd: "/w/bgproj", LastActivity: started}
}

func keys(ss []Session) []string {
	var out []string
	for _, s := range ss {
		k := s.Key
		if s.Bg != nil {
			k += "+" + s.Bg.Key
		}
		if s.Parked {
			k += "[parked]"
		}
		out = append(out, k)
	}
	return out
}

func TestFold(t *testing.T) {
	now := t0.Add(time.Hour)
	pane := &TmuxLoc{SessionName: "w", PaneID: "%1"}
	never := func(string, string) time.Time { return time.Time{} }
	for _, c := range []struct {
		name  string
		views []Session
		now   time.Time
		seen  func(string, string) time.Time
		want  []string
		pairs map[string]string
	}{
		{"pair", []Session{interactive("I", "0000beef", t0), bg("B", "0000beef", t0.Add(time.Minute))}, now, never,
			[]string{"I+B"}, map[string]string{"I": "B"}},
		{"spare hidden", []Session{func() Session { s := bg("S", "0000aaaa", t0); s.Spare = true; return s }()}, now, never, nil, map[string]string{}},
		{"standalone bg after grace", []Session{bg("B", "0000beef", now.Add(-6*time.Second))}, now, never, []string{"B"}, map[string]string{}},
		{"standalone bg within grace", []Session{bg("B", "0000beef", now.Add(-4*time.Second))}, now, never, nil, map[string]string{}},
		{"bg without job id", []Session{bg("B", "", t0)}, now, never, []string{"B"}, map[string]string{}},
		{"parked, no bg, within grace", []Session{func() Session {
			s := interactive("I", "0000beef", t0)
			s.UpdatedAt = now.Add(-4 * time.Second)
			return s
		}()},
			now, never, []string{"I"}, map[string]string{}},
		{"parked, no bg", []Session{func() Session {
			s := interactive("I", "0000beef", t0)
			s.UpdatedAt = now.Add(-6 * time.Second)
			return s
		}()},
			now, never, []string{"I[parked]"}, map[string]string{}},
		{"parked, written after its bg was last seen", []Session{interactive("I", "0000beef", now.Add(-time.Minute))}, now,
			func(string, string) time.Time { return now.Add(-2 * time.Minute) }, []string{"I"}, map[string]string{}},
		{"respawn: latest bg is the member", []Session{interactive("I", "0000beef", t0), bg("B1", "0000beef", t0.Add(time.Minute)), bg("B2", "0000beef", t0.Add(2*time.Minute))},
			now, never, []string{"I+B2"}, map[string]string{"I": "B2"}},
		{"respawn without anchor", []Session{bg("B1", "0000beef", t0.Add(time.Minute)), bg("B2", "0000beef", t0.Add(2*time.Minute))},
			now, never, []string{"B2"}, map[string]string{}},
		{"two anchors: tmux wins", []Session{interactive("I1", "0000beef", t0), func() Session { s := interactive("I2", "0000beef", t0.Add(time.Minute)); s.Tmux = pane; return s }(), bg("B", "0000beef", t0)},
			now, never, []string{"I1", "I2+B"}, map[string]string{"I2": "B"}},
		{"two anchors: oldest wins", []Session{interactive("I2", "0000beef", t0.Add(time.Minute)), interactive("I1", "0000beef", t0), bg("B", "0000beef", t0)},
			now, never, []string{"I2", "I1+B"}, map[string]string{"I1": "B"}},
		{"different roots", []Session{interactive("I", "0000beef", t0), func() Session { s := bg("B", "0000beef", t0); s.Root = "/other"; return s }()},
			now, never, []string{"I[parked]", "B"}, map[string]string{}},
		{"plain", []Session{interactive("I", "", t0)}, now, never, []string{"I"}, map[string]string{}},
	} {
		got, pairs := Fold(c.views, c.now, c.seen)
		if !reflect.DeepEqual(keys(got), c.want) || !reflect.DeepEqual(pairs, c.pairs) {
			t.Errorf("%s: got %v %v, want %v %v", c.name, keys(got), pairs, c.want, c.pairs)
		}
	}
}

func TestFoldFields(t *testing.T) {
	a := interactive("I", "0000beef", t0)
	a.Tmux = &TmuxLoc{SessionName: "w", PaneID: "%1"}
	a.Commands = []Command{{PID: 7, Label: "late", order: 9}}
	a.Subagents = []Subagent{{ID: "a1", State: AgentRunning, LastActivity: t0, StartedAt: t0}}
	a.finishedIDs = []string{"f1", "f2"}
	b := bg("B", "0000beef", t0.Add(time.Minute))
	b.Status, b.StatusRaw, b.WaitingFor = Waiting, "waiting", "approve Bash"
	b.Branch, b.TranscriptPath, b.LastPrompt, b.Version = "feat/x", "/t/B.jsonl", "prompt", "2.2"
	b.LastActivity = t0.Add(time.Hour)
	b.SummaryErr = "boom"
	b.Commands = []Command{{PID: 5, Label: "go test", order: 3}}
	b.Subagents = []Subagent{{ID: "a1", State: AgentRunning, LastActivity: t0.Add(time.Minute), StartedAt: t0.Add(time.Minute)}, {ID: "a2", State: AgentDone}}
	b.finishedIDs = []string{"f2", "f3"}
	b.HelperProcs = 2
	rows, _ := Fold([]Session{a, b}, t0.Add(2*time.Hour), nil)
	if len(rows) != 1 {
		t.Fatal(keys(rows))
	}
	r := rows[0]
	if r.Key != "I" || r.ID != "id-I" || r.Kind != "interactive" || !r.StartedAt.Equal(t0) || r.Tmux != a.Tmux {
		t.Errorf("identity from the anchor: %+v", r)
	}
	if r.Status != Waiting || r.WaitingFor != "approve Bash" || r.Branch != "feat/x" || r.Project != "bgproj" ||
		r.TranscriptPath != "/t/B.jsonl" || r.LastPrompt != "prompt" || r.Version != "2.2" || !r.LastActivity.Equal(b.LastActivity) {
		t.Errorf("live state from the bg half: %+v", r)
	}
	// Title kept from the anchor until the bg half is summarized; state and
	// error are the bg half's.
	if r.Title != "title I" || r.SummaryState != SummaryPending || r.SummaryErr != "boom" || r.SummaryKey != "B" {
		t.Errorf("summary: %q %q %q %q", r.Title, r.SummaryState, r.SummaryErr, r.SummaryKey)
	}
	if r.Bg == nil || r.Bg.Key != "B" || r.Bg.JobID != "0000beef" || r.Bg.PID != b.PID || !reflect.DeepEqual(r.Keys(), []string{"I", "B"}) {
		t.Errorf("member: %+v", r.Bg)
	}
	if len(r.Commands) != 2 || r.Commands[0].Label != "go test" || r.HelperProcs != 2 {
		t.Errorf("commands: %+v", r.Commands)
	}
	if len(r.Subagents) != 2 || r.Subagents[0].ID != "a1" || !r.Subagents[0].StartedAt.Equal(t0) || r.SubagentsFinished != 3 {
		t.Errorf("agents: %+v finished %d", r.Subagents, r.SubagentsFinished)
	}
	b.hasSummary, b.Title, b.SummaryState = true, "bg title", SummaryOK
	if rows, _ := Fold([]Session{a, b}, t0.Add(2*time.Hour), nil); rows[0].Title != "bg title" {
		t.Errorf("bg summary: %q", rows[0].Title)
	}
}

func TestAgentState(t *testing.T) {
	now := t0.Add(time.Hour)
	for _, c := range []struct {
		name                  string
		finished, interrupted bool
		metaAgo, jsonlAgo     time.Duration
		want                  string
	}{
		{"running", false, false, time.Hour, 10 * time.Second, AgentRunning},
		{"quiet", false, false, time.Hour, 3 * time.Minute, AgentQuiet},
		{"quiet at 29 min", false, false, time.Hour, 29 * time.Minute, AgentQuiet},
		{"dead at 31 min", false, false, time.Hour, 31 * time.Minute, ""},
		{"just finished", true, false, 30 * time.Second, 30 * time.Second, AgentDone},
		{"finished, jsonl a moment later", true, false, 10 * time.Second, 10*time.Second - 70*time.Millisecond, AgentDone},
		{"finished a minute ago", true, false, 61 * time.Second, 61 * time.Second, ""},
		{"revived: jsonl 6 s newer than meta", true, false, 10 * time.Minute, 10*time.Minute - 6*time.Second, AgentQuiet},
		{"revived and active", true, false, 10 * time.Minute, time.Second, AgentRunning},
		{"stopped just now", false, true, 10 * time.Minute, 5 * time.Second, AgentDone},
		{"stopped a minute ago", false, true, 10 * time.Minute, 61 * time.Second, ""},
		{"stopped, then finished", true, true, 30 * time.Second, 30 * time.Second, AgentDone},
	} {
		if got := AgentState(c.finished, c.interrupted, now.Add(-c.metaAgo), now.Add(-c.jsonlAgo), now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
