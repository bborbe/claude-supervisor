# Worker question routing — a tab worker's `AskUserQuestion` reaches its manager

The `question` family's counterpart to `docs/permission-allowlist.md` § *A tab worker's permission gate — the decided path*. Permissions have a decided path; questions did not, and that gap is what `recurring-gates.py --by-answerer` measures as the `in-pane` bucket.

## The defect

For the window `2026-11-10→11-17`, `recurring-gates.py --by-answerer` reads **160 of 290** worker question opens answered `in-pane` — the operator's own keystroke in the worker's own pane. The headless path already routes a worker question through its manager (`Manager answer, via supervisor:`); a **tab** worker's `AskUserQuestion` renders a modal in its pane and nothing offered a manager a way to answer it.

All 160 carry a pane: `recurring-gates.py:440` keeps an `in-pane` attribution only when the session has a pane, and renames the non-paned case `answered-unattributed`. So the population is tab workers, not headless ones.

## Why `PreToolUse` and not a store card alone

A card the manager answers does not reach a worker sitting on a rendered modal. `PreToolUse` is the only hook event that fires **before** the modal draws, and its deny text is handed to the model as the tool result — the same channel the global rules already read (`Supervisor Deny Is Operator Answer`, `Supervisor Manager Answer Prefix`).

`PermissionRequest` cannot do it: it is a permission event and does not fire for `AskUserQuestion`.

## The path

`hooks/hooks.json` declares `scripts/worker-question-router.py` as a second `PreToolUse: AskUserQuestion` hook, after `manager-menu-guard.py`, with a 320 s timeout.

1. A **manager** session is not routed — its menu is `manager-menu-guard.py`'s business, and routing it back would loop.
2. A **worker** session's single question is posted as an attention card through `attention-ask.py`'s `post_question` — **not** its `post` CLI. The CLI's manager-first gate refuses a worker's post and delivers the question as a *message* to the manager, which creates no card to poll; `post_question` writes the card the covering manager's existing gate feed routes. The card is a routing target, not an operator ask, and the gate's purpose (keeping worker questions off the operator board) is served by the feed, which answers the card.
3. The hook polls the card (`attention-ask.py poll`). `OPEN` keeps waiting; `ANSWERED: <text>` is matched against the question's own option labels.
4. On a match the hook writes the `<sid>.answer.json` marker (`answerer_kind: manager`) — the file `~/.claude/hooks/attention-log.py` reads when it stamps the close line — and exits 2 with `Manager answer, via supervisor: <option>`, which the worker adopts as the answer.
5. Anything else lets the modal render as it does today.

## Fail-open, and the coverage signal

Every failure exits 0 and leaves the operator's modal in place: a store that is down, an unreadable payload, a **wizard** (more than one question — the same handover rule `agents/gate-relay-send.md` applies to panes), a non-worker session, a kill switch, an answer that names no option.

Two reasons are recorded distinctly so a count cannot hide a defect:

| `reason` | Meaning |
|---|---|
| `manager-answered` | the deny was returned; this is a success |
| `no_covering_manager` | the card was posted and nobody answered inside the timeout — **the coverage gap** SC8's tab-worker leg counts |
| `answer-named-no-option` | a manager answered, but the text named none of the question's labels |
| `DECLINED` / `HIDDEN` / `NOT_OPERATOR_ANSWERED` | the store's own non-answer terminals |

Records land in `~/.claude/state/worker-question-router/<session_id>.jsonl`; `SUPERVISOR_WORKER_QUESTION_ROUTER_STATE_DIR` overrides the directory.

Kill switch: `SUPERVISOR_WORKER_QUESTION_ROUTING=off` — allows every call and records its own line, so a switched-off hook is distinguishable from a dead one.

## What this does not do

- It does not exercise the topic or fleet rungs. The ladder fallback is wired but unproven; that work belongs to [[Prove the Remaining Answer-Path Ladder Rungs (Topic, Fleet, Deadline)]].
- It does not change `recurring-gates.py`. The reading is the same instrument before and after; only the routing path changed.
