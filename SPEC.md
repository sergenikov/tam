# tam — tmux agents manager: specification

## 1. Purpose

`tam` is a terminal UI that lists every Claude Code session running on the local machine, shows what each one is working on (a short title and a one-to-two sentence summary produced by Claude Haiku), and, for sessions running inside tmux, jumps to the exact tmux session, window and pane.

tmux sessions are owned by the user, not by `tam`. `tam` never creates, renames or kills tmux sessions or Claude processes; it only observes them and switches the user's view.

### Goals
- Discover all live Claude Code sessions for the current user within ~100 ms of startup.
- Show per session: title, summary, status (working / waiting for input / idle), project directory, git branch, tmux location, last activity.
- Jump to a session's tmux pane with one key, from inside or outside tmux.
- Show all tmux sessions/windows/panes on the machine, marking the ones running Claude.
- Low overhead: suitable to leave open all day.
- Linux and macOS are first-class; Windows builds and runs with tmux features disabled.

### Non-goals (v1)
- Sending input to, approving tools in, or killing Claude sessions.
- Creating/destroying tmux sessions or windows.
- Remote machines, containers, or other users' sessions ("all sessions on the system" means all of the current user's sessions).
- Seeing native-Windows Claude sessions from WSL or vice versa.

## 2. Technology

- **Language:** Go. Current releases of the required dependencies need a newer Go than 1.22 (x/sys latest → 1.26, bubbletea → 1.24). Set `go` and `toolchain` lines in `go.mod` to what the dependencies require and rely on `GOTOOLCHAIN=auto` (the default) to fetch it; the machine has Go 1.22.2. Document the requirement in the README.
- **TUI:** Bubble Tea + Bubbles + Lip Gloss (charmbracelet). Single static binary.
- **Summaries:** the `claude` CLI in print mode (`claude -p`) using the user's Claude Code login. No Anthropic SDK and no direct API calls.
- **File watching:** `fsnotify`, with a polling fallback.
- **Process info:** direct `/proc` reads on Linux; `golang.org/x/sys/unix` sysctl on macOS; `golang.org/x/sys/windows` on Windows. Avoid heavy dependencies (no gopsutil unless a platform gap forces it).
- **Config:** TOML at `os.UserConfigDir()/tam/config.toml`; cache at `os.UserCacheDir()/tam/`.

## 3. Data sources (observed on Claude Code 2.1.x)

These are undocumented internal files of Claude Code and can change between versions. All parsing lives in one package (`internal/claudefs`), decodes tolerantly (unknown fields ignored, missing fields optional), and never fails the whole refresh because of one bad file.

Claude config root: `$CLAUDE_CONFIG_DIR` if set, else `~/.claude`. Config may list extra roots.

### 3.1 Session process files — primary discovery
`<root>/sessions/<pid>.json`, one per Claude process (also stale ones from dead processes; `<pid>.<hash>.key` files sit alongside and are ignored). Observed fields:

| Field | Example | Use |
|---|---|---|
| `pid` | `912843` | process id |
| `sessionId` | UUID | transcript lookup, cache key |
| `cwd` | `/home/u/dev/proj` | project column, git branch |
| `startedAt` | ms epoch | age; liveness check where `procStart` is absent |
| `procStart` | `"29710173"` | Linux: equals field 22 (starttime, clock ticks) of `/proc/<pid>/stat`; guards against PID reuse |
| `kind` | `interactive` / `bg` | badge; `bg` sessions shown with a badge, hideable |
| `entrypoint` | `cli`, `sdk-cli`, `sdk-py` | badge/filter |
| `status` | `busy` / `idle` / `waiting` / `shell` / … | status column; unknown values → Unknown |
| `pidDomain` | `linux:<boot-id>:pid:[<ns>]` | when present and it doesn't match this host's boot id + pid namespace, skip the file (containers sharing `~/.claude`) |
| `formerNames`, `sessionSince` | | evidence that `sessionId` changes over a process's life (see below) |
| `waitingFor` | (present when waiting) | detail text |
| `name`, `nameSource` | `"Claude session monitor TUI"`, `auto` | fallback title |
| `tmux` | `"0:@3.%4"` | `session_name:@window_id.%pane_id` — present only on some sessions |
| `updatedAt`, `statusUpdatedAt` | ms epoch | last activity |
| `version` | `2.1.352` | detail |

