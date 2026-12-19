# Review of SPEC-list-layout.md

Reviewed against `internal/ui/view.go`, `internal/ui/model.go`, `internal/ui/viewer.go`, `internal/state`, `internal/summarize`, `internal/config`, `internal/proc/proc_linux.go` and `cmd/tam/main.go`. `ansi.Wrap`/`ansi.Truncate` behaviour and the wrap line counts below come from a throwaway test in `internal/ui` (deleted afterwards) run against the module's own `x/ansi` v0.11.6 and the 20 summaries in `~/.cache/tam/summaries.json`. The `startedAt` checks used the 7 live files in `~/.claude/sessions`.

Claims in §2 that hold: every file:line in §2.1; the sort, selection and double-click references in §2.2; `main.go:231`; `Session.Tmux != nil` as the jump condition; Enter refusing own-session targets in viewer mode (`viewer.go:215`). Corrections are in the Nits.

## Blockers

### B1. Variable row heights bring the movement back
**Problem.** Request 2 is "sessions keep moving; I'd prefer they stayed static". In the spec a row's height is `1 + wrapped summary lines` (§3.2, §6.1), so whenever a summary's line count changes, every row below it moves down or up by that many lines. §4.4 step 3 pins only the cursor row, and acceptance criterion 2 ("rows move only when a session above them ends") doesn't hold.
Summary line counts change often:
- Haiku summaries are regenerated for active sessions (scheduler `MinInterval` 90 s, `MaxWait` 120 s, `summarize/scheduler.go:23-26`). Wrapped at the cached summaries' real lengths (median 173, max 196 characters): at summary width 75 (an 80-column terminal), 2 of 20 take 2 lines and 18 take 3, so a regenerated summary can flip between them. At 115 all take 2.
- Without a Haiku result (pending, disabled, `no-summary`, error), the summary is the last user prompt (`store.go:969-980`, `summarize/input.go:133-145`). It changes on every prompt and can be anything from 1 line to the cap.
- An empty summary is one `…` line, then 3–4 lines once the summary arrives.

**Evidence.** §3.2, §6.1, §10.2; wrap counts above (measured with `ansi.Wrap`).
**Proposed change.** Give every session row the same height at a given width: `1 + summary_lines`, padding short summaries with blank lines. A summary arriving or changing length then moves nothing. Most of §6's variable-height machinery goes away too, because rows are uniform again and `visibleRange`, `clampScroll`, `pageSize` and `rowAt` keep their current arithmetic. Only group headers differ: either pad them to the row height as today, or keep them 1 line tall and walk the rows. The cost is blank lines under short summaries. At ≤ 80 columns real summaries fill 3 lines anyway (measured above), so the blank lines show up mostly at wide widths. If that matters, reserve `min(summary_lines, ceil(240 / (w−5)) + 1)` lines, where 240 is `MaxSummaryRunes`: the number depends only on width. Add to §10: "a summary changing length never moves another row".

## Should-fix

### S1. The overflow test can't fail
**Problem.** §5.4, §9.1 and acceptance criteria 1 and 5 rely on `TestLayoutWidths` ("no line wider than the terminal"). But `View()` passes the body through `padLines`, which truncates every line to the terminal width, and the list is truncated again to `lw` when the detail pane sits on the right. A line 1 that overflows is cut silently, which is today's 60-column bug, and the test still passes.
**Evidence.** `view.go:222`, `view.go:231-233`, `view.go:314`; `model_test.go:235-238`.
**Proposed change.** Test the row renderer directly. For each width and glyph mode, every line `renderRow` returns is exactly the list width (`==`, not `≤`), and line 1 ends with the age text (`3m`, `12s`). Also sweep widths 1–200 through `View()` and check for no panic and exactly `height` lines. Below about 15 columns the title width `w−10` reaches 0, and `ansi.Wrap` with a limit ≤ 0 returns the text unwrapped (measured), so §3 needs a floor: clamp summary and title widths to at least 1, or hide summaries below a minimum width.

