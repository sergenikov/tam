# tam — progress, design decisions, known issues

Status as of 2026-12-19. Published at https://github.com/sergenikov/tam (module `github.com/sergenikov/tam`). Viewer mode is implemented and verified on isolated tmux servers; desktop testing is pending.

## Restoring the Claude Code session that built this
Session id `5c5a08f6-d2e0-4e6d-97d2-b2bcef60bc9b`, started in this directory. The tmux server doesn't survive a reboot, so start a new tmux session first if you want tam's jump to work on it:

```sh
tmux new -s main
cd ~/dev/github.com/tmux-agents-manager
claude --resume 5c5a08f6-d2e0-4e6d-97d2-b2bcef60bc9b
# or: claude --continue   (resumes the most recent session in this directory)
```
The transcript is at `~/.claude/projects/-home-sergey-dev-github-com-tmux-agents-manager/5c5a08f6-d2e0-4e6d-97d2-b2bcef60bc9b.jsonl`. If resuming fails, start a new session here and ask it to read `PROGRESS.md` and `SPEC.md`.

## What tam is
A terminal UI (Go, Bubble Tea) that lists every live Claude Code session of the current user, shows a Haiku-generated title and summary for each, and jumps to the tmux session/window/pane a session runs in. In viewer mode, `Enter` switches a second terminal (the viewer) instead of tam's own, so tam stays on screen. Full spec: `SPEC.md`, viewer mode: `SPEC-viewer.md`. Usage and deviations from spec: `README.md`.

## How we got here
1. Spec written (`SPEC.md`) after inspecting this machine's Claude Code files and tmux.
2. Fable reviewed the spec; all findings were folded in (summary below).
3. User decision: **drop the Anthropic SDK, summarize only via `claude -p`** (the machine has no API key and no `ant` CLI). Spec updated accordingly.
4. Opus implemented the spec; results verified independently afterwards (tests, lint, live `tam list`).
5. User request: keep the session list visible and open the selected session in another terminal, making it the active tmux session/window/pane. Opus wrote `SPEC-viewer.md`, Fable reviewed it (`SPEC-viewer-review.md`: 4 blockers, 8 should-fix, nits).
6. Opus folded the review into `SPEC-viewer.md` (disposition at its end) and implemented it. `Enter` is the trigger; follow mode (viewer follows the cursor) exists but is off by default, as the user was told.
7. User requests about the list: wrap summaries for small windows, stop rows moving, mark sessions you can switch into. `SPEC-list-layout.md` written, reviewed (`SPEC-list-layout-review.md`: 1 blocker, 8 should-fix), user decisions taken (waiting sessions stay in place; marker = "Enter will switch to it"; `tam list`/`jump` use the list order; 3 summary lines), then implemented. The spec's §12 lists what changed from the draft.
8. Follow-up from using it (`SPEC-list-layout.md` §13): switchable sessions sort first; rows are folder, branch, short description with a blank line between them, and the summary moved to the detail pane only; follow mode removed so only `Enter` (or `i`, double-click) switches.
9. User requests: show agents hierarchically and show what each session is running. Opus wrote `SPEC-agents.md`, Fable reviewed it (`SPEC-agents-review.md`: 1 blocker, 10 should-fix), the user decided the open questions (subagents always shown as child rows, finished ones linger a minute; command labels only by default, arguments opt-in via `commands = "args"`; helper processes counted, not shown; spares hidden with no key; no commands on Windows), and Opus implemented it with the review's fixes. `SPEC-agents.md` §12–13 record the decisions and the review disposition.

