package tmux

import (
	"reflect"
	"strings"
	"testing"
)

// crow builds a "C\t…" list-clients row.
func crow(fields ...string) string { return "C\t" + strings.TrimSuffix(row(fields...), "\n") + "\n" }

func TestParseServerPanesClientsLinks(t *testing.T) {
	out := "P\t" + row("tam", "$1", "1", "0", "@2", "tam", "1", "0", "%2", "10", "/dev/pts/2", "tam", "1") +
		// grouped session g shares window @2
		"P\t" + row("g", "$2", "1", "0", "@2", "tam", "1", "0", "%2", "10", "/dev/pts/2", "tam", "1") +
		"P\t" + row("work", "$0", "1", "1", "@0", "ed", "1", "0", "%0", "20", "/dev/pts/3", "claude", "1") +
		crow("/dev/pts/12", "work", "$0", "@0", "1", "%0", "0", "500", "1797620622", "0", "0") +
		crow("/dev/pts/13", "tam", "$1", "@2", "0", "%2", "0", "501", "1797620630", "1", "1") +
		"C\tshort\tline\n" + "garbage\n"
	srv := ParseServer([]byte(out), "/s")
	if len(srv.Panes) != 2 {
		t.Fatalf("panes = %+v", srv.Panes)
	}
	wantLinks := []WinLink{{"$0", "work", "@0"}, {"$1", "tam", "@2"}, {"$2", "g", "@2"}}
	if !reflect.DeepEqual(srv.Links, wantLinks) {
		t.Fatalf("links = %+v", srv.Links)
	}
	if len(srv.Clients) != 2 {
		t.Fatalf("clients = %+v", srv.Clients)
	}
	c := srv.Clients[0]
	if c.Name != "/dev/pts/12" || c.Socket != "/s" || c.SessionID != "$0" || c.WindowID != "@0" || c.PaneID != "%0" ||
		c.WindowIndex != 1 || c.PID != 500 || c.Created != 1797620622 || c.ControlMode || c.ReadOnly || c.Location() != "work:1.0" {
		t.Fatalf("client 0 = %+v", c)
	}
	if !srv.Clients[1].ControlMode || !srv.Clients[1].ReadOnly {
		t.Fatalf("client 1 = %+v", srv.Clients[1])
	}
	// No clients: still a valid server.
	if s := ParseServer([]byte("P\t"+row("work", "$0", "0", "0", "@0", "ed", "1", "0", "%0", "20", "/dev/pts/3", "sh", "1")), "/s"); len(s.Clients) != 0 || len(s.Panes) != 1 {
		t.Fatalf("no clients: %+v", s)
	}
}

func TestNormalizeClient(t *testing.T) {
	for in, want := range map[string]string{"pts/7": "/dev/pts/7", "/dev/pts/7": "/dev/pts/7", "": "", "client-123": "client-123"} {
		if got := NormalizeClient(in); got != want {
			t.Errorf("NormalizeClient(%q) = %q", in, got)
		}
	}
}

// viewerSnap: server /s/a with sessions work ($0: @0 %0, @1 %1 %4), tam
// ($1: @2 %2) and grouped view ($3, sharing @0 and @1 with work); server
// /s/b with session x ($0: @0 %0).
func viewerSnap(clients ...ClientInfo) Snapshot {
	a := Server{Socket: "/s/a",
		Panes: []Pane{
			{Socket: "/s/a", SessionName: "work", SessionID: "$0", WindowID: "@0", PaneID: "%0", WindowIndex: 0},
			{Socket: "/s/a", SessionName: "work", SessionID: "$0", WindowID: "@1", PaneID: "%1", WindowIndex: 1},
			{Socket: "/s/a", SessionName: "work", SessionID: "$0", WindowID: "@1", PaneID: "%4", WindowIndex: 1, PaneIndex: 1},
			{Socket: "/s/a", SessionName: "tam", SessionID: "$1", WindowID: "@2", PaneID: "%2"},
		},
		Links: []WinLink{{"$0", "work", "@0"}, {"$3", "view", "@0"}, {"$0", "work", "@1"}, {"$3", "view", "@1"}, {"$1", "tam", "@2"}},
	}
	b := Server{Socket: "/s/b",
		Panes: []Pane{{Socket: "/s/b", SessionName: "x", SessionID: "$0", WindowID: "@0", PaneID: "%0"}},
		Links: []WinLink{{"$0", "x", "@0"}},
	}
	for _, c := range clients {
		if c.Socket == "/s/b" {
			b.Clients = append(b.Clients, c)
		} else {
			a.Clients = append(a.Clients, c)
		}
	}
	return Snapshot{Servers: []Server{a, b}}
}

