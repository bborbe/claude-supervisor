# Decision — 2026-12-15: can claude-wrapper own a tab session's PTY?

## Verdict

**Feasible — the wrapper-owned spawn path is measured (2026-12-16).** A WezTerm tab can attach to an
interactive `claude` running in a PTY held by a multiplexer the wrapper owns and spawned, a turn
typed through the tab is visible to the wrapper through the transcript and the registry, a message
written to the PTY while the child is generating is queued by the TUI and lands only after the turn
closes, and `generating`/`idle` can be derived from the transcript's last turn marker. The
wrapper-owned arm was measured on 2026-12-16 (see § Wrapper-owned spawn path): `Spawn` with
`"multiplexer":"tmux"` starts a foreground `tmux -D -S <socket>` server as the daemon's child, the
session appears on the roster, a WezTerm tab attaches to it, and a turn typed through the tab lands
in the session-id-bound transcript.

## Evidence

Measured on 2026-12-15 on this machine: tmux 3.8a (`/opt/homebrew/bin/tmux`), WezTerm 20260716,
`claude` 2.1.346; `dtach` and `abduco` are not installed. Scratch cwd `/tmp/pty-spike`.

### PTY ownership and tab attach

- `tmux new-session -d -s pty-spike -x 200 -y 50 -c /tmp/pty-spike "env -u CLAUDECODE -u CLAUDE_CODE_ENTRYPOINT -u CLAUDE_CODE_SESSION_ID -u CLAUDE_CODE_MESSAGING_SOCKET -u CLAUDE_CODE_MESSAGING_TOKEN -u CLAUDE_CODE_EXECPATH -u CLAUDE_CODE_FORCE_SESSION_PERSISTENCE claude --permission-mode default"` — the interactive TUI rendered in the tmux pane.
- A WezTerm CLI spawn (`--window-id 1 --cwd /tmp/pty-spike -- tmux attach -t pty-spike`) — created pane 105 (window 1, tab 77) attached to the tmux session and showing the TUI. A first attempt with `--window-id 2` was refused by the `spawn-route-guard` hook: window 2 is the role map's `Hold` window; window 1 is `Direct`.
- A turn typed through the attached tab — a WezTerm CLI `send-text --pane-id 105 --no-paste 'Reply with only the word OK'`, Enter sent with `tmux send-keys -t pty-spike Enter` — landed in the transcript `~/.claude/projects/-private-tmp-pty-spike/9dd7d964-4b44-4724-b969-9b14009951fb.jsonl`: `user` at 2026-12-15T18:11:22.596Z, `assistant` "OK" at 18:11:30.660Z.

### Wrapper-owned spawn path (measured 2026-12-16)

Measured on a second daemon (`/tmp/cw-pty-bin -listen localhost:18099 -state-dir /tmp/cw-pty-state
-attention-url ""`, all ticks disabled), spawned by `POST /api/1.0/sessions` with
`{"cwd":"/tmp/pty-spike","multiplexer":"tmux","label":"pty-probe"}`.

- **Spawn and parent pid.** `201 Created` returned session `9e08d7c7-f9d0-4b6c-a6b6-9bead92347df`
  with `multiplexer: {kind: tmux, socket: /tmp/cw-pty-state/<id>/mux.sock, server_pid: 15718,
  session_name: cw-<id>}`. `ps -o pid,ppid -p 15718` → `15718 11993` (`tmux -D -S <socket>`), and
  11993 is the daemon pid. A daemonizing `tmux new-session -d` server reparents to pid 1 and fails
  this check; the foreground server (`-D`, exit-empty off) keeps the daemon as parent.
- **Roster and record.** `GET /api/1.0/sessions` listed the id; `GET /api/1.0/sessions/<id>` answered
  `200`; `/tmp/cw-pty-state/<id>/record.json` carried `child_pid: 15718` and the same
  `multiplexer` object (socket + server_pid + session_name). The pane ran `claude` 2.1.346
  (`--session-id <id>`).
- **WezTerm attach and typed turn.** A WezTerm CLI spawn (`--window-id 1 --cwd /tmp/pty-spike --
  tmux -S <socket> attach -t cw-<id>`) created pane 22 showing the TUI. `tmux list-clients` showed
  client pid 23197 (`tmux … attach`) on the session, whose parent is `wezterm-gui` pid 20089;
  `tmux display-message -p '#{pid}'` returned 15718, the recorded server_pid.
  a WezTerm CLI `send-text --pane-id 22 --no-paste 'Reply with only the word OK'` plus
  `tmux -S <socket> send-keys -t cw-<id> Enter` landed in
  `~/.claude/projects/-private-tmp-pty-spike/9e08d7c7-f9d0-4b6c-a6b6-9bead92347df.jsonl`:
  `user` at 2026-12-15T23:05:47.398Z, `assistant` "OK" at 23:05:50.442Z.