## Key design decisions
- **Discovery:** `~/.claude/sessions/<pid>.json` (written by Claude Code per process). Live iff the process exists and `procStart` equals field 22 of `/proc/<pid>/stat` (raw clock ticks, never converted to wall-clock). Otherwise start time must fall within [startedAt − 60 s, startedAt + 2 s]. Dead files are skipped, never deleted.
- **Identity:** sessions keyed by (config root, pid, start time). `sessionId` changes on `/clear` and `/resume`, so it's treated as mutable.
- **Transcripts:** `~/.claude/projects/*/<sessionId>.jsonl`, read as a 512 KiB tail and then incrementally by byte offset. Lines can exceed 100 KB, so `bufio.Scanner` isn't used. Tool results are excluded from summaries.
- **tmux pane mapping:** in order: the process's `TMUX` + `TMUX_PANE` env vars, then the session file's `tmux` field, then a walk up the parent processes to a `pane_pid`. Matches are validated against `pane_tty`. Every tmux command passes `-S <socket>`.
- **Jump:**
  - Inside tmux on the same server: `switch-client -t %pane`.
  - Outside tmux: suspend the TUI and `attach-session ; select-window ; select-pane`.
  - On a different server: `detach-client -E` after a confirmation prompt.
  - `--popup` exits after the jump.
- **Summaries:** `claude -p --model haiku --output-format json --json-schema … --no-session-persistence --tools "" --disable-slash-commands --setting-sources "" --system-prompt … --strict-mcp-config --mcp-config …`, run from a dedicated cwd that's excluded from discovery.
  - One call at a time, 60 s timeout.
  - Triggers: activity settled; a forced refresh every 120 s for busy sessions; a switch to waiting/idle.
  - Results cached in `summaries.json` (mode 0600, atomic rename), so restarts cost nothing.
  - Status always comes from the session file, never from the model.
- **Process-scan fallback** (for Claude versions without session files) is off by default. Helper subcommands are excluded.
- **Viewer mode** (`SPEC-viewer.md`):
  - The viewer is another attached tmux client, chosen as: pinned (`--viewer <tty>` or `v`), else last used, else newest. Clients come from the same poll as panes (`list-panes -a \; list-clients` in one exec).
  - tam's own clients (every client whose current window is tam's) are never candidates, and targets in tam's own session are refused, including launches: a session has one current window, so switching it would move tam's terminal too. Hence tam must run outside the work session (README leads with `tmux new -A -s tam tam`).
  - Targets are qualified (`$S:@W.%P`) so a window linked into several sessions (grouped sessions) never lands in tam's session.
  - Same server: `switch-client -c <tty> -t <target>`. Other server: `detach-client -t <tty> -E "env -u TMUX <tmux> -S <sock> attach-session -t <target>"`, then a 2 s check that the client arrived.
  - No viewer: `on_no_viewer` = `launch` (configured argv template, started detached, new client adopted), else in place. A stale pin never launches.
  - Follow mode was removed (step 8): moving the cursor never switches.
- **List layout** (`SPEC-list-layout.md`):
  - Switchable sessions first, then oldest session first (`StartedAt`); `tam list` and `tam jump <n>` use "in tmux first" then the same order; `s` still reaches status order (switchable first there too).
  - Every session row is one line (glyph, marker, folder, branch, title, location, age) plus a blank line; the summary is only in the detail pane. Columns drop (location, branch, folder) below 75/62/45 columns.
  - `💻` (or `>_`; `TAM_GLYPHS`) marks sessions `Enter` would switch to, computed with the same `tmux.Decide` logic Enter uses.
  - The store keeps a known session when its file briefly fails to parse.
- **Agents** (`SPEC-agents.md`):
  - A parked conversation (interactive `parkedJobId` = bg `jobId`, same root) is one row: identity, place and pane from the interactive half, status, transcript and summary from the bg half. Pairing is a pure `state.Fold` with stateless 5 s graces, so parking moves no row whichever file is written first. Spares are hidden; bg sessions are never located in a pane.
  - Subagents come from `subagents/agent-<id>.meta.json` (watched with fsnotify) and are always shown as child rows; running/quiet/done from `finished` and mtimes; done ones stay a minute.
  - Commands: every 2 s, one process-table read; each Bash-tool wrapper child of a session is one command, labelled by its first real process; subshell forks skipped; detached processes followed by session id. Labels only unless `commands = "args"` (redacted). argv is never logged.
