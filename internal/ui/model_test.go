package ui

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/sergenikov/tam/internal/state"
	"github.com/sergenikov/tam/internal/tmux"
)

type fakeBackend struct {
	ch        chan state.Snapshot
	resum     []string
	visible   []string
	refreshed int
}

func (f *fakeBackend) Updates() <-chan state.Snapshot { return f.ch }
func (f *fakeBackend) Resummarize(k string)           { f.resum = append(f.resum, k) }
func (f *fakeBackend) SetVisible(k []string)          { f.visible = k }
func (f *fakeBackend) SetFocused(bool)                {}
func (f *fakeBackend) RefreshTmux()                   { f.refreshed++ }

type fakeLister struct{ snap tmux.Snapshot }

func (f fakeLister) Snapshot(context.Context, []string) tmux.Snapshot { return f.snap }

const sock = "/tmp/tmux-1/default"

func testSnapshot() state.Snapshot {
	now := time.Now()
	pane := tmux.Pane{Socket: sock, SessionName: "main", SessionID: "$1", WindowID: "@2", WindowIndex: 2,
		WindowName: "editor", PaneID: "%4", PaneIndex: 1, PanePID: 100, PaneCommand: "claude", PaneActive: true, WindowActive: true}
	other := tmux.Pane{Socket: sock, SessionName: "scratch", SessionID: "$2", WindowID: "@5", PaneID: "%9", PanePID: 200, PaneCommand: "bash", PaneActive: true, WindowActive: true}
	return state.Snapshot{
		Sessions: []state.Session{
			{Key: "a", ID: "aaaa1111", PID: 1, Title: "Refactor auth middleware", Summary: "Rewriting token validation.",
				Project: "api-gateway", Branch: "feat/auth", Status: state.Working, LastActivity: now.Add(-3 * time.Minute), StartedAt: now.Add(-4 * time.Hour),
				Tmux: &state.TmuxLoc{Socket: sock, SessionName: "main", SessionID: "$1", WindowID: "@2", PaneID: "%4", WindowIndex: 2, PaneIndex: 1}},
			{Key: "b", ID: "bbbb2222", PID: 2, Title: "Fix flaky upload test", Summary: "Running the upload tests.",
				Project: "mv-ui", Branch: "fix/upload", Status: state.Idle, LastActivity: now.Add(-time.Hour), StartedAt: now.Add(-3 * time.Hour)},
			{Key: "c", ID: "cccc3333", PID: 3, Title: "Approve Bash", Project: "infra", Branch: "main",
				Status: state.Waiting, WaitingFor: "approve Bash", LastActivity: now.Add(-12 * time.Second), StartedAt: now.Add(-2 * time.Hour)},
			{Key: "d", ID: "dddd4444", PID: 4, Title: "Nightly watch job", Project: "zeta", Kind: "bg",
				Status: state.Idle, LastActivity: now.Add(-2 * time.Hour), StartedAt: now.Add(-1 * time.Hour)},
		},
		Tmux:          tmux.Snapshot{Servers: []tmux.Server{{Socket: sock, Panes: []tmux.Pane{pane, other}}}},
		TmuxAvailable: true,
		OwnSocket:     sock,
		Summarizer:    "on",
	}
}

func newTest(t *testing.T, mod func(*Options)) (Model, *fakeBackend, *[][]string) {
	t.Helper()
	snap := testSnapshot()
	state.SortStarted(snap.Sessions)
	fb := &fakeBackend{ch: make(chan state.Snapshot, 1)}
	var execs [][]string
	o := Options{Store: fb, First: snap, ShowBg: true, Tmux: fakeLister{snap: snap.Tmux},
		Exec: func(argv []string) error { execs = append(execs, argv); return nil }}
	if mod != nil {
		mod(&o)
	}
	m := New(o)
	m = update(m, tea.WindowSizeMsg{Width: 120, Height: 30})
	return m, fb, &execs
}

func update(m Model, msg tea.Msg) Model {
	nm, _ := m.Update(msg)
	return nm.(Model)
}

