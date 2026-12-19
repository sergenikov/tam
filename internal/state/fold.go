package state

import (
	"sort"
	"time"
)

// Grace covers the moments between the two file writes when Claude Code
// parks a session (0.2–2 s observed): a bg session with no interactive half
// isn't a row until it's this old, and a parked session isn't tagged
// [parked] until its file has been unchanged this long.
const Grace = 5 * time.Second

// Subagent timing.
const (
	// AgentWindow: an unfinished agent whose transcript hasn't been written
	// for this long is treated as dead (killed without `finished`). About
	// 4% of agents observed had a gap this long mid-run.
	AgentWindow = 30 * time.Minute
	// AgentQuietAfter: a running agent this quiet gets the idle glyph.
	AgentQuietAfter = 2 * time.Minute
	// AgentLinger: a finished agent stays on screen, marked done, this long.
	AgentLinger = time.Minute
	// revivedGap: a finished agent whose transcript is this much newer than
	// its meta was revived (Claude Code may not clear `finished`).
	revivedGap = 5 * time.Second
)

// AgentState classifies a subagent from its meta's `finished` flag and the
// mtimes of its meta and transcript: "" means not shown.
//
// interrupted (the transcript ends with Claude Code's interrupt marker: the
// agent was stopped, and `finished` isn't written then) counts as done at
// the transcript's last write.
func AgentState(finished, interrupted bool, metaMod, jsonlMod, now time.Time) string {
	if interrupted && !finished {
		if now.Sub(jsonlMod) < AgentLinger {
			return AgentDone
		}
		return ""
	}
	revived := finished && jsonlMod.Sub(metaMod) > revivedGap
	if !finished || revived {
		quiet := now.Sub(jsonlMod)
		switch {
		case quiet > AgentWindow:
			return ""
		case quiet > AgentQuietAfter:
			return AgentQuiet
		}
		return AgentRunning
	}
	done := metaMod
	if jsonlMod.After(done) {
		done = jsonlMod
	}
	if now.Sub(done) < AgentLinger {
		return AgentDone
	}
	return ""
}

type jobKey struct{ root, job string }

// Fold turns per-process session views into list rows:
//   - spares are dropped;
//   - of several live bg files for one job (a respawn), the latest started
//     is the job's bg half and the others are dropped;
//   - a bg half whose job some live interactive session in the same root
//     names as its parkedJobId is folded into that session's row (the one
//     in tmux, else the oldest, when several name it);
//   - any other bg session is a standalone row once it's Grace old;
//   - an interactive session whose parked job isn't running is Parked once
//     its file has been unchanged for Grace, unless it was written after
//     the job was last seen live (memberSeen), i.e. it carried on.
//
// It returns the rows (in input order) and the folded pairs (anchor key →
// bg key).
func Fold(views []Session, now time.Time, memberSeen func(root, job string) time.Time) ([]Session, map[string]string) {
	hidden := make([]bool, len(views))
	bgByJob := map[jobKey]int{}
	for i, v := range views {
		if !v.IsBg() {
			continue
		}
		if v.Spare {
			hidden[i] = true
			continue
		}
		if v.JobID == "" {
			continue
		}
		k := jobKey{v.Root, v.JobID}
		j, ok := bgByJob[k]
		switch {
		case !ok:
			bgByJob[k] = i
		case views[j].StartedAt.Before(v.StartedAt) || (views[j].StartedAt.Equal(v.StartedAt) && views[j].Key < v.Key):
			hidden[j] = true
			bgByJob[k] = i
		default:
			hidden[i] = true
		}
	}
	anchorFor := map[jobKey]int{}
	for i, v := range views {
		if v.IsBg() || v.ParkedJobID == "" {
			continue
		}
		k := jobKey{v.Root, v.ParkedJobID}
		if _, ok := bgByJob[k]; !ok {
			continue
		}
		if j, ok := anchorFor[k]; !ok || betterAnchor(v, views[j]) {
			anchorFor[k] = i
		}
	}
	pairs := map[string]string{}
	memberOf := map[int]int{}
	isMember := map[int]bool{}
	for k, a := range anchorFor {
		m := bgByJob[k]
		memberOf[a] = m
		isMember[m] = true
		pairs[views[a].Key] = views[m].Key
	}
	out := make([]Session, 0, len(views))
	for i, v := range views {
		if hidden[i] || isMember[i] {
			continue
		}
		if m, ok := memberOf[i]; ok {
			out = append(out, fold(v, views[m]))
			continue
		}
		if v.IsBg() {
			if !v.StartedAt.IsZero() && now.Sub(v.StartedAt) < Grace {
				continue
			}
			out = append(out, v)
			continue
		}
		if v.ParkedJobID != "" {
			if _, live := bgByJob[jobKey{v.Root, v.ParkedJobID}]; !live && now.Sub(v.UpdatedAt) >= Grace {
				seen := time.Time{}
				if memberSeen != nil {
					seen = memberSeen(v.Root, v.ParkedJobID)
				}
				if seen.IsZero() || !v.UpdatedAt.After(seen) {
					v.Parked = true
					v.Status = Idle
				}
			}
		}
		out = append(out, v)
	}
	return out, pairs
}