- **Go version:** dependencies need Go 1.26 (`go.mod` says `go 1.26.0`). The installed 1.22 fetches it automatically through `GOTOOLCHAIN=auto`.

## Package layout
- `cmd/tam`: flags and subcommands (TUI, `--popup`, `list [--json] [--summarize]`, `jump`, `version`).
- `internal/claudefs`: session-file parsing, incremental transcript tails.
- `internal/proc`: liveness, start time, ppid, tty, environ. Per-OS files for linux, darwin, windows, plus a fallback.
- `internal/tmux`: pane and client tables, server discovery, process-to-pane mapping, jump commands; `viewer.go` (own clients/sessions, candidates, viewer choice, target resolution, `Decide`, launch templates), `launch*.go` (detached start).
- `internal/git`: branch from `.git/HEAD`, searching parent directories.
- `internal/summarize`: input building, `claude -p` runner, scheduler, worker pool, cache.
- `internal/state`: a single store goroutine that merges the sources and sends snapshots to the UI.
- `internal/ui`: Bubble Tea model and views; `viewer.go` holds viewer state, picker, launch/adoption and handover checks.
- `internal/config`: TOML config (`[summarizer] enabled, claude_binary, model, max_concurrency, timeout`; `[viewer] mode, on_no_viewer, launch, launch_timeout, include_control_clients`).
- `internal/textutil`: strips control and escape characters from external text.

## Verified results (2026-12-18)
- `make test`: all 10 packages pass. `make lint`: `go vet` clean, `gofmt -l` empty; darwin and windows vet also clean.
- `make cross`: six binaries in `bin/` (linux, darwin and windows, each amd64 and arm64).
- `tam list` on this machine: 12 live sessions (11 interactive plus 1 bg) out of 58 session files. The session in pane `%4` maps to `0:2.0`.
  - Warm wall time is 40–60 ms (49 ms measured independently), at about 12 MB RSS.
- Idle TUI CPU is about 0.6% of one core (0.8% with a spinner showing). It was 2.4% before three changes: `GOMAXPROCS` capped at 2, rendering at 15 fps, and a cheaper liveness check.
- Performance test: 50 synthetic sessions, three of them 300 MB sparse transcripts.
  - First snapshot takes about 1 ms and the initial tails about 27 ms.
  - Reading one appended line takes about 20 µs, regardless of file size.
- `claude -p` findings (Claude Code 2.1.352):
  - Every flag above exists.
  - `--tools` and `--mcp-config` take multiple values, so each must be followed by another flag.
  - `--setting-sources ""` keeps the login working.
  - `haiku` resolves to `claude-haiku-5-5`; each call takes about 4–5 s.
  - Output is one JSON object with `structured_output`, which tam reads and falls back to parsing `result`.
- Haiku usage during the build: about 24 calls. About 12 of them came from a now-fixed bug where `list` and the TUI built different inputs, so restarts re-summarized everything.

