# Hand-back contract

The shape a sweep's **read half** and **act half** return to their caller. Nine agents carry it — `agents/goal-sweep-reader.md` and `agents/goal-drive.md` for the manager loop, `agents/fleet-sweep-reader.md` and `agents/fleet-drive.md` for the fleet loop, `agents/round-readings-reader.md` and `agents/goal-spawn-reader.md` for the manager round's readings and spawn legs, `agents/worker-drive-reader.md` for the worker-drive round's read half, `the wrapper's keep-alive tick` for the fleet round's acting leg, and `agents/fleet-round.md` for the fleet round as a whole — and each carries **a pointer to this file** rather than its own copy of the rule. What a leg computes stays in its own agent file; only the shape of what it hands back is here.

**Why one file.** Ten agents returning ten shapes is a liability the caller cannot see. The caller renders one table from whichever leg answered, so a leg that returns prose where verdict lines were expected degrades the round **silently** — the table still renders, nothing errors, and the missing verdict reads as *nothing to report*. The size cap is here for the same reason the shape is: a leg that hands back its whole corpus charges the caller's context for it on every round, and that recurring cost is what this contract exists to remove. The rule was carried verbatim by each agent before this file existed, and a rule carried by ten copies drifts — one copy is amended and the others silently keep the old behaviour.

## The shape

- **Verdict lines and counts, in `key=value` form.** One line per verdict: the key names the verdict, the value carries its count or its short state. The key names are each leg's own and are defined in that leg's agent file — this contract fixes the **form**, never the vocabulary.
- **≤ 1 KB**, measured as the byte length of the text the leg returns — **one sanctioned exception, stated at the end of this section.** A `PreToolUse` guard (`HandbackCapGuard` in `pkg/hook/guard_handback_cap.go`) refuses an oversized `SubagentHandback` from the nine agents whose definition states this cap: the refusal names the size, the cap and what to do, at most two refusals per agent run, then the call is allowed and logged.
- **The hand-back stops at its last required line.** No heading, preamble, table, trailing note or explanation after it: what the leg returns is its counts and any row its own `<output_format>` mandates, and nothing else. Measured 2026-11-21 on a live Fleet Manager's round legs — the keep-alive leg, now `the wrapper's keep-alive tick`, **10 of 20** hand-backs over the cap (1 235–2 563 B), `fleet-sweep-reader` **8 of 20**, `fleet-drive` **9 of 20**, `round-readings-reader` **1 of 1** — every one because it appended a prose `Notes:` block after its counts, while `fleet-round`, whose agent file already stated this rule, complied **8 of 8** at 511–514 B. A rule each leg restates differently drifts; it is stated once, here.
- **Non-empty, and carrying that leg's required set.** An empty hand-back is trivially ≤ 1 KB and satisfies nothing here. The required set is the verdict the caller cannot reconstruct for itself:
  - the **sweep reader** returns the **bucket counts** — every bucket name the runbook declares, with its count, including the ones at zero;
  - the **drive leg** returns the **drive verdicts** — one per row it decided, with the decision.
  - the **readings leg** returns the **four verdict families' counts** — every value of every
    family, including the ones at zero, plus the `stuck` rows named, plus `unrecorded` (live
    sessions in the vault that no **tracked** page records — they carry rows of their own, so
    they are already inside `rows=` and the family counts, and the key exists so an unrecorded
    park reaches the caller instead of only the payload);
  - the **spawn leg** returns the **per-row call shape** — one line per handed-over row under
    exactly one of `open` / `resume` / `held` / `refused`, the four counts summing to the rows —
    truncating only under the size-cap exception below, with the remainder in the payload.
  - the **keep-alive leg** returns the **two digest readings and the act counts** — `legs`
    (`written` = every reading this leg owes landed, each as a count **or** as its own `not-run`
    reason; `UNKNOWN` = a `claude-wrapper fleet-legs` call exited 2 and at least one reading did not land)
    with `legs-reason` (the reason when it did not, `—` otherwise), `lapsed-managers` and
    `dead-workers` (each a count or `not-run`), `dead-scan` (the `--floor` / `--exact` label the
    write used, `—` when `dead-workers` is `not-run` because no count was written and no label
    applies), one count per act (`restarted`, `resumed`, `parked-due`,
    `nudged`, `undelivered`), one count per row list (`crash-loop`, `cannot-tell`), and one
    dropped count per row list (`crash-loop-truncated`, `cannot-tell-truncated`) — including
    the zeros — plus the decision-park readings and their write verdict (`decision-candidates`,
    `decision-resumed-a`, `decision-resumed-d`, `decision-unread`, `decision-persist`), whose
    persisted home is the round's `.decision` (§ Which readings survive the round).
  - the **round delegate** returns the **round's bucket counts, its leg tallies and its own fill
    level** — `round` and the two artifact paths (`digest`, `parks`), `sweep_seconds` (the
    sweep leg's dispatch-to-return wall clock — what makes a bound hit attributable to a
    named leg, `docs/fleet-sweep-budget.md`), every peer bucket
    (`progressing`, `stalled`, `parked`, `finished`, `held`, `orphan`, `collision`, `unmanaged`), the
    drive tallies (`revived`, `blocked`, `reaped`), the keep-alive tallies (`legs`, `restarted`,
    `resumed`, `parked-due`, `nudged`, `undelivered`), `managers-reaped`, the own-parks split
    (`parks-answered`, `parks-routed`, `parks-escalated` — `parks-routed` is row 11's
    trigger (and row 7's routing input)), `context70`, and
    `self-context` — the manager's **own** fill level, the one reading `claude-wrapper context-usage
    --compactable` hides and the reading that stops the loop guessing.
    ⚠️ **A count whose leg was still in flight is `not-run`**, with its reason in the payload —
    the only non-numeric token the counts admit, and it exists so a round with a missing leg
    still has a schema-conformant hand-back to emit instead of waiting and dying. `not-run` is
    for a leg **still in flight**; a delegation that returned nothing usable takes its own step
    file's fallback and carries real counts.
- **The full payload never rides the hand-back.** A leg that rendered a table, classified a set or drafted a batch writes it to disk and hands back the verdict about it. Inlining the payload is the failure this half of the contract removes: it is the same information at many times the size, and it arrives in prose where nothing downstream can check it.
- **The truncation exception — the size cap's only sanctioned exception, homed here rather than in a leg's own file.** A leg whose required set cannot fit, because it is one line per handed-over row, emits its counts plus as many rows as fit and a dropped count **per truncatable list**, and the **payload carries the rest**; the caller reads those rows from the payload and nothing else. That is the only case in which the cap and the per-row required set can both hold, and a batch small enough to fit is never truncated. ⚠️ **One dropped count per list, never one shared `truncated=`** — the keep-alive leg's two row lists carry `crash-loop-truncated=` and `cannot-tell-truncated=`, because a single count cannot say which list lost rows and the reconciliation below would then be unsatisfiable; a leg with a single truncatable list keeps a bare `truncated=`. **The caller reconciles per list** — the rows it printed for that list plus that list's dropped count equal the leg's count for it (`refused=`, `crash-loop=` / `cannot-tell=`), and a mismatch is a row lost in transit, reported as such and never rounded away. Both halves of that rule live here: the leg truncates and names where the rest went, the caller prints the remainder and checks the arithmetic, and neither restates the other's half.

## Which readings survive the round

A hand-back is a message: it dies with the session that read it. So every reading that must be auditable later has a file, and the hand-back carries a **verdict about that write** — never the reading's only copy. This is the distinction that was incidental until 2026-11-13, when the fleet keep-alive leg's four `decision-*` readings existed only in the hand-back (`grep -rl decision-candidates ${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/fleet-handback/` returned **0 files**) and a round's decision numbers could be recovered from a session transcript and nowhere else.

| Reading (fleet keep-alive leg) | Persisted in | Written by |
|---|---|---|
| `lapsed-managers`, `topicless-goal-managers`, `dead-workers` | the round's `.digest`, `LEGS` section | `claude-wrapper fleet-legs --leg <key> --count` |
| `decision-candidates`, `decision-resumed-a`, `decision-resumed-d`, `decision-unread` | the round's `.decision` | `pkg.PersistDecisionPark` (the Go decision-park leg) |
| the full `crash-loop:` / `cannot-tell:` lists, when truncated | the round's `.keepalive` | the leg's own atomic write |

The `.decision` file carries `round=`, `written_at=`, `status=` (`ok` / `unread`) and the four readings on one line. ⚠️ **`status=` is not decoration:** a round whose tasks dir could not be read writes zeros, and a healthy round with nothing parked writes zeros too — the status is what tells a later reader which one it is holding, and `decision-unread=1` is the sentinel a failed read carries.

**Message-only, and deliberately so:** the act counts (`restarted`, `resumed`, `parked-due`, `nudged`, `undelivered`), the per-list counts (`crash-loop`, `cannot-tell`), `dead-scan`, `park-nudge:`, and the verdicts that describe the writes themselves (`legs`, `legs-reason`, `decision-persist`). They report what the leg **did this round**, which the next round does not need to re-read; a criterion resting on one of them is resting on a transcript, and should be moved onto a file before it is relied on.

⚠️ **A failed write is a verdict, not silence.** `legs=UNKNOWN` (the digest) and `decision-persist=FAILED` (the `.decision`) are the two shapes this leg reports instead of quietly leaving a reading message-only — the caller renders them as an unpersisted reading, never as a measured one.

## Where the full payload goes

The paths are siblings under one directory, keyed by the subject slug — the subject lowercased with non-alphanumerics collapsed to `-`. They are separate files rather than fields of one record because they hold different things and can legitimately disagree; that disagreement is the point. ⚠️ **One row below is keyed by ROUND, not by subject** — the hand-back signal, whose name is the round id — and it is the only exception to this section's keying.

| Written by | Path | Holds |
|---|---|---|
| `claude-wrapper manager-predispatch --write-payload` | `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-predispatch/<slug>.table` | the table the sweep reader rendered, byte-for-byte, carrying the render's own mtime |
| `manager-predispatch --save` | `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-predispatch/<slug>.json` | the gate's verdict — digest, table, `recorded_at` |
| the caller | `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-predispatch/<slug>.tracked.txt` | the tracked set the caller resolved |
| the caller, from the drive leg's `Audit` block | `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-predispatch/<slug>.verdicts.json` | the drive leg's per-row audit, cached so the next round does not re-audit cold |
| `claude-wrapper round-readings` | `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-receipts/<slug>.readings` | the four verdict families, one record per tracked row — the document the sweep reader refuses to render without |
| `agents/goal-spawn-reader.md` | `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-predispatch/<slug>.spawn` | the per-row spawn decision — each gate it read, the reason it held, and the call shape the caller executes |
| `manager-receipt --handback --branch fleet` (run by `agents/fleet-round.md` § 5) | `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/fleet-handback/<round>.round` | **the round's completion signal, not a reading** — its PRESENCE says the delegate returned, and its absence while the receipt is open is what `--start` / `--finish` call *in flight*. The one reader of its body is `claude-wrapper check fleet-screen`, which takes the hand-back's `blocked=<n>` from the counts line the delegate writes there. |
| the sweep reader, then the round delegate | `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/fleet-handback/<round>.digest` | **the sweep's render, which the manager reads** — the delegate appends the `NEEDS-INPUT ROUTED` block and the `DRIVE BLOCKED (drive leg verdicts — not the feed gates)` block, whose row count equals the hand-back's `blocked=<n>` (`none` at 0, `not-run` when the count is) |
| the round delegate, from router row 20 | `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/fleet-handback/<round>.render` | **the round's rendered output shape, the archive** — written by the delegate; the manager never reads it |
| the round delegate, from router row 20 (`claude-wrapper fleet-screen`) | `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/fleet-handback/<round>.screen` | **the one-screen short form** — written by the delegate from the render, the open-items ledger and the attention board, and printed by the manager verbatim **after** its row 19 tail |

⚠️ **In `fleet-handback` the manager reads only `<round>.screen` and `<round>.digest` — no other file there, no listing of the folder.** The other files in that directory (`.render`, `.round`, `.drive`, `.parks`, `.freeable`, `.sent`) are the delegate's. Whether a round is finished or still in flight is the exit code of the receipt calls the round makes anyway, never those files: `manager-receipt --start --branch fleet` exits 13 with `ABSORBED … in flight` while the previous round's delegate has not handed back and 0 once it has; `manager-receipt --finish` exits 13 while this round's delegate has not handed back. Never call either only to ask — neither is read-only; no read-only probe exists.

⚠️ **`<round>.render` exists because the render cannot travel in either other channel.** Returned as hand-back text it would break the ≤ 1 KB cap this file exists to enforce; printed by the delegate to its own chat it would land in a headless transcript the operator never sees. So the delegate **computes** the render and writes it here, and the manager never reads it; the delegate writes the one-screen `<round>.screen` beside it and the manager **prints** that — which is also what makes the row-19-before-render order possible: the tail judges the manager's own `re-arm` epoch and receipt and must reach the operator's block, so it runs before the print, not after.

⚠️ **Absence is meaningful, and it is not an empty render.** A delegate that hands back early on its `--budget` exit 14 skips row 20, so `<round>.render` does not exist for that round — the tail's `claude-wrapper fleet-screen --append-tail` then writes a minimal `<round>.screen` carrying the tail's verdict lines (e.g. `INCOMPLETE ROUND — skipped: …`) and the manager prints that, saying the render was `not-run`, rather than printing an empty block that reads like a quiet fleet. That distinction is the same one `not-run` carries in the hand-back counts.

⚠️ **The `<round>.round` file is the one artifact here that is a signal rather than a payload.** Every other row carries something a reader consumes; the round's state is read from this one's existence alone, which is why it is written by the delegate itself at the end of its turn. ⚠️ **Its name comes from the round id the delegate was DISPATCHED with, not from the current receipt** (`--handback --round <id>`): a delegate that outlives a forced close would otherwise write its successor's file and let that successor's tail close early, recording a window shorter than the round it names. A delegate that dies without writing it leaves a round that must be closed with `--finish --force --reason` — and only after its turn is shown to be gone, because age alone does not prove that.

⚠️ **The store is the producer, not the sweep-gate snapshot.** `~/Library/Application Support/attention-controller/sweep-gate-loop/<vault>/<subject>.snapshot.json` is a different file on a different cadence, and it carries no bucket concept — a per-bucket set is never obtainable from it. The rule and its measurement have one home: `docs/fleet-surface.md` § Session end.

## What this file does not own

Each leg's checks, classifications, thresholds and render stay in its own agent file, and its caller's dispatch contract stays in the calling command. In particular this file does **not** state which verdicts a leg must produce beyond the required set above, how a leg measures its own output, or when a caller reads a payload back — those are the leg's and the caller's own rules, and restating them here would give each a second home.
