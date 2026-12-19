package tmux

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Decision kinds returned by Decide.
const (
	DecideSwitch     = KindViewerSwitch   // switch the viewer on its own server
	DecideHandover   = KindViewerHandover // move the viewer to the target's server
	DecideOwnSession = "own-session"      // target is only in tam's own session
	DecidePinMissing = "pin-missing"      // pinned client isn't attached
	DecidePinOwn     = "pin-own"          // pinned client shows tam's session
	DecideShared     = "shared"           // no candidate; other clients share tam's session
	DecideNone       = "none"             // no candidate at all
)

// Own is tam's own place in tmux.
type Own struct {
	Socket string // from TMUX
	PaneID string // from TMUX_PANE
	// NoPane: TMUX is set but TMUX_PANE isn't (a popup or run-shell), so
	// tam can't tell which client hosts it.
	NoPane bool
	// Self is the client that ran tam (tam jump --self), excluded like
	// tam's own clients.
	Self string
}

// OwnFromEnv reads TMUX and TMUX_PANE.
func OwnFromEnv() Own {
	sock := OwnSocket()
	pane := os.Getenv("TMUX_PANE")
	return Own{Socket: sock, PaneID: pane, NoPane: sock != "" && pane == ""}
}

// OwnView is what Own means in one snapshot: the clients that show tam and
// the sessions a switch must not touch.
type OwnView struct {
	Socket      string
	Clients     map[string]bool // client names
	Sessions    map[string]bool // session ids on Socket
	SessionName string          // one own session's name, for messages
}

// View resolves tam's own clients and sessions in snap. Own clients are the
// clients whose current window is tam's window; own sessions are their
// sessions, or every session holding tam's window when no client shows it.
// With Self set, own clients are Self and every client on its session.
func (o Own) View(snap Snapshot) OwnView {
	v := OwnView{Socket: cleanSocket(o.Socket), Clients: map[string]bool{}, Sessions: map[string]bool{}}
	if v.Socket == "" {
		return v
	}
	var srv *Server
	for i := range snap.Servers {
		if snap.Servers[i].Socket == v.Socket {
			srv = &snap.Servers[i]
		}
	}
	if srv == nil {
		return v
	}
	add := func(c ClientInfo) {
		v.Clients[c.Name] = true
		v.Sessions[c.SessionID] = true
		if v.SessionName == "" {
			v.SessionName = c.SessionName
		}
	}
	if o.Self != "" {
		self := NormalizeClient(o.Self)
		sess := ""
		for _, c := range srv.Clients {
			if c.Name == self {
				sess = c.SessionID
			}
		}
		for _, c := range srv.Clients {
			if c.Name == self || (sess != "" && c.SessionID == sess) {
				add(c)
			}
		}
		return v
	}
	if o.PaneID == "" {
		return v
	}
	window := ""
	for _, p := range srv.Panes {
		if p.PaneID == o.PaneID {
			window = p.WindowID
		}
	}
	if window == "" {
		return v
	}
	for _, c := range srv.Clients {
		if c.WindowID == window {
			add(c)
		}
	}
	if len(v.Sessions) == 0 {
		for _, l := range srv.Links {
			if l.WindowID == window {
				v.Sessions[l.SessionID] = true
				if v.SessionName == "" {
					v.SessionName = l.SessionName
				}
			}
		}
	}
	return v
}

// IsOwnClient reports whether c is one of tam's own clients.
func (v OwnView) IsOwnClient(c ClientInfo) bool {
	return c.Socket == v.Socket && v.Clients[c.Name]
}

// IsOwnSession reports whether session id on socket is one of tam's own.
func (v OwnView) IsOwnSession(socket, id string) bool {
	return v.Socket != "" && cleanSocket(socket) == v.Socket && v.Sessions[id]
}

