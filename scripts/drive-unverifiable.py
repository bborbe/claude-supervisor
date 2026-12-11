#!/usr/bin/env python3
"""Silence is investigated: a session unverifiable for 2 consecutive rounds is acted on.

`agents/fleet-drive.md` classifies a row `unverifiable` when a probe could not run, no
task resolved, or no `CLOSERS` row exists -- and its verdict table then says
"observation only, never nudged". That is correct for one round and wrong for a run of
them: the row leaves the digest's candidate set, `drive-retained.py` keeps re-probing it
from the task file, and nothing ever reads the session itself. Measured 2026-10-21: one
drive leg marked 99 of 101 candidates unverifiable and did nothing.

So a session unverifiable for **two consecutive rounds** has its pane read, and gets one
of three outcomes:

  * **nudge** -- the pane renders a closer line, so the line is quoted back to the session
    verbatim. Read-only context: it authorises nothing, and it says so.
  * **escalation** -- the pane RESOLVES but no closer can be read from it (unreadable, or
    rendering none), so the manager cannot see what the session waits on and an attention
    card says so.
  * **observation** -- no pane resolves at all. Measured 2026-10-22: 102 of 114 unverifiable
    rows resolved no pane. Such a session is not silent, it is GONE: there is nothing to
    read and nothing the operator can do about it, which is the test every card has to
    pass. It is recorded in the `UNVERIFIABLE` block as an observation, produces no card,
    and -- because nothing was sent -- consumes no per-round cap slot.

WHY THE OBSERVATION IS A THIRD MARKER, NOT A THIRD ACTION. `drive-share.py` counts any
non-empty `unverifiable_action` as an action taken, because for a nudge or a card that is
what it means. An observation took no action, so writing it there would inflate the
detected->verified numerator by one on every pane-less row -- the metric this rule exists
to keep honest. It therefore lives in its own `unverifiable_observation` field, which
`drive-share.py` does not read, and it is cleared with the streak exactly as the action
marker is. The two markers are independent, so a row observed while pane-less that later
gains a pane still gets its one action.

WHY THE PANE READ IS HERE AND NOT IN THE AGENT. `agents/fleet-drive.md` forbids the agent
looking for a pane itself, and the one place it may not look is exactly where the answer
lives. A script is the sanctioned route: it holds `python3`, the agent does not render a
link, and -- the load-bearing part -- a markdown file has no callable seam, so the
acceptance replay could not discriminate a build that reads the pane from one that
reprints a stored string. `decide()` is that seam; the test stubs it and counts.

WHY AT LEAST TWO, AND WHY IT STILL FIRES ONLY ONCE. The trigger is `streak >= 2`; the
thing that stops a repeat is the ledger's `unverifiable_action` marker, not the count. An
equality test on `== 2` reads as the tighter rule and is the wrong one: a row held back by
the per-round cap keeps advancing its streak, so the round that finally admits it sees 3,
never 2, and it would be acted on never. The marker also carries the ordinary case — a
session silent for six rounds gets one action, not five, which is the nag the ledger's
suppression rule exists to prevent. A verdict that is not `unverifiable` clears both the
streak and BOTH markers, so a session that recovers and later goes silent is acted on again.
The streak is consecutive only when its round tag equals the ledger's own `round`, so a
gap resets the count without anything having to notice it.

WHY AT MOST THREE ROWS A ROUND. The threshold bounds how LONG a session waits, not how
MANY act at once, and the two are different hazards. Measured on the first `v0.201.0`
round (2026-10-22T13:01Z): 112 sessions reached streak 1 in the same round, because the
field was new and every retained row started from nothing -- so the next round would have
opened up to 112 pane reads and emitted up to 112 nudges or attention cards in one tick.
Most were rows with no task file or long-dead sessions, whose only possible action is a
card saying "no pane resolves": nothing the operator can DO, which is the test every
card has to pass. Those rows are now OBSERVATIONS and never reach the cap at all (see the
observation bullet above), so the cap spends its slots only on rows that resolve a pane. The cap orders by LONGEST streak first, then session id, so a backlog
drains oldest-first and nothing starves; a held-back row keeps its streak and its empty
action marker, so it stays eligible, and `render()` names the rows held back so a backlog
is visible rather than silently dropped. A cap that reported nothing would be
indistinguishable from a threshold that stopped firing.

WHAT THIS DOES NOT DO. It never decides the row's verdict -- that is the agent's, from
the digest. It reads the ledger and this round's entries, and writes only the entries it
is handed.

Subcommands: handle
"""
import argparse
import json
import os
import subprocess
import sys

