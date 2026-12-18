//go:build linux || darwin

package tmux

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// testServer starts an isolated tmux server (`tmux -L tam-test-<random>`)
// and kills only that server when the test ends.
type testServer struct {
	t      *testing.T
	name   string
	socket string
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	ts := &testServer{t: t, name: "tam-test-" + hex.EncodeToString(b)}
	t.Cleanup(func() {
		_ = ts.cmd("kill-server").Run()
		// tmux may leave the socket file behind; it is ours, remove it.
		_ = os.Remove(SocketForName(ts.name))
	})
	return ts
}

func (ts *testServer) cmd(args ...string) *exec.Cmd {
	c := exec.Command("tmux", append([]string{"-L", ts.name, "-f", "/dev/null"}, args...)...)
	c.Env = envWithoutTMUX()
	return c
}

func (ts *testServer) run(args ...string) string {
	ts.t.Helper()
	out, err := ts.cmd(args...).CombinedOutput()
	if err != nil {
		ts.t.Fatalf("tmux %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestIntegrationPaneTableAndMapping(t *testing.T) {
	ts := newTestServer(t)
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")

	// Session alpha: a pane whose shell spawns a child we can map back.
	ts.run("new-session", "-d", "-s", "alpha", "-x", "120", "-y", "40",
		"sh", "-c", "sleep 300 & echo $! > "+pidFile+"; wait")
	ts.run("new-window", "-d", "-t", "alpha", "-n", "second", "sleep 300")
	ts.run("split-window", "-d", "-t", "alpha:1", "sleep 300")
	// Session beta: no Claude-like panes; must still appear.
	ts.run("new-session", "-d", "-s", "beta", "sleep 300")
	ts.socket = ts.run("display-message", "-p", "-t", "alpha", "#{socket_path}")

	c := NewClient("tmux")
	snap := c.Snapshot(context.Background(), []string{ts.socket, filepath.Join(dir, "no-such-socket")})
	if len(snap.Servers) != 1 {
		t.Fatalf("servers = %d", len(snap.Servers))
	}
	panes := snap.Servers[0].Panes
	if len(panes) != 4 {
		t.Fatalf("panes = %d: %+v", len(panes), panes)
	}
	sessions := map[string]bool{}
	for _, p := range panes {
		sessions[p.SessionName] = true
		if p.PaneID == "" || p.SessionID == "" || p.WindowID == "" || p.PanePID == 0 || p.PaneTTY == "" {
			t.Errorf("incomplete pane %+v", p)
		}
	}
	if !sessions["alpha"] || !sessions["beta"] {
		t.Fatalf("sessions = %v", sessions)
	}

	var childPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil && len(strings.TrimSpace(string(b))) > 0 {
			childPID, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if childPID == 0 {
		t.Fatal("child pid not written")
	}
	want := ts.run("display-message", "-p", "-t", "alpha:0.0", "#{pane_id}")

	// 1. env: the child inherited TMUX/TMUX_PANE from the pane.
	env, err := OSProc{}.Environ(childPID)
	if err == nil && env["TMUX_PANE"] != "" {
		p, m, ok := Locate(snap, childPID, env, "", OSProc{})
		if !ok || m != ByEnv || p.PaneID != want {
			t.Fatalf("env locate: %+v %v %v", p, m, ok)
		}
	}
	// 2. session-file field only.
	p, m, ok := Locate(snap, childPID, nil, "alpha:@0."+want, OSProc{})
	if !ok || m != ByFile || p.PaneID != want {
		t.Fatalf("file locate: %+v %v %v", p, m, ok)
	}
	// 3. ppid walk only.
	p, m, ok = Locate(snap, childPID, nil, "", OSProc{})
	if !ok || m != ByPPIDWalk || p.PaneID != want {
		t.Fatalf("ppid locate: %+v %v %v", p, m, ok)
	}
	// Our own process is not in this server.
	if _, _, ok := Locate(snap, os.Getpid(), nil, "", OSProc{}); ok {
		t.Fatal("test process should not map to the isolated server")
	}

	// Jump command construction against real ids; switch-client needs a
	// client, so only validate the attach plan's targets resolve.
	plan := PlanJump("tmux", "", p)
	if plan.Kind != "attach" || plan.Argv[2] != ts.socket {
		t.Fatalf("plan: %+v", plan)
	}
	for _, target := range []string{p.SessionID, p.WindowID, p.PaneID} {
		c := exec.Command("tmux", "-S", ts.socket, "display-message", "-p", "-t", target, "#{pane_id}")
		c.Env = envWithoutTMUX()
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("target %s doesn't resolve: %v %s", target, err, out)
		}
	}
}

// --- viewer mode: real clients on isolated servers ---

// sock returns the server's socket path (tmux -L uses SocketForName).
func (ts *testServer) sock() string { return SocketForName(ts.name) }

// viewerLab is an outer server whose panes run real tmux clients of the
// inner servers.
type viewerLab struct {
	t      *testing.T
	outer  *testServer
	inner  *testServer
	inner2 *testServer
}

func newViewerLab(t *testing.T) *viewerLab {
	t.Helper()
	lab := &viewerLab{t: t, outer: newTestServer(t), inner: newTestServer(t), inner2: newTestServer(t)}
	lab.outer.run("new-session", "-d", "-s", "o", "-x", "160", "-y", "45", "sleep 600")
	return lab
}

// attach opens an outer window running `tmux attach-session -t target`
// against srv and waits for the client; it returns the client name and the
// outer pane id hosting it.
func (lab *viewerLab) attach(srv *testServer, target string) (string, string) {
	lab.t.Helper()
	out := lab.outer.run("new-window", "-d", "-P", "-F", "#{pane_tty} #{pane_id}",
		"env -u TMUX tmux -S "+srv.sock()+" attach-session -t "+shellQuote(target))
	f := strings.Fields(out)
	lab.waitClient(srv, f[0], true)
	return f[0], f[1]
}

// waitClient polls srv until client name is (or isn't) attached.
func (lab *viewerLab) waitClient(srv *testServer, name string, present bool) ClientInfo {
	lab.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s, err := NewClient("tmux").ListServer(context.Background(), srv.sock())
		found := false
		var c ClientInfo
		if err == nil {
			for _, x := range s.Clients {
				if x.Name == name {
					found, c = true, x
				}
			}
		}
		if found == present {
			return c
		}
		time.Sleep(50 * time.Millisecond)
	}
	lab.t.Fatalf("client %s present=%v on %s: timed out", name, present, srv.name)
	return ClientInfo{}
}

func (lab *viewerLab) snap(servers ...*testServer) Snapshot {
	var socks []string
	for _, s := range servers {
		socks = append(socks, s.sock())
	}
	return NewClient("tmux").Snapshot(context.Background(), socks)
}

func (lab *viewerLab) client(servers []*testServer, name string) ClientInfo {
	lab.t.Helper()
	c, ok := lab.snap(servers...).FindClient(name)
	if !ok {
		lab.t.Fatalf("client %s not found", name)
	}
	return c
}

func execArgv(argv []string) error {
	c := exec.Command(argv[0], argv[1:]...)
	c.Env = envWithoutTMUX()
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func tmuxAbs(t *testing.T) string {
	p, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	abs, _ := filepath.Abs(p)
	return abs
}

func TestIntegrationViewer(t *testing.T) {
	lab := newViewerLab(t)
	in := lab.inner
	// work: window 0 (one pane), window 1 (two panes, the second inactive).
	in.run("new-session", "-d", "-s", "work", "-x", "150", "-y", "40", "sleep 600")
	in.run("new-window", "-d", "-t", "work", "sleep 600")
	target := in.run("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", "work:1", "sleep 600")
	in.run("new-session", "-d", "-s", "scratch", "sleep 600")
	tamPane := in.run("new-session", "-d", "-s", "tam", "-P", "-F", "#{pane_id}", "sleep 600")
	tamName, _ := lab.attach(in, "tam")
	viewName, _ := lab.attach(in, "scratch")
	own := Own{Socket: in.sock(), PaneID: tamPane}
	path := tmuxAbs(t)
	servers := []*testServer{in}

	// 1. ListServer sees both clients where they are.
	tc := lab.client(servers, tamName)
	vc := lab.client(servers, viewName)
	if tc.SessionName != "tam" || tc.PaneID != tamPane || vc.SessionName != "scratch" || vc.Socket != in.sock() {
		t.Fatalf("clients: %+v %+v", tc, vc)
	}

	// 2. Switch to an inactive pane in an inactive window of another session.
	snap := lab.snap(servers...)
	p, ok := snap.FindPane(in.sock(), target)
	if !ok {
		t.Fatal("target pane missing")
	}
	d := Decide(snap, own, Selection{}, p, path)
	if d.Kind != DecideSwitch || d.Viewer.Name != viewName {
		t.Fatalf("decide: %+v", d)
	}
	if err := execArgv(d.Plan.Argv); err != nil {
		t.Fatal(err)
	}
	vc = lab.client(servers, viewName)
	if vc.SessionName != "work" || vc.PaneID != target {
		t.Fatalf("viewer after switch: %+v", vc)
	}
	if got := in.run("display-message", "-p", "-t", target, "#{window_active} #{pane_active}"); got != "1 1" {
		t.Fatalf("window/pane active = %q", got)
	}
	if now := lab.client(servers, tamName); now != tc {
		t.Fatalf("tam's client moved: %+v -> %+v", tc, now)
	}

	// 3. A second terminal on tam's session is tam's own: not a candidate,
	// and a target in tam's session is refused.
	sharedName, sharedPane := lab.attach(in, "tam")
	snap = lab.snap(servers...)
	for _, c := range Candidates(snap, own.View(snap), false) {
		if c.Name == sharedName || c.Name == tamName {
			t.Fatalf("own client offered as candidate: %s", c.Name)
		}
	}
	tp, _ := snap.FindPane(in.sock(), tamPane)
	if d := Decide(snap, own, Selection{}, tp, path); d.Kind != DecideOwnSession {
		t.Fatalf("own session: %+v", d)
	}
	lab.outer.run("kill-pane", "-t", sharedPane)
	lab.waitClient(in, sharedName, false)

	// 4. Grouped session: g shares tam's windows. A target in a shared
	// window lands in g, not in tam's session.
	tamWin2 := in.run("new-window", "-d", "-t", "tam", "-P", "-F", "#{pane_id}", "sleep 600")
	in.run("new-session", "-d", "-t", "tam", "-s", "g")
	snap = lab.snap(servers...)
	p, _ = snap.FindPane(in.sock(), tamWin2)
	d = Decide(snap, own, Selection{}, p, path)
	if d.Kind != DecideSwitch || d.Target.SessionName != "g" {
		t.Fatalf("grouped decide: %+v", d)
	}
	if err := execArgv(d.Plan.Argv); err != nil {
		t.Fatal(err)
	}
	if vc = lab.client(servers, viewName); vc.SessionName != "g" || vc.PaneID != tamWin2 {
		t.Fatalf("viewer after grouped switch: %+v", vc)
	}
	if now := lab.client(servers, tamName); now != tc {
		t.Fatalf("tam's client moved on grouped switch: %+v -> %+v", tc, now)
	}

	// 5. Zoom: switching to the other pane of a zoomed window unzooms it.
	other := in.run("display-message", "-p", "-t", "work:1.0", "#{pane_id}")
	in.run("resize-pane", "-Z", "-t", target)
	if z := in.run("display-message", "-p", "-t", "work:1", "#{window_zoomed_flag}"); z != "1" {
		t.Fatalf("zoom setup: %q", z)
	}
	snap = lab.snap(servers...)
	p, _ = snap.FindPane(in.sock(), other)
	if err := execArgv(Decide(snap, own, Selection{}, p, path).Plan.Argv); err != nil {
		t.Fatal(err)
	}
	if z := in.run("display-message", "-p", "-t", "work:1", "#{window_zoomed_flag}"); z != "0" {
		t.Fatalf("still zoomed: %q", z)
	}

	// 6. Handover: target on inner2 moves the viewer there, same name.
	in2 := lab.inner2
	far := in2.run("new-session", "-d", "-s", "far", "-P", "-F", "#{pane_id}", "sleep 600")
	in2.run("split-window", "-d", "-t", "far", "sleep 600")
	both := []*testServer{in, in2}
	snap = lab.snap(both...)
	p, _ = snap.FindPane(in2.sock(), far)
	d = Decide(snap, own, Selection{Last: viewName}, p, path)
	if d.Kind != DecideHandover || d.Viewer.Name != viewName {
		t.Fatalf("handover decide: %+v", d)
	}
	if err := execArgv(d.Plan.Argv); err != nil {
		t.Fatal(err)
	}
	moved := lab.waitClient(in2, viewName, true)
	lab.waitClient(in, viewName, false)
	if moved.PaneID != far || moved.SessionName != "far" {
		t.Fatalf("after handover: %+v", moved)
	}
	if now := lab.client(both, tamName); now != tc {
		t.Fatalf("tam's client moved on handover: %+v -> %+v", tc, now)
	}

	// 7. Viewer gone: its terminal closes, then a switch reports it.
	goneName, gonePane := lab.attach(in, "scratch")
	stale := lab.client(servers, goneName)
	lab.outer.run("kill-pane", "-t", gonePane)
	lab.waitClient(in, goneName, false)
	snap = lab.snap(servers...)
	p, _ = snap.FindPane(in.sock(), target)
	tg, _ := ResolveTarget(snap, own.View(snap), p, &stale)
	if err := execArgv(PlanViewer(path, stale, tg).Argv); !IsClientMissing(err) {
		t.Fatalf("missing client: %v", err)
	}

	// 8. Launch and adoption without a GUI: the template opens an outer
	// window whose shell attaches at the target.
	snap = lab.snap(servers...)
	before := map[string]bool{}
	for _, c := range snap.Clients() {
		before[c.Name] = true
	}
	p, _ = snap.FindPane(in.sock(), target)
	tg, _ = ResolveTarget(snap, own.View(snap), p, nil)
	argv, err := LaunchArgv([]string{"tmux", "-L", lab.outer.name, "new-window", "-d", "env -u TMUX {attach_sh}"},
		LaunchVars{Tmux: path, Socket: tg.Socket, Target: tg.String()})
	if err != nil {
		t.Fatal(err)
	}
	done, err := StartDetached(argv)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("launcher: %v", err)
	}
	var adopted ClientInfo
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline) && adopted.Name == ""; time.Sleep(50 * time.Millisecond) {
		s := lab.snap(servers...)
		for _, c := range Candidates(s, own.View(s), true) {
			if !before[c.Name] {
				adopted = c
			}
		}
	}
	if adopted.Name == "" || adopted.PaneID != target || adopted.SessionName != "work" {
		t.Fatalf("launch: adopted %+v", adopted)
	}
	if now := lab.client(servers, tamName); now != tc {
		t.Fatalf("tam's client moved on launch: %+v -> %+v", tc, now)
	}
}