- **Lifecycle.** `DELETE /api/1.0/sessions/<id>` answered 204 and killed the multiplexer server;
  `Adopt` re-registers a surviving PTY record from the same socket/server pid after a daemon
  restart. State derivation for PTY children is the transcript-watcher follow-up; until it lands
  the session reads `idle` once the pane exists.

### What the wrapper can see

- `GET /api/1.0/sessions` returned 57 rows and did not include the session; `GET /api/1.0/sessions/9dd7d964-…` answered `404 unknown session` (the supervisor holds only children it spawned).
- `GET /api/1.0/sessions/9dd7d964-…/activity` resolved it via the registry (`~/.claude/sessions/41747.json`) and the transcript (`transcript_mtime` 2026-12-15T19:11:33.19442707+01:00); `GET /api/1.0/liveness` listed it `live`, source `registry`, pid 41747.

### Queued delivery

- Turn 1 `Write the numbers from 1 to 400 in words, one per line, no other text.` — `user` 18:16:42.105Z, `assistant` 18:17:07.489Z and 18:17:18.774Z, `system turn_duration` 18:17:21.270Z.
- While the pane showed `esc to interrupt`, `Reply with only the word BANANA` was written to the PTY. The TUI queued it (pane showed `❯ Press up to edit queued messages`; the composer stayed empty) rather than injecting it into the running turn.
- Transcript `~/.claude/projects/-private-tmp-pty-spike/903d9521-dd65-4da6-86bb-939c04bb4cfd.jsonl`: `user` "Reply with only the word BANANA" at **18:17:21.285Z** — after turn 1's `assistant` entries and its `turn_duration` — then `assistant` "BANANA" 18:17:28.447Z, `turn_duration` 18:17:30.960Z.

### State derivation

Rule tested: read the transcript JSONL, take the last entry among `user`, `assistant` and `system/turn_duration`; `turn_duration` → `idle`, `user` or `assistant` → `generating`.

- Long turn #1 (2000-word essay, session `7a03dce3-…`): sampled every 3 s with the wrapper's 256 KB tail window — derived `unknown` for the whole turn (19:49:29–19:49:59). The turn-start `user` entry sat at offset 945, pushed out of the last 256 KB by `attachment` (70 KB, 195 KB) and `api-request-blob` (98 KB, 65 KB) entries; `assistant` entries were flushed only at turn end (`turn_duration` 18:50:02.215Z).
- Long turn #2 (1500-word essay): full-file read sampled every 3 s — `generating` 19:50:35–19:51:08 (last marker `user` 18:50:28.500Z; the file did not grow for ~40 s), then `assistant` 18:51:07.867Z, then `turn_duration` 18:51:10.288Z → `idle` at 19:51:11.

## Mechanism

The wrapper's headless design rests on the child's stream-json event stream; a TUI child emits none of it.

| Capability | Survives a child with no event stream? | Source |
|---|---|---|
| `state` (`starting`/`generating`/`idle`/`exited`) | No — derived from the event stream: `init` → `idle` (`applyInit`), `stream_event.message_start` → `generating` (`applyStreamEvent`), `result` → `idle` (`applyResult`), `reap` → `exited`. A transcript-derived turn marker replaces it. | `pkg/supervisor.go` 2135 `applySized`; `pkg/supervisor_apply.go` 13 `applyInit`, 67 `applyResult`, 126 `applyStreamEvent`; `pkg/supervisor.go` 2078 |
| `answer` | No — `Answer` resolves a pending request registered through the wrapper's own MCP permission-prompt tool, and `SetPermissionMode` sends a stream-json `control_request`. A TUI child registers neither; an answer would have to travel as PTY keystrokes (unconfirmed). | `pkg/supervisor.go` 548 `Answer`, 623 `RegisterQuestion`, 604 `SetPermissionMode`, 1930 `writeControl`; `buildArgs` 1233 |
| per-session lock (`SessionLocks`) | Partially — in-process one-slot channel per session id; serializes wrapper endpoints only. A human typing in the attached tab bypasses it. | `pkg/locks.go` `Acquire` / `TryAcquire`; `pkg/handler/handler.go` `handleMessage` |
| `result`-driven sequencer | No — `Run` refuses unless `PendingTurns == 0` and state is `idle`/`starting`, subscribes to the child's event stream, and advances on `isTurnClosed(event, expected)` (a `result` event). No event stream → no advance signal. | `pkg/macros.go` 189, 222 `Run` |
| inbox turn-boundary queue | No — `inboxDeliverableLocked` requires `State == StateIdle && pendingTurns == 0` and writes at a turn boundary driven by `applyResult`. | `pkg/supervisor_inbox.go` 232, 271 |

