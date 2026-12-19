//go:build linux

package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestParseStatProc(t *testing.T) {
	p, ok := parseStatProc([]byte("4242 (my (odd) proc) Z 100 4242 4200 34833 4242 4194304 1 2 3 4 5 6 7 8 20 0 1 0 29710173 4066 6891 0\n"))
	if !ok || p.PID != 4242 || p.PPID != 100 || p.Session != 4200 || p.Start != 29710173 || !p.Zombie {
		t.Fatalf("%+v %v", p, ok)
	}
	if _, ok := parseStatProc([]byte("12 (x) S 1 2")); ok {
		t.Fatal("short stat accepted")
	}
}

// TestRealWrapperTree runs fake Bash-tool wrappers (both forms, a pipeline
// and a subshell) as children of the test process and finds them through
// Table, Cmdline and CommandLabel.
func TestRealWrapperTree(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	snap := filepath.Join(t.TempDir(), "shell-snapshots", "snapshot-bash-test.sh")
	start := func(script string) *exec.Cmd {
		cmd := exec.Command("bash", "-c", script)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		})
		return cmd
	}
	pipe := start("source " + snap + " 2>/dev/null || true && eval 'sleep 31 | cat' && pwd -P >| /dev/null")
	sub := start("source " + snap + " 2>/dev/null || true && eval '( sleep 32; true )' && pwd -P >| /dev/null")
	envForm := exec.Command("bash", "-c", `\eval "\builtin unset -v __CLAUDE_CC_COMMAND_TEXT; ${__CLAUDE_CC_COMMAND_TEXT?}"`)
	envForm.Env = append(os.Environ(), "__CLAUDE_CC_COMMAND_TEXT=sleep 33; true")
	envForm.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := envForm.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-envForm.Process.Pid, syscall.SIGKILL); _ = envForm.Wait() })

	argv := func(p Proc) []string { a, _ := Cmdline(p.PID); return a }
	isClaude := func(p Proc) bool { exe, _ := Exe(p.PID); return IsClaudeCmd(argv(p), exe) }
	self := os.Getpid()
	var got map[int]Found
	deadline := time.Now().Add(5 * time.Second)
	for {
		table, err := Table()
		if err != nil {
			t.Fatal(err)
		}
		res, _ := NewTree(table).Commands([]int{self}, argv, isClaude, nil)
		got = map[int]Found{}
		for _, c := range res[self].Commands {
			got[c.Wrapper] = c
		}
		ready := got[pipe.Process.Pid].Procs == 2 && got[sub.Process.Pid].Procs == 1 && got[envForm.Process.Pid].Procs == 1
		if ready || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, c := range []struct {
		pid   int
		label string
		procs int
	}{{pipe.Process.Pid, "sleep", 2}, {sub.Process.Pid, "sleep", 1}, {envForm.Process.Pid, "sleep", 1}} {
		f, ok := got[c.pid]
		if !ok {
			t.Fatalf("wrapper %d not found: %+v", c.pid, got)
		}
		if l := CommandLabel(argv(f.Root)); l != c.label || f.Procs != c.procs {
			t.Errorf("wrapper %d: label %q procs %d, want %q %d", c.pid, l, f.Procs, c.label, c.procs)
		}
		if f.Root.Elapsed <= 0 || f.Root.Elapsed > time.Minute {
			t.Errorf("wrapper %d: elapsed %v", c.pid, f.Root.Elapsed)
		}
	}
}

// TestTableCost bounds the per-process cost of one scan (about 5 µs
// expected; the bound is 20x that so a loaded machine doesn't fail it).
func TestTableCost(t *testing.T) {
	const runs = 10
	n := 0
	begin := time.Now()
	for i := 0; i < runs; i++ {
		table, err := Table()
		if err != nil {
			t.Fatal(err)
		}
		n += len(table)
	}
	per := time.Since(begin) / time.Duration(max(n, 1))
	t.Logf("Table: %d processes, %v per process", n/runs, per)
	if per > 100*time.Microsecond {
		t.Errorf("Table costs %v per process", per)
	}
}

func BenchmarkTable(b *testing.B) {
	for i := 0; i < b.N; i++ {
		if _, err := Table(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCommands1000(b *testing.B) {
	var ps []Proc
	argv := map[int][]string{}
	for i := 0; i < 1000; i++ {
		pid := 1000 + i
		ppid := 1
		if i%10 != 0 {
			ppid = 1000 + i - i%10
		}
		ps = append(ps, Proc{PID: pid, PPID: ppid, Start: uint64(i)})
		argv[pid] = []string{"proc"}
	}
	var sessions []int
	for i := 0; i < 1000; i += 10 {
		sessions = append(sessions, 1000+i)
	}
	get := func(p Proc) []string { return argv[p.PID] }
	no := func(Proc) bool { return false }
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		NewTree(ps).Commands(sessions, get, no, nil)
	}
}
