package ui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/sergenikov/tam/internal/state"
)

const longSummary = "Rewriting token validation to use the new JWKS cache, then running the gateway integration tests against the staging identity provider."

// screenLine is the list line (0 = first line under the header) where the
// session's row starts, or -1 when it isn't drawn.
func screenLine(m Model, key string) int {
	start, end := m.visibleRange()
	line := 0
	for i := start; i < end; i++ {
		if m.rows[i].header == "" && m.rows[i].session.Key == key {
			return line
		}
		line += m.rowLines(i)
	}
	return -1
}

func bodyLines(m Model) []string {
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	return lines[1 : len(lines)-1]
}

func TestWrapSummary(t *testing.T) {
	for _, c := range []struct {
		w, lines int
		cut      bool
	}{{35, 3, true}, {55, 3, false}, {75, 2, false}, {115, 2, false}} {
		got := wrapSummary(longSummary, c.w, 3)
		if len(got) != 3 {
			t.Fatalf("w=%d: %d lines", c.w, len(got))
		}
		n := 0
		for _, l := range got {
			if ansi.StringWidth(l) > c.w {
				t.Errorf("w=%d: line too wide: %q", c.w, l)
			}
			if l != "" {
				n++
			}
		}
		if n != c.lines || strings.HasSuffix(got[n-1], "…") != c.cut {
			t.Errorf("w=%d: %q", c.w, got)
		}
	}
	if got := wrapSummary("", 30, 3); !reflect.DeepEqual(got, []string{"…", "", ""}) {
		t.Errorf("empty: %q", got)
	}
	if got := wrapSummary("a\n\n  b\tc", 30, 2); !reflect.DeepEqual(got, []string{"a b c", ""}) {
		t.Errorf("whitespace: %q", got)
	}
	long := strings.Repeat("x", 50)
	if got := wrapSummary("see "+long, 20, 3); got[0] != "see" || got[1] != strings.Repeat("x", 20) || got[2] != strings.Repeat("x", 19)+"…" {
		t.Errorf("hard break: %q", got)
	}
	if got := wrapSummary(longSummary, 1, 2); len(got) != 2 || ansi.StringWidth(got[1]) > 1 {
		t.Errorf("w=1: %q", got)
	}
}

func TestColumnDropping(t *testing.T) {
	m, _, _ := newTest(t, nil)
	for _, c := range []struct {
		w, titleW            int
		project, branch, loc bool
	}{
		{120, 65, true, true, true}, {75, 20, true, true, true}, {74, 36, true, false, true},
		{60, 22, true, false, true}, {58, 20, true, false, true}, {57, 34, false, false, true},
		{50, 27, false, false, true}, {43, 20, false, false, true}, {42, 32, false, false, false}, {40, 30, false, false, false},
	} {
		l := m.layout(c.w)
		if l.titleW != c.titleW || l.project != c.project || l.branch != c.branch || l.loc != c.loc {
			t.Errorf("w=%d: %+v", c.w, l)
		}
	}
	a := m.rows[0].session
	for _, c := range []struct {
		w    int
		want []string
		not  []string
	}{
		{120, []string{"api-gateway", "feat/auth", "▸main:2.1", "3m"}, nil},
		{60, []string{"api-gateway", "▸main:2.1", "3m"}, []string{"feat/auth"}},
		{50, []string{"▸main:2.1", "3m"}, []string{"api-gateway"}},
		{40, []string{"Refactor auth middleware", "3m"}, []string{"main:2.1"}},
	} {
		l1 := ansi.Strip(m.renderRow(a, m.layout(c.w), true, true, false)[0])
		for _, s := range c.want {
			if !strings.Contains(l1, s) {
				t.Errorf("w=%d: missing %q in %q", c.w, s, l1)
			}
		}
		for _, s := range c.not {
			if strings.Contains(l1, s) {
				t.Errorf("w=%d: unexpected %q in %q", c.w, s, l1)
			}
		}
	}
}

