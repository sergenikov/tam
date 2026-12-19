# tam agents: one row per conversation, subagents, running commands

Changes the sessions view and the store. Everything in `SPEC.md`, `SPEC-viewer.md` and `SPEC-list-layout.md` (§13 is the current list layout) still holds unless this document says otherwise.

**Status: implemented (2026-12-19).** The draft was reviewed in `SPEC-agents-review.md` (1 blocker, 10 should-fix, nits). This version folds in the review and the user's decisions (§12); §13 says how each review item was handled. Manual tests 5–12 (§10.2) are still open.

## 1. Purpose

Two user requests:
1. **Show agents hierarchically.** A conversation moved to the background ("parked") showed up twice, with the live status on the `[bg]` row. Pre-started spare processes showed up as rows. Subagents (the Agent tool) weren't visible at all.
2. **Show what each session is running:** the commands its Bash tool started (`go test ./...`, `npm run dev`), found from the process tree.

## 2. Observations (Claude Code 2.1.353, Linux/WSL2, 2026-12-18/19)

None of these formats are documented. They come from `~/.claude/sessions/*.json`, `/proc` and `~/.claude/projects` on this machine. All parsing stays in `internal/claudefs` and `internal/proc`, and everything degrades to the old behaviour when a field is missing.

| # | Observation | Evidence |
|---|---|---|
| O1 | Session files carry `kind: "interactive"` or `"bg"`. An interactive session can carry `parkedJobId`; a bg session carries `jobId` (8 hex digits). The two are equal for a parked pair. **Correction (review S5):** `jobId` equals the first 8 characters of the bg session's `sessionId` only until that id changes; four of seven bg files on disk differ. Pairing uses the fields only. | 1544534 (interactive, `2:@3.%3`) `parkedJobId: "448e95a9"` ↔ 3301305 (bg) `jobId: "448e95a9"`; 3456352 (`2:@4.%4`) ↔ 3301304, job `314e908a`; `241738.json` job `5212c28f`, session `5ab6e6d8…`. |
| O2 | Parking freezes the interactive session's file: its last status write stays, and the live status is on the bg file. The interactive file is written first (0.2–2.0 s before the bg file in all three pairs seen), but nothing guarantees the order. | 3456352 says `busy` while 3301304 says `waiting`. Gaps 0.95 s, 0.22 s, 2.03 s. |
| O3 | The bg process is a fork of the conversation (`--fork-session --resume …`) and runs the tools. | 3301305's argv; its children are the Bash wrappers. |
| O4 | The fork's transcript gets the new activity; the interactive's stops growing. | `448e95a9.jsonl` growing, `5448fe51.jsonl` not. |
| O5 | Spares: `kind: "bg"`, `spare: true`, `unwatched: true`, `name` equal to `jobId`. Nothing references them. | 3710810 (job `7e143627`). |
| O6 | A spare is claimed by rewriting its file (`spare` disappears; `jobId`, `sessionId`, `name`, `cwd` and `startedAt` change). The process title doesn't change. | 3301304: still titled `claude bg-spare`, `startedAt` rewritten to the claim time. |
| O7 | OS parentage isn't the conversation hierarchy: every bg session hangs under `claude bg-pty-host` → `claude daemon` → the interactive session that started the daemon → its pane's shell. bg processes have no `TMUX`/`TMUX_PANE`. | `ps --forest`; the dotfiles bg also hangs under 1544534. |
| O8 | Bash-tool commands run under a wrapper that is a direct child of the session process and leads its own session (`Ss`). **Two forms (review B1):** `bash -c 'source <root>/shell-snapshots/snapshot-bash-<id>.sh 2>/dev/null \|\| true && … eval '<cmd>' && pwd -P >\| /tmp/claude-<hex>-cwd'`, and, when the command text contains `pgrep` or `pkill`, `bash -c '\eval "\builtin unset -v __CLAUDE_CC_COMMAND_TEXT; ${__CLAUDE_CC_COMMAND_TEXT?}"'` with the command in the wrapper's environment. Subshells (`( … )`, `$( … )`, loops in pipelines) fork the wrapper without exec, so a wrapper child can have the wrapper's own argv. Every pipeline stage is a wrapper child. A process detached with `( cmd & )` is reparented away but keeps the wrapper's pid as its session id. | Review's probes from session 3301305; re-seen here: `$ go test` from `(go test … &)` stayed on the session after the subshell exited. |
| O9 | `claude agents --json` exists; not used (spawns a process, adds nothing). | |
| O10 | Subagents aren't processes. Each has `<root>/projects/<dir>/<sessionId>/subagents/agent-<id>.jsonl` and `agent-<id>.meta.json`. The directory also holds `model-calls/` and `agent-<id>.forked-skill.json` / `.forked-skill.marker.json`, which aren't agents. 3 metas have no jsonl. | 224 regular metas, 30 symlinks. |
| O11 | `meta.json` fields: `agentType`, `description`, `isBuiltIn`, `spawnDepth` (1–2), `requestShape` (`background`/`foreground`), `requestNonInteractive`, `finished` (always `true` when present), `model`, `pickedEffortModel`, `toolUseId`, `name` (named agents), `parentAgentId` (exactly the depth-2 ones), `revivedAt`, `isFork`, `launchedWithDefaults`, `modelNotNamed`, `launchedOnNamedModel`, `skillDenies`. | Survey. |
| O12 | An unfinished meta doesn't mean the agent is running (5 of 6 belonged to dead sessions). Agents can be quiet for long stretches: the largest gap between transcript entries was over 2 min in 66 of 214 agents, over 30 min in 9. | Review S6. |
| O13 | At finish, `meta.json` is rewritten about 0.07 s before the final jsonl line. | mtime comparison (213 agents). |
| O14 | A forked bg session's `subagents/` holds **symlinks** to the parent conversation's agent files. | `448e95a9…/subagents/agent-a6c2…` → `5448fe51…/subagents/…`. |
| O15 | Session status is independent of agents: a session can be `waiting` while its background subagent runs Bash commands. | Review S2. |
| O16 | 73 processes here; `proc.Table()` reads them in 0.35 ms (5.8 µs each). | `TestTableCost`, `BenchmarkTable`. |

