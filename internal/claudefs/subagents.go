package claudefs

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SubagentMeta is one subagent (Agent tool) of a session, from
// <transcript without .jsonl>/subagents/agent-<id>.meta.json and the stat of
// its agent-<id>.jsonl. These files are undocumented; every field is
// optional.
type SubagentMeta struct {
	ID          string // hex id from the file name
	Type        string // meta "agentType"
	Name        string // meta "name" (named agents, e.g. "code-review")
	Description string
	ParentID    string // meta "parentAgentId" (depth-2 agents), hex only
	Model       string
	Depth       int  // meta "spawnDepth", clamped to 1–2
	Background  bool // meta "requestShape" == "background"
	Finished    bool // meta "finished" == true
	// Interrupted: the transcript's last line is Claude Code's interrupt
	// marker, written when the agent is stopped (meta "finished" isn't set
	// then). Only checked when Finished is false.
	Interrupted bool
	MetaPath    string
	JSONLPath   string
	MetaMod     time.Time
	JSONLMod    time.Time
}

// maxMetaSize bounds what is read of one meta file.
const maxMetaSize = 64 << 10

// SubagentsDir is the directory holding a session's subagent files.
func SubagentsDir(transcriptPath string) string {
	return strings.TrimSuffix(transcriptPath, ".jsonl") + string(filepath.Separator) + "subagents"
}

// ListSubagents reads every agent-<hex>.meta.json in dir (a SubagentsDir).
// Directories (model-calls/) and other files (.forked-skill.json) are
// skipped, as are metas whose jsonl is missing. A forked session's entries
// are symlinks to the parent conversation's files: they're followed only when
// the target lies inside projectsRoot. A missing dir returns an error
// satisfying errors.Is(err, os.ErrNotExist).
func ListSubagents(dir, projectsRoot string) ([]SubagentMeta, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	rootReal := projectsRoot
	if r, err := filepath.EvalSymlinks(projectsRoot); err == nil {
		rootReal = r
	}
	var out []SubagentMeta
	for _, e := range entries {
		id, ok := agentIDFromMeta(e.Name())
		if !ok {
			continue
		}
		metaPath := filepath.Join(dir, e.Name())
		jsonlPath := filepath.Join(dir, "agent-"+id+".jsonl")
		switch {
		case e.Type().IsRegular():
		case e.Type()&os.ModeSymlink != 0:
			if !insideRoot(metaPath, rootReal) || !insideRoot(jsonlPath, rootReal) {
				continue
			}
		default:
			continue
		}
		m, err := ReadSubagentMeta(metaPath, jsonlPath, id)
		if err != nil {
			continue
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// insideRoot reports whether the symlink p resolves to a regular file under
// root (already resolved).
func insideRoot(p, root string) bool {
	t, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, t)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	st, err := os.Stat(t)
	return err == nil && st.Mode().IsRegular()
}

// agentIDFromMeta extracts <hex> from "agent-<hex>.meta.json".
func agentIDFromMeta(name string) (string, bool) {
	stem, ok := strings.CutSuffix(name, ".meta.json")
	if !ok {
		return "", false
	}
	id, ok := strings.CutPrefix(stem, "agent-")
	if !ok || !isHexID(id) {
		return "", false
	}
	return id, true
}

// isHexID accepts 1–64 lowercase hex digits (agent ids are 17 today).
func isHexID(s string) bool {
	if s == "" || len(s) > 64 {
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

// ReadSubagentMeta reads one meta file (at most 64 KiB) and stats its jsonl.
func ReadSubagentMeta(metaPath, jsonlPath, id string) (SubagentMeta, error) {
	jst, err := os.Stat(jsonlPath)
	if err != nil {
		return SubagentMeta{}, err
	}
	f, err := os.Open(metaPath)
	if err != nil {
		return SubagentMeta{}, err
	}
	defer f.Close()
	mst, err := f.Stat()
	if err != nil {
		return SubagentMeta{}, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxMetaSize))
	if err != nil {
		return SubagentMeta{}, err
	}
	m, err := ParseSubagentMeta(data)
	if err != nil {
		return SubagentMeta{}, err
	}
	m.ID, m.MetaPath, m.JSONLPath = id, metaPath, jsonlPath
	m.MetaMod, m.JSONLMod = mst.ModTime(), jst.ModTime()
	if !m.Finished {
		m.Interrupted = transcriptInterrupted(jsonlPath, jst.Size())
	}
	return m, nil
}

// maxTailSize bounds what is read from the end of a transcript; the
// interrupt marker line is well under 2 KiB.
const maxTailSize = 8 << 10

// transcriptInterrupted reports whether the transcript at path (size bytes)
// ends with the interrupt marker. Read errors count as not interrupted.
func transcriptInterrupted(path string, size int64) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	off := max(0, size-maxTailSize)
	buf := make([]byte, size-off)
	n, err := f.ReadAt(buf, off)
	if err != nil && n < len(buf) {
		return false
	}
	return LastLineInterrupted(buf[:n], off == 0)
}

// interruptPrefix starts the text of the user entry Claude Code appends to
// a transcript when the agent is stopped, e.g. "[Request interrupted by
// user]" or "[Request interrupted by user for tool use]".
const interruptPrefix = "[Request interrupted by user"

// LastLineInterrupted reports whether the last complete JSON line of tail
// is an interrupt marker: a "user" entry with interruptedBySystem set, or
// whose message text starts with interruptPrefix. whole says tail starts at
// the beginning of the file; otherwise a last line with no newline before
// it is partial and doesn't count.
func LastLineInterrupted(tail []byte, whole bool) bool {
	tail = bytes.TrimRight(tail, "\r\n\t ")
	i := bytes.LastIndexByte(tail, '\n')
	if i < 0 && !whole {
		return false
	}
	var e struct {
		Type                string          `json:"type"`
		InterruptedBySystem bool            `json:"interruptedBySystem"`
		Message             json.RawMessage `json:"message"`
	}
	if json.Unmarshal(tail[i+1:], &e) != nil || e.Type != "user" {
		return false
	}
	if e.InterruptedBySystem {
		return true
	}
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(e.Message, &msg) != nil {
		return false
	}
	var text string
	if json.Unmarshal(msg.Content, &text) == nil {
		return strings.HasPrefix(text, interruptPrefix)
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(msg.Content, &parts) != nil {
		return false
	}
	for _, p := range parts {
		if p.Type == "text" && strings.HasPrefix(p.Text, interruptPrefix) {
			return true
		}
	}
	return false
}

// ParseSubagentMeta decodes a meta file's JSON tolerantly.
func ParseSubagentMeta(data []byte) (SubagentMeta, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return SubagentMeta{}, err
	}
	m := SubagentMeta{
		Type:        str(raw["agentType"]),
		Name:        str(raw["name"]),
		Description: str(raw["description"]),
		Model:       str(raw["model"]),
		Depth:       int(num(raw["spawnDepth"])),
		Background:  str(raw["requestShape"]) == "background",
		Finished:    boolean(raw["finished"]),
	}
	if p := str(raw["parentAgentId"]); isHexID(p) {
		m.ParentID = p
	}
	m.Depth = min(max(m.Depth, 1), 2)
	return m, nil
}
