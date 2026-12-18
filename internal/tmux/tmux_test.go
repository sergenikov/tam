package tmux

import (
	"errors"
	"reflect"
	"testing"

	"github.com/sergenikov/tam/internal/proc"
)

func row(fields ...string) string {
	s := ""
	for i, f := range fields {
		if i > 0 {
			s += "\t"
		}
		s += f
	}
	return s + "\n"
}

func TestParsePanesDedupe(t *testing.T) {
	out := row("work", "$0", "0", "1", "@3", "editor", "1", "0", "%4", "100", "/dev/pts/4", "claude", "1") +
		// same pane via a grouped, attached session: preferred
		row("work-2", "$5", "1", "1", "@3", "editor", "1", "0", "%4", "100", "/dev/pts/4", "claude", "1") +
		row("ops", "$1", "0", "0", "@7", "sh", "1", "0", "%9", "200", "/dev/pts/9", "bash", "1") +
		"malformed line\n"
	panes := ParsePanes([]byte(out), "/tmp/s")
	if len(panes) != 2 {
		t.Fatalf("got %d panes", len(panes))
	}
	if panes[0].SessionName != "work-2" || !panes[0].SessionAttached || panes[0].PanePID != 100 || panes[0].WindowIndex != 1 {
		t.Fatalf("dedupe: %+v", panes[0])
	}
	if panes[1].Location() != "ops:0.0" || panes[1].Socket != "/tmp/s" {
		t.Fatalf("pane 2: %+v", panes[1])
	}
}

func TestSocketFromEnv(t *testing.T) {
	cases := map[string]string{
		"/tmp/tmux-1000/default,1766,0": "/tmp/tmux-1000/default",
		"/tmp/odd,name/sock,12,3":       "/tmp/odd,name/sock",
		"":                              "",
	}
	for in, want := range cases {
		if got := SocketFromEnv(in); got != want {
			t.Errorf("SocketFromEnv(%q) = %q", in, got)
		}
	}
}

func TestParseFileTmux(t *testing.T) {
	if id, ok := ParseFileTmux("0:@3.%4"); !ok || id != "%4" {
		t.Fatalf("got %q %v", id, ok)
	}
	if id, ok := ParseFileTmux("my.session:@12.%105"); !ok || id != "%105" {
		t.Fatalf("got %q %v", id, ok)
	}
	if _, ok := ParseFileTmux("garbage"); ok {
		t.Fatal("want !ok")
	}
}

type fakeProc struct {
	env   map[int]map[string]string
	info  map[int]proc.Info
	ttys  map[string]uint64
	calls int
}

func (f *fakeProc) Environ(pid int) (map[string]string, error) { return f.env[pid], nil }
func (f *fakeProc) Info(pid int) (proc.Info, error) {
	f.calls++
	i, ok := f.info[pid]
	if !ok {
		return proc.Info{}, errors.New("no such process")
	}
	return i, nil
}
func (f *fakeProc) TTYDevice(p string) (uint64, error) {
	d, ok := f.ttys[p]
	if !ok {
		return 0, errors.New("no tty")
	}
	return d, nil
}
func (f *fakeProc) SameTTY(a, b uint64) bool { return a != 0 && a == b }

func testSnap() Snapshot {
	return Snapshot{Servers: []Server{
		{Socket: "/s/a", Panes: []Pane{
			{Socket: "/s/a", SessionID: "$0", WindowID: "@1", PaneID: "%1", PanePID: 10, PaneTTY: "/dev/pts/1"},
			{Socket: "/s/a", SessionID: "$0", WindowID: "@1", PaneID: "%2", PanePID: 20, PaneTTY: "/dev/pts/2"},
		}},
		{Socket: "/s/b", Panes: []Pane{
			{Socket: "/s/b", SessionID: "$0", WindowID: "@1", PaneID: "%1", PanePID: 30, PaneTTY: "/dev/pts/3"},
			{Socket: "/s/b", SessionID: "$0", WindowID: "@2", PaneID: "%7", PanePID: 40, PaneTTY: "/dev/pts/4"},
		}},
	}}
}

