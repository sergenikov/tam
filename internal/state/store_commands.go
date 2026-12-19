package state

import (
	"sort"
	"time"

	"github.com/sergenikov/tam/internal/proc"
	"github.com/sergenikov/tam/internal/textutil"
)

// Command display modes (config `commands`).
const (
	CommandsLabels = "labels"
	CommandsArgs   = "args"
	CommandsOff    = "off"
)

type procKey struct {
	pid   int
	start uint64
}

type argvEntry struct {
	argv    []string
	exe     string
	exeRead bool
}

// scanCommands reads the process table and finds each session's running
// commands (proc.Tree.Commands). argv is read once per process lifetime
// (cached by pid and start). Neither argv nor anything derived from it is
// logged. It returns whether any session's commands changed.
func (s *Store) scanCommands() bool {
	if s.o.Commands == CommandsOff || s.o.ProcTable == nil {
		return false
	}
	table, err := s.o.ProcTable()
	if err != nil {
		s.o.Logger.Debug("process table unavailable", "err", err)
		return false
	}
	now := s.o.Now()
	tree := proc.NewTree(table)
	byPID := map[int]*sess{}
	var pids []int
	for _, x := range s.sessions {
		if x.file.Spare || x.file.PID <= 0 {
			continue
		}
		byPID[x.file.PID] = x
		pids = append(pids, x.file.PID)
	}
	sort.Ints(pids)
	present := map[procKey]bool{}
	argv := func(p proc.Proc) []string {
		k := procKey{p.PID, p.Start}
		present[k] = true
		if e, ok := s.argvCache[k]; ok {
			return e.argv
		}
		a, err := s.o.ProcArgv(p.PID)
		if err != nil {
			a = nil
		}
		s.argvCache[k] = &argvEntry{argv: a}
		return a
	}
	isClaude := func(p proc.Proc) bool {
		a := argv(p)
		e := s.argvCache[procKey{p.PID, p.Start}]
		if !e.exeRead {
			e.exe, _ = s.o.ProcExe(p.PID)
			e.exeRead = true
		}
		return proc.IsClaudeCmd(a, e.exe)
	}
	res, mem := tree.Commands(pids, argv, isClaude, s.wrappers)
	s.wrappers = mem
	for k := range s.argvCache {
		if !present[k] {
			delete(s.argvCache, k)
		}
	}
	changed := false
	n := 0
	for pid, x := range byPID {
		sc := res[pid]
		cmds := make([]Command, 0, len(sc.Commands))
		for _, f := range sc.Commands {
			cmds = append(cmds, s.command(f, argv, now))
		}
		n += len(cmds)
		if !sameCommands(x.cmds, cmds) || x.helpers != sc.Helpers {
			changed = true
		}
		x.cmds, x.helpers = cmds, sc.Helpers
	}
	if changed {
		s.o.Logger.Debug("command scan", "processes", len(table), "commands", n)
	}
	return changed
}

// command turns one found command into its display form: a label, and
// redacted arguments in args mode. argv elements are sanitized first.
func (s *Store) command(f proc.Found, argv func(proc.Proc) []string, now time.Time) Command {
	c := Command{PID: f.Wrapper, Label: "shell", Processes: f.Procs, Detached: f.Detached}
	if f.Root.PID == 0 {
		return c
	}
	raw := argv(f.Root)
	a := make([]string, len(raw))
	for i, v := range raw {
		a[i] = textutil.Sanitize(v)
	}
	c.PID = f.Root.PID
	if l := proc.CommandLabel(a); l != "" {
		c.Label = textutil.Truncate(l, 60)
	} else {
		c.Label = "?"
	}
	if s.o.Commands == CommandsArgs && len(a) > 0 {
		c.Args = textutil.Truncate(proc.JoinArgs(proc.RedactArgs(a)), 200)
	}
	c.ElapsedS = int64(f.Root.Elapsed / time.Second)
	c.StartedAt = now.Add(-f.Root.Elapsed)
	c.order = f.Root.Start
	return c
}

func sameCommands(a, b []Command) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.PID != y.PID || x.Label != y.Label || x.Args != y.Args || x.Processes != y.Processes || x.Detached != y.Detached {
			return false
		}
	}
	return true
}
