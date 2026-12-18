package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/sergenikov/tam/internal/state"
	"github.com/sergenikov/tam/internal/textutil"
	"github.com/sergenikov/tam/internal/tmux"
)

var (
	styleHeader   = lipgloss.NewStyle().Bold(true)
	styleDim      = lipgloss.NewStyle().Faint(true)
	styleWaiting  = lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true)
	styleWorking  = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	styleSelected = lipgloss.NewStyle().Reverse(true)
	styleGroup    = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Bold(true)
	styleBadge    = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	styleWarn     = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	styleLabel    = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	styleBorder   = lipgloss.NewStyle().Border(lipgloss.NormalBorder(), false, false, false, true).BorderForeground(lipgloss.Color("240")).PaddingLeft(1)
	styleBorderT  = lipgloss.NewStyle().Border(lipgloss.NormalBorder(), true, false, false, false).BorderForeground(lipgloss.Color("240"))
)

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Ago renders a short relative time ("12s", "3m", "1h", "2d").
func Ago(now, t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func glyphText(s state.Status) string {
	switch s {
	case state.Working:
		return "●"
	case state.Waiting:
		return "◐"
	case state.Idle:
		return "○"
	}
	return "·"
}

func (m Model) glyph(s state.Status) string {
	switch s {
	case state.Working:
		return styleWorking.Render(spinnerFrames[m.frame%len(spinnerFrames)])
	case state.Waiting:
		return styleWaiting.Render("◐")
	case state.Idle:
		return styleDim.Render("○")
	}
	return styleDim.Render("·")
}

func sessionLabel(p tmux.Pane) string {
	s := "session " + p.SessionName
	if p.SessionAttached {
		s += " (attached)"
	}
	return s
}

func windowLabel(p tmux.Pane) string {
	s := fmt.Sprintf("window %d: %s", p.WindowIndex, p.WindowName)
	if p.WindowActive {
		s += " *"
	}
	return s
}

func paneLabel(p tmux.Pane) string {
	s := fmt.Sprintf("pane %d %s %s", p.PaneIndex, p.PaneID, p.PaneCommand)
	if p.PaneActive {
		s += " *"
	}
	return s
}

// fit truncates s to width w (display cells) and pads it to exactly w.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	if pad := w - ansi.StringWidth(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// --- layout ---

func (m Model) twoLine() bool {
	switch m.o.TwoLine {
	case "always":
		return true
	case "never":
		return false
	}
	return m.width >= 100
}

func (m Model) rowHeight() int {
	if m.twoLine() {
		return 2
	}
	return 1
}

func (m Model) detailRight() bool { return m.width >= 140 }

func (m Model) bodyHeight() int {
	h := m.height - 2 // header + footer
	if h < 1 {
		h = 1
	}
	return h
}

// listSize is the width and height available to the list.
func (m Model) listSize() (int, int) {
	w, h := m.width, m.bodyHeight()
	if m.showDetail && m.view == viewSessions {
		if m.detailRight() {
			w = m.width * 55 / 100
		} else {
			dh := h * 45 / 100
			if dh < 8 {
				dh = 8
			}
			if h-dh < 3 {
				dh = h - 3
			}
			h -= dh
		}
	}
	if h < 1 {
		h = 1
	}
	return w, h
}

func (m Model) listHeight() int { _, h := m.listSize(); return h }

func (m Model) visibleRange() (int, int) {
	if m.view == viewTmux {
		return m.toffset, m.toffset + m.listHeight()
	}
	n := m.listHeight() / m.rowHeight()
	if n < 1 {
		n = 1
	}
	return m.offset, m.offset + n
}

func (m *Model) clampScroll() {
	if m.view == viewTmux {
		h := m.listHeight()
		if m.tcursor < m.toffset {
			m.toffset = m.tcursor
		}
		if m.tcursor >= m.toffset+h {
			m.toffset = m.tcursor - h + 1
		}
		m.toffset = clamp(m.toffset, 0, max(0, len(m.trows)-h))
		return
	}
	n := m.listHeight() / m.rowHeight()
	if n < 1 {
		n = 1
	}
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+n {
		m.offset = m.cursor - n + 1
	}
	m.offset = clamp(m.offset, 0, max(0, len(m.rows)-n))
}

// --- rendering ---

// View renders the screen.
func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	header := m.renderHeader()
	footer := m.renderFooter()
	var body string
	switch {
	case m.showHelp:
		body = m.renderHelp()
	case m.vs.picker != nil:
		body = m.renderPicker()
	case m.view == viewTmux:
		body = m.renderTmux()
	default:
		body = m.renderSessions()
	}
	body = padLines(body, m.bodyHeight(), m.width)
	return header + "\n" + body + "\n" + footer
}

