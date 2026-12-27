# The session page

`http://127.0.0.1:18090/` shows every Claude Code session running on this machine, and opens or closes its terminal tab. vault-ui shows a session only through the task, goal or topic that names it; this page starts from the sessions, so it also shows those no page names.

| Route | Serves |
|---|---|
| `GET /` and `/assets/…` | the React frontend from `frontend/`, embedded in the binary |
| `GET /api/1.0/running-sessions` | `{"sessions": [...], "warnings": [...]}` |
| `GET /api/1.0/running-sessions/events` | a server-sent `sessions` event each time the list changed; it carries no data, the page reads the list again |

The buttons call the existing routes: Show and Attach are `POST /api/1.0/sessions/{id}/attach`, Detach is `…/detach`. See [session-tab-endpoints.md](session-tab-endpoints.md).

## One session

| Field | Means |
|---|---|
| `type` | `interactive`, `headless` or `background` |
| `status` | the registry's own word: `idle`, `busy`, `waiting`, `shell` |
| `tab` | `open` (a WezTerm tab shows it), `elsewhere` (another terminal does), `none`, or `unknown` when WezTerm could not be read |
| `can_show`, `can_attach`, `can_detach` | which button works right now |
| `page` | the vault page that names the session; absent without one. An open page wins over a finished one |

## Rules

- **The list is the session registry**, not `GET /api/1.0/sessions`: that route lists only the daemon's own children. An entry counts only while its pid is a running `claude`.
- **The buttons and the routes decide with the same code** (`locateSession` and `view` in `pkg/session_tabs.go`), so the page offers what the route will accept.
- **A source that cannot be read costs its own facts, never the list**: without WezTerm or a vault the sessions still show, and `warnings` says what is missing.
- **One reading serves every viewer** for 2 s, and the page index for 15 s.
- **This machine only.** A foreign `Host` or `Origin` gets `403`, on the page, the list and both actions, and the page cannot be framed.
- **Only `/` and `/assets/` are mounted.** Callers probe the daemon for routes an older build lacks and rely on the `404`, so there is no catch-all.

## Working on it

`make frontend` builds the page, `make test-frontend` tests it. The wire types live in `pkg/running_session.go`; after a change run `make types`, which generates `frontend/src/types.ts`. `npm run dev` in `frontend/` serves it with live reload against the running daemon.
