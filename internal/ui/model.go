// Package ui is tam's Bubble Tea terminal interface: the sessions list,
// detail pane, tmux tree view, filtering, sorting and jumping.
package ui

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/sergenikov/tam/internal/state"
	"github.com/sergenikov/tam/internal/tmux"
)

// Backend is what the UI needs from the state store.
type Backend interface {
	Updates() <-chan state.Snapshot
	Resummarize(key string)
	SetVisible(keys []string)
	SetFocused(bool)
	RefreshTmux()
}

// PaneLister refreshes a pane table right before a jump.
type PaneLister interface {
	Snapshot(ctx context.Context, sockets []string) tmux.Snapshot
}

// Options configures the model.
type Options struct {
	Store  Backend
	First  state.Snapshot
	Popup  bool
	ShowBg bool
	// SummaryLines is how many wrapped summary lines every session row
	// reserves under its title (0 = one-line rows).
	SummaryLines int
	// Glyphs picks the switch marker: "emoji" (💻, default) or "text" (>_).
	Glyphs     string
	TmuxBinary string
	// TmuxPath is the absolute tmux path used in viewer commands (the
	// viewer's PATH may differ); resolved from TmuxBinary when empty.
	TmuxPath string
	Tmux     PaneLister
	Viewer   ViewerOptions
	Logger   *slog.Logger
	// Exec runs non-interactive jump commands (tests substitute it).
	Exec func(argv []string) error
	// Start launches a detached process (the viewer launch command).
	Start func(argv []string) (<-chan error, error)
}

type viewKind int

const (
	viewSessions viewKind = iota
	viewTmux
)

// Sort modes cycled by `s`. started (the default) is stable: rows move only
// when a session above them ends.
const (
	sortStarted = iota
	sortStatus
	sortActivity
	sortProject
	sortTmux
	sortModes
)

var sortNames = []string{"started", "status", "activity", "project", "tmux"}

type row struct {
	header  string // group header (not selectable) when non-empty
	session state.Session
}

type tmuxRow struct {
	depth  int
	text   string
	pane   *tmux.Pane // target when Enter is pressed
	isPane bool
	srv    string
	sessID string // session rows: the session id
}

// Model is the Bubble Tea model.
type Model struct {
	o    Options
	snap state.Snapshot
	now  time.Time

	width, height int

	view       viewKind
	showDetail bool
	showHelp   bool
	filtering  bool
	filter     *lineInput
	sortMode   int
	group      bool
	showBg     bool
	focused    bool

	rows   []row
	cursor int
	offset int

	trows   []tmuxRow
	tcursor int
	toffset int

	selectedKey string
	// lostKey is a selected session that vanished from the snapshot; it
	// gets the cursor back if it reappears before the next explicit move.
	lostKey  string
	pendingG bool
	frame    int
	ticking  bool

	message   string
	messageAt time.Time
	confirm   *tmux.JumpPlan

	lastClick    time.Time
	lastClickRow int    // tmux view
	lastClickKey string // sessions view: double-clicks compare sessions, not row indexes

	lastVisible string
	exitMsg     string

	vs viewerState
}

// New builds the model from the first snapshot.
func New(o Options) Model {
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.TmuxBinary == "" {
		o.TmuxBinary = "tmux"
	}
	if o.TmuxPath == "" {
		o.TmuxPath = o.TmuxBinary
		if p, err := exec.LookPath(o.TmuxBinary); err == nil {
			if abs, err := filepath.Abs(p); err == nil {
				o.TmuxPath = abs
			}
		}
	}
	if o.Start == nil {
		o.Start = tmux.StartDetached
	}
	if o.Exec == nil {
		o.Exec = func(argv []string) error {
			out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
			if err != nil {
				return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
			}
			return nil
		}
	}
	m := Model{
		o:       o,
		snap:    o.First,
		now:     time.Now(),
		width:   80,
		height:  24,
		filter:  &lineInput{},
		showBg:  o.ShowBg,
		focused: true,
		vs:      newViewerState(o.Viewer),
	}
	m.rebuild()
	return m
}

