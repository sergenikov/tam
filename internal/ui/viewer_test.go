package ui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/sergenikov/tam/internal/state"
	"github.com/sergenikov/tam/internal/tmux"
)

const otherSock = "/tmp/tmux-1/other"

var (
	tamC    = tmux.ClientInfo{Socket: sock, Name: "/dev/pts/1", SessionName: "tam", SessionID: "$3", WindowID: "@7", PaneID: "%20", Created: 100}
	viewerC = tmux.ClientInfo{Socket: sock, Name: "/dev/pts/7", SessionName: "scratch", SessionID: "$2", WindowID: "@5", PaneID: "%9", Created: 200}
)

// viewerSnapshot: tam runs in session "tam" (%20) on sock; the viewer
// /dev/pts/7 shows "scratch". Session a is in main:2.1 (%4), e is on another
// server, b isn't in tmux. No session is working, so no spinner ticks.
func viewerSnapshot(clients ...tmux.ClientInfo) state.Snapshot {
	now := time.Now()
	panes := []tmux.Pane{
		{Socket: sock, SessionName: "main", SessionID: "$1", WindowID: "@2", WindowIndex: 2, PaneID: "%4", PaneIndex: 1, PaneCommand: "claude"},
		{Socket: sock, SessionName: "scratch", SessionID: "$2", WindowID: "@5", PaneID: "%9", PaneCommand: "bash"},
		{Socket: sock, SessionName: "tam", SessionID: "$3", WindowID: "@7", PaneID: "%20", PaneCommand: "tam"},
	}
	links := []tmux.WinLink{{SessionID: "$1", SessionName: "main", WindowID: "@2"}, {SessionID: "$2", SessionName: "scratch", WindowID: "@5"}, {SessionID: "$3", SessionName: "tam", WindowID: "@7"}}
	srvA := tmux.Server{Socket: sock, Panes: panes, Links: links}
	srvB := tmux.Server{Socket: otherSock,
		Panes: []tmux.Pane{{Socket: otherSock, SessionName: "x", SessionID: "$0", WindowID: "@0", PaneID: "%0", PaneCommand: "claude"}},
		Links: []tmux.WinLink{{SessionID: "$0", SessionName: "x", WindowID: "@0"}}}
	for _, c := range clients {
		if c.Socket == otherSock {
			srvB.Clients = append(srvB.Clients, c)
		} else {
			srvA.Clients = append(srvA.Clients, c)
		}
	}
	return state.Snapshot{
		Sessions: []state.Session{
			{Key: "a", ID: "aaaa", PID: 1, Title: "Auth", Status: state.Waiting, LastActivity: now, StartedAt: now.Add(-3 * time.Hour),
				Tmux: &state.TmuxLoc{Socket: sock, SessionName: "main", SessionID: "$1", WindowID: "@2", PaneID: "%4", WindowIndex: 2, PaneIndex: 1}},
			{Key: "e", ID: "eeee", PID: 2, Title: "Elsewhere", Status: state.Idle, LastActivity: now.Add(-time.Minute), StartedAt: now.Add(-2 * time.Hour),
				Tmux: &state.TmuxLoc{Socket: otherSock, SessionName: "x", SessionID: "$0", WindowID: "@0", PaneID: "%0"}},
			{Key: "b", ID: "bbbb", PID: 3, Title: "No tmux", Status: state.Idle, LastActivity: now.Add(-time.Hour), StartedAt: now.Add(-1 * time.Hour)},
		},
		Tmux:          tmux.Snapshot{Servers: []tmux.Server{srvA, srvB}, At: now.Add(-time.Second)},
		TmuxAvailable: true,
		OwnSocket:     sock,
		OwnPane:       "%20",
		Summarizer:    "on",
	}
}

// mutLister serves whatever *snap holds at call time.
type mutLister struct{ snap *tmux.Snapshot }