#: Exit code for a ledger or payload this script will not act on. Distinct from 1 (a
#: crash) so a caller can tell "refused" from "broke" -- a refused round acted on nothing.
REFUSED = 2

#: Exit code for "the block rendered and printed, but the digest mirror could not be
#: written". Distinct from REFUSED (nothing was acted on) and from 1 (a crash): the paste
#: is still on stdout and the `.drive` still carries it, so the round must report the lost
#: mirror rather than either retrying or reading it as a quiet round.
MIRROR_FAILED = 3

#: The consecutive-unverifiable count at which a row becomes actionable. The test is
#: `>=`, and the ledger's `unverifiable_action` marker is what makes the action fire once
#: per silence -- see the module docstring for why an equality test is the wrong rule.
THRESHOLD = 2

#: How many rows may be acted on in ONE round. The threshold alone is unbounded, and that
#: is not a theoretical worry: the first round on `v0.201.0` put 112 sessions at streak 1
#: at once, so the next round would have emitted up to 112 nudges or attention cards in a
#: single tick. Most were rows with no task file or long-dead sessions, whose only possible
#: action is a card saying "no pane resolves" -- pure noise on a board the operator reads
#: for things they must DO. Same shape, same remedy as `next-focus.py`'s "at most three per
#: round", adopted after 38 open rows once put 38 cards up at once.
MAX_ACTIONS = 3

HERE = os.path.dirname(os.path.abspath(__file__))
LINK_SCRIPT = os.path.join(HERE, "jump-link.py")

#: The ledger's one writer is the Go subcommand that replaced `drive-ledger.py` on
#: 2026-12-11 (arguments, stdout and exit codes unchanged).
#: ⚠️ An ABSOLUTE default, never a bare name: a launchd-run round has
#: PATH=/usr/bin:/bin:/usr/sbin:/sbin and no CLAUDE_WRAPPER_BIN, where a bare
#: `claude-wrapper` does not resolve and every ledger read would fail closed.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "~/.local/bin/claude-wrapper"
)

#: A closer line begins the line it renders on. Matched with `startswith` after stripping
#: leading indentation -- never by containment, because a pane discussing a closer (a task
#: page, a session quoting another) would otherwise match. Same rule, same reason, as
#: `agents/gate-relay-read.md` step 3.
#:
#: ⚠️ **This is the whole dialect set, not just the `👤 You:` form.** A session renders its
#: closer in whichever shape its tier prescribes, and only the first six entries were
#: recognised here, so every other shape read as "no closer":
#:
#:   * `👤 You:` and the bare verbs -- the explicit closer line.
#:   * `⏰ Ends:` -- a clock-bound declaration rendered on its own line.
#:   * the four frozen labels of a `/vault-cli:post-compact` resume block. That block is
#:     the schema `commands/post-compact.md` fixes and forbids renaming, and it carries no
#:     `👤 You:` line at all -- so every manager that compacted rendered as silent.
#:
#: The condensed `📌` form is NOT in this tuple: it is matched by `_is_condensed_closer()`,
#: because a bare `📌 Task:` anchor line is on every session and would otherwise class every
#: row as a closer.
#:
#: Measured 2026-11-22, 2026-11-23 and 2026-12-08: three distinct live sessions (a condensed
#: goal-manager closer, an `⏰ Ends:`-only closer, a post-compact resume block) each read as
#: `none` and each produced an escalation card saying the pane rendered no closer line.
#: The harness's own lines are deliberately absent: `❯` (composer), `✻ …` (turn timer),
#: `⏵⏵ auto mode on` and `※ recap:` are not closers, and matching one would suppress a
#: real escalation.
CLOSER_MARKERS = (
    "👤 You:",
    "pick —",
    "approve:",
    "review:",
    "you run:",
    "later (on",
    "⏰ Ends:",
    "Next action:",
    "Live background:",
    "Un-pushed / uncommitted:",
    "Open decision:",
)

