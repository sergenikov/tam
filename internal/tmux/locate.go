package tmux

import "github.com/sergenikov/tam/internal/proc"

// ProcView is the process information Locate needs; tests substitute fakes.
type ProcView interface {
	Environ(pid int) (map[string]string, error)
	Info(pid int) (proc.Info, error)
	TTYDevice(path string) (uint64, error)
	SameTTY(procTTY, dev uint64) bool
}

// OSProc is the real ProcView.
type OSProc struct{}

// Environ implements ProcView.
func (OSProc) Environ(pid int) (map[string]string, error) { return proc.Environ(pid) }

// Info implements ProcView.
func (OSProc) Info(pid int) (proc.Info, error) { return proc.Get(pid) }

// TTYDevice implements ProcView.
func (OSProc) TTYDevice(path string) (uint64, error) { return proc.TTYDevice(path) }

// SameTTY implements ProcView.
func (OSProc) SameTTY(a, b uint64) bool { return proc.SameTTY(a, b) }

// Method records how a session was mapped to a pane.
type Method string

// Mapping methods, in the order they're tried.
const (
	ByEnv      Method = "env"
	ByFile     Method = "session-file"
	ByPPIDWalk Method = "ppid-walk"
)

// maxWalk bounds the parent-chain walk.
const maxWalk = 64

// Locate maps a Claude process to its tmux pane:
//  1. the process's TMUX (socket) + TMUX_PANE env,
//  2. the session file's tmux field, if its pane id is unique across servers,
//  3. walking the parent chain until a pid equals some pane_pid.
//
// Hits from 1 and 2 are validated by comparing the pane's tty with the
// process's controlling tty; on mismatch the next step is tried.
func Locate(snap Snapshot, pid int, env map[string]string, fileTmux string, pv ProcView) (Pane, Method, bool) {
	if snap.Empty() || pid <= 0 {
		return Pane{}, "", false
	}
	info, infoErr := pv.Info(pid)
	validate := func(p Pane) bool {
		if infoErr != nil || info.TTY == 0 || p.PaneTTY == "" {
			return false
		}
		dev, err := pv.TTYDevice(p.PaneTTY)
		return err == nil && pv.SameTTY(info.TTY, dev)
	}
	if sock, paneID := SocketFromEnv(env["TMUX"]), env["TMUX_PANE"]; sock != "" && paneID != "" {
		if p, ok := snap.FindPane(sock, paneID); ok && validate(p) {
			return p, ByEnv, true
		}
	}
	if paneID, ok := ParseFileTmux(fileTmux); ok {
		if ps := snap.PanesWithID(paneID); len(ps) == 1 && validate(ps[0]) {
			return ps[0], ByFile, true
		}
	}
	byPID := snap.PanesByPID()
	cur := pid
	for i := 0; i < maxWalk && cur > 1; i++ {
		if p, ok := byPID[cur]; ok {
			return p, ByPPIDWalk, true
		}
		var pi proc.Info
		var err error
		if cur == pid && infoErr == nil {
			pi = info
		} else {
			pi, err = pv.Info(cur)
		}
		if err != nil || pi.PPID == cur {
			break
		}
		cur = pi.PPID
	}
	return Pane{}, "", false
}
