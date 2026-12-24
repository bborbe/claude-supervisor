---
description: Defer a task, goal or topic and every goal and task beneath it, sleep the subject's loop, register the park watch, then close the tree's live sessions bottom-up and the caller last. `/supervisor:defer 18:00` is the whole parking instruction.
argument-hint: "[\"<topic|goal|task name>\"] \"<HH:MM|YYYY-MM-DD|+Nd|weekday|ISO-instant>\" [--task|--goal|--topic] [--vault <name>] [--dry-run]"
allowed-tools:
  - Read
  - SendMessage
  - ListAgents
  - Skill
  - Bash(vault-cli:*)
  - Bash(park-event:*)
  - Bash(close-worker:*)
  - Bash(python3:*)
  - Bash(find:*)
  - Bash(grep:*)
  - Bash(awk:*)
  - Bash(sort:*)
  - Bash(date:*)
---

<objective>
Park a whole branch of the vault in one call, then stand its loop down.

Give it a task, a goal or a topic; it detects which, defers that item and every **running or flagged** row beneath it to one instant, records a **sleep** for the subject, and registers the park watch — so no session holds a spawn slot on a tree that cannot move and the parking session can exit cleanly. A row that is neither running nor flagged is left untouched: it is not burning anything.

**Two layers, and only this one cascades.**

- **vault-cli is the low level.** `/vault-cli:defer-task` and `/vault-cli:defer-goal` park **one page** and never reach downward. That is correct at that layer; parking "the whole Echo Sky Run subject until 18:00" by hand is N+1 calls and a hand-kept list, and a missed task stays live and gets worked during the day the operator asked for silence.
- **This verb is the fleet side.** It defers the subject **and every goal and task beneath it**, records the sleep, and registers the park watch.

Why the stand-down half matters: a deferred subject with a ticking loop burns model turns on a tree that cannot change, and a worker parked on it holds a slot for the whole wait. And a session that parks its own subject without a registered park watch is refused by `claude-wrapper self-exit` (`SELF-EXIT: stay — … parked until … but no registered park watch names session …`).

**Then it stands the tree down.** After the defer it closes every live session under the subject bottom-up — workers, then goal managers, then the subject's manager — through `close-worker`, clears a `gate-held` refusal through the session itself, and finally closes the caller. Two forms, one instruction:

```
/supervisor:defer 18:00                     # the calling session's own subject
/supervisor:defer "<task|goal|topic>" 18:00 # a named subject
```

Tier: a manager verb (topic manager, goal manager). A worker may run it only on **its own** task.
</objective>