func (l mutLister) Snapshot(context.Context, []string) tmux.Snapshot { return *l.snap }

type viewerHarness struct {
	execs  [][]string
	starts [][]string
	fail   []error // Exec results, consumed in order (nil when empty)
	tsnap  tmux.Snapshot
	fb     *fakeBackend
}

func newViewerTest(t *testing.T, snap state.Snapshot, mod func(*Options)) (Model, *viewerHarness) {
	t.Helper()
	adoptInterval, handoverTimeout = time.Millisecond, 50*time.Millisecond
	h := &viewerHarness{tsnap: snap.Tmux, fb: &fakeBackend{ch: make(chan state.Snapshot, 1)}}
	o := Options{Store: h.fb, First: snap, ShowBg: true, Tmux: mutLister{snap: &h.tsnap}, TmuxPath: "/usr/bin/tmux",
		Viewer: ViewerOptions{FollowDebounce: time.Millisecond},
		Exec: func(argv []string) error {
			h.execs = append(h.execs, argv)
			if len(h.fail) > 0 {
				err := h.fail[0]
				h.fail = h.fail[1:]
				return err
			}
			return nil
		},
		Start: func(argv []string) (<-chan error, error) {
			h.starts = append(h.starts, argv)
			done := make(chan error, 1)
			done <- nil
			return done, nil
		},
	}
	if mod != nil {
		mod(&o)
	}
	m := New(o)
	m = update(m, tea.WindowSizeMsg{Width: 160, Height: 30})
	return m, h
}

// drive runs cmd and every command its messages produce (breadth-first),
// feeding messages back into the model. Ticks really sleep, so tests keep
// their durations tiny.
func drive(m Model, cmd tea.Cmd) Model {
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0 && steps < 200; steps++ {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		switch msg := c().(type) {
		case nil, tea.QuitMsg, noopMsg:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		default:
			nm, next := m.Update(msg)
			m = nm.(Model)
			queue = append(queue, next)
		}
	}
	return m
}

func hit(m Model, k string) Model {
	nm, cmd := m.Update(keyMsg(k))
	return drive(nm.(Model), cmd)
}

func selectKey(t *testing.T, m Model, k string) Model {
	t.Helper()
	for i, r := range m.rows {
		if r.header == "" && r.session.Key == k {
			m.cursor, m.selectedKey = i, k
			return m
		}
	}
	t.Fatalf("no row %q", k)
	return m
}

func lastExec(h *viewerHarness) []string {
	if len(h.execs) == 0 {
		return nil
	}
	return h.execs[len(h.execs)-1]
}

func TestViewerEnterSwitchesViewer(t *testing.T) {
	m, h := newViewerTest(t, viewerSnapshot(tamC, viewerC), nil)
	if seg := ansi.Strip(m.viewerSegment()); seg != "viewer: pts/7 → [default] scratch:0.0" {
		t.Fatalf("header = %q", seg)
	}
	m = hit(selectKey(t, m, "a"), "enter")
	want := []string{"/usr/bin/tmux", "-S", sock, "switch-client", "-c", "/dev/pts/7", "-t", "$1:@2.%4"}
	if len(h.execs) != 1 || !reflect.DeepEqual(h.execs[0], want) {
		t.Fatalf("execs = %v", h.execs)
	}
	if m.vs.last != "/dev/pts/7" || m.message != "pts/7 → main:2.1" || h.fb.refreshed == 0 {
		t.Fatalf("last=%q msg=%q refreshed=%d", m.vs.last, m.message, h.fb.refreshed)
	}
	// Until a newer tmux snapshot arrives, the marker uses where tam sent it.
	if plain := ansi.Strip(m.View()); !strings.Contains(plain, "▸main:2.1") {
		t.Fatalf("marker missing:\n%s", plain)
	}
}

