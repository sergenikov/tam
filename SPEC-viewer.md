# tam viewer mode: specification

Extends `SPEC.md` §6.5 (jump behaviour). Everything in `SPEC.md` still holds unless this document says otherwise. Revised after `SPEC-viewer-review.md`; see "Review disposition" at the end.

## 1. Purpose

Today `Enter` replaces what tam's own terminal shows: inside tmux it runs `switch-client -t %pane` on tam's client, and outside tmux it suspends tam and attaches in tam's terminal. Viewer mode keeps tam permanently visible and drives a **different** tmux client instead, the **viewer**: a terminal the user keeps open next to tam. Selecting a session makes its tmux session, window and pane the viewer's current (active) ones.

Terms:
- **Viewer:** an attached tmux client, other than tam's own, that tam switches. Identified by its client name (`client_name`, the tty for ordinary clients, e.g. `/dev/pts/7`).
- **tam's window:** the window containing tam's pane (`$TMUX_PANE`) on tam's server (`$TMUX`).
- **tam's own clients:** clients on tam's server whose current window is tam's window, i.e. every terminal that currently shows tam. Two clients on one (non-grouped) session always share the current window, so this includes any other terminal attached to tam's session.
- **tam's own sessions:** the current sessions of tam's own clients. If no client shows tam's window, every session that contains tam's window. Empty when tam runs outside tmux.
- **In-place jump:** today's behaviour (switch tam's own client, or attach in tam's terminal), unchanged.

**Viewer mode needs tam outside the sessions it switches to.** A switch to a window of a session changes that session's current window for every client on it, so a target in tam's own session can't be shown elsewhere without moving tam's terminal too (§4.3). The user's Claude sessions typically all live in one session (`0`), so tam must not run inside it. Supported setups (README documents both, setup 2 first):
1. tam in its own tmux session: `tmux new -A -s tam tam` in one terminal; the viewer is another terminal attached to the work session (`tmux attach -t 0`).
2. tam in a plain terminal (no tmux); the viewer is another terminal attached to tmux.

tam still never creates, renames or kills tmux sessions, windows or panes. The one new side effect outside tmux is the optional terminal launch (§5), which runs a command the user configured.

## 2. Verified tmux behaviour

Checked on **tmux 3.4** (this machine, WSL2, 2026-12-18) against isolated servers (`-S <scratch>/inner`, `inner2`) whose clients were real: `tmux attach` running in panes of a separate isolated `outer` server. Re-run independently by the reviewer except where noted. tam's design relies on these facts:

