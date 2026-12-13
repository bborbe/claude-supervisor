# Closer classes — what a session's last turn ended on

The canonical home for the `CLOSERS` class vocabulary, the routine-continue table, and
the join rule the fleet digest uses. `agents/fleet-sweep-reader.md` renders the rows and
states the class tokens inline; `agents/fleet-drive.md` step 4a reads them and points
here for the table. An agent body is re-injected on every invocation and is held to a
30 KB budget (`claude-wrapper check budget`), which is why the detail lives here.

## Why a class at all

`who-needs-me.py`'s `Rendered panels` section answers the feed's question — *is the
operator being asked something* — so it carries real asks only. A session whose turn
ended on `👤 You: nothing …`, and one parked on `later (on …)`, produce no panel at all.
That is correct for the feed and wrong for the digest: the drive leg fail-closes a
candidate with **no** `CLOSERS` row to `unverifiable`, so a routine turn end and a
lost capture were indistinguishable, and the round's `revive` count was structurally
zero. Measured 2026-10-29 on round `2026-10-29T08-28-15Z`: **7 parked rows against 4
`CLOSERS` rows**, and the drive leg read `6dd59be0` — whose pane renders
`👤 You: nothing — I continue on step 1` — as `unverifiable — no CLOSERS row (fail
closed)`.

`closer_class()` in `scripts/who-needs-me.py` answers the digest's question instead,
and `who-needs-me.py --section last-closers` prints it. The section is **opt-in**: the
no-flag render keeps its six sections byte-for-byte, so no existing consumer changes.

## The channel is pane-free

A row's class is read from the **session transcript**, never from a pane. The
population is the **session registry** — an entry is deleted when its session exits,
so presence means live — unioned with the attention store's own records. That union is
load-bearing: a headless worker owns no pane by construction and often raises no gate,
so it has no store record at all, and a `CLOSERS` section built from the store alone
carried no row for it. Step 4a then fail-closed it to `unverifiable` on **every** round,
forever. Measured 2026-11-07: 237 of 242 drive candidates carried no pane, 232 landed
`unverifiable`, and only 14 rows reached the closer probe at all.

⚠️ **Registry presence is not liveness — `alive` is the verdict.** A crashed session
leaves its `<pid>.json` behind, and a stale transcript whose last line reads `nothing`
would then revive a dead worker. A store row is vouched server-side, which is why
`read_registry()` skips `alive` for those; a synthetic row has no voucher, so only
`alive is True` admits one. `None` (cannot tell) is excluded too — fail closed, which
is the pre-change behaviour.

A pane-less row renders `hst` in the pane column and prints
`Last closers (<N>, headless=<H>)` in the section header. `hst` means *no pane resolved
for this session* — not unroutable, and not an exited session. The drive leg carries the
same count as `headless=<H>` on its payload header and counts line.

## The classes

| class | the turn ended on | drive-leg verdict |
|---|---|---|
| `ask` | any closer that is neither a routine turn end nor a clock-bound park — a real `pick` / `review:` / `you run:` / `approve:`, **or a plain status line** (`done — all green`, `waiting for CI`) | **blocked**, unless the routine-continue table below passes on its text |
| `routine` | `👤 You: nothing …` — the session asked nothing | **revive** — a read-only nudge is allowed |
| `parked-wait` | `later (on …)` — names the event that resumes the work | **unverifiable** while the declaration is live — nothing to nudge until it fires; **revive** once `scripts/declared-wait.py` rates the declaration `expired` |
| `none` | no **readable** closer line — a missing or unreadable transcript reads the same as a turn that rendered none | **unverifiable** — captured, and there is no closer |

`python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/closer-verdict.py --class <class>` prints the verdict and its reason. The table above and that script's `VERDICTS` are two copies of one mapping, and `scripts/tests/test_closer_verdict.py` pins them together (`set(CLOSER_CLASSES) == set(VERDICTS)`) so a class added to one cannot silently miss the other.

⚠️ **The class is read from the newest block carrying a closer line in a bounded window, not from the final block alone.** A turn can be followed by a block that is not an answer — an idle compaction notice (`⮾ Compacted while idle`) or a `recap:` block — and a single-final-block read returned `none` whenever one trailed the closer (measured 2026-11-28, panes 293 and 212). `closer_from_transcript()` therefore reads the last `_CLOSER_BLOCK_SCAN` (8) assistant text blocks and returns the newest that carries a closer line, skipping a block that is only a compaction/recap notice. The window is bounded so a long transcript never becomes a whole-file scan; `last_assistant_text()` still returns the single final block for the callers (task-link, cap-refusal) that need it.

## The closer dialects

A closer is recognised by **where its line starts**, never by containment — a pane or a block that *discusses* a closer (a task page, a session quoting another) must not match. There are two readers, they read different channels, and both must recognise the same set: `claude-wrapper drive-unverifiable` `last_closer()` reads a **pane** and returns the line (its empty string prints `pane <N> renders no closer line` and posts an escalation card); `who-needs-me.py` `closer_from_transcript()` reads a **transcript** and returns the class. `scripts/tests/test_closer_dialects.py` pins the two together, because a dialect added to one and not the other is exactly the defect below.

