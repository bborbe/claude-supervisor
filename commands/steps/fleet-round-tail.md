---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Fleet round tail

When: every tick

## The round's receipt — the mechanical check that the steps ran

`commands/fleet-drive.md` is a router map: it names the steps and the condition under which each is read, and nothing verifies that any of them ran. A round can therefore arm its wakeup, take the readings and render exactly like a full one, while the digest was never written and nothing on the round's own tail said so.

Measured 2026-10-30: the fleet round ran `manager-liveness --arm` twelve times across a window in which **no digest was written for 6h38m**, and no line of that round's output distinguished it from a complete one.

```bash
claude-wrapper manager-receipt --check --subject "Fleet Manager" --branch fleet
```

It prints `INCOMPLETE ROUND — skipped: <step> — <why>` for every field that does not resolve to an artifact produced **this round**, and exits **11**; a full round prints nothing and exits **0**.

⚠️ **Capture this output to a FILE and append it to both `<round>.screen` and `<round>.render`** with `claude-wrapper fleet-screen --round <round> --append-tail <path to the file holding the captured check output>` (the flag takes a file path, not the text), then print `<round>.screen` verbatim — never read `<round>.render`. In `fleet-handback` the manager reads only `<round>.screen` and `<round>.digest` — no other file there, no listing of the folder. The helper appends only the verdict lines (`INCOMPLETE ROUND`, `ROUND OVER BUDGET`, `NO-ARTIFACT ROUND`, `REFUSED LEG`, `debt: `, `skipped: `) and skips a line already present, so the archive stays complete and the short form's token counts stay equal to the render's. On a round whose row 20 was skipped (budget exit 14) `<round>.screen` does not exist yet; the helper then writes a minimal screen carrying the verdict lines so they still reach chat. ⚠️ **The helper's own output is the confirmation the write landed** — it prints each path it wrote with its line count and byte count, and says so when the round has no render; never tail or read `<round>.render` afterwards. ⚠️ **The tail's blocked rows come from the digest's `DRIVE BLOCKED (drive leg verdicts — not the feed gates)` block** — read them there; never from `<round>.drive` or `<round>.render`.

⚠️ **Four verdicts, not one.** `ROUND OVER BUDGET — ran <n>s, duration budget <m>s (longest of <k> recorded rounds + <s>s)` with exit **16** is a THIRD state: the round wrote every step it owed and still ran longer than this subject ever runs, so it is STALLED rather than incomplete. The fleet subject is where this fires most, because the round's own duration sits in the tail the cadence p90 discards by construction. Surface it in the tick's render beside the `INCOMPLETE ROUND` lines — a stall that appears only in an exit code nobody reads is the same invisibility this check exists to end. `NO-ARTIFACT ROUND — ran <n>s, duration budget <m>s; no sweep artifact recorded` with exit **17** is the FOURTH: the round ran past its budget and its sweep recorded nothing (`fields.sweep` absent, `fields` non-empty), measured on `elapsed = now - round_started_at`. It outranks `INCOMPLETE ROUND` (11) so a long round with a missing sweep does not read as an ordinary skip. The budget is the subject's own LONGEST recorded round from its `.durations` ring plus the same `SLACK`, and is inert below four deduped samples, so a subject with a short ring can never produce it.

⚠️ **The line is positive on purpose.** The rounds measured on 2026-10-31 that skipped their digest had *already* dropped `Snapshot written` from their render, so an absence-based signal would have passed on exactly the rounds this exists to catch. Only a string that cannot exist at the pre-change revision discriminates — which is why the sentinel comes from the script rather than from a sentence a model is asked to remember.

## The acting legs' verdict — RETIRED

The fleet round's keep-alive acting leg was RETIRED in v0.367.0 (`0bfff171`): the wrapper's
keeper is the sole keep-alive authority. There is no `LEGS` section in the digest and this tail
no longer runs `claude-wrapper fleet-legs --status` / `--check`. The receipt check above and the debt
below are unchanged.

## The debt — what makes the verdict outlive its round

The sentinel reports on the round that printed it, and it dies with that round: `--start` clears `fields`, so one round later nothing records that a step was skipped. Measured 2026-10-31: **five of twelve** post-deploy rounds armed and never wrote a digest. One printed the line (11:50); four never ran this check at all (10:42, 11:00, 13:11, 13:27); and the 13:27 round rendered a whole-round closer ending `⏰ Next: the 13:43 fleet round` with no digest behind it. The evidence was gone by the next round in every case.