// TestRenderRowWidths checks the row renderer itself (View truncates every
// line to the terminal, which would hide an overflow).
func TestRenderRowWidths(t *testing.T) {
	badged := state.Session{Key: "x", Title: "Nightly watch job", Kind: "bg", Entrypoint: "sdk-ts", NoTranscript: true,
		SummaryState: state.SummaryNone, SummaryErr: "boom", Summary: longSummary, Status: state.Idle, LastActivity: time.Now().Add(-2 * time.Hour)}
	for _, glyphs := range []string{"emoji", "text"} {
		m, _, _ := newTest(t, func(o *Options) { o.Glyphs = glyphs })
		ss := append([]state.Session{badged}, m.snap.Sessions...)
		for w := 1; w <= 200; w++ {
			l := m.layout(w)
			for _, s := range ss {
				for _, sel := range []bool{false, true} {
					lines := m.renderRow(s, l, s.Tmux != nil, true, sel)
					if len(lines) != 4 {
						t.Fatalf("%s w=%d %s: %d lines", glyphs, w, s.Key, len(lines))
					}
					for i, line := range lines {
						if got := ansi.StringWidth(line); got != w {
							t.Fatalf("%s w=%d %s line %d: width %d: %q", glyphs, w, s.Key, i, got, ansi.Strip(line))
						}
					}
					age := Ago(m.now, s.LastActivity)
					if w >= 11 && !strings.HasSuffix(ansi.Strip(lines[0]), age) {
						t.Fatalf("%s w=%d %s: line 1 doesn't end with %q: %q", glyphs, w, s.Key, age, ansi.Strip(lines[0]))
					}
				}
			}
		}
		// Badges: at 60 columns they'd leave the title unreadable, so they
		// lead the summary instead; at 120 they stay on line 1.
		lines := m.renderRow(badged, m.layout(60), false, false, false)
		if l1 := ansi.Strip(lines[0]); !strings.Contains(l1, "Nightly watch job") || strings.Contains(l1, "[bg") {
			t.Errorf("60: line 1 %q", l1)
		}
		if l2 := ansi.Strip(lines[1]); !strings.HasPrefix(strings.TrimSpace(l2), "[bg,sdk,no-transcript,no-summary] ⚠ Rewriting") {
			t.Errorf("60: summary %q", l2)
		}
		if l1 := ansi.Strip(m.renderRow(badged, m.layout(120), false, false, false)[0]); !strings.Contains(l1, "Nightly watch job") || !strings.Contains(l1, "[bg,sdk,no-transcript,no-summary] ⚠") {
			t.Errorf("120: line 1 %q", l1)
		}
	}
}

func TestViewSizes(t *testing.T) {
	for _, glyphs := range []string{"emoji", "text"} {
		m, _, _ := newTest(t, func(o *Options) { o.Glyphs = glyphs })
		for _, detail := range []bool{false, true} {
			m.showDetail = detail
			for w := 1; w <= 200; w++ {
				for _, h := range []int{3, 5, 12, 30} {
					m = update(m, tea.WindowSizeMsg{Width: w, Height: h})
					lines := strings.Split(m.View(), "\n")
					if len(lines) != h {
						t.Fatalf("%s %dx%d detail=%v: %d lines", glyphs, w, h, detail, len(lines))
					}
					for i, l := range lines {
						if ansi.StringWidth(l) > w {
							t.Fatalf("%s %dx%d detail=%v line %d: width %d", glyphs, w, h, detail, i, ansi.StringWidth(l))
						}
					}
				}
			}
		}
	}
	// The summary sits under the title at every width, cut at 3 lines.
	for _, w := range []int{40, 60, 80, 120} {
		m, _, _ := newTest(t, nil)
		m = update(m, tea.WindowSizeMsg{Width: w, Height: 30})
		body := bodyLines(m)
		if !strings.Contains(body[0], "Refactor auth") || !strings.Contains(body[1], "Rewriting token validation.") || strings.TrimSpace(body[2]) != "" {
			t.Fatalf("w=%d:\n%s", w, strings.Join(body, "\n"))
		}
	}
	// summary_lines = 0: one-line rows, summary column from 90 columns.
	m, _, _ := newTest(t, func(o *Options) { o.SummaryLines = 0 })
	body := bodyLines(m)
	if !strings.Contains(body[0], "Rewriting token") || !strings.Contains(body[1], "Fix flaky") {
		t.Fatalf("one-line rows:\n%s", strings.Join(body, "\n"))
	}
	m = update(m, tea.WindowSizeMsg{Width: 80, Height: 30})
	if body := bodyLines(m); strings.Contains(body[0], "Rewriting") {
		t.Fatalf("no summary column below 90: %q", body[0])
	}
}

