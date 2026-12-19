package config

import (
	"os"
	"path/filepath"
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
`
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ShowBg || cfg.Summarizer.Enabled || cfg.Summarizer.MinInterval.Duration != 45*time.Second ||
		cfg.Tmux.PollInterval.Duration != 5*time.Second ||
		len(cfg.ClaudeDirs) != 1 || len(cfg.Tmux.Sockets) != 1 {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
	if cfg.Summarizer.Model != "haiku" || cfg.Summarizer.Timeout.Duration != 60*time.Second || cfg.Summarizer.Debounce.Duration != 20*time.Second {
		t.Fatalf("defaults lost: %+v", cfg.Summarizer)
	}
}

func TestViewerConfig(t *testing.T) {
	cfg := Default()
	if cfg.Viewer.Mode != "auto" || cfg.Viewer.OnNoViewer != "launch" ||
		cfg.Viewer.LaunchTimeout.Duration != 10*time.Second {
		t.Fatalf("viewer defaults: %+v", cfg.Viewer)
	}
	p := filepath.Join(t.TempDir(), "c.toml")
	data := `
[viewer]
on_no_viewer = "message"
launch = ["kitty", "{tmux}", "-S", "{socket}", "attach-session", "-t", "{target}"]
`
	_ = os.WriteFile(p, []byte(data), 0o600)
	cfg, err := Load(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Viewer.Mode != "auto" || cfg.Viewer.OnNoViewer != "message" ||
		len(cfg.Viewer.Launch) != 7 ||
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

func TestCommandsConfig(t *testing.T) {
	if Default().Commands != "labels" {
		t.Fatal(Default().Commands)
	}
	dir := t.TempDir()
	for _, c := range []struct {
		data, want string
		err        bool
	}{
		{``, "labels", false},
		{`commands = "args"`, "args", false},
		{`commands = "off"`, "off", false},
		{`commands = "redacted"`, "", true},
	} {
		p := filepath.Join(dir, "c.toml")
		if err := os.WriteFile(p, []byte(c.data), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(p, true)
		if (err != nil) != c.err || (err == nil && cfg.Commands != c.want) {
			t.Errorf("%q: %q %v", c.data, cfg.Commands, err)
		}
	}
}