// ExitMessage is printed after the program exits (e.g. a failed jump).
func (m Model) ExitMessage() string { return m.exitMsg }

// Messages.

type snapshotMsg state.Snapshot
type tickMsg struct{}
type jumpPlanMsg struct {
	plan tmux.JumpPlan
	err  error
}
type jumpDoneMsg struct {
	kind string
	err  error
}

func waitSnapshot(ch <-chan state.Snapshot) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		s, ok := <-ch
		if !ok {
			return nil
		}
		return snapshotMsg(s)
	}
}

func tick() tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

// Init starts listening for snapshots.
func (m Model) Init() tea.Cmd {
	if m.o.Store == nil {
		return nil
	}
	return waitSnapshot(m.o.Store.Updates())
}

// Update handles messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clampScroll()
	case tea.FocusMsg:
		m.focused = true
		if m.o.Store != nil {
			m.o.Store.SetFocused(true)
		}
	case tea.BlurMsg:
		m.focused = false
		if m.o.Store != nil {
			m.o.Store.SetFocused(false)
		}
	case snapshotMsg:
		m.snap = state.Snapshot(msg)
		m.now = time.Now()
		m.rebuild()
		if m.o.Store != nil {
			cmds = append(cmds, waitSnapshot(m.o.Store.Updates()))
		}
	case tickMsg:
		m.ticking = false
		m.frame++
		m.now = time.Now()
	case jumpPlanMsg:
		cmds = append(cmds, m.handlePlan(msg))
	case viewerPlanMsg:
		cmds = append(cmds, m.handleViewerPlan(msg))
	case viewerDoneMsg:
		cmds = append(cmds, m.handleViewerDone(msg))
	case launchStartedMsg:
		cmds = append(cmds, m.handleLaunchStarted(msg))
	case launchExitMsg:
		m.handleLaunchExit(msg)
	case adoptTickMsg:
		cmds = append(cmds, m.handleAdoptTick(msg))
	case adoptResultMsg:
		cmds = append(cmds, m.handleAdoptResult(msg))
	case followMsg:
		cmds = append(cmds, m.handleFollow(msg))
	case jumpDoneMsg:
		if msg.err != nil {
			m.setMessage("jump failed: " + msg.err.Error())
			if m.o.Store != nil {
				m.o.Store.RefreshTmux()
			}
		} else if m.o.Popup {
			return m, tea.Quit
		}
	case tea.MouseMsg:
		cmds = append(cmds, m.handleMouse(msg))
		cmds = append(cmds, m.followMoved())
	case tea.KeyMsg:
		model, cmd := m.handleKey(msg)
		m = model
		cmds = append(cmds, cmd, m.followMoved())
	}
	m.syncVisible()
	if !m.ticking && m.needsSpinner() {
		m.ticking = true
		cmds = append(cmds, tick())
	}
	return m, tea.Batch(cmds...)
}

func (m *Model) setMessage(s string) {
	m.message = s
	m.messageAt = time.Now()
}

func (m Model) needsSpinner() bool {
	if !m.focused || m.view != viewSessions {
		return false
	}
	start, end := m.visibleRange()
	for i := start; i < end && i < len(m.rows); i++ {
		if m.rows[i].header == "" && m.rows[i].session.Status == state.Working {
			return true
		}
	}
	return false
}

// syncVisible tells the store which sessions are on screen.
func (m *Model) syncVisible() {
	if m.o.Store == nil {
		return
	}
	start, end := m.visibleRange()
	var keys []string
	for i := start; i < end && i < len(m.rows); i++ {
		if m.rows[i].header == "" {
			keys = append(keys, m.rows[i].session.Key)
		}
	}
	sig := strings.Join(keys, ",")
	if sig != m.lastVisible {
		m.lastVisible = sig
		m.o.Store.SetVisible(keys)
	}
}

// keyMap holds the bindings; help text is generated from it.
type keyMap struct {
	Up, Down, Top, Bottom, Jump, Here, Viewer, Follow, Filter, Sort, Group, Tmux, Detail, Resum, Bg, Help, Quit, Mouse key.Binding
}