So `--check` also writes the skipped steps to `<slug>.debt` beside the receipt, and **`--start` deliberately does not touch that file**:

```bash
claude-wrapper manager-receipt --debt --subject "Fleet Manager" --branch fleet
```

It prints `debt: <step>` per open step and exits **12** while any step is owed, **0** when clear. ⚠️ **It also exits 2, and that is a third state — not a clear one.** `--debt` returns 2 when it cannot read the debt file or cannot write the verdict (`debt()`, `claude-wrapper manager-receipt`), and it prints **nothing to stdout** in that case, only a reason to stderr. The `--debt && <leg>` chain fail-closes either way, but the render must not: see `commands/steps/output-shape.md` item 11, which branches on the exit code rather than on empty output for exactly this reason. The non-sweep drive leg chains it — `--debt && <leg>` in `commands/steps/drive.md` — so a round that owes a sweep cannot spend itself on the drive leg instead. (The keep-alive leg that also chained it was retired in v0.367.0, `0bfff171`.) `--only` scopes the exit code, never the record, so this check still sees the full debt. The debt is rewritten on every evaluation, so a round that does its work pays it simply by passing.

⚠️ **`--debt` RE-EVALUATES the round in progress; it is not a read of the file alone.** This is load-bearing and it was a defect in the first cut. The gate sits at router rows 5 / 5b / 5c and the tail's `--check` at row 19, so a file-only read judges every round on the *previous* round's verdict: a round that had already swept would still be blocked by a debt it had paid, and the round that actually skipped would never be blocked at all — the exact inversion of what the gate is for. `--debt` therefore recomputes the skip set from the current receipt and the `.arms` ring (the same `_skips()` `--check` uses), rewrites the file with it, and only falls back to reading the file when the round cannot be judged at all — no receipt, or its window lapsed. Two consequences worth naming: a round that skips is blocked **on its own receipt**, which is the prevention; and a round that runs its legs but never its tail still records its own skip, because the gate is a writer too.

⚠️ **Exit 12 means "skip this leg", never "end the round".** A round that stopped at a gate would not wedge anything — `--debt` and this check both rewrite the debt, so the next round that does its work pays it by passing. What it loses is the **verdict**: the gate prints `debt: <step>` and `output-shape.md` item 11 renders those lines, so the step names do reach the operator — but only this check names *why* each step was skipped, and only the full output shape puts that beside the round's own report. Ending the round early leaves the reason unrecorded.

⚠️ **The `debt: chat-block — …` line is a REPORT, not a gate.** `--debt` and `--check` also compare the PREVIOUS round's printed chat block — the assistant text block starting with that round's `<round>.screen` first line in the manager's transcript (`--session`, default `$CLAUDE_CODE_SESSION_ID`) — against `<round>.screen` itself, and print `debt: chat-block — round <round>: <why> — print <path> verbatim; re-read the step file after a compaction or a changed plugin version` when it differs or is absent. It fires one round late by construction (the chat block is printed after the round's tail) and it **never changes an exit code**: it prints on exit 0 too, so a round that already did its work is never refused and the drive leg's `--debt && <leg>` chain still runs. The first remedy is a re-read of the step file: a compaction can drop the loaded command text and a plugin reload does not rewrite text already in the session's context.

`--abandon --step <step>` is the single recovery verb: it removes one step from the debt, records it timestamped in `<slug>.abandoned`, and prints `abandoned <slug> <step>`. `check()` honours a payment only inside the round's own window, bounded at both ends, so neither an old abandonment nor a clock-jumped one can excuse the step. Use it when the round genuinely will not do that step.

⚠️ **Never block the arm instead.** `fleet-keeper` (launchd, `StartInterval` 60 s) reads the digest ledger and resumes a round it sees as lapsed, so a refused arm becomes a crash loop rather than a recovery. The guard sits where the round *reads*, not where it arms.

