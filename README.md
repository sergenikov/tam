# tam — tmux agents manager

`tam` is a terminal UI that lists every Claude Code session running on your machine, shows what each one is working on (a short title and summary written by Claude Haiku), and jumps to the exact tmux session, window and pane of sessions running inside tmux. In viewer mode tam stays on screen and switches another terminal (the viewer) to the session you pick.

tam only observes. It never creates, renames or kills tmux sessions or Claude processes, and it never writes to `~/.claude`.

```
tam · 3 sessions · 1 waiting · 1 working · 1 idle · sort: started · summaries: on · viewer: pts/7 → main:2.1
⠋ 💻 Refactor auth middleware                                          api-gateway    feat/auth        ▸main:2.1      3m
     Rewriting token validation to use the new JWKS cache, then running the gateway integration tests against the
     staging identity provider.

◐ 💻 Waiting: approve Bash                                             infra          main             ops:0.0       12s
     Running the migration dry-run; waiting for approval to execute the Bash command.


○    Fix flaky upload test                                             mv-ui          fix/upload       —              1h
     Added retries around the upload mock and re-ran the suite.


```

In a narrow window (here 60 columns) the branch column goes first, then project, then the tmux location, and summaries wrap:

```
⠋ 💻 Refactor auth middlew… api-gateway    ▸main:2.1      3m
     Rewriting token validation to use the new JWKS cache,
     then running the gateway integration tests against the
     staging identity provider.
```

## Install

Requires Go 1.26 or newer to build (the current `golang.org/x/sys` needs it). With an older Go and the default `GOTOOLCHAIN=auto`, `go` downloads the 1.26 toolchain automatically.

```sh
make build            # bin/tam
make test lint        # tests, go vet, gofmt
make cross            # bin/tam-{linux,darwin,windows}-{amd64,arm64}
```

Or `go install github.com/sergenikov/tam/cmd/tam@latest`.

## Usage

```
tam                       start the TUI
tam --popup               TUI that exits after a jump (for tmux display-popup)
tam --viewer auto|off|<tty>
                          TUI with viewer mode on (default), off, or pinned to one client
tam --follow              TUI with follow mode on
tam list [--json]         print sessions (cached summaries only; no model calls)
tam list --summarize      also summarize sessions whose activity changed (runs claude -p)
tam jump <id|prefix|n>    jump to a session by session-id prefix or list index (in place)
tam jump --viewer auto|<tty> [--self <client>] <id|prefix|n>
                          switch the viewer instead
tam version
```

Flags (before or after the subcommand): `--config <path>`, `--no-summarize`, `--claude-dir <path>` (repeatable), `--debug-log <path>`. `--viewer` and `--popup` can't be combined.

### Viewer mode: keep tam open next to your sessions

Run tam in one terminal and keep a second terminal attached to your work session. `Enter` in tam makes the selected session's tmux session, window and pane the current ones **in the second terminal** (the viewer); tam's own terminal doesn't change. Keyboard focus stays in tam, so switch windows yourself (for example `alt+tab`) to type into the session.

tam must not run inside the session it switches to: a session has one current window, so showing another window of tam's session elsewhere would move tam's terminal too. Recommended layout, with your Claude sessions in tmux session `0`:

```sh
# terminal 1: the viewer
tmux attach -t 0
# terminal 2: tam in a session of its own (or just `tam` with no tmux at all)
tmux new -A -s tam tam
```

The header shows which client tam drives, e.g. `viewer: pts/7 → 0:2.1`; the session it shows is marked `▸` in the list, `◂ viewer` in the tmux view (`t`), and tam's own session is labelled `[tam]` there.

