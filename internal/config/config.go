// Package config loads tam's TOML configuration and supplies defaults.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"
)

// Duration is a time.Duration that decodes from TOML strings like "90s".
type Duration struct{ time.Duration }

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// Config is the full configuration file.
type Config struct {
	ClaudeDirs  []string   `toml:"claude_dirs"`
	ShowBg      bool       `toml:"show_bg"`
	ProcessScan bool       `toml:"process_scan"`
	Summarizer  Summarizer `toml:"summarizer"`
	Tmux        Tmux       `toml:"tmux"`
	UI          UI         `toml:"ui"`
	Viewer      Viewer     `toml:"viewer"`
}

// Summarizer settings.
type Summarizer struct {
	Enabled        bool     `toml:"enabled"`
	ClaudeBinary   string   `toml:"claude_binary"`
	Model          string   `toml:"model"` // passed to claude --model
	MaxConcurrency int      `toml:"max_concurrency"`
	Timeout        Duration `toml:"timeout"`
	MinInterval    Duration `toml:"min_interval"`
	Debounce       Duration `toml:"debounce"`
}

// Tmux settings.
type Tmux struct {
	Binary       string   `toml:"binary"`
	Sockets      []string `toml:"sockets"`
	PollInterval Duration `toml:"poll_interval"`
}

// Viewer settings: drive another tmux client instead of tam's own terminal.
type Viewer struct {
	Mode                  string   `toml:"mode"`         // auto | off
	OnNoViewer            string   `toml:"on_no_viewer"` // launch | inplace | message
	Launch                []string `toml:"launch"`       // argv template
	LaunchTimeout         Duration `toml:"launch_timeout"`
	Follow                bool     `toml:"follow"`
	FollowDebounce        Duration `toml:"follow_debounce"`
	IncludeControlClients bool     `toml:"include_control_clients"`
}

// UI settings.
type UI struct {
	// SummaryLines is how many wrapped summary lines sit under each title
	// (0 = one-line rows). Every row reserves them, so rows never change
	// height when a summary changes.
	SummaryLines int `toml:"summary_lines"`
}

// MaxSummaryLines bounds ui.summary_lines.
const MaxSummaryLines = 10

// Default returns the default configuration.
func Default() Config {
	return Config{
		ShowBg: true,
		Summarizer: Summarizer{
			Enabled:        true,
			ClaudeBinary:   "claude",
			Model:          "haiku",
			MaxConcurrency: 1,
			Timeout:        Duration{60 * time.Second},
			MinInterval:    Duration{90 * time.Second},
			Debounce:       Duration{20 * time.Second},
		},
		Tmux: Tmux{
			Binary:       "tmux",
			PollInterval: Duration{2 * time.Second},
		},
		UI: UI{SummaryLines: 3},
		Viewer: Viewer{
			Mode:           "auto",
			OnNoViewer:     "launch",
			LaunchTimeout:  Duration{10 * time.Second},
			FollowDebounce: Duration{250 * time.Millisecond},
		},
	}
}

// DefaultPath is os.UserConfigDir()/tam/config.toml.
func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "tam", "config.toml")
}

// CacheDir is os.UserCacheDir()/tam, falling back to the temp dir.
func CacheDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "tam")
}

// Load reads the config at path over the defaults. A missing file at the
// default path is not an error; a missing explicitly given file is.
func Load(path string, explicit bool) (Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && !explicit {
			return cfg, nil
		}
		return cfg, err
	}
	md, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	if md.IsDefined("ui", "two_line_rows") {
		return cfg, fmt.Errorf("%s: ui.two_line_rows was removed: summaries now wrap under each title; use ui.summary_lines (0 = one-line rows)", path)
	}
	return cfg, cfg.Validate()
}

// Validate checks enumerated values and fills zero values with defaults.
func (c *Config) Validate() error {
	d := Default()
	if c.UI.SummaryLines < 0 || c.UI.SummaryLines > MaxSummaryLines {
		return fmt.Errorf("ui.summary_lines: %d is out of range (0–%d)", c.UI.SummaryLines, MaxSummaryLines)
	}
	if c.Summarizer.Model == "" {
		c.Summarizer.Model = d.Summarizer.Model
	}
	if c.Summarizer.ClaudeBinary == "" {
		c.Summarizer.ClaudeBinary = d.Summarizer.ClaudeBinary
	}
	if c.Summarizer.Timeout.Duration <= 0 {
		c.Summarizer.Timeout = d.Summarizer.Timeout
	}
	if c.Summarizer.MaxConcurrency <= 0 {
		c.Summarizer.MaxConcurrency = d.Summarizer.MaxConcurrency
	}
	if c.Summarizer.MinInterval.Duration <= 0 {
		c.Summarizer.MinInterval = d.Summarizer.MinInterval
	}
	if c.Summarizer.Debounce.Duration <= 0 {
		c.Summarizer.Debounce = d.Summarizer.Debounce
	}
	if c.Tmux.Binary == "" {
		c.Tmux.Binary = d.Tmux.Binary
	}
	if c.Tmux.PollInterval.Duration <= 0 {
		c.Tmux.PollInterval = d.Tmux.PollInterval
	}
	switch c.Viewer.Mode {
	case "auto", "off":
	case "":
		c.Viewer.Mode = d.Viewer.Mode
	default:
		return fmt.Errorf("viewer.mode: unknown value %q (auto | off)", c.Viewer.Mode)
	}
	switch c.Viewer.OnNoViewer {
	case "launch", "inplace", "message":
	case "":
		c.Viewer.OnNoViewer = d.Viewer.OnNoViewer
	default:
		return fmt.Errorf("viewer.on_no_viewer: unknown value %q (launch | inplace | message)", c.Viewer.OnNoViewer)
	}
	if len(c.Viewer.Launch) > 0 && c.Viewer.Launch[0] == "" {
		return errors.New("viewer.launch: the first element (the program) is empty")
	}
	if c.Viewer.LaunchTimeout.Duration <= 0 {
		c.Viewer.LaunchTimeout = d.Viewer.LaunchTimeout
	}
	if c.Viewer.FollowDebounce.Duration <= 0 {
		c.Viewer.FollowDebounce = d.Viewer.FollowDebounce
	}
	return nil
}