### S2. "Keep the cursor on its screen line" can't be built on a row-index offset
**Problem.** §6.1 keeps `offset` a row index and draws only whole rows. §4.4 step 3 then promises the cursor row stays on the same screen line when rows above it change height or reorder. Scrolling only moves in whole rows, so if a row above grows by one line, no offset puts the cursor back on line k unless the top row happens to be 1 line tall. Step 3 also fights `maxOffset` (§6.1) near the bottom. With B1's fixed heights the problem shrinks to group headers and the dynamic sorts.
**Evidence.** §4.4 step 3 against §6.1.
**Proposed change.** Pick one and write it down. Either the rule is approximate ("the offset that puts the cursor row closest to its previous line without going off screen"), or the offset becomes a line offset that allows a partly visible top row. Step 3 only does anything in `status`, `activity` and grouped modes, and the default `started` sort makes it nearly a no-op, so dropping it is also an option.

### S3. The new "selected session gone" rule fires for filtering, `b`, and files that briefly can't be read
**Problem.** §4.4 step 2 changes `rebuild`'s fallback from "first row" to "row at the same index". But `rebuild` runs for every filter keystroke, `esc`, `s`, `o`, `b` and `t`, as well as for snapshots, and it can't tell a session that ended from one that was filtered out or hidden. While typing a filter, the cursor would land on whatever row slid into its old index instead of the top match. Separately, the store drops a session whenever a read of its file fails or doesn't parse, not only when the file is gone, and adds it back on the next event. Whether Claude Code writes session files atomically wasn't checked. With the spec's rule, a brief drop moves the cursor to the neighbour, and because `selectedKey` gets overwritten, the cursor doesn't come back when the session reappears. In `started` order the rows below also shift up and back.
**Evidence.** `rebuild` callers: `model.go:240, 379, 394, 417, 452, 456, 462, 473`; fallback that rewrites `selectedKey`: `model.go:625-633`; drop on any read or parse error: `store.go:393-404`.
**Proposed change.** Apply the same-index rule only when `selectedKey` is missing from `m.snap.Sessions`. When the session is still in the snapshot but filtered out or hidden, keep today's first-row behaviour. Keep the vanished key as the remembered selection until the next explicit move, so a session that comes back gets the cursor back. Optionally, have the store keep a session when a read fails to parse and drop it only on `ErrNotExist` or when the process isn't live. That removes the row shuffle at its source.

### S4. Badges eat the title at the widths this spec is for
**Problem.** §3.3 drops columns "while the title would be narrower than 20 cells", but the title cell also holds the badges, and the title text gets `max(1, titleW − badgeWidth − 1)`. `[no-summary] ⚠` is 14 cells, `[bg,sdk,no-transcript,no-summary] ⚠` is 35. At title width 20, a `no-summary` session with an error shows 5 cells of title, and acceptance criterion 1 ("a readable title at 60 columns") fails for it.
**Evidence.** `view.go:386-392`, `view.go:437-462`.
**Proposed change.** Measure the drop threshold on the title text after the badges. Or, when the title would go under 20, move the badges to the start of the first summary line. Or shorten them to `⚠` alone. Add a badge case to the column-dropping test.

### S5. `Session.Since` duplicates `StartedAt`, and §4.2 contradicts itself
**Problem.** §4.2 adds `Since`, recorded once per `sess`, in case Claude Code rewrites `startedAt` on `/clear` or `/resume`. It also says restarting tam gives the same order. Those can't both hold: after a restart tam reads whatever is in the file now. The data says no guard is needed. On this machine, all 7 live session files have `startedAt` within 0.2–2.1 s of the `/proc/<pid>` ctime, which is what the process scan uses as start time. That includes pid 13450, whose current transcript begins about 6 h after `startedAt` (its `sessionId` changed, i.e. `/clear`), and pid 938325, whose transcript predates `startedAt` (resumed). When `procStart` is absent, `startedAt` is part of the key anyway, so a rewrite would create a new `sess` and reset `Since` with it.
**Evidence.** `store.go:364-370`, `store.go:405-417`, `proc_linux.go:31-33`, `state/model.go:121`; session-file comparison above.
**Proposed change.** Sort on the existing `Session.StartedAt` and drop `Since`. Keep "zero sorts last, then key". The §9.1 fixture sets `StartedAt` instead.

