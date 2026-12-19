# Review of SPEC-agents.md

Reviewed against `internal/claudefs`, `internal/state`, `internal/proc`, `internal/tmux/locate.go`, `internal/ui` and `cmd/tam/main.go`; the 90 files in `~/.claude/sessions` (7 live); the 254 `agent-*.meta.json` entries under `~/.claude/projects` (224 regular files, 30 symlinks); and the process tree under `claude daemon` (pid 3301208). Claude Code 2.1.353, Linux/WSL2, 2026-12-18/19. Wrapper and process-tree facts come from this review's own Bash tool calls inside bg session 3301305 (reading `/proc/$$/cmdline`, starting `sleep`), so they're first-hand for that session only. Nothing was attached to, stopped or messaged. macOS, Windows, the Bash sandbox and a second config root weren't available.

Claims that hold:
- **§3 sample:** `tam list --no-summarize` still prints the same 6 rows, and all four bg rows are `2:1.0` by `ppid-walk`.
- **§3 file:line references**, except the three in the Nits.
- **O1's two live pairs, O2, O3, O5, O6, O7, O10, O12, O14, O15.**
- **O16:** 72 processes, 0.39 ms per sweep of `/proc/<pid>/stat` in Python, 5.4 µs per process.
- **§4.4:** the ppid walk reaches pane `%3` for every bg process, because they all descend from 1544534.
- **`claude attach <id|name>`** exists (`claude --help`).

Not verified here: O4's "same first prompt", O9, O13.

## Blockers

### B1. "Each child of a wrapper is a command" is wrong for three common command shapes
**Problem.** §5.1 rules 3–4 define feature 2. Three shapes break them, each reproduced from a tool call in session 3301305:
1. **Subshells.** A command containing `( … )`, `{ …; } &`, a loop in a pipeline or `$( … )` makes bash fork without exec. The fork is a child of the wrapper and has the wrapper's own argv. Rule 4 makes it a root, so `CommandLabel` gets `/bin/bash -c 'source …'`: the badge reads `$ bash`, and the detail pane and JSON show 200 runes of wrapper boilerplate. That contradicts acceptance criterion 6 ("no … wrapper … is ever shown") and §5.1's "tam never parses the command text out of the wrapper's argv". The raw command starts at byte 1612 of the 2.2–2.5 KB argv, so only §5.6's 200-rune cut keeps it off screen.
2. **Pipelines.** Every stage is a child of the wrapper. `ps … | grep … | head` ran as three children of wrapper 3903597. A typical `go test ./... 2>&1 | tail -20` gives two roots and the badge `$ go test +1`, where `+1` is `tail`.
3. **A second wrapper form.** When the command text contains `pgrep` or `pkill`, the wrapper's argv is `/bin/bash -c '\eval "\builtin unset -v __CLAUDE_CC_COMMAND_TEXT; ${__CLAUDE_CC_COMMAND_TEXT?}"'`, and the text travels in the wrapper's environment (1,869 bytes in `/proc/<pid>/environ`). There's no `source ` and no `/shell-snapshots/`, so `IsShellSnapshotWrapper` is false and the session shows no command. `pkill -f server; npm run dev` is the usual shape.

**Evidence.**
- Shape 1: `( sleep 3; true ) &` gave child 3922695 with a 2,199-byte cmdline beginning `/bin/bash -c source /home/…/shell-snapshots/snapshot-bash`.
- Shape 2: `ps --forest` showed `bash(3903597)` with children `ps`, `bash`, `head`.
- Shape 3: seven probes. `echo …; : pgrep` and `: pkill` gave the `\eval` form. `: ps aux`, a `for` loop and a background job gave the `source` form.

**Proposed change.**
- Rule 3 accepts both forms: the existing test, or `argv[2]` containing `__CLAUDE_CC_COMMAND_TEXT`. Record both in O8.
- Rule 4: a wrapper child whose argv equals the wrapper's argv (or passes the wrapper test) is a subshell. Descend into it instead of labelling it. It's never a root and its argv is never shown.
- One wrapper is one command. The label comes from the wrapper's first real descendant by (start ticks, pid). `+N` counts other wrappers, and pipeline stages go into `Descendants`.
- §10.1 gets a fixture for each shape. §5.5 states that tam also never reads a wrapper's environment, since that's where the second form keeps the command.