<rules>
- **Resolve the type, never guess it.** One exact title match across `topics_dir`, `goals_dir` and `tasks_dir` decides the type. A title is not namespaced, so a name matching more than one kind STOPS and lists every match with its type.
- **Only real files are rows.** A `[[wikilink]]` inside a `# Tasks` section is not necessarily a task — those sections routinely carry the topic, a KB page and sibling goals. A link that resolves to no file under `tasks_dir` is ignored and counted, never deferred and never reported as "missing".
- **Dedupe.** One task named under three goals is one defer.
- **A row is deferred when it is running OR flagged.** Running means the page carries a `claude_session_id` whose `claude-wrapper liveness-oracle --check` reads `LIVE`. Flagged means `flag: true` with `flag_set_by` `operator` or `legacy` — a flagged row with no session is reopened by the flagged tick, so it burns turns exactly like a running one. A row with neither is **not touched**: its `status` and `defer_date` stay byte-identical, and it is counted `untouched`. Measured 2026-11-30: a cascade that stamped 245 rows on a 212-task subject touched only **five** with a live session, and all 245 were reverted on the operator's correction — *"we only need to defer running manager and workers … things that are not running we dont need to touch"*. **That rule covered only running rows, and it left a hole:** measured 2026-12-13, five flagged sessionless tasks sat under a topic parked to the next evening and the flagged tick re-attempted one of them every two minutes (`open: row=… branch=refused reason=spawn-refused`) until the spawn cap happened to be full. The operator's correction the same night — *"if we had flag goals or tasks ... they reopen if not defered too"* — is why flagged joins running here.
- **A shared row waits for its last parent.** A task or goal with more than one parent is deferred only when **every** parent is parked — terminal, carrying a future `defer_date`, or holding a `.sleeping` / `.stopped` marker (`manager-liveness --state`). While any parent is active the row is left as it is and reported `kept — shared with <parent>`: stamping or closing it would stop another subject's work, and this park's own wake would then clear the date that other subject is running under. When every parent is parked it takes the **latest** parent date, so it never wakes before the last parent does. Parents are found by scan, because no reverse index exists: a task's parents are every goal whose `# Tasks` links it plus its own frontmatter `goals:`; a goal's are every topic whose `## Goals` links it plus its own frontmatter `topics:`.
- **Never pull a date earlier, and never second-guess an explicit subject.** A row already carrying a `defer_date` later than the one being written keeps it. A row named explicitly as the subject (step 3) is deferred regardless of its other parents — that is the operator's decision, not a cascade side effect.
- **Never touch a terminal or held item.** `completed` / `aborted` goals and tasks are skipped and counted, not re-deferred. A `status: hold` row is **skipped on input too** — `vault-cli task defer` promotes a held row to `in_progress` (`HOLD_WITH_DEFER_DATE`), so deferring one flips an operator-only status; skip it and count it.
- **Children before parents** — tasks, then goals, then the topic — so a failure part-way leaves the parent runnable rather than a parked parent over live children.
- **`defer_date` keeps an item `in_progress`.** This command never sets `hold`; a parked item is still in progress, just not due.
- **A defer is always date-gated, so the marker is a SLEEP, never a STOP.** Every run writes a future `defer_date`, so `manager-liveness --sleep --until` is the stand-down: it writes `.sleeping`, `--state` reads SLEEPING, and the subject returns on its own. `--stop` writes `.stopped`, which reads STOPPED and needs a human to reopen — the wrong record for a subject that has a date. Never `/supervisor:stop` here.
- **Never stamp a deferred task `stopped: true`.** `claude-wrapper task-standdown`'s marker outranks `defer_date` in the worker keep-alive (`pkg/worker_keepalive_decider.go`) and `open-queue.py`, so a task stamped that way never resurfaces on its date. The task tier's `defer_date` is the park; `claude-wrapper task-standdown` is the exhausted-case stamp this command never takes.
- **Idempotent.** Re-running writes the same dates and reports the same counts.
- **`--dry-run` writes nothing and closes nothing** — no page, no `.sleeping` marker, no park watch, no session closed (every close runs `close-worker --dry-run`). Every target page's mtime is unchanged after it.
- **A bare `HH:MM` means today, and a past one refuses.** `claude-wrapper defer-teardown time` turns it into a full ISO instant with offset (`18:00` → `2026-12-03T18:00:00+01:00`); a time already passed stops the run before any write — it never rolls to tomorrow silently.
- **Close through `close-worker` only — never force.** No `--force`, no `wezterm cli kill-pane`, no `/exit`, no `/supervisor:stop`. A session that still refuses after its one owner-path retry is reported with its jump link and its parent stays up: a tier that will not close blocks the tier above it.
</rules>

<process>
1. **Parse arguments.** Never word-split the name — a title contains spaces.

   - `--vault <name>` → `VAULT` (else resolve from cwd; never fall through to the default vault silently)
   - `--dry-run` → report only, write nothing
   - `--task` / `--goal` / `--topic` → force the type, skipping detection
   - Remaining text: `date` = the last word; `name` = everything before it (may be empty).
   - Nothing left → `❌ Usage: /supervisor:defer ["<name>"] <time|date>` and STOP.
   - **Resolve the date** (read-only, runs under `--dry-run` too):

     ```bash
     claude-wrapper defer-teardown time "<date>"
     ```

     Exit 0 → use the printed value as `date` from here on (unchanged unless it was a bare `HH:MM`). Exit 1 (`past-time`) → print its reason and STOP; nothing is written.
   - **No name → the subject comes from the session** (after step 2 resolved the vault root):

     ```bash
     claude-wrapper defer-teardown subject --vault-root "<vault-root>"
     ```

     Exit 0 prints `<branch>\t<name>\t<source>` — use it as the forced type and name and print `Subject: <name> (<branch>, from session)` before any write. Exit 1 → print its line and the usage line, STOP.

2. **Resolve the vault twice, because two readers want two shapes.** `vault-cli` takes the vault **name**; the `find` probes need the vault **root path**. Resolve the name first, then read its `path`, `topics_dir`, `goals_dir`, `tasks_dir` from one config read:

   ```bash
   vault-cli config list --output json
   ```

   A key the config omits (e.g. `goals_dir` and `topics_dir` for `private-agent`) means that **level is absent** — no goals to cascade, no topics to probe — not a failure. No vault match and no `--vault` → STOP, never guess.

