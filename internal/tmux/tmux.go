// Package tmux discovers tmux servers, reads their pane and client tables
// with one exec per server, maps processes to panes and builds the argv
// lists used to jump to a pane. It never creates, renames or kills anything.
package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Pane is one row of `list-panes -a`.
type Pane struct {
	Socket          string
	SessionName     string
	SessionID       string
	SessionAttached bool
	WindowIndex     int
	WindowID        string
	WindowName      string
	WindowActive    bool
	PaneIndex       int
	PaneID          string
	PanePID         int
	PaneTTY         string
	PaneCommand     string
	PaneActive      bool
}

// Location renders "session:window.pane".
func (p Pane) Location() string {
	return fmt.Sprintf("%s:%d.%d", p.SessionName, p.WindowIndex, p.PaneIndex)
}

// ClientInfo is one row of `list-clients`: an attached tmux client.
type ClientInfo struct {
	Socket      string
	Name        string // client_name: the tty for ordinary clients, e.g. /dev/pts/7
	SessionName string
	SessionID   string
	WindowID    string // the client's current window
	PaneID      string // the active pane of that window
	WindowIndex int
	PaneIndex   int
	PID         int
	Created     int64 // unix seconds
	ControlMode bool
	ReadOnly    bool
}

// Location renders "session:window.pane".
func (c ClientInfo) Location() string {
	return fmt.Sprintf("%s:%d.%d", c.SessionName, c.WindowIndex, c.PaneIndex)
}

// WinLink records that a window belongs to a session. Grouped sessions and
// linked windows put one window into several sessions.
type WinLink struct {
	SessionID   string
	SessionName string
	WindowID    string
}

// Server is one reachable tmux server: its (deduplicated) panes, every
// (session, window) link seen before deduplication, and its clients.
type Server struct {
	Socket  string
	Panes   []Pane
	Links   []WinLink
	Clients []ClientInfo
}

// Snapshot is the pane table of every reachable server.
type Snapshot struct {
	Servers []Server
	At      time.Time
}

// FindPane returns the pane with paneID on socket.
func (s Snapshot) FindPane(socket, paneID string) (Pane, bool) {
	socket = cleanSocket(socket)
	for _, srv := range s.Servers {
		if srv.Socket != socket {
			continue
		}
		for _, p := range srv.Panes {
			if p.PaneID == paneID {
				return p, true
			}
		}
	}
	return Pane{}, false
}

// PanesWithID returns panes with paneID across all servers.
func (s Snapshot) PanesWithID(paneID string) []Pane {
	var out []Pane
	for _, srv := range s.Servers {
		for _, p := range srv.Panes {
			if p.PaneID == paneID {
				out = append(out, p)
			}
		}
	}
	return out
}

// PanesByPID indexes panes by pane_pid.
func (s Snapshot) PanesByPID() map[int]Pane {
	m := map[int]Pane{}
	for _, srv := range s.Servers {
		for _, p := range srv.Panes {
			m[p.PanePID] = p
		}
	}
	return m
}

// Empty reports whether no server answered.
func (s Snapshot) Empty() bool { return len(s.Servers) == 0 }

// Clients returns the clients of every server.
func (s Snapshot) Clients() []ClientInfo {
	var out []ClientInfo
	for _, srv := range s.Servers {
		out = append(out, srv.Clients...)
	}
	return out
}

// FindClient returns the client named name ("pts/7" and "/dev/pts/7" match)
// on any server.
func (s Snapshot) FindClient(name string) (ClientInfo, bool) {
	name = NormalizeClient(name)
	for _, srv := range s.Servers {
		for _, c := range srv.Clients {
			if c.Name == name {
				return c, true
			}
		}
	}
	return ClientInfo{}, false
}

// WindowSessions returns the sessions on socket that hold windowID, ordered
// by session id.
func (s Snapshot) WindowSessions(socket, windowID string) []WinLink {
	socket = cleanSocket(socket)
	var out []WinLink
	for _, srv := range s.Servers {
		if srv.Socket != socket {
			continue
		}
		for _, l := range srv.Links {
			if l.WindowID == windowID {
				out = append(out, l)
			}
		}
	}
	return out
}

// NormalizeClient turns "pts/7" into "/dev/pts/7"; other names are unchanged.
func NormalizeClient(name string) string {
	if name == "" || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "client-") {
		return name
	}
	return "/dev/" + name
}

