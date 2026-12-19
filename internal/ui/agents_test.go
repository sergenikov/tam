package ui

import (
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/sergenikov/tam/internal/state"
)

// Synthetic fixtures only.

// agentSnapshot: a is a folded conversation (bg half "a-bg") running go
// test with two subagents (one nested); b runs nothing; c has a finished
// agent.
func agentSnapshot() state.Snapshot {
	now := time.Now()
	snap := testSnapshot()
	a := &snap.Sessions[0]
	a.Bg = &state.Member{Key: "a-bg", ID: "a-bg-id", JobID: "0000beef", PID: 11}
	a.SummaryKey = "a-bg"
	a.Commands = []state.Command{
		{PID: 51, Label: "go test", Processes: 3, StartedAt: now.Add(-72 * time.Second), Args: "go test ./... -run 'X Y'"},
		{PID: 61, Label: "tail", Processes: 1, StartedAt: now.Add(-time.Second)},
	}
	a.HelperProcs = 3
	a.Subagents = []state.Subagent{
		{ID: "a1", Type: "general-purpose", Description: "Review the spec", Depth: 1, State: state.AgentRunning, StartedAt: now.Add(-time.Minute), LastActivity: now.Add(-12 * time.Second)},
		{ID: "a2", ParentID: "a1", Type: "Explore", Description: "Find callers", Depth: 2, State: state.AgentQuiet, StartedAt: now.Add(-50 * time.Second), LastActivity: now.Add(-3 * time.Minute)},
	}
	a.SubagentsFinished = 4
	c := &snap.Sessions[2]
	c.Subagents = []state.Subagent{{ID: "c1", Type: "code-review", Description: "Done reviewing", Depth: 1, State: state.AgentDone, StartedAt: now.Add(-time.Hour), LastActivity: now.Add(-20 * time.Second)}}
	return snap
}

func newAgentTest(t *testing.T, mod func(*Options)) Model {
	t.Helper()
	m, _, _ := newTest(t, mod)
	return update(m, snapshotMsg(agentSnapshot()))
}

func rowNames(m Model) []string {
	var out []string
	for _, r := range m.rows {
		switch {
		case r.header != "":
			out = append(out, "# "+r.header)
		case r.agent != nil:
			out = append(out, r.session.Key+"/"+r.agent.ID)
		default:
			out = append(out, r.session.Key)
		}
	}
	return out
}

func TestChildRows(t *testing.T) {
	m := newAgentTest(t, nil)
	want := []string{"a", "a/a1", "a/a2", "b", "c", "c/c1", "d"}
	if got := rowNames(m); !reflect.DeepEqual(got, want) {
		t.Fatalf("rows %v", got)
	}
	// Heights: a session followed by children is 1 line, the last child
	// carries the blank line.
	var heights []int
	for i := range m.rows {
		heights = append(heights, m.rowLines(i))
	}
	if !reflect.DeepEqual(heights, []int{1, 1, 2, 2, 1, 2, 2}) {
		t.Fatalf("heights %v", heights)
	}
	body := bodyLines(m)
	for i, w := range []string{"Refactor auth", "└", "└", "", "Fix flaky", "", "approve Bash", "└", ""} {
		if !strings.Contains(body[i], w) {
			t.Fatalf("line %d %q lacks %q:\n%s", i, body[i], w, strings.Join(body, "\n"))
		}
	}
	if !strings.HasPrefix(body[1], "     └ ") || !strings.HasPrefix(body[2], "       └ ○ Explore") ||
		!strings.Contains(body[1], "general-purpose  Review the spec") || !strings.HasSuffix(body[1], "12s") {
		t.Fatalf("child rows:\n%s\n%s", body[1], body[2])
	}
	if !strings.Contains(body[7], "✓ code-review") || strings.TrimSpace(body[8]) != "" {
		t.Fatalf("done row: %q", body[7])
	}
	// The spinner runs for a running agent.
	if !m.needsSpinner() {
		t.Fatal("no spinner for a running agent")
	}
}

