# Worker question routing — a tab worker's `AskUserQuestion` reaches its manager

The `question` family's counterpart to `docs/permission-allowlist.md` § *A tab worker's permission gate — the decided path*. Permissions have a decided path; questions did not, and that gap is what `recurring-gates.py --by-answerer` measures as the `in-pane` bucket.

## The defect

For the window `2026-11-10→11-17`, `recurring-gates.py --by-answerer` reads **160 of 290** worker question opens answered `in-pane` — the operator's own keystroke in the worker's own pane. The headless path already routes a worker question through its manager (`Manager answer, via supervisor:`); a **tab** worker's `AskUserQuestion` renders a modal in its pane and nothing offered a manager a way to answer it.

All 160 carry a pane: `recurring-gates.py:440` keeps an `in-pane` attribution only when the session has a pane, and renames the non-paned case `answered-unattributed`. So the population is tab workers, not headless ones.

## Why `PreToolUse` and not a store card alone

A card the manager answers does not reach a worker sitting on a rendered modal. `PreToolUse` is the only hook event that fires **before** the modal draws, and its deny text is handed to the model as the tool result — the same channel the global rules already read (`Supervisor Deny Is Operator Answer`, `Supervisor Manager Answer Prefix`).

`PermissionRequest` does fire for `AskUserQuestion` on the harness this repo runs (measured on 2.1.357), but its allow/deny decision cannot route a worker's question to its manager, so the worker-routing path below stays on `PreToolUse`. On `PermissionRequest`, `AskUserQuestion` is owned by `attention-controller-menu-answer-hook` (the unscoped `attention-controller-permission-answer-hook` skips `AskUserQuestion`); see `docs/permission-allowlist.md` § *A tab worker's permission gate*.

## The path

`hooks/hooks.json` declares `scripts/worker-question-router.py` as a second `PreToolUse: AskUserQuestion` hook, after `claude-wrapper manager-menu-guard`, with a 1100 s timeout.

