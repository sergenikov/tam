package proc

import (
	"os"
	"testing"
	"time"
)

func TestInWindow(t *testing.T) {
	s := time.Unix(1_000_000, 0)
	cases := []struct {
		d    time.Duration
		want bool
	}{
		{-2300 * time.Millisecond, true}, // observed: file written ~2.3s after start
		{-59 * time.Second, true},
		{-61 * time.Second, false},
		{time.Second, true},
		{3 * time.Second, false},
	}
	for _, c := range cases {
		if got := InWindow(s.Add(c.d), s); got != c.want {
			t.Errorf("InWindow(%v) = %v, want %v", c.d, got, c.want)
		}
	}
}

func TestLiveFromInfoProcStart(t *testing.T) {
	info := Info{PID: 10, StartTicks: "29710173", StartTime: time.Now()}
	yes := func() bool { return true }
	if !liveFromInfo(info, "29710173", time.Now(), yes) {
		t.Fatal("matching procStart should be live")
	}
	// PID reuse: same pid, different start ticks.
	if liveFromInfo(info, "12345", time.Now(), yes) {
		t.Fatal("PID reuse (procStart mismatch) must be rejected")
	}
}

func TestLiveFromInfoWindow(t *testing.T) {
	started := time.Unix(2_000_000, 0)
	info := Info{PID: 10, StartTime: started.Add(-2 * time.Second)}
	yes := func() bool { return true }
	no := func() bool { return false }
	if !liveFromInfo(info, "", started, yes) {
		t.Fatal("in window + claude cmd should be live")
	}
	if liveFromInfo(info, "", started, no) {
		t.Fatal("non-claude cmdline must be rejected")
	}
	info.StartTime = started.Add(-10 * time.Minute)
	if liveFromInfo(info, "", started, yes) {
		t.Fatal("start outside window must be rejected (PID reuse)")
	}
	if liveFromInfo(info, "", time.Time{}, yes) {
		t.Fatal("no startedAt must be rejected")
	}
}

func TestIsLiveSelf(t *testing.T) {
	if !Supported() {
		t.Skip("unsupported OS")
	}
	pid := os.Getpid()
	info, err := Get(pid)
	if err != nil {
		t.Fatal(err)
	}
	if info.StartTicks != "" {
		if !IsLive(pid, info.StartTicks, time.Now()) {
			t.Fatal("self with correct procStart should be live")
		}
		if IsLive(pid, "1", time.Now()) {
			t.Fatal("fake procStart must be rejected")
		}
	}
	if IsLive(1<<30, "", time.Now()) {
		t.Fatal("nonexistent pid must not be live")
	}
}

func TestIsClaudeCmd(t *testing.T) {
	cases := []struct {
		args    []string
		exe     string
		claude  bool
		session bool
	}{
		{[]string{"claude"}, "/home/u/.local/share/claude/versions/2.1.352", true, true},
		{[]string{"claude", "--resume", "abc"}, "", true, true},
		{[]string{"claude", "bg-spare", "--bg-spare", "/tmp/x"}, "", true, false},
		{[]string{"claude bg-spare", "--bg-spare", "/tmp/x"}, "/home/u/.local/share/claude/versions/2.1.350", true, false},
		{[]string{"claude bg-pty-host", "--bg-pty-host"}, "", true, false},
		{[]string{"/home/u/.local/bin/claude", "daemon", "run"}, "", true, false},
		{[]string{"claude", "-p", "--model", "haiku"}, "", true, false},
		{[]string{"claude", "mcp", "serve"}, "", true, false},
		{[]string{"node", "/usr/lib/node_modules/@anthropic-ai/claude-code/cli.js"}, "/usr/bin/node", true, true},
		{[]string{"node", "/usr/lib/node_modules/@anthropic-ai/claude-code/cli.js", "--print"}, "/usr/bin/node", true, false},
		{[]string{"bash"}, "/usr/bin/bash", false, false},
		{[]string{"vim", "claude.md"}, "/usr/bin/vim", false, false},
		{nil, "", false, false},
	}
	for _, c := range cases {
		if got := IsClaudeCmd(c.args, c.exe); got != c.claude {
			t.Errorf("IsClaudeCmd(%v) = %v", c.args, got)
		}
		if got := IsClaudeSessionCmd(c.args, c.exe); got != c.session {
			t.Errorf("IsClaudeSessionCmd(%v) = %v", c.args, got)
		}
	}
}

func TestParseEnviron(t *testing.T) {
	env := ParseEnviron([]byte("TMUX=/tmp/tmux-1/default,12,0\x00TMUX_PANE=%4\x00EMPTY=\x00junk\x00"))
	if env["TMUX"] != "/tmp/tmux-1/default,12,0" || env["TMUX_PANE"] != "%4" {
		t.Fatalf("got %v", env)
	}
	if _, ok := env["EMPTY"]; !ok {
		t.Fatal("empty values should be kept")
	}
}