### S6. The `summary_lines = 3` default cuts most summaries in a small window
**Problem.** §11 says "at 60 columns most fit in 3 lines". Measured on the 20 cached summaries: at summary width 55 (60 columns), 16 need 4 lines and 4 need 3. At width 35 (40 columns), all 20 need 4–7. So at the widths request 1 is about, most summaries end in `…`.
**Evidence.** `ansi.Wrap` counts: width 35 → {4:1, 5:6, 6:11, 7:2}; width 55 → {3:4, 4:16}; width 75 → {2:2, 3:18}; width 115 → {2:20}. Summaries are capped at 240 runes (`summarize/input.go:41`).
**Proposed change.** Replace the claim with these numbers and put the trade-off in §11: 3 lines cuts most summaries below 80 columns; 4 lines covers 60 columns but makes rows 5 lines tall (4 rows visible in a 24-row terminal). Note that `d` shows the full summary wrapped (`view.go:473-474`).

### S7. Config surface larger than the requests need
**Problem.**
- **`two_line_rows` compatibility:** it needs `toml.MetaData`, which `Load` currently discards (`config.go:135`). The repo is one commit old and there's no `~/.config/tam/config.toml` on this machine.
- **`glyphs` key plus `TAM_GLYPHS`:** two places to set one value.
- **The `auto` heuristics (TERM, locale)** only switch to text where tam's other non-ASCII glyphs (`● ◐ ○ ⠋ ▸ ▾ ⚠ …`, `view.go:30, 52-74`) are already broken. They can't detect the case that actually misaligns a row: a font or terminal that draws `💻` one cell wide. tam's own locale also isn't the attached tmux client's (`#{client_utf8}` is per client).

**Evidence.** As cited. Here, `LANG=C.UTF-8`, `TERM=tmux-256color`, and the client reports `client_utf8=1`, so `auto` would pick emoji.
**Proposed change.** Drop `two_line_rows`: either reject it with a message naming `summary_lines`, or ignore it, and update `config_test.go:35,45,56`, `README.md:184` and `SPEC.md:255`. Keep one override for glyphs; the env var fits the stated reason, which is one config file shared by several terminals. Either keep the heuristics and describe them as "obviously non-UTF-8 setups", or drop them. `[ui] sort` is optional, since `s` already reaches `status`.

### S8. Testing gaps
**Problem.** Beyond S1, the plan doesn't cover:
- the cases in B1 and S3;
- `rowAt` with `offset > 0`, in grouped mode, or with the detail pane at the bottom or on the right;
- a stability test that checks every row's screen line, not just the cursor's;
- filter typing and the cursor;
- a session that disappears and returns in the next snapshot.

**Evidence.** §9.1 against the findings above; `rowAt` uses `listSize` and differs by detail layout (`model.go:889-902`).
**Proposed change.** Add those cases. In the stability test, render with a list too short for every row and compare the whole rendered list (`ansi.Strip`) across snapshots where statuses, activity, summary text and summary length change.

## Nits

- **§2.1:** at 60 columns line 1 is 61 cells, so `padLines` cuts one cell and the age shows as `  3` for `3m` (misleading rather than lost). The whole age disappears below 58 columns.
- **§2.2:** the snapshot sort is at `store.go:924`. A tmux poll sends a snapshot only when something changed (`store.go:769-785`). The table leaves out two more movers: a process-scan row is replaced by a file-backed row with a different key once the session file appears (`store.go:696-736`), and the brief drops in S3.
- **§3.2 vs §3.4:** the 40-column example ends `tests …`, but the rule (truncate to `w−6`, then `…`) gives `tests…`. Pick one.
- **§3.3:** dropping the location column also hides `▸`, which is the only on-row cue in follow mode (`SPEC-viewer.md` §7). Say so in §7's follow row.
- **§5.1 / §7:** add popup mode. A popup is where narrow layouts happen, and there `Enter` always jumps in place (`viewer.go:123-133`), so the marker means exactly "Enter switches to it". The own-session caveat applies only in viewer mode.
- **§6 / grouped mode:** `clampScroll` sets `offset = cursor` when moving up, so the group header above the first session in a group scrolls out of view (`view.go:193-195`, existing behaviour). With 1-line headers, the fix is easy to add: include the header when the cursor row comes right after one.
- **§2.1 / §3:** only line 1 of the cursor row is reversed (`view.go:349-351`). With 3–4 dim summary lines under every title, it's less obvious which summary belongs to the cursor. Consider marking the summary lines too, for example with a reversed indent cell.
- **§8.2:** also list `internal/config/config_test.go`, `SPEC.md` §6.1 and its config block, and `model_test.go`'s `TestLayoutWidths` summary assertion (`model_test.go:246-249`), which assumes a summary only at ≥ 100 columns.
