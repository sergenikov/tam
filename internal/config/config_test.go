package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadDefaultsWhenMissing(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.toml"), false)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Summarizer.Enabled || cfg.Summarizer.Model != "haiku" || cfg.Summarizer.MaxConcurrency != 1 || cfg.Tmux.PollInterval.Duration != 2*time.Second || !cfg.ShowBg {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "nope.toml"), true); err == nil {
		t.Fatal("explicit missing config should error")
	}
}

func TestLoadOverrides(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.toml")
	data := `
claude_dirs = ["/x/.claude"]
show_bg = false
[summarizer]
enabled = false
min_interval = "45s"
[tmux]
sockets = ["/tmp/s"]
poll_interval = "5s"
[ui]
summary_lines = 0
`
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ShowBg || cfg.Summarizer.Enabled || cfg.Summarizer.MinInterval.Duration != 45*time.Second ||
		cfg.Tmux.PollInterval.Duration != 5*time.Second || cfg.UI.SummaryLines != 0 ||
		len(cfg.ClaudeDirs) != 1 || len(cfg.Tmux.Sockets) != 1 {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
	if cfg.Summarizer.Model != "haiku" || cfg.Summarizer.Timeout.Duration != 60*time.Second || cfg.Summarizer.Debounce.Duration != 20*time.Second {
		t.Fatalf("defaults lost: %+v", cfg.Summarizer)
	}
}

func TestSummaryLines(t *testing.T) {
	if Default().UI.SummaryLines != 3 {
		t.Fatalf("default summary_lines = %d", Default().UI.SummaryLines)
	}
	p := filepath.Join(t.TempDir(), "c.toml")
	_ = os.WriteFile(p, []byte("[ui]\nsummary_lines = 5\n"), 0o600)
	if cfg, err := Load(p, true); err != nil || cfg.UI.SummaryLines != 5 {
		t.Fatalf("summary_lines = 5: %+v %v", cfg.UI, err)
	}
	for _, bad := range []string{"[ui]\nsummary_lines = -1\n", "[ui]\nsummary_lines = 11\n"} {
		_ = os.WriteFile(p, []byte(bad), 0o600)
		if _, err := Load(p, true); err == nil {
			t.Errorf("want error for %q", bad)
		}
	}
	// The removed two_line_rows key is rejected with a pointer to summary_lines.
	_ = os.WriteFile(p, []byte("[ui]\ntwo_line_rows = \"never\"\n"), 0o600)
	if _, err := Load(p, true); err == nil || !strings.Contains(err.Error(), "summary_lines") {
		t.Fatalf("two_line_rows: %v", err)
	}
}

func TestViewerConfig(t *testing.T) {
	cfg := Default()
	if cfg.Viewer.Mode != "auto" || cfg.Viewer.OnNoViewer != "launch" || cfg.Viewer.Follow ||
		cfg.Viewer.LaunchTimeout.Duration != 10*time.Second || cfg.Viewer.FollowDebounce.Duration != 250*time.Millisecond {
		t.Fatalf("viewer defaults: %+v", cfg.Viewer)
	}
	p := filepath.Join(t.TempDir(), "c.toml")
	data := `
[viewer]
on_no_viewer = "message"
launch = ["kitty", "{tmux}", "-S", "{socket}", "attach-session", "-t", "{target}"]
follow = true
follow_debounce = "100ms"
`
	_ = os.WriteFile(p, []byte(data), 0o600)
	cfg, err := Load(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Viewer.Mode != "auto" || cfg.Viewer.OnNoViewer != "message" || !cfg.Viewer.Follow ||
		len(cfg.Viewer.Launch) != 7 || cfg.Viewer.FollowDebounce.Duration != 100*time.Millisecond ||
		cfg.Viewer.LaunchTimeout.Duration != 10*time.Second {
		t.Fatalf("viewer overrides: %+v", cfg.Viewer)
	}
	for _, bad := range []string{
		"[viewer]\nmode = \"on\"\n",
		"[viewer]\non_no_viewer = \"ignore\"\n",
		"[viewer]\nlaunch = [\"\", \"x\"]\n",
	} {
		_ = os.WriteFile(p, []byte(bad), 0o600)
		if _, err := Load(p, true); err == nil {
			t.Errorf("want error for %q", bad)
		}
	}
}