## Should-fix

### S1. A command's start time is the time `/proc/<pid>` was first looked at
**Problem.** §5.2 takes a root's start time from the `/proc/<pid>` ctime, "as in `proc.Get`". That ctime is set when the kernel creates the inode, on the first lookup, not at process start. It works for sessions because Claude Code writes its session file within seconds. For commands the first lookup is tam's own scan, so `Command.StartedAt`, the `1m12s` in the detail pane and the "ordered by start time" rule all measure from when tam first saw the process. Anything already running when tam starts gets tam's start time.
**Evidence.** `sleep 30 &`, wait 4 s, then `stat /proc/$!`: ctime 00:03:00.72, process started 00:02:55. `proc_linux.go:31-33`.
**Proposed change.** Order roots by raw start ticks (`Proc.Start`, compared as numbers) and then pid. Show elapsed time as `/proc/uptime − ticks/CLK_TCK`; both are boot-time clocks, so `SPEC.md` §3.1's ban on converting ticks to wall-clock still holds. Replace `started_at` in JSON with `elapsed_s`, or document it as "first seen". macOS has a real `P_starttime`.

### S2. The scan cadence fails acceptance criterion 5 whenever tam isn't focused
**Problem.** §5.2 scans every 2 s only "while tam is focused and any session is working or the last scan found commands", else every 10 s. In viewer mode tam is unfocused by design, because the user types in the other terminal. A 4-second command is then usually never seen and a longer one takes up to 10 s, against criterion 5 and manual test 2 ("within about 2 s"). The "working" condition also misses a case seen live: row 2 (3301305) reports `waiting` ("input needed") while its background subagent runs Bash commands.
**Evidence.** `store.go:346-351` (the unfocused interval §5.2 copies); `tam list` row 2 `waiting` while agent `a2811b11…` wrote its jsonl seconds earlier; §5.2's own cost figure of under 0.1% of a core at 2 s.
**Proposed change.** Scan every 2 s regardless of focus and status and drop the two conditions, or reword criterion 5 and manual test 2 to "within one scan interval (2 s focused, 10 s unfocused)". The measured cost supports either.

### S3. Commands that outlive their wrapper disappear
**Problem.** A process detached inside a normal Bash call (`npm run dev &`, `nohup … &`, `( cmd & )`) is reparented when the wrapper exits, and it leaves the session's tree. §5.1's polling limits and §7 don't mention it, and §7's "server started with `run_in_background`: badge stays" suggests servers stay visible in general.
**Evidence.** `(sleep 40 &)`: after the fork, `sleep` had ppid 185782 (the WSL `Relay` ancestor of the tmux server), with session id 3922691, which is its wrapper's pid. Wrappers are session leaders (`Ss` in `ps`).
**Proposed change.** Either list it under "Polling limits" and README Known gaps, or add `Session int` (stat field 6) to `Proc`, remember each wrapper's (pid, start) while it's alive, and keep attributing processes whose session id is a remembered wrapper. The second option catches only wrappers tam saw alive, so the limit still needs a sentence.

### S4. The default shows arguments, and the redaction rules miss common secret shapes
**Problem.** §5.5's default (`command_args = "redacted"`) puts arguments in the detail pane and in `tam list --json`. Any same-user `ps` shows the same argv; what tam adds is stdout that gets piped or saved, and a TUI that gets screen-shared. The listed rules don't cover:
- `curl -u user:pw` and `--user user:pw`;
- short password flags: `docker login -p pw`, `redis-cli -a pw`;
- `kubectl … --from-literal=password=pw` (the flag name has no keyword);
- positional secrets: `vault login <token>`, `openssl passwd <pw>`, `aws configure set aws_secret_access_key <v>`;
- JSON or form bodies (`-d '{"password":…}'`) and inline scripts (`psql -c`, `python -c`, `bash -c`);
- a token as URL userinfo without a colon (`https://<token>@host`). The prefix rule doesn't say whether it matches inside an argument.

The keyword rule also redacts non-secrets: `git log --author=x` (contains `auth`), `--sort-key name`, and the positional after a boolean flag (`gh repo create --private myrepo`).
**Evidence.** §5.5 rule list; §12 question 4 leaves the default open.
**Proposed change.** Put these facts into question 4 so the choice is informed: `none` as the default costs the arguments view, and `redacted` as the default has the misses above. Whichever default is chosen, add the `-u`/`--user` rule, nested `name=value` inside a flag value, userinfo without a colon, prefix matching anywhere in an argument, and "a keyword flag redacts only a value attached with `=` or one that isn't word-like". List the remaining misses in the README data note, and make every case above a row in the redaction table test.

