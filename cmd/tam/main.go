// Command tam (tmux agents manager) lists the Claude Code sessions running
// on this machine, summarizes what each is doing, and jumps to their tmux
// panes.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sergenikov/tam/internal/claudefs"
	"github.com/sergenikov/tam/internal/config"
	"github.com/sergenikov/tam/internal/state"
	"github.com/sergenikov/tam/internal/summarize"
	"github.com/sergenikov/tam/internal/textutil"
	"github.com/sergenikov/tam/internal/tmux"
	"github.com/sergenikov/tam/internal/ui"
)

// version is set with -ldflags "-X main.version=...".
var version = "dev"

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

type globals struct {
	configPath  string
	noSummarize bool
	claudeDirs  multiFlag
	debugLog    string
	popup       bool
	viewer      string // --viewer: auto | off | <client>
}

func (g *globals) register(fs *flag.FlagSet) {
	// Current values are the defaults, so global flags given before a
	// subcommand survive the subcommand's own flag set.
	fs.StringVar(&g.configPath, "config", g.configPath, "config file (default "+config.DefaultPath()+")")
	fs.BoolVar(&g.noSummarize, "no-summarize", g.noSummarize, "don't generate summaries")
	fs.Var(&g.claudeDirs, "claude-dir", "extra Claude config root (repeatable)")
	fs.StringVar(&g.debugLog, "debug-log", g.debugLog, "write debug logs to this file")
}

