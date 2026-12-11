#!/usr/bin/env python3
"""Answer an item on the attention stack and name the session it routes back to.

The store records the answer; this script never delivers it. Delivery is a
cross-session SendMessage, which only a Claude session can send, so the command
wrapping this script does it from the TARGET line printed here.

  next              list open items, oldest first, each with its delivery target
  answer ITEM_ID    POST /api/1.0/attention/{ITEM_ID}/answer, then print the target
  dismiss ITEM_ID   POST /api/1.0/attention/{ITEM_ID}/close — retire a card
                    without answering it. `closed` is terminal, so a second
                    dismiss exits non-zero; nothing is delivered, and no
                    answer is stored (unlike the board's `skip`, which records
                    a decline the operator never gave)

Order matters in `answer`: the store's open -> answered compare-and-set runs
first, and a caller that loses it (409) must NOT route its answer -- another arm
already did. Only the winner prints a TARGET.

⚠️ **A Stop-hook MIRROR card is the one exception, and it has NO compare-and-set.**
Such a card lives in the event log and never in the store (`who-needs-me.py`'s
`board_missing_gates()`), so there is nothing to POST: the branch resolves the
card through the folded log, prints a TARGET, and the caller delivers. Because
no CAS exists there, two arms answering one mirror id will BOTH deliver — the
operator should answer a mirror card once. A mirror whose card has closed, or
whose kind is `permission`, is refused rather than routed: a relay cannot release
another session's parked gate.

The answer carries two identities: `answered_by` names the arm, and `resolved_by`
names the session that ran it. The session id is read from the environment, so a
resolution is attributable without the caller passing a flag -- and the invoking
command stays untouched. An arm with no `CLAUDE_CODE_SESSION_ID` (a spawned child
is stripped of it) sends no `resolved_by` at all and says so on its own line: an
empty string would read as a *set* value in the store's split, which is the false
positive this field exists to close.

Target resolution: the item's `producer_id` is a session id; the session
registry (`~/.claude/sessions/<pid>.json`) maps it to the session `name`, which
is the address `SendMessage` takes. One line, three shapes:

  TARGET: <name>                     deliver to this name
  UNDELIVERABLE: session exited      no registry entry -- the asker is gone
  UNDELIVERABLE: name ambiguous ...  >1 session shares the name; a bare name
                                     would reach the wrong one, so refuse

Two classes route an answer, and they route it differently:

  message     the answer is text for a session. The wrapping command delivers
              it by SendMessage, to the name on the TARGET line printed here.
  permission  the answer is a verdict, given with --decision allow|deny. The
              spawning supervisor server delivers it by polling the store, so
              this script never prints a TARGET: there is no session to send
              to, and printing one would invite a relay. It waits (bounded,
              ATTENTION_DELIVERY_WAIT, default 35 s) for the store's delivery
              report and prints one of:
                ANSWERED + DELIVERY: delivered by <carrier>      exit 0
                RECORDED + NOT_DELIVERED: failed|held by <c>     exit 3
                RECORDED + UNCONFIRMED: <why>                    exit 3
              Exit 3 means the verdict is stored but the asker is still parked.

`ack` items are listed but refused -- they ask nothing, so there is nothing to
route.

A `permission` answer without an explicit --decision is REFUSED, never
defaulted. Neither default is safe: an implicit allow would release a gate
nobody approved, and an implicit deny would refuse one nobody refused. That
refusal is the whole guard -- it is what keeps this arm from becoming a path
that settles an irreversible prompt without an operator-supplied decision.

A `message` answer may carry its CONTENT (`--answer-text TEXT`), and then it routes
like a permission one: the store holds what was said, the attention-controller's
carriers deliver it (pane, or a resumed headless turn), so no TARGET is printed and
the same bounded delivery wait reports whether it landed. The `--answerer` is posted
as `answer.answerer`, and every carrier delivers a `manager` answer in the manager's
voice. ⚠️ It is REFUSED while `gate-answer-check.py`'s `PICK_ANSWERING_ENABLED` is false,
and the gate answerer's arm may answer only as `manager` (see `answer_text_refusal`).
`--answerer` has no default and must be stated.

A `message` answer may also carry a `--decision`: `allow` / `deny` is stored as the
item's verdict, and any other value is matched against the card's own `options` and
stored as `answer: {kind: "option", value: <label>}`. A value that is neither is
REFUSED before the write -- and so is a bare settle by any arm but the operator's own,
because a bare settle stores nothing and an empty answer cannot be told from a lost one.

Every answer derives its PARTY from `--by` (`answerer_for_arm`), so a manager's answer
can never be written with the operator's marker. Every successful answer prints a
`FINAL:` line: the store's compare-and-set refuses a second verdict
(ALREADY_ANSWERED), so a wrong or empty answer consumes the card.

Run: python3 attention-answer.py next | answer ITEM_ID [--by ARM] [--decision allow|deny]
                                  [--answer-text TEXT] [--answerer operator|manager]
     python3 attention-answer.py attempt ITEM_ID --outcome delivered|failed [--by ARM]
     python3 attention-answer.py dismiss ITEM_ID [--by ARM]
"""

import argparse
import datetime
import glob
import http.client
import json
import math
import os
import re
import sys
import time
import urllib.error
import urllib.request

STORE = os.environ.get("ATTENTION_STORE_URL", "http://localhost:18080").rstrip("/")
# Local store; a hung one must cost a clear failure, never a stalled session.
STORE_TIMEOUT = float(os.environ.get("ATTENTION_STORE_TIMEOUT", "3"))

# Where the worker's own attention hook looks for the record of WHO answered it.
#
# ⚠️ This is the WRITER half of a two-repo change: `~/.claude/hooks/attention-log.py` reads
# `<session>.answer.json` from this directory and stamps `answerer_session` / `answerer_kind`
# onto the close line. Written alone it is a file nobody reads; the hook alone is a reader
# whose file never exists. They ship as a pair.
#
# The resolution mirrors the hook exactly (`ATTENTION_STATE_DIR`, then the default) — a
# writer pointed at a different directory than the reader is a silent no-op on both sides.
ATTENTION_STATE_DIR = os.environ.get("ATTENTION_STATE_DIR") or os.path.expanduser(
    "~/.claude/state/attention")

# The kinds the hook accepts. Anything else is ignored there, so an unknown value here would
# be a write that can never be read.
ANSWERER_KINDS = ("manager", "operator", "other")

# A Claude session id, which is the only thing the hook keys a marker on. Validated before the
# value reaches a filesystem path — see `write_answer_marker`.
_UUID = re.compile(r"^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")

# The arms that speak for the operator, mirroring `attention-placement.py`'s `answer_tier`.
# An operator-tier card may be answered ONLY by one of these: a lower tier settling a prompt
# the classifier rates `operator` is the SC3 breach, whichever arm carries it — the board, the
# operator's own `--by operator`, or `/supervisor:attention-next`. Every other arm (a manager,
# the supervisor, a watcher, a hand-built name) is a lower tier and is refused on such a card.
OPERATOR_ARM_EXACT = ("operator",)
OPERATOR_ARM_SUBSTR = ("attention-board",)
OPERATOR_ARM_PREFIX = ("supervisor:attention-next",)

# Operator-reserved ask forms and actions. A MESSAGE-class card carrying one is a hand-over to
# the operator, so a lower arm may not settle it — the same principle `permission_tier_refusal`
# enforces on the permission branch, applied to the pick branch, which had no check at all.
#
# ⚠️ Deliberately NOT `tier_for_payload`. That classifier fails closed to `operator` for ANY
# payload naming no tool, which is right for a permission prompt and wrong here: applied to
# picks it would refuse every manager answer to every pick, because a pick payload names no
# tool by construction. This list is the narrow complement — the forms that hand work to the
# operator (`you run:` / `approve:` / `review:`) and the actions the operator's standing rules
# reserve (merge, deploy/apply, release, secrets, prod), which the goal's own SC2 excludes from
# the manager-answerable class. A pick carrying none of them stays the manager's to answer.
OPERATOR_RESERVED_FORMS = ("you run:", "approve:", "review:")
OPERATOR_RESERVED_ACTIONS = ("merge", "deploy", "apply", "release", "secret", "secrets",
                             "credential", "credentials", "prod", "production")