// Candidates returns the clients tam may drive, newest first (ties by
// name): every client on every server except tam's own, and except
// control-mode clients unless includeControl.
func Candidates(snap Snapshot, ov OwnView, includeControl bool) []ClientInfo {
	var out []ClientInfo
	for _, c := range snap.Clients() {
		if ov.IsOwnClient(c) || (c.ControlMode && !includeControl) {
			continue
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created > out[j].Created
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Selection is the user's viewer preference.
type Selection struct {
	Pin            string // pinned client name ("" = auto)
	Last           string // client last switched successfully
	IncludeControl bool
}

// Pick is the result of choosing a viewer.
type Pick struct {
	Client ClientInfo
	OK     bool
	Pinned bool
	// PinState is "missing" or "own" when a pin couldn't be used.
	PinState string
	// Shared counts other clients showing tam's session (own clients
	// beyond tam's own terminal).
	Shared int
}

// PickViewer chooses the viewer: the pinned client (no fallback), else the
// last used one if still a candidate, else the newest candidate.
func PickViewer(snap Snapshot, ov OwnView, sel Selection) Pick {
	pk := Pick{}
	if n := len(ov.Clients); n > 1 {
		pk.Shared = n - 1
	}
	if pin := NormalizeClient(sel.Pin); pin != "" {
		pk.Pinned = true
		for _, c := range Candidates(snap, ov, true) {
			if c.Name == pin {
				pk.Client, pk.OK = c, true
				return pk
			}
		}
		pk.Client.Name = pin
		pk.PinState = "missing"
		if c, ok := snap.FindClient(pin); ok && ov.IsOwnClient(c) {
			pk.PinState = "own"
		}
		return pk
	}
	cands := Candidates(snap, ov, sel.IncludeControl)
	if last := NormalizeClient(sel.Last); last != "" {
		for _, c := range cands {
			if c.Name == last {
				pk.Client, pk.OK = c, true
				return pk
			}
		}
	}
	if len(cands) > 0 {
		pk.Client, pk.OK = cands[0], true
	}
	return pk
}

// Target is a fully qualified pane target. Naming the session keeps tmux
// from picking one itself when the window is linked into several sessions.
type Target struct {
	Socket      string
	SessionID   string
	SessionName string
	WindowID    string
	PaneID      string
}

// String renders "<session_id>:<window_id>.<pane_id>".
func (t Target) String() string { return t.SessionID + ":" + t.WindowID + "." + t.PaneID }

// ResolveTarget picks the session to show pane p in: the viewer's session
// if it holds the window, else p's own session, else the first other
// session holding the window, never one of tam's own sessions. ok is false
// when every session holding the window is tam's.
func ResolveTarget(snap Snapshot, ov OwnView, p Pane, viewer *ClientInfo) (Target, bool) {
	links := snap.WindowSessions(p.Socket, p.WindowID)
	if len(links) == 0 {
		links = []WinLink{{SessionID: p.SessionID, SessionName: p.SessionName, WindowID: p.WindowID}}
	}
	var allowed []WinLink
	for _, l := range links {
		if !ov.IsOwnSession(p.Socket, l.SessionID) {
			allowed = append(allowed, l)
		}
	}
	t := Target{Socket: cleanSocket(p.Socket), WindowID: p.WindowID, PaneID: p.PaneID}
	if len(allowed) == 0 {
		t.SessionID, t.SessionName = links[0].SessionID, links[0].SessionName
		return t, false
	}
	choice := allowed[0]
	found := false
	if viewer != nil && viewer.Socket == t.Socket {
		for _, l := range allowed {
			if l.SessionID == viewer.SessionID {
				choice, found = l, true
			}
		}
	}
	if !found {
		for _, l := range allowed {
			if l.SessionID == p.SessionID {
				choice = l
			}
		}
	}
	t.SessionID, t.SessionName = choice.SessionID, choice.SessionName
	return t, true
}

// Decision is what a primary jump should do in viewer mode.
type Decision struct {
	Kind    string // one of the Decide* constants
	Plan    JumpPlan
	Viewer  ClientInfo
	Target  Target
	Pick    Pick
	Message string // for kinds that don't act
}

// Decide runs the viewer-mode checks in order: own-session check, viewer
// choice, then the plan. tmuxPath should be absolute (the viewer's PATH may
// differ from tam's).
func Decide(snap Snapshot, own Own, sel Selection, target Pane, tmuxPath string) Decision {
	return NewDecider(snap, own, sel, tmuxPath).Decide(target)
}

// Decider is the per-snapshot part of Decide (tam's own clients and
// sessions, the viewer choice), so many targets can be decided cheaply.
type Decider struct {
	snap     Snapshot
	ov       OwnView
	pk       Pick
	tmuxPath string
}

// NewDecider resolves tam's own view and picks the viewer once.
func NewDecider(snap Snapshot, own Own, sel Selection, tmuxPath string) Decider {
	ov := own.View(snap)
	return Decider{snap: snap, ov: ov, pk: PickViewer(snap, ov, sel), tmuxPath: tmuxPath}
}

// Decide is Decide for one target.
func (dc Decider) Decide(target Pane) Decision {
	snap, ov, pk, tmuxPath := dc.snap, dc.ov, dc.pk, dc.tmuxPath
	d := Decision{Pick: pk}
	var viewer *ClientInfo
	if pk.OK {
		viewer = &pk.Client
	}
	t, ok := ResolveTarget(snap, ov, target, viewer)
	d.Target = t
	switch {
	case !ok:
		d.Kind = DecideOwnSession
		d.Message = fmt.Sprintf("target is in tam's tmux session %q — run tam outside it (tmux new -s tam tam)", t.SessionName)
	case pk.PinState == "missing":
		d.Kind = DecidePinMissing
		d.Message = "viewer " + pk.Client.Name + " not attached"
	case pk.PinState == "own":
		d.Kind = DecidePinOwn
		d.Message = "viewer " + pk.Client.Name + " shows tam's session"
	case !pk.OK && pk.Shared > 0:
		d.Kind = DecideShared
		who := "another terminal shows"
		if pk.Shared > 1 {
			who = fmt.Sprintf("%d other terminals show", pk.Shared)
		}
		d.Message = fmt.Sprintf("no viewer: %s tam's session %q — attach it to a different session (tam itself belongs in its own: tmux new -s tam tam)", who, ov.SessionName)
	case !pk.OK:
		d.Kind = DecideNone
		d.Message = "no viewer client"
	default:
		d.Viewer = pk.Client
		d.Plan = PlanViewer(tmuxPath, pk.Client, t)
		d.Kind = d.Plan.Kind
	}
	return d
}

// PlanViewer builds the command that makes viewer show t: switch-client on
// the same server, or detach-client -E with an attach to t's server.
func PlanViewer(tmuxPath string, viewer ClientInfo, t Target) JumpPlan {
	if tmuxPath == "" {
		tmuxPath = "tmux"
	}
	if viewer.Socket == t.Socket {
		return JumpPlan{Kind: KindViewerSwitch, Argv: []string{tmuxPath, "-S", t.Socket, "switch-client", "-c", viewer.Name, "-t", t.String()}}
	}
	inner := append([]string{"env", "-u", "TMUX"}, AttachTargetArgv(tmuxPath, t.Socket, t.String())...)
	return JumpPlan{Kind: KindViewerHandover, Argv: []string{tmuxPath, "-S", viewer.Socket, "detach-client", "-t", viewer.Name, "-E", ShellJoin(inner)}}
}

// IsClientMissing reports tmux's "can't find client" error.
func IsClientMissing(err error) bool {
	return err != nil && strings.Contains(err.Error(), "can't find client")
}

// LaunchVars are the values substituted into a launch template.
type LaunchVars struct {
	Tmux   string // absolute tmux path
	Socket string
	Target string // Target.String()
	Distro string // $WSL_DISTRO_NAME
}

// LaunchArgv expands a launch template in one pass per element. It refuses
// values with characters outside the shell-safe set, so no template can
// receive a quote, backslash, space or ';'.
func LaunchArgv(template []string, v LaunchVars) ([]string, error) {
	if len(template) == 0 || template[0] == "" {
		return nil, fmt.Errorf("launch command is empty")
	}
	usesDistro := false
	for _, el := range template {
		if strings.Contains(el, "{distro}") {
			usesDistro = true
		}
	}
	if usesDistro && v.Distro == "" {
		return nil, fmt.Errorf("launch uses {distro} but WSL_DISTRO_NAME is not set")
	}
	for _, nv := range [][2]string{{"tmux path", v.Tmux}, {"socket", v.Socket}, {"distro", v.Distro}} {
		if nv[1] != "" && !shellSafe(nv[1]) {
			return nil, fmt.Errorf("won't launch: %s %q has characters outside [A-Za-z0-9-_./=@%%+:,]", nv[0], nv[1])
		}
	}
	r := strings.NewReplacer(
		"{tmux}", v.Tmux,
		"{socket}", v.Socket,
		"{target}", v.Target,
		"{attach_sh}", ShellJoin(AttachTargetArgv(v.Tmux, v.Socket, v.Target)),
		"{distro}", v.Distro,
	)
	out := make([]string, len(template))
	for i, el := range template {
		out[i] = r.Replace(el)
	}
	return out, nil
}

// ShortClient renders a client name without /dev/.
func ShortClient(name string) string { return strings.TrimPrefix(name, "/dev/") }

// SocketBase is the socket's file name ("default" for the default server).
func SocketBase(socket string) string { return filepath.Base(socket) }