Not observed (manual tests 5–7): whether a parked pane can switch to another job and whether `parkedJobId` follows; whether un-parking clears `parkedJobId`; what the interactive file does when its bg job is stopped; whether `claude attach` in a pane writes a session file; whether a daemon's bg sessions always write to the anchor's config root.

## 3. Behaviour before this change

`tam list` printed 6 rows for 2 conversations, 1 standalone bg and 2 spares; each parked conversation was two rows with the frozen status on the interactive one; all four bg rows mapped to pane `2:1.0` through the ppid walk (O7), so `Enter` and `tam jump` on the dotfiles bg row went to the tam conversation's pane; spares were rows titled with their job id; subagents were ignored; nothing looked at a session's child processes.

After: `tam list` on the same machine prints 2 rows (one per conversation, each with its live status and its own pane), no spares, the tam conversation's running command and its subagent as a child line.

## 4. Feature 1: conversations, spares, subagents

### 4.1 Classifying session files
`claudefs.SessionFile` has `JobID`, `ParkedJobID` (accepted only as 8 lowercase hex digits, else treated as absent; they're compared for pairing and printed in a copyable hint) and `Spare` (`spare == true`). Wrong types are absent. `state.Fold` (pure) turns per-process views into rows:

| Class | Rule | Row |
|---|---|---|
| spare | `kind == "bg"` and `Spare` | none |
| duplicate bg | another live non-spare bg file in the same root has the same `jobId` and a later `startedAt` (a respawn) | none |
| bg member | the latest live non-spare bg for a job that a live interactive session in the **same root** names as `parkedJobId` | folded into that session's row |
| anchor | the interactive session a member folds into: of several naming the job, the one in tmux, else the oldest | the folded row |
| standalone bg | any other non-spare bg | its own row, once `now − startedAt ≥ 5 s` |
| parked | interactive with `parkedJobId` and no live bg for it, once `now − updatedAt ≥ 5 s`, unless its file was written after the job was last seen live | its own row, `[parked]`, status idle |
| plain | everything else, including other interactive sessions naming a folded job | as before |

Both graces are stateless (review S5), so `tam list` applies them too. The 5 s cover the gap between the two file writes of a parking in either order (O2): a bg file seen before its `parkedJobId` never becomes a row, and an interactive file seen first isn't tagged `[parked]`. `periodic()` emits a snapshot when a grace passes (it compares a signature of rows, `[parked]` tags and agent states).

The store remembers when each parked job was last seen live (`memberSeen`, pruned when no session names the job). That's the only fold state, and only refines `[parked]`: an interactive file written after its job was last seen live carried on, so it isn't tagged.

### 4.2 The folded row
The row is anchored on the interactive half, so parking never moves it, and shows the live half's state:

| Field | From |
|---|---|
| `Key`, `ID`, `PID`, `Root`, `Kind`, `Entrypoint`, `StartedAt`, `Tmux`, `ParkedJobID` (so the marker, `Enter`, grouping, the tmux view) | anchor |
| `Status`, `StatusRaw`, `WaitingFor`, `Branch`, `Cwd`/`Project`, `TranscriptPath`, `LastPrompt`, `ToolCalls`, `Version` | bg member |
| `SummaryState`, `SummaryErr`, `SummaryKey` | bg member (the summarized half), so a waiting bg half shows `Waiting: …` and its `⚠` |
| `Title`, `Summary`, `SummaryAt` | bg member's summary; while it has none, the anchor's cached one |
| `ClaudeName` | bg member, else anchor |
| `LastActivity` | the latest of both halves and their running agents' transcript writes |
| `Bg` | the member: key, session id, job id, pid, started-at, transcript path |
| `Commands`, `HelperProcs`, `Subagents`, `SubagentsFinished` | union over both halves (agents by id) |

In JSON a folded object has the anchor's `id`, `pid` and `parked_job_id`, and the member's `transcript_path`; `bg` holds the member. The folded row has no `[bg]` badge, `b` doesn't hide it, and the header counts it once. The tmux view shows the live status on the anchor's pane.

### 4.3 When only one half is alive
- **Interactive ended, bg still running:** a standalone `[bg]` row with no pane, at its own `StartedAt`. The cursor follows it (§4.7). The detail pane says `attach: claude attach <jobId>`; tam doesn't run it.
- **bg ended, interactive still running:** after the grace, the interactive row with `[parked]`. **Decision:** its status shows as idle (the file's status froze at parking, O2; showing a working spinner for a job that isn't running would be wrong in every case seen). `StatusRaw` keeps the file's value, and the detail pane says `bg job 448e95a9 isn't running; the file's status (busy) is from before parking`. Manual test 6 checks this against Claude Code's real behaviour.
- **Both ended:** nothing.

### 4.4 bg sessions are never in a tmux pane
`locate` skips `kind == "bg"`, and bg sessions don't feed tmux sockets from their environment. They run in the daemon's pty (O7), and every ppid-walk mapping found for them was wrong. The detail pane says `tmux: none (bg sessions run in Claude's daemon)`. Interactive sessions are unchanged.

### 4.5 Spares
Always hidden, in the store, so the TUI, `tam list` and `tam jump <n>` agree. No config key (review S9, user decision). Spares are recognised by the file's `spare` field only.

### 4.6 Subagents
**Discovery.** For each live session half with a transcript, the directory `strings.TrimSuffix(transcriptPath, ".jsonl") + "/subagents"`:
- With fsnotify it's watched once it exists (one `stat` per half per poll until then) and re-read only after an event in it, debounced with the transcript events (250 ms). The watch is removed when the session ends. Without fsnotify it's re-read every 2 s.
- A read lists files named exactly `agent-<hex>.meta.json` (id 1–64 lowercase hex digits), reads at most 64 KiB of each, and `stat`s its jsonl. Metas without a jsonl, directories and other files are skipped.
- Symlinks (O14) are followed when both targets resolve to regular files inside the same root's `projects/`; otherwise skipped. Halves are merged by agent id.
- `description`, `name`/`agentType` and `model` go through `textutil.Sanitize` and are cut to 120/40/40 runes.

**State** (`state.AgentState`, pure, fake-clock tested), from `finished` and the two mtimes:

| State | Rule | Shown as |
|---|---|---|
| running | `finished` absent, or `finished` with the jsonl > 5 s newer than the meta (revived); jsonl written within 2 min | spinner |
| quiet | as running, jsonl last written 2–30 min ago | `○` (idle glyph) |
| done | `finished` and not revived; the later mtime under 1 min ago | `✓`, dimmed row |
| hidden | done over 1 min ago, or unfinished and quiet over 30 min (killed without `finished`) | not shown |

The parent half must be live (only live halves are read). One 30-min window serves both branches; it hides about 4% of agents mid-run (review S6). The revival branch rests on one observation. `StartedAt` is the meta's mtime when tam first saw the agent and doesn't change afterwards, so rows don't reorder at finish.

No tool-call tails and no summaries for subagents (review S9).

**Display (user decision: always shown).** Child rows sit under their session, ordered by start time then id; a depth-2 agent sits under its parent agent when that's shown (indent 7), else under the session (indent 5).
```
⠋ 💻 tam            main             Adding agent hierarchy and process display      $ go test [1 agent] ▸2:1.0         5s
     └ ⠋ general-purpose  Opus implements SPEC-agents.md                                                              5s

◐ 💻 dotfiles       tmux/claude-res… Resume each tmux pane's Claude session                            2:2.0          7m
```
- **Layout:** indent, `└ `, state glyph, type (≤ 16 cells), two spaces, description, age (since the agent's last transcript write). Exactly the list width; no marker, no columns.
- **Height:** a session followed by child rows is 1 line, each child 1 line, and the last child carries the session's blank line. `rowLines` encodes this; scrolling, paging and mouse hit-testing walk rows as before.
- **Tag and detail:** `[1 agent]`/`[N agents]` counts running and quiet agents. The detail pane lists every shown agent and `N finished in this conversation`.
- **Selection (review S7):** child rows are selectable, keyed by (session key, agent id). When the agent goes away the cursor falls back to its session row, then to the same-index rule. The detail pane then shows the agent. `Enter`, `i`, a double-click and `r` act on the parent session.
- **Stability:** sessions never reorder because of agents; rows below a session move by one line when an agent appears or disappears (the accepted cost of always showing them).
- There's no `a` key (the user chose always-on), so `a` keeps only its viewer-picker meaning.

### 4.7 Ordering, selection and numbering
- **Order:** a folded row sorts by the anchor's `StartedAt`, so parking moves nothing and the bg half never appears as a row; a standalone bg row by its own (a claimed spare's is the claim time, O6; `StartedBefore`'s comment says so now).
- **Switchable first, marker, grouping:** from the row's `Tmux`, the anchor's for folded rows. bg rows have none, so they're never marked.
- **Cursor:** the model keeps the selected row's key, all its keys (`Session.Keys()`: `Key` plus `Bg.Key`) and the agent id. `restoreSelection` tries the primary key, then any of the keys, then the old fallbacks. So when an interactive half ends, the cursor moves with the conversation to its standalone bg row; when an anchor's `parkedJobId` changes, the cursor stays on the anchor and the old bg becomes a standalone row.
- **Summaries:** the scheduler observes only the summarized half: the store removes a folded anchor from the scheduler and re-seeds it from the cache when the pair breaks. `r` and `SetVisible` send `SummaryKey`. `tam list --summarize` skips folded anchors. The cache stays keyed by session id.
- **`tam list` / `tam jump <n>`:** the snapshot is folded and spare-free, so row n is TUI row n (bg shown, no filter, no grouping). Subagent lines in `tam list` aren't numbered. `resolve` matches a prefix of the row's id, `Bg.ID`, `JobID`, `ParkedJobID` or `Bg.JobID`, counting rows rather than hits, so `tam jump 448e95a9` finds the folded row.
- **Header:** `N sessions` counts rows.

## 5. Feature 2: running commands

### 5.1 What counts as a session's command
**Only processes under a Bash-tool wrapper (O8) are commands.** That excludes Claude's machinery without naming it and keeps one session's commands off another.

1. Each scan reads the process table once (§5.2) and indexes it by parent and by session id.
2. For each session half's pid, its **direct children** are examined (depth 1; a sandbox launcher in between isn't followed until manual test 9 shows one, review S9). Zombies and other sessions' pids are skipped.
3. A child is a **wrapper** when `argv[0]`'s base name is `bash`, `zsh` or `sh`, `argv[1] == "-c"`, and `argv[2]` either starts with `source ` and contains `/shell-snapshots/snapshot-`, or contains `__CLAUDE_CC_COMMAND_TEXT` (both forms, B1).
4. **One wrapper is one command.** Its subtree (BFS, ≤ 16 deep, ≤ 512 processes) plus any process whose session id is the wrapper's pid (reparented `( cmd & )`) is collected. A process whose argv equals the wrapper's, or is wrapper-shaped, is a subshell: descended into, never counted or shown. The others are the command's processes; the **root** (the labelled one) is the earliest by (start ticks, pid). A wrapper with no real process shows as `shell`.
5. **Detached commands (S3):** wrappers seen alive are remembered (pid → session). After a wrapper exits, processes still carrying its pid as their session id stay attributed to that session, marked detached, until they exit; then the wrapper is forgotten. The kernel doesn't reuse a pid while it's a live session id. Processes that outlive a wrapper tam never saw alive aren't found.
6. Other direct children that aren't Claude Code (`proc.IsClaudeCmd` with argv and the `exe` link, nit) are counted as **helper processes** (MCP servers, language servers, hooks): never shown as commands; the detail pane shows `3 helper processes (MCP/LSP)` (user decision). Claude's daemon isn't counted.
7. A folded row's commands are the union of both halves, ordered by (start, pid).

tam never parses the command text out of the wrapper's argv and never reads a wrapper's (or any command's) environment.

**Polling limits** (README Known gaps): sampled every 2 s, so a command that starts and ends between scans is never seen and a finished one stays until the next scan; commands started by a subagent belong to the session process, so they're shown on the session; commands aren't summary input.

### 5.2 Process table, per OS, and cost
`proc.Table() ([]Proc, error)` with `Proc{PID, PPID, Session int; Start uint64; Elapsed time.Duration; Zombie bool}`, and `proc.CommandsSupported()`.

| OS | Table | argv | Commands |
|---|---|---|---|
| Linux | `/proc` names, one read of each `/proc/<pid>/stat` into a reused buffer, no per-field allocation; state, ppid, session (field 6), start ticks (22); `Elapsed = /proc/uptime − ticks/100` (USER_HZ) | `/proc/<pid>/cmdline` | yes |
| macOS | one `kern.proc.all` sysctl: `P_pid`, `Eproc.Ppid`, `Eproc.Pgid` (as the session), `P_stat == SZOMB`, `P_starttime` | `kern.procargs2` | yes; zsh wrapper and pgid tracking unverified |
| Windows, other | `ErrUnsupported` | — | **no** (user decision: no command display; README says so) |

**Start times (S1):** commands are ordered by raw start (ticks on Linux, µs on macOS) and pid. Elapsed time comes from boot-time clocks, never from the `/proc/<pid>` ctime (which is when tam first looked). JSON has `elapsed_s`; the UI shows `scan time − elapsed`.

**argv** is read only for session children, wrapper subtrees and session-id members, cached by (pid, start) for the process's life, and pruned when a process isn't seen. The `exe` link is read once per non-wrapper session child.

**Cadence (S2):** every 2 s in `periodic()`, regardless of focus or status (viewer mode keeps tam unfocused by design; sessions can be `waiting` while agents run commands, O15). `tam list` scans once in `Load`. A snapshot is emitted when a session's commands change (pid, label, args, process count, detached) or its helper count changes. The debug log records only counts, and only on a change.

**Cost:** 0.35 ms per scan for 73 processes (5.8 µs each; `TestTableCost` fails above 100 µs each). Attribution over a synthetic 1,000-process table with 100 sessions takes 0.13 ms. The TUI measured 0.40% of one core over 30 s with 5 Claude processes, rows filtered out (no spinner).

### 5.3 Labels
`proc.CommandLabel(argv)` is pure and table-tested. argv elements are sanitized first.
- A single argv element containing spaces (a rewritten title) is split on whitespace.
- The program is `argv[0]`'s base name without `.exe`.
- Leading `env` (and `NAME=value`), `sudo`, `doas`, `nice`, `ionice`, `nohup`, `time`, `stdbuf`, `timeout` (and its duration), `command`, `exec` are skipped with their options, including options that take a value (`sudo -u postgres`, `nice -n 10`, `env -u X`, `timeout -s KILL -k 5`).
- Interpreters (`node`, `bun`, `deno`, `python`, `pythonX.Y`, `ruby`, `perl`, `php`, `tsx`, `ts-node`) and shells (`bash`, `sh`, `zsh`, `dash`, nit) skip their options; `python -m <module>` gives the module; `-c`/`-e`/`-p` (inline code) give the interpreter; a following script path (contains `/` or a script extension) gives the script's base name without extension, with `npm-cli` → `npm`, `npx-cli` → `npx`.
- Then the first following argument if word-like (`^[A-Za-z][A-Za-z0-9._:-]{0,23}$` and not a known token shape), and one more after `run`/`exec`.

| argv | label |
|---|---|
| `go test ./...` | `go test` |
| `node …/npm-cli.js run dev` | `npm run dev` |
| `python3 -m pytest -x tests/` | `pytest` |
| `env CGO_ENABLED=0 make build` | `make build` |
| `sudo -u postgres psql` | `psql` |
| `bash scripts/deploy.sh prod` | `deploy prod` |
| `vault login s.xyz…` / `echo sk-…` | `vault login` / `echo` |

### 5.4 Display
- **Row badge:** `$ <label>` plus ` +N` for N more commands, in the working colour, after the title. Badges take cells from the title only while it keeps 12. **Decision (badge precedence, open question 8):** the command badge is kept longest: when not everything fits, the tags go first, then `⚠`, then the command shrinks to its program (`$ go +1`), then to `$`, then goes. Display order stays title, command, tags, `⚠`. With all columns the title cell is `w − 55`, so the full `$ go test +1` fits from 80 columns and the tags join from about 91.
- **Detail pane:** a `running commands` section, one line per command: `$ go test  1m12s  pid 3810238  3 processes`, plus `(detached)`; in `args` mode the redacted arguments on the next line. Then `helpers: 3 helper processes (MCP/LSP)`.
- **`tam list`:** a `CMD` column (badge text, ≤ 20) appears only when some row has a command (S9). `--json` has a `commands` array: `pid`, `label`, `elapsed_s`, `processes`, `detached`, and `args` only in `args` mode; plus `helper_processes`.
- **Filter (S8):** command labels and agent descriptions aren't filter text, so a command ending under an active filter moves nothing.

### 5.5 Privacy (user decision: labels only by default)
`commands = "labels"` (default) shows only labels everywhere: row badge, detail pane, `tam list` and `--json`. `commands = "args"` adds redacted arguments to the detail pane and `--json`. `commands = "off"` disables the scan. argv never reaches the debug log (tested with a capturing `slog` handler), never goes to the summarizer, and tam never reads a command's environment.

**Redaction** (`proc.RedactArgs`, best effort, every case below is a test row). A value becomes `***` when:
- it follows a flag whose name is secret-like. **Strong** names (containing `password`, `passwd`, `passphrase`, `secret`, `token`, `apikey`, `credential`, `cookie`, `bearer`, `privatekey`, `accesskey`, `authorization`, …, or a segment `pass`/`pw`/`pwd`/`pat`) hide `--flag value` and `--flag=value`. **Weak** segments (`key`, `auth`, `private`, `cred`) hide a value attached with `=`, or a following value that isn't word-like (S4), so `--sort-key name` and `gh repo create --private myrepo` stay readable. Names are split on `-_.`, so `--author` isn't `auth`. Names ending in `file`, `path`, `dir`, `name`, `id`, `stdin`, `jar`, … refer to where a secret is and aren't hidden; path-like values (`/`, `./`, `../`, `~/`) aren't hidden;
- `-H`/`--header` values for `Authorization`, `Proxy-Authorization`, `Cookie`, `Set-Cookie` or a secret-like header name (`Name: ***`);
- `curl`/`wget -u user:pw`, and `--user user:pw` for any program (`user:***`);
- `mysql`-family `-p<pw>`, `sshpass -p`, `docker`/`podman`/`helm`/… `login -p`, `redis-cli -a`;
- positional: `vault login <token>`, `openssl passwd … <pw>`, `aws configure set <secret-like name> <value>`;
- inside any argument: known token shapes anywhere (`sk-`, `ghp_`/`gho_`/`ghs_`/`ghu_`/`ghr_`, `github_pat_`, `glpat-`, `xox[abpr]-`, `AKIA…`, JWT `eyJ….….…`; the match is replaced), URL passwords (`scheme://user:***@`), userinfo without a colon of 16+ characters (`https://***@host`; `ssh://git@host` stays), secret-like query parameters (`?token=***`), JSON fields (`"password":"***"`) and `NAME=value` pairs with a secret-like name (env assignments, form bodies, `--from-literal=password=***`).

Known misses (README data note): secrets in free text such as `psql -c "… PASSWORD 'x'"` or `python -c "pw='x'"`, a word-like value after a weak flag (`--key abc123`), positional secrets of other tools, and anything not shaped like the above. Generic high-entropy matching isn't used (it would hide hashes).

### 5.6 Untrusted text
argv, meta `description`/`name`/`agentType`/`model` go through `textutil.Sanitize` before labelling, redaction and joining. `JoinArgs` joins with single spaces and single-quotes an argument that is empty or contains whitespace, a quote or a shell operator (`'` becomes `'\''`). Labels are cut to 60 runes, arguments to 200, descriptions to 120.

## 6. Data model

```go
// internal/claudefs
type SessionFile struct { …; JobID, ParkedJobID string; Spare bool }
type SubagentMeta struct {
    ID, Type, Name, Description, ParentID, Model string
    Depth int; Background, Finished bool
    MetaPath, JSONLPath string; MetaMod, JSONLMod time.Time
}
func SubagentsDir(transcriptPath string) string
func ListSubagents(dir, projectsRoot string) ([]SubagentMeta, error)

// internal/proc
type Proc struct{ PID, PPID, Session int; Start uint64; Elapsed time.Duration; Zombie bool }
func Table() ([]Proc, error)
func CommandsSupported() bool
func IsShellWrapper(argv []string) bool
func NewTree([]Proc) *Tree
func (*Tree) Commands(sessions []int, argv func(Proc) []string, isClaude func(Proc) bool,
    remembered map[int]int) (map[int]SessionCommands, map[int]int) // pure
type SessionCommands struct{ Commands []Found; Helpers int }
type Found struct{ Wrapper int; Root Proc; Procs int; Detached bool }
func CommandLabel(argv []string) string
func RedactArgs(argv []string) []string
func JoinArgs(argv []string) string

// internal/state
type Session struct {
    …
    JobID, ParkedJobID string           // job_id, parked_job_id
    Parked             bool             // parked
    Bg                 *Member          // bg
    SummaryKey         string           // not in JSON
    Commands           []Command        // commands
    HelperProcs        int              // helper_processes
    Subagents          []Subagent       // subagents: running, quiet, done within a minute
    SubagentsFinished  int              // subagents_finished
}
type Member struct{ Key, ID, JobID string; PID int; StartedAt time.Time; TranscriptPath string }
type Command struct{ PID int; Label, Args string; ElapsedS int64; Processes int; Detached bool }
type Subagent struct{ ID, ParentID, Type, Description, Model string; Depth int; Background bool
    State string; StartedAt, LastActivity time.Time }
func (Session) Keys() []string
func Fold(views []Session, now time.Time, memberSeen func(root, job string) time.Time) ([]Session, map[string]string) // pure
func AgentState(finished bool, metaMod, jsonlMod, now time.Time) string                                              // pure
```

## 7. Edge cases

| Case | Behaviour |
|---|---|
| Session parked while tam runs | Row stays put, status switches to the bg's; the bg file never creates a row, in either write order. |
| Spare claimed for a parked conversation | The spare (hidden) becomes the member and folds; nothing moves. |
| `claude --bg` session | Standalone `[bg]` row after 5 s, no pane, `attach:` hint. |
| Interactive pane closed, bg continues | Row moves to its own start-time place in the non-switchable part; the cursor follows. |
| bg stopped, interactive alive | `[parked]`, idle, after 5 s (unverified, manual test 6). |
| Respawn (two bg files, one job) | The latest started is the member; the other is hidden. |
| Two interactive sessions name one job | Folds into the one in tmux, else the oldest; the other is plain. |
| Same job id in two config roots | No fold across roots (unverified that bg sessions always use the anchor's root). |
| Older Claude (no `jobId`/`parkedJobId`/`spare`) | Rows as before, except bg rows lose their wrong pane. |
| bg session `/clear`s | Fold is by job, so the row stays; the summary key follows the new id. |
| `b` (hide bg) | Hides standalone bg rows; folded rows stay. |
| Unfinished agent in a dead session | Not shown. |
| Agent stopped (`TaskStop`, Esc) | `finished` isn't written, but the transcript's last line is a `user` entry starting `[Request interrupted by user` (sometimes with `interruptedBySystem: true`). tam reads the last 8 KiB of an unfinished agent's transcript; when it ends with that marker the agent is done at the transcript's last write and lingers a minute like a finished one. |
| Agent killed without `finished` or the marker | Shown quiet (`○`) up to 30 min after its last write. |
| Command started by a subagent | Shown on the session. |
| `( server & )` or `nohup server &` | Stays on the session (detached) while it runs, if tam saw its wrapper. |
| Wrapper replaced by another format | No commands shown; README says re-verify after upgrades. |
| Process exits mid-scan | Skipped silently. |
| User runs `claude -p …` through Bash | Shown as a command (`claude`). |
| A Bash call running only builtins | `$ shell` for that scan. |

## 8. Config, keys, README

```toml
commands = "labels"   # labels | args | off: running commands (Linux, macOS)
```
- Invalid values are a validation error. No `show_spares`, `show_subagents`, `show_commands` or `command_args` (S9 and user decisions); unknown keys are ignored as before.
- **Keys:** none added. Help lists `$ cmd`, `[parked]`, `[N agents]` and the child-row glyphs.
- **README:** session list (folded conversations, spares, `$` badge, child rows, `[parked]`), the `commands` key, "How it finds sessions" (pairing, bg panes, subagent files, the process walk), platform support (no commands on Windows), a data note for commands, Performance (scan cost), Known gaps.
- `SPEC.md` §3.3 points here.

## 9. Code changes

- `internal/claudefs`: `SessionFile` fields; `subagents.go`.
- `internal/proc`: `Table` and `CommandsSupported` per OS; `commands.go` (wrapper test, `Tree.Commands`, labels, redaction, `JoinArgs`).
- `internal/state`: model types; `fold.go` (`Fold`, `AgentState`, merging); `store_commands.go` (scan, argv cache, wrapper memory); `store_agents.go` (watch/poll, views); `store.go` hooks (`locate` and sockets skip bg, `snapshot` folds and updates scheduler membership, `observe`/`SummarizeNow` skip folded anchors, `periodic` scans, refreshes agents and emits on time-only changes).
- `internal/ui`: child rows (`appendSession`), `rowLines`, `renderAgentRow`, `rowBadges`, selection by keys and agent id, detail sections, help.
- `cmd/tam`: `commands` to the store; `printList` with the optional `CMD` column and agent lines; `resolve` over both halves and job ids.
- `internal/config`: `commands`.

## 10. Testing

### 10.1 Unit (synthetic fixtures only)
- **claudefs:** job/spare fields incl. non-hex, wrong length and wrong types; `ListSubagents` with a running and a depth-2 agent, a meta without jsonl, a non-hex id, a forked-skill file, `model-calls/`, malformed JSON, symlinks inside and outside the projects root, a missing directory.
- **proc:** wrapper test (both forms, absolute paths, zsh/sh, no `-c`, no snapshot path, fish); `Tree.Commands` with a child tree, a pipeline, a subshell fork, a bare wrapper, an MCP server and gopls (helpers), the daemon hosting another session's wrapper, a zombie, depth-2 wrapper behind `bwrap` (not found), a detached server and its forgetting; label table (27 rows); redaction table (42 rows: every S4 case, kept non-secrets); `JoinArgs` quoting; `parseStatProc`.
- **proc, Linux, real processes:** fake wrappers of both forms with a pipeline and a subshell, spawned as children of the test, found through `Table` → `Cmdline` → `Commands` → `CommandLabel`; `Table` cost bound; benchmarks for `Table` and 1,000-process attribution.
- **state:** `Fold` table (pair, spare, bg grace at 4/6 s, bg without job, parked at 4/6 s, parked but written after last seen, respawn with and without anchor, two anchors by tmux and by age, different roots, plain); folded field sources; `AgentState` table (running, quiet, 29/31 min, finished, finish order, linger expiry, revived); parking in both write orders comparing rows in every snapshot, then the bg ending → `[parked]`; spares, standalone bg, two bg files, non-hex job through the store; a bg whose ppid walk reaches a pane gets none; command scan in each mode (labels, args redacted, off), no change and no argv re-read on an unchanged table, scan while unfocused, nothing secret in the debug log or JSON; subagents running → done → expired, each reported by `periodic`; one summarize call per folded conversation, on the bg half, anchor title until then.
- **ui:** child rows and heights; selection, fallback, mouse and `Enter`/`r` from a child; cursor following a conversation to its standalone bg row; badges at 120/80/75/60/45/40/30/24/20 columns; row and child-row widths exact at 1–200 columns in both glyph modes; scrolling; detail sections (bg job, attach, parked note, commands with args, helpers, agents); filter ignores labels and descriptions, cursor kept when a command ends under a filter; help; TUI order equals `tam list` order with a pair and a standalone bg.
- **cmd/tam:** `resolve` by both halves' ids and job ids; `printList` (CMD column only with commands, agent lines unnumbered, `[bg]`/`[parked]`); JSON without `args` in labels mode.
- **config:** `commands` values and validation.

### 10.2 Manual
1. ✔ This machine: `tam list` shows each conversation once with its live status, the dotfiles one at `2:2.0`, no spares (2026-12-19).
2. ✔ Commands from this conversation's Bash calls appeared within one scan (`$ tam list`, `$ sleep`, `$ go test` from `( go test … & )`) at 120 and 60 columns. Not yet: watch one clear after it ends in a tmux-hosted session.
3. `run_in_background` with `python3 -m http.server 8765`: `$ http.server` stays while the session is idle, disappears when stopped.
4. With `commands = "args"`: `curl -H 'Authorization: Bearer sk-test123' 'https://user:pw@example.invalid/?token=abc'` shows `$ curl` on the row and every secret as `***` in the detail pane and `--json`.
5. Park a session in tmux: the row doesn't move, the status follows the bg, no `[bg]` row appears, the cursor stays.
6. `claude stop <job>` on a parked test conversation: record what the interactive file does (`parkedJobId`, `status`, `updatedAt`) and whether `[parked]`/idle is right.
7. Close a parked conversation's pane: the row moves to the non-switchable part with `[bg]` and the attach hint; the cursor follows. Also: does `claude attach` in a pane write a session file, and can a parked pane switch jobs?
8. ✔ A running background subagent shows as a child row with `[1 agent]` (this implementation's own agent). Not yet: its ✓ for a minute after finishing, and a nested agent.
9. With Claude Code's Bash sandbox on: are commands still found (depth 1)?
10. With an MCP server configured: never a command; counted under helpers.
11. Idle CPU with 12 sessions.
12. macOS: zsh wrapper and pgid-based detached tracking.

## 11. Acceptance criteria
1. A parked conversation is one row; its status is the bg file's; `Enter`, `i`, `tam jump` and the marker use the interactive half's pane. ✔ (tests, live)
2. No bg session gets a tmux location. ✔
3. Spares aren't shown; starting, exiting or claiming one moves no row. ✔ (tests)
4. Parking moves no row and keeps the cursor; when the interactive half ends, the cursor follows the conversation. ✔ (tests; manual 5, 7 open)
5. A command running for at least 4 s shows within one 2 s scan of starting, focused or not, and is gone within one scan of exiting. ✔ (tests; manual 2 partly)
6. No daemon, bg-pty-host, MCP server, wrapper or other Claude process is shown as a command, and no session shows another's. ✔ (tests)
7. Labels are at most program + 2 word-like arguments; by default nothing else of argv is shown anywhere; in `args` mode only redacted arguments; argv never reaches the debug log. ✔
8. Rows are exactly the list width at 1–200 columns with every badge and for child rows. ✔ Per-scan cost recorded. ✔ Idle CPU with 12 sessions: open (manual 11).
9. `make build test lint` is clean; darwin and windows vet clean; Windows shows no commands and has folding and subagents. ✔

## 12. Decisions
**The user's** (override the draft and the review):
1. Subagents are always shown as indented child rows (no `a` toggle), with the review's S7 selection rules; the `[N agents]` tag and the detail list stay.
2. Finished subagents linger for about a minute, dimmed with `✓`, then disappear.
3. Commands show the program label only by default, everywhere. Full arguments only with `commands = "args"` (the review's single setting), with the S4 redaction rules.
4. Claude's own helpers aren't commands; the detail pane counts them.
5. Spares are hidden with no config key.
6. Windows shows no commands; the README says so.

**Made during implementation** (routine calls):
1. Badge precedence: command kept longest, `⚠` before tags (§5.4).
2. A parked interactive whose bg ended: `[parked]`, shown idle, with the file's status in the detail pane (§4.3).
3. No `a` key at all, so the viewer picker's `a` is unambiguous.
4. Child-row age is time since the agent's last transcript write, like session rows.
5. A finished agent's finish time is the later of its meta and jsonl mtimes.
6. Helper count excludes Claude Code's own processes (the daemon).
7. Detached commands are tracked by session id (S3's second option) on Linux, process group on macOS.
8. `tam list` prints subagents as unnumbered `└` lines; `CMD` only when some row has a command.
9. Redaction splits keywords into strong and weak (§5.5) so S4's false positives stay readable and `--password x` is still hidden.
10. A wrapper with no real child shows as `$ shell`.

## 13. Review disposition
- **B1** done: both wrapper forms, subshell descent by argv equality or wrapper shape, one wrapper = one command, label from the first real process; fixtures for each shape and a real-process test.
- **S1** done: order by raw start, elapsed from boot-time clocks, `elapsed_s` in JSON.
- **S2** done: scan every 2 s regardless of focus and status.
- **S3** done: session-id tracking of remembered wrappers; README states the remaining gap.
- **S4** done as decided by the user (labels by default, `args` opt-in) plus every proposed rule and test row; misses listed in the README.
- **S5** done: O1 corrected, fixtures with differing ids, respawn rule, stateless graces, `[parked]` refinement, cursor rule; the unobserved behaviours are manual tests 6–7.
- **S6** done: one 30-min window with its measured cost, quiet glyph after 2 min, agent writes in `LastActivity`, symlinks resolved inside the root, fake-clock tests.
- **S7** done with the user's always-on decision; `a` not used.
- **S8** done: labels and descriptions kept out of the filter, with a test.
- **S9** done: no `show_spares`, one `commands` key, no agent tails or `Sidechain`, depth 1, watched `subagents/` dirs, `CMD` only when needed.
- **S10** done except the 12-session CPU figure (manual).
- **Nits** done: `IsClaudeCmd` with `exe`, O11 fields, exact `.meta.json` match, 64 KiB cap, hex ids, `jobId` validation, summary-state source, JSON documented, `resolve` counts rows, `StartedBefore` comment, shells as interpreters and value-taking options, badge widths stated, process count in the change check, sanitized meta text and quoting rule, quiet glyph, O15, two-roots caveat. The stale `§3` line references belong to the old text and are gone.
- **Not done:** `job_id`/`parked_job_id`/`bg.job_id` still repeat one value on a folded object (the anchor has `parked_job_id`, the member `bg.job_id`; `job_id` is only on bg rows), kept for clarity in scripts.