// The list-panes format: tab-separated fields in this order.
var paneFields = []string{
	"session_name", "session_id", "session_attached", "window_index", "window_id", "window_name",
	"window_active", "pane_index", "pane_id", "pane_pid", "pane_tty", "pane_current_command", "pane_active",
}

// The list-clients format. In list-clients, session_id, window_id,
// window_index, pane_id and pane_index are the client's current ones.
var clientFields = []string{
	"client_name", "client_session", "session_id", "window_id", "window_index", "pane_id", "pane_index",
	"client_pid", "client_created", "client_control_mode", "client_readonly",
}

func formatOf(fields []string) string {
	parts := make([]string, len(fields))
	for i, f := range fields {
		parts[i] = "#{" + f + "}"
	}
	return strings.Join(parts, "\t")
}

// Format is the -F argument for list-panes.
var Format = formatOf(paneFields)

// ClientFormat is the -F argument for list-clients.
var ClientFormat = formatOf(clientFields)

// Line prefixes that route the combined list-panes/list-clients output.
const (
	panePrefix   = "P\t"
	clientPrefix = "C\t"
)

// ParsePanes parses list-panes output and dedupes linked windows/grouped
// sessions by pane id, preferring an attached session.
func ParsePanes(out []byte, socket string) []Pane { return ParseServer(out, socket).Panes }

// ParseServer parses the combined `list-panes -a \; list-clients` output.
// Lines starting with "C\t" are clients; lines starting with "P\t", or with
// no prefix, are panes. Panes are deduplicated by pane id (preferring an
// attached session) after every (session, window) link has been recorded.
func ParseServer(out []byte, socket string) Server {
	srv := Server{Socket: socket}
	byID := map[string]int{}
	links := map[WinLink]bool{}
	for _, raw := range bytes.Split(out, []byte("\n")) {
		line := string(raw)
		if line == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(line, clientPrefix); ok {
			if c, ok := parseClient(rest, socket); ok {
				srv.Clients = append(srv.Clients, c)
			}
			continue
		}
		line = strings.TrimPrefix(line, panePrefix)
		f := strings.Split(line, "\t")
		if len(f) != len(paneFields) {
			continue
		}
		p := Pane{
			Socket:          socket,
			SessionName:     f[0],
			SessionID:       f[1],
			SessionAttached: f[2] != "" && f[2] != "0",
			WindowIndex:     atoi(f[3]),
			WindowID:        f[4],
			WindowName:      f[5],
			WindowActive:    f[6] == "1",
			PaneIndex:       atoi(f[7]),
			PaneID:          f[8],
			PanePID:         atoi(f[9]),
			PaneTTY:         f[10],
			PaneCommand:     f[11],
			PaneActive:      f[12] == "1",
		}
		if p.PaneID == "" {
			continue
		}
		links[WinLink{SessionID: p.SessionID, SessionName: p.SessionName, WindowID: p.WindowID}] = true
		if i, ok := byID[p.PaneID]; ok {
			if !srv.Panes[i].SessionAttached && p.SessionAttached {
				srv.Panes[i] = p
			}
			continue
		}
		byID[p.PaneID] = len(srv.Panes)
		srv.Panes = append(srv.Panes, p)
	}
	for l := range links {
		srv.Links = append(srv.Links, l)
	}
	sort.Slice(srv.Links, func(i, j int) bool {
		a, b := srv.Links[i], srv.Links[j]
		if a.WindowID != b.WindowID {
			return idLess(a.WindowID, b.WindowID)
		}
		return idLess(a.SessionID, b.SessionID)
	})
	return srv
}

func parseClient(line, socket string) (ClientInfo, bool) {
	f := strings.Split(line, "\t")
	if len(f) != len(clientFields) || f[0] == "" {
		return ClientInfo{}, false
	}
	created, _ := strconv.ParseInt(f[8], 10, 64)
	return ClientInfo{
		Socket:      socket,
		Name:        f[0],
		SessionName: f[1],
		SessionID:   f[2],
		WindowID:    f[3],
		WindowIndex: atoi(f[4]),
		PaneID:      f[5],
		PaneIndex:   atoi(f[6]),
		PID:         atoi(f[7]),
		Created:     created,
		ControlMode: f[9] == "1",
		ReadOnly:    f[10] == "1",
	}, true
}