| Fact | Result |
|---|---|
| `switch-client -c <client> -t %pane` | The client's current session, the session's active window and the window's active pane all become the target. Other clients on other sessions are untouched. `-c pts/17` (without `/dev/`) also works; a pid does not. |
| Two clients on the same session, one is switched to another window | **Both** clients show the new window (the active window belongs to the session, not the client). |
| Window linked into several sessions (grouped sessions, `link-window`), target `%pane` | tmux picks the session itself and can pick tam's session, moving tam's client too. A qualified target `<session_id>:<window_id>.<pane_id>` (e.g. `$3:@2.%3`) lands in that session. `attach-session -t '$3:@4.%5'` works too. |
| `list-panes -a` with grouped sessions | One row per (session, pane): a shared pane appears once per session that holds its window. |
| Target pane is not the zoomed pane of a zoomed window | The switch unzooms the window. Target is the zoomed pane: stays zoomed. (Not re-run.) |
| `attach-session -t <target>` | Attaches with the session, window and pane all selected. No `;`-chained `select-window`/`select-pane` needed. |
| `detach-client -t <client> -E "<cmd>"` | The client process is replaced by `<cmd>` (run through a shell). The new client on the other server has the **same tty and the same pid**. The original server keeps running. `detach-client` returns 0 before `<cmd>` runs, so a failing `<cmd>` (e.g. `can't find pane`) leaves the terminal at whatever started tmux, attached to nothing. |
| Missing client / pane | Exit 1, stderr `can't find client: <tty>` / `can't find pane: %N`. |
| Viewer has a popup open | The switch succeeds; the popup stays on top of the new session. `client_flags` doesn't reveal popups. |
| Viewer's pane in copy mode or tree mode (`choose-tree`) | The switch succeeds; the old pane stays in its mode. A target pane in copy mode stays in copy mode. (Not re-run.) |
| `list-panes -a -F … \; list-clients -F …` in one exec | Works; output is the two lists concatenated. `#{window_index}`, `#{pane_id}`, `#{pane_index}` and `#{session_id}` resolve in `list-clients` to the client's current ones. Client polling costs no extra exec. |
| `client_name` vs `client_tty` | Same value for ordinary clients; tam reads `client_name` only (it's what `-c`/`-t` take). |
| `client_created` | Unix seconds, so terminals opened in the same second tie. |
| `client_activity` | Not a "last used" signal. Not used. |
| Popups and `run-shell` | `TMUX` is set, `TMUX_PANE` is not, in both. `display-popup` doesn't expand formats in its command or `-e`; `run-shell` does. |
| `display-message -c <client> -d 2000 "<text>"` | Shows the text on that client only. |

## 3. Client discovery

### 3.1 Polling
`Client.ListPanes` becomes `Client.ListServer`: one exec per server per refresh, as today, running
`list-panes -a -F 'P\t<pane fields>' \; list-clients -F 'C\t<client fields>'`
(`\;` is its own argv element). Lines are routed by their `P`/`C` prefix; unprefixed lines are read as pane rows. Client fields: `client_name, client_session, session_id, window_id, window_index, pane_id, pane_index, client_pid, client_created, client_control_mode, client_readonly`.

```go
type ClientInfo struct {
    Socket, Name, SessionName, SessionID, WindowID, PaneID string // PaneID: active pane of the client's current window
    WindowIndex, PaneIndex, PID int
    Created              int64 // unix seconds
    ControlMode, ReadOnly bool
}
type WinLink struct{ SessionID, SessionName, WindowID string } // one per (session, window)
```
`Server` gains `Clients []ClientInfo` and `Links []WinLink` (sorted, from every pane row before deduplication). `Panes` stays deduplicated as today. `state.sameSnapshot` compares clients and links too, so a viewer moving or detaching produces a new UI snapshot. Client size isn't read, so resizing a viewer doesn't.

### 3.2 tam's own context
```go
type Own struct {
    Socket, PaneID string // from TMUX and TMUX_PANE
    NoPane bool            // TMUX set, TMUX_PANE unset: a popup or run-shell
    Self   string          // tam jump --self: the client that ran tam
}
```
`state.Snapshot` gains `OwnPane` and `OwnNoPane` next to `OwnSocket`. tam's window, own clients and own sessions (§1) are computed from the snapshot's links and clients. With `Self` set, own clients are `Self` plus every client on its session, and own sessions are that session.

### 3.3 Candidates
A client is a viewer candidate if:
- it isn't one of tam's own clients (§1), and
- it isn't in control mode (`-CC`, e.g. iTerm2), unless `include_control_clients = true`. A pinned client is used even if it's in control mode.

Candidates come from **all** known servers.

### 3.4 Choosing the viewer
Client names are normalised to `/dev/…` before any comparison (`pts/7` and `/dev/pts/7` are the same pin). In order:
1. **Pinned** (`--viewer <tty>` or the picker, §8.4): that client if it's a candidate. If it isn't (not attached, or it's one of tam's own clients), there is **no viewer and nothing else happens**: no fallback to another client, no launch, no in-place jump. The footer says `viewer /dev/pts/7 not attached — v to choose` or `viewer /dev/pts/7 shows tam's session — v to choose`. This keeps a stale pin from launching a terminal on every `Enter`.
2. **Last used:** the client tam last switched, handed over or adopted successfully, if still a candidate. Kept in memory for the life of the tam process.
3. **Newest:** the candidate with the latest `client_created`, ties broken by client name (ties are common: `client_created` has one-second resolution).

The rule is deterministic so tests can assert it, and the header (§8.1) always shows which client it picked.

When there's no candidate but tam's own clients number two or more, some other terminal shares tam's session. The header says `viewer: none (1 other client shares tam's session)` and `Enter` shows `no viewer: another terminal shows tam's session "0" — attach it to a different session (tam itself belongs in its own: tmux new -s tam tam)` instead of applying `on_no_viewer` silently. (tam can't tell which of those clients is its own terminal, so it counts.)