var keys = keyMap{
	Up:     key.NewBinding(key.WithKeys("k", "up"), key.WithHelp("k/↑", "move up")),
	Down:   key.NewBinding(key.WithKeys("j", "down"), key.WithHelp("j/↓", "move down")),
	Top:    key.NewBinding(key.WithKeys("g"), key.WithHelp("g g", "top")),
	Bottom: key.NewBinding(key.WithKeys("G", "end"), key.WithHelp("G", "bottom")),
	Jump:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "show the session's tmux pane in the viewer terminal (else jump here)")),
	Here:   key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "jump here, in tam's own terminal")),
	Viewer: key.NewBinding(key.WithKeys("v"), key.WithHelp("v", "choose the viewer terminal (pin, auto, off, launch)")),
	Follow: key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "follow: the viewer follows the cursor")),
	Filter: key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter (fuzzy: title, summary, project, branch, tmux); esc clears")),
	Sort:   key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "cycle sort: started / status / activity / project / tmux")),
	Group:  key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "group by tmux session")),
	Tmux:   key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "tmux view (all sessions, windows, panes)")),
	Detail: key.NewBinding(key.WithKeys("d", "tab"), key.WithHelp("d/tab", "details")),
	Resum:  key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "re-summarize the selected session")),
	Bg:     key.NewBinding(key.WithKeys("b"), key.WithHelp("b", "show/hide background sessions")),
	Help:   key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
	Quit:   key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q/ctrl+c", "quit")),
	Mouse:  key.NewBinding(key.WithKeys(), key.WithHelp("mouse", "click selects, double-click jumps, wheel scrolls")),
}

func (k keyMap) all() []key.Binding {
	return []key.Binding{k.Up, k.Down, k.Top, k.Bottom, k.Jump, k.Here, k.Viewer, k.Follow, k.Filter, k.Sort, k.Group, k.Tmux, k.Detail, k.Resum, k.Bg, k.Help, k.Quit, k.Mouse}
}

func (m Model) handleKey(k tea.KeyMsg) (Model, tea.Cmd) {
	key := k.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if m.confirm != nil {
		plan := *m.confirm
		m.confirm = nil
		if key == "y" || key == "Y" || key == "enter" {
			return m, m.runPlan(plan)
		}
		m.setMessage("jump cancelled")
		return m, nil
	}
	if m.vs.picker != nil {
		return m, m.handlePickerKey(key)
	}
	if m.filtering {
		switch key {
		case "esc":
			m.filtering = false
			m.filter.SetValue("")
			m.filter.Blur()
			m.rebuild()
			return m, nil
		case "enter":
			m.filtering = false
			m.filter.Blur()
			return m, nil
		case "up", "down", "ctrl+n", "ctrl+p":
			if key == "up" || key == "ctrl+p" {
				m.move(-1)
			} else {
				m.move(1)
			}
			return m, nil
		}
		m.filter.Update(k)
		m.rebuild()
		return m, nil
	}
	if m.showHelp {
		if key == "?" || key == "esc" || key == "q" {
			m.showHelp = false
		}
		return m, nil
	}
	if key != "g" {
		m.pendingG = false
	}
	if cmd, ok := m.handleViewerKey(key); ok {
		m.clampScroll()
		return m, cmd
	}
	switch key {
	case "q":
		return m, tea.Quit
	case "esc":
		switch {
		case m.filter.Value() != "":
			m.filter.SetValue("")
			m.rebuild()
		case m.showDetail:
			m.showDetail = false
		case m.view == viewTmux:
			m.view = viewSessions
		}
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	case "pgdown", "ctrl+d":
		m.move(m.pageSize())
	case "pgup", "ctrl+u":
		m.move(-m.pageSize())
	case "home":
		m.moveTo(0)
	case "g":
		if m.pendingG {
			m.pendingG = false
			m.moveTo(0)
		} else {
			m.pendingG = true
		}
	case "G", "end":
		m.moveTo(1 << 30)
	case "enter":
		return m, m.jumpPrimary()
	case "/":
		if m.view == viewSessions {
			m.filtering = true
			m.filter.Focus()
			return m, nil
		}
	case "s":
		m.sortMode = (m.sortMode + 1) % sortModes
		m.rebuild()
		m.setMessage("sort: " + sortNames[m.sortMode])
	case "o":
		m.group = !m.group
		m.rebuild()
	case "t":
		if m.view == viewTmux {
			m.view = viewSessions
		} else {
			m.view = viewTmux
			m.rebuild()
		}
	case "d", "tab":
		m.showDetail = !m.showDetail
	case "r":
		if s, ok := m.selected(); ok && m.o.Store != nil {
			m.o.Store.Resummarize(s.Key)
			m.setMessage("re-summarizing " + s.Title)
		}
	case "b":
		m.showBg = !m.showBg
		m.rebuild()
		if m.showBg {
			m.setMessage("showing background sessions")
		} else {
			m.setMessage("hiding background sessions")
		}
	case "?":
		m.showHelp = true
	}
	m.clampScroll()
	return m, nil
}