// idLess orders tmux ids ("$3", "@12", "%7") numerically.
func idLess(a, b string) bool {
	na, ea := strconv.Atoi(strings.TrimLeft(a, "$@%"))
	nb, eb := strconv.Atoi(strings.TrimLeft(b, "$@%"))
	if ea == nil && eb == nil && na != nb {
		return na < nb
	}
	return a < b
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// Client runs tmux commands. Every exec passes -S <socket> explicitly.
type Client struct {
	Binary  string
	Timeout time.Duration
}

// NewClient returns a client for binary ("tmux" if empty).
func NewClient(binary string) Client {
	if binary == "" {
		binary = "tmux"
	}
	return Client{Binary: binary, Timeout: 2 * time.Second}
}

// Supported reports whether tmux integration is possible on this OS.
func Supported() bool { return runtime.GOOS != "windows" }

// Available reports whether the tmux binary can be found.
func (c Client) Available() bool {
	if !Supported() {
		return false
	}
	_, err := exec.LookPath(c.Binary)
	return err == nil
}

// ErrNoServer is returned when nothing answers on a socket.
var ErrNoServer = errors.New("tmux: no server")

// ListServer runs one exec against socket that lists every pane and every
// client: `list-panes -a -F … \; list-clients -F …`.
func (c Client) ListServer(ctx context.Context, socket string) (Server, error) {
	socket = cleanSocket(socket)
	if st, err := os.Stat(socket); err != nil || st.Mode()&os.ModeSocket == 0 {
		return Server{}, ErrNoServer
	}
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, c.Binary, "-S", socket,
		"list-panes", "-a", "-F", panePrefix+Format, ";",
		"list-clients", "-F", clientPrefix+ClientFormat)
	cmd.Env = envWithoutTMUX()
	out, err := cmd.Output()
	if err != nil {
		return Server{}, fmt.Errorf("%w: %s: %v", ErrNoServer, socket, err)
	}
	return ParseServer(out, socket), nil
}

// Snapshot lists panes on every socket concurrently; sockets that don't
// answer are dropped silently.
func (c Client) Snapshot(ctx context.Context, sockets []string) Snapshot {
	snap := Snapshot{At: time.Now()}
	if !c.Available() {
		return snap
	}
	socks := uniqueSockets(sockets)
	results := make([]*Server, len(socks))
	var wg sync.WaitGroup
	for i, s := range socks {
		wg.Add(1)
		go func(i int, s string) {
			defer wg.Done()
			srv, err := c.ListServer(ctx, s)
			if err == nil && len(srv.Panes) > 0 {
				results[i] = &srv
			}
		}(i, s)
	}
	wg.Wait()
	for _, r := range results {
		if r != nil {
			snap.Servers = append(snap.Servers, *r)
		}
	}
	return snap
}

func uniqueSockets(sockets []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range sockets {
		s = cleanSocket(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func cleanSocket(s string) string {
	if s == "" {
		return ""
	}
	return filepath.Clean(s)
}

// envWithoutTMUX returns the environment minus TMUX/TMUX_PANE so a tmux
// child never infers a server from the environment.
func envWithoutTMUX() []string {
	env := os.Environ()
	out := env[:0:0]
	for _, kv := range env {
		if strings.HasPrefix(kv, "TMUX=") || strings.HasPrefix(kv, "TMUX_PANE=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// DefaultSocket is ${TMUX_TMPDIR:-/tmp}/tmux-<uid>/default.
func DefaultSocket() string { return SocketForName("default") }

// SocketForName is the socket path tmux uses for `-L name`.
func SocketForName(name string) string {
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	return filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), name)
}

// SocketFromEnv extracts the socket path from a TMUX env value
// ("<socket>,<server-pid>,<idx>").
func SocketFromEnv(v string) string {
	if v == "" {
		return ""
	}
	// The socket path itself may contain commas; the last two fields are numeric.
	parts := strings.Split(v, ",")
	if len(parts) >= 3 {
		return cleanSocket(strings.Join(parts[:len(parts)-2], ","))
	}
	return cleanSocket(parts[0])
}

// OwnSocket is the socket of the tmux server tam itself runs in ("" if none).
func OwnSocket() string { return SocketFromEnv(os.Getenv("TMUX")) }

// ParseFileTmux parses a session file's tmux field ("session:@window.%pane")
// and returns the pane id.
func ParseFileTmux(v string) (paneID string, ok bool) {
	i := strings.LastIndex(v, ".%")
	if i < 0 {
		return "", false
	}
	id := v[i+1:]
	if _, err := strconv.Atoi(id[1:]); err != nil {
		return "", false
	}
	return id, true
}
