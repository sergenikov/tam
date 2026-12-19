# tam list layout: wrapped summaries, stable order, switch marker

Changes the sessions view (`SPEC.md` §6.1). Everything in `SPEC.md` and `SPEC-viewer.md` still holds unless this document says otherwise. The tmux view (`t`), the detail pane and the viewer picker are unchanged except where §7 says so.

**Status: implemented, then partly superseded by §13** (summaries left the list; rows are one line plus a blank line; switchable sessions sort first; follow mode removed). This version folds in the review (`SPEC-list-layout-review.md`) and the user's decisions; §12 lists what changed from the first draft and why.

## 1. Purpose

Three user requests about the main session list:
1. **Wrap the summary** under each title so the list is usable in a small or narrow window, instead of truncating it or hiding it.
2. **Keep rows still.** Sessions keep moving around; the user wants a static order.
3. **Mark sessions the user can switch into** with a terminal-looking emoji when the terminal can show it and a plain fallback otherwise. Other sessions render as they do now.

## 2. Behaviour before this change

### 2.1 Row layout
- `renderRow` built line 1 from fixed-width cells: status glyph (2 cells), title, project (14), branch (16), tmux location (12), age (4), joined by single spaces. Title got the rest, but never less than 8, so below about 61 columns line 1 was wider than the terminal and `padLines` cut its right end: at 60 columns line 1 was 61 cells and the age showed as `  3` for `3m`; below 58 columns the age disappeared entirely.
- The summary appeared in one of two ways, chosen by `[ui] two_line_rows` (default `auto` = width ≥ 100): a second line indented 3 and truncated to one line, or a summary column only when width ≥ 90. **Below 90 columns with `auto`, the summary wasn't shown at all.**
- Every row had the same height. Scrolling, paging and mouse hit-testing (`(y-top)/rowHeight`) depended on that. Group headers took a full row height.
- The cursor row reversed line 1 only.

### 2.2 What moved rows
The UI re-sorted on every snapshot. Snapshots arrive on session-file changes, transcript appends, and tmux polls that found a change. The default sort was status rank (waiting, working, idle, unknown), then `LastActivity` newest first, then key.