func keyMsg(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEscape}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func press(m Model, keys ...string) Model {
	for _, k := range keys {
		m = update(m, keyMsg(k))
	}
	return m
}

func titles(m Model) []string {
	var out []string
	for _, r := range m.rows {
		if r.header == "" {
			out = append(out, r.session.Title)
		} else {
			out = append(out, "# "+r.header)
		}
	}
	return out
}

func TestDefaultSortAndMovement(t *testing.T) {
	m, _, _ := newTest(t, nil)
	// started: oldest first, whatever the status or activity.
	want := []string{"Refactor auth middleware", "Fix flaky upload test", "Approve Bash", "Nightly watch job"}
	if got := titles(m); !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v", got)
	}
	if !strings.Contains(ansi.Strip(m.renderHeader()), "sort: started") {
		t.Fatalf("header: %q", ansi.Strip(m.renderHeader()))
	}
	m = press(m, "j", "j")
	if s, _ := m.selected(); s.Key != "c" {
		t.Fatalf("selected %q", s.Key)
	}
	m = press(m, "G")
	if s, _ := m.selected(); s.Key != "d" {
		t.Fatalf("G selected %q", s.Key)
	}
	m = press(m, "g", "g")
	if s, _ := m.selected(); s.Key != "a" {
		t.Fatalf("gg selected %q", s.Key)
	}
	m = press(m, "k")
	if s, _ := m.selected(); s.Key != "a" {
		t.Fatal("k at top should stay")
	}
}

func TestSortCycle(t *testing.T) {
	m, _, _ := newTest(t, nil)
	m = press(m, "s") // status, with sessions in tmux (switchable) first
	if got := titles(m); !reflect.DeepEqual(got, []string{"Refactor auth middleware", "Approve Bash", "Fix flaky upload test", "Nightly watch job"}) {
		t.Fatalf("status = %v", got)
	}
	m = press(m, "s") // activity
	if got := titles(m); got[0] != "Refactor auth middleware" || got[1] != "Approve Bash" || got[3] != "Nightly watch job" {
		t.Fatalf("activity = %v", got)
	}
	m = press(m, "s") // project
	if got := titles(m); got[0] != "Refactor auth middleware" || got[3] != "Nightly watch job" {
		t.Fatalf("project = %v", got)
	}
	m = press(m, "s") // tmux
	if got := titles(m); got[0] != "Refactor auth middleware" {
		t.Fatalf("tmux = %v", got)
	}
	m = press(m, "s")
	if m.sortMode != sortStarted {
		t.Fatal("sort should cycle back to started")
	}
	// project and tmux break ties by start time, not activity.
	ss := []state.Session{
		{Key: "y", Project: "p", StartedAt: time.Unix(200, 0), LastActivity: time.Unix(900, 0)},
		{Key: "x", Project: "p", StartedAt: time.Unix(100, 0), LastActivity: time.Unix(300, 0)},
		{Key: "z", Project: "p"},
	}
	for _, mode := range []int{sortProject, sortTmux} {
		cp := append([]state.Session(nil), ss...)
		sortSessions(cp, mode)
		if cp[0].Key != "x" || cp[1].Key != "y" || cp[2].Key != "z" {
			t.Errorf("%s ties: %v %v %v", sortNames[mode], cp[0].Key, cp[1].Key, cp[2].Key)
		}
	}
}

func TestFilter(t *testing.T) {
	m, _, _ := newTest(t, nil)
	m = press(m, "/", "u", "p", "l")
	if got := titles(m); len(got) != 1 || got[0] != "Fix flaky upload test" {
		t.Fatalf("filter upl = %v", got)
	}
	m = press(m, "backspace", "backspace", "backspace", "g", "a", "t", "e", "w", "a", "y")
	if got := titles(m); len(got) != 1 || got[0] != "Refactor auth middleware" {
		t.Fatalf("filter project = %v", got)
	}
	m = press(m, "enter")
	if m.filtering || m.filter.Value() == "" {
		t.Fatal("enter should keep the filter and leave input mode")
	}
	m = press(m, "esc")
	if len(m.rows) != 4 {
		t.Fatalf("esc should clear filter: %v", titles(m))
	}
	// Fuzzy subsequence.
	m = press(m, "/", "r", "f", "c", "t", "r")
	if got := titles(m); len(got) != 1 || got[0] != "Refactor auth middleware" {
		t.Fatalf("fuzzy = %v", got)
	}
}