| dialect | shape | who writes it |
|---|---|---|
| explicit closer | `👤 You: …`, or a bare `pick —` / `approve:` / `review:` / `you run:` / `later (on …` | any session |
| standalone declaration | a line beginning `⏰ Ends: …` | a clock-bound wait |
| condensed closer | a `📌` line that ALSO carries a state token (`🟢` `🟡` `🔴` `🔵` `⚪`) or an `⏰ Ends:` — `📌 No task anchor — goal manager · 🟡 WAITING on 3 workers · … · ⏰ Ends: …` | a manager that puts the state inline and emits no `👤 You:` line |
| resume block | `Open decision: …` — the only one of the four `/vault-cli:post-compact` labels that can ask anything | every session that compacts |

⚠️ **A `review:` closer asks for a verdict on an artefact that already exists — it never hands the operator work.** A closer that asks the operator to produce something (play a level, export a file, judge each item of a batch) is not a `review:` line: that work is its own `role: human` row, named in the closer rather than carried by it. The three ways to ask and their order: [`attention-and-delegation.md`](attention-and-delegation.md) § 4.

⚠️ **A bare `📌 Task: …` anchor line is NOT a closer.** It is on every session and names the task rather than what the session waits on; matching it would class every row `ask` and suppress every real escalation.

⚠️ **A resume block's class comes from its `Open decision:` field.** A non-empty decision is `ask`; empty / `none` / `nothing` is the block's way of saying the session needs nothing, and is normalised to the `nothing …` form `closer_class()` already understands rather than growing a second vocabulary.

⚠️ **The `⏰ Ends:` text is extracted by `declared-wait.py`'s `ends_text()`, never by a second parser.** That script owns the marker and the extraction, and `parked-wait` is resolved through it, so a second copy would let the class and the verdict read different text out of the same closer. A closer whose declaration is non-empty classes `parked-wait` whatever else the line says — checked after the `nothing …` test, so a closer that explicitly needs nothing keeps its class.

⚠️ **Why the set is this wide: three live sessions read as silence.** Measured 2026-11-22 (session `da114b4b`, a condensed goal-manager closer, three consecutive rounds), 2026-11-23 (pane 137, an `⏰ Ends:`-only closer) and 2026-12-08 (pane 18, a post-compact resume block). Each was healthy, each rendered a closer, and each produced an escalation card claiming the pane rendered no closer line. A probe that requires one dialect reports every other dialect as absence.

⚠️ **`parked-wait` carries a second input, so the class alone is not its verdict.** Pass the session id — `--class parked-wait --session <id or 8-char prefix>` — and the script resolves the session's newest `⏰ Ends:` declaration through `scripts/declared-wait.py`. The static `VERDICTS` map is the existing path and is resolved first; the declaration may only **widen** it, and only for `parked-wait`: `expired` → `revive`, everything else (live, absent, unreadable, ambiguous prefix) → the static `unverifiable`. That is why `test_only_routine_revives` still pins exactly one reviving class — the widening is dynamic and is pinned separately by `test_closer_verdict.py`'s `ExpiredDeclaration` class.

⚠️ **A `nothing …` closer that still names a destructive verb is classed `ask`, not `routine`.** No later test can catch it: a `nothing …` closer is never promoted to a `BLOCKED` row, so step 4a test 4 never fires, and the routine-continue table's test 3 would be skipped entirely. The capture therefore applies that blacklist itself, before it will call a row routine.

⚠️ **`ask` is a catch-all, not a verb list** — every closer that is neither a routine turn end nor a clock-bound park, a plain status line included. That is the safe direction: an unrecognised closer reaches the drive leg as **blocked**, never as revivable, and the routine-continue table is what re-admits the ones that only look like asks. Narrowing it to the documented verbs would make every unlisted closer revivable, which is the fail-open direction the `CLOSERS` fail-closed rule exists to prevent.

⚠️ **`routine` does not overrule step 4a test 4.** The class describes the turn's LAST
line, not the session's whole state: a session whose last closer reads `nothing` but
which also carries a `BLOCKED` row for some other gate is still **blocked**. Measured
2026-10-29: `41a950c7`'s last closer read `nothing` while `BLOCKED` held its
`approve nuke-prod replay` — the class alone would have revived it past a live gate.

⚠️ **`none` is a row, not an omission.** An absent `CLOSERS` row means *not captured*
and fail-closes to `unverifiable`; a `none` row means *captured, and the session has no
closer*. Do not collapse the two.

## The routine-continue table