func TestViewerInPlaceKeyAndForcedModes(t *testing.T) {
	m, h := newViewerTest(t, viewerSnapshot(tamC, viewerC), nil)
	hit(selectKey(t, m, "a"), "i")
	if !reflect.DeepEqual(lastExec(h), []string{"tmux", "-S", sock, "switch-client", "-t", "%4"}) {
		t.Fatalf("i: %v", h.execs)
	}
	for name, mod := range map[string]func(*Options){
		"popup": func(o *Options) { o.Popup = true },
		"off":   func(o *Options) { o.Viewer.Mode = "off" },
	} {
		m, h := newViewerTest(t, viewerSnapshot(tamC, viewerC), mod)
		hit(selectKey(t, m, "a"), "enter")
		if len(h.execs) != 1 || h.execs[0][3] != "switch-client" || h.execs[0][4] != "-t" {
			t.Fatalf("%s: %v", name, h.execs)
		}
	}
	// Popup without --popup (no TMUX_PANE): in place, and the header says so.
	snap := viewerSnapshot(tamC, viewerC)
	snap.OwnPane, snap.OwnNoPane = "", true
	m, h = newViewerTest(t, snap, nil)
	hit(selectKey(t, m, "a"), "enter")
	if len(h.execs) != 1 || h.execs[0][4] != "-t" || !strings.Contains(m.viewerSegment(), "in-place") {
		t.Fatalf("no pane: %v %q", h.execs, m.viewerSegment())
	}
}

func TestViewerOwnSessionRefusedEvenWithLaunch(t *testing.T) {
	// tam runs in main (where session a is); a launch is configured.
	snap := viewerSnapshot(viewerC)
	snap.OwnPane = "%4"
	tc := tamC
	tc.SessionName, tc.SessionID, tc.WindowID, tc.PaneID = "main", "$1", "@2", "%4"
	snap.Tmux.Servers[0].Clients = append(snap.Tmux.Servers[0].Clients, tc)
	m, h := newViewerTest(t, snap, func(o *Options) { o.Viewer.Launch = []string{"term", "{attach_sh}"} })
	m = hit(selectKey(t, m, "a"), "enter")
	if len(h.execs)+len(h.starts) != 0 || !strings.Contains(m.message, `tam's tmux session "main"`) || !strings.Contains(m.message, "press i") {
		t.Fatalf("execs=%v starts=%v msg=%q", h.execs, h.starts, m.message)
	}
	// The tmux view labels tam's session.
	m = hit(m, "t")
	if plain := ansi.Strip(m.View()); !strings.Contains(plain, "session main [tam]") {
		t.Fatalf("tmux view:\n%s", plain)
	}
}

func TestViewerStalePinNeverLaunches(t *testing.T) {
	m, h := newViewerTest(t, viewerSnapshot(tamC), func(o *Options) {
		o.Viewer.Pin = "pts/7"
		o.Viewer.Launch = []string{"term", "{attach_sh}"}
	})
	if seg := ansi.Strip(m.viewerSegment()); seg != "viewer: pts/7 not attached (pinned)" {
		t.Fatalf("header = %q", seg)
	}
	for i := 0; i < 2; i++ {
		m = hit(selectKey(t, m, "a"), "enter")
	}
	if len(h.execs)+len(h.starts) != 0 || !strings.Contains(m.message, "/dev/pts/7 not attached — v to choose") {
		t.Fatalf("execs=%v starts=%v msg=%q", h.execs, h.starts, m.message)
	}
}

func TestViewerRetryOnceWhenClientMissing(t *testing.T) {
	gone := errors.New("exit status 1: can't find client: /dev/pts/7")
	m, h := newViewerTest(t, viewerSnapshot(tamC, viewerC), nil)
	h.fail = []error{gone}
	m = hit(selectKey(t, m, "a"), "enter")
	if len(h.execs) != 2 || m.vs.last != "/dev/pts/7" {
		t.Fatalf("retry: execs=%v msg=%q", h.execs, m.message)
	}
	m, h = newViewerTest(t, viewerSnapshot(tamC, viewerC), nil)
	h.fail = []error{gone, gone}
	m = hit(selectKey(t, m, "a"), "enter")
	if len(h.execs) != 2 || !strings.Contains(m.message, "can't find client") {
		t.Fatalf("give up: execs=%v msg=%q", h.execs, m.message)
	}
}

