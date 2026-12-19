package ui

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sergenikov/tam/internal/state"
	"github.com/sergenikov/tam/internal/textutil"
	"github.com/sergenikov/tam/internal/tmux"
)

// ViewerOptions configures viewer mode: Enter drives another tmux client
// (the viewer) instead of tam's own terminal.
type ViewerOptions struct {
	Mode           string // auto | off ("" = auto)
	Pin            string // client name pinned with --viewer
	OnNoViewer     string // launch | inplace | message ("" = launch)
	Launch         []string
	LaunchTimeout  time.Duration
	Follow         bool
	FollowDebounce time.Duration
	IncludeControl bool
}

// Polling for a launched or handed-over viewer (vars so tests can shorten them).
var (
	adoptInterval   = 250 * time.Millisecond
	handoverTimeout = 2 * time.Second
)

// viewerState is the viewer part of the model.
type viewerState struct {
	mode      string // auto | off
	pin       string
	last      string // client last switched, handed over or adopted
	follow    bool
	followSeq int
	moved     bool // an explicit cursor move happened in this update
	sent      *sentTo
	pending   *pendingViewer
	gen       int
	picker    *pickerState
}

// sentTo remembers where tam last sent a viewer, until a tmux snapshot
// taken after that arrives.
type sentTo struct {
	client, socket, pane string
	at                   time.Time
}

// pendingViewer is a launched terminal being adopted, or a handover being
// verified.
type pendingViewer struct {
	kind     string // "launch" | "handover"
	gen      int
	socket   string          // server polled for the client
	client   string          // handover: the client expected on socket
	before   map[string]bool // launch: clients on socket before the launch
	launched tmux.Pane       // launch: where the terminal was sent
	target   tmux.Pane       // latest requested target
	loc      string          // handover: location for the footer
	deadline time.Time
}

type pickerState struct {
	cursor int
	cands  []tmux.ClientInfo
}

// Messages.
type viewerPlanMsg struct {
	dec     tmux.Decision
	target  tmux.Pane
	snap    tmux.Snapshot
	retried bool
}
type viewerDoneMsg struct {
	dec     tmux.Decision
	target  tmux.Pane
	err     error
	follow  bool
	retried bool
}
type launchStartedMsg struct {
	gen  int
	done <-chan error
	err  error
}
type launchExitMsg struct {
	gen int
	err error
}
type adoptTickMsg struct{ gen int }
type adoptResultMsg struct {
	gen  int
	snap tmux.Snapshot
}
type followMsg struct{ seq int }
type noopMsg struct{}

func newViewerState(o ViewerOptions) viewerState {
	mode := o.Mode
	if mode == "" {
		mode = "auto"
	}
	return viewerState{mode: mode, pin: tmux.NormalizeClient(o.Pin), follow: o.Follow}
}

func (m Model) own() tmux.Own {
	return tmux.Own{Socket: m.snap.OwnSocket, PaneID: m.snap.OwnPane, NoPane: m.snap.OwnNoPane}
}

func (m Model) selection() tmux.Selection {
	return tmux.Selection{Pin: m.vs.pin, Last: m.vs.last, IncludeControl: m.o.Viewer.IncludeControl}
}

// viewerForced reports why Enter jumps in place regardless of mode.
func (m Model) viewerForced() string {
	switch {
	case !tmux.Supported():
		return "tmux not available"
	case m.o.Popup:
		return "in-place (popup)"
	case m.snap.OwnNoPane:
		return "in-place (popup)"
	}
	return ""
}

// viewerActive reports whether Enter drives a viewer.
func (m Model) viewerActive() bool { return m.viewerForced() == "" && m.vs.mode == "auto" }

// pick chooses the viewer from the current snapshot.
func (m Model) pick() tmux.Pick {
	return tmux.PickViewer(m.snap.Tmux, m.own().View(m.snap.Tmux), m.selection())
}

// viewerPane is where the current viewer is: the remembered destination of
// tam's last switch until a newer tmux snapshot arrives, else the snapshot.
func (m Model) viewerPane(c tmux.ClientInfo) (socket, pane string) {
	if s := m.vs.sent; s != nil && s.client == c.Name && !m.snap.Tmux.At.After(s.at) {
		return s.socket, s.pane
	}
	return c.Socket, c.PaneID
}