## Viewer mode: verified results (2026-12-18)
- `make test` (10 packages), `make lint` (`go vet`, `gofmt`), darwin and windows `go vet`, `make cross`: all clean.
- Unit tests: client/link parsing, own-client and own-session detection, candidates, viewer choice (pin, last, newest, ties), target resolution with grouped sessions, exact switch/handover argv, launch template expansion and quoting (single pass, unsafe values refused), config validation, flag merging.
- UI model tests (fake exec/start/lister): Enter → viewer, `i`/popup/no-pane/`off` → in place, own-session refusal even with launch configured, stale pin never launches, retry once on `can't find client`, all `on_no_viewer` modes, shared-session message, launch → adopt → switch to the latest target, launch timeout and start error, handover verified and timed out, no launch while a handover is pending, follow debounce and back-and-forth within one poll, picker keys and flash.
- Integration test (`TestIntegrationViewer`, isolated `-L tam-test-*` servers, real clients in outer panes): switch to an inactive pane in an inactive window of another session; a second terminal on tam's session excluded and its targets refused; grouped session target lands in the viewer's group, not tam's; zoomed window unzoomed; cross-server handover keeps the tty; vanished client gives `can't find client`; launch-and-adopt through `tmux new-window`. Each switch asserts tam's own client didn't move. Passed 3 runs in a row, no leftover servers.
- End-to-end with the real binary on isolated servers under the scratchpad (`TMUX_TMPDIR`, `CLAUDE_CONFIG_DIR` and XDG dirs redirected; fake session files for `sleep` panes; the default tmux server never touched):
  - tam in its own session, viewer attached to `0`: header picked the viewer within one poll; `Enter` switched session, window and pane (inactive split pane became active); tam's client never moved.
  - Cross-server: viewer handed over to the second server (same tty) and back.
  - Follow: quick `k` presses didn't move the viewer while scrolling and it settled on the final row; cross-server rows skipped.
  - Shared session: header `viewer: none (1 other client shares tam's session)`, `Enter` explained it; tam inside session `0`: `Enter` on a `0` session refused with the "run tam outside it" message, `[tam]` label in the tmux view.
  - tam in a plain terminal (no `TMUX`) drove the newest client; picker listed both clients.
  - Launch template pointed at the outer server: `launching…`, new terminal adopted as viewer; with a 1.5 s delayed launcher, a second `Enter` opened no second terminal and the adopted viewer then moved to the latest target. A launcher failure showed `launch: exit status 1`.
  - `tam jump --viewer auto|<tty>` switched and handed over; `run-shell`-like env without `--self` and `--popup --viewer` both exit 2 with a message.
- Not re-measured: idle CPU with client polling (the poll is still one exec per server; only parsing grew).

## List layout: verified results (2026-12-18)
- `make build test lint`: clean. New tests in `internal/ui/layout_test.go` (wrapping, column dropping, exact row widths at 1–200 columns, view sweep, marker semantics, row stability, cursor rules, scrolling, mouse), plus store, config and glyph-detection tests.
- `bin/tam list` on this machine: 6 sessions, oldest first by `started_at`.
- TUI rendered at 120, 60 and 40 columns (and 60×12 with `TAM_GLYPHS=text`) on an isolated `-L tamcheck` server with `--no-summarize`: columns drop as specified, summaries wrap and cut with `…`, `💻` on the three sessions in tmux. Enter wasn't pressed (the viewer candidates there were real clients on the default server).
- The width sweep found a pre-existing panic (detail pane at the bottom of a terminal under ~5 rows); fixed.

## Agents: verified results (2026-12-19)
- `make build test lint`: clean; `go vet` for darwin and windows clean; freebsd builds. New tests in `internal/claudefs/subagents_test.go`, `internal/proc/commands_test.go`, `commands_linux_test.go` (real wrapper processes of both forms with a pipeline and a subshell), `internal/state/fold_test.go`, `store_agents_test.go`, `internal/ui/agents_test.go`, and in `cmd/tam` and `internal/config`.
- `bin/tam list` on this machine: 2 rows for the 2 parked conversations (was 6 with spares and bg halves), each with the bg half's live status and the interactive half's pane (`2:1.0`, `2:2.0`), no spares, this conversation's running Bash command (`$ tam list`) and its running subagent as a `└` line; `--json` has `bg`, `commands`, `subagents`.
- TUI on a throwaway `-L tamagents` server at 120 and 60 columns: child row, `$ sleep` / `$ go test` badges (the latter from `( go test … & )`, i.e. a detached command), agent and session detail with `bg job`; nothing was pressed that switches a client.
- Process-table scan: 0.35 ms for 73 processes. Idle TUI: 0.40% of one core over 30 s (5 Claude processes, rows filtered so no spinner).

## Deviations from spec (details in README)
- **pidDomain:** contains `/etc/machine-id`, not the boot id. Both are accepted and the pid namespace is compared.
- **Real prompts:** user entries flagged `isCompactSummary` / `isVisibleInTranscriptOnly` don't count as real prompts. Self-closing injected tags are stripped.
- **Filter box:** custom-built, because the Bubbles `textinput` clipboard dependency spent 120 ms probing PATH on WSL.
- **go.mod:** has no `toolchain` line, because `go mod tidy` removes one that equals the `go` line.
- **Git branch:** `.git/HEAD` is also searched in parent directories.
- **Fallback summary:** uses the first prompt when the transcript tail has no user prompt.
- **Windows liveness:** uses the start-time window only.
- **`tam jump n`:** a number under 6 digits is a list index; anything else is a session-id prefix.
- Added an opt-in `TAM_CPUPROFILE=<file>` environment variable that writes a CPU profile.
- **Viewer mode** (against `SPEC-viewer.md`): the shared-session message reads "attach it to a different session (tam itself belongs in its own: …)" because the first wording was wrong when tam already runs in its own session; `n` in the picker also clears a pin so the launched terminal is used; `Enter` while a handover is being verified doesn't launch (spec didn't cover it).