func TestViewerNoViewerModes(t *testing.T) {
	// message: nothing runs.
	m, h := newViewerTest(t, viewerSnapshot(tamC), func(o *Options) { o.Viewer.OnNoViewer = "message" })
	m = hit(selectKey(t, m, "a"), "enter")
	if len(h.execs) != 0 || !strings.Contains(m.message, "no viewer client (v to choose") {
		t.Fatalf("message: %v %q", h.execs, m.message)
	}
	// launch without a template, and inplace: today's jump.
	for _, mode := range []string{"launch", "inplace"} {
		m, h = newViewerTest(t, viewerSnapshot(tamC), func(o *Options) { o.Viewer.OnNoViewer = mode })
		m = hit(selectKey(t, m, "a"), "enter")
		if len(h.execs) != 1 || !reflect.DeepEqual(h.execs[0], []string{"tmux", "-S", sock, "switch-client", "-t", "%4"}) || m.message != "no viewer client — jumped here" {
			t.Fatalf("%s: %v %q", mode, h.execs, m.message)
		}
	}
	// Another client shares tam's session: named, nothing runs.
	shared := tamC
	shared.Name = "/dev/pts/3"
	m, h = newViewerTest(t, viewerSnapshot(tamC, shared), nil)
	if seg := ansi.Strip(m.viewerSegment()); seg != "viewer: none (1 other client shares tam's session)" {
		t.Fatalf("header = %q", seg)
	}
	m = hit(selectKey(t, m, "a"), "enter")
	if len(h.execs) != 0 || !strings.Contains(m.message, `another terminal shows tam's session "tam"`) {
		t.Fatalf("shared: %v %q", h.execs, m.message)
	}
}

func TestViewerLaunchAndAdopt(t *testing.T) {
	m, h := newViewerTest(t, viewerSnapshot(tamC), func(o *Options) {
		o.Viewer.Launch = []string{"term", "-e", "{attach_sh}"}
		o.Viewer.LaunchTimeout = time.Second
	})
	// Enter starts the launcher, the adoption poll finds nothing yet.
	m = selectKey(t, m, "a")
	nm, cmd := m.Update(keyMsg("enter"))
	m = nm.(Model)
	plan := cmd().(viewerPlanMsg)
	nm, cmd = m.Update(plan)
	m = nm.(Model)
	started := cmd().(launchStartedMsg)
	want := []string{"term", "-e", "/usr/bin/tmux -S " + sock + " attach-session -t '$1:@2.%4'"}
	if len(h.starts) != 1 || !reflect.DeepEqual(h.starts[0], want) || m.vs.pending == nil {
		t.Fatalf("starts = %v pending=%v", h.starts, m.vs.pending)
	}
	if seg := m.viewerSegment(); seg != "viewer: launching…" {
		t.Fatalf("header = %q", seg)
	}
	// A second Enter (on another session) while pending doesn't launch again.
	m = update(m, started)
	m = hit(selectKey(t, m, "e"), "enter")
	if len(h.starts) != 1 || m.vs.pending == nil || m.vs.pending.target.PaneID != "%0" {
		t.Fatalf("second enter: starts=%v pending=%+v", h.starts, m.vs.pending)
	}
	// The terminal attaches: adopted, then switched to the latest target
	// (on the other server, so a handover).
	nc := tmux.ClientInfo{Socket: sock, Name: "/dev/pts/9", SessionName: "main", SessionID: "$1", WindowID: "@2", PaneID: "%4", Created: 300}
	h.tsnap.Servers[0].Clients = append(h.tsnap.Servers[0].Clients, nc)
	m = drive(m, func() tea.Msg { return adoptTickMsg{gen: m.vs.gen} })
	if m.vs.last != "/dev/pts/9" || len(h.execs) != 1 || h.execs[0][3] != "detach-client" || h.execs[0][5] != "/dev/pts/9" {
		t.Fatalf("adopt: last=%q execs=%v msg=%q", m.vs.last, h.execs, m.message)
	}
}