1. **Only a session the spawn ledger proves is a worker is routed.** `pkg/session_ownership.go` is the one definition: a supervisor-spawned session has a ledger record, and only a record declaring `role: manager` or `role: human` excludes it. **Absence from the ledger is a manager** — a session started by hand (`/supervisor:open` in a plain wezterm tab) and the operator's own Direct window write no record — so their `AskUserQuestion` renders its modal untouched. A manager's menu is `manager-menu-guard`'s business; routing it back would loop.
2. **Only a tab worker is routed.** A headless worker already has a decided path — its question parks for the manager through `claude-wrapper` — so it falls through, and **the ledger `mode` decides before the live entrypoint**: a session spawned `mode: headless` is never routed, whatever `CLAUDE_CODE_ENTRYPOINT` reports (a headless spawn resumed under another launcher carries both entrypoints and reports `cli` at question time — measured on the two 2026-12-07/08 coverage gaps). Anything that is not `entrypoint: cli` also falls through.
3. A **worker** session's single question is posted as an attention card through `attention-ask`'s `post_question` — **not** its `post` CLI. The CLI's manager-first gate refuses a worker's post and delivers the question as a *message* to the manager, which creates no card to poll; `post_question` writes the card the covering manager's existing gate feed routes. The card is a routing target, not an operator ask, and the gate's purpose (keeping worker questions off the operator board) is served by the feed, which answers the card. The dedup key carries the tool call's `tool_use_id`, so a repeated question is a new card rather than a replay of the earlier answer.
4. The hook polls the card (`attention-ask poll`). `OPEN` keeps waiting; `ANSWERED: <text>` is matched against the question's own option labels. A **multi-select** answer renders its values joined by `, `, and the deny names **every** selected label.
5. On a match the hook writes the `<sid>.answer.json` marker — the file `~/.claude/hooks/attention-log.py` reads when it stamps the close line — and exits 2 with `Manager answer, via supervisor: <option>`, which the worker adopts as the answer. ⚠️ **A fresh marker is never overwritten**: the answering path (`claude-wrapper attention-answer`, `server/answer-marker.mjs`) writes the same file with the party it actually served, and that attribution is authoritative. When the hook must fill a gap it records `operator` for the operator's arms (the board, `--by operator`, the `attention-next` relay), `manager` only for `supervisor:gate-answerer`, and `other` for anything it cannot prove — so an operator's board answer can never be counted as a manager's. The same path also holds the manager-first carrier (`{"answers": …}` written by `attention-ask`'s `decline`), so the write merges into the existing dict rather than replacing it; a stale marker (older than the reader's 900 s window) is replaced.
6. Anything else lets the modal render as it does today.

The poll budget is clamped below the manifest's 1100 s: the ledger read, the card post and the loop's last subprocess call are bounded at 75 s, rounded to an 80 s overhead, so the budget is 1020 s. A `SUPERVISOR_WORKER_QUESTION_TIMEOUT_S` above the cap is clamped, never obeyed. ⚠️ 1020 s is not a local choice — it is `worker_question_seconds` in `attention-controller`'s `pkg/windows/windows.json`, and rule R17 requires it to be at least the card's route to the operator (goal → topic → fleet → operator = 120 + 300 + 600 s).

The card itself is bounded: `expires_at` is the poll budget plus a 60 s grace, so a question nobody answers leaves the board instead of living forever. No option is marked recommended — the question carried no recommendation, and a first-option default would be a nudge.

## Fail-open, and the coverage signal

Every seam failure exits 0 and leaves the operator's modal in place: a store that is down, an unreadable payload, a **wizard** (more than one question — the same handover rule `agents/gate-relay-send.md` applies to panes), a non-worker session, a kill switch, an answer that names no option.

⚠️ **The timeout is the one arm that fails closed.** A card that was posted and stayed unanswered for the full poll budget (1020 s — the whole route to the operator) refuses the question instead of letting the modal render: the hook exits 2 with `TimeoutRefusalMessage` on stderr — the same wording as the headless park's timeout denial in `pkg/supervisor.go` — so the worker reads a refusal, never an answer, and silence never becomes consent. The record's `reason` stays `no_covering_manager` (the coverage-gap count keeps seeing it) and its `decision` is `deny`. The store's other non-answer terminals (`DECLINED` / `HIDDEN` / `NOT_OPERATOR_ANSWERED`) still allow the modal.

Two reasons are recorded distinctly so a count cannot hide a defect:

| `reason` | Meaning |
|---|---|
| `manager-answered` | the deny was returned; this is a success |
| `no_covering_manager` | the card was posted and nobody answered inside the timeout — the question is REFUSED (decision `deny`) — **the coverage gap** SC8's tab-worker leg counts |
| `answer-named-no-option` | a manager answered, but the text named none of the question's labels — the modal renders |
| `not-a-worker` / `operator-session` | the spawn ledger does not prove a worker, or proves `role: human` — the modal rendered untouched |
| `not-a-tab-session` | a headless worker, which has its own park path |
| `ledger-unreadable` | the spawn ledger could not be read; unknown is not worker |
| `invalid-session-id` | the session id is not path-safe, so it is never used as a file name |
| `DECLINED` / `HIDDEN` / `NOT_OPERATOR_ANSWERED` | the store's own non-answer terminals — the modal renders |

Records land in `~/.local/state/claude-supervisor/worker-question-router/<session_id>.jsonl`; `SUPERVISOR_WORKER_QUESTION_ROUTER_STATE_DIR` overrides the directory.

Kill switch: `SUPERVISOR_WORKER_QUESTION_ROUTING=off` — allows every call and records its own line, so a switched-off hook is distinguishable from a dead one.

## Delivery reach

The carrier this path uses is `claude-wrapper deliver-message`, and its reach is stated in the text its own `--help` prints: a session in the wrapper roster, a session only in the daemon's MCP `list_agents` (a live tab manager), and a session in neither — read that text rather than restating it here.

## What this does not do

- It does not exercise the topic or fleet rungs. The ladder fallback is wired but unproven; that work belongs to [[Prove the Remaining Answer-Path Ladder Rungs (Topic, Fleet, Deadline)]].
- It does not change `recurring-gates.py`. The reading is the same instrument before and after; only the routing path changed.