Older Claude versions write only `pid, sessionId, cwd, startedAt`.

**Liveness:** a file is live iff the process exists, and
- Linux: `procStart` (when present) equals `/proc/<pid>/stat` field 22, compared as raw clock ticks. Never convert ticks to wall-clock (boot-time + ticks was off by days on WSL2). When `procStart` is absent: process cmdline identifies Claude Code and process start time (wall-clock, from `/proc/<pid>` stat ctime) is within the window below.
- macOS: process start time from `sysctl kern.proc.pid.<pid>` (`p_starttime`) within the window, and executable/args identify Claude Code.
- Windows: `OpenProcess` + `GetProcessTimes` creation time within the window.
- Window: process start ∈ [`startedAt − 60 s`, `startedAt + 2 s`]. Claude writes the file after it starts, so the gap is one-sided (observed 2.3 s) and grows under load.

Dead files are skipped (never deleted — they belong to Claude Code).

**Identity:** `sessionId` is not stable for a process — it changes on `/clear` and `/resume` (observed: a process started with `--resume A` reports sessionId `B`). The store keys sessions by `(root, pid, procStart-or-startedAt)`; `sessionId` is a mutable attribute. When it changes, re-resolve the transcript, re-point the watcher, and look up the summary cache under the new id.

### 3.2 Process-scan fallback (default off)
For Claude versions too old to write session files. Off by default (`process_scan = false`); every live session on the dev machine (oldest v2.1.185) has a session file. When on: every 10 s enumerate processes identified as Claude Code with no live session file, **excluding** helper subcommands (`daemon`, `bg-pty-host`, `bg-spare`, `mcp`), `-p`/`--print` runs, and tam's own children. Show them with cwd (Linux `/proc/<pid>/cwd`; macOS only if obtainable without cgo) and an "unknown transcript" badge; do not guess a transcript.

### 3.3 Transcripts
`<root>/projects/<encoded-cwd>/<sessionId>.jsonl`. Don't reimplement the directory encoding: find the file by globbing `<root>/projects/*/<sessionId>.jsonl` and cache the path. A new session has no transcript until its first prompt, so a miss is retried (on the next session-file change or every 5 s), not cached. Subagent transcripts live in `<sessionId>/subagents/`; they aren't summarized, but their meta files are read to list subagents (`SPEC-agents.md` §4.6).

JSONL entries have a `type`. Relevant ones: `user`, `assistant` (message content blocks: text, tool_use, tool_result), `ai-title` (`aiTitle`), `last-prompt`. Many others (`attachment`, `api-request*`, `file-history-snapshot`, `mode`, …) are ignored. A **real user prompt** is a `user` entry that is not `isMeta: true`, not `isSidechain: true`, and whose content is not only `tool_result` blocks (most `user` lines are tool results). `user`/`assistant` entries also carry `gitBranch` and `cwd`.

Files can be many MB and single lines exceed 100 KB. Never use `bufio.Scanner` with its default 64 KiB limit; use `bufio.Reader.ReadBytes('\n')` (or a scanner buffer ≥ 4 MiB, skipping longer lines). Never read a whole transcript on the hot path:
- First read: seek to `max(0, size − 512 KiB)`, discard the first partial line, parse forward.
- Afterwards: remember the byte offset and read only appended bytes on change. A trailing partial line is held until completed. If the file shrinks or its inode changes, reset.
- Keep in memory per session only a bounded ring of recent "activity items" (last ~40 real user prompts / assistant texts / tool calls), plus the first real user prompt (scan from the start of the file until found, at most 1 MiB, once per transcript).
- Watch the transcript's **project directory** with fsnotify (handles new and replaced files), filtering events to known transcript paths.