3. **Detect the type** (skip when forced). Probe all three levels that exist, case-insensitively:

   ```bash
   find "<root>/<topics_dir>" -maxdepth 1 -iname "<name>.md" 2>/dev/null
   find "<root>/<goals_dir>"  -maxdepth 1 -iname "<name>.md" 2>/dev/null
   find "<root>/<tasks_dir>"  -maxdepth 1 -iname "<name>.md" 2>/dev/null
   ```

   Exactly one hit → that type. More than one → print each with its type and STOP, telling the operator to re-run with `--task` / `--goal` / `--topic`. None → print the closest candidates and STOP; never create anything from an unmatched name.

3b. **Ownership guard — refuse, never gate.** This is a manager verb, and like `/supervisor:stop` it acts only on a subject the calling session owns:

   ```bash
   claude-wrapper owner \
     --session "${CLAUDE_CODE_SESSION_ID}" --subject "<name>" --branch "<type>" --vault "<vault-root>"
   ```

   The first tab-separated field is the verdict. `owner` → continue. **`not-owner` / `cannot-tell` refuse**, each printing its own first line; `cannot-tell` is not `not-owner` and must never be collapsed into it. The guard is read-only, so it runs under `--dry-run` too. ⚠️ `claude-wrapper owner --vault` takes the vault **root path**, never the name — the name resolves nothing and every call would refuse with a false `not-owned`.

4. **Build the set** — real files only, deduped:

   - **task** → itself only.
   - **goal** → itself, plus every `[[wikilink]]` in its `# Tasks` section that resolves to a file under `tasks_dir`.
   - **topic** → itself, plus every `[[wikilink]]` in its `## Goals` section — resolving to a **goal** (then that goal's `# Tasks` links) **or directly to a task** (a topic's `## Goals` may name a task, a structure `fleet-board.py` models) — plus, for each goal, the same `# Tasks` links as above.
   - **A topic's goals are found two ways, and both are load-bearing.** The `## Goals` links are the declared membership; a goal whose **frontmatter `topics:`** names the topic is a member too. Reading only the links misses it — measured 2026-12-13, `Produce a VYRMA-Style Elin Song the Operator Likes` is tagged `topics: [[AI Character Studio]]` and never listed under `## Goals`, so a whole-topic park left its live manager running. Union the two sets; a goal found both ways is one entry.

   Extract links from the right section and resolve each to a real file:

   ```bash
   # links in a topic's ## Goals section
   awk '/^## Goals/{f=1;next}/^## /{f=0}f' "<topic>.md" | grep -oE '\[\[[^]]+\]\]'
   # links in a goal's # Tasks section
   awk '/^# Tasks/{f=1;next}/^# /{f=0}f' "<goal>.md" | grep -oE '\[\[[^]]+\]\]'
   # goals tagged to the topic in frontmatter, not listed under ## Goals
   grep -lE "^topics:" "<goals_dir>"/*.md | while read -r g; do
     awk '/^topics:/{f=1;next} f&&/^[^ -]/{f=0} f' "$g" | grep -qF "[[<topic>]]" && basename "$g" .md
   done
   ```

   A link that resolves to no file under `tasks_dir` (or `goals_dir`) is **ignored and counted** — never deferred, never reported as missing. Dedupe with `sort -u`.

5. **Classify each collected item** by its `status` frontmatter, its session and its parents:

   - `completed` / `aborted` / `hold` → skip (counted).
   - running — a `claude_session_id` whose `claude-wrapper liveness-oracle --check "<id>"` prints `LIVE` → **defer**.
   - flagged — `flag: true` and `flag_set_by` `operator` or `legacy`, with no live session → **defer**. The flagged tick reopens these, so a park that leaves them alone parks nothing.
   - neither → **untouched** (counted, not written).
   - shared with an active parent (see the shared-row rule) → **kept** (counted, not written), and reported `kept — shared with <parent>`. Collect every kept page name for step 11's `--keep`.
   - already carrying a later `defer_date` than `<date>` → **kept** (counted, not written); never pull a date earlier.

6. **Apply, unless `--dry-run` — children first**, printing each write in the order it lands:

   **First, reject a past date before any write.** If `<date>` is an explicit `YYYY-MM-DD` / ISO instant and is not in the future, STOP now — nothing is written. (`+Nd` / a weekday resolve forward by construction.) A defer to the past is nonsense, and `--stop` is a human decision this command never takes.

   ```bash
   vault-cli --vault "<VAULT>" task  defer "<task>" "<date>"
   vault-cli --vault "<VAULT>" goal  defer "<goal>" "<date>"
   vault-cli --vault "<VAULT>" topic defer "<topic>" "<date>"
   ```

   Quote every name. For a task subject, only the first line runs. A failure part-way stops the run with the parent **not** deferred.