func TestChildRowSelection(t *testing.T) {
	m := newAgentTest(t, nil)
	m = press(m, "j") // a/a1
	if a, ok := m.selectedAgentRow(); !ok || a.ID != "a1" {
		t.Fatal("j didn't select the child row")
	}
	// Detail pane shows the agent; r and Enter act on the parent session.
	m = press(m, "d")
	if d := ansi.Strip(m.View()); !strings.Contains(d, "general-purpose: Review the spec") || !strings.Contains(d, "Refactor auth") {
		t.Fatalf("agent detail:\n%s", d)
	}
	nm, _ := m.Update(keyMsg("r"))
	m = nm.(Model)
	fb := m.o.Store.(*fakeBackend)
	if len(fb.resum) != 1 || fb.resum[0] != "a-bg" {
		t.Fatalf("r on a child: %v", fb.resum)
	}
	if p, ok := m.selectedTarget(true); !ok || p.PaneID != "%4" {
		t.Fatalf("Enter target from a child row: %+v %v", p, ok)
	}
	// The selection survives snapshots by (session, agent id)...
	m = press(m, "j") // a/a2
	m = update(m, snapshotMsg(agentSnapshot()))
	if a, ok := m.selectedAgentRow(); !ok || a.ID != "a2" {
		t.Fatal("child selection lost on a snapshot")
	}
	// ...and falls back to its session when the agent goes away.
	snap := agentSnapshot()
	snap.Sessions[0].Subagents = snap.Sessions[0].Subagents[:1]
	m = update(m, snapshotMsg(snap))
	if s, ok := m.selected(); !ok || s.Key != "a" || m.rows[m.cursor].agent != nil {
		t.Fatalf("fallback: %v at %d", rowNames(m), m.cursor)
	}
	// Mouse: line 1 is a's first child row.
	m = click(m, 10, 2)
	if a, ok := m.selectedAgentRow(); !ok || a.ID != "a1" {
		t.Fatalf("click on child row: %v", rowNames(m))
	}
}

func TestCursorFollowsConversation(t *testing.T) {
	m, _, _ := newTest(t, nil)
	snap := agentSnapshot()
	m = update(m, snapshotMsg(snap))
	if s, _ := m.selected(); s.Key != "a" {
		t.Fatal("setup")
	}
	// The interactive half ends: the bg half becomes a standalone row at
	// its own place (no pane), and the cursor goes with it.
	bgRow := state.Session{Key: "a-bg", ID: "a-bg-id", Kind: "bg", JobID: "0000beef", Title: "Refactor auth middleware",
		Status: state.Working, StartedAt: time.Now().Add(-time.Minute)}
	snap.Sessions = append(withoutKey(snap, "a").Sessions, bgRow)
	m = update(m, snapshotMsg(snap))
	if s, _ := m.selected(); s.Key != "a-bg" {
		t.Fatalf("cursor on %q: %v", s.Key, rowNames(m))
	}
}