var (
	tamClient  = ClientInfo{Socket: "/s/a", Name: "/dev/pts/1", SessionName: "tam", SessionID: "$1", WindowID: "@2", PaneID: "%2", Created: 100}
	workClient = ClientInfo{Socket: "/s/a", Name: "/dev/pts/2", SessionName: "work", SessionID: "$0", WindowID: "@0", PaneID: "%0", Created: 200}
	viewClient = ClientInfo{Socket: "/s/a", Name: "/dev/pts/3", SessionName: "view", SessionID: "$3", WindowID: "@1", PaneID: "%1", Created: 300}
	bClient    = ClientInfo{Socket: "/s/b", Name: "/dev/pts/4", SessionName: "x", SessionID: "$0", WindowID: "@0", PaneID: "%0", Created: 400}
	ctlClient  = ClientInfo{Socket: "/s/a", Name: "client-9", SessionName: "work", SessionID: "$0", WindowID: "@0", PaneID: "%0", Created: 900, ControlMode: true}
)

var tamOwn = Own{Socket: "/s/a", PaneID: "%2"}

func TestOwnView(t *testing.T) {
	// tam's client only.
	v := tamOwn.View(viewerSnap(tamClient, workClient))
	if !v.Clients["/dev/pts/1"] || v.Clients["/dev/pts/2"] || !v.Sessions["$1"] || len(v.Sessions) != 1 || v.SessionName != "tam" {
		t.Fatalf("view = %+v", v)
	}
	// A second client on tam's session is own too.
	shared := tamClient
	shared.Name = "/dev/pts/5"
	if v := tamOwn.View(viewerSnap(tamClient, shared)); len(v.Clients) != 2 {
		t.Fatalf("shared = %+v", v)
	}
	// No client shows tam: fall back to the sessions holding tam's window.
	if v := tamOwn.View(viewerSnap(workClient)); len(v.Clients) != 0 || !v.Sessions["$1"] {
		t.Fatalf("fallback = %+v", v)
	}
	// Outside tmux: nothing is own.
	if v := (Own{}).View(viewerSnap(tamClient)); len(v.Clients)+len(v.Sessions) != 0 {
		t.Fatalf("outside = %+v", v)
	}
	// --self: that client and its session.
	v = Own{Socket: "/s/a", NoPane: true, Self: "pts/2"}.View(viewerSnap(tamClient, workClient))
	if !v.Clients["/dev/pts/2"] || v.Clients["/dev/pts/1"] || !v.Sessions["$0"] {
		t.Fatalf("self = %+v", v)
	}
}

func TestCandidatesAndPick(t *testing.T) {
	snap := viewerSnap(tamClient, workClient, viewClient, bClient, ctlClient)
	ov := tamOwn.View(snap)
	names := func(cs []ClientInfo) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.Name)
		}
		return out
	}
	if got := names(Candidates(snap, ov, false)); !reflect.DeepEqual(got, []string{"/dev/pts/4", "/dev/pts/3", "/dev/pts/2"}) {
		t.Fatalf("candidates = %v", got)
	}
	if got := names(Candidates(snap, ov, true)); got[0] != "client-9" {
		t.Fatalf("with control = %v", got)
	}
	// Outside tmux tam's "own" client is just another candidate.
	if got := Candidates(snap, (Own{}).View(snap), false); len(got) != 4 {
		t.Fatalf("outside = %v", names(got))
	}

	// Newest, then last used, then pin (normalised).
	if pk := PickViewer(snap, ov, Selection{}); !pk.OK || pk.Client.Name != "/dev/pts/4" {
		t.Fatalf("newest = %+v", pk)
	}
	if pk := PickViewer(snap, ov, Selection{Last: "/dev/pts/2"}); pk.Client.Name != "/dev/pts/2" {
		t.Fatalf("last = %+v", pk)
	}
	if pk := PickViewer(snap, ov, Selection{Last: "/dev/pts/2", Pin: "pts/3"}); !pk.Pinned || pk.Client.Name != "/dev/pts/3" {
		t.Fatalf("pin = %+v", pk)
	}
	// A pinned control client is used even without include_control.
	if pk := PickViewer(snap, ov, Selection{Pin: "client-9"}); !pk.OK || pk.Client.Name != "client-9" {
		t.Fatalf("pinned control = %+v", pk)
	}
	// Missing pin: no fallback.
	if pk := PickViewer(snap, ov, Selection{Pin: "/dev/pts/99"}); pk.OK || pk.PinState != "missing" {
		t.Fatalf("missing pin = %+v", pk)
	}
	// Pin on tam's own client: refused.
	if pk := PickViewer(snap, ov, Selection{Pin: "/dev/pts/1"}); pk.OK || pk.PinState != "own" {
		t.Fatalf("own pin = %+v", pk)
	}
	// Last used gone: newest.
	if pk := PickViewer(snap, ov, Selection{Last: "/dev/pts/77"}); pk.Client.Name != "/dev/pts/4" {
		t.Fatalf("last gone = %+v", pk)
	}
	// Tie on created: by name.
	w2 := workClient
	w2.Name, w2.Created = "/dev/pts/0", 200
	tie := viewerSnap(workClient, w2)
	if pk := PickViewer(tie, (Own{}).View(tie), Selection{}); pk.Client.Name != "/dev/pts/0" {
		t.Fatalf("tie = %+v", pk)
	}
	// Only a client sharing tam's session: no candidate, Shared counts it.
	shared := tamClient
	shared.Name = "/dev/pts/5"
	ss := viewerSnap(tamClient, shared)
	if pk := PickViewer(ss, tamOwn.View(ss), Selection{}); pk.OK || pk.Shared != 1 {
		t.Fatalf("shared = %+v", pk)
	}
}

