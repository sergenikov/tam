package state

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sergenikov/tam/internal/claudefs"
	"github.com/sergenikov/tam/internal/textutil"
)

// agentTracker follows one session half's subagents directory. With
// fsnotify the directory is watched and re-read only after events in it;
// without, it's re-read every poll.
type agentTracker struct {
	dir     string
	watched bool
	dirty   bool
	sig     string
	known   map[string]*agentInfo
}

type agentInfo struct {
	meta      claudefs.SubagentMeta
	startedAt time.Time // the meta's mtime when first seen; stable for ordering
}

// refreshAgents re-reads x's subagents directory when it's new, changed
// (an event) or not watched. It returns whether the agents changed.
func (s *Store) refreshAgents(x *sess) bool {
	if x.transcriptPath == "" {
		return s.dropAgents(x)
	}
	dir := claudefs.SubagentsDir(x.transcriptPath)
	if x.agents == nil || x.agents.dir != dir {
		s.dropAgents(x)
		x.agents = &agentTracker{dir: dir, known: map[string]*agentInfo{}, dirty: true}
	}
	t := x.agents
	if s.watcher != nil && !t.watched {
		st, err := os.Stat(dir)
		if err != nil || !st.IsDir() {
			return false // no subagents yet; checked again next poll
		}
		if err := s.watcher.Add(dir); err == nil {
			t.watched = true
			s.byAgentDir[dir] = x.key
		}
		t.dirty = true
	}
	if t.watched && !t.dirty {
		return false
	}
	t.dirty = false
	metas, err := claudefs.ListSubagents(dir, filepath.Join(x.file.Root, "projects"))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.o.Logger.Debug("subagents dir unreadable", "key", x.key, "err", err)
		}
		metas = nil
	}
	seen := map[string]bool{}
	var b strings.Builder
	for _, m := range metas {
		seen[m.ID] = true
		in := t.known[m.ID]
		if in == nil {
			in = &agentInfo{startedAt: m.MetaMod}
			t.known[m.ID] = in
		}
		in.meta = m
		b.WriteString(m.ID + strconv.FormatBool(m.Finished) + strconv.FormatBool(m.Interrupted) + strconv.FormatInt(m.MetaMod.UnixNano(), 36) +
			strconv.FormatInt(m.JSONLMod.UnixNano(), 36) + ";")
	}
	for id := range t.known {
		if !seen[id] {
			delete(t.known, id)
		}
	}
	changed := b.String() != t.sig
	t.sig = b.String()
	return changed
}

// dropAgents forgets x's subagents and stops watching their directory.
func (s *Store) dropAgents(x *sess) bool {
	t := x.agents
	if t == nil {
		return false
	}
	if t.watched && s.watcher != nil {
		_ = s.watcher.Remove(t.dir)
	}
	delete(s.byAgentDir, t.dir)
	x.agents = nil
	return len(t.known) > 0
}

// agentViews is x's visible subagents at now, the ids of every finished
// one, and the latest transcript write among running ones.
func agentViews(x *sess, now time.Time) ([]Subagent, []string, time.Time) {
	if x.agents == nil {
		return nil, nil, time.Time{}
	}
	var out []Subagent
	var done []string
	var last time.Time
	for _, in := range x.agents.known {
		m := in.meta
		if m.Finished || m.Interrupted {
			done = append(done, m.ID)
		}
		st := AgentState(m.Finished, m.Interrupted, m.MetaMod, m.JSONLMod, now)
		if st == "" {
			continue
		}
		if st != AgentDone && m.JSONLMod.After(last) {
			last = m.JSONLMod
		}
		typ := m.Name
		if typ == "" {
			typ = m.Type
		}
		out = append(out, Subagent{
			ID: m.ID, ParentID: m.ParentID, Type: textutil.Truncate(textutil.Sanitize(typ), 40),
			Description: textutil.Truncate(textutil.Sanitize(m.Description), 120),
			Model:       textutil.Truncate(textutil.Sanitize(m.Model), 40),
			Depth:       m.Depth, Background: m.Background, State: st,
			StartedAt: in.startedAt, LastActivity: m.JSONLMod,
		})
	}
	SortAgents(out)
	return out, done, last
}