- **Choosing the viewer:** a client pinned with `--viewer <tty>` or the picker (`v`), else the client tam last switched, else the newest attached client. tam's own terminal, and any terminal showing tam's session, are never used.
- **tam in your work session:** if another terminal shows tam's session, the header says `viewer: none (1 other client shares tam's session)`; `Enter` on a session in tam's own tmux session says `target is in tam's tmux session "0" — run tam outside it…`. `i` still jumps in place.
- **No viewer attached:** `on_no_viewer` decides: `launch` (default) runs your `[viewer] launch` command to open a terminal at the session and adopts it as the viewer; with no `launch` set it jumps in place as before. `inplace` always jumps in place, `message` only says so.
- **Session on another tmux server:** the viewer is moved there with `detach-client -E` (no confirmation; your own terminal is untouched). The old server keeps running; detaching that viewer later returns to whatever started tmux in it (a shell prompt, or the terminal closes if tmux was its command).
- **Follow mode** (`f`, `--follow` or `follow = true`; off by default): the viewer follows the cursor once it rests for `follow_debounce`. It never opens terminals or moves the viewer between servers. Every switch changes the target session's current window for all its clients and unzooms a zoomed window, which is why it's off by default.
- **Grouped sessions** (`tmux new -t 0 -s view`) work: targets name the session explicitly, so tmux never picks tam's session for a window linked into several.
- **Popups:** `tam --popup` always jumps in place (it exists to switch the client that opened it). A viewer that has a popup open is still switched; the popup stays on top.

#### Opening a viewer terminal automatically

`[viewer] launch` is an argv list (no shell). Placeholders: `{tmux}` (absolute tmux path), `{socket}`, `{target}` (`<session_id>:<window_id>.<pane_id>`, e.g. `$0:@2.%12`), `{attach_sh}` (the whole `tmux -S … attach-session -t …` command as one shell-quoted string) and `{distro}` (`$WSL_DISTRO_NAME`). tam refuses to launch if the tmux path, socket or distro contains anything but `A-Z a-z 0-9 - _ . / = @ % + : ,`.

```toml
[viewer]
# WSL2 + Windows Terminal: a new tab in a window named "tam" (untested: run manual test 8 in SPEC-viewer.md first)
launch = ["wt.exe", "-w", "tam", "nt", "wsl.exe", "-d", "{distro}", "-e", "{tmux}", "-S", "{socket}", "attach-session", "-t", "{target}"]
# GNOME Terminal
# launch = ["gnome-terminal", "--", "{tmux}", "-S", "{socket}", "attach-session", "-t", "{target}"]
# kitty / alacritty
# launch = ["kitty", "{tmux}", "-S", "{socket}", "attach-session", "-t", "{target}"]
# macOS Terminal.app
# launch = ["osascript", "-e", "tell application \"Terminal\" to do script \"{attach_sh}\""]
```

While the terminal starts, the header shows `viewer: launching…` and further `Enter` presses only change where it ends up. Errors (launcher not found, non-zero exit, nothing attached within `launch_timeout`) appear in the footer.

#### From key bindings

`tam jump --viewer auto 1` switches the viewer from a shell. From a tmux binding use `run-shell` and pass the calling client, so tam doesn't pick it as the viewer (untested): `bind V run-shell "tam jump --viewer auto --self '#{client_name}' 1"`.

### tmux popup binding

```tmux
bind C-a display-popup -E -w 90% -h 80% tam --popup
# Lets tam slow its tmux polling while the pane is unfocused:
set -g focus-events on
```

With `--popup`, tam exits after a successful jump, so the popup closes.

### Keys

| Key | Action |
|---|---|
| `j`/`k`, arrows | move |
| `g g` / `G` | top / bottom |
| `Enter` | show the session's pane in the viewer terminal (in place if viewer mode is off or no viewer, see above) |
| `i` | jump in place: switch tam's own terminal (the pre-viewer behaviour) |
| `v` | viewer picker: `j/k` move (the highlighted terminal flashes `tam: viewer candidate N`), `enter`/`1`–`9` pin, `a` auto, `x` off, `n` open a new terminal, `esc` close |
| `f` | follow mode on/off |
| `/` | filter (fuzzy over title, summary, project, branch, tmux location); `esc` clears |
| `s` | cycle sort: started (default) / status / activity / project / tmux |
| `o` | group by tmux session |
| `t` | tmux view: every server, session, window and pane, Claude panes marked |
| `d`, `tab` | detail pane (right if the terminal is ≥ 140 columns, else bottom) |
| `r` | re-summarize the selected session now |
| `b` | show/hide background (`bg`) sessions |
| `?` | help |
| `q`, `ctrl+c` | quit |