func TestBadges(t *testing.T) {
	m := newAgentTest(t, nil)
	a := m.rows[0].session
	a.SummaryErr = "boom"
	for _, c := range []struct {
		w        int
		has, not []string
	}{
		{120, []string{"$ go test +1", "[2 agents]", "⚠"}, nil},
		// Title cell widths: 25 at 80, 20 at 75, 35 at 60 (no location),
		// 20 at 45, 30 at 40 (title only); badges get all but 12 cells.
		{80, []string{"$ go test +1"}, []string{"⚠", "agents"}},
		{75, []string{"$ go +1"}, []string{"go test", "⚠"}},
		{60, []string{"$ go test +1", "⚠"}, []string{"agents"}},
		{45, []string{"$ go +1"}, []string{"go test", "⚠"}},
		{40, []string{"$ go test +1", "⚠"}, []string{"agents"}},
		{30, []string{"$ go +1"}, []string{"agents", "⚠"}},
		{24, []string{" $ "}, []string{"go", "agents", "⚠"}},
		{20, nil, []string{"$"}},
	} {
		l := ansi.Strip(m.renderRow(a, m.layout(c.w), true, false, false)[0])
		for _, s := range c.has {
			if !strings.Contains(l, s) {
				t.Errorf("w=%d: %q lacks %q", c.w, l, s)
			}
		}
		for _, s := range c.not {
			if strings.Contains(l, s) {
				t.Errorf("w=%d: %q has %q", c.w, l, s)
			}
		}
	}
	// A folded row is interactive: no [bg]. A standalone bg row and a
	// parked row are tagged.
	if l := ansi.Strip(m.renderRow(a, m.layout(120), true, false, false)[0]); strings.Contains(l, "bg") {
		t.Errorf("folded row tagged bg: %q", l)
	}
	p := state.Session{Key: "p", Title: "Parked one", Parked: true, Kind: "interactive", Status: state.Idle}
	if l := ansi.Strip(m.renderRow(p, m.layout(120), false, false, false)[0]); !strings.Contains(l, "[parked]") {
		t.Errorf("parked: %q", l)
	}
}

// TestAgentRowWidths: every row is exactly the list width, with every
// badge and for child rows, at 1–200 columns in both glyph modes.
func TestAgentRowWidths(t *testing.T) {
	for _, glyphs := range []string{"emoji", "text"} {
		m := newAgentTest(t, func(o *Options) { o.Glyphs = glyphs })
		a := m.rows[0].session
		a.SummaryErr = "boom"
		for w := 1; w <= 200; w++ {
			l := m.layout(w)
			for _, sel := range []bool{false, true} {
				for i, line := range m.renderRow(a, l, true, true, sel) {
					if got := ansi.StringWidth(line); got != w {
						t.Fatalf("%s w=%d session line %d: width %d %q", glyphs, w, i, got, ansi.Strip(line))
					}
				}
				for _, r := range m.rows {
					if r.agent == nil {
						continue
					}
					for i, line := range m.renderAgentRow(*r.agent, r.indent, w, sel) {
						if got := ansi.StringWidth(line); got != w {
							t.Fatalf("%s w=%d agent %s line %d: width %d %q", glyphs, w, r.agent.ID, i, got, ansi.Strip(line))
						}
					}
				}
			}
		}
		for w := 1; w <= 200; w += 7 {
			for _, h := range []int{3, 8, 30} {
				m = update(m, tea.WindowSizeMsg{Width: w, Height: h})
				if lines := strings.Split(m.View(), "\n"); len(lines) != h {
					t.Fatalf("%dx%d: %d lines", w, h, len(lines))
				}
			}
		}
	}
}

func TestScrollingWithChildRows(t *testing.T) {
	m := newAgentTest(t, nil)
	m = update(m, tea.WindowSizeMsg{Width: 120, Height: 6}) // 4 list lines
	m = press(m, "G")
	if s, _ := m.selected(); s.Key != "d" {
		t.Fatal("G")
	}
	start, end := m.visibleRange()
	if m.linesBetween(start, end) > 4 || end != len(m.rows) {
		t.Fatalf("visible %d-%d: %v", start, end, rowNames(m))
	}
	m = press(m, "g", "g")
	m = press(m, "pgdown")
	if m.cursor == 0 {
		t.Fatal("pgdown didn't move")
	}
}