#: The state tokens a closer panel's state line carries. A `📌` line counts as a condensed
#: closer only when one of these (or an `⏰ Ends:`) is on it -- see `_is_condensed_closer()`.
STATE_TOKENS = ("🟢", "🟡", "🔴", "🔵", "⚪")

#: The command a rendered line names as the pane read. A constant, not the invoking argv,
#: so the payload records the same command every round and a reader can re-run it verbatim.
PANE_COMMAND = "wezterm cli get-text --pane-id"


def read_ledger(script=None):
    """(ledger, None) or (None, reason). Never treats a refusal as an empty ledger.

    `claude-wrapper drive-ledger read` normalises every entry through the ported
    `canonical()`, so a value read back from here is already a clean non-negative int and
    this file needs no second coercion rule -- the ledger owns the storage and the
    normalisation together.

    `script` is the test seam: a path to a Python stub keeps the module unit-testable
    without a built binary. Production always takes the Go subcommand.
    """
    command = (
        [sys.executable, str(script)] if script else [CLAUDE_WRAPPER, "drive-ledger"]
    )
    out = subprocess.run(command + ["read"], capture_output=True, text=True)
    if out.returncode != 0:
        return None, (out.stderr or "").strip() or "drive-ledger read refused"
    try:
        return json.loads(out.stdout), None
    except ValueError as exc:
        return None, "drive-ledger read emitted unparseable JSON: %s" % exc


def resolve_pane(sid, script=None, endpoint=None, timeout=15):
    """The WezTerm pane id for a session, or "" when none resolves.

    Read from `GET /api/1.0/who-needs-me` — the service's own session→pane answer —
    rather than by spawning `who-needs-me.py --pane-for` (changed 2026-11-18). The
    spawn cost a fresh interpreter per session per round, and the service already
    holds the registry and the pane list the resolver reads.

    ⚠️ **An ambiguous prefix resolves to "" rather than the first match**, the rule the
    spawned resolver states: two sessions sharing a prefix are not interchangeable, and
    a guessed pane links the operator to the wrong tab. A read that fails is "" too —
    the caller renders "no pane resolves", never a wrong one.

    `script` is accepted and IGNORED: callers and tests still pass it, and removing the
    parameter would break them for no gain.
    """
    import urllib.request

    base = (
        endpoint or os.environ.get("ATTENTION_STORE_URL") or "http://localhost:18080"
    ).rstrip("/")
    try:
        with urllib.request.urlopen(
            base + "/api/1.0/who-needs-me", timeout=timeout
        ) as resp:
            payload = json.loads(resp.read().decode("utf-8") or "{}")
    except (OSError, ValueError):
        return ""
    if not isinstance(payload, dict):
        return ""
    hits = [
        str(row.get("pane")).strip()
        for row in (payload.get("sessions") or [])
        if isinstance(row, dict)
        and str(row.get("session_id") or "").startswith(sid)
        and str(row.get("pane") or "").strip()
    ]
    return hits[0] if len(hits) == 1 else ""


def pane_text(pane):
    """The pane's visible screen, or None when it cannot be read.

    `None` is not an empty screen. An unreadable pane and a pane rendering no closer are
    different states -- the first says the read failed, the second says the session
    showed nothing -- and folding them together would let a broken read render as a
    session with nothing to say. Same three-state rule as `scripts/live-workers.py`.
    """
    out = subprocess.run(
        ["wezterm", "cli", "get-text", "--pane-id", str(pane)],
        capture_output=True,
        text=True,
    )
    if out.returncode != 0:
        return None
    return out.stdout


def render_link(pane, script=None):
    """The clickable jump target for a pane, or "" when none can be rendered.

    This is the one place the plugin renders a link with a script rather than by hand --
    `agents/fleet-drive.md` forbids the AGENT rendering one because it holds no python3,
    and `jump-link.py` is the instrument that does. Every failure path there already
    degrades to the `/supervisor:jump <N>` fallback, so "" here means the pane id itself
    was empty, not that the link server is down.
    """
    if not pane:
        return ""
    out = subprocess.run(
        [sys.executable, str(script or LINK_SCRIPT), str(pane)],
        capture_output=True,
        text=True,
    )
    if out.returncode != 0:
        return ""
    lines = [line.strip() for line in (out.stdout or "").splitlines() if line.strip()]
    return lines[-1] if lines else ""