func TestResolveTarget(t *testing.T) {
	snap := viewerSnap(tamClient, workClient, viewClient)
	ov := tamOwn.View(snap)
	p, _ := snap.FindPane("/s/a", "%4") // in @1, linked into work and view
	// Viewer on the grouped session: stays there.
	if tg, ok := ResolveTarget(snap, ov, p, &viewClient); !ok || tg.String() != "$3:@1.%4" || tg.SessionName != "view" {
		t.Fatalf("viewer session = %+v %v", tg, ok)
	}
	// Viewer elsewhere: the pane's own session.
	if tg, ok := ResolveTarget(snap, ov, p, &bClient); !ok || tg.String() != "$0:@1.%4" {
		t.Fatalf("pane session = %+v", tg)
	}
	// tam's session excluded; when it's the only holder, refused.
	tp, _ := snap.FindPane("/s/a", "%2")
	if tg, ok := ResolveTarget(snap, ov, tp, &workClient); ok || tg.SessionName != "tam" {
		t.Fatalf("own = %+v %v", tg, ok)
	}
	// tam's session holds the window, another session does too: use that one.
	tamInWork := Own{Socket: "/s/a", PaneID: "%0"} // tam runs in work @0
	c := tamClient
	c.SessionID, c.SessionName, c.WindowID = "$0", "work", "@0"
	snap2 := viewerSnap(c, viewClient)
	p0, _ := snap2.FindPane("/s/a", "%0")
	if tg, ok := ResolveTarget(snap2, tamInWork.View(snap2), p0, &viewClient); !ok || tg.SessionID != "$3" {
		t.Fatalf("grouped escape = %+v %v", tg, ok)
	}
	// No links known (older snapshot): the pane's session.
	bare := Snapshot{Servers: []Server{{Socket: "/s/c", Panes: []Pane{{Socket: "/s/c", SessionID: "$5", WindowID: "@5", PaneID: "%5"}}}}}
	if tg, ok := ResolveTarget(bare, OwnView{}, bare.Servers[0].Panes[0], nil); !ok || tg.String() != "$5:@5.%5" {
		t.Fatalf("bare = %+v", tg)
	}
}

func TestDecide(t *testing.T) {
	snap := viewerSnap(tamClient, workClient)
	p, _ := snap.FindPane("/s/a", "%4")
	d := Decide(snap, tamOwn, Selection{}, p, "/usr/bin/tmux")
	want := []string{"/usr/bin/tmux", "-S", "/s/a", "switch-client", "-c", "/dev/pts/2", "-t", "$0:@1.%4"}
	if d.Kind != DecideSwitch || !reflect.DeepEqual(d.Plan.Argv, want) {
		t.Fatalf("switch = %+v", d)
	}
	// Viewer on another server: handover with an absolute tmux path, env -u
	// TMUX, and quoting of the socket and the $ in the target.
	sp := Snapshot{Servers: []Server{
		{Socket: "/s/a", Panes: []Pane{{Socket: "/s/a", SessionID: "$0", WindowID: "@0", PaneID: "%0"}}, Clients: []ClientInfo{workClient}},
		{Socket: "/tmp/my sock", Panes: []Pane{{Socket: "/tmp/my sock", SessionID: "$2", SessionName: "x", WindowID: "@7", PaneID: "%9"}}},
	}}
	d = Decide(sp, Own{}, Selection{}, sp.Servers[1].Panes[0], "/usr/bin/tmux")
	wantE := `env -u TMUX /usr/bin/tmux -S '/tmp/my sock' attach-session -t '$2:@7.%9'`
	if d.Kind != DecideHandover || !reflect.DeepEqual(d.Plan.Argv, []string{"/usr/bin/tmux", "-S", "/s/a", "detach-client", "-t", "/dev/pts/2", "-E", wantE}) {
		t.Fatalf("handover = %#v", d.Plan)
	}
	// Own session refused before the viewer is chosen.
	tp, _ := snap.FindPane("/s/a", "%2")
	if d := Decide(snap, tamOwn, Selection{}, tp, "tmux"); d.Kind != DecideOwnSession || !strings.Contains(d.Message, `"tam"`) {
		t.Fatalf("own = %+v", d)
	}
	// Stale pin.
	if d := Decide(snap, tamOwn, Selection{Pin: "pts/50"}, p, "tmux"); d.Kind != DecidePinMissing || !strings.Contains(d.Message, "/dev/pts/50 not attached") {
		t.Fatalf("pin = %+v", d)
	}
	// Shared session named in the message.
	shared := tamClient
	shared.Name = "/dev/pts/5"
	ss := viewerSnap(tamClient, shared)
	if d := Decide(ss, tamOwn, Selection{}, p, "tmux"); d.Kind != DecideShared || !strings.Contains(d.Message, `tam's session "tam"`) {
		t.Fatalf("shared = %+v", d)
	}
	// Nothing else attached.
	only := viewerSnap(tamClient)
	if d := Decide(only, tamOwn, Selection{}, p, "tmux"); d.Kind != DecideNone || d.Target.String() != "$0:@1.%4" {
		t.Fatalf("none = %+v", d)
	}
}

