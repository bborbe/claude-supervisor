---
description: "Read-only TASK snapshot — ONE task's page state (status, phase, Success Criteria / Tasks / Definition of Done tallies), the session that owns it with its liveness, in-flight and gate verdicts, any declared `⏰ Ends:` wait, and the next open box. No vault writes, no loop, no TTS, no `SendMessage`. Subject via $1, or detected from the session's anchor when omitted."
allowed-tools:
  - Bash(grep:*)
  - Bash(ls:*)
  - Bash(find:*)
  - Bash(awk:*)
  - Bash(python3:*)
  - Bash(mkdir:*)
  - Bash(vault-cli:*)
  - Read
argument-hint: "[task] (detected from the session's anchor when omitted)"
---

Task-status — the **read-only, one-shot** snapshot for **ONE task**: the rung below
`/supervisor:goal-status`, whose table lists a goal's task rows and then gives the operator
no way to look at a single one of them.

It is to `/supervisor:worker-drive` what `goal-status` is to `goal-loop` — **the look, not
the act** (`docs/fleet-surface.md` § Session roles). `worker-drive` changes the task; this
reports it and stops. It never ticks a box, never flips a phase, never arms a loop and never
messages anyone.

⚠️ **It is not `/vault-cli:task-status`, and the two answer different questions.** That
command **syncs** the conversation into the vault before printing the grouped checkboxes;
this one writes no vault content at all and reports the half the vault command has no view
of — the **session** that owns the task: is it alive, in flight, gated, or waiting on a
declared observable. Use `/vault-cli:task-status` to record progress; use this to see where
the task actually stands.

## Arguments

- **`$1` (optional — resolved from the session when omitted):** the **task name**, matching
  a page in the vault's tasks folder *(operator's vault; not shipped with this plugin)*.
  - `/supervisor:task-status "Fix the rebuild-trading CronJob"` → that task
  - `/supervisor:task-status` (bare) → resolve from § Subject resolution below

## Subject resolution — when `$1` is omitted

**This is the one place the task tier differs from `docs/subject-resolution.md`,** which
resolves a **goal or topic page**. Here the subject is a **task**, and the chain is:

1. **The session's own anchor** — the most recent `📌 Task:` closer line in this
   conversation, then the most recent `[[Task]]` wikilink used **as a work subject** (a
   read or edited path, or a closer anchor — never a prose mention).
2. **This session's claimed task** — `vault-cli task list --status in_progress` filtered to
   rows whose `claude_session_id` is `$CLAUDE_CODE_SESSION_ID`. ⚠️ **Exactly one match is a
   subject; two or more is an ambiguity to report, never a pick.** This is the
   post-compaction fallback and the common case for a resumed worker.
3. **The daily note's first `[/]` checkbox** — last resort only, and only when it names a
   task page in this vault.

**Nothing resolves → STOP.** Print `❌ No task detected. Pass a task name: /supervisor:task-status "<name>"` and do nothing else.

**Print the source.** The first output line is `Subject: <name> (from <explicit|anchor|claimed|daily>)`,
so a wrong pick is interruptable before the report runs — the same rule
`/vault-cli:task-status` follows with its `Detected task:` line.

## Resolution — find the task page

1. **Resolve the folders through the shipped resolver, then find the page.** The folders are
   declared per vault, never fixed — and the resolver is `scripts/resolve-folders.py`, not an
   inline `python3 -c`:

   ```bash
   IFS='|' read -r _T _G TASKS_DIR VAULT_NAME < <(
     python3 "${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/resolve-folders.py" \
       --vault "$PWD" --require tasks_dir
   )
   find "$TASKS_DIR" -maxdepth 1 -iname "$SUBJECT.md"
   ```

   ⚠️ **`--require tasks_dir` is not optional.** Without it the resolver demands all three
   keys and refuses on any vault that configures no `topics_dir` — which is most of them,
   this command's own vault included. An unrequired key that is absent prints as an empty
   field, so read only the fields you need (3 = tasks folder, 4 = registered vault name).

   ⚠️ **Never re-implement this inline.** The resolver matches the session's **nearest
   ancestor** (a session started in `25 Tasks/` still resolves its vault), reports a missing
   key instead of defaulting to a literal, and refuses a folder that does not exist — three
   failure modes an inline `vault-cli config list` one-liner silently turns into "this vault
   has no tasks folder". `UNKNOWN <reason>` → print that reason and stop.

   ⚠️ **`-iname`, not a shell glob** — a plain `ls` glob is case-sensitive under zsh, so a
   lowercase argument resolves nothing against a Title Case filename, and the missing-page
   message then names an existing page as missing.

