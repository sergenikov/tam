package summarize

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/sergenikov/tam/internal/textutil"
)

// CLI summarizes by running `claude -p` with the user's Claude Code login.
type CLI struct {
	Binary  string        // path or name of the claude binary
	Model   string        // --model value, e.g. "haiku"
	Timeout time.Duration // per call; the process group is killed on timeout
	Dir     string        // dedicated working directory

	mu      sync.Mutex
	spawned map[int]bool
}

// NewCLI returns a runner. dir is created on first use.
func NewCLI(binary, model string, timeout time.Duration, dir string) *CLI {
	if binary == "" {
		binary = "claude"
	}
	if model == "" {
		model = "haiku"
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return &CLI{Binary: binary, Model: model, Timeout: timeout, Dir: dir, spawned: map[int]bool{}}
}

// Available reports whether the claude binary is on PATH.
func (c *CLI) Available() bool {
	_, err := exec.LookPath(c.Binary)
	return err == nil
}

// Args is the argv (without the binary) for one call. Variadic flags
// (--tools, --mcp-config) are each followed by another flag or the end.
func (c *CLI) Args() []string {
	return []string{
		"-p",
		"--model", c.Model,
		"--output-format", "json",
		"--json-schema", Schema,
		"--no-session-persistence",
		"--tools", "",
		"--disable-slash-commands",
		"--setting-sources", "",
		"--system-prompt", SystemPrompt,
		"--strict-mcp-config",
		"--mcp-config", `{"mcpServers":{}}`,
	}
}

// Spawned reports whether pid is a claude process this runner started
// (still running). Discovery excludes these.
func (c *CLI) Spawned(pid int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.spawned[pid]
}

// ErrTimeout is returned when a call exceeds Timeout.
var ErrTimeout = errors.New("summarize: claude -p timed out")

// Summarize runs one claude -p call with the rendered input on stdin.
func (c *CLI) Summarize(ctx context.Context, in Input) (Result, error) {
	if c.Dir != "" {
		if err := os.MkdirAll(c.Dir, 0o700); err != nil {
			return Result{}, err
		}
	}
	cmd := exec.Command(c.Binary, c.Args()...)
	cmd.Dir = c.Dir
	cmd.Stdin = strings.NewReader(in.Render())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return Result{}, err
	}
	pid := cmd.Process.Pid
	c.mu.Lock()
	c.spawned[pid] = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.spawned, pid)
		c.mu.Unlock()
	}()

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(c.Timeout)
	defer timer.Stop()
	var err error
	select {
	case err = <-done:
	case <-timer.C:
		killProcessGroup(cmd)
		<-done
		return Result{}, ErrTimeout
	case <-ctx.Done():
		killProcessGroup(cmd)
		<-done
		return Result{}, ctx.Err()
	}
	if err != nil {
		msg := textutil.Truncate(textutil.Sanitize(stderr.String()), 200)
		if msg == "" {
			// claude -p --output-format json reports errors on stdout.
			if r, perr := parseOutput(stdout.Bytes()); perr != nil {
				msg = textutil.Truncate(perr.Error(), 200)
			} else {
				msg = r.Title
			}
		}
		return Result{}, fmt.Errorf("claude -p: %v: %s", err, msg)
	}
	return parseOutput(stdout.Bytes())
}

// cliOutput is the subset of `claude -p --output-format json` used here.
type cliOutput struct {
	Type             string          `json:"type"`
	Subtype          string          `json:"subtype"`
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	StopReason       string          `json:"stop_reason"`
	StructuredOutput json.RawMessage `json:"structured_output"`
}

// parseOutput decodes claude -p JSON output into a cleaned Result.
func parseOutput(data []byte) (Result, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return Result{}, errors.New("claude -p: empty output")
	}
	var out cliOutput
	if err := json.Unmarshal(data, &out); err != nil {
		return Result{}, fmt.Errorf("claude -p: unparseable output: %w", err)
	}
	if out.IsError || (out.Subtype != "" && out.Subtype != "success") {
		return Result{}, fmt.Errorf("claude -p: %s: %s", orNone(out.Subtype), textutil.Truncate(textutil.Sanitize(out.Result), 200))
	}
	if out.StopReason == "refusal" {
		return Result{}, ErrNoSummary
	}
	var r Result
	if len(out.StructuredOutput) > 0 && string(out.StructuredOutput) != "null" {
		if err := json.Unmarshal(out.StructuredOutput, &r); err != nil {
			return Result{}, fmt.Errorf("claude -p: bad structured_output: %w", err)
		}
	} else if s := strings.TrimSpace(out.Result); strings.HasPrefix(s, "{") {
		if err := json.Unmarshal([]byte(s), &r); err != nil {
			return Result{}, fmt.Errorf("claude -p: bad result JSON: %w", err)
		}
	}
	r = Clean(r)
	if r.Title == "" && r.Summary == "" {
		return Result{}, ErrNoSummary
	}
	return r, nil
}
