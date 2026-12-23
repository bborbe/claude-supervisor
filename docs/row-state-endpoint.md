# The row-state endpoint

`GET /api/1.0/row-state?vault=<vault>&kind=<task|goal|topic>&name=<page title>` is the per-row session-state read. It reports the actual session state of one row — `no session`, `starting`, `live`, `closing`, `unknown` — plus the session's real type as `session_type` and its `pane` for a live session. vault-ui renders this answer as-is and derives no state of its own.

## Request

`GET /api/1.0/row-state?vault=<vault>&kind=task|goal|topic&name=<page title>`

GET only, loopback only. A missing or unsafe vault or name, or a kind other than `task`, `goal` or `topic`, is a `400` (`{"error": {"code", "message"}}`) and nothing is read. A non-GET method is `405` with `Allow: GET`; a non-loopback caller is `403`.

The page's fields (`status`, `claude_session_id`, `running`, `defer_date`) are read from the vault index through the same `ListVaultFields` projection the batch read uses: one vault-api list request per vault+kind, shared across rows by a short-TTL cache (`DefaultRowStateRowsCacheTTL` = 2 s, singleflight; errors are never cached). The page is matched by title; a page absent from the vault list is the page-existence error. No `vault-cli` process is spawned per read.

The heartbeat rows both row-state routes read are served from one shared `HeartbeatRowsCache` (`DefaultHeartbeatRowsCacheTTL` = 2 s, singleflight, errors never cached), so the board's per-row polls collapse into one heartbeat store read per TTL. The reconcile route and the liveness decisions keep the raw reader.

## The five states

| State | Means |
|---|---|
| `no session` | the page records no `claude_session_id`, or its recorded session is proven ended (a non-live record exists). |
| `starting` | a launch or resume of the recorded session is in flight: the launch state is `starting` or the child row is still `StateStarting`. |
| `live` | a live liveness verdict names the recorded session and the page wants it running. |
| `closing` | the recorded session is live and the page wants it closed: `running: false` without the operator's flag (`flag: true` set by `operator` or `legacy`, on an unfinished page), `status: hold`, or a `defer_date` beyond the auto-close floor. A refused close shows as `closing` and is retried. |
| `unknown` | the state could not be measured: the registry could not be read, the launch state could not be read, or the recorded session has no claude-wrapper record at all (no registry entry, no child row, no heartbeat row). |

The derivation is `DeriveRowSessionState` in `pkg/row_state.go`. The liveness verdicts are the same `LivenessVerdicts` the reconcile decision reads, so the board and the fleet cannot disagree about whether a row has a live session.

## Response

```json
{
  "vault": "v", "kind": "task", "name": "T",
  "session_id": "<recorded id or empty>",
  "state": "live",
  "session_type": "headless",
  "pane": "7",
  "dtach": false,
  "detail": "…"
}
```

`dtach` is `true` when dtach holds an interactive live session, so its tab can be closed and opened again without ending it (see `session-tab-endpoints.md`); a failed process-table read leaves it `false`.

`session_type` is the session's real type: a wrapper child's own `mode` (`headless` or `interactive`), otherwise the registry entrypoint (`sdk-cli` is `headless`, anything else is `interactive`), otherwise the page's wanted `mode` — a launch in flight has neither a child row nor a registry entry yet, so the page's mode is the only source that names the mode being launched. `pane` is the WezTerm pane id for an interactive live session, resolved from the registry pid; it is empty for a headless session and when no pane is joined. `detail` is present only when the state is `unknown` (or a non-live session's measurement failed) and says why.

A measurement failure — an unreadable page, registry, or vault — is a `200` carrying `state: unknown` with a `detail`, never a state the wrapper could not prove. A malformed request is the only `400`.

## Batch read: `POST /api/1.0/row-states`

`POST /api/1.0/row-states` answers many rows' actual session state in one call. It exists so a board polling a few hundred rows does not cost one `vault-cli` process spawn per row: each vault's rows are read once through the vault index (`ListVaultFields`, one request per vault+kind), and the liveness sources (registry, children, heartbeats, verdicts) are read once for the whole batch. Interactive panes are resolved in one `PanesForPIDs` join call. Both routes share one `RowStateRowsCache` over `VaultAPIRowStateSource`, so the single-row route's per-row polls collapse into one list request per vault+kind per TTL.

Request body:

```json
{"rows":[{"vault":"private-personal","kind":"task","name":"T"}, ...]}
```

POST only, loopback only; a malformed body or row (unknown kind, empty or unsafe vault/name, more than `MaxRowStateBatchRows` = 2000 rows) is a `400`. The response is `{"rows":[...]}` in request order, each entry the same `RowStateResult` shape and the same five-state derivation as the single-row route (`DeriveRowSessionState`). A row whose vault is unknown, whose page is not in the vault list, or whose measurement failed is `state: unknown` with a `detail`; the batch itself still answers `200`. The single-row `GET /api/1.0/row-state` remains.
