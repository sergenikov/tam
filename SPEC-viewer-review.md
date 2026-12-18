# Review of SPEC-viewer.md

Reviewed against SPEC.md, README.md, PROGRESS.md and the code in `internal/tmux`, `internal/ui`, `internal/state`, `internal/config`, `cmd/tam`. tmux claims were checked on tmux 3.4 with isolated servers under the scratchpad (`outer` hosting real clients of `inner` and `inner2`); all three were killed afterwards and the default server was never touched.

Claims in §2 that I re-ran and that hold: `switch-client -c <tty> -t %pane` sets session, window and pane and leaves other-session clients alone; `-c pts/N` works; two clients on one session move together; `detach-client -t <tty> -E` keeps tty and pid; missing client gives exit 1 and `can't find client: <tty>`; the combined `list-panes \; list-clients` exec works and `#{pane_id}` resolves in `list-clients`; a read-only client can be switched; popups have `TMUX` but no `TMUX_PANE`. Not re-run: zoom, copy mode, `client_activity`, `wt.exe`.

## Blockers

### B1. On this user's likely layout the feature does nothing, and doesn't say why
**Problem.** "tam's own clients" are all clients on the session containing tam's pane (§1), and targets in that session are refused (§4.3). PROGRESS.md shows the user's Claude sessions in session `0` (`0:2.0`), and tam has so far been run from there. If the user opens a second terminal and runs `tmux attach`, it attaches to the same session, so it's excluded as a candidate. `Enter` then falls to `on_no_viewer = launch` with an empty `launch`, which is `inplace`: the same behaviour the user complained about, with the footer `no viewer client — jumped here` while a second terminal is visibly attached. Even with a viewer on another session, every target in session `0` is refused.
**Evidence.** §1, §3.3, §4.3, §5 read together; PROGRESS.md "Verified results"; two clients on one session confirmed to move together.
**Proposed change.**
- Say in §1 that viewer mode needs tam outside the work session, and make that the first README step (`tmux new -s tam tam`, or tam in a plain terminal).
- Distinguish "no clients" from "only clients sharing tam's session". For the second: header `viewer: none (pts/3 shares tam's session)` and a footer message naming the fix, not `no viewer client`.
- Consider supporting grouped sessions as the tmux-native answer (see B2): a viewer attached with `tmux new-session -t <work>` shares windows with tam's session but has its own current window, so nothing needs refusing.

### B2. A bare `%pane` target can pull the viewer into tam's own session
**Problem.** §4.1 targets `%pane` only, and §3.2 says linked windows "aren't handled". When a window is linked into several sessions (grouped sessions, `link-window`), tmux picks the session itself. It can pick tam's session, which switches tam's terminal too. `InOwnSession` can't catch it because `ParsePanes` keeps one session per pane id.
**Evidence.** Sessions `tam` and `g` grouped, viewer on `other`, tam's client on `tam`. After a keypress on tam's client, `switch-client -c <viewer> -t %5` put **both** clients on `tam` at `@4 %5`. With the viewer already on `g`, the same command stayed in `g`. A qualified target `switch-client -c <viewer> -t '$3:@2.%3'` landed in `g` and left `tam` alone; `attach-session -t '$3:@4.%5'` also works.
**Proposed change.** Keep every (session, window) link per pane instead of deduplicating them away (or add a `Sessions []string` per window). Build the target as `<session_id>:<window_id>.<pane_id>` with the session chosen in this order: the viewer's current session if it holds the window; else any session holding it that isn't tam's own; refuse (§4.3) only when tam's session is the only one. Use the same target form for handover and launch. Add an integration case with a grouped session.