### 3.4 Git branch
Use the `gitBranch` of the newest transcript entry. If there's no transcript yet, read `<cwd>/.git/HEAD` directly (follow `gitdir:` files for worktrees). No `git` subprocess.

### 3.5 tmux
- Every tmux exec passes `-S <socket>` explicitly. Bare `tmux` inside tmux talks to the `$TMUX` server, not the default one.
- One `tmux -S <sock> list-panes -a -F '<fields>'` exec per server per refresh, fields: `session_name, session_id, session_attached, window_index, window_id, window_name, window_active, pane_index, pane_id, pane_pid, pane_tty, pane_current_command, pane_active`. Use a tab separator. Session list comes from the same call.
- Linked windows / grouped sessions make one pane appear several times: dedupe by `(socket, pane_id)`, preferring an attached session.
- **Servers/sockets:** the default socket `${TMUX_TMPDIR:-/tmp}/tmux-<uid>/default`, plus any sockets in config, plus the socket from each Claude process's `TMUX` env var (`TMUX=<socket>,<server-pid>,<idx>`). Read process env from `/proc/<pid>/environ` on Linux and `sysctl kern.procargs2` via `unix.SysctlRaw` on macOS (same-user processes, no cgo). Sockets that don't answer are dropped silently.
- If `tmux` isn't installed or no server runs, tmux features are hidden, not errors.

**Mapping a Claude session to a pane**, in order (pane ids `%N` are per server, so every match is (socket, pane_id)):
1. The process's env `TMUX` (socket) + `TMUX_PANE` (pane id).
2. The session file's `tmux` field (`session:@window.%pane`) — has no socket; accept only if the pane id is unique across known servers.
3. Walk the Claude process's parent chain (Linux `/proc/<pid>/stat` ppid; macOS sysctl `kp_eproc.e_ppid`) until a PID equals some `pane_pid`.
4. Otherwise: not in tmux.

Validate a hit from 1 or 2 by comparing `pane_tty` with the process's controlling tty (Linux `/proc/<pid>/stat` tty_nr vs the tty device's rdev; macOS `kp_eproc.e_tdev`). This rejects env inherited by a process later moved out of the pane and stale fields. If validation fails, fall through to the next step.

## 4. Architecture

```
cmd/tam/main.go            flags, subcommands, wiring
internal/claudefs/         session files, transcripts, activity extraction
internal/proc/             liveness, start time, ppid, environ (per-OS files: _linux.go, _darwin.go, _windows.go)
internal/tmux/             server discovery, pane table, jump commands
internal/git/              branch from .git/HEAD
internal/summarize/        Summarizer interface, claude -p runner, scheduler, disk cache
internal/state/            Session model, store, merge of all sources, change events
internal/ui/               Bubble Tea model, views, keymap, styles
internal/config/           config load + defaults
```

A single `state.Store` goroutine owns all session state; sources (file watcher, tmux poller, process scanner, summarizer) send messages to it; it emits immutable snapshots to the UI via a channel → `tea.Msg`. No locks shared with the UI.

### 4.1 Session model
```go
type Session struct {
    ID, PID, Root           // sessionId, pid, claude config root
    Kind, Entrypoint, Version string
    Cwd, Project, Branch    string   // Project = basename(cwd)
    Status                  Status   // Working, Waiting, Idle, Unknown
    WaitingFor              string
    StartedAt, LastActivity time.Time
    ClaudeName              string   // from session file / ai-title
    Title, Summary          string   // from Haiku
    SummaryAt               time.Time
    SummaryState            string   // pending, ok, error, disabled
    Tmux                    *TmuxLoc // nil when not in tmux
    TranscriptPath          string
}
type TmuxLoc struct{ Socket, SessionName, WindowID, PaneID string; WindowIndex, PaneIndex int; WindowName string }
```

