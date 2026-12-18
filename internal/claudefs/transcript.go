package claudefs

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sergenikov/tam/internal/textutil"
)

// Tail-reading limits.
const (
	// InitialWindow is how much of a transcript's end is parsed on first read.
	InitialWindow = 512 << 10
	// MaxCatchUp: if more than this was appended since the last read, skip
	// ahead and re-read only the last InitialWindow bytes.
	MaxCatchUp = 4 << 20
	// FirstPromptScanLimit bounds the one-time scan for the first prompt.
	FirstPromptScanLimit = 1 << 20
	// MaxPartial bounds a held, not-yet-terminated trailing line.
	MaxPartial = 16 << 20
	// RingSize is the number of recent activity items kept per session.
	RingSize = 40
)

// ItemKind classifies an activity item.
type ItemKind int

// Activity item kinds.
const (
	UserPrompt ItemKind = iota
	AssistantText
	ToolCall
)

// ActivityItem is one recent, summarizable event in a transcript.
type ActivityItem struct {
	Kind ItemKind
	Text string // prompt or assistant text; for ToolCall the short argument
	Tool string // tool name for ToolCall
	Time time.Time
}

// String renders the item the way it's shown to the summarizer.
func (a ActivityItem) String() string {
	switch a.Kind {
	case ToolCall:
		if a.Text == "" {
			return a.Tool
		}
		return a.Tool + ": " + a.Text
	default:
		return a.Text
	}
}

// FindTranscript locates <root>/projects/*/<sessionID>.jsonl.
func FindTranscript(root, sessionID string) string {
	if sessionID == "" || strings.ContainsAny(sessionID, `/\*?[`) {
		return ""
	}
	matches, _ := filepath.Glob(filepath.Join(root, "projects", "*", sessionID+".jsonl"))
	if len(matches) == 0 {
		return ""
	}
	if len(matches) == 1 {
		return matches[0]
	}
	// Pick the most recently modified.
	best, bestT := "", time.Time{}
	for _, m := range matches {
		if st, err := os.Stat(m); err == nil && st.ModTime().After(bestT) {
			best, bestT = m, st.ModTime()
		}
	}
	return best
}

// Tail incrementally reads one transcript file. It is not safe for
// concurrent use.
type Tail struct {
	Path string

	inited  bool
	info    os.FileInfo
	offset  int64
	partial []byte
	skipTo  bool // discard bytes up to the next newline (mid-line start)

	ring      []ActivityItem
	ringStart int

	firstPrompt     string
	firstPromptDone bool
	captureFirst    bool // the parse started at byte 0, so it sees the first prompt

	lastUserPrompt string
	branch         string
	cwd            string
	aiTitle        string
	lastActivity   time.Time
	newItems       int
}

// NewTail returns a Tail for path; nothing is read until Update.
func NewTail(path string) *Tail { return &Tail{Path: path} }