// betterAnchor: in tmux first, then the oldest.
func betterAnchor(a, b Session) bool {
	if (a.Tmux != nil) != (b.Tmux != nil) {
		return a.Tmux != nil
	}
	return StartedBefore(a, b)
}

// fold merges anchor a (interactive) and bg half b into one row: identity,
// position and pane from a; live state, transcript and summary from b.
func fold(a, b Session) Session {
	r := a
	r.Status, r.StatusRaw, r.WaitingFor = b.Status, b.StatusRaw, b.WaitingFor
	if b.Cwd != "" {
		r.Cwd, r.Project = b.Cwd, b.Project
	}
	if b.Branch != "" {
		r.Branch = b.Branch
	}
	r.TranscriptPath, r.NoTranscript = b.TranscriptPath, b.NoTranscript
	r.FirstPrompt, r.LastPrompt, r.ToolCalls = b.FirstPrompt, b.LastPrompt, b.ToolCalls
	if b.Version != "" {
		r.Version = b.Version
	}
	if b.LastActivity.After(r.LastActivity) {
		r.LastActivity = b.LastActivity
	}
	// The summary state and error are the summarized half's; the title
	// stays the anchor's cached one until the bg half has a summary.
	r.SummaryKey = b.Key
	r.SummaryState, r.SummaryErr = b.SummaryState, b.SummaryErr
	if b.hasSummary || !a.hasSummary {
		r.Title, r.Summary, r.SummaryAt, r.hasSummary = b.Title, b.Summary, b.SummaryAt, b.hasSummary
	}
	if b.ClaudeName != "" {
		r.ClaudeName = b.ClaudeName
	}
	r.Bg = &Member{Key: b.Key, ID: b.ID, JobID: b.JobID, PID: b.PID, StartedAt: b.StartedAt, TranscriptPath: b.TranscriptPath}
	r.Commands = append(append([]Command(nil), a.Commands...), b.Commands...)
	sort.SliceStable(r.Commands, func(i, j int) bool {
		x, y := r.Commands[i], r.Commands[j]
		if x.order != y.order {
			return x.order < y.order
		}
		return x.PID < y.PID
	})
	r.HelperProcs = a.HelperProcs + b.HelperProcs
	r.Subagents = mergeAgents(a.Subagents, b.Subagents)
	done := map[string]bool{}
	for _, id := range append(append([]string(nil), a.finishedIDs...), b.finishedIDs...) {
		done[id] = true
	}
	r.finishedIDs = r.finishedIDs[:0:0]
	for id := range done {
		r.finishedIDs = append(r.finishedIDs, id)
	}
	sort.Strings(r.finishedIDs)
	r.SubagentsFinished = len(r.finishedIDs)
	return r
}

// mergeAgents unions two halves' agents by id (a fork links the parent
// conversation's agent files), keeping the most recently active copy, in
// display order.
func mergeAgents(a, b []Subagent) []Subagent {
	if len(b) == 0 {
		return a
	}
	byID := map[string]Subagent{}
	for _, s := range append(append([]Subagent(nil), a...), b...) {
		if old, ok := byID[s.ID]; !ok || s.LastActivity.After(old.LastActivity) {
			if ok && !old.StartedAt.IsZero() && old.StartedAt.Before(s.StartedAt) {
				s.StartedAt = old.StartedAt
			}
			byID[s.ID] = s
		}
	}
	out := make([]Subagent, 0, len(byID))
	for _, s := range byID {
		out = append(out, s)
	}
	SortAgents(out)
	return out
}

// SortAgents orders agents by start time (unknown last), then id.
func SortAgents(as []Subagent) {
	sort.Slice(as, func(i, j int) bool {
		if as[i].StartedAt.IsZero() != as[j].StartedAt.IsZero() {
			return as[j].StartedAt.IsZero()
		}
		if !as[i].StartedAt.Equal(as[j].StartedAt) {
			return as[i].StartedAt.Before(as[j].StartedAt)
		}
		return as[i].ID < as[j].ID
	})
}