### B3. The launch path bypasses the own-session refusal
**Problem.** §5 launches `attach-session -t {target}` without the §4.3 check. If tam is in tmux and the target is in tam's session, the new terminal attaches to that session and changes its current window, so tam's terminal switches away. The adopted client is then one of "tam's own clients" and stops being a candidate on the next snapshot, so the next `Enter` launches again.
**Evidence.** tam's client on `work` at `@0`; a new client running `attach-session -t %2` (in `@1`) moved tam's client to `@1 %2`.
**Proposed change.** Apply §4.3 before §5: an own-session target never launches. Order the checks explicitly in §4.4: resolve target, own-session check, choose viewer, then `on_no_viewer`.

### B4. A stale pin plus `launch` opens a new terminal on every `Enter`
**Problem.** §3.4 rule 1: a pinned tty that isn't attached means no viewer, with no fallback. §9 then applies `on_no_viewer`, so `launch` runs. §5.2 records the adopted client as "last used", which rule 1 outranks, so the pin still reports no viewer and the next `Enter` launches again. The §4.4 retry path reaches the same loop.
**Evidence.** §3.4, §5.2, §9 ("Pinned tty not attached") read together.
**Proposed change.** Pick one: a missing pin never launches (message only), or adoption replaces the pin for the rest of the run. State it in §3.4 and add a UI test.

## Should-fix

### S1. A failed handover loses the viewer silently
**Problem.** `detach-client -E` returns 0 before the new client attaches. If the attach fails, tam sees success, the viewer is detached from everything, and §4.4's immediate `RefreshTmux` shows `viewer: none` or picks a different client.
**Evidence.** Handover to a nonexistent pane: `detach-client` rc=0; afterwards neither server listed the tty and the terminal showed `can't find pane: %99` at a shell prompt. On a successful handover the client appeared on the target server within the same call's return, but that isn't guaranteed.
**Proposed change.** After a handover, poll the target server for that tty (reuse the §5.2 adoption loop, about 2 s). Hold the viewer choice during the poll; on timeout show `viewer pts/N didn't reach <socket>`.

### S2. The documented handover side effect is inaccurate
**Problem.** §4.2 says that after a handover, detaching makes the terminal exit. That happens only when tmux was the terminal's top-level command.
**Evidence.** Viewer started as `tmux attach` from an interactive `sh`: after the handover and a later detach, the pane showed `[detached (from session x)]` and the shell prompt; the pane was alive.
**Proposed change.** Reword: the client leaves the old server for good; detaching returns to whatever started tmux (a shell, or the terminal closes if tmux was its command). Fix manual test 7 to match.

### S3. Follow mode skips real moves because it trusts a stale snapshot
**Problem.** §7 skips when "the viewer already shows that pane" per the snapshot, uses no pre-jump refresh, and doesn't say whether a follow switch refreshes afterwards. The poll interval is 2 s. Cursor A to B (switch), then back to A within 2 s: the snapshot still says the viewer is on A, so the move is skipped and the viewer stays on B.
**Evidence.** §7 against `Tmux.PollInterval` default of 2 s in `internal/config/config.go`.
**Proposed change.** Keep the viewer's expected pane in the model, updated on every successful switch, and compare against that; also call `RefreshTmux()` after a follow switch.

### S4. `InPopup` is also true under `run-shell`, and `tam jump --viewer` has no own-session knowledge there
**Problem.** §3.2 infers a popup from `TMUX` set and `TMUX_PANE` unset. That's also the environment of `run-shell`, the usual way to call `tam jump` from a binding. §6 doesn't say what `tam jump --viewer auto` does then: with no own pane, the client that pressed the key is a candidate and wins if it's newest.
**Evidence.** `run-shell` directly and from a `bind-key`: `TMUX=<socket>,…`, `TMUX_PANE` empty.
**Proposed change.** Rename the field to something like `NoOwnPane`. For `tam jump --viewer auto` in that state, either require an explicit tty or add `--self '#{client_name}'` (`run-shell` expands formats) to exclude the caller. Add the row to the §6 table.

