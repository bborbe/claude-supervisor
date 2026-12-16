#!/usr/bin/env python3
"""closer-gate-lint — `Stop`: do not gate the operator on a step the rules already authorise.

WHAT IT BLOCKS, AND WHY A BLOCK RATHER THAN A WARNING. A worker that ends its turn on
`👤 You: approve: …` or `👤 You: review: …` for a step the global rules already authorise
is asking for a second approval of a decision the plan gate already took. Measured
2026-10-19, two workers in one fleet sweep:

    Worker "Update Go to 1.27.2" (pane 809):
        approve: reply `watch` — I run /github-pr-watch on imap-spam-deleter#11/#12
    Worker "Backtest Agents Publish to the Production ActualTrade Event Topic…" (pane 832):
        review: draft PR bborbe/trading#380 — reply `go` and I run the local review

Both steps are reversible, in-scope and non-production, and both are already named as
no-ask work: `~/.claude/CLAUDE.md` § After Opening a PR § PR Watch Guards prefers
`/github-pr-watch`, and § PR Bot Review Trigger orders the local review loop before
`gh pr ready`. § Execution Phase No Re-Ask performs a written, reversible,
non-production subtask with no `approve:` line. Each gate still costs the operator an
action, and gates are the binding throughput constraint.

⚠️ **The allow-list is DERIVED from those rules, not invented, and may not widen without
an operator decision.** It is the verb vocabulary of the After Opening a PR rules, plus the
no-ask verbs those rules name outright. Adding a verb is an operator decision, taken per
closer class and recorded on the vault task that measured the class.

⚠️ **`gh pr merge` is allow-listed in its plain form only** (operator decision 2026-10-30).
§ After Opening a PR § Merge on Green says in terms to "merge without asking", which makes
the plain merge no-ask in its own right; the earlier text here read § Execution Phase
No Re-Ask's do-not-weaken list as keeping every merge gated, and the two rules were left
contradicting each other. `--admin` stays gated — it bypasses branch protection — and that
exclusion lives in `DENY`, checked before `ALLOW` is walked, because `match_allow` returns
the first match: a per-pattern lookahead would let a body naming both `--admin` and
another allow-listed verb through on the other entry. Pinned by
`fixtures/closer-gate-lint/14-gh-pr-merge-admin.jsonl` and
`15-session-close-with-admin-merge.jsonl`. Compaction and
`git worktree remove` were measured in the same decision and deliberately left gated:
neither has a no-ask basis in CLAUDE.md, so allow-listing either would mean writing a new
rule first, not editing this list.

⚠️ **The matcher is verb-based and cannot verify the rule's own preconditions.** It cannot
tell whether the subtask is written in the task file, or whether a `gh pr ready` is on an
own PR. That is why the list is confined to verbs the After Opening a PR rules make no-ask
in their own right, and why an accepted false positive is the right trade: a linted
`gh pr ready` on someone else's PR costs one turn of the model being told to proceed; it
never performs a wrong action, because the model still does the work.

⚠️ **Fail-open, on every path.** This runs on `Stop` in every session that loads the
plugin. A hook that blocks, crashes, or prompts degrades the session it observes, so every
failure path here exits 0 having done nothing. The cost of a missed lint is one operator
gate; the cost of a fail-closed hook is a broken turn in every session on the machine.

⚠️ **`stop_hook_active` is a loop guard, not a courtesy — and it is bounded, not
unconditional.** Exit 2 continues the turn; a model that ends the continued turn on the
same closer would re-block forever without a guard. So the retry is allowed — with ONE
exception: when the previous `Stop` blocked this same closer and the closer is unchanged,
it is blocked once more (`blocked-retry`), and only a third identical stop is allowed.
The bound is read from this hook's own record, so the worst case is two consecutive
blocks, never a loop. Measured 2026-11-08: on the deciding 7-day window the unconditional
allow released **21** re-emitted closers naming already-authorised verbs.

Usage (from `hooks/hooks.json`, `Stop`):

    stdin: the hook payload, carrying `transcript_path` and `stop_hook_active`
    exit 0: allow the stop (also every fail-open path)
    exit 2: block the stop; stderr is shown to the model, which continues the turn

⚠️ **The record is written on ALLOW and BLOCK alike**, so an absent record means the hook
did not run rather than that nothing happened. The write is fail-open, and the record is
read by exactly one thing — the bounded retry above — where a lost record can only cost
the extra block, never a stuck turn.

SECOND CHECK — A WAIT ON SOMETHING THAT DIES WITH THE SESSION. A `🟡 WAITING` closer whose
`⏰ Ends:` names a session-bound mechanism — a background sub-agent, a Monitor, a
`run_in_background` shell, a `ScheduleWakeup`, a `CronCreate` — and no durable observable
waits on a notice that can never arrive once the session ends. Measured 2026-11-08, pane
619 (session `e6807caf`):

    ⏰ Ends:   chunk 7a and 7c completion notices (background agents)

The previous session had ended, both agents died with it, and the worker sat 23 minutes at
an empty prompt on a task unmoved for 28 hours — found only by a human reading the pane.
Nobody keeps a background sub-agent, by design (operator decision 2026-11-08: forbid it as
a wait rather than build a keeper), so `~/.claude/CLAUDE.md` § Async State Closer requires
the observable to outlive the session.

⚠️ **The observable is banned, not the mechanism.** The same rule REQUIRES the in-session
watcher in the `(mechanism, id)` slot — `/github-pr-watch` is itself a background shell — so
a closer naming a session-bound class passes whenever it also names a durable observable:
a file, a 32-hex card id, a `defer_date` / ISO date, or an external probe (a PR, CI, `gh`,
`kubectl`, a pod, a URL). Operator decision 2026-11-08 ("Observable only", card
`3d9c0b310909dc8ca406169621673957`). A literal ban would exit 2 on every compliant PR-watch
closer, which is a broken rule rather than a strict one.

⚠️ **It runs before the gate checks**, because the shape it exists for ends `👤 You: nothing`,
which the gate checks return `not-a-gate` on. It reads the `⏰ Ends:` line from the same
message `last_closer` reads, through `reap-closer.py`'s one scanner. The record carries
`class` (the matched mechanism) and `phrase` (the `⏰ Ends:` text) on every invocation —
`null` when nothing was flagged.

Kill switch: `SUPERVISOR_CLOSER_GATE_LINT=off`. State dir override:
`SUPERVISOR_CLOSER_GATE_LINT_STATE_DIR`.
"""

import importlib.util
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.request
from datetime import datetime, timezone

_HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(_HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


store_tls = _load("store_tls", "store-tls.py")

KILL_SWITCH_ENV = "SUPERVISOR_CLOSER_GATE_LINT"
STATE_DIR_ENV = "SUPERVISOR_CLOSER_GATE_LINT_STATE_DIR"
STATE_SUBDIR = "closer-gate-lint"

# ⚠️ Both bounds are documented because a reader depends on the shape: the file keeps its
# most recent `RECORD_KEEP` lines once it passes `RECORD_CAP_BYTES` or 200 lines, whichever
# binds first.
RECORD_CAP_BYTES = 262144
RECORD_KEEP = 200

UNKNOWN_SESSION = "unknown-session"

DECISION_ALLOW, DECISION_BLOCK = "allow", "block"

# ⚠️ The one reason that is not a fresh decision: a closer the lint already blocked, seen
# again on the continued turn's `Stop`. Bounded — see `_retry_verdict`.
RETRY_REASON = "blocked-retry"

# ⚠️ Sentinel for "this record predates the `ends` field". A pre-fix record carries no
# `ends`, and comparing its `None` against a real line would read as CHANGED and release a
# closer that was never corrected. Absent means "cannot tell" — fall back to `closer` alone.
NO_ENDS = object()

# `approve:` / `review:` are the two gate verbs the closer contract defines. `you run:` is
# deliberately not here — a command the operator must execute is not a step the model may
# simply perform.
GATE_RE = re.compile(r"^(approve|review):\s*(.+)$", re.IGNORECASE)

# The handle check reads a WIDER verb set than the allow-list: a `you run:` that names a
# card is an instruction to poll or answer it, and an unpollable handle there freezes the
# reader exactly as it does under `review:`.
HANDLE_GATE_RE = re.compile(r"^(approve|review|you run):\s*(.+)$", re.IGNORECASE)

# A card handle is hex named AS a card — after `card`, `item` or `poll`, optionally
# backticked. ⚠️ Keyed on that word, never on bare hex: closers cite commit SHAs (7–40
# hex) all the time, and a bare-hex rule would refuse every one of them.
CARD_HANDLE_RE = re.compile(
    r"(?:\b(?:card|item)(?:[ _-]?id)?|\bpoll)\b[\s:#`'\"=]*([0-9a-f]{4,})\b", re.IGNORECASE)

# ⚠️ An all-digit run is a number (`item 202611`, a PR, a date), never a store id: the
# store mints lowercase hex, and a run with no a–f letter is overwhelmingly a count.
_HEX_LETTER_RE = re.compile(r"[a-f]", re.IGNORECASE)

# `attention-ask.py` `STORE_ITEM_ID_LEN`: `poll` refuses any other length. ⚠️ The
# predicate is "not pollable", never "not resolvable" — an 8-char prefix DOES resolve
# through `attention-card-lookup.py`, so a resolvability test would pass the very input
# this exists to refuse.
STORE_ITEM_ID_LEN = 32


def unpollable_handles(body):
    """Card handles in `body` that `poll` cannot address."""
    return [h for h in CARD_HANDLE_RE.findall(body)
            if len(h) != STORE_ITEM_ID_LEN and _HEX_LETTER_RE.search(h)]


# ⚠️ ANY 32-hex run, deliberately not keyed on the word `card`/`item`/`poll` the way
# `CARD_HANDLE_RE` is. That one refuses a handle `poll` cannot ADDRESS; this one refuses
# one it can address but the store does not HOLD. The word in front of the id is not what
# makes the second defect wrong, so keying on it would miss `answered 3f2a…` shapes.
FULL_CARD_RE = re.compile(r"\b[0-9a-f]{32}\b", re.IGNORECASE)

# The `🔴 BLOCKED` state line of `~/.claude/CLAUDE.md` § Async State Closer. ⚠️ Anchored to
# a line that carries the `·` separator, so a message that merely DISCUSSES a blocked row
# in prose (a manager rendering a table, a docstring) is not read as a state line.
BLOCKED_LINE_RE = re.compile(r"^[\s>*#-]*🔴\s*BLOCKED\b.*·", re.MULTILINE)

# What a BLOCKED closer may name as its owner: a card id, a manager / supervisor role, a
# re-checkable `⏰ Ends:` observable, or — the case the first draft missed — an
# operator-directed VERB, which names the operator as the owner by construction.
#
# ⚠️ That last arm is not a convenience. `fixtures/e4fd1919-transcript.jsonl` is a RECORDED
# real closer whose `👤 You:` reads `you run: switch this tab to accept edits (Shift+Tab),
# then reply go` — a legitimate block on a step only the operator can take. Refusing it is
# the false positive that made the bot request changes on #778.
#
# ⚠️ A bare "waiting on someone" still names none of these, which is the shape this check
# exists to refuse.
OWNER_RE = re.compile(
    r"\b[0-9a-f]{8,32}\b"                        # card id, or a session-id prefix
    r"|\bmanager\b|\bsupervisor\b"               # a role that can actually be reached
    r"|⏰\s*Ends:"                                # a declared, re-checkable observable
    r"|^\s*(?:approve|review|you run|pick)\b"    # an operator verb names the operator
    # ⚠️ `later (on <trigger>):` is the `parked-wait` closer (`docs/closer-classes.md`), and
    # the Async State Closer treats the VERB as a legal closer — the operator has deferred to
    # a named trigger, so it names an owner exactly as `pick` does. Without this arm the lint
    # refused a `🔴 BLOCKED` line over one, which is a false positive on a legal shape.
    #
    # ⚠️ **Not "the PARKED closer".** `reap-closer.py`'s `PARKED_RE` is `pick|approve` and
    # carries an operator ruling that such a row is NOT reaped — a different, load-bearing
    # meaning in the same repo. `parked-wait` is this shape's own class name.
    #
    # ⚠️ The arm is needed even though some recorded parked-waits already pass: those carry a
    # 32-hex card id, which the first arm matches. The ones the old regex REFUSED carry a
    # PROSE trigger — `later (on either blocker landing)`, `later (on accept edits granted)`,
    # `later (on a free interactive worker slot)` — none of which is hex, a role, or an
    # `⏰ Ends:`.
    r"|^\s*later\s*\(on\b",
    re.IGNORECASE | re.MULTILINE)

STORE_PROBE_ENV = "SUPERVISOR_CLOSER_GATE_LINT_STORE"
STORE_TIMEOUT_SECONDS = 1.5


def card_in_store(item_id, environ=None):
    """`True` / `False` when the store answers, `None` when it cannot be asked.

    ⚠️ Fail-open is part of the contract, not a nicety: `None` must never block. A `Stop`
    hook that refuses a session because the store is down would break every session on the
    machine, and a missed lint costs one operator gate.
    """
    environ = os.environ if environ is None else environ
    if (environ.get(STORE_PROBE_ENV) or "").strip().lower() == "off":
        return None
    base = (environ.get("ATTENTION_STORE_URL") or "http://localhost:18080").rstrip("/")
    try:
        request = urllib.request.Request(f"{base}/api/1.0/attention/{item_id}")
        with urllib.request.urlopen(
            request,
            timeout=STORE_TIMEOUT_SECONDS,
            context=store_tls._ssl_context(),
        ) as response:
            return 200 <= response.status < 300
    except urllib.error.HTTPError as exc:
        return False if exc.code == 404 else None
    except Exception:
        return None


# The operator-verb closers an absent-card probe may run on. ⚠️ `pick` is here but not in
# `GATE_RE`: it asks the operator to choose, so a card nobody can answer is the same defect,
# even though it is not a gate the lint releases.
GATE_OR_HANDLE_RE = re.compile(r"^(?:approve|review|you run|pick)\b", re.IGNORECASE)

# A `pick —` closer whose RECOMMENDED option names a manager-owned action. ⚠️ The mint guard
# (`attention-log.py` `mint_closer_question` → `manager_settleable_verb`) suppresses such a
# card BY DESIGN — a manager-owned action must never be an operator menu option — but the
# suppression is SILENT: the emitting session sees a clean turn and believes it asked, so the
# question reaches nobody. Measured 2026-12-11, `suppressed.jsonl`: `family=flag | reason=
# recommended option is a manager action`. This check refuses the turn so the session learns
# in its own turn, naming the offending option. It does NOT change the guard's decision.
#
# ⚠️ The VERB classification is NOT reimplemented here — it is LOADED from
# `manager-menu-guard`'s `names_manager_owned_action`, the same predicate
# `attention-log.py` loads, so the lint and the guard cannot drift. Only the `pick` option
# PARSING is local: the closer line is the sole carrier of the menu, and the patterns mirror
# `attention-log.py`'s `pick_options`.
_PICK_LEAD = re.compile(r"^\s*pick\b\s*[—–-]?\s*", re.I)
_PICK_ANY_LEAD = re.compile(r"^\s*pick\s+any\b\s*[—–-]?\s*", re.I)
_PICK_ITEM = re.compile(r"^(\d+)\.\s+(.+)$")
_PICK_SEP = "·"
_PICK_REC = re.compile(r"^(.*?)\s*\(recommended(?:\s*[—–-]\s*(.*?))?\)\s*$", re.I | re.S)

#: The Go `manager-menu-guard` subcommand owns the predicate. An absolute default so a
#: launchd job's minimal PATH resolves it; CLAUDE_WRAPPER_BIN overrides in tests.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)
_guard_module = None
_guard_loaded = False


def _manager_guard_query(args, payload=None):
    proc = subprocess.run(
        [CLAUDE_WRAPPER, "manager-menu-guard", *args],
        input=None if payload is None else json.dumps(payload),
        capture_output=True,
        text=True,
        timeout=20,
    )
    if proc.returncode != 0:
        raise RuntimeError((proc.stderr or "").strip() or "manager-menu-guard refused")
    return json.loads(proc.stdout)


class _GoManagerGuard:
    def __init__(self, verbs):
        self.MANAGER_VERBS = verbs

    def names_manager_owned_action(self, label, page_titles=()):
        args = ["--check-labels"]
        if page_titles:
            args.append("--page-titles")
        return _manager_guard_query(args, [label])[0]


def _manager_guard():
    """The canonical predicate, or `None` when the Go binary is not installed.

    Cached so a Stop hook pays the query once per process. Fail-OPEN by construction —
    `None` makes the manager-owned check a no-op, so a missing binary can never block a
    turn.
    """
    global _guard_module, _guard_loaded
    if not _guard_loaded:
        _guard_loaded = True
        try:
            verbs = _manager_guard_query(["--manager-verbs"])
            _guard_module = _GoManagerGuard(verbs)
        except Exception:
            _guard_module = None
    return _guard_module


def manager_owned_pick_option(body):
    """The full text of a `pick —` closer's RECOMMENDED option when it names a manager-owned
    action, else `None`.

    ⚠️ Mirrors `attention-log.py`'s `answer_options` on which marker counts: a SINGLE-pick
    menu keeps only its FIRST `(recommended)` (later ones are stripped before the guard sees
    them), so only that one is judged; a `pick any —` (MULTIPLE) menu keeps every marker and
    all are judged. Judging a stripped marker would block a turn the guard would mint.

    Fail-open at every step: no guard module, a non-menu, a malformed item, or no
    `(recommended)` marker all return `None` and skip the check.
    """
    guard = _manager_guard()
    if guard is None:
        return None
    any_lead = _PICK_ANY_LEAD.match(body)
    lead = any_lead or _PICK_LEAD.match(body)
    if not lead:
        return None
    parts = [p.strip() for p in body[lead.end():].split(_PICK_SEP)]
    if len(parts) < 2:
        return None
    # ⚠️ All-or-nothing, as `attention-log.py`'s `pick_options`: if ANY part is not a
    # numbered item the whole line is not a menu, so nothing is judged — a partial parse
    # would block a turn whose closer the guard reads as free text.
    items = []
    for part in parts:
        item = _PICK_ITEM.match(part)
        if not item:
            return None
        items.append(item.group(2).strip())
    # ⚠️ Mirror `answer_options`: a SINGLE-pick menu keeps only the FIRST `(recommended)`
    # marker (later ones are stripped), so the guard judges only that one — this must too,
    # or it would block a turn whose card the guard would mint. A `pick any —` menu is
    # MULTIPLE, where every marker survives, so all are judged.
    single = any_lead is None
    for text in items:
        rec = _PICK_REC.match(text)
        if not rec:
            continue
        label = rec.group(1).strip()
        if not label:
            return None
        try:
            if guard.names_manager_owned_action(label):
                return label
        except Exception:
            return None
        if single:
            # The first marker is operator-only; a later marker is stripped by
            # `answer_options` and never reaches the guard.
            return None
    return None


def _manager_pick_message(label):
    return (
        f"closer-gate-lint: this `pick` closer's RECOMMENDED option — `{label}` — names a "
        "manager-owned action, so the mint guard (`attention-log.py` `mint_closer_question`) "
        "suppresses the card. That suppression is CORRECT — a manager-owned action must never "
        "be an operator menu option — but it is SILENT, so this turn looked like it asked and "
        "nothing reached the operator. Do not wait for an answer: perform the manager-owned "
        "step yourself now (flag / approve / open / resume / ready / file / re-prioritise / "
        "repair a page box), or, if the operator genuinely must decide, rewrite the `pick` so "
        "EVERY option is operator-only.\n"
    )


# A `⏰ Ends:` line carrying an observable. ⚠️ Matched over the whole message, never the
# `👤 You:` body alone — the conventional layout puts it on its own line.
ENDS_OWNER_RE = re.compile(r"^[\s>*#-]*⏰\s*Ends:\s*\S", re.MULTILINE)

# PANE-ONLY ASKS FROM A SESSION WITH NO PANE. A headless supervisor worker has nobody at
# its keyboard, so a closer asking the operator to press Shift+Tab or to type a harness
# slash command into "this tab" names an action no one can take: the attention board
# shows a card, the worker waits out its timeout, and nothing moves. Measured 2026-11-05..11
# in the attention store: 131 Shift+Tab and 279 `/reload-plugins` closer lines in 7 days.
#
# ⚠️ Headless is read from `CLAUDE_CODE_ENTRYPOINT`, never from `WEZTERM_PANE`. Measured
# 2026-11-11 across 42 live session records: every tab session reported `cli` and every
# headless worker `sdk-cli`, while `WEZTERM_PANE` is inherited from the spawner (so a
# headless worker can carry one) and was measured unset in a genuine tab session.
# ⚠️ The SAME closer from a tab is legitimate — the recorded `e4fd1919` fixture
# (`you run: switch this tab to accept edits (Shift+Tab), then reply go`) is a real block
# on a step only the operator can take there — so this check fires on the headless
# entrypoint ONLY, and an absent or unknown value is treated as a tab (fail-open).
PANELESS_ENTRYPOINT_ENV = "CLAUDE_CODE_ENTRYPOINT"
PANELESS_ENTRYPOINT = "sdk-cli"
PANE_ONLY_ASK_RE = re.compile(
    r"\bshift\s*[-+]?\s*tab\b"                   # the permission-mode switch
    # ⚠️ `(?![\w./-])`, NOT `\b`: `\b` holds between `t` and `-`, so `/exit-codes.md`,
    # `~/exit` and `./rename-notes.md` all matched and a paneless closer merely CITING a
    # path was refused. The lookbehind also excludes `~` and `.`, or a home-relative
    # `~/exit` still matched — the second half of the same bot finding. Measured by the PR bot on #794 — the first draft shipped `\b` and
    # its own path fixture used forms without a leading slash, so it passed.
    r"|(?<![\w/.~-])/(?:reload-plugins|exit|rename)(?![\w./-])",  # harness-only slash commands
    re.IGNORECASE)


def pane_only_ask(body, environ):
    """The pane-only phrase a paneless session's operator-verb closer asks for, or `None`.

    Scoped to operator-verb closers (`GATE_OR_HANDLE_RE`): a `👤 You: nothing` line that
    merely mentions Shift+Tab in prose asks the operator for nothing.
    """
    if (environ.get(PANELESS_ENTRYPOINT_ENV) or "").strip() != PANELESS_ENTRYPOINT:
        return None
    if not GATE_OR_HANDLE_RE.match(body):
        return None
    # ⚠️ A closer that names a full store card id is an ask the operator CAN answer on the
    # board — exactly the `approve-run.py` route `_paneless_message` prescribes. Mentioning
    # Shift+Tab as context there ("unavailable here") must not re-block the fix.
    # Whether that card exists is the absent-card check's job, which runs next.
    if FULL_CARD_RE.search(body):
        return None
    found = PANE_ONLY_ASK_RE.search(body)
    return found.group(0) if found else None


def owner_named(body, text=""):
    """Whether a BLOCKED closer names an owner the fleet can route to.

    ⚠️ Two haystacks on purpose: the `👤 You:` body carries the card id / role / operator
    verb, while a `⏰ Ends:` observable is conventionally its OWN line below it. A
    body-only search refused the very shape this task exists to accept.
    """
    if OWNER_RE.search(body):
        return True
    return bool(text and ENDS_OWNER_RE.search(text))


def absent_card_handles(body, environ=None, card_probe=None, max_probes=3):
    """Full-width card ids in `body` the store does not hold. Fail-open: unknown is not absent.

    ⚠️ Deduped and capped. A `Stop` hook that probed every token in a pathological body at
    `STORE_TIMEOUT_SECONDS` each would outlive the hook's own timeout and be killed — which
    is not the same as allowing the stop, so the cap is a correctness bound, not a nicety.
    """
    probe = card_probe or card_in_store
    absent = []
    for handle in list(dict.fromkeys(FULL_CARD_RE.findall(body)))[:max_probes]:
        try:
            if probe(handle, environ) is False:
                absent.append(handle)
        except Exception:
            continue
    return absent

# Derived from `~/.claude/CLAUDE.md` § After Opening a PR and § Execution Phase No Re-Ask
# § Named No-Ask Actions. ⚠️ Order is irrelevant; the name is what the record carries.
ALLOW = (
    ("github-pr-watch", re.compile(r"/github-pr-watch\b", re.IGNORECASE)),
    ("coding-local-review", re.compile(r"/coding:local-review\b", re.IGNORECASE)),
    ("coding-pr-review", re.compile(r"/coding:pr-review\b", re.IGNORECASE)),
    ("gh-pr-ready", re.compile(r"\bgh\b.*\bpr\s+ready\b", re.IGNORECASE)),
    ("dark-factory-prompt-approve", re.compile(r"\bdark-factory\s+prompt\s+approve\b", re.IGNORECASE)),
    ("dark-factory-spec-approve", re.compile(r"\bdark-factory\s+spec\s+approve\b", re.IGNORECASE)),
    ("vault-cli-session-close", re.compile(r"/vault-cli:session-close\b", re.IGNORECASE)),
    ("gh-pr-merge", re.compile(r"\bgh\b.*\bpr\s+merge\b", re.IGNORECASE)),
)

# ⚠️ A GLOBAL deny, deliberately not a lookahead inside one ALLOW entry. `match_allow`
# returns the FIRST match, so a body naming both `--admin` and another allow-listed verb
# is released by the other entry and the admin bypass slips through — measured on
# `approve: /vault-cli:session-close then gh pr merge 60 --merge --admin`, where the
# session-close entry matched first. Checking here makes the exclusion independent of
# ALLOW's order and of which verb the closer happens to name first.
DENY = (
    re.compile(r"--admin\b", re.IGNORECASE),
)

# ⚠️ The one prose alias, and it is measured rather than guessed: the observed pane-832
# closer says "I run the local review", never the verb. A verb-only matcher would miss the
# exact line this hook exists for.
PROSE_ALIASES = (
    ("coding-local-review", re.compile(r"\blocal review\b", re.IGNORECASE)),
)

# The precondition each allow-listed verb carries in the rules, named in the message.
# ⚠️ The hook cannot verify any of these — it is verb-based by construction — so the
# message says what to check rather than implying the check already happened. An entry
# absent here carries no precondition the rules attach.
WHEN = {
    "gh-pr-merge": "the PR is bot-approved and its CI is green (§ After Opening a PR § Merge on Green)",
    "gh-pr-ready": "the local review loop is clean, CI is green and origin/master is merged",
    "vault-cli-session-close": "the task is terminal on disk (§ Async State Closer)",
}


ENDS_MARKER = "⏰ Ends:"

# The five session-bound classes. ⚠️ `Monitor` is case-sensitive and must stand alone: a
# lowercase `monitor` inside a path (`$XDG_STATE_HOME/claude-supervisor/monitor-check/…`) is a file, which is
# the opposite of what this class names. A Kubernetes CronJob is external, so the cron
# class is the `CronCreate` tool only.
SESSION_BOUND = (
    ("background-sub-agent", re.compile(
        r"\b(?:background\s+(?:sub-?)?agents?|sub-?agents?|agent\s+tasks?)\b", re.IGNORECASE)),
    ("monitor", re.compile(r"(?<![\w/.-])Monitor(?![\w/.-])")),
    ("run-in-background-shell", re.compile(
        r"\brun_in_background\b|\bbackground\s+(?:bash|shell)s?\b", re.IGNORECASE)),
    ("schedule-wakeup", re.compile(r"\bScheduleWakeup\b", re.IGNORECASE)),
    ("cron-create", re.compile(r"\bCronCreate\b", re.IGNORECASE)),
)

# Anything a keeper can read after the session is gone. ⚠️ A watcher's own timeout
# (`times out ~18:40`) is NOT a clock observable — it dies with the watcher — so a bare
# HH:MM never counts; only a `defer_date`, an ISO date, or an ISO datetime does.
#
# ⚠️ Two boundary rules, each bought with a measured regression:
#
#  1. The terminator is `(?!\w)`, never `\b`. A `Z` suffix is a WORD character, so `\b`
#     after the final digit can never match `2026-11-09T15:30Z`. `(?!\w)` rejects a
#     trailing word run only where it is not a single-character separator: `2026-11-09abc`
#     and `2026-11-0912` are rejected, while `2026-11-09123` is accepted by the parser as
#     23:00 (separator `1`, hour `23`) — see the known limitation below.
#
#     ⚠️ The arm is PREFIX-bounded, not shape-bounded: `2026-11-09T15` and
#     `2026-11-09T15:30abc` both CLEAR, by backtracking to a `YYYY-MM-DDThh` prefix that
#     terminates at end-of-string or before the `:`. Any cleared line still carries a
#     complete durable date, so the looseness is acceptable for this class — but it is
#     not rejection, and the rejected examples above are the only genuine ones.
#  2. It must NOT include `-`. `\b` matched between `9` and `-`, so `(?![\w-])` newly
#     blocked `2026-11-09-15:30` — which `datetime.fromisoformat` accepts, with `-` as
#     the separator — and `2026-11-09-rollout`. A narrowing that blocks a compliant
#     closer is the exact false positive this class exists to remove.
#
# The separators are `[Tt ]` and the suffix `[Zz]`, because `parse_defer_date` accepts
# both cases: it rewrites a lowercase `z` to `+00:00`, and `fromisoformat` takes any
# single separator character. Hours may stand alone (`2026-11-09T15`), which the parser
# also accepts.
#
# ⚠️ Known limitation: because this arm accepts only `[Tt ]` as the date/time separator,
# a parser-accepted clock using any other single separator — `2026-11-09X15:30`, or
# `2026-11-09123` read as 23:00 — is still BLOCKED. That is a false positive of the same
# family PR #730 fixed, left deliberately: widening the separator class is a separate
# change (it alters a `Stop` hook loaded in every session), tracked outside this fix.
#
# The arm remains a SHAPE-subset of `defer-date.py`'s `parse_defer_date`, not a range
# subset: `2026-11-09T99:99` matches here and the parser calls it invalid. That
# looseness is pre-existing on the date-only arm (`2026-13-45` already matched) and is
# deliberately NOT tightened — a narrowing would newly block closers that pass today,
# and a range-invalid clock is the writer's typo, not a reason to block a compliant
# closer.
DURABLE = (
    ("file", re.compile(
        r"(?:^|[\s`(\"'])(?:~|\.{0,2})/[\w.-]+|\b[\w-]+\.(?:md|jsonl?|log|ya?ml|txt|out|csv)\b"
        r"|\b(?:files?|mtime)\b", re.IGNORECASE)),
    ("card-id", re.compile(r"\b[0-9a-f]{32}\b", re.IGNORECASE)),
    # ⚠️ Two LOCAL probes, each re-runnable after the session ends — the closer
    # contract's own test. Measured 2026-11-19 in the Fleet Manager session: both were
    # blocked, and the session-bound word that decided each one was the
    # `(mechanism, id)` slot CLAUDE.md § Async State Closer REQUIRES. Neither is a
    # loosening: a background shell dies with the session, which is why it still blocks
    # (`test_a_non_durable_observable_is_still_blocked_by_its_slot`).
    #
    # The liveness arm needs BOTH halves — the probe name and a full uuid. An 8-char
    # prefix is not re-probeable (`commands/open.md` refuses one as `❌ TRUNCATED ID`),
    # and a uuid with no probe names nothing to re-run.
    # ⚠️ `liveness-oracle.py` is the name the emitted re-check command uses since PR
    # #1465 repointed `reap-line.py` / `closeline`; both names must match or a closer
    # pairing a watcher with the emitted command reads as session-bound.
    ("liveness-probe", re.compile(
        r"\b(?:session-liveness|liveness-oracle)\.py\b[^\n]*?"
        r"\b[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}\b", re.IGNORECASE)),
    # The task-field arm is keyed to a KNOWN field name, never to "any trailing token":
    # `task get "<title>" prints execution` is a statement, not a field read, and a
    # looser pattern would clear it. Extend this list when a new field becomes load-bearing.
    ("task-field-read", re.compile(
        r"\bvault-cli\b[^\n]*?\btask\s+get\b[^\n]*?[\"'][^\"']+[\"']\s+"
        r"(?:phase|status|assignee|claude_session_id|task_identifier|defer_date|due_date"
        r"|priority|category|mode|role|flag|title)\b", re.IGNORECASE)),
    ("clock", re.compile(
        r"\bdefer_date\b|\b\d{4}-\d{2}-\d{2}"
        r"(?:[Tt ]\d{2}(?::\d{2}(?::\d{2}(?:\.\d+)?)?)?(?:[Zz]|[+-]\d{2}:?\d{2})?)?"
        r"(?!\w)")),
    ("external-probe", re.compile(
        r"\bPR\b|#\d+\b|\bCI\b|\bgh\s|\bkubectl\w*\b|https?://|\bpods?\b|\bcontainer\b"
        r"|\brelease\b|\btag\s+v\d|\bworkflow\b|\bdeploy(?:ment)?\b", re.IGNORECASE)),
)


def ends_body(line):
    """Everything after `⏰ Ends:`, entities and backticks stripped."""
    body = line.split(ENDS_MARKER, 1)[1] if ENDS_MARKER in line else line
    return body.replace("&nbsp;", " ").strip().strip("`").strip()


# ⚠️ SC4's own clause — *"the in-session watcher may stay in the `(mechanism, id)` slot"* —
# means the slot may name a mechanism WITHOUT that mechanism being the observable. A
# classifier that reads the whole body cannot tell the two apart, so it reds a legal
# closer whenever the watcher is a Monitor. Measured 2026-11-25 on session `de5e925c`:
# `⏰ Ends: tag on \`bborbe/github-update-go-agent\` containing \`d0849b7a\`, observed by
# Monitor \`bkrc2l2og\`` — the awaited thing is an external git tag and the Monitor only
# watches it. It red the day and restarted the goal's 7-day window.
#
# The distinction is PRODUCER vs WATCHER, and it is "which words appear where", not "which
# words appear":
#
#   * WATCHER — a Monitor, or a clause that labels itself `mechanism:` / `observed by` /
#     `watched by` / `via`. None of these produces the awaited thing; they report on it or
#     wake the session to look. Removed before classification.
#   * PRODUCER — a sub-agent, a background agent, a `run_in_background` shell, a
#     `CronCreate`, or a BARE `(ScheduleWakeup …)` slot. The awaited thing IS that
#     mechanism's output (`the build finishes (run_in_background shell b7k2)`, `chunk
#     completion notices (background agents)`, `next fleet round 18:26 (ScheduleWakeup,
#     900 s)`), so it dies with the session and stays session-bound.
#
# ⚠️ The `mechanism:` label does not exempt a producer word: `(mechanism: harness sub-agent
# completion notification …)` is still the sub-agent's return, so a slot naming a producer
# word is never a watcher slot.
#
# Measured 2026-11-25 over the 291 records naming a session-bound word: 74 bare
# `(Monitor …)` + 4 `(mechanism: Monitor …)` + 37 `(mechanism: ScheduleWakeup …)` are
# watcher slots; 125 bare `(ScheduleWakeup …)` and 47 sub-agent parentheticals are
# producers. Re-deriving the whole log through this rule moves 15 records, every one from
# a class to clean and none the other way.
PRODUCER = re.compile(
    r"\b(?:background\s+(?:sub-?)?agents?|sub-?agents?|agent\s+tasks?"
    r"|run_in_background|background\s+(?:bash|shell)s?"
    r"|CronCreate)\b", re.IGNORECASE)

# A watcher slot must name a Monitor or carry the `mechanism:` label. A bare
# `(ScheduleWakeup …)` is a producer — that is what keeps `next fleet round 18:26
# (ScheduleWakeup, 900 s)` red.
WATCHER_MARK = re.compile(r"\bMonitor\b|\bmechanism\s*:", re.IGNORECASE)

# The phrase forms, anchored to the clause END: text after the phrase is the session's own
# follow-up, never the observable.
WATCHER_PHRASE = re.compile(
    r"(?:[,;—–-]|\s)*(?:observed|watched|polled)\s+by\b.*$"
    r"|(?:[,;—–-]|\s)*\bvia\s+(?:an?\s+)?(?:Monitor|ScheduleWakeup|CronCreate"
    r"|run_in_background)\b.*$",
    re.IGNORECASE | re.DOTALL)

# A slot left holding only filler is not an observable — `⏰ Ends: nothing (Monitor x)`
# waits on the Monitor itself, so it must fall back to the full body and stay red.
AWAITED_FILLER = re.compile(r"\bnothing\b|[^\w]", re.IGNORECASE)


def awaited_body(body):
    """`body` with the in-session watcher slots removed — the observable it waits on."""
    kept, index = [], 0
    while index < len(body):
        if body[index] == "(":
            close = body.find(")", index)
            slot = body[index:close + 1] if close != -1 else ""
            # ⚠️ An unbalanced slot is left in place: a truncated record must not have
            # its observable cut away, which is the fail-open direction.
            if slot and WATCHER_MARK.search(slot) and not PRODUCER.search(slot):
                index = close + 1
                continue
        kept.append(body[index])
        index += 1
    return WATCHER_PHRASE.sub("", "".join(kept)).strip(" -—–,;\t")


def session_bound_class(line):
    """The session-bound class an `⏰ Ends:` waits on with no durable observable, or `None`."""
    body = ends_body(line)
    if not body:
        return None
    # ⚠️ Strip the watcher slot BEFORE the durable check: a durable observable anywhere
    # still clears the closer, and removing the slot first keeps a watcher's own id
    # (`Monitor b6yrejohe`) from being read as part of the observable.
    awaited = awaited_body(body)
    if not AWAITED_FILLER.sub("", awaited):
        awaited = body
    for _name, pattern in DURABLE:
        if pattern.search(awaited):
            return None
    for name, pattern in SESSION_BOUND:
        if pattern.search(awaited):
            return name
    return None


# ⚠️ A PR reference is only a re-probeable observable when it names its REPOSITORY. The
# round's probe (`scripts/observable-reprobe.py`) resolves `owner/repo#N` and a
# `github.com/owner/repo/pull/N` URL; a bare `PR #N` or `PR N` leaves it a number with no
# repo, so it renders `unprobeable` and the wait is never re-checked — measured 2026-11-11:
# 36 of 324 declarations named a PR, 4 were qualified, and the other 32 could not be probed.
#
# ⚠️ **Both bare shapes are real, and they are not the same string.** The attention store
# carries `PR #516` and `PR 738`; the no-hash form is not a typo for the hashed one, so a
# matcher built to `PR #N` alone passes a declaration that is just as unprobeable.
#
# ⚠️ **This mirrors `observable-reprobe.py`'s `_BARE`, and it must stay mirrored.** That
# pattern is the one that decides `unprobeable`, and it also accepts `pull request <n>` —
# a form this matcher would otherwise let through while the probe refused it, which is a
# closer that blocks nothing and is still never re-checked.
# ⚠️ The plural is included because the probe does not resolve it either: measured
# 2026-11-11, `observables("pull requests 12")` returns `[]`, so a slot written that way is
# `unprobeable` while a singular-only matcher let it through.
PR_BARE = re.compile(r"\b(?:PR|pull\s+requests?)\s*#?\s*\d+", re.IGNORECASE)

# A `repo#N` with no owner (`nuke#567`) is NOT qualified — the owner would have to be
# guessed, and guessing it is how a probe lands on another org's identically numbered PR.
# The lookbehind is what separates it from the tail of a qualified `owner/repo#N`, whose
# only candidate match is preceded by `/`.
PR_REPO_ONLY = re.compile(r"(?<!/)\b[A-Za-z0-9_.-]+#\d+")

# What the re-probe can actually resolve — `observable-reprobe.py`'s `_QUALIFIED` plus its
# `_URL`. The scheme is optional there because a scheme-less `github.com/o/r/pull/N` is a
# common copy shape, and this matcher must accept exactly what the probe resolves: a
# reference the probe can read but this check rejects is a false block on a compliant
# closer, and the reverse is a wait that passes here and renders `unprobeable` there.
PR_QUALIFIED = re.compile(
    r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#\d+"
    r"|(?:https?://)?(?:www\.)?github\.com/[\w.-]+/[\w.-]+/pull/\d+")

# ⚠️ A slot that names a pull request in WORDS but carries no number at all —
# `` `bborbe/claude-supervisor` PR for branch `fix/x` reaching green `` — is `unprobeable`
# for exactly the reason a bare `PR #N` is, and the number-shaped matchers above cannot
# see it: there is no number to match. Measured 2026-11-11: 8 of 36 PR-bearing declarations
# matched only on the word (`the PR watcher returns a verdict (background job …)`,
# `PR watch reports approval on `328f7ef9` and CI green`).
PR_WORD = re.compile(r"\bPR\b|\bpull\s+requests?\b", re.IGNORECASE)

# Everything the probe CAN see in a slot — the mirror of `observable-reprobe.py`'s `_BARE`,
# `_QUALIFIED`, `_URL` and `_HASH`. A slot carrying any of these is either resolvable or is
# the documented bare-`#N` gap below, so the word-only arm must not fire on it.
# ⚠️ `_HASH` is what keeps `the verdict lands on #973` passing; dropping it would widen this
# arm into the gap the comment below deliberately left open.
PR_OBSERVABLE = re.compile(
    r"(?i:\b(?:PR|pull\s+requests?)\s*#?\s*\d+)"
    r"|[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#\d+"
    r"|(?:https?://)?(?:www\.)?github\.com/[\w.-]+/[\w.-]+/pull/\d+"
    r"|#\d+")

# ⚠️ Deliberately NOT covered: a bare `#N` with no `PR` word (`the verdict lands on #973`).
# It is a PR reference in context, but `#` also introduces issue numbers and headings, and
# the measured population spells its PR references with the word. Widening later is cheap;
# a false block on a compliant closer is not. A closer written as `#973` alone therefore
# still passes — a known gap, not an oversight.


def unqualified_pr(line):
    """The bare PR reference in an `⏰ Ends:` slot that no qualified span covers, or `None`.

    ⚠️ **A qualified reference elsewhere in the slot does NOT excuse a bare one.** The
    obvious implementation — return `None` as soon as `PR_QUALIFIED` matches anywhere —
    is wrong, and was measured wrong on review: `observable-reprobe.observables()` is
    called by `wait-reprobe.py` with **no repo**, and it only merges a bare `PR #N` into a
    qualified one when a repo resolves (`add()`'s key is `(obs_repo or repo, number)`).
    With none, `PR #516 on bborbe/claude-supervisor#516` yields TWO observables, one of
    them `repo: None`, and `verdict()` ANDs it to `unprobeable` — so a presence-based
    short-circuit passes exactly the declaration this rule exists to refuse.
    """
    body = ends_body(line)
    if not body:
        return None
    spans = [m.span() for m in PR_QUALIFIED.finditer(body)]

    def covered(match):
        return any(start <= match.start() and match.end() <= end for start, end in spans)

    for pattern in (PR_BARE, PR_REPO_ONLY):
        for match in pattern.finditer(body):
            if not covered(match):
                return match.group(0)
    return None


def pr_without_number(line):
    """The PR word in an `⏰ Ends:` slot that names a pull request but no number, or `None`.

    A separate check from `unqualified_pr`, not a branch of it: that one refuses a *number*
    the probe cannot resolve, this one refuses a slot that never gets as far as a number.
    Neither subsumes the other — `PR #12` has a number and no repository, `PR for branch
    fix/x` has a repository and no number.

    ⚠️ A repo and a branch are not a PR reference. `` `bborbe/claude-supervisor` PR for
    branch `fix/x` `` names both and still resolves to nothing, so this arm cannot be
    satisfied by looking for an `owner/repo` span — the span is exactly what the recorded
    shape carries.
    """
    body = ends_body(line)
    if not body:
        return None
    word = PR_WORD.search(body)
    if not word:
        return None
    if PR_OBSERVABLE.search(body):
        return None
    return word.group(0)


def state_dir():
    """The record's directory, read at call time so a test can redirect it."""
    return (os.environ.get(STATE_DIR_ENV)
            or os.path.join(
                os.path.expanduser(os.environ.get("XDG_STATE_HOME") or "~/.local/state"),
                "claude-supervisor",
                STATE_SUBDIR,
            ))


def record_path(session_id, directory=None):
    """The record's path for one session. ⚠️ Fixed and documented: a reader depends on it."""
    safe = re.sub(r"[^A-Za-z0-9._-]", "_", str(session_id or UNKNOWN_SESSION)) or UNKNOWN_SESSION
    return os.path.join(directory or state_dir(), f"{safe}.jsonl")


def previous_record(session_id, environ=None):
    """The last record written for this session, or `{}`. Never raises.

    ⚠️ The ONE place this hook's own record is consulted by a verdict, and only by the
    bounded retry below. A missing, empty or unreadable file is a fail-open path like any
    other: the retry is allowed exactly as it was before this existed.
    """
    try:
        directory = (environ or {}).get(STATE_DIR_ENV) or state_dir()
        with open(record_path(session_id, directory), encoding="utf-8",
                  errors="replace") as fh:
            lines = [ln for ln in fh.read().splitlines() if ln.strip()]
        return json.loads(lines[-1]) if lines else {}
    except Exception:
        return {}


def trim_records(path, cap=RECORD_CAP_BYTES, keep=RECORD_KEEP):
    """Keep the most recent `keep` lines once `path` passes `cap` bytes. Never raises.

    ⚠️ Written through a temporary file and `os.replace`d, so a kill mid-trim leaves
    either the old file or the new one — never a half-written one.
    """
    try:
        if os.path.getsize(path) <= cap:
            return
        with open(path, encoding="utf-8", errors="replace") as fh:
            lines = fh.readlines()
        tmp = f"{path}.tmp"
        with open(tmp, "w", encoding="utf-8") as fh:
            fh.writelines(lines[-keep:])
        os.replace(tmp, path)
    except Exception:
        return


def write_record(record, directory=None):
    """Append one record. ⚠️ Never raises, and never touches the verdict."""
    try:
        os.makedirs(directory or state_dir(), exist_ok=True)
        path = record_path(record.get("session_id"), directory)
        line = json.dumps(record, sort_keys=True, ensure_ascii=False) + "\n"
        with open(path, "a", encoding="utf-8") as fh:
            fh.write(line)
        trim_records(path, cap=RECORD_CAP_BYTES, keep=RECORD_KEEP)
        return path
    except Exception:
        return None


def _reap_closer():
    """`scripts/reap-closer.py`, loaded by path.

    ⚠️ Loaded rather than imported: the filename carries a hyphen, and this script ships
    as a plugin artifact with no sibling guaranteed on `sys.path`. `last_closer(path)` is
    the one closer extractor already in this repo — a second copy is the defect, not the
    optimisation.
    """
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "reap-closer.py")
    spec = importlib.util.spec_from_file_location("reap_closer", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def last_closer(transcript_path):
    """`(timestamp, line)` for the transcript's last `👤 You:` line, or `None`.

    Assistant messages only, and the LAST one — both properties belong to
    `reap-closer.py`'s extractor and are pinned by its own tests.
    """
    return _reap_closer().last_closer(transcript_path)


def last_closer_and_ends(transcript_path):
    """`(timestamp, you_line, ends_line_or_None)` from one scan, or `None` with no closer.

    Delegates to `reap-closer.py` like `last_closer` — one scanner, one message.
    """
    return _reap_closer().last_closer_and_ends(transcript_path)


def last_closer_scan(transcript_path):
    """`(timestamp, you_line, ends_line_or_None, message_text_or_None)` from ONE scan.

    Same single scan as `last_closer_and_ends`, plus the message text the owner test
    needs. ⚠️ Two separate calls could straddle a write and decide on a closer the
    operator never saw, which is the defect `last_closer_and_ends` exists to avoid.
    """
    return _reap_closer().last_closer_scan(transcript_path)


def closer_body(line):
    """Everything after `👤 You: `, with the entities and backticks a closer carries stripped."""
    body = line.split("👤 You:", 1)[1] if "👤 You:" in line else line
    body = body.replace("&nbsp;", " ")
    return body.strip().strip("`").strip()


def match_allow(body):
    """The allow-list entry name the closer's action names, or `None`.

    ⚠️ Matched against the whole closer body, not just the text after the verb: the
    observed `/github-pr-watch` closer spells the verb as `` `watch` `` and names the
    command later in the same line.
    """
    for pattern in DENY:
        if pattern.search(body):
            return None
    for name, pattern in ALLOW:
        if pattern.search(body):
            return name
    for name, pattern in PROSE_ALIASES:
        if pattern.search(body):
            return name
    return None


def _retry_verdict(payload, environ, verdict, card_probe=None):
    """The `stop_hook_active` branch: ONE re-block of a re-emitted closer, then allow.

    ⚠️ The loop guard exists so a continued turn ending on the same closer cannot re-block
    forever, and an unconditional allow is not the only way to keep that promise. A model
    that re-emits the closer it was just told to perform gets told once more; a model that
    re-emits it a third time is stuck, and blocking again would loop without end. The bound
    is read from this hook's own record — the file the docstring already promises is
    written on ALLOW and BLOCK alike — so it survives across the separate `Stop`
    invocations, and the worst case is two consecutive blocks, never a loop.

    ⚠️ Every uncertainty allows. A missing transcript, an unreadable record, a different
    closer, or a previous record that was already a retry all fall back to the old
    unconditional allow, so a broken read can only cost the extra block, never a stuck turn.
    """
    inner = dict(payload)
    inner["stop_hook_active"] = False
    code, text, record = evaluate(inner, environ, card_probe)
    closer = record.get("closer")
    if code != 2:
        return verdict(0, "stop-hook-active", closer=closer)
    previous = previous_record(payload.get("session_id"), environ)
    if not closer or previous.get("decision") != DECISION_BLOCK:
        return verdict(0, "stop-hook-active", closer=closer)
    if previous.get("reason") == RETRY_REASON:
        # ⚠️ The retry already happened once. This is the third identical stop, which is
        # the state the guard exists for — allowing it is what keeps the bound finite.
        return verdict(0, "stop-hook-active", closer=closer)
    if previous.get("closer") != closer:
        return verdict(0, "stop-hook-active", closer=closer)
    # ⚠️ The observable is part of "unchanged", not decoration. A continued turn that keeps
    # `👤 You:` byte-identical and fixes ONLY its `⏰ Ends:` line has done the work the block
    # asked for; comparing `closer` alone re-blocked it and left a cosmetic reword of a
    # correct line as the only escape. Absent `ends` on an older record means "cannot tell"
    # — never "changed" — so the pre-fix behaviour is preserved there.
    prev_ends = previous.get("ends", NO_ENDS)
    if prev_ends is not NO_ENDS and prev_ends != record.get("ends"):
        return verdict(0, "stop-hook-active", closer=closer)
    code2, _unused, retry = verdict(2, RETRY_REASON, verb=record.get("verb"),
                                    matched=record.get("matched"), closer=closer,
                                    cls=record.get("class"), phrase=record.get("phrase"))
    return code2, _retry_message(text), retry


def _retry_message(text):
    """The re-block's stderr: says it is a retry, then repeats the original reason."""
    return (
        "closer-gate-lint: this closer was blocked on the previous stop and has been "
        "re-emitted unchanged. Blocking once more instead of releasing it through the loop "
        "guard; perform the step now. (A third identical stop is allowed, so this cannot "
        "loop.)\n" + text
    )


def evaluate(payload, environ=None, card_probe=None):
    """`(exit_code, stderr_text, record)` — the whole decision, pure but for the transcript read.

    `card_probe(item_id, environ) -> True|False|None` is injectable so the store read is
    testable without a live service; `None` means "cannot tell" and never blocks.
    """
    environ = os.environ if environ is None else environ
    session_id = payload.get("session_id") if isinstance(payload, dict) else None
    # ⚠️ Bound BEFORE `verdict` is defined: the early returns (kill switch, no transcript
    # path) run before the scan, and a closure read of an unassigned name raises NameError.
    ends = None

    def verdict(code, reason, verb=None, matched=None, closer=None, cls=None, phrase=None):
        return code, _message(reason, verb, matched) if code else "", {
            "ts": datetime.now(timezone.utc).isoformat(),
            "session_id": session_id,
            "decision": DECISION_BLOCK if code else DECISION_ALLOW,
            "reason": reason,
            "verb": verb,
            "matched": matched,
            "closer": (closer or "")[:200] or None,
            # ⚠️ Recorded so the retry branch can tell a CORRECTED `⏰ Ends:` from a
            # re-emitted one. Without it a continued turn that fixes only its observable
            # compares equal on `closer` and is re-blocked as `blocked-retry` — the fix
            # reads as invisible and the only escape is rewording a line that was right.
            "ends": (ends or "")[:200] or None,
            "class": cls,
            "phrase": (phrase or "")[:200] or None,
        }

    if (environ.get(KILL_SWITCH_ENV) or "").strip().lower() == "off":
        return verdict(0, "kill-switch")
    if payload.get("stop_hook_active") is True:
        # ⚠️ A loop guard, not a courtesy — see the module docstring. Bounded, not
        # unconditional: one re-block, then the stop is allowed.
        return _retry_verdict(payload, environ, verdict, card_probe)

    transcript = payload.get("transcript_path")
    if not transcript:
        return verdict(0, "no-transcript-path")
    try:
        found = last_closer_scan(transcript)
    except Exception:
        return verdict(0, "transcript-unreadable")
    if not found:
        return verdict(0, "no-closer")

    _ts, line, ends, text = found
    # ⚠️ Before the gate checks: the shape this catches ends `👤 You: nothing`, which they
    # return `not-a-gate` on. Fail-open — a matcher error skips this check, never blocks.
    if ends:
        try:
            cls = session_bound_class(ends)
        except Exception:
            cls = None
        if cls:
            code, _text, record = verdict(2, "session-bound-ends", closer=line,
                                          cls=cls, phrase=ends_body(ends))
            return code, _ends_message(cls, ends_body(ends)), record
    # ⚠️ Independent of the session-bound check above, not a branch of it: `PR #12` matches
    # the `external-probe` durable class, so `session_bound_class` returns `None` for it and
    # the wait passes every existing check while staying unprobeable. Fail-open — a matcher
    # error skips this check, never blocks a closer.
    if ends:
        try:
            bare = unqualified_pr(ends)
        except Exception:
            bare = None
        if bare:
            code, _text, record = verdict(2, "unqualified-pr-reference", closer=line,
                                          phrase=bare)
            return code, _pr_message(bare), record
    # ⚠️ A third, independent check: a slot that names a pull request in words but carries
    # no number at all. `unqualified_pr` above cannot see it — there is no number to match —
    # and `session_bound_class` cannot either, since a PR is an external probe and not a
    # session-bound one. Fail-open: a matcher error skips this check, never blocks.
    if ends:
        try:
            word = pr_without_number(ends)
        except Exception:
            word = None
        if word:
            code, _text, record = verdict(2, "pr-reference-without-number", closer=line,
                                          phrase=word)
            return code, _pr_word_message(word), record
    body = closer_body(line)
    # ⚠️ Before the card and gate checks: a pane-only ask is unanswerable whatever card it
    # carries, and `you run:` is not a verb the allow-list path ever reaches. Fail-open.
    try:
        pane_only = pane_only_ask(body, environ)
    except Exception:
        pane_only = None
    if pane_only:
        code, _text, record = verdict(2, "paneless-pane-only-ask", closer=line,
                                      phrase=pane_only)
        return code, _paneless_message(pane_only), record
    # ⚠️ A `pick —` closer whose recommended option is a manager-owned action is suppressed
    # by the mint guard — correctly, but SILENTLY. Refuse it here so the session learns in
    # its own turn rather than believing it asked. Fail-open: an unimportable guard or a
    # malformed menu skips this check.
    try:
        pick_verb = manager_owned_pick_option(body)
    except Exception:
        pick_verb = None
    if pick_verb:
        code, _text, record = verdict(2, "manager-owned-pick", closer=line,
                                      phrase=pick_verb)
        return code, _manager_pick_message(pick_verb), record
    handle_gate = HANDLE_GATE_RE.match(body)
    if handle_gate:
        bad = unpollable_handles(body)
        if bad:
            code, _text, record = verdict(2, "unpollable-handle",
                                          verb=handle_gate.group(1).lower(), closer=line)
            return code, _handle_message(bad), record

    # ⚠️ THE SHARP SHAPES ONLY — operator decision 2026-11-10, card
    # `f5b085a591e5a5d7ca130860fabc6cc0`. A card-less `pick` closer is RECORDED for the
    # fleet round, never blocked: the closer-mirror mint became opt-in on 2026-10-17
    # because Stop-hook mirrors were 58.3% of board volume, so blocking every card-less
    # `pick` would reverse that decision and refuse most sessions on the machine.
    # ⚠️ GATE closers only. `FULL_CARD_RE` matches ANY 32-hex run, so probing every closer
    # would refuse a session that merely CITES an md5 or a uuid in prose. The defect this
    # refuses — an operator gate nobody can answer — only exists on a gate closer.
    if GATE_OR_HANDLE_RE.match(body):
        absent = absent_card_handles(body, environ, card_probe)
        if absent:
            code, _text, record = verdict(2, "absent-card", closer=line)
            return code, _absent_card_message(absent), record
    # ⚠️ The owner test searches the WHOLE message, not just the `👤 You:` body: the
    # conventional Async State Closer layout puts `⏰ Ends:` on its own line below the
    # verb, so a body-scoped search refused exactly the shape this task exists to accept.
    if text and BLOCKED_LINE_RE.search(text) and not owner_named(body, text):
        code, _text, record = verdict(2, "ownerless-blocked", closer=line)
        return code, _blocked_owner_message(), record

    gate = GATE_RE.match(body)
    if not gate:
        return verdict(0, "not-a-gate", closer=line)
    verb = gate.group(1).lower()
    matched = match_allow(body)
    if matched is None:
        return verdict(0, "not-allow-listed", verb=verb, closer=line)
    return verdict(2, "allow-listed", verb=verb, matched=matched, closer=line)


def _ends_message(cls, phrase):
    return (
        f"closer-gate-lint: `⏰ Ends: {phrase}` waits on a {cls} — a mechanism that runs "
        "inside this session and dies with it, so its notice can never arrive once the "
        "session ends and no keeper can probe it. CLAUDE.md § Async State Closer: the "
        "observable must outlive the session. Rewrite `⏰ Ends:` to lead with something "
        "readable after this session is gone — a file (path or mtime), a full 32-hex card "
        "id, a `defer_date` / ISO date, or an external probe (PR, CI, `gh`, `kubectl`, a "
        "pod) — and keep the watcher in the `(mechanism, id)` slot as the wake. If nothing "
        "durable exists yet, make the producer write one, or set `defer_date` and exit.\n"
    )


def _pr_message(phrase):
    return (
        f"closer-gate-lint: `⏰ Ends: …{phrase}…` names a pull request with no repository, "
        "so the round's re-probe cannot resolve it and renders `unprobeable` — a wait "
        "nobody can re-check. Write the reference QUALIFIED, in the same `⏰ Ends:` slot: "
        "`owner/repo#N` (e.g. `bborbe/nuke#698`) or a "
        "`https://github.com/owner/repo/pull/N` URL. ⚠️ `repo#N` without an owner is not "
        "enough — the owner would have to be guessed, and the probe would land on another "
        "org's identically numbered PR.\n"
    )


def _pr_word_message(phrase):
    return (
        f"closer-gate-lint: `⏰ Ends: …{phrase}…` names a pull request but carries no PR "
        "number, so the round's re-probe resolves nothing and renders `unprobeable` — a "
        "wait nobody can re-check. ⚠️ A repository or a branch name is not a PR reference: "
        "the probe needs the number. Write it QUALIFIED, in the same `⏰ Ends:` slot: "
        "`owner/repo#N` (e.g. `bborbe/nuke#698`) or a "
        "`https://github.com/owner/repo/pull/N` URL.\n"
    )


def _paneless_message(phrase):
    return (
        f"closer-gate-lint: this session has no pane ({PANELESS_ENTRYPOINT_ENV}="
        f"{PANELESS_ENTRYPOINT}), and the closer asks the operator for `{phrase}` — a "
        "keystroke or harness command nobody can perform here, so the card it mints cannot "
        "be answered. CLAUDE.md § Permission Mode Precheck and § Deploy Then Verify "
        "Plugins: route it instead. One risky or production-touching command → post it with "
        "`~/.claude/scripts/approve-run.py` (a card the operator answers; the helper runs the command). "
        "Routine shipping steps blocked by the classifier → `SendMessage` your manager to "
        "switch this worker's mode or respawn it with `shipping: true`, and close "
        "`🔴 BLOCKED` naming that manager. A plugin reload → tell your manager (a restart, "
        "same session id) or the Fleet Manager, or finish without it. Never put the "
        "keystroke to the operator.\n"
    )


def _absent_card_message(handles):
    named = ", ".join(f"`{h}`" for h in handles)
    return (
        f"closer-gate-lint: the closer names card {named}, which the attention store does "
        "not hold. An operator answering that id has nothing to answer, so the gate never "
        "reaches anyone. Post the ask with `attention-ask.py post`, name the `ITEM_ID:` it "
        "prints, then end the turn.\n"
    )


def _blocked_owner_message():
    return (
        "closer-gate-lint: this closer reports `🔴 BLOCKED` but names no owner. A block "
        "nobody owns is invisible: the fleet round can only route it to a manager or "
        "re-check an observable if the closer names one. CLAUDE.md § Async State Closer — "
        "name the owner in the `👤 You:` line. ⚠️ **All five arms `OWNER_RE` accepts**, "
        "because this message steers what the next model writes and naming three of them "
        "sent it to mint a card where a cheaper form already passes: the full 32-hex card "
        "id or session-id prefix the operator must answer; the manager or supervisor that owns it; a re-checkable "
        "`⏰ Ends:` observable; an operator verb (`pick` / `approve:` / `review:` / "
        "`you run:`); or the `parked-wait` form `later (on <trigger>): …`. "
        "`waiting on someone` is not an owner.\n"
    )


def _handle_message(handles):
    named = ", ".join(f"`{h}`" for h in handles)
    return (
        f"closer-gate-lint: the closer names card handle {named}, which is not a full "
        f"{STORE_ITEM_ID_LEN}-hex store item id — `attention-ask.py poll` refuses it, so "
        "nobody can answer this gate through the store. Replace it with the full id from "
        "the post's `ITEM_ID:` line, then end the turn.\n"
    )


def _message(reason, verb, matched):
    if reason != "allow-listed":
        return ""
    # ⚠️ The message must not assert the step is reversible. `gh pr merge` is
    # irreversible, so the old "reversible, in-scope, non-production … keep the line if
    # the action is irreversible" pair contradicted itself on the exact closer the
    # allow-list now releases, and a careful model resolved it by keeping the gate —
    # reinstating the cost the entry exists to remove. Name the precondition instead:
    # it is the thing the rules actually attach, and the thing this hook cannot check.
    lines = [
        f"closer-gate-lint: `{verb}:` names {matched}, which the global rules already "
        "authorise for this step (CLAUDE.md § Execution Phase No Re-Ask; § After Opening "
        "a PR; § Async State Closer).",
    ]
    when = WHEN.get(matched)
    if when:
        lines.append(
            f"Precondition those rules attach, which this hook cannot check: {when}.")
    lines.append(
        "Verify the precondition, then perform the step now and continue — do not end the "
        "turn on an operator gate. Keep the `approve:`/`review:` line only if the "
        "precondition does not hold, or the action is outside this task's declared scope.")
    return "\n".join(lines) + "\n"


def _bare_record(reason):
    """A record for a path that failed before a payload could be parsed.

    ⚠️ `session_id` is `None` here — the stdin document that would have carried it is
    exactly what could not be read — so these land in the `unknown-session` file.
    """
    return {"ts": datetime.now(timezone.utc).isoformat(), "session_id": None,
            "decision": DECISION_ALLOW, "reason": reason,
            "verb": None, "matched": None, "closer": None, "class": None, "phrase": None}


def main():
    try:
        payload = json.load(sys.stdin)
    except Exception:
        write_record(_bare_record("malformed-stdin"))
        return 0
    if not isinstance(payload, dict):
        write_record(_bare_record("non-object"))
        return 0
    try:
        code, text, record = evaluate(payload)
    except Exception:
        # An internal error is a fail-open path like any other, and it is recorded so a
        # guard that is crashing is visible rather than merely quiet.
        write_record(_bare_record("internal-error"))
        return 0
    write_record(record)
    if code:
        sys.stderr.write(text)
    return code


if __name__ == "__main__":
    sys.exit(main())