func TestSwitchMarker(t *testing.T) {
	for glyphs, marker := range map[string]string{"emoji": "💻", "text": ">_", "": "💻"} {
		m, _, _ := newTest(t, func(o *Options) { o.Glyphs = glyphs })
		body := bodyLines(m)
		// a (tmux) is row 0, b (no tmux) row 1; rows are 4 lines.
		if got := ansi.Cut(body[0], 2, 4); got != marker {
			t.Errorf("%q: marker %q in %q", glyphs, got, body[0])
		}
		if got := ansi.Cut(body[4], 2, 4); got != "  " {
			t.Errorf("%q: non-switchable marker cell %q", glyphs, got)
		}
		if ansi.Cut(body[0], 5, 13) != "Refactor" || ansi.Cut(body[4], 5, 13) != "Fix flak" {
			t.Errorf("%q: titles not aligned:\n%s\n%s", glyphs, body[0], body[4])
		}
	}
}

// TestSwitchMarkerFollowsEnter: the marker means "Enter switches to it from
// here", using the same decision as Enter.
func TestSwitchMarkerFollowsEnter(t *testing.T) {
	marked := func(m Model) string {
		var out []string
		sw := m.switchable()
		for _, r := range m.rows {
			if sw(r.session) {
				out = append(out, r.session.Key)
			}
		}
		return strings.Join(out, ",")
	}
	// tam in session main (where a is).
	ownMain := func() state.Snapshot {
		snap := viewerSnapshot(viewerC)
		snap.OwnPane = "%4"
		tc := tamC
		tc.SessionName, tc.SessionID, tc.WindowID, tc.PaneID = "main", "$1", "@2", "%4"
		snap.Tmux.Servers[0].Clients = append(snap.Tmux.Servers[0].Clients, tc)
		return snap
	}
	shared := tamC
	shared.Name = "/dev/pts/3"
	for _, c := range []struct {
		name string
		snap state.Snapshot
		mod  func(*Options)
		want string
	}{
		{"viewer: switch and handover", viewerSnapshot(tamC, viewerC), nil, "a,e"},
		{"own session refused", ownMain(), nil, "e"},
		{"own session refused even with launch", ownMain(), func(o *Options) { o.Viewer.Launch = []string{"term"} }, "e"},
		{"popup: in place", ownMain(), func(o *Options) { o.Popup = true }, "a,e"},
		{"viewer off: in place", ownMain(), func(o *Options) { o.Viewer.Mode = "off" }, "a,e"},
		{"no viewer, launch", viewerSnapshot(tamC), nil, "a,e"},
		{"no viewer, inplace", viewerSnapshot(tamC), func(o *Options) { o.Viewer.OnNoViewer = "inplace" }, "a,e"},
		{"no viewer, message", viewerSnapshot(tamC), func(o *Options) { o.Viewer.OnNoViewer = "message" }, ""},
		{"stale pin", viewerSnapshot(tamC), func(o *Options) { o.Viewer.Pin = "pts/7" }, ""},
		{"shared session", viewerSnapshot(tamC, shared), nil, ""},
	} {
		m, _ := newViewerTest(t, c.snap, c.mod)
		if got := marked(m); got != c.want {
			t.Errorf("%s: marked %q, want %q", c.name, got, c.want)
		}
	}
	// The rendered row carries it.
	m, _ := newViewerTest(t, ownMain(), func(o *Options) { o.SummaryLines = 0 })
	body := bodyLines(m)
	if !strings.Contains(body[0], "Auth") || ansi.Cut(body[0], 2, 4) != "  " || !strings.Contains(body[1], "Elsewhere") || ansi.Cut(body[1], 2, 4) != "💻" {
		t.Fatalf("render:\n%s", strings.Join(body, "\n"))
	}
	// A handover in progress refuses; a launch in progress takes the target.
	m, _ = newViewerTest(t, viewerSnapshot(tamC), nil)
	m.vs.pending = &pendingViewer{kind: "handover"}
	if got := marked(m); got != "" {
		t.Errorf("handover pending: %q", got)
	}
	m.vs.pending.kind = "launch"
	if got := marked(m); got != "a,e" {
		t.Errorf("launch pending: %q", got)
	}
}