7. **Read the instant back and normalize it — skip on `--dry-run`** (nothing was written). The marker and the watch need an **ISO-8601 instant with offset**, not the date-only form `vault-cli` writes for a `YYYY-MM-DD` / `+Nd` / `weekday` input:

   ```bash
   D=$(vault-cli --vault "<VAULT>" <type> get "<name>" defer_date)
   case "$D" in *T*) INSTANT="$D" ;; *) INSTANT="${D}T00:00:00$(date +%z)" ;; esac
   ```

   ⚠️ `park-event register --recheck` **refuses a date-only value**, so this normalization is load-bearing: without it the park watch is silently never registered for the command's primary inputs, and the session cannot exit. (The past-instant check already ran in step 6, before any write.)

8. **Record the sleep, unless `--dry-run`** — `<branch>` is the resolved type (`topic` / `goal` / `task`):

   ```bash
   claude-wrapper manager-liveness \
     --sleep --subject "<name>" --branch "<branch>" --until "$INSTANT"
   ```

   ⚠️ `--subject`, never the deprecated `--topic` alias, and always the explicit `--branch`. Report it as `✓ sleep marker — <path>`.

   ⚠️ **A task that step 9 registers with `--wake-on` gets no sleep — decide that first.** Its `defer_date` already parks it and the event wake moves that date; a marker naming `$INSTANT` would keep refusing the open (`parked`) until then. Pass the current time instead, `--until "$(date -u +%Y-%m-%dT%H:%M:%SZ)"`, which expires any marker an earlier defer left, and report `✓ no sleep marker — wakes on <event>`.

9. **Register the park watch, unless `--dry-run`** — the record `session-close`'s exit guard reads, so the parking session can end its own pane:

   ```bash
   park-event register \
     --event "<what is awaited, in words>" --recheck "$INSTANT" --vault "<VAULT>" \
     --subject "<branch>:<name>" [--task "<name>"] [--wake-on "<event>"]
   ```

   Pass `--wake-on` only for a **task** whose whole wait is one checkable event: `pr:owner/repo#N:<reviewed|merged|closed|conflicting>`, `release:owner/repo@<commit sha>` or `task:<vault>/<title>`. The daemon then reopens the task when it happens, and `$INSTANT` is the fallback. ⚠️ A defer the operator chose as a **date** gets none: it must last until that date. The same holds for a window that starts at the event. Contract: `docs/parked-waits.md` § Event wake.

   `--session` defaults to `$CLAUDE_CODE_SESSION_ID`. ⚠️ **Always pass `--vault "<VAULT>"`** — without it `park-event` falls through to vault-cli's default vault, the exact silent fall-through step 2 forbids. ⚠️ **Always pass `--subject "<branch>:<name>"`** — it is the stable identity of the deferred subject (`topic:AI Character Studio`, `goal:…`, `task:…`). The event text embeds the new defer instant, so a re-park of the same subject would otherwise slug to a new file and leave the old due watch behind as a second record; with the subject, a register for the same subject reuses that watch in place (same slug and `created_at`, new `recheck_at` and event text) — one watch per subject, whether the old one is due or still future. ⚠️ Pass `--task "<name>"` when the subject is a **task**, so its `park_event` frontmatter is written (the subject then defaults to `task:<name>`); a goal or topic park needs none. Report it as `✓ park watch — <event>`.

   It is a Go binary, named bare and resolved from `PATH` (`~/.local/bin/park-event`): no interpreter, no load path to resolve. It is installed by `make install-park-event` in `bborbe/claude-supervisor`.

10. **Report:**

    ```
    ⏸️ DEFER — <name> (<type> · <vault>) · <defer_date>
      topic   <0|1>
      goals   <n> deferred · <n> terminal
      tasks   <n> deferred · <n> terminal
      flagged <n> deferred with no live session
      kept    <n> shared with an active parent — <name> (<parent>)
      ignored <n> links that are not task files
      untouched <n> rows that are neither running nor flagged
      ✓ sleep marker — <path>
      ✓ park watch — <event>
      <dry-run: nothing written>
    ```

    Omit a line whose count is 0. Name each terminal skip on its own line, capped at 10 with `+N more`, and name each kept row with its blocking parent — a kept row is the one thing an operator may need to act on after the run. On `--dry-run`, omit the two `✓` lines and print `dry-run: nothing written`.

