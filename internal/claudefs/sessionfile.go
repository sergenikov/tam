// Package claudefs reads Claude Code's undocumented on-disk state: the
// per-process session files under <root>/sessions and the JSONL transcripts
// under <root>/projects. All decoding is tolerant: unknown fields are
// ignored, missing fields are optional, and one bad file never fails a
// whole refresh.
package claudefs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SessionFile is the decoded content of <root>/sessions/<pid>.json.
type SessionFile struct {
	Path            string
	Root            string
	PID             int
	SessionID       string
	Cwd             string
	StartedAt       time.Time
	ProcStart       string
	Kind            string
	Entrypoint      string
	Status          string
	WaitingFor      string
	PidDomain       string
	Name            string
	NameSource      string
	Tmux            string
	UpdatedAt       time.Time
	StatusUpdatedAt time.Time
	Version         string
	// JobID is a bg session's job id ("jobId"); ParkedJobID is the job an
	// interactive session was moved to ("parkedJobId"). Both are 8 lowercase
	// hex digits; any other value is treated as absent.
	JobID       string
	ParkedJobID string
	// Spare marks a pre-started idle bg process ("spare": true).
	Spare bool
}

// ErrNotSession is returned for JSON that isn't a usable session file.
var ErrNotSession = errors.New("claudefs: not a session file")

// ParseSessionFile decodes a session file field by field so that one field
// with an unexpected type doesn't discard the rest.
func ParseSessionFile(data []byte) (SessionFile, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return SessionFile{}, fmt.Errorf("claudefs: %w", err)
	}
	sf := SessionFile{
		PID:             int(num(m["pid"])),
		SessionID:       str(m["sessionId"]),
		Cwd:             str(m["cwd"]),
		StartedAt:       msTime(num(m["startedAt"])),
		ProcStart:       strOrNum(m["procStart"]),
		Kind:            str(m["kind"]),
		Entrypoint:      str(m["entrypoint"]),
		Status:          str(m["status"]),
		WaitingFor:      describe(m["waitingFor"]),
		PidDomain:       str(m["pidDomain"]),
		Name:            str(m["name"]),
		NameSource:      str(m["nameSource"]),
		Tmux:            str(m["tmux"]),
		UpdatedAt:       msTime(num(m["updatedAt"])),
		StatusUpdatedAt: msTime(num(m["statusUpdatedAt"])),
		Version:         str(m["version"]),
		JobID:           jobID(str(m["jobId"])),
		ParkedJobID:     jobID(str(m["parkedJobId"])),
		Spare:           boolean(m["spare"]),
	}
	if sf.PID <= 0 {
		return sf, ErrNotSession
	}
	return sf, nil
}

// ReadSessionFile reads and parses one session file.
func ReadSessionFile(root, path string) (SessionFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return SessionFile{}, err
	}
	sf, err := ParseSessionFile(data)
	sf.Path, sf.Root = path, root
	if err != nil {
		return sf, fmt.Errorf("%s: %w", path, err)
	}
	return sf, nil
}

// SessionsDir returns <root>/sessions.
func SessionsDir(root string) string { return filepath.Join(root, "sessions") }

// IsSessionFileName reports whether name looks like "<pid>.json".
func IsSessionFileName(name string) bool {
	stem, ok := strings.CutSuffix(name, ".json")
	if !ok || stem == "" {
		return false
	}
	_, err := strconv.Atoi(stem)
	return err == nil
}

// ListSessionFiles returns the paths of all <pid>.json files under root,
// ignoring <pid>.<hash>.key and anything else.
func ListSessionFiles(root string) ([]string, error) {
	entries, err := os.ReadDir(SessionsDir(root))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && IsSessionFileName(e.Name()) {
			out = append(out, filepath.Join(SessionsDir(root), e.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}

// Roots returns the Claude config roots: $CLAUDE_CONFIG_DIR or ~/.claude,
// followed by extra roots, deduplicated.
func Roots(extra []string) []string {
	var roots []string
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		roots = append(roots, d)
	} else if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, ".claude"))
	}
	roots = append(roots, extra...)
	seen := map[string]bool{}
	out := roots[:0]
	for _, r := range roots {
		r = expandHome(r)
		if r == "" {
			continue
		}
		c := filepath.Clean(r)
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// DomainMatches reports whether a session file's pidDomain
// ("linux:<host-id>:pid:[<ns>]") belongs to this host and pid namespace.
// hostIDs are acceptable host identifiers (machine-id, boot id); ns is this
// process's pid namespace ("pid:[N]"). An empty or unrecognised pidDomain
// matches, as does a component this host can't determine.
func DomainMatches(pidDomain string, hostIDs []string, ns string) bool {
	if pidDomain == "" {
		return true
	}
	rest, ok := strings.CutPrefix(pidDomain, "linux:")
	if !ok {
		return true
	}
	id, nsPart, _ := strings.Cut(rest, ":")
	if id != "" && len(hostIDs) > 0 {
		found := false
		for _, h := range hostIDs {
			if strings.EqualFold(h, id) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if nsPart != "" && ns != "" && nsPart != ns {
		return false
	}
	return true
}

// jobID accepts Claude Code's 8-hex-digit job ids only: they're compared for
// pairing and printed in a copyable `claude attach` hint.
func jobID(s string) string {
	if !IsJobID(s) {
		return ""
	}
	return s
}

// IsJobID reports whether s is 8 lowercase hex digits.
func IsJobID(s string) bool {
	if len(s) != 8 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func boolean(raw json.RawMessage) bool {
	var b bool
	return len(raw) > 0 && json.Unmarshal(raw, &b) == nil && b
}

func str(raw json.RawMessage) string {
	var s string
	if len(raw) > 0 && json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

func num(raw json.RawMessage) float64 {
	var f float64
	if len(raw) > 0 && json.Unmarshal(raw, &f) == nil {
		return f
	}
	if s := str(raw); s != "" {
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	}
	return 0
}

func strOrNum(raw json.RawMessage) string {
	if s := str(raw); s != "" {
		return s
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] >= '0' && raw[0] <= '9' {
		return string(raw)
	}
	return ""
}

func msTime(ms float64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(int64(ms))
}

// describe renders an arbitrary JSON value (waitingFor's shape isn't stable)
// as short human text.
func describe(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if s := str(raw); s != "" {
		return s
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		var parts []string
		for _, k := range []string{"type", "kind", "tool", "toolName", "name", "message", "description", "reason"} {
			if v, ok := m[k].(string); ok && v != "" {
				parts = append(parts, v)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, ": ")
		}
	}
	var b bytes.Buffer
	if json.Compact(&b, raw) == nil {
		return b.String()
	}
	return string(raw)
}