### S5. Pairing: one observation is wrong, and four cases are undefined
**Problem.**
- **O1 is wrong in general.** `jobId` equals the first 8 characters of `sessionId` only until the bg session's id changes. Four of the seven non-spare bg files on disk differ. The design pairs on the field, so nothing breaks, but the claim and any fixture built on it mislead.
- **One job, two pids.** `claude respawn` exists, and files 695672 and 1813163 both carry job `bd26f33b` (sequential, both dead now). §4.1 covers two interactive sessions per job but not two live bg files for one job during a respawn.
- **The 5 s grace is store state.** `tam list` is one-shot, so it can never show `[parked]`, and the TUI shows the row untagged for its first 5 s.
- **A bg file seen before its `parkedJobId`.** All three pairs on disk wrote the interactive file first (0.2–2.0 s gaps), but nothing guarantees that. In the other order a standalone `[bg]` row appears and vanishes, moving rows against acceptance criteria 3 and 4.
- **What the anchor's pane shows is assumed, not observed.** Acceptance criterion 1 relies on the interactive process staying a view of its parked job. Not observed: whether that pane can switch to another job (and whether `parkedJobId` follows), whether un-parking clears `parkedJobId`, and whether `claude attach` in a pane writes a session file. If attach writes none, a standalone bg job open in a tmux pane shows as "not in tmux". If it writes one, that's question 3's "two interactive sessions".
- **`[parked]` on a live session.** If `parkedJobId` outlives its job and the interactive session carries on, the row says "status may be stale" over a fresh status.

**Evidence.**
- `241738.json`: job `5212c28f`, sessionId `5ab6e6d8…`; also 1813163, 695672 and 4046.
- Parking gaps: 1544534 → 3301305 0.95 s; 3456352 → 3301304 0.22 s; 112961 → 241738 2.03 s.
- `claude --help` lists `attach` and `respawn`.

**Proposed change.**
- Correct O1 and use differing ids in fixtures.
- Among several live bg files for one job, the member is the one with the latest `startedAt`. The others are hidden while the pair exists.
- Make both graces stateless. "Parked, no bg" needs `now − updatedAt ≥ 5 s` on the interactive file, since parking is its last write (O2). A non-spare bg without an anchor becomes a row only when `now − startedAt ≥ 5 s`. `periodic()` reports a change when either threshold passes, so a snapshot is emitted.
- Show `[parked]` only while the interactive file's `updatedAt` is no newer than the moment its bg disappeared.
- Add O-rows for attach, pane switching and un-parking, filled in by manual tests. State the cursor rule when an anchor's `parkedJobId` changes to another job: the cursor stays with the anchor's key, and the old bg becomes a standalone row.

### S6. The "running agent" rule drops live agents and keeps dead ones, and has no test
**Problem.** §4.6 calls an agent running while its jsonl was written within 30 minutes (2 minutes for the `finished`-but-revived branch). Agents sit quiet for longer than that while a tool call or a child agent runs, and an agent killed without `finished` shows a working spinner for 30 minutes.

Two more gaps:
- **Stale age.** The parent's transcript isn't written while a background agent works, so the row's age and the `activity` sort go stale.
- **Inherited agents.** Skipping symlinks loses agents after the anchor ends: the standalone bg row has only symlinks to them.

**Evidence.**
- Largest gap between consecutive entries in 214 non-revived agent transcripts: median 52 s; over 2 min in 66; over 5 min in 36; over 30 min in 9. Machine sleep may account for part of the tail.
- Revived metas (7 regular files): all `finished: true`; one has its jsonl written 236 s after the meta, the only support for the revival branch.
- `448e95a9….jsonl` last written 23:56:41 while its agent was still writing at 00:05, and `tam list` showed the row 6 m old.
- 30 meta symlinks, all in forked sessions.