A worker in `phase: execution` often parks on `approve: <go on with my own next step>`.
Its own rules (execution-no-reask) already let it take a written, reversible subtask
without re-asking, so that closer asks nothing only the operator can decide. Measured
2026-09-23: 12 of 16 ledger entries were `blocked`, several on exactly this shape
(`approve: start subtask 70`, `approve: proceed with recording …`), and none was ever
nudged. Treat an `approve:` closer as a **routine continue** — not a blocker — only
when **all** hold:

| # | test | evidence |
|---|---|---|
| 1 | task `phase:` is `execution` | `grep -m1 '^phase:' "<task file>"` |
| 2 | closer body (backticks stripped, lower-cased) starts with `proceed`, `continue`, `go ahead`, `start subtask`, or `start the next subtask` — nothing else; a closer naming its own step in free words is a gate | the closer line, quoted verbatim |
| 3 | the body names none of: `push`, `merge`, `deploy`, `release`, `tag`, `apply`, `buca`, `kubectl`, `delete`, `rm `, `trade`, `session-close`, `prod` | same line |
| 4 | the session has no `BLOCKED` row **other than the closer under test** — a permission prompt or an open question is a gate; a `BLOCKED` row whose text is this same `approve:` closer is not a second gate | the section, both rows quoted |

⚠️ **Test 3 is a different instrument from the lint, and the two are not in conflict.**
`closer-gate-lint.py` blocks the stop on an allow-listed verb, so that closer never reaches
this sweep at all; since the operator decision of 2026-10-30 that now covers
`/vault-cli:session-close` and the plain `gh pr merge`. The `merge` and `session-close`
entries stay in test 3 regardless: a `gh pr merge --admin` closer and any session-close the
lint does not match are still real gates, and classifying one as a routine continue would
resume a session straight past it. The lint narrows what reaches the sweep; it does not
change what the sweep must treat as a gate.

The lint also blocks a closer from a **paneless** session (`CLAUDE_CODE_ENTRYPOINT=sdk-cli`)
that asks the operator for a pane-only action: Shift+Tab, `/reload-plugins`, `/exit`,
`/rename`. Nobody can take that action, so the stop is refused and the worker is told to
route it (an `approve-run.py` card for one command, its manager otherwise). The same
closer from a tab still reaches the sweep as an ordinary gate.

⚠️ Test 4 must exclude the closer itself. The attention feed lists a rendered
`approve:` closer under `BLOCKED` as well as `CLOSERS`, so "not in `BLOCKED` at all"
fails every `approve:` closer by construction and makes this table unreachable —
measured 2026-09-23 on v0.38.1: a live run reported `fails routine-continue test 2 and
test 4` on a session whose only `BLOCKED` row was its own closer, and 0 routine
continues across three runs.

Any test fails → it is a gate, **blocked**. A routine continue is not an answer: the
nudge says the operator has not answered and that the worker proceeds only under its
own execution rules.

## Joining a `Last closers` row to a parked row

**Join by PANE id, never by name.** The pane id is the one key both sides carry: a `Last closers` row renders it in its `[<pane>]` column, and a `CLASSIFICATION` row carries it inside the jump link it prints (`…/jump?pane=<id>`). Names are not a key — `row()` truncates a name at 50 characters and two sessions routinely share a prefix. A `Last closers` row rendering `[ hst]` or `[   ?]` owns no pane and no link to join on: carry it only where the session id resolves unambiguously, and otherwise emit no `CLOSERS` row for it — which fail-closes, correctly, because a pane-less closer was not observed.

Carry a `CLOSERS` row only for sessions that also appear in the digest's
`CLASSIFICATION` section; the digest's 41-line payload cap depends on that filter.

## The hand-over split — agent-doable vs operator-only

A `👤 You: you run: …` closer is a **hand-over**: the session says the next move lies
outside itself. The `Stop` mirror (`~/.claude/hooks/attention-log.py`) mints such a
closer as a `question` card carrying a fixed `done` / `not now` pair — but only for the
hand-overs that are actually the operator's.

The test is **"can an agent do this?"**:

| class | the closer names | card |
|---|---|---|
| **agent-doable** | a shell command, a session action (close / restart / resume), or answering a card | **none** — report-only. A gated command is an `approve-run.py` card, never a `done` card |
| **operator-only** | real-world physical work; communicating with people; an action with no command form (browser OAuth, Shift+Tab, `/reload-plugins`, `/exit`, powering a host); typing into a live pane | one `question` card with `done` / `not now` |

⚠️ **Default is MINT.** An unrecognised hand-over is a real wait, and a stranded gate
is the one cost this split must never buy. Only a closer that positively matches an
agent-doable shape is suppressed.

⚠️ **Pane typing is operator-only**, because closer text cannot distinguish a live pane
from a dead one. A dead-pane card is retired by the session-death path, not here.

⚠️ **The policy is the operator's, not this repository's.** The class table above is the
generic neutral default. An operator-specific hand-over policy lives outside this repo
and is read from the path in `CLOSER_HANDOVER_POLICY`; never commit one here.