func (m Model) tmuxPath() string {
	if m.o.TmuxPath != "" {
		return m.o.TmuxPath
	}
	return m.o.TmuxBinary
}

func (m Model) onNoViewer() string {
	if m.o.Viewer.OnNoViewer == "" {
		return "launch"
	}
	return m.o.Viewer.OnNoViewer
}

// knownSockets is every socket in the current snapshot plus extra.
func (m Model) knownSockets(extra ...string) []string {
	var socks []string
	for _, s := range m.snap.Tmux.Servers {
		socks = append(socks, s.Socket)
	}
	if m.snap.OwnSocket != "" {
		socks = append(socks, m.snap.OwnSocket)
	}
	return append(socks, extra...)
}

// jumpPrimary is Enter: the viewer when viewer mode applies, else in place.
func (m *Model) jumpPrimary() tea.Cmd {
	t, ok := m.selectedTarget(false)
	if !ok {
		return nil
	}
	if !m.viewerActive() {
		return m.jumpInPlace(t)
	}
	return m.jumpViewer(t, false)
}

// switchable returns a check for the list's switch marker: whether Enter on
// a session would switch a terminal to it from where tam runs now. It makes
// the same decision as jumpPrimary/handleViewerPlan, on the current
// snapshot. In place (popup, viewer mode off, no TMUX_PANE) every session
// with a pane qualifies; with a viewer, targets in tam's own session, a
// stale pin, a shared session and on_no_viewer = "message" don't.
func (m Model) switchable() func(state.Session) bool {
	if !m.viewerActive() {
		return func(s state.Session) bool { return s.Tmux != nil }
	}
	dc := tmux.NewDecider(m.snap.Tmux, m.own(), m.selection(), m.tmuxPath())
	pending, onNone := m.vs.pending, m.onNoViewer()
	return func(s state.Session) bool {
		if s.Tmux == nil {
			return false
		}
		switch dc.Decide(s.Tmux.Pane()).Kind {
		case tmux.DecideSwitch, tmux.DecideHandover:
			return true
		case tmux.DecideNone:
			if pending != nil {
				// A launch in progress takes the new target; a handover
				// in progress refuses.
				return pending.kind == "launch"
			}
			// launch opens a terminal at it; inplace (or launch with no
			// command) jumps tam's own terminal there.
			return onNone != "message"
		}
		return false
	}
}

// jumpViewer refreshes every known server, then decides (own-session check,
// viewer choice, plan) against the fresh tables.
func (m *Model) jumpViewer(t tmux.Pane, retried bool) tea.Cmd {
	lister := m.o.Tmux
	socks := m.knownSockets(t.Socket)
	cur := m.snap.Tmux
	own, sel, path := m.own(), m.selection(), m.tmuxPath()
	return func() tea.Msg {
		snap := cur
		if lister != nil {
			snap = lister.Snapshot(context.Background(), socks)
		}
		p, ok := snap.FindPane(t.Socket, t.PaneID)
		if !ok {
			return jumpPlanMsg{err: fmt.Errorf("pane %s no longer exists", t.PaneID)}
		}
		return viewerPlanMsg{dec: tmux.Decide(snap, own, sel, p, path), target: p, snap: snap, retried: retried}
	}
}