### 4.2 Refresh strategy (performance)
- **Startup:** read session files + summary cache + run tmux list → first paint. Transcript tails load after first paint.
- **Session files:** fsnotify on `<root>/sessions/`; on event, re-read only the changed file. Poll fallback every 2 s if fsnotify fails (e.g. some network/WSL mounts).
- **Transcripts:** fsnotify on each live session's transcript file; debounce 250 ms; incremental read.
- **tmux:** poll every 2 s (one exec per server); slow to 10 s while the terminal reports focus-out (Bubble Tea focus reporting), where supported. Also refresh immediately before a jump.
- **Liveness:** re-check all live PIDs every 2 s (cheap stat reads).
- Targets with 20 live sessions: first paint ≤ 100 ms; idle CPU < 1 %; RSS < 50 MB; no work proportional to total transcript size.

## 5. Summarization (Claude Haiku)

### 5.1 Interface
```go
type Summarizer interface {
    Summarize(ctx context.Context, in Input) (Result, error)
}
type Result struct { Title, Summary string }
```
Status always comes from the session file (`status`, `waitingFor`), never from the model.

### 5.2 Backend — `claude -p` (`summarizer.enabled = true|false`)
- **claude -p:** uses the user's Claude Code login; no API key, no Anthropic SDK. Run, as an argv list with no shell:
  `claude -p --model haiku --output-format json --json-schema <schema> --no-session-persistence --tools "" --disable-slash-commands --system-prompt <summarizer prompt> --strict-mcp-config --mcp-config '{"mcpServers":{}}'`
  with the user content on stdin, from a dedicated working directory `os.UserCacheDir()/tam/summarizer-cwd`. Also pass `--setting-sources` limited so the user's CLAUDE.md/hooks/plugins don't load, if Claude Code allows that without breaking login (verify). Do **not** use `--bare` (it skips OAuth/keychain, which breaks login-only users). Verify each flag against `claude --help` and do one manual run to confirm the `haiku` alias and the output JSON field names; adapt and record what you found in the README. Model alias `haiku` (configurable). Concurrency 1; 60 s timeout per call (kill the process group on timeout). Sessions whose `cwd` is the summarizer dir, and PIDs tam spawned, are excluded from discovery.
- Non-zero exit, timeout or unparseable output → error with backoff (5.4). A result that is a refusal or empty → "no summary", fallback title, no retry until the input hash changes.
- If `claude` is not on PATH, or summaries are disabled: titles fall back to `ClaudeName`, then project name; summary shows the last user prompt, truncated.

### 5.3 Input construction
Bounded to ~6k input tokens (approximate by characters, ~24k chars):
- Project name, branch, session status.
- First user prompt (truncated to 1,000 chars).
- Recent activity, newest last: user prompts (≤ 800 chars each), assistant text (≤ 400 chars each), tool calls as `ToolName: <short arg>` (file path, or command truncated to 120 chars). **Tool results are excluded.** System reminders/hook output embedded in user messages are stripped (`<system-reminder>…</system-reminder>` and similar tagged blocks).
- Prompt asks for: a title of at most 6 words describing the task (not the project); a summary of at most 200 chars of what it is doing right now.

### 5.4 Scheduling
A session is queued for summary when its input hash differs from the last summarized one **and** any of:
- `quiet ≥ 20 s && (newItems ≥ 3 || sinceLast ≥ 90 s)` — activity settled;
- `sinceLast ≥ 120 s` — max-wait, so a session emitting tool calls every few seconds still gets refreshed;
- its status just changed to `waiting` or `idle`;
- it has no summary yet (first summary after 5 s quiet).

Further rules:
- Unchanged input (hash of the constructed input) is never re-sent.
- Concurrency limit 1 (configurable); FIFO, with sessions visible on screen and `waiting` ones prioritized.
- Manual: `r` re-summarizes the selected session now.
- Errors: exponential backoff per session (30 s → 10 min); show `⚠` with the error in the detail pane; never block the UI.
- **Disk cache:** `summaries.json` keyed by `sessionId`, storing title, summary, input hash, timestamp. Loaded at startup so restarts cost nothing. Written with mode 0600 via temp file + atomic rename, merging with the on-disk copy (a `--popup` instance and a main instance may run at once). Entries for sessions not seen in 7 days are pruned.
- Data note in README: transcript excerpts are sent to Anthropic through Claude Code; `summarizer.enabled = false` disables it.