def write_answer_marker(producer_id, answerer_session, answerer_kind):
    """Record who answered `producer_id`'s item, for its own hook to stamp on close.

    Best-effort by design and never raises: this is a measurement side-channel, and failing
    to record WHO answered must never stop the answer being delivered. The caller has already
    written the answer to the store; trading a missing attribution for a failed command would
    be the wrong way round.

    Returns True when the marker landed. A false return is not an error — the answer stands.
    """
    if answerer_kind not in ANSWERER_KINDS:
        return False
    # ⚠️ Validated as a UUID, not merely non-empty. `producer_id` is external store data —
    # the store is an unauthenticated localhost endpoint — and it is interpolated into a
    # filesystem path. An absolute value makes `os.path.join` discard ATTENTION_STATE_DIR
    # outright, and `..` segments walk out of it; both would write a marker outside the
    # directory the hook reads, or over a file that has nothing to do with attention.
    if not isinstance(producer_id, str) or not _UUID.match(producer_id):
        return False
    path = os.path.join(ATTENTION_STATE_DIR, f"{producer_id}.answer.json")
    # pid-suffixed temp + replace, the same reason `<sid>.posted.json` does it: a fixed `.tmp`
    # lets two concurrent writers interleave, and a crash between write and replace orphans it.
    tmp = f"{path}.{os.getpid()}.tmp"
    try:
        os.makedirs(ATTENTION_STATE_DIR, exist_ok=True)
        with open(tmp, "w", encoding="utf-8") as f:
            json.dump({
                "answerer_session": answerer_session or "",
                "answerer_kind": answerer_kind,
                # EPOCH SECONDS, not milliseconds: the hook parses with `float()` and
                # compares against `time.time()`. Milliseconds read as ~50 000 years ahead,
                # which the hook rejects as future-dated — silently.
                "ts": time.time(),
            }, f)
        os.replace(tmp, path)
        return True
    except Exception:
        try:
            os.remove(tmp)
        except OSError:
            pass
        return False


# How long a permission answer waits for the store's delivery report before it
# calls the delivery unconfirmed. ⚠️ It must outlast the poller's IDLE interval,
# not its busy one: `server/attention-poll.mjs` reads every `intervalMs = 2000`
# while an item is open but every `idleIntervalMs = 30000` when nothing is, so an
# answer can be picked up up to 30 s after it lands. A shorter bound would report
# a slow-but-working delivery as unconfirmed.
DEFAULT_DELIVERY_WAIT_SECONDS = 35.0
DELIVERY_POLL_SECONDS = 1.0


# A ceiling on the override. An unbounded wait is the pre-fix bug on a slower
# clock: the caller still cannot tell a delivered answer from an undelivered one,
# it just stops returning. Ten minutes outlasts every poller cadence with margin
# and still guarantees the command comes back.
MAX_DELIVERY_WAIT_SECONDS = 600.0


def delivery_wait_seconds(environ=None):
    """The bounded wait, from `ATTENTION_DELIVERY_WAIT` or the default.

    ⚠️ A bare `float()` is not enough. `float("nan")` and `float("inf")` both
    parse, and `wait_for_delivery` bounds itself with `_clock() >= deadline` —
    a `nan` deadline makes that comparison permanently False, so the loop never
    exits and the command hangs instead of reporting. Non-finite, non-positive
    and oversized values all fall back to a bound rather than becoming one.
    """
    raw = (os.environ if environ is None else environ).get("ATTENTION_DELIVERY_WAIT", "")
    try:
        value = float(raw) if raw else DEFAULT_DELIVERY_WAIT_SECONDS
    except ValueError:
        return DEFAULT_DELIVERY_WAIT_SECONDS
    if not math.isfinite(value) or value <= 0:
        return DEFAULT_DELIVERY_WAIT_SECONDS
    return min(value, MAX_DELIVERY_WAIT_SECONDS)


DELIVERY_WAIT_SECONDS = delivery_wait_seconds()
# A delivery report status that settles the question. `never_attempted` and
# `pre_trail_unknown` do not: they mean no carrier has written yet.
DELIVERY_TERMINAL = ("delivered", "failed", "held")
# Exit code for "the verdict is in the store but was not observed delivered" --
# distinct from 1 (store write failed) and 2 (refused before write), because the
# caller's next move differs: the worker is still parked, and nothing here can
# release it.
EXIT_NOT_DELIVERED = 3
# Indirection so tests can drive the bounded wait without sleeping.
_sleep = time.sleep
_clock = time.monotonic
SESSIONS_DIR = os.environ.get("CLAUDE_SESSIONS_DIR") or os.path.expanduser("~/.claude/sessions")
DEFAULT_ARM = "supervisor:attention-next"
PAYLOAD_WIDTH = 160
# The only verdicts a permission-class item can be answered with. Kept here as
# the arm's own guard rather than only as documentation: the store rejects an
# unknown value too, but a local refusal costs no round trip and names the fix.
DECISIONS = ("allow", "deny")


def load_registry(sessions_dir=None):
    """Return every readable registry entry. An unreadable file is skipped, not fatal."""
    entries = []
    for path in glob.glob(os.path.join(sessions_dir or SESSIONS_DIR, "*.json")):
        try:
            with open(path, encoding="utf-8") as fh:
                entries.append(json.load(fh))
        except (OSError, ValueError):
            continue
    return entries


def resolve_target(producer_id, registry):
    """Return (name, None) when deliverable, else (None, reason)."""
    matches = [e for e in registry if e.get("sessionId") == producer_id]
    if not matches:
        return None, "session exited"
    name = matches[0].get("name") or ""
    if not name:
        return None, "session has no name"
    sharing = [e for e in registry if e.get("name") == name]
    if len(sharing) > 1:
        return None, f"name ambiguous ({len(sharing)} sessions named {name!r})"
    return name, None


def target_line(producer_id, registry):
    name, reason = resolve_target(producer_id, registry)
    return f"TARGET: {name}" if name else f"UNDELIVERABLE: {reason}"


def fetch_open():
    with urllib.request.urlopen(f"{STORE}/api/1.0/attention", timeout=STORE_TIMEOUT) as resp:
        items = json.load(resp)
    items = [i for i in items if i.get("state") == "open"]
    return sorted(items, key=lambda i: i.get("created_at", ""))


def fetch_item(item_id):
    with urllib.request.urlopen(f"{STORE}/api/1.0/attention/{item_id}", timeout=STORE_TIMEOUT) as resp:
        return json.load(resp)