func TestViewerLaunchTimeoutAndStartError(t *testing.T) {
	m, h := newViewerTest(t, viewerSnapshot(tamC), func(o *Options) {
		o.Viewer.Launch = []string{"term", "{attach_sh}"}
		o.Viewer.LaunchTimeout = 20 * time.Millisecond
	})
	m = hit(selectKey(t, m, "a"), "enter")
	if len(h.starts) != 1 || m.vs.pending != nil || !strings.Contains(m.message, "didn't attach within 20ms") {
		t.Fatalf("timeout: starts=%v msg=%q", h.starts, m.message)
	}
	m, _ = newViewerTest(t, viewerSnapshot(tamC), func(o *Options) {
		o.Viewer.Launch = []string{"wt.exe"}
		o.Start = func([]string) (<-chan error, error) {
			return nil, errors.New(`exec: "wt.exe": executable file not found in $PATH`)
		}
	})
	m = hit(selectKey(t, m, "a"), "enter")
	if m.vs.pending != nil || !strings.Contains(m.message, "launch: exec: \"wt.exe\"") {
		t.Fatalf("start error: %q", m.message)
	}
}

func TestViewerHandoverVerified(t *testing.T) {
	m, h := newViewerTest(t, viewerSnapshot(tamC, viewerC), nil)
	// Target on the other server: handover, then the client shows up there.
	m = selectKey(t, m, "e")
	moved := viewerC
	moved.Socket, moved.SessionName, moved.SessionID, moved.WindowID, moved.PaneID = otherSock, "x", "$0", "@0", "%0"
	h.tsnap.Servers[1].Clients = []tmux.ClientInfo{moved}
	m = hit(m, "enter")
	if len(h.execs) != 1 || h.execs[0][3] != "detach-client" || m.vs.pending != nil || m.message != "pts/7 → x:0.0" {
		t.Fatalf("handover: execs=%v pending=%v msg=%q", h.execs, m.vs.pending, m.message)
	}
	// The client never arrives: reported after the timeout.
	m, h = newViewerTest(t, viewerSnapshot(tamC, viewerC), nil)
	m = hit(selectKey(t, m, "e"), "enter")
	if len(h.execs) != 1 || m.vs.pending != nil || m.message != "viewer pts/7 didn't reach other" {
		t.Fatalf("lost: execs=%v msg=%q", h.execs, m.message)
	}
}

func TestViewerFollow(t *testing.T) {
	m, h := newViewerTest(t, viewerSnapshot(tamC, viewerC), func(o *Options) { o.Viewer.Follow = true })
	if !strings.Contains(ansi.Strip(m.renderHeader()), "follow") {
		t.Fatal("header should show follow")
	}
	// Two quick moves: only the last scheduled follow acts.
	m = selectKey(t, m, "e")
	nm, c1 := m.Update(keyMsg("k")) // → a
	m = nm.(Model)
	nm, c2 := m.Update(keyMsg("j")) // → e (other server: skipped)
	m = nm.(Model)
	nm, c3 := m.Update(keyMsg("k")) // → a
	m = nm.(Model)
	m = drive(drive(drive(m, c1), c2), c3)
	if len(h.execs) != 1 || h.execs[0][3] != "switch-client" || h.execs[0][7] != "$1:@2.%4" {
		t.Fatalf("follow: %v", h.execs)
	}
	// Back and forth within one poll interval: the snapshot still says the
	// viewer is on scratch (%9), but tam sent it to %4, so moving to the
	// tmux view's scratch pane switches again.
	m = hit(m, "t")
	for i, r := range m.trows {
		if r.isPane && r.pane.PaneID == "%9" {
			m.tcursor = i - 1
		}
	}
	m = hit(m, "j")
	if len(h.execs) != 2 || h.execs[1][7] != "$2:@5.%9" {
		t.Fatalf("back: %v", h.execs)
	}
	// The window row above targets the same pane, which the viewer already
	// shows: nothing runs. f turns follow off.
	m = hit(m, "k")
	if len(h.execs) != 2 {
		t.Fatalf("already there: %v", h.execs)
	}
	m = hit(m, "f")
	m = hit(m, "k")
	if m.vs.follow || len(h.execs) != 2 {
		t.Fatalf("off: %v", h.execs)
	}
}