func padLines(s string, h, w int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, w, "")
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderHeader() string {
	var waiting, working, idle int
	for _, s := range m.snap.Sessions {
		switch s.Status {
		case state.Waiting:
			waiting++
		case state.Working:
			working++
		case state.Idle:
			idle++
		}
	}
	parts := []string{
		styleHeader.Render("tam"),
		fmt.Sprintf("%d sessions", len(m.snap.Sessions)),
	}
	if waiting > 0 {
		parts = append(parts, styleWaiting.Render(fmt.Sprintf("%d waiting", waiting)))
	}
	parts = append(parts, fmt.Sprintf("%d working", working), fmt.Sprintf("%d idle", idle))
	if m.view == viewTmux {
		parts = append(parts, "tmux view")
	} else {
		parts = append(parts, "sort: "+sortNames[m.sortMode])
		if m.group {
			parts = append(parts, "grouped")
		}
		if !m.showBg {
			parts = append(parts, "bg hidden")
		}
	}
	parts = append(parts, "summaries: "+m.snap.Summarizer)
	if !m.snap.TmuxAvailable {
		parts = append(parts, styleDim.Render("no tmux"))
	} else {
		parts = append(parts, m.viewerSegment())
		if m.vs.follow {
			parts = append(parts, "follow")
		}
	}
	return fit(strings.Join(parts, " · "), m.width)
}

func (m Model) renderFooter() string {
	switch {
	case m.confirm != nil:
		return fit(styleWaiting.Render("Jumping to another tmux server detaches this client. Continue? [y/N]"), m.width)
	case m.vs.picker != nil:
		return fit(styleDim.Render("j/k move · enter/1-9 pin · a auto · x off · n new terminal · esc close"), m.width)
	case m.filtering:
		return fit(m.filter.View(), m.width)
	case m.message != "" && time.Since(m.messageAt) < 5*time.Second:
		return fit(m.message, m.width)
	case m.filter.Value() != "":
		return fit(styleDim.Render("filter: "+m.filter.Value()+"  (esc clears)"), m.width)
	}
	hint := "enter jump · i here · v viewer · f follow · / filter · s sort · o group · t tmux · d details · r resummarize · b bg · ? help · q quit"
	return fit(styleDim.Render(hint), m.width)
}

func (m Model) renderSessions() string {
	lw, lh := m.listSize()
	list := m.renderList(lw, lh)
	if !m.showDetail {
		return list
	}
	s, ok := m.selected()
	if m.detailRight() {
		dw := m.width - lw - 2
		detail := ""
		if ok {
			detail = m.renderDetail(s, dw-1)
		}
		detail = styleBorder.Height(lh).Render(padLines(detail, lh, dw-1))
		return lipgloss.JoinHorizontal(lipgloss.Top, padLines(list, lh, lw), " ", detail)
	}
	dh := m.bodyHeight() - lh
	detail := ""
	if ok {
		detail = m.renderDetail(s, m.width)
	}
	return padLines(list, lh, lw) + "\n" + styleBorderT.Width(m.width).Render(padLines(detail, dh-1, m.width))
}