def mirror_gate(item_id, state_dir=None):
    """`(session_id, kind)` for an EVENT-LOG-only card that is still OPEN, else None.

    ⚠️ **A Stop-hook mirror card is not in the store.** The hook mints a card for a
    closer and writes it to the event log; the store never carries it. So `fetch_item()`
    404s on a mirror's id, and before this fallback that 404 escaped `cmd_answer` before
    any `TARGET:` line was printed — the operator's approve reached nobody and the
    session kept waiting (measured 2026-11-11: `urllib.error.HTTPError: HTTP Error 404`,
    fixture `MirrorCardLookup`).

    ⚠️ **This is a SUPERSET of what `board_missing_gates()` offers, deliberately.** That
    function applies further gates (`STORE_OK`, `is_superseded`, and `is_open_gate()`'s
    `is_parked_verb` / `is_reapable` / `names_peer_gate` / `is_rendered_panel`), and those
    exclude exactly the record this branch exists for: a `Stop`-sourced closer panel is
    `event: "Stop"`, `kind: "question"`, and a **rendered panel** — which `is_open_gate()`
    filters out as a card that raises no ask. A mirror card IS that panel, so narrowing
    this to `board_missing_gates()`' class would make the branch answer nothing at all.
    The gates that DO matter here are enforced: the card must be open (the fold) and its
    kind must be `question` (a `permission` card is refused as laundering).

    ⚠️ **The log is FOLDED, not scanned for a first match.** A record is a live card only
    when an `open` line names it (`type: "open"`) and no `close` line does anywhere
    (`closed_by`, which the close line carries instead of a `type`). The test is
    order-independent — any close wins, in any file. ⚠️ **That matches
    `who-needs-me.load_events()`, and it inherits its limitation:** `item_id` is
    `sha256(sid:kind:detail)`, so a byte-identical ask re-parked AFTER its card closed
    appends a second `open` for the same id, and any-close-wins then refuses a live card.
    The two surfaces agree, so this is consistent rather than novel — but it is a real
    edge, not a soundness guarantee. A first-match scan would be worse: it would route an
    answer for a card that closed, and the store path has a compare-and-set for exactly
    that, while the mirror path has none.

    `kind` is returned because the caller MUST NOT treat a `permission` card as a
    message: a session cannot release another session's parked gate, and relaying a
    verdict to it is permission laundering.
    """
    base = state_dir or ATTENTION_STATE_DIR
    opened = None
    closed = False
    for path in glob.glob(os.path.join(base, "*.events.jsonl")):
        try:
            with open(path, encoding="utf-8") as f:
                for line in f:
                    line = line.strip()
                    if not line:
                        continue
                    try:
                        rec = json.loads(line)
                    except ValueError:
                        continue  # a torn final line is expected, not fatal
                    if not isinstance(rec, dict) or rec.get("item_id") != item_id:
                        continue
                    if rec.get("closed_by") is not None:
                        closed = True
                    elif rec.get("type") == "open":
                        opened = rec
        except OSError:
            continue
    if opened is None or closed:
        return None
    return (opened.get("session_id") or "", opened.get("kind") or "")


def fetch_delivery(item_id, timeout=None):
    """Return the store's delivery report for `item_id` (`GET …/attempt`)."""
    with urllib.request.urlopen(
        f"{STORE}/api/1.0/attention/{item_id}/attempt",
        timeout=STORE_TIMEOUT if timeout is None else timeout,
    ) as resp:
        return json.load(resp)


def _parse_timestamp(value):
    """An RFC3339 timestamp as an aware datetime, or None when absent/unparseable.

    ⚠️ A naive value is read as UTC so the comparison against a store-stamped
    value never raises on a tz-aware/naive mismatch. The store stamps both
    `answered_at` and `attempted_at`, so in practice both carry an offset.
    """
    if not isinstance(value, str) or not value:
        return None
    text = value[:-1] + "+00:00" if value.endswith("Z") else value
    try:
        parsed = datetime.datetime.fromisoformat(text)
    except ValueError:
        return None
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=datetime.timezone.utc)
    return parsed


def _written_before_answer(report, since):
    """True when the report predates the answer, so it describes the PRE-answer
    state (the settle arm's `held`) rather than this answer's delivery.

    ⚠️ This is the whole fix for the `held by tier-manager` false negative: the
    attention-controller's settle arm writes a `held` attempt while a
    manager-tier gate is OPEN, and a report read straight after the answer would
    otherwise be taken as the answer's outcome. Only a report written at or after
    `answered_at` may decide; an absent `since` or `attempted_at` falls back to
    the old behaviour (accept any terminal report).
    """
    answered = _parse_timestamp(since)
    if answered is None:
        return False
    attempted = _parse_timestamp(report.get("attempted_at"))
    if attempted is None:
        return False
    return attempted < answered


def wait_for_delivery(item_id, since=None):
    """Poll the delivery report until it settles or the bound runs out.

    Returns (status, carrier, reason). `status` is a terminal report status
    when one was observed; otherwise it is the last non-terminal status read, or
    None when no well-formed report was ever read -- and `reason` says why.

    ⚠️ `since` is the answer's `answered_at`. A terminal report written BEFORE it
    is skipped, never returned: the settle arm's pre-answer `held` (carrier
    `tier-manager`) would otherwise be reported as this answer's outcome —
    `NOT_DELIVERED: held by tier-manager` — before any carrier had a chance to
    deliver. With `since` set, only a report at or after the answer decides; a
    window of only pre-answer reports returns None, so the caller prints
    UNCONFIRMED rather than a false NOT_DELIVERED.

    ⚠️ An unreadable report is never read as delivered, nor as failed: like
    `restart-precheck.py`, only a report carrying `status` decides anything.

    ⚠️ Every read is clamped to the budget that is left, so the bound this
    returns within is the one the caller is told about. A read allowed its full
    `STORE_TIMEOUT` could push the real elapsed time past `DELIVERY_WAIT_SECONDS`
    while the UNCONFIRMED line still printed the nominal figure.
    """
    deadline = _clock() + DELIVERY_WAIT_SECONDS
    status, carrier, reason = None, "", "no report read"
    while True:
        remaining = deadline - _clock()
        if remaining <= 0:
            return status, carrier, reason
        try:
            report = fetch_delivery(item_id, timeout=min(STORE_TIMEOUT, remaining))
        except (urllib.error.URLError, OSError, ValueError, http.client.HTTPException) as err:
            status, reason = None, f"delivery report unreadable ({err})"
        else:
            if isinstance(report, dict) and "status" in report:
                if _written_before_answer(report, since):
                    # Pre-answer state (the settle arm's `held`): not this
                    # answer's delivery. Leave the last real status untouched.
                    reason = "only a pre-answer report so far"
                else:
                    status, carrier, reason = report.get("status"), report.get("carrier") or "", ""
                    if status in DELIVERY_TERMINAL:
                        return status, carrier, reason
            else:
                status, reason = None, "delivery report unreadable (no status field)"
        remaining = deadline - _clock()
        if remaining <= 0:
            return status, carrier, reason
        _sleep(min(DELIVERY_POLL_SECONDS, remaining))


def resolved_session_id(environ=None):
    """The session id of whoever is running this arm, or "".

    Claude Code exports CLAUDE_CODE_SESSION_ID into any Bash a session runs, so
    the arm's own session is resolvable here without the caller passing a flag.
    A spawned child is deliberately stripped of it, so "" is a real case rather
    than a bug, and it is reported rather than papered over: the store's split
    counts a *set* `resolved_by` as a manager resolution, so a blank string would
    read as one and reintroduce the false positive this field exists to close.
    """
    return (os.environ if environ is None else environ).get("CLAUDE_CODE_SESSION_ID", "")


def _answer_headers():
    """The headers an answer carries.

    A spawned child has no `CLAUDE_CODE_SESSION_ID` — Claude Code strips it — so
    it has no `resolved_by` to send and its answer was unverifiable. The wrapper
    mints a token for each child at spawn and injects the pair below; presenting
    it lets the controller prove the CHILD's identity rather than collapsing the
    answer into the session that spawned it.

    Both halves are required: a token alone says nothing about which child holds
    it, so a partial pair is dropped rather than sent.
    """
    headers = {"Content-Type": "application/json"}
    child_token = os.environ.get("ATTENTION_CHILD_TOKEN", "")
    child_session = os.environ.get("ATTENTION_CHILD_SESSION_ID", "")
    if child_token and child_session:
        headers["X-Child-Token"] = child_token
        headers["X-Child-Session"] = child_session
    return headers


def post_answer(item_id, answered_by, resolved_by="", decision="", answer=None,
                invocation_id=""):
    body = {"answered_by": answered_by}
    # Omitted rather than sent empty: downstream, "" is a set value, not an absent one.
    #
    # ⚠️ `invocation_id` and `resolved_by` are MUTUALLY EXCLUSIVE here, and the
    # invocation wins. The store derives `resolved_by = "invocation:" + id` from
    # the id, and that is the only value a waiting hook releases on. A caller
    # that posts its own session beside it names a different invocation and is
    # refused 400 by `answerResolver`; one that posts its session ALONE is
    # refused 409 by the claim guard. Measured 2026-12-06: 102 of 110 woken
    # tier-manager gates took the second path, and every one closed unanswered —
    # a closed permission gate reads as a DENY to the pane-less worker.
    if invocation_id:
        body["invocation_id"] = invocation_id
    elif resolved_by:
        body["resolved_by"] = resolved_by
    # The same rule as resolved_by, and it matters more here: the schema adds no
    # write-time rejection for an omitted decision, so sending "" would store a
    # *present* field holding no verdict instead of an absent one.
    if decision:
        body["decision"] = decision
    # The answer CONTENT of a message item (`{kind, value}`), omitted when absent — an
    # answer with no content is what every relay-style answer before it stored.
    if answer:
        body["answer"] = answer
    req = urllib.request.Request(
        f"{STORE}/api/1.0/attention/{item_id}/answer",
        data=json.dumps(body).encode(),
        headers=_answer_headers(),
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=STORE_TIMEOUT) as resp:
        return json.load(resp)


