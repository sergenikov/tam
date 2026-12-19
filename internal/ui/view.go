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

// Session row geometry: status glyph, space, switch marker (2 cells), then
// project, branch, title, tmux location and age, each after a space. A
// blank line follows every session row.
const (
	rowPrefixW = 5 // status glyph, space, switch marker (2 cells), space
	projW      = 14
	branchW    = 16
	tmuxW      = 12
	ageW       = 4
	// minTitleW: columns drop (tmux location, then branch, then project)
	// while the title would be narrower than this.
	minTitleW = 20
	// minBadgeTitleW: badges ([bg,…] ⚠) are left out when they'd leave the
	// title narrower than this.
	minBadgeTitleW = 12
)

// Switch markers: Enter switches to this session from where tam runs.
const (
	markerEmoji = "💻" // U+1F4BB: emoji presentation by default, 2 cells everywhere
	markerText  = ">_"
)

// rowLayout is the session-row geometry for one list width. All rows of a
// list share it, so columns line up.
type rowLayout struct {
	w                    int
	titleW               int
	project, branch, loc bool
}

func (m Model) layout(w int) rowLayout {
	l := rowLayout{w: w, project: true, branch: true, loc: true}
	fixed := func() int {
		n := rowPrefixW + 1 + ageW
		if l.project {
			n += projW + 1
		}
		if l.branch {
			n += branchW + 1
		}
		if l.loc {
			n += tmuxW + 1
		}
		return n
	}
	for _, col := range []*bool{&l.loc, &l.branch, &l.project} {
		if w-fixed() >= minTitleW {
			break
		}
		*col = false
	}
	l.titleW = max(1, w-fixed())
	return l
}

// sessionLines is the height of a session row: the row and the blank line
// after it. A session's subagent child rows sit between the row and its
// blank line: then the session row and every child but the last are one
// line, and the last child carries the blank.
const sessionLines = 2

// rowLines is the height of row i (group headers are one line).
func (m Model) rowLines(i int) int {
	if m.rows[i].header != "" || m.followedByChild(i) {
		return 1
	}
	return sessionLines
}

// followedByChild reports whether row i is followed by a child row of the
// same session.
func (m Model) followedByChild(i int) bool {
	return i+1 < len(m.rows) && m.rows[i+1].agent != nil && m.rows[i].header == "" &&
		m.rows[i+1].session.Key == m.rows[i].session.Key
}

// linesBetween is the height of rows [a, b).
func (m Model) linesBetween(a, b int) int {
	n := 0
	for i := max(0, a); i < b && i < len(m.rows); i++ {
		n += m.rowLines(i)
	}
	return n
}

// maxOffset is the smallest offset whose rows to the end fit in lh lines,
// so there's no empty space at the bottom while rows are hidden above.
func (m Model) maxOffset(lh int) int {
	o, acc := len(m.rows), 0
	for o > 0 && acc+m.rowLines(o-1) <= lh {
		o--
		acc += m.rowLines(o)
	}
	return max(0, min(o, len(m.rows)-1))
}