// pageSize is the number of rows fully visible from the current offset.
func (m *Model) pageSize() int {
	if m.view == viewTmux {
		return max(1, m.listHeight())
	}
	start, end := m.visibleRange()
	return max(1, end-start)
}

// selected returns the session under the cursor (sessions view).
func (m Model) selected() (state.Session, bool) {
	if m.view != viewSessions || m.cursor < 0 || m.cursor >= len(m.rows) || m.rows[m.cursor].header != "" {
		return state.Session{}, false
	}
	return m.rows[m.cursor].session, true
}

func (m *Model) move(d int) {
	m.vs.moved = true
	if m.view == viewTmux {
		m.tcursor = clamp(m.tcursor+d, 0, len(m.trows)-1)
		m.clampScroll()
		return
	}
	if len(m.rows) == 0 {
		return
	}
	m.lostKey = ""
	c := clamp(m.cursor+d, 0, len(m.rows)-1)
	// Skip group headers in the direction of travel.
	step := 1
	if d < 0 {
		step = -1
	}
	for c >= 0 && c < len(m.rows) && m.rows[c].header != "" {
		c += step
	}
	if c < 0 || c >= len(m.rows) {
		return
	}
	m.cursor = c
	m.selectedKey = m.rows[c].session.Key
	m.clampScroll()
}

func (m *Model) moveTo(i int) {
	m.vs.moved = true
	if m.view == viewTmux {
		m.tcursor = clamp(i, 0, len(m.trows)-1)
		m.clampScroll()
		return
	}
	if len(m.rows) == 0 {
		return
	}
	m.lostKey = ""
	i = clamp(i, 0, len(m.rows)-1)
	if m.rows[i].header != "" {
		if i == 0 {
			m.cursor = -1
			m.move(1)
			return
		}
		m.cursor = i + 1
		m.move(-1)
		return
	}
	m.cursor = i
	m.selectedKey = m.rows[i].session.Key
	m.clampScroll()
}