### 3.5 Identity
A viewer is identified by client name alone. A cross-server handover (§4.2) keeps the tty, so the viewer stays selected when it moves to another server. A closed terminal's tty can be reused by a new terminal; a pin made with `--viewer` or the picker then applies to the new terminal. Pins aren't stored in config, so they don't outlive the tam process.

## 4. Switching the viewer

All commands are argv lists, no shell, targets are ids. New `JumpPlan` kinds, in `internal/tmux/viewer.go`.

### 4.1 Target
The target is always qualified: `<session_id>:<window_id>.<pane_id>`. The session is chosen from the sessions holding the target window (`Links`), excluding tam's own sessions when the target is on tam's server:
1. the viewer's current session, if it holds the window and isn't excluded;
2. else the session of the deduplicated pane row, if not excluded;
3. else the first remaining session by id.

If every session holding the window is excluded, the target is in tam's own session (§4.3). The same target form is used for switch, handover and launch. The in-place jump (`PlanJump`) is unchanged.

### 4.2 Same server (`viewer-switch`)
`tmux -S <sock> switch-client -c <client> -t <target>`. One command; it sets session, window and pane (§2). No `select-window`/`select-pane`, no confirmation.

### 4.3 Viewer on another server (`viewer-handover`)
`tmux -S <viewer_sock> detach-client -t <client> -E "<cmd>"`, where `<cmd>` is `ShellJoin([env, -u, TMUX, <tmux_abs>, -S, <target_sock>, attach-session, -t, <target>])`.
- `<tmux_abs>` is the configured tmux binary resolved with `exec.LookPath`, because the viewer's `PATH` may differ from tam's.
- `env -u TMUX` covers a viewer client that itself runs nested inside tmux.
- No confirmation: the user's own terminal isn't affected, and the old server keeps running.
- Side effect, documented: the client leaves the old server for good. Detaching it later returns to whatever started tmux in that terminal (a shell prompt, or the terminal closes if tmux was its command), not to the old server.
- **Verification:** `detach-client` returns 0 before the new client exists (§2). tam polls the target server's clients every 250 ms for up to 2 s for the same client name, showing `viewer: moving…` and keeping the viewer choice meanwhile. On success: as §4.5. On timeout: `viewer pts/7 didn't reach <socket base name>`.

### 4.4 Target in tam's own session
A switch to a target in tam's own session would also change what tam's own client shows (§2). tam refuses with `target is in tam's tmux session "0" — run tam outside it (tmux new -s tam tam), or press i to jump here`. This check comes before choosing a viewer, so it also blocks a launch (§5): a launched terminal attaching to tam's session would move tam's terminal too. Follow mode (§7) skips such targets silently.