func TestLaunchArgv(t *testing.T) {
	v := LaunchVars{Tmux: "/usr/bin/tmux", Socket: "/tmp/tmux-1000/default", Target: "$0:@2.%12", Distro: "Ubuntu"}
	got, err := LaunchArgv([]string{"wt.exe", "-w", "tam", "nt", "wsl.exe", "-d", "{distro}", "-e", "{tmux}", "-S", "{socket}", "attach-session", "-t", "{target}"}, v)
	want := []string{"wt.exe", "-w", "tam", "nt", "wsl.exe", "-d", "Ubuntu", "-e", "/usr/bin/tmux", "-S", "/tmp/tmux-1000/default", "attach-session", "-t", "$0:@2.%12"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("wt = %q %v", got, err)
	}
	got, _ = LaunchArgv([]string{"osascript", "-e", `tell application "Terminal" to do script "{attach_sh}"`}, v)
	if got[2] != `tell application "Terminal" to do script "/usr/bin/tmux -S /tmp/tmux-1000/default attach-session -t '$0:@2.%12'"` {
		t.Fatalf("attach_sh = %q", got[2])
	}
	// Single pass: a substituted value containing a placeholder isn't
	// expanded again. (Target is built by tam; this only checks the pass.)
	odd := v
	odd.Target = "{socket}"
	if got, _ = LaunchArgv([]string{"x", "{target}"}, odd); got[1] != "{socket}" {
		t.Fatalf("second pass: %q", got[1])
	}
	odd = v
	odd.Socket = "/tmp/{target}"
	if got, err = LaunchArgv([]string{"x", "{socket}"}, odd); err == nil {
		t.Fatalf("socket with braces accepted: %q", got)
	}
	got, _ = LaunchArgv([]string{"x", "--title={target}@{socket}"}, v)
	if got[1] != "--title=$0:@2.%12@/tmp/tmux-1000/default" {
		t.Fatalf("multi = %q", got[1])
	}
	for _, bad := range []LaunchVars{
		{Tmux: "/usr/bin/tmux", Socket: "/tmp/a;b", Target: "$0:@0.%0"},
		{Tmux: "/usr/bin/tmux", Socket: `/tmp/a"b`, Target: "$0:@0.%0"},
		{Tmux: "/opt/my tmux/tmux", Socket: "/tmp/s", Target: "$0:@0.%0"},
	} {
		if _, err := LaunchArgv([]string{"kitty", "{attach_sh}"}, bad); err == nil {
			t.Errorf("unsafe %+v accepted", bad)
		}
	}
	noDistro := v
	noDistro.Distro = ""
	if _, err := LaunchArgv([]string{"wsl.exe", "-d", "{distro}"}, noDistro); err == nil {
		t.Error("{distro} without WSL_DISTRO_NAME accepted")
	}
	if _, err := LaunchArgv([]string{"kitty", "{target}"}, noDistro); err != nil {
		t.Errorf("no {distro} used: %v", err)
	}
	if _, err := LaunchArgv(nil, v); err == nil {
		t.Error("empty template accepted")
	}
}

func TestIsClientMissing(t *testing.T) {
	if !IsClientMissing(errString("exit status 1: can't find client: /dev/pts/9")) || IsClientMissing(errString("can't find pane: %1")) || IsClientMissing(nil) {
		t.Fatal("IsClientMissing")
	}
}

type errString string

func (e errString) Error() string { return string(e) }