def post_close(item_id, answered_by):
    """Close an item — the dismiss verb's one store call.

    `closed` is terminal: a dismissed card cannot be reopened (reopening is a
    new item with a new id), and the store rejects `closed -> closed` as an
    illegal transition, so a second dismiss exits non-zero rather than reading
    as a silent no-op.
    """
    body = {"answered_by": answered_by}
    req = urllib.request.Request(
        f"{STORE}/api/1.0/attention/{item_id}/close",
        data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=STORE_TIMEOUT) as resp:
        return json.load(resp)


def cmd_dismiss(item_id, answered_by, out=sys.stdout):
    """Retire a card without answering it.

    The board's `skip` was the only way to clear a card that asks nothing, and
    it recorded a DECLINE — a negative the operator never gave. A dismiss names
    what it is: the item leaves the queue, no answer is stored, and the record
    says which arm closed it.
    """
    post_close(item_id, answered_by)
    print(f"DISMISSED: {item_id}", file=out)
    return 0


# The answer endpoint returns HTTP 409 for more than one failure, and the status
# alone cannot tell them apart -- only the `error.code` in the body can. Each is
# a different fact about the gate, so each gets its own line: ITEM_CLOSED means
# the card left the queue before the answer arrived and no arm can answer it now
# -- ⚠️ **and it does not say why, because the record does not.** A cleared card,
# a withdrawn one and one whose producer exited leave the same `closed` row with
# no actor, so naming any of them would be a claim the store cannot support; the
# line says so instead. ALREADY_ANSWERED means another arm's verdict landed
# first. Neither is a retry. MANAGER_TIER_ANSWER_GRACE is the odd one out: the
# card is OPEN and answerable, the store simply holds it for a manager for a
# bounded 120 s window, so the arm is told to wait and retry -- not to give up.
STORE_CODE_ITEM_CLOSED = "ITEM_CLOSED"
STORE_CODE_ALREADY_ANSWERED = "ALREADY_ANSWERED"
STORE_CODE_MANAGER_TIER_ANSWER_GRACE = "MANAGER_TIER_ANSWER_GRACE"


CLAIM_MISMATCH_REASON = "answer resolver does not match the live claim"

# How long to wait for the hook's claim to land after a claim-mismatch refusal,
# and how often to re-read while waiting.
#
# ⚠️ ONE re-read is not enough, and the measurement is why. The claim is written
# by `permission-answer-hook` AFTER another component has already pushed the card
# (`attention-controller` `cmd/permission-answer-hook/main.go` claims only once
# `resolveItem` has found an item someone else pushed, and `pkg/claim.go` states
# the ordering outright: "the hook claims AFTER the card's push has already woken
# the stream"). `can_release` is therefore false for a short window that a fast
# arm can answer inside, and a single re-read only samples that window instead of
# waiting it out.
#
# Measured 2026-12-09: with the single-re-read retry shipped in v0.422.0, two
# sessions already on that release were still refused 69 times between them
# (`6647bade…` pid 75485, `2884b296…` pid 42474), every one `answer_mechanism:
# permission` and every one naming the caller's session rather than an
# invocation -- i.e. both reads still fell inside the window. Waiting a bounded
# few seconds turns that race into a delay instead of a refusal.
CLAIM_WAIT_SECONDS = 6.0
CLAIM_POLL_SECONDS = 0.5


def _await_claim(item_id, deadline=CLAIM_WAIT_SECONDS, interval=CLAIM_POLL_SECONDS):
    """The item once the hook's claim has landed, or None when the budget expires.

    Bounded on purpose: a hook that never claims must still be reported rather
    than waited on forever, so the caller fails exactly as it did before once the
    deadline passes. Returns the fresh item only when it carries the claim.
    """
    waited = 0.0
    while True:
        try:
            fresh = fetch_item(item_id)
        except Exception:
            fresh = None
        if fresh and fresh.get("can_release"):
            return fresh
        if waited >= deadline:
            return None
        _sleep(interval)
        waited += interval


def _claim_mismatch(err):
    """True when this 409 is the store's claim-mismatch refusal.

    ⚠️ Keyed on the REASON, not the code. `VALIDATION_ERROR` is the code for every
    validation failure, so a retry bound to it would re-post an answer that no
    re-read can fix -- a closed card, a malformed decision. The reason is the only
    field that names THIS failure.

    The parsed body is cached on the error so `store_error_code` can still name the
    refusal: `json.load` consumes the stream, and a second read would report the
    generic line for a code the store did send.
    """
    try:
        body = json.load(err)
    except (ValueError, OSError, AttributeError, http.client.HTTPException):
        return False
    err._body_cache = body
    # ⚠️ Every step is shape-guarded, not just the parse. A body of `["not","an",
    # "object"]`, `"a string"`, `42` or `null` is valid JSON and then raises
    # AttributeError on `.get` -- out of the permission answer path, where the
    # caller expects a verdict. The sibling message-path test
    # `test_non_object_body_falls_back_to_the_generic_line` pins exactly this
    # invariant, and nothing guarantees the store's `{"error": ...}` shape: a
    # proxy, a future store, or a mid-body reset can all produce otherwise.
    if not isinstance(body, dict):
        return False
    error = body.get("error")
    if not isinstance(error, dict):
        return False
    details = error.get("details")
    if not isinstance(details, dict):
        return False
    return details.get("reason") == CLAIM_MISMATCH_REASON


def store_error_code(err):
    """The store's `error.code` from a failed response, or "" when unreadable.

    Returns "" rather than a guess. A body this arm cannot read is not evidence
    of either failure, and naming one would report a cleared card as a lost race
    or the reverse -- exactly the conflation reading the body exists to end. A
    pre-code store, a body a proxy stripped, and a body carrying a code this arm
    does not know all land here.

    ⚠️ `http.client.IncompleteRead` is in the tuple because it is neither a
    ValueError nor an OSError -- a 409 whose body is truncated against its
    Content-Length is what a proxy or a mid-body reset produces, and it would
    otherwise escape as a traceback where the caller expects a label. Before this
    read existed the arm never touched the 409 body and could not fail here.
    """
    cached = getattr(err, "_body_cache", None)
    if isinstance(cached, dict):
        # ⚠️ The cached branch needs the SAME shape guard as the fresh one below,
        # and it is the easier one to get wrong: `isinstance(cached, dict)` is
        # true for `{"error": "boom"}`, and `.get("code")` on the string that
        # `cached.get("error")` returns raises AttributeError -- outside the try
        # below, so it escapes `cmd_answer_permission` where the caller expects a
        # label. The fresh branch only survives that shape because AttributeError
        # is in its except tuple.
        error = cached.get("error")
        if not isinstance(error, dict):
            return ""
        return error.get("code", "")
    try:
        return json.load(err).get("error", {}).get("code", "")
    except (ValueError, OSError, AttributeError, http.client.HTTPException):
        return ""