Mouse: click selects (any line of a row), double-click jumps, wheel scrolls. Glyphs: `●` working (animated), `◐` waiting for input, `○` idle. Badges: `[bg]`, `[sdk]`, `[no-summary]`, `⚠` (summary error; details in the detail pane); in a narrow window they move to the start of the summary.

### The session list

- **Order:** oldest session first (by when its Claude process started), so rows stay where they are: status changes, activity and new summaries never move a row, new sessions appear at the bottom, and a row only moves up when a session above it ends. Waiting sessions stay in place too; they're highlighted and counted in the header. `s` switches to `status` order (waiting first, then most recent activity) and the other orders; in every order the cursor stays on its session. `tam list` and `tam jump <n>` use the same order, so `tam jump 2` is row 2 of the list (with background sessions shown, no filter and no grouping).
- **Summaries** wrap under the title, up to `summary_lines` lines (default 3), the last cut with `…` when longer; `d` shows the whole summary. Every row reserves all its summary lines, so a summary changing length never moves the rows below it, at the cost of blank lines under short summaries.
- **Switch marker:** `💻` before the title means `Enter` will take you to that session from where tam runs: with a viewer, the viewer can be switched (or moved to the session's server); with no viewer, `on_no_viewer` opens a terminal or jumps in place; in a popup or with viewer mode off, any session in tmux. Sessions `Enter` would refuse (in tam's own tmux session, a pinned viewer that's gone, `on_no_viewer = "message"` with no viewer) and sessions outside tmux have no marker. tam picks `>_` instead of `💻` when `TERM` is a console (`linux`, `vt…`, `dumb`) or the locale isn't UTF-8. If your terminal draws `💻` one cell wide (that row's columns shift left by one), set `TAM_GLYPHS=text`; `TAM_GLYPHS=emoji` forces the emoji.
- **Narrow windows:** columns drop while the title would get narrower than 20 cells: branch first, then project, then the tmux location (with it the `▸` viewer marker; the header still says where the viewer is). Glyph, marker, title and age always stay.

### How jumping works

These are the in-place jumps (`i`, `--popup`, `tam jump`, and `Enter` when there's no viewer). All commands run as argv lists (no shell) and target ids (`$N`, `@N`, `%N`), never names. The pane table is re-read first; if the pane is gone, tam says so.

- **tam inside tmux, same server:** `tmux -S <sock> switch-client -t <pane_id>`. tam keeps running in its own pane (unless `--popup`).
- **tam outside tmux:** tam suspends and runs `tmux -S <sock> attach-session -t <session_id> ; select-window -t <window_id> ; select-pane -t <pane_id>`. When you detach, tam resumes.
- **tam inside tmux, target on another server:** after a `y/N` confirmation, `tmux detach-client -E "<attach command>"` replaces your client with one on the other server, without nesting.
- **Session not in tmux:** Enter opens the detail pane and says so.

## Summaries

Titles and summaries come from Claude Haiku through the `claude` CLI in print mode, using your existing Claude Code login. There is no Anthropic SDK and no API key involved. tam runs, with no shell and the prompt on stdin:

```
claude -p --model haiku --output-format json --json-schema <schema> --no-session-persistence
       --tools "" --disable-slash-commands --setting-sources "" --system-prompt <prompt>
       --strict-mcp-config --mcp-config '{"mcpServers":{}}'
```

from the working directory `<user cache dir>/tam/summarizer-cwd`, one call at a time, with a 60 s timeout (the process group is killed on timeout). Sessions whose cwd is that directory, and processes tam started, are excluded from the list.

What was verified against Claude Code 2.1.352 (`claude --help` plus manual runs):

- Every flag above exists. `--tools` and `--mcp-config` are variadic, so each is followed by another flag.
- `--setting-sources ""` is accepted and login still works, so your `CLAUDE.md`, hooks and plugins aren't loaded. `--bare` isn't used, because it skips OAuth/keychain credentials.
- `--model haiku` resolves to `claude-haiku-5-5`. One call takes about 4–5 s.
- Output is a single JSON object with `type: "result"`, `subtype: "success"`, `is_error`, `result` (the text) and `structured_output` (the schema-validated object). tam reads `structured_output`, falls back to parsing `result`, and treats `is_error`, a non-`success` subtype, a non-zero exit or unparseable output as an error (retried with backoff from 30 s to 10 min). A refusal or an empty result counts as "no summary" and isn't retried until the session's activity changes.

When a session is summarized: its input (project, branch, status, first prompt, recent prompts/assistant text/tool calls — never tool results) must differ from what was last summarized, and either activity settled (20 s quiet with ≥ 3 new items or 90 s since the last summary), 120 s passed since the last summary, the status changed to waiting or idle, or it has no summary yet (after 5 s of quiet). Waiting and on-screen sessions go first.

Summaries are cached in `<user cache dir>/tam/summaries.json` (mode 0600, merged on write so several tam instances can share it, entries unseen for 7 days pruned). Restarting tam shows cached summaries without new calls.

If summaries are disabled or `claude` isn't on `PATH`, titles fall back to Claude Code's own session name, then the project name, and the summary shows the last user prompt.

**Data note:** summarizing sends excerpts of your session transcripts (prompts, assistant text, tool names and short arguments such as file paths and truncated commands) to Anthropic through Claude Code. Set `enabled = false` under `[summarizer]`, or pass `--no-summarize`, to turn this off.

## Configuration

`<user config dir>/tam/config.toml` (`~/.config/tam/config.toml` on Linux, `~/Library/Application Support/tam/config.toml` on macOS). Defaults:

```toml
claude_dirs = []                 # extra roots; $CLAUDE_CONFIG_DIR or ~/.claude always included
show_bg = true
process_scan = false             # also list Claude processes with no session file (old versions)

[summarizer]
enabled = true
claude_binary = "claude"
model = "haiku"                  # passed to claude --model
max_concurrency = 1
timeout = "60s"
min_interval = "90s"
debounce = "20s"

[tmux]
binary = "tmux"
sockets = []                     # extra tmux socket paths
poll_interval = "2s"

[ui]
summary_lines = 3                # wrapped summary lines under each title (0–10); 0 = one-line rows

[viewer]
mode = "auto"                    # auto: Enter drives the viewer | off: Enter jumps in place
on_no_viewer = "launch"          # launch | inplace | message ("launch" acts as "inplace" while launch is empty)
launch = []                      # argv template, see "Opening a viewer terminal automatically"
launch_timeout = "10s"
follow = false
follow_debounce = "250ms"
include_control_clients = false  # also drive control-mode clients (tmux -CC, e.g. iTerm2)
```

A viewer can't be pinned in the config (ttys are reassigned after a restart); use `--viewer <tty>` or `v`.

## How it finds sessions

- **Sessions:** `<root>/sessions/<pid>.json`, written by Claude Code per process. A file counts only if its process is alive and is the same process (on Linux, `procStart` must equal field 22 of `/proc/<pid>/stat`; otherwise the process start time must fall within 60 s before to 2 s after `startedAt` and the command line must be Claude Code). Files from other hosts or pid namespaces (`pidDomain`) are skipped. Dead files are ignored, never deleted.
- **Transcripts:** `<root>/projects/*/<sessionId>.jsonl`, read from the last 512 KiB and then incrementally; nothing proportional to transcript size happens after the first read.
- **tmux panes and clients:** one `list-panes -a \; list-clients` exec per server every 2 s (10 s while unfocused). Servers are the default socket, configured sockets, and the `TMUX` socket of each Claude process. A session maps to a pane by its `TMUX`/`TMUX_PANE` environment, then the session file's `tmux` field, then by walking its parent processes to a pane's pid; the first two are checked against the pane's tty.
- **Git branch:** from the transcript's newest entry, else `.git/HEAD` (worktrees followed). No `git` subprocess.

## Platform support

- **Linux / WSL:** full support via `/proc`.
- **macOS:** process start time, parent pid, tty and environment through `sysctl` (`kern.proc.pid`, `kern.procargs2`), no cgo. With `process_scan = true`, sessions found only by scanning show no cwd (not available without cgo).
- **Windows:** session files, transcripts, liveness (process creation time) and summaries work; tmux view and jumping are hidden. Native-Windows and WSL sessions don't see each other.

## Performance

Measured on WSL2 with 12 live sessions: `tam list` 40–60 ms wall and ~12 MB RSS; the TUI idles at about 0.6% of one core (0.8% while a working session's spinner is on screen) with ~12 MB RSS. A test with 50 synthetic sessions (three with 300 MB sparse transcripts) builds the first snapshot in about 1 ms and reads an appended line in about 20 µs regardless of file size. To get there, tam caps `GOMAXPROCS` at 2 unless you set it (scheduler idle spinning on a 22-core machine dominated otherwise), renders at 15 fps, and avoids the Bubbles text input (its clipboard dependency spent ~120 ms probing `PATH` at startup on WSL). `TAM_CPUPROFILE=<file>` writes a CPU profile.

## Deviations from spec

- **`pidDomain` host id:** on this machine the id in `pidDomain` (`linux:<id>:pid:[<ns>]`) is `/etc/machine-id`, not the boot id. tam accepts either as this host's id and compares the pid namespace with its own.
- **Compaction summaries:** user entries marked `isCompactSummary` / `isVisibleInTranscriptOnly` ("This session is being continued from…") aren't counted as real user prompts. Self-closing injected tags (`<some-tag/>`) are stripped along with tagged blocks.
- **Filter input:** the Bubbles `textinput` component is replaced by a small built-in line editor (see Performance). Bubbles is still used for key bindings.
- **`go.mod`:** `go 1.26.0` with no separate `toolchain` line; `go mod tidy` removes a toolchain line that equals the `go` line.
- **Git branch:** `.git/HEAD` is looked up in the cwd and its parent directories (a session started in a subdirectory still gets its branch).
- **Fallback summary:** when no user prompt is in the transcript tail, the first prompt is shown.
- **Windows liveness:** the command line isn't read on Windows, so liveness there relies on the start-time window alone.
- **`tam jump n`:** a numeric argument shorter than 6 digits is a list index; anything else is a session-id prefix.
- **Viewer mode (`SPEC-viewer.md`):** the shared-session message suggests attaching the other terminal to a different session (the spec's wording was misleading when tam already runs in its own session); `n` in the picker also clears a pin so the new terminal is used; `Enter` while a cross-server move is being verified doesn't launch a terminal.

## Known gaps

- macOS and Windows builds compile (`make cross`) but haven't been run on those systems.
- Viewer mode was tested against isolated tmux servers with real clients (switch, grouped sessions, cross-server handover, launch and adoption through a tmux-based launch command). It hasn't been run on a real desktop terminal, and the `wt.exe` launch example is untested.
- In-place jumps (`i`, `--popup`, `tam jump` without `--viewer`) were tested by command construction only, not by switching a live client.
- The CPU target (< 1% with 20 sessions) was measured with 12 sessions.