func (m *Model) handleViewerPlan(msg viewerPlanMsg) tea.Cmd {
	dec := msg.dec
	switch dec.Kind {
	case tmux.DecideSwitch, tmux.DecideHandover:
		return m.runViewer(dec, msg.target, false, msg.retried)
	case tmux.DecideOwnSession:
		m.setMessage(dec.Message + ", or press i to jump here")
	case tmux.DecidePinMissing, tmux.DecidePinOwn:
		m.setMessage(dec.Message + " — v to choose")
	case tmux.DecideShared:
		m.setMessage(dec.Message)
	case tmux.DecideNone:
		if p := m.vs.pending; p != nil {
			// A launched terminal is coming, or the viewer is between
			// servers: don't launch another one.
			if p.kind == "launch" {
				p.target = msg.target
				m.setMessage("waiting for the launched terminal…")
			} else {
				m.setMessage("the viewer is still moving to another server")
			}
			return nil
		}
		switch m.onNoViewer() {
		case "message":
			m.setMessage("no viewer client (v to choose, set [viewer] launch to open one)")
			return nil
		case "launch":
			if len(m.o.Viewer.Launch) > 0 {
				return m.startLaunch(dec, msg.target, msg.snap)
			}
		}
		m.setMessage("no viewer client — jumped here")
		return m.handlePlan(jumpPlanMsg{plan: tmux.PlanJump(m.o.TmuxBinary, m.snap.OwnSocket, msg.target)})
	}
	return nil
}

func (m *Model) runViewer(dec tmux.Decision, target tmux.Pane, follow, retried bool) tea.Cmd {
	run := m.o.Exec
	return func() tea.Msg {
		return viewerDoneMsg{dec: dec, target: target, err: run(dec.Plan.Argv), follow: follow, retried: retried}
	}
}

func (m *Model) handleViewerDone(msg viewerDoneMsg) tea.Cmd {
	if msg.err != nil {
		if !msg.follow && !msg.retried && tmux.IsClientMissing(msg.err) {
			return m.jumpViewer(msg.target, true)
		}
		m.setMessage("viewer: " + msg.err.Error())
		m.refreshTmux()
		return nil
	}
	v, t := msg.dec.Viewer, msg.dec.Target
	m.vs.last = v.Name
	loc := targetLoc(msg.target, t)
	if msg.dec.Kind == tmux.DecideHandover {
		m.vs.gen++
		m.vs.pending = &pendingViewer{kind: "handover", gen: m.vs.gen, socket: t.Socket, client: v.Name,
			target: msg.target, loc: loc, deadline: time.Now().Add(handoverTimeout)}
		return m.adoptTick()
	}
	m.vs.sent = &sentTo{client: v.Name, socket: t.Socket, pane: t.PaneID, at: time.Now()}
	if !msg.follow {
		m.setMessage(tmux.ShortClient(v.Name) + " → " + loc)
	}
	m.refreshTmux()
	return nil
}

func targetLoc(p tmux.Pane, t tmux.Target) string {
	name := t.SessionName
	if name == "" {
		name = p.SessionName
	}
	return fmt.Sprintf("%s:%d.%d", textutil.Sanitize(name), p.WindowIndex, p.PaneIndex)
}

func (m *Model) refreshTmux() {
	if m.o.Store != nil {
		m.o.Store.RefreshTmux()
	}
}

// --- launch and adoption ---

func (m *Model) startLaunch(dec tmux.Decision, target tmux.Pane, snap tmux.Snapshot) tea.Cmd {
	argv, err := tmux.LaunchArgv(m.o.Viewer.Launch, tmux.LaunchVars{
		Tmux: m.tmuxPath(), Socket: dec.Target.Socket, Target: dec.Target.String(), Distro: os.Getenv("WSL_DISTRO_NAME"),
	})
	if err != nil {
		m.setMessage("launch: " + err.Error())
		return nil
	}
	before := map[string]bool{}
	for _, c := range snap.Clients() {
		if c.Socket == dec.Target.Socket {
			before[c.Name] = true
		}
	}
	timeout := m.o.Viewer.LaunchTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	m.vs.gen++
	gen := m.vs.gen
	m.vs.pending = &pendingViewer{kind: "launch", gen: gen, socket: dec.Target.Socket, before: before,
		launched: target, target: target, deadline: time.Now().Add(timeout)}
	start := m.o.Start
	return func() tea.Msg {
		done, err := start(argv)
		return launchStartedMsg{gen: gen, done: done, err: err}
	}
}