def answer_conflict_line(item_id, err, verb, answered_by=""):
    """The line for a 409 on an answer, named by the store's own code.

    `verb` is the act this branch must not take next -- "send" for a message
    item, "deliver" for a permission one -- so each branch keeps its own word for
    what it is refusing. `answered_by` is the arm that attempted the answer, named
    in the grace branch so the refusal reads as *this* arm's, not a generic one.
    An unreadable or unknown code falls back to the generic line rather than to
    either named one: a code this arm cannot read is not evidence of which
    failure happened.

    ⚠️ **`ITEM_CLOSED` does NOT name a cause, and that is deliberate.** It used
    to read "the card was cleared, or its producer exited" -- two causes offered
    as if the record settled which. It cannot. A `permission` gate that leaves
    the queue with no verdict carries no `answered_by` (the store refuses an
    arm-caused close of an open gate, so there is no actor to read) and that
    same no-actor close is produced by a producer exit, by a compact-crossing
    clear and by a forwarded `SessionEnd` -- so the record establishes that the
    gate was never answered, and establishes nothing about why. Saying so is the
    honest line; picking one cause would invent a fact.

    ⚠️ **`MANAGER_TIER_ANSWER_GRACE` is not a terminal refusal and must not read
    as one.** The card is open and answerable; the store merely holds it for a
    manager for a bounded 120 s window after it was asked. Reporting it through
    the generic `LOST:` line told the operator the card might already be answered
    or gone -- a false dead end for a refusal that one retry seconds later clears.
    The line names the code, the arm and the window so the fix (wait, retry, or
    leave it to the manager) is visible.

    ⚠️ The `LOST:` fallback must not merge its two causes either. It fires on a
    code this arm could not read at all, which is strictly LESS evidence than
    `ITEM_CLOSED` carries -- so a line asserting "already answered or no longer
    open" claims two specific causes from zero information.
    """
    code = store_error_code(err)
    if code == STORE_CODE_ITEM_CLOSED:
        return (
            f"ITEM_CLOSED: {item_id} left the queue before this answer arrived and no "
            f"verdict was recorded; the store does not record why -- the dead-session "
            f"sweep, the compact-crossing clear, a forwarded SessionEnd and the "
            f"compact-approval clear all leave the same closed row with no actor, and "
            f"one of them is not a producer exit at all, so no arm can establish the "
            f"cause and none can answer it now; do not {verb}"
        )
    if code == STORE_CODE_ALREADY_ANSWERED:
        return (
            f"ALREADY_ANSWERED: {item_id} already has a verdict from another arm; "
            f"do not {verb}"
        )
    if code == STORE_CODE_MANAGER_TIER_ANSWER_GRACE:
        arm = answered_by or "this arm"
        return (
            f"MANAGER_TIER_ANSWER_GRACE: {item_id} is held for a manager and {arm} may "
            f"not answer it yet -- this is a time-bounded refusal, not a terminal one: "
            f"retry after the 120 s grace window, or leave the card to the manager; "
            f"do not {verb}"
        )
    return (
        f"LOST: {item_id} was not answered by this arm -- the store refused it with a code "
        f"this arm cannot read, so it cannot say whether the card already had a verdict or "
        f"had left the queue; do not {verb}"
    )


def cmd_next(registry, out=sys.stdout):
    items = fetch_open()
    if not items:
        print("No open items.", file=out)
        return 0
    for n, item in enumerate(items, 1):
        payload = " ".join(str(item.get("payload", "")).split())[:PAYLOAD_WIDTH]
        mech = item.get("answer_mechanism", "?")
        if mech == "message":
            route = target_line(item.get("producer_id", ""), registry)
        elif mech == "permission":
            # No session to name: the spawning server polls the store for the
            # verdict, so what the operator needs is the way in, not a recipient.
            route = "answerable here with --decision allow|deny (delivered by supervisor poll)"
        else:
            route = f"not answerable here ({mech})"
        print(f"{n}. [{item.get('interrupt_class', '?')}] {item.get('item_id')} -- {payload}", file=out)
        print(f"   {route}", file=out)
    return 0


def cmd_answer(item_id, answered_by, registry, out=sys.stdout, resolved_by=None, decision="",
               answer_text="", answerer=""):
    try:
        item = fetch_item(item_id)
    except urllib.error.HTTPError as err:
        if err.code != 404:
            print(f"FAILED: store returned {err.code} for {item_id}", file=out)
            return 1
        # A Stop-hook MIRROR card: the event log holds it and the store never did. There
        # is no store record to answer, so nothing is POSTed — the caller delivers the
        # answer straight to the producing session, which is what the TARGET line is for.
        gate = mirror_gate(item_id)
        if gate is None:
            print(f"FAILED: {item_id} is neither a store item nor an open event-log card", file=out)
            return 1
        producer, kind = gate
        if not producer:
            print(f"FAILED: {item_id} carries no producing session", file=out)
            return 1
        if kind == "permission":
            # ⚠️ Never relay a verdict for another session's parked gate. The store path
            # routes these through `answer_permission`, which the spawning server polls;
            # a SendMessage carrying `--decision allow` is permission laundering even when
            # the action looks small, and this arm cannot record a verdict anywhere.
            print(f"REFUSED: {item_id} is a permission card; a relay cannot release "
                  "another session's parked gate", file=out)
            return 2
        if kind != "question":
            # Only `question` is a card here, which is also what `board_missing_gates()`
            # offers (`is_open_gate()`). Every other kind is a turn record — an `idle`
            # line names no ask — so there is nothing to answer.
            print(f"FAILED: {item_id} is a {kind or 'typeless'} record, not a card", file=out)
            return 1
        # ⚠️ The marker goes down only for a card that can actually be DELIVERED to. The
        # store path writes it after the store accepted the answer, for the same reason it
        # states: "a marker for an answer that failed to land would attribute a question
        # nobody answered". A mirror has no store write to wait on, so deliverability —
        # `resolve_target` returning a name — is the equivalent gate.
        name, reason = resolve_target(producer, registry)
        if not name:
            # Nothing was recorded and nothing will be delivered, so `ANSWERED:` would be a
            # state claim this branch has not established — the store path earns that line
            # from a successful POST.
            print(f"UNDELIVERABLE: {reason}", file=out)
            return 0
        # Same derivation as the store path: a mirror card's party comes from the ARM.
        # It was hardcoded `operator` here too, so a manager answering a mirror wrote the
        # operator's marker -- the same misattribution one branch over.
        mirror_session, mirror_kind = answerer_for_arm(answered_by, resolved_session_id())
        write_answer_marker(producer, mirror_session, mirror_kind)
        print(f"ANSWERED: {item_id} (no store record)", file=out)
        print_finality(item_id, out)
        print(f"TARGET: {name}", file=out)
        return 0
    mech = item.get("answer_mechanism")
    if mech == "permission":
        return cmd_answer_permission(item, answered_by, resolved_by, decision, out,
                                     answer_text=answer_text, answerer=answerer)
    if mech != "message":
        print(f"REFUSED: {item_id} is {mech}-class; it asks nothing, so there is nothing to route", file=out)
        return 2
    # A message-class card carrying an operator-reserved form or action is the operator's to
    # settle. Checked HERE, before either branch writes, so the bare settle and the text answer
    # are closed by one gate rather than only the one the live breach happened to use.
    refusal = operator_reserved_payload_refusal(item, answered_by)
    if refusal:
        print(f"REFUSED: {item_id}: {refusal}", file=out)
        return 2
    if answer_text:
        return cmd_answer_content(item, answered_by, resolved_by, answer_text, answerer, out)
    # ⚠️ The message branch used to call `post_answer` with NEITHER a decision nor an
    # answer, so every `--decision` on a message card was accepted, dropped and reported
    # as `ANSWERED`. Measured 2026-12-06: `--decision deny` and `--decision 'run it'`
    # both printed success and both stored `decision: null · answer: null`.
    fields, refusal = message_answer_fields(item, decision)
    if refusal:
        print(f"REFUSED: {item_id}: {refusal}", file=out)
        return 2
    # A bare settle by a lower arm stores nothing AND delivers nothing: this branch's
    # delivery is the CALLER's SendMessage, and only the operator's relay has words to
    # send. So an empty answer is refused for every arm but the operator's own.
    if not fields and not is_operator_arm(answered_by):
        print(
            f"REFUSED: {item_id} is message-class and this arm gave no answer — pass "
            f"--decision <{'|'.join(DECISIONS)}|option label> or --answer-text TEXT. "
            "A bare settle stores no answer, which downstream cannot tell from an "
            "answer that was lost.",
            file=out,
        )
        return 2
    if resolved_by is None:
        resolved_by = resolved_session_id()
    # `answer` is passed only when the caller named an option: an absent answer must stay
    # absent, the same rule `resolved_by` and `decision` follow.
    extra = {"answer": fields["answer"]} if "answer" in fields else {}
    try:
        answered = post_answer(item_id, answered_by, resolved_by,
                               fields.get("decision", ""), **extra)
    except urllib.error.HTTPError as err:
        if err.code == 409:
            # 409 covers more than one failure; only the body's code says which,
            # and either way this arm did not win, so it must not route.
            print(answer_conflict_line(item_id, err, "send", answered_by), file=out)
        else:
            print(f"FAILED: store returned {err.code} for {item_id}", file=out)
        return 1
    print(f"ANSWERED: {item_id} at {answered.get('answered_at')} by {answered.get('answered_by')}", file=out)
    print(f"RESOLVED_BY: {resolved_by}" if resolved_by else
          "RESOLVED_BY: unknown -- CLAUDE_CODE_SESSION_ID unset, so this item will read as unresolved", file=out)
    # Tell the asking session's own hook WHO answered, so its close line carries the party
    # rather than only the event that cleared the gate. Written AFTER the store accepted the
    # answer, never before: a marker for an answer that failed to land would attribute a
    # question nobody answered.
    #
    # ⚠️ The party is DERIVED FROM THE ARM, never hardcoded. It used to be the literal
    # `operator` here, on the reading that this branch's only caller is
    # `/supervisor:attention-next` relaying the operator's words. Measured 2026-12-06: a
    # goal manager answering `--by goal-manager` wrote an `answerer_kind: operator`
    # marker, which counts a manager's answer as operator load and makes any "zero
    # answered by a manager" criterion unable to fail. The session is `resolved_by` only
    # for a lower arm; the board and the operator are arms, not sessions, so the
    # operator's marker keeps `answerer_session` empty.
    answerer_session, answerer_kind = answerer_for_arm(answered_by, resolved_by)
    write_answer_marker(item.get("producer_id", ""), answerer_session, answerer_kind)
    print_finality(item_id, out)
    print(target_line(item.get("producer_id", ""), registry), file=out)
    return 0