// Update reads bytes appended since the previous call. It returns whether
// anything new was parsed. A shrunk or replaced file is re-read from its tail.
func (t *Tail) Update() (bool, error) {
	f, err := os.Open(t.Path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	size := st.Size()
	if t.inited && (size < t.offset || (t.info != nil && !os.SameFile(t.info, st))) {
		t.reset()
	}
	t.info = st
	if !t.inited {
		t.inited = true
		t.offset = 0
		if size > InitialWindow {
			t.offset = size - InitialWindow
			t.skipTo = true
		} else {
			// The whole file is parsed, so the first prompt is found here.
			t.firstPromptDone = true
			t.captureFirst = true
		}
	} else if size-t.offset > MaxCatchUp {
		t.captureFirst = false
		t.offset = size - InitialWindow
		t.partial = nil
		t.skipTo = true
	}
	if size == t.offset {
		return false, nil
	}
	r := bufio.NewReaderSize(io.NewSectionReader(f, t.offset, size-t.offset), 64<<10)
	read := int64(0)
	changed := false
	for {
		line, err := r.ReadBytes('\n')
		read += int64(len(line))
		if len(line) > 0 && line[len(line)-1] == '\n' {
			if t.skipTo {
				t.skipTo = false
				t.partial = nil
				continue
			}
			if len(t.partial) > 0 {
				line = append(t.partial, line...)
				t.partial = nil
			}
			if t.parseLine(line) {
				changed = true
			}
			continue
		}
		if len(line) > 0 && !t.skipTo {
			if len(t.partial)+len(line) <= MaxPartial {
				t.partial = append(t.partial, line...)
			} else {
				t.partial = nil
				t.skipTo = true
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				t.offset += read
				return changed, err
			}
			break
		}
	}
	t.offset += read
	return changed, nil
}

func (t *Tail) reset() {
	path := t.Path
	*t = Tail{Path: path}
}

// ScanFirstPrompt finds the first real user prompt by reading from the start
// of the file, at most FirstPromptScanLimit bytes, once per transcript.
func (t *Tail) ScanFirstPrompt() {
	if t.firstPromptDone {
		return
	}
	t.firstPromptDone = true
	f, err := os.Open(t.Path)
	if err != nil {
		return
	}
	defer f.Close()
	r := bufio.NewReaderSize(io.LimitReader(f, FirstPromptScanLimit), 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			if p, ok := realPrompt(line); ok {
				t.firstPrompt = p
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// NeedsFirstPromptScan reports whether ScanFirstPrompt has work to do.
func (t *Tail) NeedsFirstPromptScan() bool { return !t.firstPromptDone }

// Accessors.

// Items returns the recent activity items, oldest first.
func (t *Tail) Items() []ActivityItem {
	out := make([]ActivityItem, 0, len(t.ring))
	out = append(out, t.ring[t.ringStart:]...)
	out = append(out, t.ring[:t.ringStart]...)
	return out
}

// FirstPrompt is the first real user prompt ("" if not found yet).
func (t *Tail) FirstPrompt() string { return t.firstPrompt }

// LastUserPrompt is the newest real user prompt.
func (t *Tail) LastUserPrompt() string { return t.lastUserPrompt }

// Branch is gitBranch from the newest entry that had one.
func (t *Tail) Branch() string { return t.branch }

// Cwd is cwd from the newest entry that had one.
func (t *Tail) Cwd() string { return t.cwd }

// AITitle is Claude Code's own ai-title for the session.
func (t *Tail) AITitle() string { return t.aiTitle }

// LastActivity is the timestamp of the newest entry.
func (t *Tail) LastActivity() time.Time { return t.lastActivity }

// TakeNewItems returns and resets the count of items added since last call.
func (t *Tail) TakeNewItems() int {
	n := t.newItems
	t.newItems = 0
	return n
}

// LastToolCalls returns up to n most recent tool calls, newest last.
func (t *Tail) LastToolCalls(n int) []ActivityItem {
	items := t.Items()
	var out []ActivityItem
	for i := len(items) - 1; i >= 0 && len(out) < n; i-- {
		if items[i].Kind == ToolCall {
			out = append(out, items[i])
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func (t *Tail) push(it ActivityItem) {
	t.newItems++
	if len(t.ring) < RingSize {
		t.ring = append(t.ring, it)
		return
	}
	t.ring[t.ringStart] = it
	t.ringStart = (t.ringStart + 1) % RingSize
}

// Entry decoding.

type rawEntry struct {
	Type        string `json:"type"`
	IsMeta      bool   `json:"isMeta"`
	IsSidechain bool   `json:"isSidechain"`
	// Compaction summaries are user entries that aren't user prompts.
	IsCompactSummary bool            `json:"isCompactSummary"`
	IsVisibleOnly    bool            `json:"isVisibleInTranscriptOnly"`
	GitBranch        string          `json:"gitBranch"`
	Cwd              string          `json:"cwd"`
	Timestamp        string          `json:"timestamp"`
	AITitle          string          `json:"aiTitle"`
	Message          json.RawMessage `json:"message"`
}

type rawMessage struct {
	Content json.RawMessage `json:"content"`
}

type rawBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// Fast pre-filter: only entries of these types matter. Both compact and
// spaced JSON forms are accepted.
var interesting = [][]byte{
	[]byte(`"type":"user"`), []byte(`"type":"assistant"`), []byte(`"type":"ai-title"`),
	[]byte(`"type": "user"`), []byte(`"type": "assistant"`), []byte(`"type": "ai-title"`),
}

func isInteresting(line []byte) bool {
	for _, k := range interesting {
		if bytes.Contains(line, k) {
			return true
		}
	}
	return false
}

// parseLine handles one complete JSONL line; it returns whether state changed.
func (t *Tail) parseLine(line []byte) bool {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' || !isInteresting(line) {
		return false
	}
	var e rawEntry
	if err := json.Unmarshal(line, &e); err != nil {
		return false
	}
	ts := parseTime(e.Timestamp)
	switch e.Type {
	case "ai-title":
		if e.AITitle != "" {
			t.aiTitle = textutil.Sanitize(e.AITitle)
			return true
		}
		return false
	case "user", "assistant":
	default:
		return false
	}
	if e.IsSidechain {
		return false
	}
	if e.GitBranch != "" {
		t.branch = e.GitBranch
	}
	if e.Cwd != "" {
		t.cwd = e.Cwd
	}
	if !ts.IsZero() && ts.After(t.lastActivity) {
		t.lastActivity = ts
	}
	if e.Type == "user" {
		if e.IsMeta || e.IsCompactSummary || e.IsVisibleOnly {
			return true
		}
		p, ok := promptText(e.Message)
		if !ok {
			return true
		}
		if t.captureFirst && t.firstPrompt == "" {
			t.firstPrompt = p
		}
		t.lastUserPrompt = p
		t.push(ActivityItem{Kind: UserPrompt, Text: p, Time: ts})
		return true
	}
	var m rawMessage
	if json.Unmarshal(e.Message, &m) != nil {
		return true
	}
	var blocks []rawBlock
	if json.Unmarshal(m.Content, &blocks) != nil {
		var s string
		if json.Unmarshal(m.Content, &s) == nil && strings.TrimSpace(s) != "" {
			t.push(ActivityItem{Kind: AssistantText, Text: textutil.Sanitize(s), Time: ts})
		}
		return true
	}
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if s := textutil.Sanitize(b.Text); s != "" {
				t.push(ActivityItem{Kind: AssistantText, Text: s, Time: ts})
			}
		case "tool_use":
			t.push(ActivityItem{Kind: ToolCall, Tool: textutil.Sanitize(b.Name), Text: toolArg(b.Input), Time: ts})
		}
	}
	return true
}

// realPrompt decodes a line and returns its prompt text if it is a real user
// prompt (not meta, not sidechain, not only tool results).
func realPrompt(line []byte) (string, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || !(bytes.Contains(line, []byte(`"type":"user"`)) || bytes.Contains(line, []byte(`"type": "user"`))) {
		return "", false
	}
	var e rawEntry
	if json.Unmarshal(line, &e) != nil || e.Type != "user" || e.IsMeta || e.IsSidechain || e.IsCompactSummary || e.IsVisibleOnly {
		return "", false
	}
	return promptText(e.Message)
}

// promptText extracts the user-visible prompt text from a user message.
// It returns false for tool-result-only messages and messages that are empty
// after stripping system tags.
func promptText(msg json.RawMessage) (string, bool) {
	var m rawMessage
	if json.Unmarshal(msg, &m) != nil || len(m.Content) == 0 {
		return "", false
	}
	var raw string
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		raw = s
	} else {
		var blocks []rawBlock
		if json.Unmarshal(m.Content, &blocks) != nil {
			return "", false
		}
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			}
		}
		if len(parts) == 0 {
			return "", false // only tool_result (or image) blocks
		}
		raw = strings.Join(parts, "\n")
	}
	text := textutil.Sanitize(StripTags(raw))
	if text == "" {
		if cmd := tagContent(raw, "command-name"); cmd != "" {
			args := tagContent(raw, "command-args")
			return textutil.Sanitize(strings.TrimSpace(cmd + " " + args)), true
		}
		return "", false
	}
	return text, true
}

// StripTags removes tagged blocks that Claude Code injects into user
// messages (<system-reminder>…</system-reminder>, <command-name>,
// <local-command-stdout>, hook output, …): any <name>…</name> block whose
// name contains a hyphen, plus a few known single-word tags.
func StripTags(s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	var b strings.Builder
	i := 0
	for i < len(s) {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			b.WriteString(s[i:])
			break
		}
		lt += i
		b.WriteString(s[i:lt])
		name, end, ok := openTag(s, lt)
		if !ok || !strippable(name) {
			b.WriteByte('<')
			i = lt + 1
			continue
		}
		if end >= 2 && s[end-2] == '/' {
			i = end // self-closing <some-tag/>
			continue
		}
		closeTag := "</" + name + ">"
		c := strings.Index(s[end:], closeTag)
		if c < 0 {
			// Unterminated: drop the rest (it's injected content).
			break
		}
		i = end + c + len(closeTag)
	}
	return b.String()
}