## 6. User interface

### 6.1 Sessions view (default)
Row layout, default order and the switch marker were changed by `SPEC-list-layout.md`, which takes precedence over this section. One row per session (two lines when the terminal is ≥ 100 columns wide: title row + dim summary row; otherwise summary is truncated into a column):

```
 ● Refactor auth middleware          api-gateway  feat/auth   main:2.1   3m
   Rewriting token validation to use the new JWKS cache; running tests.
 ◐ Waiting: approve Bash             infra        main        ops:0.0    12s
 ○ Fix flaky upload test             mv-ui        fix/upload  —          1h
```
- Status glyph: working (animated spinner, only while visible), waiting (highlighted, attention colour), idle (dim). Badges: `bg`, `sdk`, `no-summary`, `⚠`.
- Columns: status, title, project, branch, tmux location (`session:window.pane`, `—` if none), last activity (relative).
- Default sort (superseded by `SPEC-list-layout.md` §4: oldest session first): waiting, then working, then idle; within each, most recent activity first. `s` cycles sort: started / status / activity / project / tmux.
- `o` toggles grouping by tmux session.
- All externally sourced strings (session names, cwd, tmux names, transcript text, model output) are stripped of control characters and escape sequences before rendering.

### 6.2 Detail pane
`d` or `tab` toggles; right side if width ≥ 140, else bottom. Shows full title, summary, state, ClaudeName, cwd, branch, pid, session id, version, kind/entrypoint, started, last activity, tmux location and window name, last user prompt, last 5 tool calls, summarizer state/error.

### 6.3 tmux view
`t` toggles. Tree: tmux server (if more than one) → session (attached marker) → window (index, name, active) → pane (index, current command, active). Panes running a known Claude session show its status glyph and title. `Enter` jumps to any pane.

### 6.4 Keys
`j/k`, arrows: move · `g g`/`G`: top/bottom · `Enter`: jump · `/`: filter (fuzzy over title, summary, project, branch, tmux location; `esc` clears) · `s`: sort · `o`: group · `t`: tmux view · `d`/`tab`: details · `r`: re-summarize · `b`: toggle bg sessions · `?`: help · `q`/`ctrl+c`: quit. Mouse: click selects, double-click jumps, wheel scrolls.