| Cause | Effect in the old default sort |
|---|---|
| Status flips (Claude Code rewrites its session file's `status` many times a minute while working) | The row jumped to another band. |
| `LastActivity` advancing (every transcript line and status write) | Working sessions reordered continuously; any active session moved to the top of its band. |
| New session | Inserted at the top of its band, pushing rows below it down. |
| Session ends | Rows below shifted up; if it was selected, the cursor jumped to the first row. |
| A session file that briefly failed to read or parse | The store dropped the session and re-added it on the next event: rows shifted up and back, and the cursor moved away for good. |
| A process-scan row replaced by a file-backed row (different key) once the session file appears | Only with `process_scan = true`. |
| tmux location change | Only in `tmux` sort and grouped mode. |

The cursor stayed on the same session across re-sorts, but the viewport didn't follow. A double-click compared row indexes, so a re-sort between the clicks could jump to a different session. `tam list` and `tam jump <n>` used the store's status order (sorted in `snapshot`, `store.go`).

### 2.3 Switchable sessions
A session has a jump target when the store mapped it to a pane (`Session.Tmux != nil`). The only cue was the tmux location column (`main:2.1` versus `—`, `▸` when the viewer shows that pane). Whether `Enter` would actually switch to it depends on more (`SPEC-viewer.md` §4.4): in viewer mode, targets in tam's own tmux session are refused, as are all targets when a pinned viewer is gone or another client shares tam's session.

## 3. Wrapped summaries and narrow layout

### 3.1 Row structure
A session row is line 1 plus exactly `summary_lines` summary lines (`[ui] summary_lines`, default 3):

```
G MM TITLE……………………………… PROJECT        BRANCH           LOC          AGE
     summary wrapped to the row width, word by word,
     at most summary_lines lines, the last ending in…
```
- `G`: status glyph (1 cell) and a space.
- `MM`: the switch marker cell, always 2 cells plus a space (§5). Two spaces when the session isn't switchable.
- Title starts at column 5; summary lines are indented 5 so they align under the title. Summary width is `max(1, w − 5)`.
- **Fixed height (review B1):** every session row is `1 + summary_lines` lines at every width, whatever its summary's length; a short summary is padded with blank lines. A summary arriving, being regenerated or changing length therefore never moves another row. The cost is blank lines under short summaries, mostly at wide widths (at ≤ 80 columns real summaries fill 3 lines).
- Group headers are one line (no padding line).
- The cursor row reverses line 1 and the first cell of each of its summary lines, so it's clear which summary belongs to the cursor.

### 3.2 Wrapping
- Text: `Session.Summary` with newlines and runs of whitespace collapsed to one space. Empty summary: `…`.
- `ansi.Wrap(text, w−5, "")` (`charmbracelet/x/ansi`): breaks at spaces (and after hyphens) and hard-breaks words longer than the width (file paths). Lines are trimmed of leading and trailing spaces.
- More than `summary_lines` lines: keep the first `summary_lines`; the last one ends in `…` (truncated to `w−6` first if it would otherwise overflow), e.g. `tests…`.
- Titles stay one line, truncated with `…`.
- `summary_lines = 0` gives one-line rows: no summary under the title, and the summary column at width ≥ 90 as before.

Measured on 20 real cached summaries (capped at 240 runes): at 60 columns 16 of 20 need 4 lines, so most are cut at 3; at 80 columns 18 of 20 take exactly 3; at 120 all take 2. The user chose 3 knowing this; `d` shows the whole summary.

### 3.3 Narrow widths: dropping columns
Line 1's fixed cells take 55 columns: prefix 5, project 14+1, branch 16+1, location 12+1, age 4+1. Columns drop in this order while the title would be narrower than 20 cells:
1. branch (frees 17),
2. project (frees 15),
3. tmux location (frees 13).

The decision depends only on the list width, so every row of a list has the same columns. Status glyph, marker, title and age never drop. Title and summary widths are clamped to at least 1 cell, and every rendered line is cut and padded to exactly the list width, so nothing overflows at any width.

| List width | Columns shown | Title width |
|---|---|---|
| ≥ 75 | all | width − 55 (120 → 65, 80 → 25) |
| 58–74 | no branch | width − 38 (60 → 22) |
| 43–57 | no branch, project | width − 23 (50 → 27) |
| < 43 | glyph, marker, title, age | width − 10 |

**Badges (review S4):** the badges (`[bg,sdk,no-transcript,no-summary] ⚠`, up to 35 cells) normally follow the title inside the title cell. When that would leave fewer than 12 cells of title text, they move to the start of the first summary line (plain, dim) instead, so the title stays readable. With `summary_lines = 0` they stay on line 1 as before.

The detail pane (`d`) still shows project, branch and the tmux location in full. When the location column is dropped, the `▸` viewer marker isn't shown in that row (the header still names where the viewer is).

### 3.4 Example renders
120 columns, emoji marker, viewer on `main:2.1`:
```
⠋ 💻 Refactor auth middleware                                          api-gateway    feat/auth        ▸main:2.1      3m
     Rewriting token validation to use the new JWKS cache, then running the gateway integration tests against the
     staging identity provider.

◐ 💻 Waiting: approve Bash                                             infra          main             ops:0.0       12s
     Running the migration dry-run; waiting for approval to execute the Bash command.


○    Fix flaky upload test                                             mv-ui          fix/upload       —              1h
     Added retries around the upload mock and re-ran the suite.


```
60 columns (branch dropped):
```
⠋ 💻 Refactor auth middlew… api-gateway    ▸main:2.1      3m
     Rewriting token validation to use the new JWKS cache,
     then running the gateway integration tests against the
     staging identity provider.
◐ 💻 Waiting: approve Bash  infra          ops:0.0       12s
     Running the migration dry-run; waiting for approval to
     execute the Bash command.

○    Fix flaky upload test  mv-ui          —              1h
     Added retries around the upload mock and re-ran the
     suite.

```
40 columns (only glyph, marker, title and age; summary cut at 3 lines):
```
⠋ 💻 Refactor auth middleware         3m
     Rewriting token validation to use
     the new JWKS cache, then running
     the gateway integration tests…
```
Text mode: identical, with `>_` in place of `💻`.

## 4. Stable order

### 4.1 Default sort `started`
The default sort is **`started`: oldest session first, by `Session.StartedAt`; a zero start time sorts after all others; ties by key.** New sessions are appended at the bottom.

A start time never changes, so in this order a row moves only when a session **above it ends** (it shifts up by one). Status flips, activity, summaries, tmux polls and new sessions never move existing rows, and restarting tam gives the same order.

**Waiting sessions stay in place** (user decision): they are not pinned to the top. They stay highlighted (attention colour, `Waiting:` title), the header counts them (`1 waiting`), and `s` switches to the `status` sort.

### 4.2 Sort key
`Session.StartedAt` as it is (review S5: no separate `Since` field). On this machine every live session file's `startedAt` is within 0.2–2.1 s of the process start time, including sessions that had `/clear` or `/resume`; and when `procStart` is absent, `startedAt` is part of the session key anyway. `state.StartedBefore` is the comparison; `state.SortStarted` sorts with it.

### 4.3 `s`, the other sorts, and the CLI
`s` cycles **started → status → activity → project → tmux → started**. `status` (waiting, working, idle, then newest activity; `state.SortStatus`) and `activity` stay dynamic by design. `project` and `tmux` break ties by start time instead of activity, so they're stable too (a row moves only when its project or tmux location changes). The `s` choice lasts for the tam process.

There is no `[ui] sort` key (review S7: `s` already reaches `status`).

**`tam list` and `tam jump <n>` use the same `started` order** (user decision): the store's snapshot is sorted with `SortStarted`, so `tam jump 2` targets row 2 of the TUI list, as long as the list shows background sessions and has no filter or grouping.

### 4.4 Keeping the cursor and the screen still
On every `rebuild` (snapshots, filter keystrokes, `s`, `o`, `b`, `t`, `esc`):
1. **Selection:** the cursor stays on its session.
2. **Selected session ended** (review S3): only when its key is gone from the snapshot itself, the cursor takes the row now at the same index (clamped to the last row; a group header is skipped downward, else upward). The ended session's key is remembered until the next explicit move (key, click, wheel); if it reappears in a later snapshot, the cursor goes back to it. When the session is still in the snapshot but filtered out or hidden (`b`), the cursor goes to the first row, as before.
3. **Screen position** (review S2, approximate rule): if the cursor row was on screen, its screen line before the rebuild is recorded, and afterwards the offset is set so the cursor row lands on the closest line at or above that one that whole rows allow; then the normal clamps apply (cursor fully visible, no blank space at the bottom while rows are hidden above). With fixed row heights this keeps the cursor exactly in place in the dynamic sorts unless it's near the bottom of the list; in `started` order it's nearly a no-op.
4. **Explicit moves** scroll minimally. Moving up onto the first session of a group also shows the group's header.

A double-click compares the session key, not the row index; in the tmux view it compares indexes.

**Store (review S3, optional part, done):** a known session whose file fails to read or parse (e.g. a partial write) is kept as it was; it's dropped only when the file is gone or the liveness sweep finds its process dead. This removes the brief drop-and-return at its source.

## 5. Switch marker

### 5.1 Which sessions (user decision)
The marker means **"`Enter` will switch to this session from where tam runs"**, not merely "has a tmux pane". It's derived from the same decision `Enter` makes (`ui.Model.switchable`, built on `tmux.Decider`, the per-snapshot half of `tmux.Decide`), evaluated on the current snapshot:

| Where tam runs | Marked |
|---|---|
| Popup (`--popup`, or `TMUX` without `TMUX_PANE`), viewer mode off (`v` → `x`, `--viewer off`, `mode = "off"`), tmux unsupported | every session with a pane (Enter jumps in place) |
| Viewer mode, a viewer is chosen | sessions `Decide` would switch (`viewer-switch`) or move the viewer to (`viewer-handover`); **not** sessions only in tam's own tmux session |
| Viewer mode, no viewer at all | with `on_no_viewer = launch` (opens a terminal there, or jumps in place without a launch command) or `inplace`: every session with a pane except those in tam's own session; with `message`: none. While a launched terminal is being adopted, sessions are marked (Enter retargets the launch); while a viewer is moving servers, none are. |
| Viewer mode, pinned viewer missing or showing tam, or another client shares tam's session | none (Enter refuses) |

Sessions outside tmux and sessions Enter would refuse render as before (two spaces in the marker cell). The marker updates with each snapshot and with viewer changes (`v`, pin, launch).

### 5.2 Glyphs
| Mode | Glyph | Width | Why |
|---|---|---|---|
| `emoji` | `💻` U+1F4BB personal computer | 2 | Emoji presentation by default (no variation selector) and East Asian Width "W", so terminals, tmux and Go's width libraries agree. |
| `text` | `>_` (ASCII) | 2 | Reads as a shell prompt; same width as the emoji, so layout is identical in both modes. |

Rejected: `🖥️` and `⌨` need a variation selector (U+FE0F); `🖥️` is 2 cells to `x/ansi` and `lipgloss` but 1 to `go-runewidth`, and terminals disagree the same way. The marker is rendered unstyled; the cursor row's reverse video covers it.

### 5.3 Choosing the mode (review S7: one override)
- `TAM_GLYPHS=emoji|text` overrides (one config file is often shared by terminals with different fonts). An invalid value is ignored with a debug-log line. There's no config key.
- Otherwise `text` in obviously non-UTF-8 setups: `TERM` is `dumb` or `linux` or starts with `vt` or `cons`, or the first non-empty of `LC_ALL`, `LC_CTYPE`, `LANG` doesn't contain `UTF-8`/`utf8` (or all are empty). Else `emoji`. These heuristics only catch setups where tam's other non-ASCII glyphs are already broken; they can't detect a font that draws `💻` one cell wide, which is what `TAM_GLYPHS=text` is for (the README says so).
- Detection runs once at startup in `cmd/tam` (`glyphMode`) and is passed as `ui.Options.Glyphs`, so the UI package reads no environment.

### 5.4 Width and hit-testing
Every width calculation goes through `ansi.StringWidth`/`ansi.Truncate`, so the 2-cell marker is accounted for; it's part of the fixed 5-cell prefix and never truncated. Mouse hit-testing uses only the x coordinate to reject clicks on the detail pane, so the marker's width doesn't affect clicks.

## 6. Scrolling and the mouse

- Row heights: session rows `1 + summary_lines`, group headers 1. `offset` stays a row index. Visible rows: whole rows from `offset` while they fit in the list height; a single row taller than the list (tiny window) is drawn clipped.
- `clampScroll`: if the cursor is above `offset`, `offset = cursor` (or the group header right above it, when both fit); while the rows from `offset` through the cursor don't fit, `offset++`; then `offset ≤ maxOffset`, the smallest index whose rows to the end fit, so there's no blank space at the bottom while rows are hidden above.
- `pageSize`: rows fully visible from the current offset (at least 1).
- `rowAt` walks the visible rows accumulating heights: a click on any line of a row (title or summary) selects it; a click on a group header or below the last row does nothing. Wheel moves by one row.
- `needsSpinner` and `syncVisible` use the same visible range, so the store's on-screen priority for summaries still covers exactly the rows drawn.

## 7. Interaction with existing features

| Feature | Behaviour |
|---|---|
| Grouping `o` | Groups alphabetical by tmux session name, "not in tmux" last; within a group, the current sort. Header is one line. A new tmux session's group is inserted alphabetically, shifting the groups below; accepted. |
| Filter `/` | Order within matches follows the sort. A summary arriving can still make a row match or stop matching. The cursor goes to the first match when its session is filtered out. |
| Details `d` | Wrapping and column dropping use the list width, so with the pane on the right (≥ 140 columns, list 55%) rows wrap narrower; with the pane at the bottom the list is shorter. In a terminal too short for a bottom pane (fewer than 2 lines left for it) the pane isn't drawn; this also fixes a panic found by the new size sweep. |
| tmux view `t` | Unchanged: one line per item, no marker. |
| Viewer marker `▸` | In the location column; not shown when that column is dropped. In follow mode it's the only on-row cue for where the viewer is, so at < 43 columns use the header. |
| Spinner | Unchanged; uses the visible range. |
| Follow mode | Unchanged: a re-sort or rebuild isn't an explicit move and doesn't trigger follow. |
| Help `?` | Glyph line includes the marker in the active mode: `💻 Enter switches to it`. `s` reads `cycle sort: started / status / activity / project / tmux`. |
| Header | `sort: started` by default. |

## 8. Config, code and README

### 8.1 Config
```toml
[ui]
summary_lines = 3                # wrapped summary lines under each title (0–10); 0 = one-line rows
```
- Out of range is a validation error.
- `two_line_rows` is removed. A config that still sets it fails to load with a message naming `summary_lines` (detected with `toml.MetaData.IsDefined`); there's no compatibility mapping (review S7).
- `TAM_GLYPHS` (environment only) picks the marker glyph (§5.3).

### 8.2 Code
- `internal/state`: `StartedBefore`, `SortStarted` (used for snapshots, hence `tam list`/`tam jump`), `SortStatus` (renamed from `SortDefault`); `readSessionFile` keeps a known session on a read/parse error.
- `internal/tmux/viewer.go`: `Decider` / `NewDecider`; `Decide` delegates to it.
- `internal/ui/model.go`: `sortStarted` first; `Options.SummaryLines`, `Options.Glyphs` (replacing `TwoLine`); `restoreSelection` (§4.4); `lostKey`; double-click by key; `pageSize`, `rowAt` by walking rows.
- `internal/ui/view.go`: `layout` (column dropping), `renderRow` returns `1 + summary_lines` lines of exactly the list width, `wrapSummary`, badge placement, marker cell, row-walking `visibleRange`/`clampScroll`/`maxOffset`/`offsetFor`.
- `internal/ui/viewer.go`: `switchable` (§5.1).
- `cmd/tam/main.go`: `glyphMode`; passes `SummaryLines` and `Glyphs`.
- `internal/config`: `UI.SummaryLines`, `two_line_rows` rejection.
- Docs: README (list section, keys, config), `SPEC.md` §6.1 and its config block point here.

## 9. Testing

### 9.1 Unit
- **Default order:** `started` is a, b, c, d regardless of status and activity; `SortStarted` puts zero start times last and breaks ties by key; the store's snapshot is oldest first.
- **Rows stay put:** a list too short for every row; snapshots flip statuses, change activity, change summary text and length (empty, 1 line, over the cap) and add a tmux location: the order, the cursor's session, the offset and every visible row's screen line are unchanged, and each line holds the expected row. A new session is appended last with the same checks.
- **Session ends:** the selected session disappears → cursor on the row now at its index, and back on it when it returns; after an explicit move a returning session doesn't take the cursor; the last row ends → new last row; a session above ends → cursor keeps its session.
- **Filter:** the selected session filtered out → first match; still matching → stays.
- **Store:** a known session file that fails to parse keeps the session; a removed file drops it.
- **Sort cycle:** started → status → activity → project → tmux → started; `project` and `tmux` ties by start time.
- **Screen position in a dynamic sort:** in `status` sort, a snapshot moves the selected session from index 5 to 7; it stays on screen line 16.
- **Wrapping:** the 137-character example at summary widths 35/55/75/115 gives 3 (cut)/3/2/2 lines; empty → `…`; whitespace collapsed; a 50-character word hard-broken with `…` on the last line; width 1.
- **Column dropping:** title width and columns at 120, 75, 74, 60, 58, 57, 50, 43, 42, 40; `▸main:2.1` at 120/60/50, absent at 40.
- **Row renderer (review S1):** for every width 1–200, both glyph modes, selected and not, a badge-heavy session included: exactly `1 + summary_lines` lines, each exactly the list width, line 1 ending with the age from 11 columns up. Badges move to the summary at 60 columns and stay on line 1 at 120.
- **View sweep:** widths 1–200, heights 3/5/12/30, detail pane on and off, both glyph modes: no panic, exactly `height` lines, none wider than the terminal. Summary under the title at 40/60/80/120; `summary_lines = 0` gives one-line rows with the summary column only from 90.
- **Marker:** `💻`/`>_` at cell offset 2 for switchable rows, two spaces otherwise, titles aligned at column 5. Marker semantics for: viewer switch and handover; own session (also with launch configured); popup and viewer off (own-session rows marked); no viewer with `launch`, `inplace`, `message`; stale pin; shared session; launch and handover pending.
- **Scrolling (grouped, headers 1 line, rows 4):** `j` through every row keeps the cursor fully visible with no blank space at the bottom; `G`, `g g` (header visible); `k` onto a group's first session shows its header; `pgdown` moves by the visible row count.
- **Mouse:** click on the second summary line of row 2; below the last row; with `offset > 0`; grouped (header click ignored); detail pane at the bottom and on the right; a double-click where a re-sort puts a different session under the second click doesn't jump, two clicks on the same session do.
- **Config:** `summary_lines` default, override, range; `two_line_rows` rejected with a message naming `summary_lines`.
- **Glyph detection:** UTF-8 locales → emoji; `TERM=linux`/`vt100` → text; `LANG=C`, no locale, `LC_ALL=C` over a UTF-8 `LANG` → text; `TAM_GLYPHS` overrides both ways; invalid `TAM_GLYPHS` ignored.

### 9.2 Manual
1. Windows Terminal + WSL, tam in its own tmux session (`tmux new -A -s tam bin/tam`): `💻` on switchable sessions, aligned columns, the cursor row's reverse video intact across the emoji.
2. Watch the list for a few minutes with several sessions working: rows don't move; a new `claude` in tmux appears at the bottom; ending a session above the cursor shifts rows up by one and the cursor stays on its session.
3. Resize the pane to 120, 80, 60, 45, 35 columns: columns drop in order, summaries wrap, no line overflows.
4. `s` through all modes; in `status` the cursor's row stays on its screen line while others move.
5. `TAM_GLYPHS=text bin/tam`: `>_` marker. With `LANG=C`: text marker chosen automatically.
6. Mouse: click a summary line, double-click to jump, wheel; with `d` open at 160 and 100 columns.
7. `o`, `/`, `d`, `t` each still work, and the `▸` marker follows the viewer.
8. Run tam inside your work session (e.g. session `0`): sessions in `0` lose the marker; in `--popup` they have it.

## 10. Acceptance criteria
1. At 60 columns every row shows the status glyph, marker, a readable title, the location and age, and its summary wrapped on up to 3 lines; nothing overflows at any width.
2. In the default order, rows move only when a session above them ends; new sessions appear at the bottom; **a summary changing length never moves another row.**
3. `s` still reaches the `status` and `activity` sorts; in every sort the cursor stays on its session, and on its screen line when whole rows allow.
4. Sessions `Enter` would switch to show `💻` (or `>_`); others look as before apart from the shared indent.
5. Column alignment and mouse selection are correct in both glyph modes.
6. All tests pass; `make lint` is clean.

## 11. Decisions (formerly open questions)
- **Waiting sessions** stay in place in the default order (no pinning).
- **`tam list` / `tam jump <n>`** use the `started` order, so `tam jump 2` is row 2.
- **Marker meaning:** "Enter will switch to it from where tam runs" (§5.1). The earlier remark "I can't tell which sessions have a terminal attached" could also mean "a tmux client currently shows this session" (`session_attached`); that signal isn't shown in the list.
- **`summary_lines` default 3**, accepting that most summaries are cut at ≤ 60 columns (§3.2).

## 12. Changes from the first draft
- **B1:** fixed row height `1 + summary_lines` with blank padding replaced variable heights; most of the variable-height machinery went away (only group headers differ).
- **S1:** the row renderer is tested directly for exact widths; a 1–200 width sweep through `View()`; widths clamped to ≥ 1.
- **S2:** the screen-position rule is explicitly approximate (§4.4 step 3).
- **S3:** the same-index rule applies only to sessions gone from the snapshot, the vanished key is remembered, and the store no longer drops sessions on transient read errors.
- **S4:** badges move to the summary when they'd squeeze the title under 12 cells; column dropping depends on the list width only, so columns stay aligned.
- **S5:** `StartedAt` instead of a new `Since` field.
- **S6:** resolved by the user: 3 lines.
- **S7:** no `[ui] sort`, no `[ui] glyphs` (environment `TAM_GLYPHS` only), no `two_line_rows` shim (rejected with a message).
- **S8:** tests added for the cases listed (§9.1).
- **Marker meaning** changed from "has a tmux pane" to "Enter will switch to it" (user decision), including popup mode (review nit).
- **Nits:** §2 corrections; `tests…` truncation; `▸` hidden with the location column noted under follow mode; group header kept visible when moving up; cursor's summary lines marked with a reversed first cell.
- **Not built:** the review's optional width-dependent reservation `min(summary_lines, ceil(240/(w−5)) + 1)`; it only differs from 3 at widths above ~245 columns.

## 13. Follow-up (2026-12-18, user requests after using it)

The user asked for four more changes; they override §3, §4.1, §5 and §8 where they conflict.

- **Switchable sessions first.** After the chosen sort, sessions the marker would mark (`switchable()`, §5.1) move above the rest, each part keeping the sort's order. This applies to every sort mode and within groups. Rows now also move when a session becomes or stops being switchable (a viewer attaching or leaving, a pane appearing); the list is rebuilt on every snapshot and when the viewer picker pins, sets auto or turns the viewer off. `tam list` and `tam jump <n>` (no viewer context) use "in tmux" instead (`state.SortTmuxFirst`), which equals the list whenever tam jumps in place.
- **Row content: folder, branch, short description.** A row is: status glyph, marker, project (folder), branch, title, tmux location, age. The summary (long description) is no longer in the list; the detail pane (`d`) still shows it. `[ui] summary_lines` and the `[ui]` section are gone (an old key is ignored like any unknown key). Badges follow the title while it keeps 12 cells, else they're left out.
- **A blank line between sessions.** Every session row is 2 lines: the row and a blank line (group headers stay 1 line), so the fixed-height rules of §3/§6 still hold.
- **Narrow widths:** columns drop while the title would be under 20 cells, now in the order tmux location, branch, project (folder and branch were asked to lead the row). Thresholds: all columns from 75, no location from 62, project only from 45.
- **Switching only on Enter.** Follow mode (`SPEC-viewer.md` §7: `f`, `--follow`, `[viewer] follow`, `follow_debounce`) is removed. Moving the cursor or a single click never switches; `Enter`, `i` and a double-click do.