// TestRowsStayPut: in the default order, status flips, activity, summaries
// changing text and length, and a tmux location appearing move no row and
// leave the cursor where it is; a new session goes to the bottom.
func TestRowsStayPut(t *testing.T) {
	m, _, _ := newTest(t, nil)
	m = update(m, tea.WindowSizeMsg{Width: 80, Height: 14}) // 12 list lines: 3 rows of 4
	m = press(m, "j")                                       // b
	order := titles(m)
	where := map[string]int{}
	for _, k := range []string{"a", "b", "c", "d"} {
		where[k] = screenLine(m, k)
	}
	if where["c"] != 8 || where["d"] != -1 {
		t.Fatalf("setup: %v", where)
	}
	projects := map[string]string{"a": "api-gateway", "b": "mv-ui", "c": "infra"}
	check := func(step string) {
		t.Helper()
		if got := titles(m); !reflect.DeepEqual(got, order) {
			t.Fatalf("%s: order %v", step, got)
		}
		if s, _ := m.selected(); s.Key != "b" || m.offset != 0 {
			t.Fatalf("%s: selected %q offset %d", step, s.Key, m.offset)
		}
		body := bodyLines(m)
		for k, line := range where {
			if got := screenLine(m, k); got != line {
				t.Fatalf("%s: %s moved from line %d to %d", step, k, line, got)
			}
			if p := projects[k]; p != "" && !strings.Contains(body[line], p) {
				t.Fatalf("%s: line %d isn't %s:\n%s", step, line, k, strings.Join(body, "\n"))
			}
		}
	}
	snap := testSnapshot()
	steps := []func(){
		func() { snap.Sessions[0].Status, snap.Sessions[2].Status = state.Idle, state.Working },
		func() { snap.Sessions[1].Status = state.Waiting; snap.Sessions[1].LastActivity = time.Now() },
		func() { snap.Sessions[0].Summary = ""; snap.Sessions[1].Summary = longSummary + " " + longSummary },
		func() { snap.Sessions[2].Summary = "short" },
		func() {
			snap.Sessions[1].Tmux = &state.TmuxLoc{Socket: sock, SessionName: "w", SessionID: "$9", WindowID: "@9", PaneID: "%99"}
		},
	}
	for i, step := range steps {
		step()
		m = update(m, snapshotMsg(snap))
		check(fmt.Sprintf("step %d", i))
	}
	snap.Sessions = append(snap.Sessions, state.Session{Key: "n", Title: "New one", Project: "new", StartedAt: time.Now()})
	m = update(m, snapshotMsg(snap))
	if got := titles(m); got[len(got)-1] != "New one" {
		t.Fatalf("new session not last: %v", got)
	}
	order = titles(m)
	check("new session")
}

func withoutKey(snap state.Snapshot, key string) state.Snapshot {
	var ss []state.Session
	for _, s := range snap.Sessions {
		if s.Key != key {
			ss = append(ss, s)
		}
	}
	snap.Sessions = ss
	return snap
}

func TestSessionEndsCursorStays(t *testing.T) {
	m, _, _ := newTest(t, nil)
	m = press(m, "j", "j") // c, index 2
	m = update(m, snapshotMsg(withoutKey(testSnapshot(), "c")))
	if s, _ := m.selected(); s.Key != "d" || m.cursor != 2 {
		t.Fatalf("ended: on %q at %d", s.Key, m.cursor)
	}
	// It comes back (a briefly unreadable file): the cursor returns.
	m = update(m, snapshotMsg(testSnapshot()))
	if s, _ := m.selected(); s.Key != "c" {
		t.Fatalf("returned: on %q", s.Key)
	}
	// After an explicit move, a returning session doesn't take the cursor.
	m = update(m, snapshotMsg(withoutKey(testSnapshot(), "c")))
	m = press(m, "k") // b
	m = update(m, snapshotMsg(testSnapshot()))
	if s, _ := m.selected(); s.Key != "b" {
		t.Fatalf("after move: on %q", s.Key)
	}
	// The last row ends: the new last row.
	m = press(m, "G")
	m = update(m, snapshotMsg(withoutKey(testSnapshot(), "d")))
	if s, _ := m.selected(); s.Key != "c" {
		t.Fatalf("last ended: on %q", s.Key)
	}
	// A session above the cursor ends: the cursor keeps its session.
	m = update(m, snapshotMsg(withoutKey(withoutKey(testSnapshot(), "d"), "a")))
	if s, _ := m.selected(); s.Key != "c" || m.cursor != 1 {
		t.Fatalf("above ended: on %q at %d", s.Key, m.cursor)
	}
}