def _is_condensed_closer(line):
    """True when a stripped `📌` line is a condensed closer rather than a bare anchor.

    `📌 Task: [...]` alone is the anchor line every session renders, and treating it as a
    closer would report every row as nudged rather than escalated -- an over-match that
    suppresses the one card the operator needs. The condensed closer is the anchor line
    that ALSO carries the state (`📌 No task anchor — goal manager · 🟡 WAITING on 3
    workers · … · ⏰ Ends: …`), because carrying the state is what makes it the closer
    panel rather than the anchor.
    """
    if not line.startswith("📌"):
        return False
    return "⏰ Ends:" in line or any(t in line for t in STATE_TOKENS)


def is_closer_line(line):
    """True when a stripped pane line is a closer, in any of the recognised dialects."""
    return line.startswith(CLOSER_MARKERS) or _is_condensed_closer(line)


def last_closer(text):
    """The last closer line the pane renders, or "" when it renders none.

    Last, not first: a pane holds prior conversation, and the question a session is
    actually waiting on is the one at the bottom. Line-start matching, never containment
    -- see CLOSER_MARKERS and `is_closer_line()`.

    A closer is found wherever on the screen it renders. There is no tail anchor and no
    fixed offset above the composer: the composer `❯` and the status bar sit below the
    closer, so a positional read (last non-empty line, last N lines) misses it, and a
    closer placed further up is missed by the same read. Scanning every line with
    `is_closer_line()` is the whole rule.
    """
    found = ""
    for line in (text or "").splitlines():
        stripped = line.strip()
        if is_closer_line(stripped):
            found = stripped
    return found


def advance(entry, prior, ledger_round, round_tag):
    """(streak, round) for one entry after this round.

    A verdict that is not `unverifiable` RESETS both fields, and that is load-bearing
    rather than tidy: it is what makes "unverifiable in round 1, verified in round 2"
    start a fresh run at 1 the next time the session goes silent, instead of continuing
    an old count straight to an action.
    """
    if (entry.get("verdict") or "") != "unverifiable":
        return 0, ""
    if (prior.get("unverifiable_round") or "") == ledger_round and ledger_round:
        return (prior.get("unverifiable_streak") or 0) + 1, round_tag
    return 1, round_tag


def decide(sid, entry, pane_for_fn, pane_text_fn, link_fn, resolved_pane=None):
    """One row's action at the threshold. This is the seam the test stubs.

    Returns {"action", "pane", "link", "closer", "pane_line", "why", "text"}. `action` is
    `nudge` when the pane renders a closer line, `observation` when no pane resolves at all
    (nothing to read, nothing the operator could do), and `escalation` when the pane
    RESOLVES but no closer can be read from it -- unreadable, or rendering none. Those two
    are the cases where the manager most needs to know the session could not be read.

    `resolved_pane` lets `plan()` resolve the pane ONCE, before the cap slice, so a
    pane-less row never consumes a cap slot; when it is given, `pane_for_fn` is not called
    again. `""` is a real value (no pane) and `None` means "not resolved yet".
    """
    name = entry.get("name") or "?"
    task_file = (entry.get("task_file") or "").strip()
    probe = entry.get("probe") or ""
    # The row's OWN streak, never the constant: under `>= THRESHOLD` a held-back row acts at
    # 3, 4, … and telling it "unverifiable for 2 consecutive rounds" understates how long it
    # waited -- on the one line a peer reads to decide whether to act.
    streak = entry.get("unverifiable_streak") or THRESHOLD
    pane = resolved_pane if resolved_pane is not None else pane_for_fn(sid)
    if not pane:
        return {
            "action": "observation",
            "pane": "",
            "link": "",
            "closer": "",
            "pane_line": "%s → no pane resolved" % PANE_COMMAND,
            "why": "no pane resolves for the session",
            "text": "",
        }
    text = pane_text_fn(pane)
    if text is None:
        return {
            "action": "escalation",
            "pane": pane,
            "link": link_fn(pane),
            "closer": "",
            "pane_line": "%s %s → unreadable" % (PANE_COMMAND, pane),
            "why": "the pane exists but could not be read",
            "text": escalation_text(
                name, sid, task_file, probe, "pane %s unreadable" % pane, streak
            ),
        }
    closer = last_closer(text)
    if not closer:
        return {
            "action": "escalation",
            "pane": pane,
            "link": link_fn(pane),
            "closer": "",
            "pane_line": "%s %s → read, no closer line" % (PANE_COMMAND, pane),
            "why": "the pane renders no closer line",
            "text": escalation_text(
                name, sid, task_file, probe, "pane %s renders no closer line" % pane, streak
            ),
        }
    return {
        "action": "nudge",
        "pane": pane,
        "link": link_fn(pane),
        "closer": closer,
        "pane_line": "%s %s → read" % (PANE_COMMAND, pane),
        "why": "",
        "text": nudge_text(closer, streak),
    }