func (m *Model) handleLaunchStarted(msg launchStartedMsg) tea.Cmd {
	p := m.vs.pending
	if p == nil || p.gen != msg.gen {
		return nil
	}
	if msg.err != nil {
		m.vs.pending = nil
		m.setMessage("launch: " + msg.err.Error())
		return nil
	}
	gen, done := msg.gen, msg.done
	wait := func() tea.Msg {
		if done == nil {
			return nil
		}
		return launchExitMsg{gen: gen, err: <-done}
	}
	return tea.Batch(wait, m.adoptTick())
}

func (m *Model) handleLaunchExit(msg launchExitMsg) {
	p := m.vs.pending
	if msg.err == nil || p == nil || p.gen != msg.gen || p.kind != "launch" {
		return
	}
	m.vs.pending = nil
	m.setMessage("launch: " + msg.err.Error())
}

func (m *Model) adoptTick() tea.Cmd {
	gen := m.vs.gen
	return tea.Tick(adoptInterval, func(time.Time) tea.Msg { return adoptTickMsg{gen: gen} })
}

func (m *Model) handleAdoptTick(msg adoptTickMsg) tea.Cmd {
	p := m.vs.pending
	if p == nil || p.gen != msg.gen {
		return nil
	}
	if time.Now().After(p.deadline) {
		m.vs.pending = nil
		if p.kind == "launch" {
			timeout := m.o.Viewer.LaunchTimeout
			if timeout <= 0 {
				timeout = 10 * time.Second
			}
			m.setMessage(fmt.Sprintf("launched terminal didn't attach within %s", timeout))
		} else {
			m.setMessage(fmt.Sprintf("viewer %s didn't reach %s", tmux.ShortClient(p.client), tmux.SocketBase(p.socket)))
		}
		m.refreshTmux()
		return nil
	}
	lister, sock, gen, cur := m.o.Tmux, p.socket, p.gen, m.snap.Tmux
	return func() tea.Msg {
		snap := cur
		if lister != nil {
			snap = lister.Snapshot(context.Background(), []string{sock})
		}
		return adoptResultMsg{gen: gen, snap: snap}
	}
}

func (m *Model) handleAdoptResult(msg adoptResultMsg) tea.Cmd {
	p := m.vs.pending
	if p == nil || p.gen != msg.gen {
		return nil
	}
	var found *tmux.ClientInfo
	for _, c := range tmux.Candidates(msg.snap, m.own().View(msg.snap), true) {
		if c.Socket != p.socket {
			continue
		}
		if (p.kind == "handover" && c.Name == p.client) || (p.kind == "launch" && !p.before[c.Name]) {
			c := c
			found = &c
			break // newest first
		}
	}
	if found == nil {
		return m.adoptTick()
	}
	m.vs.pending = nil
	m.vs.last = found.Name
	m.refreshTmux()
	if p.kind == "handover" {
		m.vs.sent = &sentTo{client: found.Name, socket: p.socket, pane: p.target.PaneID, at: time.Now()}
		m.setMessage(tmux.ShortClient(found.Name) + " → " + p.loc)
		return nil
	}
	m.vs.sent = &sentTo{client: found.Name, socket: p.socket, pane: p.launched.PaneID, at: time.Now()}
	m.setMessage("viewer " + tmux.ShortClient(found.Name) + " attached")
	if p.target.Socket != p.launched.Socket || p.target.PaneID != p.launched.PaneID {
		return m.jumpViewer(p.target, false)
	}
	return nil
}

// --- follow ---

// followMoved schedules a follow switch after an explicit cursor move.
func (m *Model) followMoved() tea.Cmd {
	if !m.vs.moved {
		return nil
	}
	m.vs.moved = false
	if !m.vs.follow || !m.viewerActive() {
		return nil
	}
	m.vs.followSeq++
	seq := m.vs.followSeq
	d := m.o.Viewer.FollowDebounce
	if d <= 0 {
		d = 250 * time.Millisecond
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return followMsg{seq: seq} })
}

