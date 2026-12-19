// Package state owns all session state. A single Store goroutine merges the
// session files, transcripts, tmux pane tables, process scan and summarizer
// results, and emits immutable snapshots to the UI.
package state

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sergenikov/tam/internal/tmux"
)

// Status is a session's activity state, always taken from its session file.
type Status int

// Statuses, ordered for the default sort (waiting first).
const (
	Unknown Status = iota
	Working
	Waiting
	Idle
)

// StatusFrom maps a session file's status string.
func StatusFrom(s string) Status {
	switch s {
	case "busy", "shell", "working", "running":
		return Working
	case "waiting":
		return Waiting
	case "idle":
		return Idle
	}
	return Unknown
}

func (s Status) String() string {
	switch s {
	case Working:
		return "working"
	case Waiting:
		return "waiting"
	case Idle:
		return "idle"
	}
	return "unknown"
}

// Rank orders statuses for the default sort: waiting, working, idle, unknown.
func (s Status) Rank() int {
	switch s {
	case Waiting:
		return 0
	case Working:
		return 1
	case Idle:
		return 2
	}
	return 3
}

// Summary states.
const (
	SummaryPending   = "pending"
	SummaryOK        = "ok"
	SummaryError     = "error"
	SummaryDisabled  = "disabled"
	SummaryNone      = "no-summary"
	SummaryRunning   = "running"
	SummaryUnplanned = "fallback"
)

// TmuxLoc is a session's tmux pane.
type TmuxLoc struct {
	Socket      string `json:"socket"`
	SessionName string `json:"session_name"`
	SessionID   string `json:"session_id"`
	WindowID    string `json:"window_id"`
	PaneID      string `json:"pane_id"`
	WindowIndex int    `json:"window_index"`
	PaneIndex   int    `json:"pane_index"`
	WindowName  string `json:"window_name"`
	Method      string `json:"method"` // how it was mapped: env, session-file, ppid-walk
}

// String renders "session:window.pane".
func (l *TmuxLoc) String() string {
	if l == nil {
		return "—"
	}
	return fmt.Sprintf("%s:%d.%d", l.SessionName, l.WindowIndex, l.PaneIndex)
}

// Pane converts back to a tmux.Pane for jump planning.
func (l *TmuxLoc) Pane() tmux.Pane {
	return tmux.Pane{Socket: l.Socket, SessionName: l.SessionName, SessionID: l.SessionID,
		WindowID: l.WindowID, WindowIndex: l.WindowIndex, WindowName: l.WindowName,
		PaneID: l.PaneID, PaneIndex: l.PaneIndex}
}

// Session is one live Claude Code session. Snapshots carry copies.
type Session struct {
	Key        string `json:"key"` // stable: root|pid|procStart-or-startedAt
	ID         string `json:"id"`  // sessionId (mutable over the process's life)
	PID        int    `json:"pid"`
	Root       string `json:"root"`
	Kind       string `json:"kind"`
	Entrypoint string `json:"entrypoint"`
	Version    string `json:"version"`

	Cwd     string `json:"cwd"`
	Project string `json:"project"`
	Branch  string `json:"branch"`

	Status     Status `json:"-"`
	StatusRaw  string `json:"status_raw"`
	WaitingFor string `json:"waiting_for,omitempty"`

	StartedAt    time.Time `json:"started_at"`
	LastActivity time.Time `json:"last_activity"`

	ClaudeName string `json:"claude_name,omitempty"` // session file name / ai-title
	Title      string `json:"title"`                 // Haiku title or fallback
	Summary    string `json:"summary"`               // Haiku summary or fallback

	SummaryAt    time.Time `json:"summary_at,omitempty"`
	SummaryState string    `json:"summary_state"`
	SummaryErr   string    `json:"summary_error,omitempty"`

	Tmux           *TmuxLoc `json:"tmux,omitempty"`
	TranscriptPath string   `json:"transcript_path,omitempty"`
	NoTranscript   bool     `json:"no_transcript,omitempty"` // process-scan sessions: transcript unknown

	FirstPrompt string   `json:"-"`
	LastPrompt  string   `json:"last_prompt,omitempty"`
	ToolCalls   []string `json:"recent_tool_calls,omitempty"` // last 5, newest last
}

// IsBg reports a background session.
func (s Session) IsBg() bool { return s.Kind == "bg" }

// IsSDK reports a session started through an SDK.
func (s Session) IsSDK() bool { return strings.HasPrefix(s.Entrypoint, "sdk") }

// Snapshot is an immutable view of everything the UI shows.
type Snapshot struct {
	Sessions      []Session
	Tmux          tmux.Snapshot
	TmuxAvailable bool
	OwnSocket     string
	OwnPane       string // TMUX_PANE of tam itself
	OwnNoPane     bool   // TMUX set without TMUX_PANE (popup or run-shell)
	Summarizer    string // "on", "disabled", or a reason it's unavailable
	At            time.Time
}

// StartedBefore orders sessions by process start time, oldest first; a zero
// start time sorts after every non-zero one; ties by key. A start time never
// changes, so this order only moves when a session ends.
func StartedBefore(a, b Session) bool {
	if a.StartedAt.IsZero() != b.StartedAt.IsZero() {
		return b.StartedAt.IsZero()
	}
	if !a.StartedAt.Equal(b.StartedAt) {
		return a.StartedAt.Before(b.StartedAt)
	}
	return a.Key < b.Key
}

// SortStarted is the default order: oldest session first (StartedBefore).
// New sessions appear at the end.
func SortStarted(ss []Session) {
	sort.SliceStable(ss, func(i, j int) bool { return StartedBefore(ss[i], ss[j]) })
}

// SortTmuxFirst moves sessions running in tmux (the ones a jump can reach)
// before the rest, keeping each part's order. It matches the TUI's
// switchable-first list when tam jumps in place.
func SortTmuxFirst(ss []Session) {
	sort.SliceStable(ss, func(i, j int) bool { return ss[i].Tmux != nil && ss[j].Tmux == nil })
}

// SortStatus sorts waiting, then working, then idle; most recent first
// within each.
func SortStatus(ss []Session) {
	sort.SliceStable(ss, func(i, j int) bool {
		a, b := ss[i], ss[j]
		if a.Status.Rank() != b.Status.Rank() {
			return a.Status.Rank() < b.Status.Rank()
		}
		if !a.LastActivity.Equal(b.LastActivity) {
			return a.LastActivity.After(b.LastActivity)
		}
		return a.Key < b.Key
	})
}

// SessionByPane maps (socket, pane id) to sessions for the tmux view.
func (s Snapshot) SessionByPane() map[[2]string]Session {
	m := map[[2]string]Session{}
	for _, x := range s.Sessions {
		if x.Tmux != nil {
			m[[2]string{x.Tmux.Socket, x.Tmux.PaneID}] = x
		}
	}
	return m
}