def nudge_text(closer, streak=THRESHOLD):
    """The nudge, quoting the pane's own closer line verbatim.

    Read-only context, and it says so in its own words: it authorises nothing, it is not
    a course correction, and it does not clear the closer it quotes. A closer that is
    still awaiting the operator is still awaiting the operator -- the drive leg has no
    answer to give and must not look like one.
    """
    return (
        "Read-only context from the fleet drive leg — not a course correction, not a green "
        "light past any gate, and nothing was authorised on your behalf. Your session has "
        "been unverifiable for %d consecutive rounds, so your pane was read this round. Its "
        "last closer line reads: %s — If that line is still awaiting the operator, it still "
        "is. If it is stale, continue on your own next unchecked subtask under your own "
        "execution rules." % (streak, closer)
    )


def escalation_text(name, sid, task_file, probe, why, streak=THRESHOLD):
    """The escalation card's payload: the session, why, and what the read returned."""
    return (
        "Unverifiable for %d consecutive rounds: %s [%s] — %s. Task: %s. Probe: %s. No "
        "nudge was sent because the session's own state could not be read from its pane, "
        "so a manager needs to look."
        % (
            streak,
            name,
            (sid or "")[:8],
            why,
            task_file or "no task file",
            probe or "no probe recorded",
        )
    )