// handleFollow switches the viewer to the selection after the cursor
// rested. It uses the current snapshot, never launches, hands over or
// retries, and skips silently when there is nothing to do.
func (m *Model) handleFollow(msg followMsg) tea.Cmd {
	if msg.seq != m.vs.followSeq || !m.vs.follow || !m.viewerActive() {
		return nil
	}
	t, ok := m.selectedTarget(true)
	if !ok {
		return nil
	}
	dec := tmux.Decide(m.snap.Tmux, m.own(), m.selection(), t, m.tmuxPath())
	if dec.Kind != tmux.DecideSwitch {
		return nil
	}
	if sock, pane := m.viewerPane(dec.Viewer); sock == dec.Target.Socket && pane == dec.Target.PaneID {
		return nil
	}
	return m.runViewer(dec, t, true, false)
}

// --- keys ---

// handleViewerKey handles i, v and f. ok is false for other keys.
func (m *Model) handleViewerKey(key string) (tea.Cmd, bool) {
	switch key {
	case "i", "v", "f":
	default:
		return nil, false
	}
	if !tmux.Supported() {
		m.setMessage("tmux not available")
		return nil, true
	}
	switch key {
	case "i":
		if t, ok := m.selectedTarget(false); ok {
			return m.jumpInPlace(t), true
		}
	case "v":
		return m.openPicker(), true
	case "f":
		m.vs.follow = !m.vs.follow
		switch {
		case !m.vs.follow:
			m.setMessage("follow off")
		case !m.viewerActive():
			m.setMessage("follow on (no effect while viewer mode is off)")
		default:
			m.setMessage("follow on: the viewer follows the cursor")
		}
	}
	return nil, true
}

func (m *Model) openPicker() tea.Cmd {
	cands := tmux.Candidates(m.snap.Tmux, m.own().View(m.snap.Tmux), true)
	ps := &pickerState{cands: cands}
	if pk := m.pick(); pk.OK {
		for i, c := range cands {
			if c.Name == pk.Client.Name {
				ps.cursor = i
			}
		}
	}
	m.vs.picker = ps
	return m.flash()
}

// flash labels the highlighted candidate's terminal for two seconds.
func (m *Model) flash() tea.Cmd {
	ps := m.vs.picker
	if ps == nil || ps.cursor >= len(ps.cands) {
		return nil
	}
	c := ps.cands[ps.cursor]
	argv := []string{m.tmuxPath(), "-S", c.Socket, "display-message", "-c", c.Name, "-d", "2000",
		"tam: viewer candidate " + strconv.Itoa(ps.cursor+1)}
	run := m.o.Exec
	return func() tea.Msg { _ = run(argv); return noopMsg{} }
}

func (m *Model) handlePickerKey(key string) tea.Cmd {
	ps := m.vs.picker
	pinAt := func(i int) {
		if i < 0 || i >= len(ps.cands) {
			return
		}
		m.vs.pin = ps.cands[i].Name
		m.vs.mode = "auto"
		m.vs.picker = nil
		m.setMessage("viewer pinned: " + tmux.ShortClient(m.vs.pin))
	}
	switch key {
	case "j", "down":
		if ps.cursor < len(ps.cands)-1 {
			ps.cursor++
			return m.flash()
		}
	case "k", "up":
		if ps.cursor > 0 {
			ps.cursor--
			return m.flash()
		}
	case "enter":
		pinAt(ps.cursor)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		pinAt(int(key[0] - '1'))
	case "a":
		m.vs.pin, m.vs.mode, m.vs.picker = "", "auto", nil
		m.setMessage("viewer: auto")
	case "x":
		m.vs.mode, m.vs.picker = "off", nil
		m.setMessage("viewer mode off: Enter jumps in place (v, a turns it back on)")
	case "n":
		m.vs.picker = nil
		if len(m.o.Viewer.Launch) == 0 {
			m.setMessage("set [viewer] launch in the config to open a terminal")
			return nil
		}
		t, ok := m.selectedTarget(false)
		if !ok {
			return nil
		}
		dec := tmux.Decide(m.snap.Tmux, m.own(), tmux.Selection{}, t, m.tmuxPath())
		if dec.Kind == tmux.DecideOwnSession {
			m.setMessage(dec.Message)
			return nil
		}
		m.vs.pin = ""
		return m.startLaunch(dec, t, m.snap.Tmux)
	case "esc", "v", "q":
		m.vs.picker = nil
	}
	return nil
}
