// Package proc reads process information (liveness, start time, parent pid,
// controlling tty, environment) using the cheapest native source on each OS:
// /proc on Linux, sysctl on macOS and the Win32 API on Windows. No cgo.
package proc

import (
	"errors"
	"path/filepath"
	"strings"
	"time"
)

// ErrUnsupported is returned for queries the current OS can't answer.
var ErrUnsupported = errors.New("proc: not supported on this platform")

// Info describes one process.
type Info struct {
	PID  int
	PPID int
	// StartTicks is the raw start time in clock ticks since boot as a decimal
	// string (Linux /proc/<pid>/stat field 22); empty elsewhere.
	StartTicks string
	// StartTime is the wall-clock start time (zero if unknown).
	StartTime time.Time
	// TTY is the controlling terminal device number (0 when none).
	TTY uint64
}

// Window bounds for matching a process start time to a session file's
// startedAt: Claude writes the file after it starts, so the gap is one-sided.
const (
	WindowBefore = 60 * time.Second
	WindowAfter  = 2 * time.Second
)

// InWindow reports whether a process that started at procStart could be the
// one that wrote a session file with startedAt.
func InWindow(procStart, startedAt time.Time) bool {
	return !procStart.Before(startedAt.Add(-WindowBefore)) && !procStart.After(startedAt.Add(WindowAfter))
}

// IsLive reports whether the session file (pid, procStart, startedAt) still
// belongs to a running process, guarding against PID reuse.
func IsLive(pid int, procStart string, startedAt time.Time) bool {
	if pid <= 0 {
		return false
	}
	if procStart != "" {
		// Fast path (Linux): one read of /proc/<pid>/stat.
		if ticks, err := startTicks(pid); err == nil && ticks != "" {
			return strings.TrimSpace(procStart) == ticks
		}
	}
	info, err := Get(pid)
	if err != nil {
		return false
	}
	return liveFromInfo(info, procStart, startedAt, func() bool { return IsClaudeProcess(pid) })
}

// liveFromInfo is the platform-independent liveness decision.
func liveFromInfo(info Info, procStart string, startedAt time.Time, isClaude func() bool) bool {
	if procStart != "" && info.StartTicks != "" {
		// Raw tick comparison; never convert ticks to wall clock.
		return strings.TrimSpace(procStart) == info.StartTicks
	}
	if startedAt.IsZero() || info.StartTime.IsZero() {
		return false
	}
	if !InWindow(info.StartTime, startedAt) {
		return false
	}
	return isClaude()
}

// IsClaudeProcess reports whether pid's command line identifies Claude Code.
// It returns true when the command line can't be read but the platform
// can't provide it at all (Windows), relying on the start-time window.
func IsClaudeProcess(pid int) bool {
	args, err := Cmdline(pid)
	if errors.Is(err, ErrUnsupported) {
		return true
	}
	if err != nil {
		return false
	}
	exe, _ := Exe(pid)
	return IsClaudeCmd(args, exe)
}

// IsClaudeCmd reports whether argv (and optionally the resolved executable
// path) belong to Claude Code: the native `claude` binary or the npm
// distribution run through node.
func IsClaudeCmd(args []string, exe string) bool {
	args = normalizeArgs(args)
	if len(args) == 0 {
		return false
	}
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(args[0], `\`, "/")))
	base = strings.TrimSuffix(base, ".exe")
	if base == "claude" {
		return true
	}
	ex := strings.ReplaceAll(exe, `\`, "/")
	if strings.Contains(ex, "/claude/versions/") || strings.HasSuffix(ex, "/claude") {
		return true
	}
	if base == "node" || base == "bun" {
		for _, a := range args[1:] {
			a = strings.ReplaceAll(a, `\`, "/")
			if strings.Contains(a, "@anthropic-ai/claude-code") || strings.HasSuffix(a, "/bin/claude") {
				return true
			}
		}
	}
	return false
}

// normalizeArgs splits a process title such as "claude bg-spare" (Claude's
// helpers rewrite argv[0] to include the subcommand) into separate args.
func normalizeArgs(args []string) []string {
	if len(args) == 0 || !strings.Contains(args[0], " ") {
		return args
	}
	f := strings.Fields(args[0])
	switch strings.ToLower(filepath.Base(f[0])) {
	case "claude", "node", "bun":
		return append(f, args[1:]...)
	}
	return args
}

// HelperSubcommands are claude subcommands that run alongside sessions and
// are not sessions themselves.
var HelperSubcommands = map[string]bool{"daemon": true, "bg-pty-host": true, "bg-spare": true, "mcp": true}

// IsClaudeSessionCmd reports whether argv is an interactive Claude session
// (not a helper subcommand and not a -p/--print run).
func IsClaudeSessionCmd(args []string, exe string) bool {
	if !IsClaudeCmd(args, exe) {
		return false
	}
	args = normalizeArgs(args)
	rest := args[1:]
	base := strings.ToLower(filepath.Base(args[0]))
	if base == "node" || base == "bun" {
		// skip to the script path
		for i, a := range rest {
			if strings.Contains(a, "claude") {
				rest = rest[i+1:]
				break
			}
		}
	}
	for i, a := range rest {
		if a == "-p" || a == "--print" || strings.HasPrefix(a, "--print=") {
			return false
		}
		if i == 0 && HelperSubcommands[a] {
			return false
		}
	}
	return true
}

// ParseEnviron parses NUL-separated KEY=VALUE pairs.
func ParseEnviron(data []byte) map[string]string {
	env := map[string]string{}
	for _, kv := range strings.Split(string(data), "\x00") {
		if i := strings.IndexByte(kv, '='); i > 0 {
			env[kv[:i]] = kv[i+1:]
		}
	}
	return env
}