## Known issues / untested
- **Agents manual tests 3–12** (`SPEC-agents.md` §10.2) are open, notably: parking and closing a pane live (rows and cursor), `claude stop` on a parked job (what `[parked]` should show), `commands = "args"` with fake secrets, the Bash sandbox, an MCP server, macOS, and idle CPU with 12 sessions.
- **Viewer mode on the real desktop is untested**: verified only on isolated servers with clients hosted in tmux panes. Manual test plan: `SPEC-viewer.md` §11.3.
- **`wt.exe` launch example is untested** (running it would open a window on the desktop). Passing `$0:@2.%4` through `wt.exe`/`wsl.exe` is the main unknown.
- **The `run-shell` binding with `--self '#{client_name}'`** is documented but untested.
- **tam can't tell which client is its own terminal** when several show its window; it counts them instead of naming one.
- **In-place jumping on a live client is untested** (`i`, `--popup`, `tam jump`). It was checked only through command-construction tests. Next step: press `i` on a tmux-hosted session, both from inside tmux and from a plain terminal.
- **Burst input:** keys arriving in one read (e.g. `tmux send-keys / b r a v o`) reach tam as one multi-rune key, so `/bravo` doesn't open the filter. Typing is unaffected; pre-existing.
- **macOS and Windows** compile and vet but have never been run.
- **Idle-CPU target** was set for 20 sessions; it was measured with 12.
- **Mouse double-click** was not tried interactively.
- **List layout on the real desktop is untested:** emoji width in Windows Terminal, reverse video across `💻`, and the marker when tam runs inside the work session (`SPEC-list-layout.md` §9.2).
- **Branch shows `HEAD`** for repos with no commits (including this one), because tam prefers the transcript's `gitBranch`, which Claude records as `HEAD` there. A fix would fall back to `.git/HEAD` when the transcript says `HEAD`.

## Tech debt
- **Undocumented formats:** tam depends on Claude Code's internal session and transcript files, which can change between releases. All parsing is isolated in `internal/claudefs`. Re-verify after Claude Code upgrades.
- **`claude -p` flags and output shape** were verified on 2.1.352 only. A flag change will make summaries fail; they back off and fall back to Claude's own session names.
- **`GOMAXPROCS=2` and 15 fps** are tuning choices made for CPU on a 22-core machine. Revisit them if the UI feels sluggish.
- **The custom filter editor** replaces Bubbles `textinput` and is extra code to maintain.
- **No CI yet.** The Makefile targets (`build`, `test`, `lint`, `cross`) are ready for it.

## Next steps
1. Try viewer mode on the desktop: `make build`; WT tab A `tmux attach -t 0`; tab B `tmux new -A -s tam bin/tam`; `Enter` on sessions. Then the rest of `SPEC-viewer.md` §11.3 (launch with `wt.exe` is test 8).
2. Optional tmux binding, also in the README: `bind C-a display-popup -E -w 90% -h 80% tam --popup`.
