# The session tab endpoints: attach and detach

An interactive session started by a `cc-*` launcher runs under `dtach`: the tab only runs a dtach client, and the session lives in the dtach server behind it. These two routes open and close that tab without touching the session.

| Route | Does |
|---|---|
| `POST /api/1.0/sessions/{id}/attach` | Focuses the session's WezTerm tab, or opens a new one (`dtach -a <socket> -r ctrl_l`) and brings it to the front. |
| `POST /api/1.0/sessions/{id}/detach` | Closes the session's WezTerm tab. The session keeps running. |

Neither takes a body. Both answer `403` to a request whose `Origin` or `Host` is not this machine, so a web page elsewhere cannot trigger them. `POST …/jump` focuses an existing tab and never opens one. When no WezTerm pane shows the session, it focuses the Ghostty or iTerm2 tab on the session's tty through AppleScript and answers with `terminal` and `tty` instead of a `pane_id`. That is best effort: only an application that is already running is asked, and macOS may ask once for Automation permission.

## Answers

- Attach: `200 {"session_id", "pane_id", "opened"}`. `opened` is `false` when an existing tab was focused.
- Detach: `200 {"session_id", "closed_panes"}`.
- A refusal changes nothing and carries `<token>: <reason>` in `error.message`:

| Token | Status | Means |
|---|---|---|
| `session-gone` | 404 | no running process carries the session |
| `not-dtach` | 409 | dtach does not hold the session: closing its tab would end it, and there is no socket to attach to |
| `attached-elsewhere` | 409 | (attach) a terminal other than WezTerm shows the session; the reason names its tty |
| `no-pane` | 409 | (detach) no WezTerm tab shows the session |

- `502 attach-failed` / `detach-failed`: WezTerm or the process table could not be read or driven.

## Rules

- ⚠️ **Detach never goes through `PaneDriver.Kill`** (`POST /api/1.0/panes/{id}/kill`). For a dtach pane that ends the session first, which is right for a close and wrong here.
- **dtach is read from the process tree, never from `CC_DETACHED`.** The variable is inherited: on 2026-12-22 a WezTerm carrying it left 16 sessions with the marker and no dtach.
- **Every decision reads fresh state.** The pane join's 5 s cache serves the board, not these routes.
- **One lock per session** covers the check and the spawn, so two quick attaches open one tab. It is separate from the turn lock: a session in a long turn is still attachable.
- After an attach the route waits up to 5 s for the client to appear and closes its own tab on every other outcome, also when the caller has disconnected. After a detach it checks that the session is still running before it answers 200; a session that ended meanwhile is `detach-failed`, not a refusal.
- **The process must be this session.** The recorded pid counts only while it is a `claude`, and dtach counts as its holder only with no other `claude` in between: a `claude -p` started in a session's shell sits below the same dtach, and detaching it would close the parent's tab.

`GET /api/1.0/row-state` and `POST /api/1.0/row-states` report `dtach` per row, so a board knows whether to offer a detach.