var knownTags = map[string]bool{"reminder": true, "thinking": true}

func strippable(name string) bool {
	return strings.Contains(name, "-") || strings.Contains(name, "_") || knownTags[name]
}

// openTag parses "<name ...>" at s[i]; returns the name and the index after '>'.
func openTag(s string, i int) (string, int, bool) {
	j := i + 1
	for j < len(s) && (s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' || s[j] >= '0' && s[j] <= '9' || s[j] == '-' || s[j] == '_') {
		j++
	}
	if j == i+1 || j >= len(s) {
		return "", 0, false
	}
	name := s[i+1 : j]
	gt := strings.IndexByte(s[j:], '>')
	if gt < 0 {
		return "", 0, false
	}
	if s[j] != '>' && s[j] != ' ' && s[j] != '/' {
		return "", 0, false
	}
	return name, j + gt + 1, true
}

func tagContent(s, name string) string {
	open := "<" + name + ">"
	i := strings.Index(s, open)
	if i < 0 {
		return ""
	}
	rest := s[i+len(open):]
	j := strings.Index(rest, "</"+name+">")
	if j < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:j])
}

// toolArg extracts a short, human-meaningful argument from a tool input.
func toolArg(input json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(input, &m) != nil {
		return ""
	}
	for _, k := range []string{"file_path", "notebook_path", "path", "command", "pattern", "url", "query", "skill", "description", "prompt", "subject"} {
		if v, ok := m[k].(string); ok && v != "" {
			return textutil.Truncate(textutil.Sanitize(v), 120)
		}
	}
	return ""
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