func TestGroupAndBg(t *testing.T) {
	m, _, _ := newTest(t, nil)
	m = press(m, "j") // b
	m = press(m, "o")
	got := titles(m)
	if got[0] != "# tmux: main" || got[1] != "Refactor auth middleware" || got[2] != "# not in tmux" || got[3] != "Fix flaky upload test" {
		t.Fatalf("grouped = %v", got)
	}
	if s, ok := m.selected(); !ok || s.Key != "b" {
		t.Fatal("grouping should keep the selection")
	}
	m = press(m, "k")
	if s, _ := m.selected(); s.Key != "a" {
		t.Fatalf("k over header selected %q", s.Key)
	}
	m = press(m, "k")
	if s, _ := m.selected(); s.Key != "a" {
		t.Fatalf("k at first row selected %q", s.Key)
	}
	m = press(m, "o", "b")
	if len(m.rows) != 3 {
		t.Fatalf("b should hide bg: %v", titles(m))
	}
	m = press(m, "b")
	if len(m.rows) != 4 {
		t.Fatal("b should show bg again")
	}
}

func TestResummarizeAndVisible(t *testing.T) {
	m, fb, _ := newTest(t, nil)
	m = press(m, "j", "r")
	if len(fb.resum) != 1 || fb.resum[0] != "b" {
		t.Fatalf("resum = %v", fb.resum)
	}
	if len(fb.visible) != 4 {
		t.Fatalf("visible = %v", fb.visible)
	}
}

func TestTmuxView(t *testing.T) {
	m, _, execs := newTest(t, nil)
	m = press(m, "t")
	plain := ansi.Strip(m.View())
	for _, want := range []string{"session main", "window 2: editor", "pane 1 %4 claude", "Refactor auth middleware", "session scratch", "pane 0 %9 bash"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("tmux view missing %q:\n%s", want, plain)
		}
	}
	// Jump to the bash pane (no Claude session) from the tmux view.
	for i, r := range m.trows {
		if r.isPane && r.pane.PaneID == "%9" {
			m.tcursor = i
		}
	}
	m = runJump(t, m)
	if len(*execs) != 1 || !reflect.DeepEqual((*execs)[0], []string{"tmux", "-S", sock, "switch-client", "-t", "%9"}) {
		t.Fatalf("execs = %v", *execs)
	}
}

// runJump presses enter and resolves the resulting commands.
func runJump(t *testing.T, m Model) Model {
	t.Helper()
	nm, cmd := m.Update(keyMsg("enter"))
	m = nm.(Model)
	for i := 0; cmd != nil && i < 4; i++ {
		msg := cmd()
		if msg == nil {
			break
		}
		if b, ok := msg.(tea.BatchMsg); ok {
			var next tea.Cmd
			for _, c := range b {
				if c != nil {
					if mm := c(); mm != nil {
						nm, next = m.Update(mm)
						m = nm.(Model)
					}
				}
			}
			cmd = next
			continue
		}
		nm, cmd = m.Update(msg)
		m = nm.(Model)
	}
	return m
}

func TestJumpSameServerAndPopup(t *testing.T) {
	m, _, execs := newTest(t, func(o *Options) { o.Popup = true })
	// Refactor auth (in tmux) is the first row.
	nm, cmd := m.Update(keyMsg("enter"))
	m = nm.(Model)
	plan := cmd().(jumpPlanMsg)
	if plan.err != nil || plan.plan.Kind != "switch" {
		t.Fatalf("plan = %+v", plan)
	}
	nm, cmd = m.Update(plan)
	m = nm.(Model)
	done := cmd()
	if b, ok := done.(tea.BatchMsg); ok {
		done = b[0]()
	}
	nm, cmd = m.Update(done)
	if len(*execs) != 1 || (*execs)[0][3] != "switch-client" {
		t.Fatalf("execs = %v", *execs)
	}
	if cmd == nil || reflect.ValueOf(cmd).Pointer() != reflect.ValueOf(tea.Quit).Pointer() {
		t.Fatal("popup mode should quit after a successful jump")
	}
	_ = nm
}

