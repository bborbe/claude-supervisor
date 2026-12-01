---
status: completed
summary: Board delivery now refuses a card naming a gate other than the current park, recording a terminal :park-gone attempt, with tests and a changelog entry.
execution_id: claude-wrapper-answer-request-id-exec-017-match-answer-by-request-id
dark-factory-version: v0.198.17
created: "2026-11-29T00:30:00Z"
queued: "2026-11-28T23:57:30Z"
started: "2026-11-28T23:58:33Z"
completed: "2026-11-29T00:06:58Z"
---

# Match a board answer to the gate it names, not the producer's current park

<summary>
- The board delivery arm joins an answered card to its producer's **current** park and never reads the card's own request id.
- A producer runs many parks over its life, so a card answering an earlier gate can settle a later one.
- The arm now refuses a card that names a gate other than the current park, before it builds an answer.
- The delivery trail records the refusal with a distinct reason, so it is not mistaken for a retryable failure.
- A card that names no gate (one that predates the route) keeps the existing freshness join.
- The message and permission arms both inherit the check.
- A changelog bullet records the fix under Unreleased.
</summary>

<objective>
Make a board answer settle only the gate it names, so an answer meant for an earlier park can never release or block a later one. The join by request id is the only per-request identity the store carries; the current-park lookup alone is a producer-level join and is the defect.
</objective>

<context>
Read `README.md` for the build gate (`make precommit`). Match the file's error style: `errors.Wrapf(ctx, err, ...)`, never `fmt.Errorf`.
Read `pkg/board.go` — `BoardDelivery.deliver` (resolves the session by `item.ProducerID`, takes `session.Question`, calls `answerFor`) and `stale` (the freshness join the arms use).
Read `pkg/answer_close.go` — `cardSettlesPark`, the other join: it already matches on `item.RequestID` when present, and falls back to `stale` + `cardNamesTool` when the card names no gate.
Read `pkg/board_test.go` — the `board delivery` suite, `parkedSession`, `permissionItem`, `boardSupervisor`, and `fakeBoardStore`.
</context>

<requirements>
1. In `pkg/board.go`'s `deliver`, after `question := *session.Question` and before `answerFor`, add: when `item.RequestID != ""` and `item.RequestID != question.RequestID`, log the refusal and return `nil` **after** recording a terminal attempt.
2. Record the terminal attempt through the existing store: `RecordAttempt(ctx, item.ItemID, d.carrier()+":park-gone", "failed")`, guarded by the same `if d.Store != nil` the two existing call sites use. The `:park-gone` suffix is the reason; the outcome vocabulary stays `failed`. If the record call fails, log it and still return `nil` — the mismatch is permanent, so returning the error would re-watch the card and retry it forever.
3. Keep the existing path unchanged when `item.RequestID` is empty: a pre-route card still goes through `answerFor`, whose `stale` guard decides.
4. Do not change `answerFor`, `cardSettlesPark`, the retry loop, or the message/permission arm guards.
5. Tests in `pkg/board_test.go`: (a) with a headless session (so the card would otherwise settle), a card carrying `RequestID: "req-old"` while the session's `Question.RequestID` is `"req-1"` is refused — `boardSupervisor.answered` stays empty, and the recorded attempt is `item-1=failed` whose carrier is exactly `claude-wrapper:board:park-gone`; (b) a card carrying the matching `RequestID` still settles; (c) a card carrying no `RequestID` behaves exactly as before; (d) `fakeBoardStore.RecordAttempt` also appends `carrier` to a new `carriers []string` field, so (a) asserts the `:park-gone` carrier; (e) a `message` card carrying `RequestID: "req-old"` and an answer value is refused too. Test (a) must fail on the pre-change tree.
6. In `pkg/board_test.go`, add a `boardStore.RecordAttempt` case against `httptest`: it POSTs `/api/1.0/attention/item-1/attempt` with body `{"carrier":"claude-wrapper:board:park-gone","outcome":"failed"}`, so the new carrier crosses the real serialization and not only the fake.
7. In `pkg/board_test.go`, add a `boardStore.Get` decode case against `httptest` returning `{"item_id":"item-1","state":"answered","request_id":"req-1"}` and assert `item.RequestID == "req-1"`. The guard is a silent no-op if the single-item read omits the field.
8. Add one bullet under `## Unreleased` in `CHANGELOG.md` (create the heading above the newest version section if absent): the delivery arm now refuses a card that names a gate other than the current park and records the refusal as `failed` with a `:park-gone` carrier.
9. Before finishing, re-run `<verification>` and confirm it passes; re-read `<summary>` and confirm each bullet is observably true of the change.
</requirements>

<constraints>
- Do NOT commit — dark-factory handles git.
- The existing `stale` freshness join is unchanged for cards without a request id.
- No new store outcome; the attempt uses the existing `failed`, distinguished only by the carrier suffix.
- Existing tests must still pass.
</constraints>

<verification>
make precommit
</verification>