The spawn path was headless-only: `Spawn` → `startChild` → `buildArgs` execs `claude` with `--print --verbose --input-format stream-json --output-format stream-json --include-partial-messages`, a daemon-held stdin FIFO and an events file (`pkg/supervisor.go` 377, 946, 1233). `SpawnOptions.Multiplexer` now routes to `spawnPTY` (`pkg/pty_spawn.go`): a foreground `tmux -D -S <socket>` server (Setsid, parent pid the daemon) plus `tmux new-session -d` running the interactive launcher/claude with `--session-id <id>`, recorded in `SessionRecord.Multiplexer` and registered in `s.sessions`. Tab spawns still go through a WezTerm CLI spawn (`pkg/tab_spawn.go`), where WezTerm owns the PTY; the sanctioned `POST /api/1.0/open` opens task/goal/topic rows (`docs/open-endpoint.md`), not a tab attached to a foreign PTY. A hand-run WezTerm CLI spawn is refused for the role map's `Hold` window by the `spawn-route-guard` hook.

## Cost

What a tab loses when the wrapper owns its PTY (observed on the same machine):

- **Scrollback** moves from the terminal into the multiplexer (tmux `history-limit`, default 2000 lines; `dtach` has none) or a wrapper buffer; a tab attaching later sees only what the multiplexer replays.
- **Resize** reaches the child only through the multiplexer's size policy (`window-size`), not WezTerm directly; the tmux session was created `-x 200 -y 50` while the WezTerm window was 119×61, and a second attach client can resize the shared PTY.
- **Copy-mode** becomes the multiplexer's copy-mode (or terminal selection of the redrawn screen).
- **Paste semantics**: a WezTerm CLI `send-text` (bracketed paste) filled the composer but did not submit, and a CR through `send-text` did not submit; Enter had to be sent as a key (`tmux send-keys Enter`). Multi-line paste through the PTY was not tested.
- **Pane identity**: the WezTerm pane's process is `tmux attach`, not `claude`, so the wrapper's pane→session resolution (`session_pane`, registry pid → pane) no longer maps to the claude process.

What the wrapper must grow:

- **A PTY lifecycle** — spawn the multiplexer, hold the master/control side, keep a session record (socket path, pid, start time), adopt/reap across daemon restarts, expose create/attach/stop.
- **A transcript watcher** — derive `generating`/`idle` from the session JSONL (`~/.claude/projects/<cwd-slug>/<session-id>.jsonl`; registry `~/.claude/sessions/<pid>.json`) by finding the last turn marker over the whole file (or an offset-aware scan); the 256 KB tail read can miss the turn-start `user` marker (large attachment/blob entries; entries flush at turn end).
- **A delivery record** — queue at the turn boundary, prove consumption from the transcript `user` entry appearing after the previous turn's `turn_duration`, record pending/delivered, retry/refuse; re-check the transcript at the turn boundary because a human in the tab bypasses the lock.
- **The answer path** — via PTY keystrokes (unconfirmed) until a non-typing carrier exists.
- **A transcript-derived turn-close signal** for the sequencer and inbox in place of the `result` event.

## What would change the verdict

- If a wrapper-spawned multiplexer cannot be attached to by a WezTerm tab (the wrapper-owned spawn run fails, or the role map/guard forbids it), the verdict flips to **not-feasible** and the alternative carriers (keep the typing carrier, or add a non-typing message endpoint for tab sessions) become the chosen path.
- If transcript-derived state cannot track a long turn reliably (e.g. transcripts stop flushing or the turn markers change), the state-derivation piece fails and the verdict changes with it.

## Follow-ups

Filed in the `private-personal` vault, linked to `[[Work That Needs Me Reaches Me and Then Continues]]`:

- [[Own Tab-Session PTYs From claude-wrapper So It Spawns the Multiplexer]] — the unproven arm: wrapper spawns the multiplexer and holds the master side.
- [[Queue Turns at the Turn Boundary for Tab Sessions and Prove Consumption From the Transcript]] — queued delivery with a delivery record.
- [[Derive Tab-Session State From the Transcript With a Whole-File Turn-Marker Scan]] — the transcript watcher and state derivation.