def plan(entries, ledger, round_tag, pane_for_fn, pane_text_fn, link_fn, max_actions=MAX_ACTIONS):
    """Advance every entry's streak and act on at most `max_actions` rows at the threshold.

    Pure over its inputs and its three injected seams, so the acceptance replay drives it
    through two rounds against a tmp ledger without a WezTerm or a session registry. It
    mutates the entries it is given (they ARE the merge payload) and returns
    `(acted, held)`: the rows acted on, and the rows that reached the threshold but were
    held back by the cap this round. A row whose pane does not resolve is returned in
    `acted` with action `observation` and is NEVER counted against `max_actions` -- the cap
    is spent only on rows that resolve a pane and therefore have something to act on.

    ⚠️ **The cap is applied AFTER every streak is advanced, never before.** A held-back
    row must still have its `unverifiable_streak` written this round, or its count resets
    and it can never reach the threshold again -- the backlog would silently empty itself.
    Ordering is longest streak first so a backlog drains oldest-first; the session id
    tie-break keeps two runs of the same ledger identical.
    """
    prior = {}
    for entry in ledger.get("entries") or []:
        sid = entry.get("session_id")
        if sid:
            prior[sid] = entry
    # Dedupe by session id before anything else, mutating the list so the merge payload
    # this round hands to `drive-ledger.py merge` is clean too. A session can legitimately
    # arrive twice -- it is in step 0's retained set AND in the digest's candidate set --
    # and two entries for one session cost two pane reads and two identical nudge lines.
    # ⚠️ It is worse than a duplicate line: `drive-ledger.py merge` REFUSES a payload
    # carrying a session twice, so the whole round's ledger write is lost, not just the
    # second line. Measured 2026-10-22T13:15Z: two sessions' nudge lines appeared twice.
    unique = {}
    order = []
    for entry in entries:
        key = entry.get("session_id") or "anonymous-%d" % id(entry)
        if key in unique:
            # MERGE the two copies rather than keeping one wholesale. They differ by
            # construction: step 0's retained row carries `reprobe_verdict`/`reprobe_probe`
            # and the digest candidate does not, so dropping the retained copy loses step
            # 0's dedup key and the row re-signals PARKED next round.
            kept = unique[key]
            for field in ("reprobe_verdict", "reprobe_probe", "task_file", "probe"):
                if not kept.get(field) and entry.get(field):
                    kept[field] = entry[field]
            continue
        unique[key] = entry
        order.append(key)
    entries[:] = [unique[key] for key in order]
    ledger_round = ledger.get("round") or ""
    candidates = []
    for entry in entries:
        sid = entry.get("session_id") or ""
        before = prior.get(sid) or {}
        streak, streak_round = advance(entry, before, ledger_round, round_tag)
        entry["unverifiable_streak"] = streak
        entry["unverifiable_round"] = streak_round
        # A verdict that is not `unverifiable` clears BOTH markers with the streak, so a
        # session that recovers and later goes silent again can be acted on a second time.
        unverifiable = (entry.get("verdict") or "") == "unverifiable"
        entry["unverifiable_action"] = (
            (before.get("unverifiable_action") or "") if unverifiable else ""
        )
        entry["unverifiable_observation"] = (
            (before.get("unverifiable_observation") or "") if unverifiable else ""
        )
        # `>=`, not `==`: a row held back by the cap keeps advancing, so an equality test
        # would never match it again. The ACTION marker is what stops a repeat action; the
        # observation marker is deliberately NOT part of this test, because an observation
        # took no action -- a row observed while pane-less that later resolves a pane must
        # still get its one action.
        if streak >= THRESHOLD and not entry["unverifiable_action"]:
            candidates.append((entry, sid))
    # Resolve the pane BEFORE the cap slice. The cap bounds how many rows ACT, and a row
    # with no pane has nothing to act on -- charging it a slot would spend the round's
    # budget on a row nobody can do anything about, which is exactly the 102-of-114 case
    # this rule exists to remove. `pane_for_fn` is the cheap lookup; the expensive text
    # read stays inside `decide()`, so a held-back row still costs no read.
    paneless = []
    resolving = []
    for entry, sid in candidates:
        pane = pane_for_fn(sid)
        if pane:
            resolving.append((entry, sid, pane))
        elif not entry["unverifiable_observation"]:
            # The observation marker stops a REPEAT observation, nothing else: a gone
            # session is named once, not every round.
            paneless.append((entry, sid))

    def longest_first(pair):
        return (-(pair[0].get("unverifiable_streak") or 0), pair[1])

    resolving.sort(key=longest_first)
    paneless.sort(key=longest_first)
    chosen = resolving[: max(0, max_actions)]
    held = [(entry, sid) for entry, sid, _ in resolving[max(0, max_actions) :]]
    acted = []
    for entry, sid in paneless:
        decision = decide(sid, entry, pane_for_fn, pane_text_fn, link_fn, resolved_pane="")
        entry["unverifiable_observation"] = decision["action"]
        acted.append((entry, decision))
    for entry, sid, pane in chosen:
        decision = decide(sid, entry, pane_for_fn, pane_text_fn, link_fn, resolved_pane=pane)
        entry["unverifiable_action"] = decision["action"]
        acted.append((entry, decision))
    return acted, held