def _load_permission_tier():
    """`permission-tier.py` beside this script — the same classifier the placement rate uses."""
    import importlib.util
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "permission-tier.py")
    spec = importlib.util.spec_from_file_location("permission_tier_for_answer", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def is_operator_arm(answered_by):
    """True when `answered_by` names the operator's own answer surface.

    Mirrors `attention-placement.py`'s `answer_tier`, so the gate and the measurement agree on
    who counts as the operator. Everything else — a manager, the supervisor, a watcher, a
    hand-built arm string — is a lower tier.
    """
    by = str(answered_by or "")
    return (by in OPERATOR_ARM_EXACT
            or any(s in by for s in OPERATOR_ARM_SUBSTR)
            or by.startswith(OPERATOR_ARM_PREFIX))


def answerer_for_arm(answered_by, resolved_by):
    """The `(session, kind)` marker pair for the arm that answered, derived from the arm.

    Derived, never defaulted. The message path hardcoded `operator` for every settle,
    on the reading that its only caller is `/supervisor:attention-next` relaying the
    operator's words -- so a goal manager answering with `--by goal-manager` wrote an
    `answerer_kind: operator` marker. Measured 2026-12-06 on cards `2e7379e0...` and
    `be4c0716...`: both answered by a manager, both recorded as the operator, which
    counts a manager's answer as operator load and makes any "zero answered by a
    manager" criterion unable to fail. The arm is the only evidence this script has,
    and it already separates the operator's own surfaces from every lower one.
    """
    if is_operator_arm(answered_by):
        # The board and the operator are arms, not sessions: naming the relaying
        # session as the answerer would be the same misattribution one field over.
        return "", "operator"
    return (resolved_by or ""), "manager"


def message_answer_fields(item, decision):
    """The store-body fields a message-class `--decision` names, or a refusal.

    A `message` card's answer is the option label that was picked, not a permission
    verdict: the store records the label as `answer: {kind, value}` and a verdict as
    `decision`. Before this the message branch passed NEITHER, so every `--decision`
    on a message card was accepted, dropped and reported as `ANSWERED`.
    """
    if not decision:
        return {}, ""
    if decision in DECISIONS:
        return {"decision": decision}, ""
    labels = [
        str(option.get("label"))
        for option in (item.get("options") or [])
        if isinstance(option, dict) and option.get("label")
    ]
    if decision in labels:
        return {"answer": {"kind": "option", "value": decision}}, ""
    if labels:
        return {}, (
            "%r is neither a decision (%s) nor one of this card's options (%s)"
            % (decision, "|".join(DECISIONS), ", ".join(labels))
        )
    return {}, (
        "%r is not a decision (%s), and this card declares no options to match it "
        "against" % (decision, "|".join(DECISIONS))
    )


def print_finality(item_id, out):
    """Say, at write time, that the record this command just made cannot be corrected.

    The store's answer is a compare-and-set: a second verdict on the same card is
    refused with ALREADY_ANSWERED, so a wrong or empty answer consumes the card.
    Saying so on the success path is the only moment the caller can still act.
    """
    print(
        f"FINAL: {item_id} is now answered -- the store refuses a second verdict "
        "(ALREADY_ANSWERED), so a wrong or empty answer cannot be corrected. "
        "Read the record back before reporting this gate settled.",
        file=out,
    )


def permission_tier_refusal(item, answered_by):
    """Why this arm must not answer this permission card, or "" when it may.

    The card's payload is classified with the SAME classifier the placement measurement uses,
    so "operator" means one thing in both: an operator-tier prompt settled by a lower tier is
    the breach the control counts. Fail closed — an unreadable classifier or a payload naming
    no tool reads as `operator`, which is how the measurement reads it too.
    """
    if is_operator_arm(answered_by):
        return ""
    try:
        mod = _load_permission_tier()
        reading = mod.tier_for_payload(item.get("payload") or "", mod.load_allowlist())
        tier = reading.get("tier")
    except Exception:
        return "tier unreadable — an operator-tier card may not be answered by a non-operator arm"
    if tier == "operator":
        return "operator tier: %s" % (reading.get("reason") or "operator-only")
    if tier not in ("allowlist", "manager"):
        return "unknown tier %r reads as operator" % (tier,)
    return ""


def operator_reserved_payload_refusal(item, answered_by):
    """Why this arm must not answer this message-class card, or "" when it may.

    A pick is normally a manager's to answer — that is the point of the manager tier, and
    `answer_text_refusal` guards it only against a forged provenance claim. But a pick whose
    payload carries an operator-reserved form (`you run:` / `approve:` / `review:`) or names an
    operator-reserved action is a hand-over to the operator, and settling it is the same breach
    `permission_tier_refusal` refuses one branch over. On this branch nothing refused it at all:
    measured 2026-12-02 on two live cards (`answered_by: manager`, `target: goal:…`,
    `options: ["done","not now"]`, zero recommended), both answered by a goal manager through
    this script — so the operator's decision was taken by a machine with no human in the loop.

    ⚠️ Narrow on purpose, and NOT `tier_for_payload`. That classifier reads any payload naming
    no tool as `operator`, which is a correct fail-closed default for a permission prompt and a
    wrong one here: every pick payload names no tool, so applying it verbatim would refuse every
    manager answer to every pick and cut against the goal's own rule that managers answer picks.
    This check fires only on the reserved forms and actions; every other message card stays
    answerable by the arm that owns it.
    """
    if is_operator_arm(answered_by):
        return ""
    payload = str(item.get("payload") or "").lower()
    for form in OPERATOR_RESERVED_FORMS:
        if form in payload:
            return "operator-only ask: the payload carries `%s`" % form
    for action in OPERATOR_RESERVED_ACTIONS:
        if re.search(r"\b%s\b" % re.escape(action), payload):
            return "operator-only action: the payload names `%s`" % action
    return ""


def cmd_answer_permission(item, answered_by, resolved_by, decision, out=sys.stdout,
                          answer_text="", answerer=""):
    """Answer a permission-class item with a verdict, and report whether it landed.

    The delivery is the spawning supervisor server polling the store, so this
    never prints TARGET. A TARGET line here would be actively harmful rather
    than merely useless: the wrapping command branches on it, and a session
    cannot release another session's parked gate -- a relay is permission
    laundering even when the action looks small.

    ⚠️ The POST is not the delivery, so it is not reported as one. After the
    write this reads the store's delivery report (written by the poller after
    it settles, or fails to settle, the park) for a bounded wait, and claims
    `ANSWERED` only on an observed `delivered`. Anything else -- `failed`,
    `held`, or no report within the bound -- prints `RECORDED` plus a
    `NOT_DELIVERED` / `UNCONFIRMED` line and exits EXIT_NOT_DELIVERED: the
    verdict is in the store, and the worker is still parked. Measured
    2026-11-05: the pre-fix arm printed `ANSWERED` and exit 0 while the poller
    refused with `wrapper holds no question for session bdc2f1ed`.
    """
    item_id = item.get("item_id")
    if decision not in DECISIONS:
        choices = "|".join(DECISIONS)
        given = decision if decision else "nothing"
        print(
            f"REFUSED: {item_id} is permission-class and needs --decision {choices}; "
            f"got {given!r}. Neither default is safe, so this arm has none.",
            file=out,
        )
        return 2
    # The tier gate, after the decision gate: an operator-tier prompt is the operator's, and a
    # lower tier settling it is the SC3 breach — refused before the store is written at all.
    refusal = permission_tier_refusal(item, answered_by)
    if refusal:
        print(
            f"REFUSED: {item_id}: {refusal} — an operator-tier gate is the operator's; "
            "answer it on the board or with /supervisor:attention-next",
            file=out,
        )
        return 2
    if resolved_by is None:
        resolved_by = resolved_session_id()
    # ⚠️ A live claim is settled by NAMING ITS INVOCATION, not by posting the
    # answering session. The item read exposes the claim as `invocation_id`
    # beside `can_release`, and the store derives `resolved_by = "invocation:" +
    # id` from it — the only value the waiting hook releases on, so it is what
    # decides whether the worker unblocks. Without it a woken manager's answer is
    # refused 409 and the gate closes unanswered. A store that predates the
    # field reports neither, and the old resolver path is kept unchanged.
    # `answer` only when a text was given: a plain permission verdict keeps the exact
    # call shape it had before (and the schema stores no empty answer field).
    extra = {"answer": {"kind": "text", "value": answer_text}} if answer_text else {}

    used = {"invocation_id": ""}

    def _post(current_item):
        used["invocation_id"] = ""
        if current_item.get("can_release"):
            used["invocation_id"] = str(current_item.get("invocation_id") or "")
        return post_answer(item_id, answered_by, resolved_by, decision,
                           invocation_id=used["invocation_id"], **extra)

    def _failed(err):
        if err.code == 409:
            print(answer_conflict_line(item_id, err, "deliver", answered_by), file=out)
        else:
            print(f"FAILED: store returned {err.code} for {item_id}", file=out)
        return 1

    try:
        answered = _post(item)
    except urllib.error.HTTPError as err:
        # ⚠️ The claim can register BETWEEN the item read and this POST. The read
        # said `can_release: false`, so no invocation_id was sent; the hook then
        # claimed the card, and the store refuses the session resolver with
        # `answer resolver does not match the live claim`. Measured 2026-12-08:
        # 138 of 330 tier-manager items refused this way, on a build that already
        # carried the invocation_id fix -- so the gap, not the caller, is the defect.
        #
        # Bounded to ONE re-read and ONE repost: a second refusal falls through to
        # the failure report rather than looping, so a hook slower than two reads
        # is reported instead of papered over. Scoped to the claim-mismatch REASON,
        # never to `VALIDATION_ERROR` at large -- see `_claim_mismatch`.
        if err.code != 409 or not _claim_mismatch(err):
            return _failed(err)
        # Bounded WAIT, not a single re-read: the claim lands asynchronously
        # after the card is pushed, so one read only samples the window -- see
        # `_await_claim`. The budget is finite, so a hook that never claims is
        # still reported rather than waited on.
        fresh = _await_claim(item_id)
        if not fresh:
            return _failed(err)
        try:
            answered = _post(fresh)
        except urllib.error.HTTPError as retry_err:
            return _failed(retry_err)
    status, carrier, reason = wait_for_delivery(item_id, since=answered.get("answered_at"))
    stamp = f"{item_id} at {answered.get('answered_at')} by {answered.get('answered_by')}"
    print(f"ANSWERED: {stamp}" if status == "delivered" else
          f"RECORDED: {stamp} -- verdict stored, NOT observed delivered", file=out)
    # Report the resolver the store actually recorded, not the one this arm would
    # have sent: when the card carried a live claim the answer names that
    # invocation, and printing the session id would claim a value the record does
    # not hold.
    recorded_resolver = ("invocation:" + used["invocation_id"]) if used["invocation_id"] else resolved_by
    print(f"RESOLVED_BY: {recorded_resolver}" if recorded_resolver else
          "RESOLVED_BY: unknown -- CLAUDE_CODE_SESSION_ID unset, so this item will read as unresolved", file=out)
    print(f"DECISION: {decision}", file=out)
    # The same attribution marker the message path writes. This branch wrote none at all,
    # so the hook stamped `no_answerer` and a manager's verdict was as unattributed as an
    # operator's — the ledger could not tell the two apart, which is the one thing the
    # manager-answered share is computed from. Derived from the arm, never defaulted.
    answerer_session, answerer_kind = answerer_for_arm(answered_by, resolved_by)
    write_answer_marker(item.get("producer_id", ""), answerer_session, answerer_kind)
    print_finality(item_id, out)
    by = carrier or "unknown carrier"
    if status == "delivered":
        print(f"DELIVERY: delivered by {by} -- do NOT SendMessage", file=out)
        return 0
    if status in ("failed", "held"):
        print(f"NOT_DELIVERED: {status} by {by} -- the asking session is still parked; "
              f"do NOT SendMessage, and do not report this gate as answered", file=out)
        return EXIT_NOT_DELIVERED
    print(f"UNCONFIRMED: {reason or status} after {DELIVERY_WAIT_SECONDS:g}s -- no carrier reported "
          f"delivery, so the asking session may still be parked; do NOT SendMessage, "
          f"and do not report this gate as answered", file=out)
    return EXIT_NOT_DELIVERED


#: The arm name `agents/gate-answerer.md` answers under. It must never answer a card in the
#: operator's voice, so `--answer-text` is refused outright when it is the caller.
GATE_ANSWERER_ARM = "supervisor:gate-answerer"


def picks_enabled():
    """`gate-answer-check.py`'s `PICK_ANSWERING_ENABLED`, or False when it cannot be read."""
    try:
        import importlib.util
        spec = importlib.util.spec_from_file_location(
            "gate_answer_check_flag", os.path.join(os.path.dirname(os.path.abspath(__file__)),
                                                   "gate-answer-check.py"))
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return bool(getattr(mod, "PICK_ANSWERING_ENABLED", False))
    except Exception:
        return False


def answer_text_refusal(answered_by, answerer, enabled):
    """Why `--answer-text` must not run, or "" when it may.

    The answerer is posted as `answer.answerer`, and every carrier voices a `manager` answer
    as `Manager answer, via supervisor: …` and an `operator` one as the operator's. So the
    answerer must be stated, and the gate answerer — a manager's sub-agent — may only ever
    answer as `manager`: an `operator` answer from it would be a forged provenance claim.
    The whole path stays behind the `PICK_ANSWERING_ENABLED` kill switch.
    """
    if not enabled:
        return "--answer-text is disabled while PICK_ANSWERING_ENABLED is false"
    if answerer not in ("operator", "manager"):
        return "--answer-text needs an explicit --answerer operator|manager"
    if answered_by == GATE_ANSWERER_ARM and answerer != "manager":
        return "the gate answerer answers only as --answerer manager — it is never the operator"
    return ""


def cmd_answer_content(item, answered_by, resolved_by, answer_text, answerer, out=sys.stdout,
                       enabled=None):
    """Answer a message item WITH its content, and report whether a carrier delivered it.

    ⚠️ **No TARGET, on the permission branch's reasoning.** The store now holds what was
    said, and the attention-controller carries an answered card's content itself — typed
    into the asker's pane, or written as a resumed turn into a headless one. A TARGET line
    would invite a SendMessage on top, and the asker would receive the answer twice.

    ⚠️ **`answerer` is the party, not the arm.** A manager answering in its own voice
    writes `manager` onto the asker's marker, so the board's operator count is not
    inflated by answers the operator never gave — the measurement the marker exists for.
    """
    item_id = item.get("item_id")
    refusal = answer_text_refusal(answered_by, answerer, picks_enabled() if enabled is None else enabled)
    if refusal:
        print(f"REFUSED: {item_id}: {refusal}", file=out)
        return 2
    if resolved_by is None:
        resolved_by = resolved_session_id()
    try:
        answered = post_answer(item_id, answered_by, resolved_by,
                               answer={"kind": "text", "value": answer_text,
                                       "answerer": answerer})
    except urllib.error.HTTPError as err:
        if err.code == 409:
            print(answer_conflict_line(item_id, err, "deliver", answered_by), file=out)
        else:
            print(f"FAILED: store returned {err.code} for {item_id}", file=out)
        return 1
    write_answer_marker(item.get("producer_id", ""),
                        resolved_by if answerer == "manager" else "", answerer)
    status, carrier, reason = wait_for_delivery(item_id, since=answered.get("answered_at"))
    stamp = f"{item_id} at {answered.get('answered_at')} by {answered.get('answered_by')}"
    print(f"ANSWERED: {stamp}" if status == "delivered" else
          f"RECORDED: {stamp} -- answer stored, NOT observed delivered", file=out)
    print(f"RESOLVED_BY: {resolved_by}" if resolved_by else
          "RESOLVED_BY: unknown -- CLAUDE_CODE_SESSION_ID unset, so this item will read as unresolved", file=out)
    print(f"ANSWER: {answer_text}", file=out)
    by = carrier or "unknown carrier"
    if status == "delivered":
        print(f"DELIVERY: delivered by {by} -- do NOT SendMessage", file=out)
        return 0
    if status in ("failed", "held"):
        print(f"NOT_DELIVERED: {status} by {by} -- the asking session has not received it; "
              f"do NOT SendMessage, and do not report this card as answered", file=out)
        return EXIT_NOT_DELIVERED
    print(f"UNCONFIRMED: {reason or status} after {DELIVERY_WAIT_SECONDS:g}s -- no carrier reported "
          f"delivery yet; do NOT SendMessage, and do not report this card as answered", file=out)
    return EXIT_NOT_DELIVERED


def post_attempt(item_id, carrier, outcome):
    """Record what this arm observed about the delivery attempt.

    ⚠️ Called AFTER the delivery step, never at answer time. An attempt is a
    fact about the carrier: recording it where the answer is recorded would make
    every answer read as attempted, which is the defect the delivery trail
    exists to close. The store stamps `attempted_at` from its own clock, so an
    arm cannot date its own attempt.
    """
    body = {"carrier": carrier, "outcome": outcome}
    req = urllib.request.Request(
        f"{STORE}/api/1.0/attention/{item_id}/attempt",
        data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=STORE_TIMEOUT) as resp:
        return json.load(resp)


def mirror_known(item_id, state_dir=None):
    """True when the EVENT LOG has ever named this id — open OR closed.

    ⚠️ **The attempt leg must not ask `mirror_gate()`.** By the time a delivery is
    reported the card has usually ALREADY CLOSED — the session's next turn clears it —
    so requiring a still-open gate there would re-raise `FAILED` for a delivery that
    succeeded, which is the opposite of what the branch exists for. "The log knows this
    id" is the discriminator that does not depend on card state, and it still separates a
    mirror from a store id: the two id spaces are disjoint, so a store id is never in the
    log and an older store's missing `/attempt` endpoint keeps its `FAILED:` signal.
    """
    base = state_dir or ATTENTION_STATE_DIR
    for path in glob.glob(os.path.join(base, "*.events.jsonl")):
        try:
            with open(path, encoding="utf-8") as f:
                for line in f:
                    line = line.strip()
                    if not line:
                        continue
                    try:
                        rec = json.loads(line)
                    except ValueError:
                        continue
                    if isinstance(rec, dict) and rec.get("item_id") == item_id:
                        return True
        except OSError:
            continue
    return False


def cmd_attempt(item_id, carrier, outcome, out=sys.stdout):
    """Record the outcome of a delivery this arm attempted.

    The outcome is refused rather than defaulted, on the same reasoning
    `--decision` carries: neither value is safe to assume. A default of
    `delivered` would record a success nobody observed, and a default of
    `failed` would record a failure nobody observed — and both would be
    indistinguishable, downstream, from a real measurement.
    """
    if outcome not in ("delivered", "failed"):
        print(
            f"REFUSED: --outcome must be delivered or failed, got {outcome!r}",
            file=out,
        )
        return 1
    try:
        post_attempt(item_id, carrier, outcome)
    except urllib.error.HTTPError as err:
        # ⚠️ A 404 alone does NOT mean "mirror". `commands/attention-next.md` documents the
        # other cause: against a store older than attention-controller v0.30.0 the `/attempt`
        # endpoint does not exist, and that is "a missing endpoint, not a failed delivery".
        # Swallowing every 404 would delete that documented `FAILED:` signal and mislabel it
        # as a mirror card.
        #
        # ⚠️ And the test is `mirror_known`, NOT `mirror_gate`: by the time this leg runs the
        # card has usually already closed, so asking for a still-open gate would re-raise
        # FAILED for a delivery that succeeded.
        if err.code != 404 or not mirror_known(item_id):
            raise
        # A mirror card has no store record, so there is no attempt trail to append to.
        # Reporting that as a failure would turn a delivery that DID happen into a failed
        # attempt — the command runs this step unconditionally after every delivery.
        print(
            f"ATTEMPT: {item_id} {outcome} by {carrier} (mirror card — no store record, "
            "nothing recorded)",
            file=out,
        )
        return 0
    print(f"ATTEMPT: {item_id} {outcome} by {carrier}", file=out)
    return 0


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = parser.add_subparsers(dest="cmd", required=True)
    sub.add_parser("next")
    ans = sub.add_parser("answer")
    ans.add_argument("item_id")
    ans.add_argument("--by", default=DEFAULT_ARM)
    # Deliberately no `choices=` and no default: argparse must not supply a
    # verdict on the caller's behalf, and the refusal belongs to this script so
    # its wording stays testable rather than becoming an argparse usage dump.
    ans.add_argument("--decision", default="")
    ans.add_argument("--answer-text", default="",
                     help="a message item's answer content; its carriers deliver it, no TARGET")
    # No default: an answer whose party is implied is how a manager's text got the operator's
    # marker. `answer_text_refusal` requires it to be stated.
    ans.add_argument("--answerer", default="",
                     help="the party the answer marker names; required with --answer-text")
    att = sub.add_parser("attempt")
    att.add_argument("item_id")
    att.add_argument("--by", default=DEFAULT_ARM)
    # Same rule as --decision: no `choices=` and no default, so argparse cannot
    # record an outcome the caller never observed. The refusal belongs to this
    # script so its wording stays testable.
    att.add_argument("--outcome", default="")
    dis = sub.add_parser("dismiss")
    dis.add_argument("item_id")
    dis.add_argument("--by", default=DEFAULT_ARM)
    args = parser.parse_args(argv)
    registry = load_registry()
    try:
        if args.cmd == "next":
            return cmd_next(registry)
        if args.cmd == "attempt":
            return cmd_attempt(args.item_id, args.by, args.outcome)
        if args.cmd == "dismiss":
            return cmd_dismiss(args.item_id, args.by)
        return cmd_answer(args.item_id, args.by, registry, decision=args.decision,
                          answer_text=args.answer_text, answerer=args.answerer)
    except urllib.error.HTTPError as err:
        print(f"FAILED: store returned {err.code}")
        return 1
    except (urllib.error.URLError, OSError) as err:
        print(f"FAILED: attention store unreachable at {STORE} ({err})")
        return 1


if __name__ == "__main__":
    sys.exit(main())