⚠️ **`--branch fleet` is load-bearing, not decoration.** The fleet round writes its liveness under `fleet--fleet-manager` (the slug `manager-liveness` builds from `--branch fleet`); a receipt keyed on the bare `fleet-manager` reads a file the arm step never wrote, so every round would report `skipped: re-arm` whether or not it armed. The same flag is what makes `--start` / `--record` write the receipt this check reads — a round that records under one slug and checks under another reports `skipped: receipt`.

⚠️ **The fleet tier owes two steps, not the goal tier's four:** `re-arm` (an arm epoch **inside** the round window, read from the `.arms` ring — the file's existence proves nothing, since a ring survives from earlier rounds and `manager-liveness:345` empties it at the first arm after a stand-down) and `digest` (the sweep reader's rendered payload, identified by its own `DIGEST … sessions … snapshot written:` opening line). A missing digest is reported as `skipped: digest`, never folded into `skipped: sweep`.

⚠️ **Surface every `skipped:` line in this tick's render, and re-arm regardless of the verdict.** An exit code nobody reads is the failure this check exists to end: a round that printed `skipped: digest` into a Bash result and then rendered a complete-looking table has replaced one silence with another. The tail runs **before** the output-shape row for exactly that reason — a skip discovered after the render cannot reach the block the operator reads.

⚠️ **Re-arm regardless.** The verdict is a report, not a brake: a round that skips a step still arms the next one, so the fleet is not left unwatched by the very check that found the gap.

⚠️ **Run it at the tail, against the round that just ran.** The check reads the receipt `--start` opened this round, so running it before the round's own steps have run reports the round as empty — correctly, and unhelpfully.

⚠️ **What this check catches, stated exactly — because a check that over-claims is worse than one that says where it stops.**

- **Catches: a round that opened its receipt and skipped a step.** The arm missing → `skipped: re-arm`; the digest missing → `skipped: digest`. That is the measured 2026-10-30 shape and the reason this row exists.
- **Catches: a round whose receipt is older than its own window** — reported as `skipped: receipt`, because `--check` refuses a round that started more than `observed_period() + SLACK` ago (`period + 180`, or the declared interval plus the same `SLACK` before four arms exist).
- **Catches, one round late: a skipped step that nothing read.** `<slug>.debt` is a file, not a render, so `--debt` fires on a round that never ran this check — the 13:11 and 13:27 shape — and on every round after it until the step is done or abandoned. It does not require this tail to have run, which is the property a printed line cannot have.
- **Does NOT catch: a round that skips a step and reaches neither this check nor a gated leg.** The debt is written by `check()` **and by `--debt`**, so a round that runs any of the three gated legs records its own skip even when it never reaches the tail. The call sites that write it are **six**: this check (row 19), the three gated legs (rows 5 / 5b / 5c), the `--debt` call inside `output-shape.md` item 11 (row 20), and `--abandon`. Item 11 runs on every tick, so a round that skips its sweep but still renders its output records its own skip there. A round that makes *none* of those six calls — no gated leg, no render, no tail, no abandon — records nothing of its own, and `--debt` fires on the round after it only when an *earlier* evaluation left the debt open. Read the two halves separately: the **read** never depended on the tail having run, and the **write** now needs only one of six calls rather than the one at the end. That residual is why the arm is never blocked and why the attention-controller `fleet-digest-notify` tick (`pkg/fleet-digest-notify-job.go`) still exists — the debt carries a skip that was seen, it does not manufacture one that nothing looked at.
- **Does NOT catch: a round that skipped `--start` itself.** The previous round's `round_started_at` and `fields` survive, the new arm and digest are recorded into that stale receipt, and both predicates resolve against the *previous* window — so one such round can read green. It is bounded: the stale window lapses within `period + 180` (≈18 min at a 15-minute cadence), so at most one round is masked before `skipped: receipt` starts firing. Closing it needs a witness outside the receipt — a per-round id compared against the `.arms` ring — and a wrong guess there produces a false red on a healthy round, which is the failure this whole check exists to prevent. Named here rather than fixed blind.
- **Does NOT catch: a round that never ran at all** — a hand-assembled substitute never reads this router table, so no tail row fires. That shape is attention-controller's 60 s `fleet-digest-notify` tick's job (`pkg/fleet-digest-notify-job.go`): it ages the newest digest independently of any round, and re-fires while the age keeps rising. Neither check substitutes for the other.

## Open the rows the blocker card confirmed

Row 16b (`commands/steps/flagged-drive.md` step 0) runs in the delegate, which holds no open path. On
an **answered** blocker card it approves the confirmed `approve` rows and appends every confirmed
`approve` and `open` row to `flagged-drive/to-open.txt` as `vault|name`. Opening is manager-tier, so
it happens here, once per row:

```bash
TO_OPEN="${XDG_STATE_HOME:-$HOME/.claude/state}/flagged-drive/to-open.txt"
TAKEN="$TO_OPEN.$(date -u +%Y%m%dT%H%M%SZ)"
[ -s "$TO_OPEN" ] && mv "$TO_OPEN" "$TAKEN" && sort -u "$TAKEN"
```

For each `vault|name` line printed, run `/supervisor:open --task --vault <vault> "<name>"` and record
one line per row — `flagged drive: opened <name>`, or the refusal the open printed — by writing the
lines to a temp file and running `claude-wrapper fleet-screen --round <round> --append-lines <file>`.
The helper appends each line to both `<round>.screen` and `<round>.render`, refuses a round that does
not exist or an empty file, and prints every line with the files it went to. ⚠️ **Never name or read
`<round>.render` in your own command** — the helper takes the round id, and its printed output is the
confirmation the line landed; do not look into the file afterwards. ⚠️ **A non-zero exit is a visible
failure, never a fallback** — an old `claude-wrapper` without `--append-lines` refuses the flag with
exit 2, and a missing round or unwritable file does the same: report the helper's error in the tail
and never write the lines to the file yourself.

⚠️ **Move the file before opening, never after.** A round that dies mid-list must not re-open the
rows it already opened; the timestamped copy is the record of what this round took.
⚠️ **A spawn-cap refusal is an outcome, not a failure** — the wrapper logs it as
`open: row=<vault>/task/<row> … branch=refused … reason=spawn-refused`. Relay it; never raise the
cap and never retry the open in the same round. Any other refusal reason is a defect to route.
⚠️ **Never open a row that is not in the file.** The file is the operator's confirmed set; a row
read off the card or the census is not.

## The closing liveness beat — so a round that outruns its limit never ends reading `STALE`

The head arm in `commands/steps/re-arm.md` is the round's only liveness write, so a round long enough that its tail sits past `period + SLACK` reaches its own end with the record already aged past the limit — a live, working manager reading `STALE` to every session that checks `--state` mid-round. This section writes the round's second beat.

⚠️ **After the receipt `--check` above, never before it.** That check is what proves the round ran its legs; a beat written ahead of it would make a skipped leg invisible. Like every check on this page it is a report, not a brake: the arm runs on `--debt` exit `0`, `12` and `2` alike.

⚠️ **`--beat tail` is load-bearing, not cosmetic.** `observed_period()` is a p90 capped at 2.5× the median, so two *unmarked* beats in one round make the gap population `[D, I−D]`, the median collapses to the smaller gap, and the cap lands below the round-to-round gap — a false `STALE` on every quiet round. `observed_period()` therefore counts **head beats only**, and the marker is the only honest discriminator: a tail sits wherever the round happened to end, so gap size cannot tell the two apart. **Do not drop the marker.**

⚠️ **This beat does not pay the `re-arm` step.** `manager-receipt`'s `rearm_shape` counts **head beats only**, so a round that skipped its head arm still reports `skipped: re-arm` after this tail runs — the closing beat cannot clear that debt. That is deliberate: the debt exists to catch a round that never armed, and a closing beat is not an opening one.

⚠️ **This is the fleet round's only CONDITIONAL arm, and it is why there is no allow-list to copy.** The head arm arms unconditionally and reads no state at all, so the tail reads `--state` itself. Only `OK`, `STALE`, `UNARMED` and `INVALID` arm. `STOPPED`, `SLEEPING`, `WRONG-BRANCH` and an empty reading do not — `arm()` removes `<slug>.sleeping` unconditionally (`scripts/manager-liveness` § `arm`, `:1076`), so an unguarded tail arm would wake a date-gated subject mid-round. A `.stopped` subject needs no guard here: `arm()` never touches that marker (`:1002`) and only `--resume` clears it (`:1067`).

⚠️ **Never `--resume`.** That verb is the explicit "this subject is being restarted" signal; a liveness record is not a restart, and passing it would clear a stand-down marker a deliberate stop wrote.

⚠️ **`--interval` is required, and it is the head's clamped value.** `--arm` errors with `--arm needs --interval > 0` (`scripts/manager-liveness:1463`), so the tail passes the same clamped seconds `re-arm.md` passed at the head. Omit it and the step fails on every round.

```bash
STATE="$(claude-wrapper manager-liveness --state --subject "Fleet Manager" --branch fleet 2>/dev/null | cut -f1)"
case "$STATE" in
OK|STALE|UNARMED|INVALID)
claude-wrapper manager-liveness --arm --subject "Fleet Manager" --branch fleet --interval "<clamped-seconds>" --beat tail
;;
*)
echo "tail beat skipped: state=${STATE:-none}"
;;
esac
```

⚠️ **Keep the arm on one line, starting at column 0 with `python3`.** The block above is written that way deliberately: the invocation stays greppable as a single match, and a backslash continuation puts the beat flag on the next line, where a reader looking for the arm will not see it.

⚠️ **Two arms per round halve the ring's round history.** `ARMS_KEEP = 12` (`:200`) covers six rounds instead of twelve, so `observed_period()`'s p90 runs over five head gaps rather than eleven. That still clears the ≥4-head / ≥3-span floor (`:498–503`), so the period keeps resolving — a consequence to know, not a defect to fix.

⚠️ **This beat does not shorten a round.** A round longer than the limit still reads `STALE` for its duration; what the tail fixes is the reading **after** it, and the wait that follows, because the clock restarts at the round's end. A mid-round beat would shorten the gap instead — that is a different change and is not made here.

- **Close the round: stamp its end, so the round is measurable.** After the `--check` verdict, run:

  ```bash
  claude-wrapper manager-receipt --finish --subject "Fleet Manager" --branch fleet
  ```

  ⚠️ **Exit 13 means the round is still IN FLIGHT, not broken.** `--finish` refuses while the delegate has left no `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/fleet-handback/<round>.round` hand-back: an over-budget `--check` verdict is not a failed round, and stamping it closed is exactly how the 2026-11-18 overlap was made (round `1795010135` closed at 15:07:41 while its delegate ran until 15:22, recording a window 15 minutes short). On exit 13, **close nothing and start no new round — but still print `<round>.screen` (never read `<round>.render`), then end the turn.** ⚠️ **The render is not optional here:** this tail runs *after* the delegate returned (`commands/steps/round-dispatch.md`), so the round's payloads exist and its verdicts are the operator's only report — ending the turn early is the failure this file already forbids at row 12 (`Exit 12 means skip this leg, never end the round`). ⚠️ **Three states produce the absent hand-back, and this row sees only one of them:** the delegate RETURNED without writing it (the reachable case here — the round's work is done, so render it); its turn is GONE; or it is still running (unreachable from the tail, since the tail runs after the delegate returns). The next tick's `LAPSED` line names the recovery and the check that must precede it (`commands/steps/re-arm.md`). ⚠️ **A round whose delegate is GONE** is closed deliberately, and the reason is recorded on the receipt:

  ```bash
  claude-wrapper manager-receipt --finish --subject "Fleet Manager" --branch fleet --force --reason "<why the delegate is gone>"
  ```

  ⚠️ **`--subject` is not optional here** — `--finish` refuses without it (argparse), so a recovery command copied without it exits 2 and closes nothing.

  ⚠️ **`--force` is a statement, never a shortcut.** It is the only way past the refusal, it prints `INCOMPLETE ROUND — forced close: <reason>` on stderr, and the reason lands in the receipt's `forced_finish` — so a reader can always tell a round that ended from one that was declared over.
  ⚠️ **Without this the round has no end, and every consumer infers one.** A receipt carrying only `round_started_at` forces a measurement to bound the round by the next fire or the first closer, and each charges unrelated work to it: measured 2026-11-18 on one transcript, **75.4 KB** by the next fire, **8.3 KB** by the first closer, **233.1 KB** after the delegate under the same closer rule — three answers from one dataset, none of them the round. `round_started_at → round_ended_at` is the only window that is the round. ⚠️ **It runs last, after every leg and the `--check`**, because it closes the window the measurement reads; stamping it earlier would exclude the round's own tail.