2. **Confirm it is a task.** Its frontmatter block carries a `status:` key:
   `awk '/^---$/{n++; next} n==1' "<page>" | grep -q '^status:'`. A page without one is not a
   task — print the path and stop rather than reporting a goal or a guide as a task.

3. **Missing page → print the name and the fix, then stop.** Never fall back to a content
   grep, a fuzzy match or the daily note. A silent fallback is how a report describes a
   page nobody named.

4. **Ambiguous match → print every candidate path and stop.** Never guess between two pages
   whose names differ by a suffix.

## Procedure

1. **Read the page's own state** — frontmatter `status`, `phase`, `goals`, `defer_date`,
   `blocked_by`. These are facts from disk; report them as found, never normalise them.

2. **Count the boxes per section** — `# Success Criteria`, `# Tasks`, `# Definition of
   Done`. Scope the count to the section, then use the repo's canonical checkbox shape
   (`scripts/goal-closure-read.py` § `_BOX` — `^[ \t]*[-*+][ \t]*\[(.)\]`):

   ```bash
   for SEC in "Success Criteria" "Tasks" "Definition of Done"; do
     grep -q "^# $SEC" "<page>" || continue        # absent section: no row, never 0/0
     python3 -c "import re,sys
name='# '+sys.argv[1]; sec=None; t=o=0
for ln in open(sys.argv[2],encoding='utf-8'):
    if ln.startswith('# '): sec=ln.rstrip('\n')
    elif sec==name:
        t+=1 if re.match(r'^[ \t]*[-*+][ \t]*\[[xX]\]',ln) else 0
        o+=1 if re.match(r'^[ \t]*[-*+][ \t]*\[[ /]\]',ln) else 0
print(name, f'{t}/{t+o}')" "$SEC" "<page>"
   done
   ```

   ⚠️ **`python3`, not `awk`, and the difference is load-bearing.** The command is invoked
   **with an argument**, and the harness substitutes shell positionals into the command body
   before the session reads it — so an `awk` whose section tracker is `sec=$0` arrives as
   `sec=<the first word of the argument>`, the comparison never matches, and every section
   renders `0/0` while the page is full of boxes. Measured 2026-12-07 on the first real
   invocation (`task-status "Add supervisor task-status Command"` → `sec=Add`). No `$0`,
   `$1` or `$2` may appear in an executable block of a command that takes arguments; the
   prose references to `$1` are documentation and are unaffected.

   ⚠️ **`python3` prints the label; no `printf`** — `Bash(printf:*)` is not granted, so a
   `printf` here raises a permission prompt mid-snapshot for a label.

   ⚠️ **`sec==s`, not a regex** — `sec ~ /^# Success Criteria/` also matches a heading like
   `# Success Criteria Notes`, silently folding a different section into the tally.
   ⚠️ **`[xX]`, not `[x]`** — a capital `X` is a ticked box too, and a lowercase-only
   pattern silently under-counts a page that uses it. ⚠️ **An absent section renders no row**
   rather than `0/0` — a missing section is a different fact from an empty one.