func TestJumpNotInTmux(t *testing.T) {
	m, _, execs := newTest(t, nil)
	m = press(m, "j") // Fix flaky upload test (no tmux)
	m = runJump(t, m)
	if !m.showDetail || !strings.Contains(m.message, "not running in tmux") || len(*execs) != 0 {
		t.Fatalf("detail=%v msg=%q execs=%v", m.showDetail, m.message, *execs)
	}
}

func TestJumpPaneGone(t *testing.T) {
	m, fb, execs := newTest(t, func(o *Options) { o.Tmux = fakeLister{} })
	m = runJump(t, m)
	if len(*execs) != 0 || !strings.Contains(m.message, "no longer exists") || fb.refreshed == 0 {
		t.Fatalf("msg=%q execs=%v refreshed=%d", m.message, *execs, fb.refreshed)
	}
}

func TestJumpOtherServerNeedsConfirm(t *testing.T) {
	m, _, execs := newTest(t, nil)
	m.snap.OwnSocket = "/tmp/tmux-1/other"
	m = runJump(t, m)
	if m.confirm == nil || m.confirm.Kind != "detach" || len(*execs) != 0 {
		t.Fatalf("confirm=%v execs=%v", m.confirm, *execs)
	}
	m = press(m, "n")
	if m.confirm != nil || len(*execs) != 0 {
		t.Fatal("n should cancel")
	}
	m = runJump(t, m)
	nm, cmd := m.Update(keyMsg("y"))
	m = nm.(Model)
	m.Update(cmd())
	if len(*execs) != 1 || (*execs)[0][3] != "detach-client" {
		t.Fatalf("execs = %v", *execs)
	}
}

func TestSnapshotUpdateKeepsSelection(t *testing.T) {
	m, _, _ := newTest(t, nil)
	m = press(m, "s", "j", "j") // status sort: a c b d; b
	snap := testSnapshot()
	snap.Sessions[1].Status, snap.Sessions[1].LastActivity = state.Waiting, time.Now() // b moves above c
	m = update(m, snapshotMsg(snap))
	if s, _ := m.selected(); s.Key != "b" || m.cursor != 1 {
		t.Fatalf("selection lost: %q at %d", s.Key, m.cursor)
	}
}

func TestHelpAndQuit(t *testing.T) {
	m, _, _ := newTest(t, nil)
	m = press(m, "?")
	if !strings.Contains(ansi.Strip(m.View()), "re-summarize") {
		t.Fatal("help missing")
	}
	m = press(m, "esc")
	if m.showHelp {
		t.Fatal("esc should close help")
	}
	_, cmd := m.Update(keyMsg("q"))
	if cmd == nil {
		t.Fatal("q should quit")
	}
}

func TestSanitizedTextOnly(t *testing.T) {
	// Rendering never introduces raw control characters beyond styling escapes.
	m, _, _ := newTest(t, nil)
	plain := ansi.Strip(m.View())
	for _, r := range plain {
		if r < 0x20 && r != '\n' {
			t.Fatalf("control char %q in view", r)
		}
	}
}

func TestAgo(t *testing.T) {
	now := time.Now()
	cases := map[time.Duration]string{12 * time.Second: "12s", 3 * time.Minute: "3m", 5 * time.Hour: "5h", 72 * time.Hour: "3d"}
	for d, want := range cases {
		if got := Ago(now, now.Add(-d)); got != want {
			t.Errorf("Ago(%v) = %q", d, got)
		}
	}
	if Ago(now, time.Time{}) != "—" {
		t.Error("zero time")
	}
}