func TestLocateByEnv(t *testing.T) {
	fp := &fakeProc{
		info: map[int]proc.Info{100: {PID: 100, PPID: 999, TTY: 3}},
		ttys: map[string]uint64{"/dev/pts/1": 1, "/dev/pts/3": 3},
	}
	env := map[string]string{"TMUX": "/s/b,1,0", "TMUX_PANE": "%1"}
	p, m, ok := Locate(testSnap(), 100, env, "", fp)
	if !ok || m != ByEnv || p.Socket != "/s/b" || p.PaneID != "%1" {
		t.Fatalf("got %+v %v %v", p, m, ok)
	}
}

func TestLocateEnvRejectedByTTY(t *testing.T) {
	// Inherited env points at %2 but the process's tty is pts/4 (%7), and its
	// parent chain leads to pane pid 40.
	fp := &fakeProc{
		info: map[int]proc.Info{100: {PID: 100, PPID: 40, TTY: 4}, 40: {PID: 40, PPID: 1}},
		ttys: map[string]uint64{"/dev/pts/2": 2, "/dev/pts/4": 4},
	}
	env := map[string]string{"TMUX": "/s/a,1,0", "TMUX_PANE": "%2"}
	p, m, ok := Locate(testSnap(), 100, env, "", fp)
	if !ok || m != ByPPIDWalk || p.PaneID != "%7" {
		t.Fatalf("got %+v %v %v", p, m, ok)
	}
}

func TestLocateByFileField(t *testing.T) {
	fp := &fakeProc{
		info: map[int]proc.Info{100: {PID: 100, PPID: 1, TTY: 4}},
		ttys: map[string]uint64{"/dev/pts/4": 4},
	}
	p, m, ok := Locate(testSnap(), 100, nil, "x:@2.%7", fp)
	if !ok || m != ByFile || p.PaneID != "%7" {
		t.Fatalf("got %+v %v %v", p, m, ok)
	}
	// %1 is ambiguous across servers: must not be accepted.
	fp.info[100] = proc.Info{PID: 100, PPID: 1, TTY: 1}
	fp.ttys["/dev/pts/1"] = 1
	if _, _, ok := Locate(testSnap(), 100, nil, "x:@1.%1", fp); ok {
		t.Fatal("ambiguous pane id must not map")
	}
}

func TestLocateByPPIDWalk(t *testing.T) {
	fp := &fakeProc{info: map[int]proc.Info{
		100: {PID: 100, PPID: 101}, 101: {PID: 101, PPID: 20}, 20: {PID: 20, PPID: 1},
	}}
	p, m, ok := Locate(testSnap(), 100, nil, "", fp)
	if !ok || m != ByPPIDWalk || p.PaneID != "%2" || p.Socket != "/s/a" {
		t.Fatalf("got %+v %v %v", p, m, ok)
	}
	fp.info = map[int]proc.Info{100: {PID: 100, PPID: 1}}
	if _, _, ok := Locate(testSnap(), 100, nil, "", fp); ok {
		t.Fatal("not in tmux should not map")
	}
}

func TestPlanJump(t *testing.T) {
	target := Pane{Socket: "/tmp/tmux-1/default", SessionID: "$3", WindowID: "@7", PaneID: "%12"}
	sw := PlanJump("tmux", "/tmp/tmux-1/default", target)
	if sw.Kind != "switch" || !reflect.DeepEqual(sw.Argv, []string{"tmux", "-S", "/tmp/tmux-1/default", "switch-client", "-t", "%12"}) {
		t.Fatalf("switch: %+v", sw)
	}
	at := PlanJump("tmux", "", target)
	want := []string{"tmux", "-S", "/tmp/tmux-1/default", "attach-session", "-t", "$3", ";", "select-window", "-t", "@7", ";", "select-pane", "-t", "%12"}
	if at.Kind != "attach" || !reflect.DeepEqual(at.Argv, want) {
		t.Fatalf("attach: %+v", at)
	}
	dt := PlanJump("tmux", "/tmp/other", target)
	wantE := "tmux -S /tmp/tmux-1/default attach-session -t '$3' ';' select-window -t @7 ';' select-pane -t %12"
	if dt.Kind != "detach" || !reflect.DeepEqual(dt.Argv, []string{"tmux", "-S", "/tmp/other", "detach-client", "-E", wantE}) {
		t.Fatalf("detach: %#v", dt)
	}
	if got := ShellJoin([]string{"it's", "a b"}); got != `'it'\''s' 'a b'` {
		t.Fatalf("quote: %s", got)
	}
}