### S5. Whether "select" means `Enter` or the cursor is a user decision the spec makes silently
**Problem.** The request says sessions "should also become active when I select them from tam". The spec reads "select" as `Enter` and puts cursor-following behind an off-by-default toggle. Both readings are plausible.
**Evidence.** User request against §7.
**Proposed change.** List it in §13 as a question for the user. Note the cost of follow being on by default: every rest of the cursor changes the target session's current window for all its clients and unzooms windows.

### S6. Pins by tty in config, and pinning tam's own client
**Problem.** `[viewer] client = "/dev/pts/7"` persists a value the kernel reassigns; after a restart it points at an arbitrary terminal. Rule 1 also doesn't exclude tam's own clients, so a pin can select tam's own terminal. Pin input isn't normalised (`pts/7` and `/dev/pts/7`).
**Evidence.** §3.4 rule 1, §3.5, §6.3.
**Proposed change.** Drop the config key and keep `--viewer <tty>` and the picker; reject or ignore a pin that is one of tam's own clients; normalise to `/dev/…` before comparing.

### S7. Launch template: quoting and WSL details
**Problem.**
- `{attach_sh}` is shell-quoted, but the macOS example embeds it in an AppleScript string, where `"` and `\` in a socket path end the string. Socket paths come from other processes' `TMUX` environment and from config.
- A `;` in a socket path splits the `wt.exe` command line.
- The WSL example hardcodes `-d Ubuntu`; `$WSL_DISTRO_NAME` holds the real name.
- Substitution order isn't specified; a socket path containing `{target}` would be substituted twice.
- `Setsid` doesn't exist on Windows, and `make cross` is an acceptance criterion.
**Evidence.** §5.1 examples; `shellQuote` in `internal/tmux/jump.go`; `internal/summarize/pgroup_unix.go` and `pgroup_windows.go` as the existing build-tag pattern.
**Proposed change.** Substitute in one pass. Refuse to launch when the socket path has characters outside a safe set (same set as `shellQuote`), with a footer message. Add `{distro}` (from `WSL_DISTRO_NAME`) or drop `-d` from the example. Put process detachment in a `_unix.go`/`_windows.go` pair.

### S8. Testing gaps
**Problem.** The plan has no case for B2 (grouped sessions), B3 (launch into own session), B4 (stale pin plus launch), S1 (failed handover) or S3 (follow back-and-forth within one poll interval). Integration case 3 only asserts a predicate, not that tam's client stays put. Case 7's `new-window` element leaves the socket unquoted.
**Evidence.** §11 against the findings above. The harness itself is feasible: real clients in outer panes worked here without a display.
**Proposed change.** Add those cases. In every switch test, assert the "own" client's session, window and pane are unchanged. In case 7 use `{attach_sh}`.

## Nits

- **§3.1:** `client_name` and `client_tty` return the same value; one is enough. `client_created` has one-second resolution, so the tty tie-break is the common case for terminals opened together, not a rarity.
- **§8.1:** run the viewer's session name through `textutil.Sanitize` like pane rows. tmux already escapes control characters (`rename-session` with ESC and tab listed as literal `\033` and `\t`), so this is consistency only.
- **§6.2:** say what `--viewer` together with `--popup` does (error, or ignored).
- **§4.4:** after a successful switch nothing on tam's screen changes except a header segment; a footer note `pts/7 → work:2.1` would confirm it. Keyboard focus stays in tam's terminal; §13 mentions this, the README should too.
- **§10:** `PaneLister.Snapshot` in `internal/ui/model.go` takes a socket list; say the UI passes every socket from the current snapshot for the pre-jump refresh.
- **§5.2:** "launcher exits non-zero" and "executable not found" are different errors (`Wait` and `Start`); name both.
- **§12.7:** client fields in `sameSnapshot` include width and height, so a viewer resize produces a UI snapshot. Harmless, but drop the two fields if the picker can read them on demand.
- **§6.1:** `i`, `v`, `f` are free in the current key map (checked `internal/ui/model.go`); `a`, `x`, `n` are only used inside the picker.