### 4.5 Order of operations for `Enter`
1. Resolve the target pane (sessions view: the session's pane; tmux view: the row's pane). Not in tmux: as today.
2. Refresh the pane and client tables of all known servers (every socket in the current snapshot plus the target's), because the viewer can be on another server. Target pane gone: message and refresh, as today.
3. Own-session check (§4.4).
4. Choose the viewer (§3.4). Stale pin: message, stop.
5. Viewer found: switch (§4.2) or hand over (§4.3). No viewer: §5.
6. After a successful switch: record the viewer as last used, remember where it was sent (§7), show `pts/7 → work:2.1` in the footer, and call `Store.RefreshTmux()` so the header and markers update at once. Keyboard focus stays in tam's terminal (README says so).
7. If the switch fails with `can't find client`: go back to step 2 **once**. Any other error goes to the footer, as today.

## 5. No viewer

`[viewer] on_no_viewer` decides what `Enter` does when §3.4 finds no candidate (and no stale pin, and no client shares tam's session):
- `launch` (default): run `[viewer] launch` if it's set; if it's empty, act as `inplace`.
- `inplace`: today's in-place jump, with the footer note `no viewer client — jumped here`.
- `message`: do nothing; footer `no viewer client (v to choose, set [viewer] launch to open one)`.

### 5.1 Launch command
`launch` is an argv template; tam never runs it through a shell. Each element is substituted in **one pass** (a value that happens to contain `{target}` is not substituted again):

| Placeholder | Value |
|---|---|
| `{tmux}` | absolute path of the tmux binary |
| `{socket}` | target server socket |
| `{target}` | qualified target (§4.1), e.g. `$0:@2.%12` |
| `{attach_sh}` | `{tmux} -S {socket} attach-session -t {target}` as one shell-quoted string, for terminals that take a command string |
| `{distro}` | `$WSL_DISTRO_NAME` (empty outside WSL) |

tam refuses to launch, with a footer message, when `{tmux}`, `{socket}` or `{distro}` contains a character outside `A–Z a–z 0–9 - _ . / = @ % + : ,` (the set `shellQuote` leaves unquoted), or when the template uses `{distro}` and it's empty. That keeps `;` (Windows Terminal's separator), quotes and backslashes (AppleScript strings) out of every template. `{target}` is built by tam from ids and is always safe.

The attach command has no `;`. Examples for the README (the `wt.exe` one is untested, §13):

```toml
# WSL2 + Windows Terminal: new tab in a window named "tam" (untested)
launch = ["wt.exe", "-w", "tam", "nt", "wsl.exe", "-d", "{distro}", "-e", "{tmux}", "-S", "{socket}", "attach-session", "-t", "{target}"]
# GNOME Terminal
launch = ["gnome-terminal", "--", "{tmux}", "-S", "{socket}", "attach-session", "-t", "{target}"]
# kitty / alacritty
launch = ["kitty", "{tmux}", "-S", "{socket}", "attach-session", "-t", "{target}"]
# macOS Terminal.app
launch = ["osascript", "-e", "tell application \"Terminal\" to do script \"{attach_sh}\""]
```
No default is shipped, because tam can't know the user's terminal.

### 5.2 Running and adopting
- Snapshot the target server's clients, then start the command detached: new session (`Setsid`, in a `_unix.go` file; the Windows file starts it plainly), stdio on `/dev/null`, reaped in a goroutine, and not killed when tam exits. Some launchers return at once (`wt.exe`, `gnome-terminal`); others block until the window closes (`alacritty`). tam doesn't wait for either.
- Poll the target server's clients every 250 ms, for up to `launch_timeout` (default `10s`; Windows Terminal starting from WSL can be slow). The first client that wasn't there before becomes the viewer and is recorded as last used. It already shows the target, so no switch is needed.
- While a launch is pending, the header shows `viewer: launching…`. Further `Enter` presses with no viewer don't launch again: tam remembers only the latest target and switches the adopted viewer to it, if it differs.
- Errors: a launcher that can't start (`exec: "wt.exe": executable file not found in $PATH`) is reported at once; one that exits non-zero within the timeout is reported as `launch: exit status N`. On timeout: `launched terminal didn't attach within 10s`.

## 6. Mode selection

| Context | `mode = "auto"` (default) | `mode = "off"` |
|---|---|---|
| TUI, a viewer is chosen (§3.4) | switch the viewer | in-place |
| TUI, no viewer | §3.4 messages, else `on_no_viewer` (§5) | in-place |
| TUI started with `--popup` | in-place (forced) | in-place |
| TUI with `TMUX` set and no `TMUX_PANE` (popup without `--popup`) | in-place: tam can't tell which client hosts it | in-place |
| `tam jump` | in-place unless `--viewer` is given | in-place |
| `tam jump --viewer auto` with `TMUX` set and no `TMUX_PANE` (`run-shell`) | needs `--self '#{client_name}'` (`run-shell` expands formats) to exclude the calling client; without it, an error | — |

Why: `--popup` exists to switch the client that opened the popup and then close it, so it never drives another client. `tam jump` is used from shells and key bindings, where in-place is the expected effect, so it keeps today's default.

### 6.1 Keys (sessions view and tmux view)
| Key | Action |
|---|---|
| `Enter`, double-click | primary jump: viewer per the table above |
| `i` | jump in place (today's behaviour), whatever the mode |
| `v` | viewer picker (§8.4) |
| `f` | toggle follow mode (§7) |

`i`, `v` and `f` are unused today; `a`, `x`, `n` are only used inside the picker. The help screen and footer hint list them.

### 6.2 Flags
- `--viewer auto|off|<tty>` (TUI and `tam jump`): overrides `mode`, or pins a client. For `tam jump` the default is `off`; `--viewer auto` or `--viewer /dev/pts/7` enables it. `tam jump` with a launch exits right after starting the launcher, without waiting to adopt. `--viewer` together with `--popup` is an error.
- `--self <client>` (`tam jump` only): the client that ran tam, excluded like tam's own clients.
- `--follow`: start with follow mode on.

### 6.3 Config
```toml
[viewer]
mode = "auto"                    # auto | off
on_no_viewer = "launch"          # launch | inplace | message ("launch" acts as "inplace" while launch is empty)
launch = []                      # argv template, see §5.1
launch_timeout = "10s"
follow = false
follow_debounce = "250ms"
include_control_clients = false
```
`Validate` rejects unknown `mode` and `on_no_viewer` values, and a `launch` template whose first element is empty. There is no config key for pinning a client: ttys are reassigned by the kernel, so a stored pin would point at an arbitrary terminal after a restart.

## 7. Follow mode

> **Removed on 2026-12-18** (`SPEC-list-layout.md` §13): the user wants switching only on `Enter`. `f`, `--follow`, `follow` and `follow_debounce` no longer exist; the rest of this section is history.

Off by default; toggled with `f`, `--follow` or `follow = true`. When it's on, moving the cursor switches the viewer to the selected session's pane once the cursor has rested for `follow_debounce`.

- **Triggers:** explicit cursor moves only: `j/k`, arrows, page keys, `g g`, `G`, mouse click and wheel. Applies in the sessions and tmux views. Snapshot re-sorts keep the same selected session and don't trigger.
- **Debounce:** every cursor move increments `followSeq` and schedules `tea.Tick(debounce, followMsg{seq})`. Only a message whose `seq` is still current acts.
- **Where the viewer is:** tam remembers where it last sent each viewer (client, socket, pane, time) on every successful switch. Until a tmux snapshot taken after that switch arrives, follow compares against the remembered pane; after that, against the snapshot's `ClientInfo.PaneID`. This keeps a back-and-forth move within one poll interval (2 s) from being skipped.
- **Skipped silently:** no viewer; session not in tmux; the viewer is already at that pane; target in tam's own session (§4.4); viewer on another server (a handover replaces the viewer's process, which is too disruptive to do while scrolling; `Enter` still does it).
- **Lightweight:** uses the current snapshot without the pre-jump refresh, never launches a terminal, never asks for confirmation, never retries. Calls `Store.RefreshTmux()` after a switch. Errors go to the footer.
- The header shows `follow` while it's on.

## 8. UI

### 8.1 Header
When tmux is available, add one segment after the summaries segment:
- `viewer: pts/7 → work:2.1` (client name without `/dev/`, then the viewer's current location with the session name sanitised like pane rows; prefixed with `[<socket base name>]` when more than one server is known), plus `(pinned)` when pinned;
- `viewer: none` / `viewer: none (N other client(s) share tam's session)` / `viewer: pts/7 not attached (pinned)` / `viewer: off` / `viewer: in-place` (popup) / `viewer: launching…` / `viewer: moving…`;
- `follow` when follow mode is on.

### 8.2 Rows
In the sessions view, the session whose pane is the viewer's current pane gets `▸` before its tmux location. In the tmux view, that pane gets `◂ viewer`, and tam's own sessions are labelled `[tam]`.

### 8.3 Footer
Hint line: `enter jump · i here · v viewer · f follow · / filter · …`, truncated to fit as today. Messages from §4 and §5 use the existing 5-second message slot.

### 8.4 Viewer picker (`v`)
An overlay replacing the list body, one line per candidate across all servers (control-mode clients included and badged): number, client name, server (when more than one), current location, `[control]`/`[ro]` badges. The current choice is marked.
- `j/k` move. Each newly highlighted candidate gets `display-message -c <client> -d 2000 "tam: viewer candidate N"`, so the user can see which terminal is which.
- `Enter` or `1`–`9` pins the highlighted client.
- `a` unpins (auto, and turns viewer mode back on), `x` turns viewer mode off for this run, `n` launches a new viewer at the selected session's pane (only when `launch` is set), `esc` closes.
- Choices last for the life of the process.
- With no candidates, the picker shows `no other tmux clients attached` (and the shared-session note from §3.4 when it applies) and the `n`/`esc` hints.

## 9. Edge cases

| Case | Behaviour |
|---|---|
| Viewer closes or detaches mid-use | It drops out of the next snapshot and the header shows the next choice or `none`. A switch racing with the close gets `can't find client` and goes through the §4.5 retry. |
| Several tmux servers | Candidates come from all servers; a cross-server target uses a handover (§4.3); markers include the socket base name. |
| tam is the only client | No candidates: `on_no_viewer`. |
| Another terminal shares tam's session | Not a candidate; the header and `Enter` name the cause (§3.4). |
| Grouped sessions / linked windows | The target names the session explicitly (§4.1), so tmux never picks tam's session. A target window linked only into tam's own sessions is refused (§4.4). |
| Session not in tmux | As today: open the detail pane, `not running in tmux`. Follow skips it. |
| Target pane gone | As today: refresh, then `pane %N no longer exists`. |
| Viewer in copy mode, tree mode or a prompt | Switch proceeds; the old pane keeps its mode (§2). tam never sends keys or cancels modes. |
| Viewer showing a popup | Switch proceeds; the popup stays on top (§2). tam doesn't close popups: the popup may be the user's own `tam --popup`. README notes this. |
| Target window zoomed on another pane | Switch unzooms it (tmux behaviour, §2), same as today's in-place switch. |
| Other clients on the target session | They also see the window change (session semantics, §2). Not prevented. |
| Target in tam's own session | Refused (§4.4), including launch. |
| Pinned client not attached / tam's own | No viewer; footer says so; nothing else happens (§3.4). |
| Failed handover | Reported after the 2 s verification (§4.3). |
| Read-only viewer (`attach -r`) | Treated like any other candidate (switching it works); shows `[ro]` in the picker. |
| Windows build | tmux is unsupported there, so viewer mode, keys and config are inert (keys show `tmux not available`). |

## 10. Code changes

| File | Change |
|---|---|
| `internal/tmux/tmux.go` | `ClientInfo`, `WinLink`; `Server.Clients`, `Server.Links`; `ListPanes` → `ListServer` (combined exec, `P`/`C` line parsing); `Snapshot.Clients()`, `FindClient(name)`, `WindowSessions(sock, window)`. |
| `internal/tmux/viewer.go` (new) | `Own`, `OwnFromEnv()`, `Own.View(snap)` (own clients/sessions); `Candidates`; `PickViewer`; `ResolveTarget`; `Decide` (target resolution, own-session check, viewer choice, plan; kinds `viewer-switch`, `viewer-handover`); `LaunchArgv(template, vars)`; `IsClientMissing(err)`. Pure functions, unit-tested without tmux. |
| `internal/tmux/launch_unix.go`, `launch_windows.go` (new) | `StartDetached(argv)`: `Setsid` on Unix, plain start on Windows. |
| `internal/tmux/jump.go` | Kind constants; `AttachTargetArgv` (`attach-session -t <target>`), used by handover and launch. `PlanJump` (in-place) unchanged. |
| `internal/state/model.go`, `store.go` | `Snapshot.OwnPane`, `OwnNoPane`; `sameSnapshot` compares clients and links; `RefreshTmux` unchanged. |
| `internal/config/config.go` | `Viewer` section, defaults, validation (§6.3). |
| `internal/ui/model.go` | `Options.Viewer`, `Options.Start`; state fields; `jumpSelected` split into target resolution, `jumpInPlace` and `jumpViewer`; keys `i`/`v`/`f`; cursor-move tracking for follow. |
| `internal/ui/viewer.go` (new) | Viewer state, picker, follow debounce, launch and adoption, handover verification, retry-once logic. Keeps `model.go` from growing further. |
| `internal/ui/view.go` | Header segment, `▸`/`◂ viewer`/`[tam]` markers, picker overlay, footer hint, help entries. |
| `cmd/tam/main.go` | `--viewer`, `--follow`; `tam jump --viewer`, `--self`; wiring of the config into `ui.Options`; usage text. |
| `README.md` | "Viewer mode" section: recommended setup first, keys, config, launch examples, popup, focus and handover notes. |
| `SPEC.md` §6.5 | One line pointing to this document. |

The UI's pre-jump refresh calls `PaneLister.Snapshot` with every socket in the current snapshot plus the target's.

## 11. Testing

### 11.1 Unit (no tmux)
- `ListServer` parsing: mixed `P`/`C` lines, no clients, control-mode and read-only clients, malformed lines, links kept for grouped sessions while panes are deduplicated.
- Own view: own clients by window; a second client on tam's session is own; grouped viewer on another window isn't; fallback to links; `Self`.
- `Candidates`: own exclusion; outside tmux (no exclusion); control-mode filter, and a pin overriding it.
- `PickViewer`: pin present/absent/own (no fallback), normalisation, last used, newest by `client_created`, tie on name.
- `ResolveTarget`: viewer's session preferred; tam's session excluded; only tam's session → refused.
- `Decide`: exact argv for switch and handover (absolute tmux path, `env -u TMUX`, quoting of a socket path with spaces and of `$`); shared-session reason.
- `LaunchArgv`: each placeholder, `{attach_sh}` quoting, an element with several placeholders, single pass, unsafe socket refused, empty `{distro}` refused.
- UI model with a fake `Exec`, fake `Start` and fake snapshots: `Enter` → viewer switch; `i` → in-place; `--popup` and `OwnNoPane` → in-place; own-session refusal, also with launch configured (B3); stale pin with launch configured doesn't launch (B4); retry once on `can't find client`; `on_no_viewer` variants; launch, adoption and a second `Enter` while pending; handover verification success and timeout; follow debounce (only the last `seq` fires; back-and-forth within one poll interval switches both times; skip cross-server); picker keys; header text including the shared-session reason.

### 11.2 Integration (real clients, isolated servers)
Extends `internal/tmux/integration_test.go`, skipped without tmux. Harness:
- Isolated servers `-L tam-test-<rand>` (outer, inner, inner2), all with `-f /dev/null`. `-L` because `t.TempDir()` paths can exceed the 108-byte socket path limit.
- A **real client** is an outer pane running `env -u TMUX tmux -S <inner socket> attach-session -t <x>`. `env -u TMUX` is required, because tmux refuses to attach from inside tmux. Wait for it to appear in `list-clients` (poll, 3 s cap).
- Cleanup kills only the test servers and removes their sockets.

Cases (every switch case also asserts the "own" client's session, window and pane are unchanged):
1. `ListServer` returns both clients with the right name, session and pane.
2. `viewer-switch` to an inactive pane in an inactive window of another session: the client's pane, `window_active` and `pane_active` all match the target.
3. Shared session: a second client on tam's session is an own client; a target in that session is refused by `Decide`.
4. Grouped session: tam's session and a viewer session grouped; switching the viewer to a pane of a shared window stays in the viewer's session and leaves tam's client alone.
5. Zoom: switching to a non-zoomed pane clears `window_zoomed_flag`.
6. Handover: viewer on `inner`, target on `inner2` → afterwards a client with the same name is on `inner2` at the target pane, and `inner` has one client fewer.
7. Viewer gone: kill the outer pane hosting the client, then switch → `IsClientMissing`.
8. Launch and adoption without a GUI: `launch = ["tmux", "-L", "<outer>", "new-window", "env -u TMUX {attach_sh}"]` (`new-window` takes a shell command). The new client appears on the target server at the target pane.

### 11.3 Manual test plan (on the real desktop)
Prerequisites: `make build`; at least two Claude sessions in different tmux windows of session `0`.
1. **tam in its own session:** Windows Terminal (WT) tab A: `tmux attach -t 0`. Tab B: `tmux new -A -s tam bin/tam`. The header shows `viewer: pts/N → 0:…`. `Enter` on each session: tab A shows that window and pane; tam stays on screen in B. `v` doesn't list B's client.
2. **Plain-terminal tam:** in B, run `bin/tam` without tmux. Repeat 1.
3. **Shared session:** in B, run tam inside session `0` (`tmux attach -t 0`, new window, `bin/tam`). Header: `viewer: none (1 other client shares tam's session)`; `Enter` on a `0` session → the "run tam outside it" message; `i` jumps in place.
4. **Several viewers:** open tab C with `tmux new -t 0 -s view` (a session grouped with `0`, so C has its own current window; a plain `tmux attach -t 0` would move together with A). The header picks C (newest). `v`: moving the highlight flashes the label in A, then C. Pin A; `Enter` switches A.
5. **Viewer closes:** close the pinned tab → `viewer … not attached`; `Enter` does nothing else; `v`, `a` → auto picks the remaining tab.
6. **Follow:** `f`, scroll with `j/k`: the viewer follows after a short pause, with no flicker while scrolling fast; move down and back up quickly: the viewer ends on the original session. `f` again stops it.
7. **Cross-server:** `tmux -L other new -s x` with a Claude session inside; `Enter` on it → the viewer tab now shows `x`; the header shows the other socket. Detach that tab: it returns to the shell that started tmux (or closes if tmux was the tab's command).
8. **Launch:** set the WSL `launch` example in `~/.config/tam/config.toml`; close every viewer tab; `Enter` → a WT tab opens at the selected pane, and the header shows it as the viewer. A second `Enter` before it appears doesn't open a second tab.
9. **Modes on the viewer:** put A in copy mode, open a popup in A (`prefix :display-popup`), zoom a pane; `Enter` each time. Results should match §9.
10. **Unchanged paths:** `tam --popup` from a binding still switches the popup's own client and closes; `tam jump 1` jumps in place; `tam jump --viewer auto 1` switches the viewer.

## 12. Acceptance criteria
1. With tam outside tmux, or in its own tmux session, `Enter` makes the target's session, window and pane active on the viewer, and tam's terminal doesn't change.
2. The header always names the current viewer (or why there is none); `v` can change it; `--viewer` pins it.
3. With no viewer and `launch` configured, `Enter` opens a terminal at the target and adopts it; without `launch`, `Enter` jumps in place as today. A target in tam's own session or a stale pin never launches.
4. Cross-server targets move the viewer to the other server without touching tam's own client, and a failed handover is reported.
5. Follow mode switches the viewer only after the cursor rests, and never launches or hands over.
6. `--popup`, `tam jump` (without `--viewer`) and `i` behave exactly as before.
7. Client polling adds no tmux exec per refresh (one combined exec per server); idle CPU stays within the existing target.
8. All new unit and integration tests pass; `make lint` and `make cross` are clean.

## 13. Open questions
- **`wt.exe` launch is unverified.** `wt.exe` exists on this machine, but running it would open a window on the user's desktop. The `-w tam nt … wsl.exe -d {distro} -e …` form, and passing `$0:@2.%4` through `wt.exe`/`wsl.exe`, need manual test 8.
- **Focusing the viewer's window:** switching the viewer doesn't raise or focus its terminal window (that's OS window management, outside tmux), and keyboard focus stays in tam. A later option could run a user-configured focus command after each switch; not in this spec.
- **Pre-existing, related:** the in-place switch from `--popup` runs `switch-client` without `-c`, so tmux picks the client. A binding using `run-shell` could pass `--client '#{client_name}'` to make this exact. Out of scope here.

## Review disposition
All blockers (B1–B4) and should-fixes (S1–S4, S6–S8) are folded in above. Exceptions and partial takes:
- **S5 (Enter vs cursor for "select"):** not left open. The user was told `Enter` is the trigger and follow mode is an off-by-default toggle (`f`, `--follow`, `follow = true`); the cost of follow on by default (every cursor rest changes the target session's current window for all its clients and unzooms windows) is why it stays off.
- **B1, grouped sessions as the answer:** supported (§4.1) but not the recommended setup; running tam in its own session or a plain terminal is simpler and is what the README leads with.
- **B1, naming the other client:** tam can't tell which client sharing its session is its own terminal, so the header counts them instead of naming one tty.
- **Nit §12.7 (size in snapshots):** taken by not reading client size at all; the picker doesn't show it.
- All other nits taken.