func clamp(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// rebuild recomputes rows from the snapshot, filter, sort and grouping,
// keeping the selection on the same session and, as far as whole rows
// allow, that session on the same screen line.
func (m *Model) rebuild() {
	prevLine := -1
	if m.view == viewSessions && m.cursor >= 0 && m.cursor < len(m.rows) {
		if start, end := m.visibleRange(); m.cursor >= start && m.cursor < end {
			prevLine = m.linesBetween(start, m.cursor)
		}
	}
	prevCursor := m.cursor
	var ss []state.Session
	q := strings.TrimSpace(m.filter.Value())
	for _, s := range m.snap.Sessions {
		if !m.showBg && s.IsBg() {
			continue
		}
		if q != "" && !matches(q, s) {
			continue
		}
		ss = append(ss, s)
	}
	sortSessions(ss, m.sortMode)
	m.rows = m.rows[:0]
	if m.group {
		groups := map[string][]state.Session{}
		var order []string
		for _, s := range ss {
			g := "not in tmux"
			if s.Tmux != nil {
				g = "tmux: " + s.Tmux.SessionName
				if len(m.snap.Tmux.Servers) > 1 {
					g += "  (" + s.Tmux.Socket + ")"
				}
			}
			if _, ok := groups[g]; !ok {
				order = append(order, g)
			}
			groups[g] = append(groups[g], s)
		}
		sort.SliceStable(order, func(i, j int) bool {
			if (order[i] == "not in tmux") != (order[j] == "not in tmux") {
				return order[j] == "not in tmux"
			}
			return order[i] < order[j]
		})
		for _, g := range order {
			m.rows = append(m.rows, row{header: g})
			for _, s := range groups[g] {
				m.rows = append(m.rows, row{session: s})
			}
		}
	} else {
		for _, s := range ss {
			m.rows = append(m.rows, row{session: s})
		}
	}
	m.restoreSelection(prevCursor)
	m.buildTmuxRows()
	if prevLine >= 0 {
		m.offset = m.offsetFor(m.cursor, prevLine)
	}
	m.clampScroll()
}

// restoreSelection puts the cursor back on the selected session. If that
// session ended (it's gone from the snapshot, not just filtered or hidden),
// the cursor takes the row now at its old index, and the ended session is
// remembered in case it comes back (a session file briefly unreadable).
func (m *Model) restoreSelection(prevCursor int) {
	rowOf := func(key string) int {
		for i, r := range m.rows {
			if key != "" && r.header == "" && r.session.Key == key {
				return i
			}
		}
		return -1
	}
	m.cursor = -1
	if i := rowOf(m.lostKey); i >= 0 {
		m.cursor, m.selectedKey, m.lostKey = i, m.lostKey, ""
	} else if i := rowOf(m.selectedKey); i >= 0 {
		m.cursor = i
	} else if m.selectedKey != "" && !m.inSnapshot(m.selectedKey) && prevCursor >= 0 {
		if m.lostKey == "" {
			m.lostKey = m.selectedKey
		}
		m.cursor = m.sessionRowNear(prevCursor)
	} else {
		m.cursor = m.sessionRowNear(0)
	}
	if m.cursor < 0 {
		m.cursor = 0
		return
	}
	m.selectedKey = m.rows[m.cursor].session.Key
}

func (m Model) inSnapshot(key string) bool {
	for _, s := range m.snap.Sessions {
		if s.Key == key {
			return true
		}
	}
	return false
}

// sessionRowNear is the session row at index i (clamped), else the nearest
// one below, else above; -1 when there are no session rows.
func (m Model) sessionRowNear(i int) int {
	if len(m.rows) == 0 {
		return -1
	}
	i = clamp(i, 0, len(m.rows)-1)
	for j := i; j < len(m.rows); j++ {
		if m.rows[j].header == "" {
			return j
		}
	}
	for j := i - 1; j >= 0; j-- {
		if m.rows[j].header == "" {
			return j
		}
	}
	return -1
}

// sortSessions orders sessions for the list. started, project and tmux are
// stable (ties broken by start time); status and activity move by design.
func sortSessions(ss []state.Session, mode int) {
	switch mode {
	case sortStatus:
		state.SortStatus(ss)
	case sortActivity:
		sort.SliceStable(ss, func(i, j int) bool {
			a, b := ss[i], ss[j]
			if !a.LastActivity.Equal(b.LastActivity) {
				return a.LastActivity.After(b.LastActivity)
			}
			return a.Key < b.Key
		})
	case sortProject:
		sort.SliceStable(ss, func(i, j int) bool {
			if ss[i].Project != ss[j].Project {
				return strings.ToLower(ss[i].Project) < strings.ToLower(ss[j].Project)
			}
			return state.StartedBefore(ss[i], ss[j])
		})
	case sortTmux:
		sort.SliceStable(ss, func(i, j int) bool {
			a, b := ss[i].Tmux, ss[j].Tmux
			if (a == nil) != (b == nil) {
				return b == nil
			}
			if a != nil && b != nil {
				if a.SessionName != b.SessionName {
					return a.SessionName < b.SessionName
				}
				if a.WindowIndex != b.WindowIndex {
					return a.WindowIndex < b.WindowIndex
				}
				if a.PaneIndex != b.PaneIndex {
					return a.PaneIndex < b.PaneIndex
				}
			}
			return state.StartedBefore(ss[i], ss[j])
		})
	default:
		state.SortStarted(ss)
	}
}

// matches is a fuzzy filter: every space-separated term must match as a
// case-insensitive subsequence of the title, summary, project, branch or
// tmux location.
func matches(q string, s state.Session) bool {
	hay := strings.ToLower(strings.Join([]string{s.Title, s.Summary, s.Project, s.Branch, s.Tmux.String()}, " "))
	for _, term := range strings.Fields(strings.ToLower(q)) {
		if !strings.Contains(hay, term) && !subsequence(term, hay) {
			return false
		}
	}
	return true
}

func subsequence(needle, hay string) bool {
	if needle == "" {
		return true
	}
	n := []rune(needle)
	i := 0
	for _, r := range hay {
		if r == n[i] {
			i++
			if i == len(n) {
				return true
			}
		}
	}
	return false
}

func (m *Model) buildTmuxRows() {
	m.trows = m.trows[:0]
	byPane := m.snap.SessionByPane()
	multi := len(m.snap.Tmux.Servers) > 1
	for _, srv := range m.snap.Tmux.Servers {
		depth := 0
		if multi {
			m.trows = append(m.trows, tmuxRow{depth: 0, text: "server " + srv.Socket, srv: srv.Socket})
			depth = 1
		}
		panes := append([]tmux.Pane(nil), srv.Panes...)
		sort.SliceStable(panes, func(i, j int) bool {
			a, b := panes[i], panes[j]
			if a.SessionName != b.SessionName {
				return a.SessionName < b.SessionName
			}
			if a.WindowIndex != b.WindowIndex {
				return a.WindowIndex < b.WindowIndex
			}
			return a.PaneIndex < b.PaneIndex
		})
		lastSess, lastWin := "", ""
		for i := range panes {
			p := panes[i]
			if p.SessionID != lastSess {
				lastSess, lastWin = p.SessionID, ""
				target := activePane(panes, p.SessionID, "")
				m.trows = append(m.trows, tmuxRow{depth: depth, text: sessionLabel(p), pane: target, srv: srv.Socket, sessID: p.SessionID})
			}
			if p.WindowID != lastWin {
				lastWin = p.WindowID
				target := activePane(panes, p.SessionID, p.WindowID)
				m.trows = append(m.trows, tmuxRow{depth: depth + 1, text: windowLabel(p), pane: target, srv: srv.Socket})
			}
			pp := p
			label := paneLabel(p)
			if s, ok := byPane[[2]string{p.Socket, p.PaneID}]; ok {
				label += "  " + glyphText(s.Status) + " " + s.Title
			}
			m.trows = append(m.trows, tmuxRow{depth: depth + 2, text: label, pane: &pp, isPane: true, srv: srv.Socket})
		}
	}
	m.tcursor = clamp(m.tcursor, 0, len(m.trows)-1)
}

func activePane(panes []tmux.Pane, sessID, winID string) *tmux.Pane {
	var first *tmux.Pane
	for i := range panes {
		p := &panes[i]
		if p.SessionID != sessID || (winID != "" && p.WindowID != winID) {
			continue
		}
		if first == nil {
			first = p
		}
		if p.PaneActive && (winID != "" || p.WindowActive) {
			c := *p
			return &c
		}
	}
	if first == nil {
		return nil
	}
	c := *first
	return &c
}

// --- jumping ---

// selectedTarget is the pane under the cursor. In the sessions view a
// session outside tmux opens the detail pane, unless quiet.
func (m *Model) selectedTarget(quiet bool) (tmux.Pane, bool) {
	if m.view == viewTmux {
		if m.tcursor >= 0 && m.tcursor < len(m.trows) && m.trows[m.tcursor].pane != nil {
			return *m.trows[m.tcursor].pane, true
		}
		return tmux.Pane{}, false
	}
	s, ok := m.selected()
	if !ok {
		return tmux.Pane{}, false
	}
	if s.Tmux == nil {
		if !quiet {
			m.showDetail = true
			m.setMessage("not running in tmux")
		}
		return tmux.Pane{}, false
	}
	return s.Tmux.Pane(), true
}

// jumpInPlace switches tam's own client, or attaches in tam's terminal.
func (m *Model) jumpInPlace(t tmux.Pane) tea.Cmd {
	own := m.snap.OwnSocket
	lister := m.o.Tmux
	bin := m.o.TmuxBinary
	return func() tea.Msg {
		// Refresh the pane table first; the pane may be gone.
		if lister != nil {
			snap := lister.Snapshot(context.Background(), []string{t.Socket})
			p, ok := snap.FindPane(t.Socket, t.PaneID)
			if !ok {
				return jumpPlanMsg{err: fmt.Errorf("pane %s no longer exists", t.PaneID)}
			}
			t = p
		}
		return jumpPlanMsg{plan: tmux.PlanJump(bin, own, t)}
	}
}

func (m *Model) handlePlan(msg jumpPlanMsg) tea.Cmd {
	if msg.err != nil {
		m.setMessage(msg.err.Error())
		if m.o.Store != nil {
			m.o.Store.RefreshTmux()
		}
		return nil
	}
	if msg.plan.Kind == tmux.KindDetach {
		p := msg.plan
		m.confirm = &p
		return nil
	}
	return m.runPlan(msg.plan)
}

func (m *Model) runPlan(plan tmux.JumpPlan) tea.Cmd {
	switch plan.Kind {
	case tmux.KindAttach:
		cmd := exec.Command(plan.Argv[0], plan.Argv[1:]...)
		return tea.ExecProcess(cmd, func(err error) tea.Msg { return jumpDoneMsg{kind: plan.Kind, err: err} })
	default:
		run := m.o.Exec
		return func() tea.Msg { return jumpDoneMsg{kind: plan.Kind, err: run(plan.Argv)} }
	}
}

// --- mouse ---

func (m *Model) handleMouse(msg tea.MouseMsg) tea.Cmd {
	if m.vs.picker != nil || m.showHelp {
		return nil
	}
	switch {
	case msg.Button == tea.MouseButtonWheelUp && msg.Action == tea.MouseActionPress:
		m.move(-1)
	case msg.Button == tea.MouseButtonWheelDown && msg.Action == tea.MouseActionPress:
		m.move(1)
	case msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress:
		idx, ok := m.rowAt(msg.X, msg.Y)
		if !ok {
			return nil
		}
		now := time.Now()
		recent := now.Sub(m.lastClick) < 400*time.Millisecond
		var double bool
		if m.view == viewTmux {
			double = recent && idx == m.lastClickRow
			m.lastClick, m.lastClickRow = now, idx
			m.tcursor = idx
		} else {
			if m.rows[idx].header != "" {
				return nil
			}
			// Compare sessions: a re-sort between the clicks must not
			// turn two clicks on different sessions into a jump.
			k := m.rows[idx].session.Key
			double = recent && k == m.lastClickKey
			m.lastClick, m.lastClickKey = now, k
			m.cursor, m.selectedKey, m.lostKey = idx, k, ""
			m.clampScroll()
		}
		m.vs.moved = true
		if double {
			m.lastClick = time.Time{}
			m.vs.moved = false
			return m.jumpPrimary()
		}
	}
	return nil
}

// rowAt maps screen coordinates to a row index in the current view.
func (m Model) rowAt(x, y int) (int, bool) {
	top := 1 // header line
	lw, lh := m.listSize()
	if x >= lw || y < top || y >= top+lh {
		return 0, false
	}
	if m.view == viewTmux {
		i := m.toffset + (y - top)
		return i, i >= 0 && i < len(m.trows)
	}
	line := y - top
	start, end := m.visibleRange()
	for i, acc := start, 0; i < end; i++ {
		h := m.rowLines(i)
		if line < acc+h {
			return i, true
		}
		acc += h
	}
	return 0, false
}
