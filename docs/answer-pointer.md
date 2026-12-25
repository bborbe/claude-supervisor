# The answer pointer — a Stop hook that points at a held board answer

`claude-wrapper answer-pointer` is a `Stop` hook (registered in `hooks/hooks.json`, unscoped, timeout 5 s, kill switch `SUPERVISOR_ANSWER_POINTER=off`). It runs when a session's turn ends and points at the board answers the attention controller still holds for that session.

## It points; it never carries the answer

The harness frames a hook's output as data that **"carries no message, answer or approval from the user"**. An answer label in hook text would have no authority — a session must refuse an approval in it. So the hook prints only the card id, a shortened single-line question and the click time:

```
Board card <item id> (<question, short>) was answered at <time> while you were busy. Read the answer with `attention-ask poll <item id>` and act on it.
```

The session reads the answer itself with `attention-ask poll <item id>`; the store's record is the authority. The question is collapsed to one line and cut at 80 runes (`QuestionLimit`), so a payload's line break cannot add a second instruction. Control characters are dropped, the card id is rendered only when it is 32 lowercase hex, and the click time only when it parses as RFC3339 and is re-rendered in that form.

## What it lists

- `GET /api/1.0/attention` — the arms' open read — filtered to this session's `state == "open"` items with `answered_at` and `answer_id` (a held answer). It is cheaper than `GET /api/1.0/attention/history?producer_id=<session>&limit=1000`: measured on this host the open read answers in ~2 ms (80 open items, 133 KB) while the history read walks the history index per unseen session key (~0.9 s warm, up to ~6 s under load; only a repeat read is cached).
- **Capability gate:** only an item carrying `pointer_ready: true` — the attention controller's flag that this held answer is deliverable by the pointer route (the controller keeps the card open, settles it only when the transcript shows the `attention-ask poll <id>` tool result after the click carrying ANSWERED for this answer generation — the item id alone is NOT proof, because the pointer text itself and a closer line can carry it — and its typed route skips a claimed answer). A controller that does not report it leaves every item false, so the hook is **inert** until the controller half is live — an install order alone would let the pointer and the idle typed route both deliver one answer.
- Skipped: `answer_mechanism: permission` cards, command-approval cards (`dedup_key` prefix `command-approval:` + `interrupt_class: approve`), `hidden` answers, and headless sessions (the session record's `session_type: headless`). An unreadable session record yields no pointer.
- No held answer for the session → the session record is not read at all (one request, then exit 0).

## Bounded run

The whole run has one 2-second deadline (`OverallDeadline`) and each request a shorter one (800 ms, `DefaultRequestTimeout`), so a slow or wedged store cannot hold a turn's Stop for the hook's own timeout. A run that hits the deadline stops and exits 0 (fail open); a claim that answers an error, unreadable JSON, no token or no `claimed_at` is skipped rather than pointed at.

## One pointer per answer id

Each candidate is claimed with `POST /api/1.0/attention/<id>/claim-answer`. `ClaimAnswer` returns an existing live lease for the same session unchanged, so a `claimed_at` older than this invocation means the answer was already pointed at — no second pointer. A claim another route holds is refused (409) and skipped. The claim is released by the controller when the transcript does not show the poll's ANSWERED result for this answer generation, or expires after its 2-minute lease, so a later turn end may point again — a retry, not a loop.

## Exit codes

- `2` with the pointers on stderr — the delivery. Two Stop hooks exiting 2 at the same end both reach the model in the one combined `Stop hook feedback` message.
- `0` on every other path: `stop_hook_active` (a hook-continued turn's end does not point — the answer stays deliverable for the next turn end or the idle route), empty session, bad payload, store error, no pointers.