func (m Model) renderList(w, h int) string {
	if len(m.rows) == 0 {
		msg := "No live Claude Code sessions."
		if m.filter.Value() != "" {
			msg = "No sessions match the filter."
		} else if len(m.snap.Sessions) > 0 {
			msg = "All sessions are hidden (b shows background sessions)."
		}
		return styleDim.Render(msg)
	}
	two := m.twoLine()
	vsock, vpane := m.viewerMarker()
	start, end := m.visibleRange()
	var out []string
	for i := start; i < end && i < len(m.rows); i++ {
		r := m.rows[i]
		if r.header != "" {
			out = append(out, fit(styleGroup.Render("▾ "+r.header), w))
			if two {
				out = append(out, "")
			}
			continue
		}
		mark := r.session.Tmux != nil && vpane != "" && r.session.Tmux.Socket == vsock && r.session.Tmux.PaneID == vpane
		l1, l2 := m.renderRow(r.session, w, two, mark)
		if i == m.cursor {
			l1 = styleSelected.Render(ansi.Strip(l1))
		}
		out = append(out, l1)
		if two {
			out = append(out, l2)
		}
	}
	_ = h
	return strings.Join(out, "\n")
}

// renderRow renders one session as one or two lines of width w.
// mark puts ▸ before the tmux location of the viewer's current pane.
func (m Model) renderRow(s state.Session, w int, two, mark bool) (string, string) {
	const projW, branchW, tmuxW, ageW = 14, 16, 12, 4
	// glyph cell (2) and the separators after each cell.
	fixed := 2 + 1 + 1 + projW + 1 + branchW + 1 + tmuxW + 1 + ageW
	summaryW := 0
	if !two {
		// One-line mode: summary is squeezed into its own column when there's room.
		if w >= 90 {
			summaryW = (w - fixed) / 2
		}
	}
	titleW := w - fixed - summaryW
	if summaryW > 0 {
		titleW--
	}
	if titleW < 8 {
		titleW = 8
	}

	title := s.Title
	if s.Status == state.Waiting && s.WaitingFor != "" && s.SummaryState != state.SummaryOK {
		title = "Waiting: " + s.WaitingFor
	}
	badges := m.badges(s)
	titleCell := title
	if badges != "" {
		bw := ansi.StringWidth(badges)
		titleCell = fit(title, max(1, titleW-bw-1)) + " " + badges
	}
	titleCell = fit(titleCell, titleW)
	if s.Status == state.Waiting {
		titleCell = styleWaiting.Render(titleCell)
	} else if s.Status == state.Idle {
		titleCell = styleDim.Render(titleCell)
	}
	loc := "—"
	if s.Tmux != nil {
		loc = s.Tmux.String()
		if mark {
			loc = "▸" + loc
		}
	}
	cells := []string{
		m.glyph(s.Status) + " ",
		titleCell,
	}
	if summaryW > 0 {
		cells = append(cells, styleDim.Render(fit(s.Summary, summaryW)))
	}
	cells = append(cells,
		fit(s.Project, projW),
		styleDim.Render(fit(orDash(s.Branch), branchW)),
		fit(loc, tmuxW),
		styleDim.Render(fmt.Sprintf("%*s", ageW, Ago(m.now, s.LastActivity))),
	)
	line1 := strings.Join(cells, " ")
	line2 := ""
	if two {
		sum := s.Summary
		if sum == "" {
			sum = "…"
		}
		line2 = "   " + styleDim.Render(fit(sum, w-3))
	}
	return line1, line2
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func (m Model) badges(s state.Session) string {
	var b []string
	if s.IsBg() {
		b = append(b, "bg")
	}
	if s.IsSDK() {
		b = append(b, "sdk")
	}
	if s.NoTranscript {
		b = append(b, "no-transcript")
	}
	if s.SummaryState == state.SummaryNone {
		b = append(b, "no-summary")
	}
	out := ""
	if len(b) > 0 {
		out = styleBadge.Render("[" + strings.Join(b, ",") + "]")
	}
	if s.SummaryErr != "" {
		if out != "" {
			out += " "
		}
		out += styleWarn.Render("⚠")
	}
	return out
}

func (m Model) renderDetail(s state.Session, w int) string {
	var b strings.Builder
	line := func(label, v string) {
		if v == "" {
			return
		}
		b.WriteString(styleLabel.Render(fmt.Sprintf("%-13s", label)) + " " + v + "\n")
	}
	b.WriteString(styleHeader.Render(ansi.Truncate(s.Title, w, "…")) + "\n")
	if s.Summary != "" {
		b.WriteString(wrap(s.Summary, w) + "\n")
	}
	b.WriteString("\n")
	st := s.Status.String()
	if s.StatusRaw != "" && s.StatusRaw != st {
		st += " (" + s.StatusRaw + ")"
	}
	if s.WaitingFor != "" {
		st += ": " + s.WaitingFor
	}
	line("status", st)
	line("claude name", s.ClaudeName)
	line("cwd", s.Cwd)
	line("branch", s.Branch)
	line("pid", fmt.Sprint(s.PID))
	line("session id", s.ID)
	line("version", s.Version)
	kind := s.Kind
	if s.Entrypoint != "" {
		kind += " / " + s.Entrypoint
	}
	line("kind", kind)
	if !s.StartedAt.IsZero() {
		line("started", s.StartedAt.Format("2006-01-02 15:04")+" ("+Ago(m.now, s.StartedAt)+" ago)")
	}
	line("last activity", Ago(m.now, s.LastActivity)+" ago")
	if s.Tmux != nil {
		loc := s.Tmux.String() + "  window \"" + s.Tmux.WindowName + "\"  " + s.Tmux.PaneID
		if len(m.snap.Tmux.Servers) > 1 || s.Tmux.Socket != tmux.DefaultSocket() {
			loc += "  " + s.Tmux.Socket
		}
		line("tmux", loc+"  (via "+s.Tmux.Method+")")
	} else {
		line("tmux", "not running in tmux")
	}
	sum := s.SummaryState
	if !s.SummaryAt.IsZero() {
		sum += ", " + Ago(m.now, s.SummaryAt) + " ago"
	}
	line("summary", sum)
	if s.SummaryErr != "" {
		line("summary err", styleWarn.Render("⚠ "+s.SummaryErr))
	}
	if s.LastPrompt != "" {
		b.WriteString("\n" + styleLabel.Render("last prompt") + "\n" + wrap(ansi.Truncate(s.LastPrompt, 600, "…"), w) + "\n")
	}
	if len(s.ToolCalls) > 0 {
		b.WriteString("\n" + styleLabel.Render("recent tool calls") + "\n")
		for _, c := range s.ToolCalls {
			b.WriteString("  " + ansi.Truncate(c, w-2, "…") + "\n")
		}
	}
	return b.String()
}

func wrap(s string, w int) string {
	if w < 10 {
		return s
	}
	return lipgloss.NewStyle().Width(w).Render(s)
}

func (m Model) renderTmux() string {
	if len(m.trows) == 0 {
		if !m.snap.TmuxAvailable {
			return styleDim.Render("tmux is not installed or no server is running.")
		}
		return styleDim.Render("No tmux panes.")
	}
	h := m.listHeight()
	vsock, vpane := m.viewerMarker()
	ov := m.own().View(m.snap.Tmux)
	var out []string
	for i := m.toffset; i < m.toffset+h && i < len(m.trows); i++ {
		r := m.trows[i]
		text := strings.Repeat("  ", r.depth) + r.text
		switch {
		case r.isPane:
			if vpane != "" && r.pane.Socket == vsock && r.pane.PaneID == vpane {
				text += "  ◂ viewer"
			}
		case r.sessID != "" && ov.IsOwnSession(r.srv, r.sessID):
			text = styleGroup.Render(text) + styleDim.Render(" [tam]")
		default:
			text = styleGroup.Render(text)
		}
		line := fit(text, m.width)
		if i == m.tcursor {
			line = styleSelected.Render(ansi.Strip(line))
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func (m Model) renderHelp() string {
	var b strings.Builder
	b.WriteString(styleHeader.Render("Keys") + "\n\n")
	for _, k := range keys.all() {
		h := k.Help()
		b.WriteString(fmt.Sprintf("  %-12s %s\n", h.Key, h.Desc))
	}
	b.WriteString("\n" + styleDim.Render("Glyphs: ● working  ◐ waiting for input  ○ idle   Badges: [bg] [sdk] [no-summary] ⚠ summary error"))
	return b.String()
}

// --- viewer ---

// viewerMarker is the (socket, pane) the current viewer shows, if any.
func (m Model) viewerMarker() (string, string) {
	if !m.viewerActive() || m.vs.pending != nil {
		return "", ""
	}
	pk := m.pick()
	if !pk.OK {
		return "", ""
	}
	return m.viewerPane(pk.Client)
}

// viewerSegment is the header's "viewer: …" segment.
func (m Model) viewerSegment() string {
	if f := m.viewerForced(); f != "" {
		return "viewer: " + f
	}
	if m.vs.mode == "off" {
		return "viewer: off"
	}
	if p := m.vs.pending; p != nil {
		if p.kind == "launch" {
			return "viewer: launching…"
		}
		return "viewer: moving…"
	}
	pk := m.pick()
	switch {
	case pk.OK:
		s := "viewer: " + tmux.ShortClient(pk.Client.Name) + " → " + m.clientLoc(pk.Client)
		if pk.Pinned {
			s += " (pinned)"
		}
		return s
	case pk.PinState == "own":
		return styleWarn.Render("viewer: " + tmux.ShortClient(pk.Client.Name) + " shows tam (pinned)")
	case pk.PinState == "missing":
		return styleWarn.Render("viewer: " + tmux.ShortClient(pk.Client.Name) + " not attached (pinned)")
	case pk.Shared == 1:
		return styleWarn.Render("viewer: none (1 other client shares tam's session)")
	case pk.Shared > 1:
		return styleWarn.Render(fmt.Sprintf("viewer: none (%d other clients share tam's session)", pk.Shared))
	}
	return "viewer: none"
}

// clientLoc renders a client's current location, with the server's socket
// name when more than one server is known.
func (m Model) clientLoc(c tmux.ClientInfo) string {
	loc := textutil.Sanitize(c.SessionName) + fmt.Sprintf(":%d.%d", c.WindowIndex, c.PaneIndex)
	if len(m.snap.Tmux.Servers) > 1 {
		loc = "[" + tmux.SocketBase(c.Socket) + "] " + loc
	}
	return loc
}

func (m Model) renderPicker() string {
	ps := m.vs.picker
	var b strings.Builder
	b.WriteString(styleHeader.Render("Viewer: the terminal Enter switches") + "\n\n")
	if len(ps.cands) == 0 {
		b.WriteString(styleDim.Render("no other tmux clients attached") + "\n")
		if pk := m.pick(); pk.Shared > 0 {
			b.WriteString(styleWarn.Render(fmt.Sprintf("%d other client(s) show tam's own session; attach them elsewhere or run tam in its own session (tmux new -s tam tam)", pk.Shared)) + "\n")
		}
		b.WriteString("\n" + styleDim.Render("n opens a new terminal (needs [viewer] launch) · esc closes"))
		return b.String()
	}
	cur := ""
	if pk := m.pick(); pk.OK && m.vs.mode == "auto" {
		cur = pk.Client.Name
	}
	for i, c := range ps.cands {
		line := fmt.Sprintf("%d  %-12s %s", i+1, tmux.ShortClient(c.Name), m.clientLoc(c))
		var badges []string
		if c.ControlMode {
			badges = append(badges, "control")
		}
		if c.ReadOnly {
			badges = append(badges, "ro")
		}
		if len(badges) > 0 {
			line += "  " + styleBadge.Render("["+strings.Join(badges, ",")+"]")
		}
		if c.Name == cur {
			line += "  " + styleWorking.Render("● current")
			if m.vs.pin != "" {
				line += styleDim.Render(" (pinned)")
			}
		}
		line = fit("  "+line, m.width)
		if i == ps.cursor {
			line = styleSelected.Render(ansi.Strip(line))
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}