**Proposed change.**
- Give the windows their measured cost in §4.6 ("a 30-minute window hides about 4% of agents mid-run; a 2-minute window hides about 30%"). Use one window for both branches.
- Show an agent quiet for over 2 minutes with the idle glyph instead of the spinner.
- A folded row's `LastActivity` includes its running agents' jsonl mtimes.
- Resolve symlinks whose target is inside the same `projects/` root and de-duplicate by agent id, instead of skipping them.
- §10.1 gets a fake-clock table test of the rule: `finished` absent at 29 and 31 minutes; `finished` with the jsonl 6 s newer than the meta; a dead parent.

### S7. By default request 1's subagent part is a tag, and child-row selection is underspecified
**Problem.** The request is to show subagents under their parent. §4.6 makes that opt-in (`a`), and the default is `[2 agents]` plus a detail-pane list. The reason given is row stability, but `SPEC-list-layout.md` §13 already lets rows move on real events (a session becoming switchable). Question 1 leaves the default open without saying that the proposed one doesn't show the hierarchy.

For the child rows themselves:
- `selectedKey` is a session key (`model.go:641-668`), and §4.7 doesn't say what identifies a selected child row.
- Nothing says where the cursor goes when the selected child finishes. `restoreSelection`'s final branch puts it on the first row.
- `a` is also "auto" in the viewer picker (`viewer.go:527`).

**Evidence.** §4.6 Display, §12 question 1; at most 19 agents in one session directory on this machine, mostly 1–3 at a time.
**Proposed change.** State the trade-off in question 1 as facts: on, rows below move by one line per agent start or finish; off, the hierarchy is visible only in the detail pane. Specify that the selection key for a child row is (session key, agent id), and that a vanished child falls back to its parent session row and then to the same-index rule. Note `a`'s picker meaning in §8.

### S8. Filtering on command labels and agent descriptions moves rows and the cursor every poll
**Problem.** §5.4 adds command labels to the filter text and §4.6 adds agent descriptions. With a filter active, a row appears when its command starts and disappears when it ends, so the list reshuffles every 2 s. A selected row that stops matching is "filtered out, still in the snapshot", so the cursor jumps to the first row. With `a` off, a row can also match on a description the list doesn't show.
**Evidence.** `model.go:747-755` (filter haystack); `model.go:660-661` (first-row fallback).
**Proposed change.** Keep both out of the filter in this version, or make them explicit (`$go`, `@review` prefixes) so plain typing still matches only stable text. If they stay, add a test that the cursor keeps its session when a command ends under an active filter.

### S9. Scope and config surface larger than the two requests need
**Problem.**
- **`show_spares`:** §4.5 says spares are "only useful for debugging", yet the key adds a row class, a `[spare]` tag, a `b` interaction and the "claimed spare moves" case.
- **`show_commands` plus `command_args`:** two keys for three states. `none` and `show_commands = false` overlap.
- **Subagent tool-call tails:** a `Tail` per running agent and a new `Sidechain` parse mode. The request asks for agents under their parent; type, description and age already come from the meta.
- **Depth-3 wrapper search:** it exists for a sandbox launcher that §5.1 calls unverified. Every wrapper seen here is a direct child of the session.
- **Polling `subagents/` every 2 s:** one `ReadDir` plus two `stat`s per agent, per live half, forever. The store already watches transcript directories with fsnotify (`store.go:505`, `:585`).
- **`CMD` column:** 21 more cells on a `tam list` table that is already about 115 wide (§3 sample).

**Evidence.** As cited; §8 config block.
**Proposed change.**
- Drop `show_spares`. Spares stay in `tam list --json` only if a debugging need shows up.
- One key: `commands = "args" | "labels" | "off"`.
- Cut agent tool calls and the `Sidechain` option from this version.
- Search depth 1, raised when manual test 9 shows a launcher.
- Watch each `subagents/` directory and `stat` only on events, with the 2 s poll as the existing polling fallback.
- Put commands in the JSON only, or make `CMD` appear only when a row has one.