func TestDetailSections(t *testing.T) {
	m := newAgentTest(t, nil)
	m = update(m, tea.WindowSizeMsg{Width: 160, Height: 50})
	m = press(m, "d")
	d := ansi.Strip(m.View())
	for _, s := range []string{"bg job", "0000beef  pid 11", "running commands", "$ go test  1m12s  pid 51  3 processes",
		"go test ./... -run 'X Y'", "3 helper processes (MCP/LSP)", "subagents", "general-purpose  Review the spec", "4 finished"} {
		if !strings.Contains(d, s) {
			t.Errorf("detail lacks %q:\n%s", s, d)
		}
	}
	snap := agentSnapshot()
	bgRow := state.Session{Key: "z", ID: "z", Kind: "bg", JobID: "0a0b0c0d", Title: "Lone bg", StartedAt: time.Now().Add(-2 * time.Second)}
	parked := state.Session{Key: "y", ID: "y", Kind: "interactive", ParkedJobID: "11112222", Parked: true, StatusRaw: "busy", Title: "Parked", StartedAt: time.Now().Add(-time.Second)}
	snap.Sessions = append(snap.Sessions, bgRow, parked)
	m = update(m, snapshotMsg(snap))
	m = press(m, "G") // z (bg), then y (parked) by start time
	if d := ansi.Strip(m.View()); !strings.Contains(d, "bg job 11112222 isn't running; the file's status (busy)") {
		t.Errorf("parked detail:\n%s", d)
	}
	m = press(m, "k")
	if d := ansi.Strip(m.View()); !strings.Contains(d, "claude attach 0a0b0c0d") || !strings.Contains(d, "none (bg sessions run in Claude's daemon)") {
		t.Errorf("bg detail:\n%s", d)
	}
}

// TestFilterIgnoresCommandsAndAgents: labels and agent descriptions aren't
// filter text, so a command ending under a filter moves nothing.
func TestFilterIgnoresCommandsAndAgents(t *testing.T) {
	m, _, _ := newTest(t, nil)
	snap := agentSnapshot()
	snap.Sessions[0].Commands[0].Label = "kubectl apply"
	m = update(m, snapshotMsg(snap))
	for _, q := range [][]string{{"k", "u", "b", "e", "c", "t", "l"}, {"s", "p", "e", "c"}} {
		m = press(m, append(append([]string{"esc", "/"}, q...), "enter")...)
		if len(m.rows) != 0 {
			t.Fatalf("filter %v matched a command label or agent: %v", q, rowNames(m))
		}
	}
	m = press(m, "esc", "/", "r", "e", "f", "a", "c", "t", "o", "r", "enter")
	if got := rowNames(m); !reflect.DeepEqual(got, []string{"a", "a/a1", "a/a2"}) {
		t.Fatalf("children don't follow their session: %v", got)
	}
	m = press(m, "j", "j")
	snap = agentSnapshot()
	snap.Sessions[0].Commands = nil
	m = update(m, snapshotMsg(snap))
	if a, ok := m.selectedAgentRow(); !ok || a.ID != "a2" {
		t.Fatal("cursor moved when a command ended under a filter")
	}
}

func TestHelpMentionsBadges(t *testing.T) {
	m := newAgentTest(t, nil)
	m = update(m, tea.WindowSizeMsg{Width: 200, Height: 40})
	m = press(m, "?")
	h := ansi.Strip(m.View())
	for _, s := range []string{"$ cmd running command", "[parked]", "[N agents]", "✓ finished"} {
		if !strings.Contains(h, s) {
			t.Errorf("help lacks %q", s)
		}
	}
}

// TestListOrderMatchesTUI: with a pair, a plain session and a standalone
// bg row, the TUI's rows (no viewer, no filter) are the snapshot's order,
// which is what `tam list` and `tam jump <n>` number.
func TestListOrderMatchesTUI(t *testing.T) {
	m, _, _ := newTest(t, func(o *Options) { o.Viewer.Mode = "off" })
	snap := agentSnapshot()
	for i := range snap.Sessions {
		snap.Sessions[i].Subagents = nil
	}
	snap.Sessions = append(snap.Sessions, state.Session{Key: "z", Kind: "bg", JobID: "0a0b0c0d", Title: "Lone bg", StartedAt: time.Now()})
	state.SortStarted(snap.Sessions)
	state.SortTmuxFirst(snap.Sessions)
	m = update(m, snapshotMsg(snap))
	var want []string
	for _, s := range snap.Sessions {
		want = append(want, s.Key)
	}
	if got := rowNames(m); !reflect.DeepEqual(got, want) {
		t.Fatalf("TUI %v, list %v", got, want)
	}
}