const usage = `tam — tmux agents manager

Usage:
  tam [flags]                  start the TUI
  tam --popup [flags]          TUI that exits after a jump (for tmux display-popup)
  tam --viewer auto|off|<tty>  TUI; Enter switches another terminal (the viewer), or pin one
  tam list [--json] [--summarize]
                               print sessions (cached summaries; --summarize refreshes them)
  tam jump [--viewer auto|<tty>] [--self <client>] <id|prefix|n>
                               jump to a session by session-id prefix or list index
                               (in place, or in the viewer with --viewer)
  tam version

Flags:
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if os.Getenv("GOMAXPROCS") == "" {
		// tam is mostly idle; on many-core machines the scheduler's idle
		// spinning across many Ps dominated its CPU use.
		runtime.GOMAXPROCS(2)
	}
	if p := os.Getenv("TAM_CPUPROFILE"); p != "" {
		// Opt-in CPU profile for diagnosing idle overhead.
		if f, err := os.Create(p); err == nil {
			_ = pprof.StartCPUProfile(f)
			defer func() { pprof.StopCPUProfile(); f.Close() }()
		}
	}
	var g globals
	fs := flag.NewFlagSet("tam", flag.ContinueOnError)
	g.register(fs)
	fs.BoolVar(&g.popup, "popup", false, "exit after a successful jump")
	fs.StringVar(&g.viewer, "viewer", "", "viewer mode: auto, off, or a client tty to pin (e.g. /dev/pts/7)")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, usage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		if g.popup && g.viewer != "" {
			fmt.Fprintln(os.Stderr, "tam: --viewer can't be used with --popup (a popup always jumps in place)")
			return 2
		}
		return runTUI(&g)
	}
	switch rest[0] {
	case "list":
		return runList(&g, rest[1:])
	case "jump":
		return runJump(&g, rest[1:])
	case "version":
		fmt.Println("tam", version)
		return 0
	case "help":
		fs.Usage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "tam: unknown command %q\n", rest[0])
		fs.Usage()
		return 2
	}
}

type app struct {
	cfg    config.Config
	store  *state.Store
	cli    *summarize.CLI
	logger *slog.Logger
	closer io.Closer
}

// setup loads config and builds the store. withSummarizer controls whether
// the summarizer may run (the TUI and `list --summarize`).
func setup(g *globals, withSummarizer bool) (*app, error) {
	path, explicit := g.configPath, g.configPath != ""
	if !explicit {
		path = config.DefaultPath()
	}
	cfg, err := config.Load(path, explicit)
	if err != nil {
		return nil, err
	}
	a := &app{cfg: cfg}
	a.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	if g.debugLog != "" {
		f, err := os.OpenFile(g.debugLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return nil, err
		}
		a.closer = f
		a.logger = slog.New(slog.NewTextHandler(f, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}

	cacheDir := config.CacheDir()
	sumDir := filepath.Join(cacheDir, "summarizer-cwd")
	a.cli = summarize.NewCLI(cfg.Summarizer.ClaudeBinary, cfg.Summarizer.Model, cfg.Summarizer.Timeout.Duration, sumDir)

	var sum summarize.Summarizer
	sumState := "on"
	switch {
	case !cfg.Summarizer.Enabled || g.noSummarize:
		sumState = "disabled"
	case !a.cli.Available():
		sumState = "unavailable: " + cfg.Summarizer.ClaudeBinary + " not on PATH"
	case !withSummarizer:
		sumState = "cached only"
	default:
		sum = a.cli
	}

	sched := summarize.DefaultSchedConfig()
	sched.Quiet = cfg.Summarizer.Debounce.Duration
	sched.MinInterval = cfg.Summarizer.MinInterval.Duration
	sched.Concurrency = cfg.Summarizer.MaxConcurrency

	tc := tmux.NewClient(cfg.Tmux.Binary)
	a.store = state.New(state.Options{
		Roots:           claudefs.Roots(append(append([]string{}, cfg.ClaudeDirs...), g.claudeDirs...)),
		Summarizer:      sum,
		SummarizerState: sumState,
		SchedConfig:     sched,
		CachePath:       filepath.Join(cacheDir, "summaries.json"),
		SummarizerDir:   sumDir,
		Spawned:         a.cli.Spawned,
		Tmux:            tc,
		TmuxSockets:     cfg.Tmux.Sockets,
		TmuxInterval:    cfg.Tmux.PollInterval.Duration,
		TmuxEnabled:     tmux.Supported(),
		ProcessScan:     cfg.ProcessScan,
		Commands:        cfg.Commands,
		Logger:          a.logger,
	})
	return a, nil
}

func (a *app) close() {
	if a.closer != nil {
		a.closer.Close()
	}
}

func runTUI(g *globals) int {
	a, err := setup(g, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tam:", err)
		return 1
	}
	defer a.close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := a.store.Load(ctx)
	go a.store.Run(ctx)

	m := ui.New(ui.Options{
		Store:      a.store,
		First:      first,
		Popup:      g.popup,
		ShowBg:     a.cfg.ShowBg,
		Glyphs:     glyphMode(os.Getenv, a.logger),
		TmuxBinary: a.cfg.Tmux.Binary,
		Tmux:       tmux.NewClient(a.cfg.Tmux.Binary),
		Viewer:     viewerOptions(a.cfg.Viewer, g),
		Logger:     a.logger,
	})
	// 15 fps is plenty for a status list; the default 60 fps renderer ticker
	// was a measurable share of idle CPU.
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithReportFocus(), tea.WithFPS(15))
	final, err := p.Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "tam:", err)
		return 1
	}
	if fm, ok := final.(ui.Model); ok && fm.ExitMessage() != "" {
		fmt.Fprintln(os.Stderr, fm.ExitMessage())
	}
	return 0
}

// glyphMode picks the switch marker: TAM_GLYPHS=emoji|text if set (one
// config file is often shared by terminals with different fonts), else text
// for obviously non-UTF-8 setups (a console TERM, or a locale without
// UTF-8), else emoji. No query can tell whether the font draws the emoji
// two cells wide; TAM_GLYPHS=text is the fix when it doesn't.
func glyphMode(getenv func(string) string, logger *slog.Logger) string {
	switch v := getenv("TAM_GLYPHS"); v {
	case "emoji", "text":
		return v
	case "":
	default:
		logger.Debug("TAM_GLYPHS ignored (emoji | text)", "value", v)
	}
	term := getenv("TERM")
	if term == "dumb" || term == "linux" || strings.HasPrefix(term, "vt") || strings.HasPrefix(term, "cons") {
		return "text"
	}
	locale := ""
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := getenv(k); v != "" {
			locale = v
			break
		}
	}
	l := strings.ToLower(locale)
	if !strings.Contains(l, "utf-8") && !strings.Contains(l, "utf8") {
		return "text"
	}
	return "emoji"
}

// viewerOptions merges the [viewer] config with --viewer.
func viewerOptions(c config.Viewer, g *globals) ui.ViewerOptions {
	o := ui.ViewerOptions{
		Mode:           c.Mode,
		OnNoViewer:     c.OnNoViewer,
		Launch:         c.Launch,
		LaunchTimeout:  c.LaunchTimeout.Duration,
		IncludeControl: c.IncludeControlClients,
	}
	switch g.viewer {
	case "":
	case "auto", "off":
		o.Mode = g.viewer
	default:
		o.Mode, o.Pin = "auto", g.viewer
	}
	return o
}

func listSessions(g *globals, summarizeNow bool) (*app, state.Snapshot, error) {
	a, err := setup(g, summarizeNow)
	if err != nil {
		return nil, state.Snapshot{}, err
	}
	ctx := context.Background()
	a.store.Load(ctx)
	a.store.LoadTranscripts()
	if summarizeNow {
		a.store.SummarizeNow(ctx)
	}
	return a, a.store.Snapshot(), nil
}

func runList(g *globals, args []string) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	g.register(fs)
	asJSON := fs.Bool("json", false, "print JSON")
	doSum := fs.Bool("summarize", false, "summarize sessions whose activity changed (runs claude -p)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	a, snap, err := listSessions(g, *doSum)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tam:", err)
		return 1
	}
	defer a.close()
	if *asJSON {
		type jsonSession struct {
			Index int `json:"index"`
			state.Session
			Status string `json:"status"`
			Tmux   string `json:"tmux_location,omitempty"`
		}
		out := make([]jsonSession, 0, len(snap.Sessions))
		for i, s := range snap.Sessions {
			js := jsonSession{Index: i + 1, Session: s, Status: s.Status.String()}
			if s.Tmux != nil {
				js.Tmux = s.Tmux.String()
			}
			out = append(out, js)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			return 1
		}
		return 0
	}
	if len(snap.Sessions) == 0 {
		fmt.Println("no live Claude sessions")
		return 0
	}
	printList(os.Stdout, snap.Sessions, time.Now())
	return 0
}

// printList prints the sessions table. A CMD column appears only when some
// session is running a command; subagents follow their session as
// unnumbered └ lines, so row n is still session n.
func printList(w io.Writer, ss []state.Session, now time.Time) {
	withCmd := false
	for _, s := range ss {
		if len(s.Commands) > 0 {
			withCmd = true
		}
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	cols := []string{"#", "STATUS", "TITLE", "CMD", "PROJECT", "BRANCH", "TMUX", "ACTIVE", "PID", "ID"}
	row := func(cells ...string) {
		if !withCmd {
			cells = append(cells[:3:3], cells[4:]...)
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	row(cols...)
	for i, s := range ss {
		title := s.Title
		switch {
		case s.IsBg():
			title = "[bg] " + title
		case s.Parked:
			title = "[parked] " + title
		}
		row(strconv.Itoa(i+1), s.Status.String(), textutil.Truncate(title, 48), textutil.Truncate(commandBadge(s), 20),
			textutil.Truncate(s.Project, 20), textutil.Truncate(orDash(s.Branch), 24), s.Tmux.String(),
			ui.Ago(now, s.LastActivity), strconv.Itoa(s.PID), shortID(s.ID))
		for _, a := range s.Subagents {
			indent := "  └ "
			if a.Depth > 1 {
				indent = "    └ "
			}
			row("", "", textutil.Truncate(indent+a.Type+": "+a.Description, 48), "", "", "", "", ui.Ago(now, a.LastActivity), "", a.State)
		}
	}
	tw.Flush()
}

// commandBadge is the list's command text: "$ go test", "+N" for more.
func commandBadge(s state.Session) string {
	if len(s.Commands) == 0 {
		return ""
	}
	b := "$ " + s.Commands[0].Label
	if n := len(s.Commands) - 1; n > 0 {
		b += fmt.Sprintf(" +%d", n)
	}
	return b
}

func runJump(g *globals, args []string) int {
	fs := flag.NewFlagSet("jump", flag.ContinueOnError)
	g.register(fs)
	viewer := g.viewer
	if viewer == "" {
		viewer = "off"
	}
	fs.StringVar(&viewer, "viewer", viewer, "off (jump in place), auto, or a client tty to switch")
	self := fs.String("self", "", "the client running tam (pass '#{client_name}' from run-shell); excluded as a viewer")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: tam jump [--viewer auto|<tty>] [--self <client>] <id|prefix|n>")
		return 2
	}
	a, snap, err := listSessions(g, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tam:", err)
		return 1
	}
	defer a.close()
	s, err := resolve(snap.Sessions, fs.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "tam:", err)
		return 1
	}
	if s.Tmux == nil {
		fmt.Fprintf(os.Stderr, "tam: session %s is not running in tmux\n", shortID(s.ID))
		return 1
	}
	if viewer != "off" && tmux.Supported() {
		return jumpViewer(a, snap, s.Tmux.Pane(), viewer, *self)
	}
	return jumpInPlace(a, s.Tmux.Pane())
}

func jumpInPlace(a *app, p tmux.Pane) int {
	plan := tmux.PlanJump(a.cfg.Tmux.Binary, tmux.OwnSocket(), p)
	cmd := exec.Command(plan.Argv[0], plan.Argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "tam:", err)
		return 1
	}
	return 0
}

// jumpViewer is `tam jump --viewer`: switch or hand over the viewer, or
// apply on_no_viewer. A launch exits right after starting the launcher.
func jumpViewer(a *app, snap state.Snapshot, p tmux.Pane, viewer, self string) int {
	own := tmux.OwnFromEnv()
	own.Self = self
	sel := tmux.Selection{IncludeControl: a.cfg.Viewer.IncludeControlClients}
	if viewer != "auto" {
		sel.Pin = viewer
	}
	if own.NoPane && own.Self == "" && sel.Pin == "" {
		fmt.Fprintln(os.Stderr, "tam: inside a popup or run-shell tam can't tell which client ran it; pass --self '#{client_name}' (run-shell expands it) or --viewer <tty>")
		return 2
	}
	if fresh, ok := snap.Tmux.FindPane(p.Socket, p.PaneID); ok {
		p = fresh
	}
	path := tmuxPath(a.cfg.Tmux.Binary)
	dec := tmux.Decide(snap.Tmux, own, sel, p, path)
	run := func(argv []string) error {
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	switch dec.Kind {
	case tmux.DecideSwitch:
		if err := run(dec.Plan.Argv); err != nil {
			fmt.Fprintln(os.Stderr, "tam:", err)
			return 1
		}
		return 0
	case tmux.DecideHandover:
		if err := run(dec.Plan.Argv); err != nil {
			fmt.Fprintln(os.Stderr, "tam:", err)
			return 1
		}
		// detach-client returns before the new client exists; confirm it
		// reached the target server.
		tc := tmux.NewClient(a.cfg.Tmux.Binary)
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
			if srv, err := tc.ListServer(context.Background(), dec.Target.Socket); err == nil {
				for _, c := range srv.Clients {
					if c.Name == dec.Viewer.Name {
						return 0
					}
				}
			}
		}
		fmt.Fprintf(os.Stderr, "tam: viewer %s didn't reach %s\n", tmux.ShortClient(dec.Viewer.Name), tmux.SocketBase(dec.Target.Socket))
		return 1
	case tmux.DecideNone:
		switch a.cfg.Viewer.OnNoViewer {
		case "message":
		case "launch":
			if len(a.cfg.Viewer.Launch) == 0 {
				return jumpInPlace(a, p)
			}
			argv, err := tmux.LaunchArgv(a.cfg.Viewer.Launch, tmux.LaunchVars{Tmux: path, Socket: dec.Target.Socket,
				Target: dec.Target.String(), Distro: os.Getenv("WSL_DISTRO_NAME")})
			if err == nil {
				_, err = tmux.StartDetached(argv)
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "tam: launch:", err)
				return 1
			}
			return 0
		default:
			return jumpInPlace(a, p)
		}
	}
	fmt.Fprintln(os.Stderr, "tam:", dec.Message)
	return 1
}

// tmuxPath resolves the tmux binary to an absolute path (viewer commands run
// in other clients, whose PATH may differ).
func tmuxPath(binary string) string {
	if p, err := exec.LookPath(binary); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
	}
	return binary
}

// resolve finds a session by 1-based list index, or by a prefix of either
// half's session id or of its job id. A row matching several ways counts
// once.
func resolve(ss []state.Session, arg string) (state.Session, error) {
	if n, err := strconv.Atoi(arg); err == nil && len(arg) < 6 {
		if n < 1 || n > len(ss) {
			return state.Session{}, fmt.Errorf("no session #%d (have %d)", n, len(ss))
		}
		return ss[n-1], nil
	}
	var hits []state.Session
	for _, s := range ss {
		ids := []string{s.ID, s.JobID, s.ParkedJobID}
		if s.Bg != nil {
			ids = append(ids, s.Bg.ID, s.Bg.JobID)
		}
		for _, id := range ids {
			if id != "" && strings.HasPrefix(id, arg) {
				hits = append(hits, s)
				break
			}
		}
	}
	switch len(hits) {
	case 0:
		return state.Session{}, fmt.Errorf("no session with id prefix %q", arg)
	case 1:
		return hits[0], nil
	}
	return state.Session{}, fmt.Errorf("id prefix %q is ambiguous (%d sessions)", arg, len(hits))
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