def render(acted, held=(), max_actions=MAX_ACTIONS):
    """The `UNVERIFIABLE` block plus the two paste-ready blocks.

    One line per acted row, however long the list. A summary line is exactly the shape a
    build that never read a pane would also produce, which is why the rows are rendered
    here rather than left to prose in `agents/fleet-drive.md` -- the same argument
    `drive-retained.py` records for `RETAINED`.

    `held` rows are those the per-round cap pushed to a later round. They are NAMED, not
    counted away: a bare "N held back" would leave the operator unable to tell which
    sessions are queued, and a silent cap is indistinguishable from a threshold that
    stopped firing. They appear under their own line so the two blocks above stay exactly
    what will be sent this round.
    """
    lines = [
        "UNVERIFIABLE — a session unverifiable %d+ consecutive rounds, what its pane read "
        "returned, and the outcome (observation = no pane resolved, not actioned)" % THRESHOLD
    ]
    for entry, decision in acted:
        lines.append(
            "  %s [%s] · streak %d · pane %s · %s"
            % (
                entry.get("name") or "?",
                (entry.get("session_id") or "")[:8],
                entry.get("unverifiable_streak") or THRESHOLD,
                decision["pane"] or "—",
                decision["action"],
            )
        )
        lines.append("      pane: %s" % decision["pane_line"])
        if decision["action"] == "observation":
            lines.append("      not actioned: no card, no cap slot")
        elif decision["closer"]:
            lines.append("      closer: %s" % decision["closer"])
        else:
            lines.append("      why: %s" % decision["why"])
    if not acted:
        lines.append("  (none)")

    lines.append("UNVERIFIABLE NUDGES — paste each line into NUDGES")
    nudges = [(e, d) for e, d in acted if d["action"] == "nudge"]
    for entry, decision in nudges:
        lines.append("  TO: %s | %s" % (entry.get("name") or "?", decision["text"]))
    if not nudges:
        lines.append("  (none)")

    lines.append(
        "UNVERIFIABLE ESCALATIONS — paste into ESCALATION and post one attention card each"
    )
    escalations = [(e, d) for e, d in acted if d["action"] == "escalation"]
    if escalations:
        lines.append("  unverifiable for %d or more consecutive rounds" % THRESHOLD)
        for entry, decision in escalations:
            lines.append(
                "    %s [%s] · pane %s · %s — %s → %s"
                % (
                    entry.get("name") or "?",
                    (entry.get("session_id") or "")[:8],
                    decision["pane"] or "—",
                    decision["link"] or "no pane — no jump target rendered",
                    decision["pane_line"],
                    decision["why"],
                )
            )
            lines.append("      card: %s" % decision["text"])
    else:
        lines.append("  (none)")

    if held:
        lines.append(
            "UNVERIFIABLE HELD BACK — at the threshold, deferred to a later round by the "
            "per-round cap of %d; their streaks keep advancing" % max_actions
        )
        for entry, sid in held:
            lines.append(
                "  %s [%s] · streak %d"
                % (
                    entry.get("name") or "?",
                    (sid or "")[:8],
                    entry.get("unverifiable_streak") or THRESHOLD,
                )
            )
    return "\n".join(lines)


#: Markers delimiting the block this script mirrors into the round's digest. A marker pair,
#: not a bare append: a re-run must REPLACE the block rather than stack a second copy, and a
#: reader must be able to tell the drive leg's mirror from the sweep reader's own render.
DIGEST_BEGIN = "<!-- drive-unverifiable:begin -->"
DIGEST_END = "<!-- drive-unverifiable:end -->"


def digest_render(block):
    """The marked form of `block` as it is written into the round's digest."""
    return "%s\n%s\n%s" % (DIGEST_BEGIN, block.rstrip("\n"), DIGEST_END)


def strip_mirror(body):
    """`body` with EVERY earlier mirror removed, markers included.

    Split rather than regex: the block carries markdown and `·`, and a pattern built from
    the marker strings would have to escape `<!--` correctly to be readable. The markers are
    constants, so a plain partition cannot drift from them.

    ALL pairs, not the first: a digest that already carries two (a hand-merge, or a writer
    from before this fix) would otherwise keep the stale first pair, and the gate reads the
    first pair -- so every later round would compare a stale digest block against a fresh
    `.drive` and fail permanently. Removing every pair makes the normal path and the
    tampered path converge on one.
    """
    while DIGEST_BEGIN in body:
        head, _, rest = body.partition(DIGEST_BEGIN)
        _, end, tail = rest.partition(DIGEST_END)
        if not end:
            # An unterminated mirror: drop everything from the marker on.
            return head.rstrip("\n") + "\n"
        body = head.rstrip("\n") + "\n" + tail.lstrip("\n")
    return body


