package tmux

import "strings"

// Jump plan kinds.
const (
	// In-place jumps (PlanJump).
	KindSwitch = "switch" // tam is inside tmux on the target server
	KindAttach = "attach" // tam is outside tmux; run in the foreground, resume on detach
	KindDetach = "detach" // tam is inside tmux on another server; needs confirmation
	// Viewer jumps (PlanViewer).
	KindViewerSwitch   = "viewer-switch"   // switch-client -c <viewer>
	KindViewerHandover = "viewer-handover" // detach-client -t <viewer> -E <attach>
)

// JumpPlan describes how to bring the user to a pane.
type JumpPlan struct {
	Kind string // one of the Kind* constants
	Argv []string
}

// PlanJump chooses the jump command for target given tam's own tmux socket
// ("" when tam isn't running inside tmux). Targets use ids, never names.
func PlanJump(binary, ownSocket string, target Pane) JumpPlan {
	if binary == "" {
		binary = "tmux"
	}
	own := cleanSocket(ownSocket)
	sock := cleanSocket(target.Socket)
	switch {
	case own != "" && own == sock:
		// With a pane target, switch-client changes session, window and pane.
		return JumpPlan{Kind: KindSwitch, Argv: []string{binary, "-S", sock, "switch-client", "-t", target.PaneID}}
	case own == "":
		return JumpPlan{Kind: KindAttach, Argv: AttachArgv(binary, target)}
	default:
		inner := AttachArgv(binary, target)
		return JumpPlan{Kind: KindDetach, Argv: []string{binary, "-S", own, "detach-client", "-E", ShellJoin(inner)}}
	}
}

// AttachArgv is `tmux -S <sock> attach-session -t <session_id> ; select-window
// -t <window_id> ; select-pane -t <pane_id>` with ";" as its own argv element.
func AttachArgv(binary string, p Pane) []string {
	return []string{
		binary, "-S", cleanSocket(p.Socket),
		"attach-session", "-t", p.SessionID, ";",
		"select-window", "-t", p.WindowID, ";",
		"select-pane", "-t", p.PaneID,
	}
}

// AttachTargetArgv is `tmux -S <socket> attach-session -t <target>`: one
// command, no ";", so it survives terminals that split on ";".
func AttachTargetArgv(binary, socket, target string) []string {
	return []string{binary, "-S", cleanSocket(socket), "attach-session", "-t", target}
}

// ShellJoin quotes each argument for a POSIX shell (detach-client -E runs
// its argument through the shell) and joins them.
func ShellJoin(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = shellQuote(a)
	}
	return strings.Join(q, " ")
}

func shellQuote(s string) string {
	if shellSafe(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shellSafe reports whether s is non-empty and needs no shell quoting.
func shellSafe(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=@%+:,", r))
	}) < 0
}