// offsetFor is the offset that puts row cursor's first line closest to
// screen line `line` of the list without going past it.
func (m Model) offsetFor(cursor, line int) int {
	o, acc := cursor, 0
	for o > 0 && acc+m.rowLines(o-1) <= line {
		o--
		acc += m.rowLines(o)
	}
	return o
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
			if dh < 2 {
				dh = 0 // no room for a detail pane (border + 1 line)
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

// visibleRange is the rows drawn: whole rows from the offset while they
// fit, and at least one (clipped) row in a tiny window.
func (m Model) visibleRange() (int, int) {
	if m.view == viewTmux {
		return m.toffset, m.toffset + m.listHeight()
	}
	lh := m.listHeight()
	start := clamp(m.offset, 0, len(m.rows))
	end, acc := start, 0
	for end < len(m.rows) && acc+m.rowLines(end) <= lh {
		acc += m.rowLines(end)
		end++
	}
	if end == start && start < len(m.rows) {
		end++
	}
	return start, end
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
	if len(m.rows) == 0 {
		m.offset = 0
		return
	}
	lh := m.listHeight()
	c := clamp(m.cursor, 0, len(m.rows)-1)
	if c < m.offset {
		m.offset = c
		// Keep the group header above the cursor in view.
		if c > 0 && m.rows[c-1].header != "" && m.linesBetween(c-1, c+1) <= lh {
			m.offset = c - 1
		}
	}
	for m.offset < c && m.linesBetween(m.offset, c+1) > lh {
		m.offset++
	}
	m.offset = clamp(m.offset, 0, m.maxOffset(lh))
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
	hint := "enter jump · i here · v viewer · / filter · s sort · o group · t tmux · d details · r resummarize · b bg · ? help · q quit"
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
	if dh < 2 {
		return list
	}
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
	l := m.layout(w)
	switchable := m.switchable()
	vsock, vpane := m.viewerMarker()
	start, end := m.visibleRange()
	var out []string
	for i := start; i < end; i++ {
		r := m.rows[i]
		if r.header != "" {
			out = append(out, fit(styleGroup.Render("▾ "+r.header), w))
			continue
		}
		var lines []string
		if r.agent != nil {
			lines = m.renderAgentRow(*r.agent, r.indent, l.w, i == m.cursor)
		} else {
			mark := r.session.Tmux != nil && vpane != "" && r.session.Tmux.Socket == vsock && r.session.Tmux.PaneID == vpane
			lines = m.renderRow(r.session, l, switchable(r.session), mark, i == m.cursor)
		}
		out = append(out, lines[:m.rowLines(i)]...)
	}
	_ = h // a row taller than the list is clipped by padLines
	return strings.Join(out, "\n")
}

// marker is the switch-marker glyph for the configured mode.
func (m Model) marker() string {
	if m.o.Glyphs == "text" {
		return markerText
	}
	return markerEmoji
}

// renderRow renders one session as a line exactly l.w cells wide and a
// blank line. switchable puts the marker before the project; mark puts ▸
// before the tmux location of the viewer's current pane; selected reverses
// the line.
func (m Model) renderRow(s state.Session, l rowLayout, switchable, mark, selected bool) []string {
	title := s.Title
	if s.Status == state.Waiting && s.WaitingFor != "" && s.SummaryState != state.SummaryOK {
		title = "Waiting: " + s.WaitingFor
	}
	titleCell := title
	if badges := rowBadges(s, l.titleW-minBadgeTitleW); badges != "" {
		// Badges take cells from the title only while it keeps
		// minBadgeTitleW of them.
		titleCell = fit(title, l.titleW-ansi.StringWidth(badges)) + badges
	}
	titleCell = fit(titleCell, l.titleW)
	if s.Status == state.Waiting {
		titleCell = styleWaiting.Render(titleCell)
	} else if s.Status == state.Idle {
		titleCell = styleDim.Render(titleCell)
	}
	marker := "  "
	if switchable {
		marker = m.marker()
	}
	cells := []string{m.glyph(s.Status) + " " + marker}
	if l.project {
		cells = append(cells, fit(s.Project, projW))
	}
	if l.branch {
		cells = append(cells, styleDim.Render(fit(orDash(s.Branch), branchW)))
	}
	cells = append(cells, titleCell)
	if l.loc {
		loc := "—"
		if s.Tmux != nil {
			loc = s.Tmux.String()
			if mark {
				loc = "▸" + loc
			}
		}
		cells = append(cells, fit(loc, tmuxW))
	}
	cells = append(cells, styleDim.Render(fmt.Sprintf("%*s", ageW, Ago(m.now, s.LastActivity))))
	line := fit(strings.Join(cells, " "), l.w)
	if selected {
		line = styleSelected.Render(ansi.Strip(line))
	}
	return []string{line, strings.Repeat(" ", l.w)}
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// rowBadges is what follows a row's title, each part after a space, in at
// most avail cells: the running command ($ go test +1), the tags
// ([bg,2 agents]) and ⚠ (summary error). When they don't all fit, the
// command shrinks to its program name and then to $, and is the last part
// left out; ⚠ goes before the tags.
func rowBadges(s state.Session, avail int) string {
	tags, warn := badgeParts(s)
	cmd := commandBadges(s)
	used := 0
	pick := ""
	for _, c := range cmd {
		if w := 1 + ansi.StringWidth(c); w <= avail {
			pick, used = c, w
			break
		}
	}
	showWarn := warn && used+2 <= avail
	if showWarn {
		used += 2
	}
	tagText := ""
	if len(tags) > 0 {
		tagText = "[" + strings.Join(tags, ",") + "]"
		if used+1+ansi.StringWidth(tagText) > avail {
			tagText = ""
		}
	}
	out := ""
	if pick != "" {
		out += " " + styleWorking.Render(pick)
	}
	if tagText != "" {
		out += " " + styleBadge.Render(tagText)
	}
	if showWarn {
		out += " " + styleWarn.Render("⚠")
	}
	return out
}

// commandBadges is the command badge from widest to narrowest:
// "$ go test +1", "$ go +1", "$".
func commandBadges(s state.Session) []string {
	if len(s.Commands) == 0 {
		return nil
	}
	more := ""
	if n := len(s.Commands) - 1; n > 0 {
		more = fmt.Sprintf(" +%d", n)
	}
	label := s.Commands[0].Label
	prog, _, _ := strings.Cut(label, " ")
	out := []string{"$ " + label + more}
	if prog != label {
		out = append(out, "$ "+prog+more)
	}
	return append(out, "$")
}

// badgeParts is a session's tags ([bg,parked,sdk,…,2 agents]) and whether
// it has a summary error (⚠).
func badgeParts(s state.Session) ([]string, bool) {
	var b []string
	if s.IsBg() {
		b = append(b, "bg")
	}
	if s.Parked {
		b = append(b, "parked")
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
	switch n := s.RunningAgents(); {
	case n == 1:
		b = append(b, "1 agent")
	case n > 1:
		b = append(b, fmt.Sprintf("%d agents", n))
	}
	return b, s.SummaryErr != ""
}

// agentGlyph: spinner while running, the idle glyph when quiet, ✓ when done.
func (m Model) agentGlyph(a state.Subagent) string {
	switch a.State {
	case state.AgentRunning:
		return styleWorking.Render(spinnerFrames[m.frame%len(spinnerFrames)])
	case state.AgentQuiet:
		return styleDim.Render("○")
	}
	return styleDim.Render("✓")
}

// agentTypeW bounds a child row's type column.
const agentTypeW = 16

// renderAgentRow renders a subagent's child row, exactly w cells wide, and
// a blank line: indent, "└ ", glyph, type, description, age. A finished
// agent is dimmed.
func (m Model) renderAgentRow(a state.Subagent, indent, w int, selected bool) []string {
	prefix := strings.Repeat(" ", indent) + "└ " + m.agentGlyph(a) + " "
	typ := a.Type
	if typ == "" {
		typ = "agent"
	}
	if tw := ansi.StringWidth(typ); tw > agentTypeW {
		typ = fit(typ, agentTypeW)
	}
	age := fmt.Sprintf("%*s", ageW, Ago(m.now, a.LastActivity))
	bodyW := w - ansi.StringWidth(prefix) - 1 - ageW
	body := fit(typ+"  "+a.Description, max(0, bodyW))
	line := fit(prefix+body+" "+styleDim.Render(age), w)
	switch {
	case selected:
		line = styleSelected.Render(ansi.Strip(line))
	case a.State == state.AgentDone:
		line = styleDim.Render(ansi.Strip(line))
	}
	return []string{line, strings.Repeat(" ", max(0, w))}
}

func (m Model) renderDetail(s state.Session, w int) string {
	var b strings.Builder
	line := func(label, v string) {
		if v == "" {
			return
		}
		b.WriteString(styleLabel.Render(fmt.Sprintf("%-13s", label)) + " " + v + "\n")
	}
	if a, ok := m.selectedAgentRow(); ok {
		b.WriteString(styleHeader.Render(ansi.Truncate(a.Type+": "+a.Description, w, "…")) + "\n\n")
		st := a.State
		if a.State == state.AgentQuiet {
			st += " (running; transcript unchanged for " + Ago(m.now, a.LastActivity) + ")"
		}
		line("subagent", st)
		line("agent id", a.ID)
		line("parent agent", a.ParentID)
		line("model", a.Model)
		mode := "foreground"
		if a.Background {
			mode = "background"
		}
		line("mode", mode)
		if !a.StartedAt.IsZero() {
			line("started", a.StartedAt.Format("15:04:05")+" ("+Ago(m.now, a.StartedAt)+" ago)")
		}
		line("last activity", Ago(m.now, a.LastActivity)+" ago")
		line("session", s.Title)
		return b.String()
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
	} else if s.IsBg() {
		line("tmux", "none (bg sessions run in Claude's daemon)")
	} else {
		line("tmux", "not running in tmux")
	}
	if s.Bg != nil {
		line("bg job", fmt.Sprintf("%s  pid %d  session %s", s.Bg.JobID, s.Bg.PID, s.Bg.ID))
	}
	if s.IsBg() && s.JobID != "" {
		line("attach", "claude attach "+s.JobID)
	}
	if s.Parked {
		note := "bg job " + s.ParkedJobID + " isn't running"
		if s.StatusRaw != "" {
			note += "; the file's status (" + s.StatusRaw + ") is from before parking"
		}
		line("parked", note)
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
	if len(s.Commands) > 0 {
		b.WriteString("\n" + styleLabel.Render("running commands") + "\n")
		for _, c := range s.Commands {
			text := "$ " + c.Label + "  " + styleDim.Render(elapsed(m.now.Sub(c.StartedAt))+"  pid "+fmt.Sprint(c.PID))
			if c.Processes > 1 {
				text += styleDim.Render(fmt.Sprintf("  %d processes", c.Processes))
			}
			if c.Detached {
				text += styleDim.Render("  (detached)")
			}
			b.WriteString("  " + ansi.Truncate(text, w-2, "…") + "\n")
			if c.Args != "" {
				b.WriteString("    " + ansi.Truncate(c.Args, w-4, "…") + "\n")
			}
		}
	}
	if s.HelperProcs > 0 {
		n := fmt.Sprintf("%d helper processes (MCP/LSP)", s.HelperProcs)
		if s.HelperProcs == 1 {
			n = "1 helper process (MCP/LSP)"
		}
		line("helpers", n)
	}
	if len(s.Subagents) > 0 || s.SubagentsFinished > 0 {
		b.WriteString("\n" + styleLabel.Render("subagents") + "\n")
		for _, a := range s.Subagents {
			text := m.agentGlyph(a) + " " + a.Type + "  " + a.Description + styleDim.Render("  ("+Ago(m.now, a.LastActivity)+")")
			b.WriteString("  " + ansi.Truncate(text, w-2, "…") + "\n")
		}
		if s.SubagentsFinished > 0 {
			b.WriteString("  " + styleDim.Render(fmt.Sprintf("%d finished in this conversation", s.SubagentsFinished)) + "\n")
		}
	}
	if len(s.ToolCalls) > 0 {
		b.WriteString("\n" + styleLabel.Render("recent tool calls") + "\n")
		for _, c := range s.ToolCalls {
			b.WriteString("  " + ansi.Truncate(c, w-2, "…") + "\n")
		}
	}
	return b.String()
}

// elapsed renders a running time: "45s", "1m12s", "2h03m".
func elapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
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
	b.WriteString("\n" + styleDim.Render("Glyphs: ● working  ◐ waiting for input  ○ idle  "+m.marker()+" Enter switches to it   Badges: $ cmd running command  [bg] [parked] [N agents] [sdk] [no-summary] ⚠ summary error"))
	b.WriteString("\n" + styleDim.Render("Subagents: └ rows under their session (● running, ○ quiet for 2 minutes, ✓ finished, shown for a minute); Enter on one acts on its session"))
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