func TestViewerPicker(t *testing.T) {
	second := viewerC
	second.Name, second.Created, second.ReadOnly = "/dev/pts/8", 50, true
	m, h := newViewerTest(t, viewerSnapshot(tamC, viewerC, second), nil)
	m = hit(m, "v")
	plain := ansi.Strip(m.View())
	if m.vs.picker == nil || !strings.Contains(plain, "pts/7") || !strings.Contains(plain, "[ro]") || strings.Contains(plain, "pts/1 ") {
		t.Fatalf("picker:\n%s", plain)
	}
	if !reflect.DeepEqual(lastExec(h), []string{"/usr/bin/tmux", "-S", sock, "display-message", "-c", "/dev/pts/7", "-d", "2000", "tam: viewer candidate 1"}) {
		t.Fatalf("flash: %v", h.execs)
	}
	m = hit(m, "j")
	if lastExec(h)[5] != "/dev/pts/8" {
		t.Fatalf("flash 2: %v", lastExec(h))
	}
	m = hit(m, "2")
	if m.vs.picker != nil || m.vs.pin != "/dev/pts/8" || !strings.HasSuffix(m.viewerSegment(), "(pinned)") {
		t.Fatalf("pin: %q %q", m.vs.pin, m.viewerSegment())
	}
	m = hit(hit(m, "v"), "a")
	if m.vs.pin != "" || m.vs.mode != "auto" {
		t.Fatal("a should unpin")
	}
	m = hit(hit(m, "v"), "x")
	if m.vs.mode != "off" || m.viewerSegment() != "viewer: off" {
		t.Fatal("x should turn viewer mode off")
	}
	n := len(h.execs)
	hit(selectKey(t, m, "a"), "enter")
	if len(h.execs) != n+1 || h.execs[n][4] != "-t" {
		t.Fatalf("off → in place: %v", h.execs[n:])
	}
}

func TestViewerHelpListsKeys(t *testing.T) {
	m, _ := newViewerTest(t, viewerSnapshot(tamC, viewerC), nil)
	m = hit(m, "?")
	plain := ansi.Strip(m.View())
	for _, want := range []string{"jump here", "choose the viewer", "follow"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("help missing %q", want)
		}
	}
}

func TestViewerNoLaunchWhileHandoverPending(t *testing.T) {
	m, h := newViewerTest(t, viewerSnapshot(tamC), func(o *Options) { o.Viewer.Launch = []string{"term", "{attach_sh}"} })
	m.vs.gen++
	m.vs.pending = &pendingViewer{kind: "handover", gen: m.vs.gen, socket: otherSock, client: "/dev/pts/7", deadline: time.Now().Add(time.Hour)}
	nm, cmd := m.Update(keyMsg("enter"))
	m = nm.(Model)
	nm, _ = m.Update(cmd())
	m = nm.(Model)
	if len(h.starts) != 0 || !strings.Contains(m.message, "still moving") {
		t.Fatalf("starts=%v msg=%q", h.starts, m.message)
	}
}