3. **Take the session verdicts from the shipped reading, never a private probe.** Write a
   one-line tracked set and run `scripts/round-readings.py` — the same four verdict families
   (`liveness`, `in_flight`, `feed`, `external_wait`) the manager rounds consume, so this
   command cannot disagree with a sweep about the same row:

   ```bash
   P="${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts"
   D="$HOME/.claude/state/task-status/$CLAUDE_CODE_SESSION_ID"
   mkdir -p "$D"
   python3 -c "import sys,pathlib; pathlib.Path(sys.argv[1]).write_text(sys.argv[2]+'\n')" "$D/tracked.txt" "<task name>"
   python3 "$P/round-readings.py" --tracked "$D/tracked.txt" \
     --subject "task-status-$CLAUDE_CODE_SESSION_ID" --vault "<vault-root>" --out "$D/readings.json"
   ```

   ⚠️ **The tracked file is written with `python3`, not `printf` + a redirect** — `Bash(python3:*)`
   is granted and `printf` is not, so the shell form raises a permission prompt mid-snapshot
   for a one-line write.

   Read the row whose key is the task name. ⚠️ **`--out` is not optional** — without it the
   script writes into the manager-receipts store, and a snapshot must not leave a record a
   later round can mistake for its own reading. ⚠️ **The scratch directory is keyed by the
   session id, never a fixed `/tmp` path** — a predictable name in a shared world-writable
   directory is a symlink target, and two concurrent snapshots would overwrite each other's
   tracked set.

   ⚠️ **Every verdict is three-valued and `unread` is never a negative.** `UNKNOWN` liveness
   is not `ABSENT`; an `unread` feed is not `clear`; an `unread` wait is not `none`. A row
   that could not be read renders `UNVERIFIED`, never the reassuring value.

   ⚠️ **A task with no recorded session id renders `—`, not a dead session.** No id
   recorded is a fact about the page, not about a session.

4. **Render the block.** One task is a key/value block, not a sweep table — do not draw a
   box, and do not invoke `box-table.py` (its contract is a multi-row sweep frame).

   ```text
   Subject: [<task>](obsidian://open?vault=<V>&file=<relpath>) (from <source>)
   Task:    <status> · phase <phase> · SC <n>/<m> · DoD <n>/<m>
   Goal:    [<goal>](obsidian://open?vault=<V>&file=<relpath>)   ← or (no goal linked)
   Session: [<sid8>] LIVE · in-flight (limb 2: tool.json open 3 min, Bash) · feed clear · wait none
   Next:    <the first open box, SC before Tasks before DoD>
   ```

   **Session cell** — the delimiter is the liveness verdict, as in the goal tier's Session
   cell: `[<sid8>]` live, `(<sid8>)` not live, `—` no id recorded, `UNVERIFIED` when the
   probe could not decide. Then the in-flight verdict with its limb, the feed verdict and
   the declared wait, each rendered verbatim from the readings row.

   **`Next:`** names exactly one box — the first open one in section order. Every box ticked
   → `Next: ✅ every box ticked — /vault-cli:complete-task closes it`. A `defer_date` in the
   future renders `Next: ⏸️ deferred to <date>` instead, and `blocked_by` renders
   `Next: ⛔ blocked by <task>` — the same dispositions the goal sweep uses, so the two
   cannot describe one row differently.

5. **Blocked-by-you jump list — only when the session is live and gated.** Resolve the
   owning session's pane through the shipped join and emit the one-line
   `scripts/jump-link.py <PANEID>` output. **Never a hand-written URL** — the token lives in
   a 0600 file, so a hand-built link is either broken or leaks it. No gate → no section.

6. **Never fabricate state** — report only what the page and the readings row show this run.
   No recommendation, no verdict, no `👤 You:` panel, no TTS, no `SendMessage`. For "what
   should I do about this task", that is `/supervisor:worker-drive`, not this snapshot.

⚠️ **A task whose boxes are all ticked but whose status is not `completed` is a row, not an
error.** It renders `Next: ✅ every box ticked — /vault-cli:complete-task closes it`; closing
it is the round's act, never this command's.