def write_digest(path, block):
    """Mirror `block` into the round's digest, replacing any earlier mirror.

    **Why the digest at all.** The round leaves TWO artifacts -- the sweep reader's
    `<round>.digest` and this leg's `<round>.drive` -- and a consumer may open either.
    Before this, only the `.drive` could ever carry the `UNVERIFIABLE` block, so a reader of
    the digest saw no block whether the fleet had rows or the leg had lost them: absence
    rendered as "nothing was unverifiable". Measured 2026-10-29 on round `T1358`:
    `grep -c UNVERIFIABLE` was 0 in both files while the script had produced rows.

    **The digest is still the sweep reader's file.** This is its one later write, appended
    after the sweep finished and delimited by `DIGEST_BEGIN`/`DIGEST_END`, so it is never
    mistaken for a sweep section and a re-run replaces it in place. The digest's own row
    parsers stop at the first non-indented line after their section, so an appended block at
    the end is inert to them.

    Idempotent, and atomic like the sweep reader's own write: a crash mid-write must not
    leave a partial digest that reads as a smaller fleet. Returns True when the file
    changed, False when the mirror was already current.

    **A failed mirror RAISES `OSError` rather than returning quietly.** The block is printed
    to stdout before this is called, so the paste is never lost; the raise is what lets
    `cmd_handle` exit non-zero and the round say `unverifiable: mirror failed` instead of
    reading a lost digest mirror as a quiet round. A missing digest, an unwritable
    directory, a full disk and an immutable file are all the same failure to the reader.
    """
    with open(path, encoding="utf-8") as handle:
        body = handle.read()
    marked = digest_render(block)
    updated = strip_mirror(body).rstrip("\n") + "\n\n" + marked + "\n"
    if updated == body:
        return False
    tmp = path + ".tmp"
    try:
        with open(tmp, "w", encoding="utf-8") as handle:
            handle.write(updated)
        os.replace(tmp, path)
    finally:
        # A failed write must not leave `<digest>.tmp` behind for the next run to read.
        if os.path.exists(tmp):
            try:
                os.unlink(tmp)
            except OSError:
                pass
    return True


def cmd_handle(args):
    ledger, reason = read_ledger(args.ledger_script)
    if reason:
        print("drive-unverifiable: %s" % reason, file=sys.stderr)
        return REFUSED
    try:
        with open(args.entries, encoding="utf-8") as handle:
            payload = json.load(handle)
    except (OSError, ValueError) as exc:
        print("drive-unverifiable: entries unreadable: %s" % exc, file=sys.stderr)
        return REFUSED
    if not isinstance(payload, dict) or not isinstance(payload.get("entries"), list):
        print(
            "drive-unverifiable: entries payload carries no `entries` list -- nothing acted "
            "on",
            file=sys.stderr,
        )
        return REFUSED
    round_tag = payload.get("round") or ""
    acted, held = plan(
        payload["entries"],
        ledger,
        round_tag,
        resolve_pane,
        pane_text,
        render_link,
        max_actions=args.max_actions,
    )
    if args.json_out:
        with open(args.json_out, "w", encoding="utf-8") as handle:
            json.dump(payload, handle, indent=2, sort_keys=True)
            handle.write("\n")
    block = render(acted, held, args.max_actions)
    # Print BEFORE the mirror: a failed digest write must never take the block the agent
    # pastes out of stdout with it. The write's failure is then reported by its own exit.
    print(block)
    if args.digest:
        # The digest gets the same block the `.drive` payload carries, so a reader of either
        # artifact can tell "nothing was unverifiable" from "the block never arrived".
        try:
            write_digest(args.digest, block)
        except OSError as exc:
            print("drive-unverifiable: digest not mirrored: %s" % exc, file=sys.stderr)
            return MIRROR_FAILED
    return 0


def main(argv=None):
    parser = argparse.ArgumentParser(prog="drive-unverifiable.py")
    sub = parser.add_subparsers(dest="command")
    handle = sub.add_parser(
        "handle",
        help="advance every entry's consecutive-unverifiable streak and act at the "
        "threshold",
    )
    handle.add_argument(
        "--entries",
        required=True,
        help="this round's merge payload, the same JSON handed to drive-ledger.py merge",
    )
    handle.add_argument(
        "--json-out",
        default=None,
        help="also write the entries back here, with the streak fields this round set",
    )
    handle.add_argument(
        "--ledger-script", default=None, help="path to a Python stub for tests (default: claude-wrapper drive-ledger)"
    )
    handle.add_argument(
        "--digest",
        default=None,
        help="also mirror the rendered block into this round's .digest, so both of the "
        "round's artifacts carry it; idempotent, marker-delimited",
    )
    handle.add_argument(
        "--max-actions",
        type=int,
        default=MAX_ACTIONS,
        help="rows acted on in one round (default %d); the rest are held back and keep "
        "their streak" % MAX_ACTIONS,
    )
    args = parser.parse_args(argv)
    if args.command == "handle":
        return cmd_handle(args)
    parser.print_help(sys.stderr)
    return REFUSED


if __name__ == "__main__":
    sys.exit(main())