func TestFilterMovesCursorToFirstMatch(t *testing.T) {
	m, _, _ := newTest(t, nil)
	m = press(m, "j", "j") // c
	m = press(m, "/", "z", "e")
	// c is filtered out (not ended): the cursor goes to the first match.
	if s, _ := m.selected(); s.Key != "d" || m.lostKey != "" {
		t.Fatalf("filter: on %q lost %q (%v)", s.Key, m.lostKey, titles(m))
	}
	m = press(m, "esc")
	m = press(m, "g", "g", "/", "a", "u", "t", "h")
	if s, _ := m.selected(); s.Key != "a" {
		t.Fatalf("still matching: on %q", s.Key)
	}
}

// manySnapshot has n idle sessions in tmux sessions g0..g2, the newest
// activity first; s0 started first.
func manySnapshot(n int) state.Snapshot {
	now := time.Now()
	var ss []state.Session
	for i := 0; i < n; i++ {
		s := state.Session{Key: fmt.Sprintf("s%d", i), Title: fmt.Sprintf("Session %d", i), Project: "p", Status: state.Idle,
			Summary: "Doing things.", StartedAt: now.Add(-time.Duration(n-i) * time.Hour), LastActivity: now.Add(-time.Duration(i) * time.Minute)}
		if i%4 != 3 {
			g := fmt.Sprintf("g%d", i%3)
			s.Tmux = &state.TmuxLoc{Socket: sock, SessionName: g, SessionID: "$" + g, WindowID: "@1", PaneID: fmt.Sprintf("%%%d", i)}
		}
		ss = append(ss, s)
	}
	return state.Snapshot{Sessions: ss, TmuxAvailable: true, Summarizer: "on"}
}

func TestScreenLineKeptInDynamicSort(t *testing.T) {
	m, _, _ := newTest(t, nil)
	m = update(m, snapshotMsg(manySnapshot(10)))
	m = update(m, tea.WindowSizeMsg{Width: 80, Height: 22}) // 20 list lines: 5 rows
	m = press(m, "s")                                       // status: s0..s9 by activity
	m = press(m, "g", "g", "j", "j", "j", "j", "j")         // s5, on the last visible line
	if s, _ := m.selected(); s.Key != "s5" {
		t.Fatalf("setup: %q", s.Key)
	}
	line := screenLine(m, "s5")
	if line != 16 || m.offset != 1 {
		t.Fatalf("setup: line %d offset %d", line, m.offset)
	}
	snap := manySnapshot(10)
	snap.Sessions[5].LastActivity = snap.Sessions[7].LastActivity.Add(-time.Second) // s5 drops to index 7
	m = update(m, snapshotMsg(snap))
	if s, _ := m.selected(); s.Key != "s5" || m.cursor != 7 {
		t.Fatalf("moved: %q at %d", s.Key, m.cursor)
	}
	if got := screenLine(m, "s5"); got != line {
		t.Fatalf("screen line %d → %d (offset %d)", line, got, m.offset)
	}
}

func TestScrollingWithHeaders(t *testing.T) {
	m, _, _ := newTest(t, nil)
	m = update(m, snapshotMsg(manySnapshot(9)))
	m = update(m, tea.WindowSizeMsg{Width: 80, Height: 12}) // 10 list lines
	m = press(m, "o")
	lh := m.listHeight()
	visible := func(step string) {
		t.Helper()
		if m.cursor < m.offset || m.linesBetween(m.offset, m.cursor+1) > lh {
			t.Fatalf("%s: cursor %d not visible from offset %d", step, m.cursor, m.offset)
		}
		if m.offset > 0 && m.linesBetween(m.offset-1, len(m.rows)) <= lh {
			t.Fatalf("%s: blank space at the bottom with rows hidden above (offset %d)", step, m.offset)
		}
	}
	m = press(m, "g", "g")
	for i := 0; i < len(m.rows); i++ {
		m = press(m, "j")
		visible(fmt.Sprintf("j %d", i))
	}
	m = press(m, "G")
	visible("G")
	if s, _ := m.selected(); s.Key != m.rows[len(m.rows)-1].session.Key {
		t.Fatal("G should select the last row")
	}
	m = press(m, "g", "g")
	if m.offset != 0 || m.rows[0].header == "" {
		t.Fatalf("gg: offset %d", m.offset)
	}
	// k back up to the first session of a group shows its header.
	m = press(m, "G")
	for m.cursor > 0 && m.rows[m.cursor-1].header == "" {
		m = press(m, "k")
	}
	if m.offset != m.cursor-1 {
		t.Fatalf("header above cursor %d hidden (offset %d)", m.cursor, m.offset)
	}
	// pgdown moves by the number of rows fully visible.
	m = press(m, "g", "g")
	start, end := m.visibleRange()
	before := m.cursor
	m = update(m, tea.KeyMsg{Type: tea.KeyPgDown})
	if want := min(before+end-start, len(m.rows)-1); m.cursor != want && m.cursor != want+1 {
		t.Fatalf("pgdown: %d → %d, page %d", before, m.cursor, end-start)
	}
	visible("pgdown")
}

