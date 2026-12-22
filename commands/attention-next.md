---
description: What's next on the attention stack — show open items, answer one in chat, and deliver the answer to the session that asked
allowed-tools:
  - Bash(claude-wrapper:*)
  - SendMessage
argument-hint: "[ITEM_ID ANSWER...]"
---

The conversational arm of the attention stack. Two modes, picked by `$ARGUMENTS`.

**No arguments — the pull ("what's next?").** Run exactly:

```bash
claude-wrapper attention-answer next
```

Print the output verbatim, then stop. Each item shows its `item_id`, its question, and how an answer would travel — `TARGET: <name>` (a session to message), `UNDELIVERABLE: <reason>`, `answerable here with --decision allow|deny (delivered by supervisor poll)`, or `not answerable here (<mechanism>)`.

**`ITEM_ID ANSWER...` — answer one item.** The first token is the item id; the rest is the answer text, verbatim.

1. Run exactly, adding `--decision` **only** when `<ANSWER>` is exactly `allow` or `deny`:
   ```bash
   claude-wrapper attention-answer answer <ITEM_ID> [--decision allow|deny]
   ```
   A `permission`-class item **needs** the flag and is refused without it. On a `message`-class item `allow` / `deny` is stored as the item's verdict, and any other value is stored as the chosen option's label -- so pass the card's own label when the operator picked one, and a value that is neither a verdict nor one of the card's options is refused before anything is written.
2. Branch on the output — never on anything else:
   - `ANSWERED:` then `DELIVERED: <session>` → do **not** send anything: the command delivered the answer to the card's producer session itself. Report the item id and the recipient.
   - `ANSWERED:` then `DELIVERY_FAILED: <why>` → do **not** call `SendMessage`; the answer is recorded and the command's printed `RETRY: claude-wrapper deliver-message …` line re-sends it. Report the item id and the failure, and run the retry line when asked.
   - `ANSWERED:` then `TARGET: <name>` → call `SendMessage` with `to` = `<name>` exactly, and `message` = `Operator answer, via attention stack (item <ITEM_ID>): <ANSWER>`. Report the item id and the recipient.
   - `ANSWERED:` then `DELIVERY: delivered by <carrier>` → do **not** send anything. Report: the verdict was delivered and the store recorded the carrier's attempt. **There is no session to message here**, and messaging one would be a relay — a session cannot release another session's parked gate.
   - `RECORDED:` then `NOT_DELIVERED: <failed|held> by <carrier>` → do **not** send. Report: the verdict is stored but the carrier could not settle the park (`failed`) or left it for the operator (`held`) — **the asking session is still parked**, and the gate must not be reported as answered.
   - `RECORDED:` then `UNCONFIRMED: <why>` → do **not** send. Report: the verdict is stored but no carrier reported delivery within the wait — **the asking session may still be parked**; do not report the gate as answered.
   - `ANSWERED:` then `UNDELIVERABLE: <reason>` → do **not** send. Report: the item is answered in the store, but the answer was not delivered — `<reason>`.
   - `ALREADY_ANSWERED:` → do **not** send; another arm's verdict landed first. Report it.
   - `ITEM_CLOSED:` → do **not** send. The card left the queue before this answer arrived and **no verdict was recorded** — the gate was **not** released. ⚠️ **Do not name a cause.** The store does not record why it left: a cleared card, a withdrawn one and one whose producer exited all leave the same no-actor record, so the line says the cause is not recorded and a report must repeat that rather than pick one. Report it.
   - `LOST:` → do **not** send; the store refused the write with a 409 whose body carried no code this arm could read, **or none it knows**, so which of the two above happened is **unknown**. Report it.
   - `REFUSED:` / `FAILED:` → report the line verbatim; do not send.

3. **Record the attempt — this command is the arm that ATTEMPTS delivery, so this is where the trail is written.** Run exactly:

   ```bash
   claude-wrapper attention-answer attempt <ITEM_ID> --outcome delivered|failed
   ```

   Which outcome, per the branch taken above:

   | Branch above | Outcome | Why |
   |---|---|---|
   | `DELIVERED: <session>` | `delivered` | The command delivered the answer itself. |
   | `DELIVERY_FAILED: <why>` | `failed` | The answer is recorded but the command could not deliver it; retry with the printed `RETRY:` line. |
   | `TARGET:` and `SendMessage` returned without error | `delivered` | The answer reached the session. |
   | `TARGET:` and `SendMessage` **errored** | `failed` | A carrier looked and could not deliver. |
   | `UNDELIVERABLE: <reason>` | `failed` | The attempt failed at target resolution; nothing was sent. |
   | `DELIVERY: delivered by …` / `NOT_DELIVERED:` / `UNCONFIRMED:` | **nothing** | The supervisor server delivers the verdict and records its own attempt — these lines are that record, read back. Posting here would record an attempt by an arm that delivered nothing. |
   | `ALREADY_ANSWERED:` / `ITEM_CLOSED:` / `LOST:` / `REFUSED:` / `FAILED:` | **nothing** | No attempt happened — another arm won the compare-and-set, the card had already left the queue, or the answer was refused before any delivery was tried. ⚠️ Recording `failed` here would claim a carrier tried and could not deliver, which is a different and false statement. |

   ⚠️ **Never record at answer time.** An attempt is a fact about the carrier, so writing it where the *answer* is recorded would make every answer read as attempted — the exact defect this trail exists to close. The store stamps the attempt's time from its own clock, so this command cannot date its own attempt.

   ⚠️ **Requires attention-controller ≥ `v0.30.0`**, which adds the attempt endpoint. Against an older store the `attempt` call fails with `FAILED:`; that is a missing endpoint, not a failed delivery, so report it as such and do not retry the delivery.

The store is written **before** the message is sent, and only the arm that wins the store's compare-and-set sends — so two arms answering the same item deliver exactly one answer. Never retry an `ALREADY_ANSWERED`, an `ITEM_CLOSED` or a `LOST`, and never guess a recipient for an `UNDELIVERABLE` item: a bare name shared by two sessions reaches the wrong one.

Only the operator's own words go into `ANSWER`. This command relays an operator answer; it is not a channel for a manager's own decisions. A `permission` item is answered here with an **explicit verdict** and is delivered by the **supervisor server polling the store**, never by this command — a relay is permission laundering even when the action looks small, so this command never messages a session about a permission item.