### 6.5 Jump behaviour
Viewer mode (Enter drives another tmux client and tam stays on screen) is specified in `SPEC-viewer.md`; the rules below are the in-place jump, which `i`, `--popup` and `tam jump` still use.
Refresh the pane table first; if the pane is gone, show a message and refresh.
All commands are exec'd as argv lists (no shell); tmux's `;` separator is its own argv element. Targets use ids (`$N`, `@N`, `%N`), not names.
- **tam inside tmux, same server** (target socket equals tam's own `$TMUX` socket): `tmux -S <sock> switch-client -t <pane_id>` — with a pane target, switch-client changes session, window and pane (tmux 3.4 man page). If the target window is zoomed on another pane, `select-pane` would unzoom it; don't add one. tam keeps running in its own pane unless `--popup`.
- **tam outside tmux:** suspend the TUI (`tea.ExecProcess`) and run `tmux -S <sock> attach-session -t <session_id> ; select-window -t <window_id> ; select-pane -t <pane_id>`. When the user detaches, tam resumes.
- **tam inside tmux, target on a different server:** `tmux detach-client -E "tmux -S <other> attach-session -t <session_id> ; select-window -t <window_id> ; select-pane -t <pane_id>"` (quote each argument for tmux's parser) — replaces the current client with one on the other server, without nesting. Confirm with a one-line prompt first, since it detaches the user from their current session.
- **`--popup` mode:** intended for a tmux binding such as `bind C-a display-popup -E -w 90% -h 80% tam --popup`. After a successful jump tam exits so the popup closes. Documented in README.
- **Not in tmux:** Enter opens the detail pane and shows "not running in tmux".

## 7. CLI

```
tam                      start the TUI
tam --popup              TUI that exits after a jump
tam list [--json]        print sessions (non-interactive; uses cached summaries, no API calls unless --summarize)
tam jump <id|prefix|n>   jump to a session by session-id prefix or list index
tam version
```
Flags: `--config <path>`, `--no-summarize`, `--claude-dir <path>` (repeatable), `--debug-log <path>`.

## 8. Configuration (defaults shown)

```toml
claude_dirs = []                 # extra roots; $CLAUDE_CONFIG_DIR or ~/.claude always included
show_bg = true
process_scan = false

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
summary_lines = 3                # wrapped summary lines under each title; 0 = one-line rows (SPEC-list-layout.md)
```

## 9. Platform notes
- **Linux / WSL:** full support via `/proc`.
- **macOS:** process start time and ppid via `sysctl` (`kern.proc.pid`) using `x/sys/unix`, no cgo. Process cwd for the scan fallback only if obtainable without cgo; otherwise the fallback shows sessions without cwd. tmux socket discovery from config + default.
- **Windows:** session files and transcripts work (`%USERPROFILE%\.claude`); liveness via Windows APIs; tmux view and jump disabled (hidden). Build must succeed with `GOOS=windows`.
- Cross-compile check in CI/Makefile: linux/darwin/windows × amd64/arm64, `CGO_ENABLED=0`.

## 10. Errors and logging
- No panics on malformed input; per-file errors are logged and skipped.
- `--debug-log` writes structured logs (`log/slog`) to a file; nothing is written to the terminal while the TUI runs.
- API key or transcript text never appears in logs.

## 11. Testing
- Unit tests with **synthetic** fixtures (never copy real transcripts or session files into the repo): session file variants (full, minimal old-version, malformed, dead pid), transcript tails (partial first line, sidechain entries, huge tool results, system-reminder stripping, file truncation/rotation), `.git/HEAD` variants (branch, detached, worktree `gitdir:`).
- Liveness: test PID-reuse rejection with a fake `procStart`.
- tmux: integration tests against an isolated server (`tmux -L tam-test-<random>`), creating sessions/windows/panes, verifying the pane table, the ppid-walk mapping (spawn a child process inside a pane), and the jump command construction. Skipped when tmux is absent.
- Summarizer: fake implementation for scheduler tests (debounce, min interval, hash dedupe, concurrency, backoff); input-construction golden tests; the claude -p runner tested against a fake `claude` script (argv, stdin, timeout kill, bad JSON). No real `claude` calls in tests.
- UI: Bubble Tea model tests for key handling, sort, filter, layout at 80/120/160 columns.
- Performance check: a benchmark with 50 synthetic sessions (transcripts small, plus 3 large ones built as sparse files padded with valid lines near the end) asserting first snapshot < 100 ms and incremental update cost independent of transcript size.

## 12. Deliverables
- Go module `github.com/<owner>/tmux-agents-manager` (owner placeholder; module path editable), binary `tam`.
- `README.md`: install, usage, keys, tmux popup binding, summarizer setup and data note, platform support.
- `Makefile`: `build`, `test`, `lint` (`go vet` + `gofmt -l` must be empty), `cross`.
- All tests pass; `go vet` clean; cross-compiles for all six targets.

## 13. Acceptance criteria
1. With several Claude sessions running (some in tmux, some not), `tam list` lists exactly the live ones and completes in < 100 ms wall time with a warm summary cache; dead session files are not shown.
2. A session whose session file lacks a `tmux` field but runs in a tmux pane is mapped to that pane via the parent-process walk.
3. `Enter` on a tmux-hosted session switches to its session, window and pane from (a) another tmux pane on the same server and (b) a plain terminal outside tmux, returning to `tam` on detach.
4. Each session gets a Haiku title and summary within ~30 s of activity settling; restarting `tam` shows cached summaries with no new API calls.
5. With summaries disabled, or no `claude` binary on PATH, `tam` remains fully usable with fallback titles.
6. The tmux view shows all tmux sessions, including ones with no Claude panes.
7. Idle CPU stays under 1 % with 20 sessions; memory under 50 MB.
8. `GOOS=darwin` and `GOOS=windows` builds succeed.