### S10. The test plan wouldn't catch these regressions
**Problem.** Missing from §10:
- **B1's shapes** (second wrapper form, subshell child, pipeline) and the detached child from S3.
- **A real process tree.** The proc tests use a fake table, plus one `Table()` check. Nothing runs `Table` → `CommandRoots` → `CommandLabel` against an actual `bash -c 'source …/shell-snapshots/snapshot-bash-x.sh 2>/dev/null || true && eval …'` child, and that's where the format drifts.
- **Event order.** The fold tests assert the final state. Rows must not move during parking, so the test has to feed the two file writes in both orders and compare the row order in every emitted snapshot.
- **Pairing data** from S5: job id different from the session id prefix; two bg files for one job; a non-hex `jobId`.
- **The running-agent rule** (S6) and store-level subagent polling: `[1 agent]` appears and clears.
- **The filter case** in S8, and the child-row cursor rules in S7.
- **Scan behaviour:** no snapshot when the command set is unchanged; the cadence rule.
- **Acceptance criterion 7** ("argv never reaches the debug log"): a capturing `slog` handler in the scan test checks it.
- **A threshold on the `Table()` benchmark.** Criterion 8's CPU figure is manual only.
- **`tam list` numbering** with a pair, a spare and a standalone bg together: row n equals TUI row n.

**Evidence.** §10.1 and §10.2 against the findings above.
**Proposed change.** Add those cases. The real-tree test is Linux-only and spawns the fake wrapper as a child of the test process.

## Nits

- **§3 line references:** `proc_linux.go:282-295` is `:108-120`; `proc_windows.go:224-238` is `:77-90` and `:200-201` is `:53`. Those files are 156 and 102 lines long.
- **§5.1 step 2:** `proc.IsClaudeCmd` needs the executable path as well as argv. Session 3301305's `argv[0]` is `…/versions/2.1.353`, recognised only through `exe` (`proc.go:104-106`). §5.2 budgets argv reads only; add one `readlink` per candidate.
- **O11:** the metas also carry `launchedWithDefaults`, `modelNotNamed`, `launchedOnNamedModel` and `skillDenies`, and the count is now 224. `subagents/` also holds `agent-<id>.forked-skill.json` and `.forked-skill.marker.json` (26 pairs). Match the `.meta.json` suffix exactly, and say so.
- **§4.6:** 3 metas have no jsonl; the skip rule covers them. Read at most a fixed size per meta (for example 64 KB) and validate the agent id from the file name as hex before it reaches JSON.
- **§4.3 attach hint:** `claude attach <jobId>` is printed for copying, so accept a `jobId` only when it matches `^[0-9a-f]{8}$`. That also bounds what pairing compares.
- **§4.2 summary fields:** when the bg member has no summary, the row takes the anchor's `SummaryState` (`ok`), so `renderRow`'s `Waiting: …` title (`view.go:464-467`) never shows for a waiting bg half, and the bg half's `⚠` is hidden. Say which half `SummaryState` and `SummaryErr` come from.
- **§4.2 / §6 JSON:** a folded object has the anchor's `id` and the bg member's `transcript_path`. Document it. `job_id`, `parked_job_id` and `bg.job_id` carry one value three times.
- **§4.7 `resolve`:** matching `ID`, `Bg.ID` and `JobID` can hit one row three times. Count rows, not hits, before reporting "ambiguous" (`main.go:517-525`).
- **§4.5:** `state.StartedBefore`'s comment says a start time never changes (`model.go:159-161`). A claimed spare's does (O6), so update the comment.
- **§5.3 labels:** shells aren't in the interpreter list, so `bash scripts/deploy.sh prod` labels as `bash`. "Skipped along with their options" needs the options that take a value (`sudo -u`, `nice -n`, `env -u`, `timeout -s`/`-k`), or `sudo -u postgres psql` labels as `postgres psql`.
- **§5.4 badge widths:** with all columns the title cell is `w − 55`. `$ go test +1` (12 cells) fits beside a 12-cell title from 80 columns, and with `[2 agents]` from 91. At 140–145 columns with the detail pane on the right (list 77 wide) only `$ go` fits. Say that the badge takes cells from the title, which §13 made the row's main text.
- **§5.2:** a snapshot is emitted on a pid+label change only, so `+3 processes` in the detail pane goes stale until something else changes.
- **§5.6:** say outright that meta `description`, `name` and `agentType` go through `textutil.Sanitize`; the paragraph names it only for argv. An argument that contains a single quote needs a quoting rule.
- **§4.6 Display:** "status glyph (always the working spinner)" conflicts with S6's quiet agents. Session status is independent of agents (row 2 was `waiting` with a live agent); a sentence in §4.2 would prevent a later "fix".
- **§7 "Same job id in two config roots":** only one root exists here, so whether a daemon's bg sessions always write to the anchor's root is unverified. Mark it so.