func click(m Model, x, y int) Model {
	return update(m, tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
}

func TestMouseRows(t *testing.T) {
	selected := func(m Model) string { s, _ := m.selected(); return s.Key }
	m, _, _ := newTest(t, nil) // 120x30; rows a, b, c, d of 4 lines from y=1
	if m = click(m, 10, 7); selected(m) != "b" {
		t.Fatalf("second summary line of row 2: %q", selected(m))
	}
	if m = click(m, 10, 20); selected(m) != "b" {
		t.Fatalf("below the last row: %q", selected(m))
	}
	// offset > 0
	m = update(m, tea.WindowSizeMsg{Width: 120, Height: 12})
	m = press(m, "G")
	if m.offset != 2 {
		t.Fatalf("offset %d", m.offset)
	}
	if m = click(m, 10, 1); selected(m) != "c" {
		t.Fatalf("offset click: %q", selected(m))
	}
	// grouped: header lines do nothing, the row under them selects.
	m, _, _ = newTest(t, nil)
	m = press(m, "j", "o") // b; rows: # main, a, # not in tmux, b, c, d
	if m = click(m, 10, 1); selected(m) != "b" {
		t.Fatalf("header click: %q", selected(m))
	}
	if m = click(m, 10, 3); selected(m) != "a" {
		t.Fatalf("grouped click: %q", selected(m))
	}
	if m = click(m, 10, 7); selected(m) != "b" {
		t.Fatalf("grouped click 2: %q", selected(m))
	}
	// detail pane at the bottom: rows below the list height don't count.
	m, _, _ = newTest(t, nil)
	m = press(m, "d")
	if _, lh := m.listSize(); lh != 16 {
		t.Fatalf("list height %d", lh)
	}
	if m = click(m, 10, 5); selected(m) != "b" {
		t.Fatalf("detail bottom: %q", selected(m))
	}
	if m = click(m, 10, 17); selected(m) != "b" {
		t.Fatalf("click on the detail pane: %q", selected(m))
	}
	// detail pane on the right: clicks there do nothing.
	m, _, _ = newTest(t, nil)
	m = update(m, tea.WindowSizeMsg{Width: 160, Height: 30})
	m = press(m, "d")
	if m = click(m, 100, 5); selected(m) != "a" {
		t.Fatalf("detail right: %q", selected(m))
	}
	if m = click(m, 10, 5); selected(m) != "b" {
		t.Fatalf("list left of detail: %q", selected(m))
	}
}

func TestDoubleClickComparesSessions(t *testing.T) {
	press1 := tea.MouseMsg{X: 10, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}
	m, _, _ := newTest(t, nil)
	m = press(m, "s") // status: c, a, b, d
	if cmd := m.handleMouse(press1); cmd != nil {
		t.Fatal("single click jumped")
	}
	// A re-sort puts another session under the pointer before the second click.
	snap := testSnapshot()
	snap.Sessions[2].Status = state.Idle // c drops; a is first
	m = update(m, snapshotMsg(snap))
	if m.rows[0].session.Key != "a" {
		t.Fatalf("setup: %v", titles(m))
	}
	if cmd := m.handleMouse(press1); cmd != nil {
		t.Fatal("clicks on two sessions counted as a double-click")
	}
	if cmd := m.handleMouse(press1); cmd == nil {
		t.Fatal("double-click on one session didn't jump")
	}
}