11. **Stand the tree down — bottom-up.** Runs after step 10 (and under `--dry-run`, as a plan):

    ```bash
    claude-wrapper defer-teardown close \
      --subject "<name>" --branch "<type>" --vault-root "<vault-root>" \
      [--keep "<page>"]... [--dry-run]
    ```

    It reads the subject's tree (the same `## Goals` / `# Tasks` sections as step 4, **plus** the frontmatter `topics:` goals), keeps the rows whose `claude_session_id` reads `LIVE`, drops the caller, and runs `close-worker <sid>` on each — workers, then goal managers, then the subject's manager. A goal manager whose worker stayed up is reported `blocked-below` and not closed; so is the topic manager while anything beneath it stayed up. Print its table verbatim: `session · tier · page · result · detail`. `close-worker` writes the SLEEPING marker for a closed manager whose page carries the future `defer_date` — no per-session `--sleep`.

    ⚠️ **Pass every kept row as `--keep "<page>"`, once per row.** Step 5 kept it because another parent is still active, so closing it here would stop that other subject's work. The teardown reports it `kept` and does **not** treat it as blocking, so the tiers above it still close. Omitting the flag is the whole defect this pair of changes exists to remove: the defer would keep a shared row and the teardown would close it a second later.

12. **Clear `gate-held` and `busy-target` through the session — once each.** Skip under `--dry-run`. For every row whose result is `gate-held`:

    - `SendMessage` the session (`to:` the name `ListAgents` prints for that session id): *"Parked by /supervisor:defer until `<instant>`. End this turn on a park closer — `🟡 WAITING` · `👤 You: nothing` · `⏰ Ends: defer_date <instant>` — and nothing else."* with `notify_when_idle: true`.
    - Wait for its idle notice, **at most 600 s**. Then re-run `close-worker <sid>` once.

    For `busy-target`: wait for the idle notice (same 600 s bound), retry once. Any other refusal is not retried. After the retries, re-run step 11 so the tiers above a now-closed row get their turn. A row still refusing is reported with its jump link (`/supervisor:jump <pane>` from the `claude-wrapper jump-link` output) as **blocking** — never forced.

13. **Close the caller last.** Skip under `--dry-run`. When the caller is the subject's own manager (or the subject is its own task) **and** step 11's final run reports `all closed`, end with `Skill: vault-cli:session-close` — the park watch from step 9 satisfies `claude-wrapper self-exit`'s park check. It still refuses on an open attention card of this session or an unreadable store, and in the real run when the session's own process does not run the command: print its `SELF-EXIT: stay — <reason>` line, never claim the session closed. When any row is still blocking, the caller stays open, names the blocking session, and closes on `🔴 BLOCKED` with that jump link.
</process>

<report>
The header is the contract: `⏸️ DEFER — <name> (<type> · <vault>) · <defer_date>`. Print only the rows this run filled — a slot whose read did not happen is omitted, never fabricated, because a fabricated `✓` reads as "checked and clean".

**Three objects, three jobs — do not let one stand in for another:** the `.sleeping` marker keeps `--state` honest (SLEEPING, not STALE, while the instant is future); the subject's `defer_date` brings it back; the park watch lets the session exit. A park missing any one of them fails differently, so report each separately. The one exception is a task parked with `--wake-on`, which carries no live marker (step 8).

**On the defer date, clear only the dates this park wrote.** An expired `defer_date` is a dead park (`vault-cli task lint` reports `EXPIRED_DEFER_DATE`), so the wake step must strip them per row rather than leaving a large park to become a mass cleanup — but **only where the row's value equals the subject's own `defer_date` read back in step 7**, never by mere expiry. A row carrying a date another parent or the operator set must keep it: clearing it on expiry would un-park another subject's work as a side effect of waking this one. The check is a string equality, on the raw value `vault-cli` wrote (date-only or instant), so it needs no new frontmatter field:

```bash
S=$(vault-cli --vault "<VAULT>" <type> get "<name>" defer_date)
[ "$(vault-cli --vault "<VAULT>" task get "<row>" defer_date)" = "$S" ] \
  && vault-cli --vault "<VAULT>" task clear "<row>" defer_date
```

The runbook's § Restart owns the sequence.
</report>

<error_handling>
- **A write that fails part-way** — print the failed command verbatim, say which tier stopped, and do not run the sleep or the watch. The parent is left un-deferred on purpose, so it stays runnable.
- **`--dry-run` and a marker that already exists** — say it exists and was not touched; never remove it in a dry run.
- **A name matching more than one kind** — print every match with its type and stop. Never pick one.
- **A subject with no future `defer_date` after the write** — stop before the stand-down and say so. This command does not stop a subject; a stop needs a human to reopen it.
- **No `--vault` and no vault resolves from cwd** — stop; never fall through to the default vault.
</error_handling>
