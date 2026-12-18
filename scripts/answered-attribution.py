#!/usr/bin/env python3
"""Is this attention item's answer attributable to the operator?

The defect this closes: the board's answer controls post a caller-declared
`answered_by`, and nothing in the request separates a pointer event from a
synthesised one — the page's submit handler reads `event.submitter` and checks
no `isTrusted`, no pointer-event provenance, no gesture token, so a
Playwright/CDP `.click()` produces a **trusted** submit indistinguishable from
a human's. A consumer that reads only `answered` therefore treats a scripted
click as *the operator saw it*: the item leaves the board and the asking
session is never answered.

The store now records `answered_client` beside the answer — `user_agent` and
`remote_addr` read by the server from the request itself, plus an `automation`
hint the page reports from `navigator.webdriver`. That is the only evidence a
consumer has, and it is deliberately weak:

  ⚠️ **Only `remote_addr` is unspoofable.** `user_agent` is server-*read* yet
  caller-*set*, so it sits in the same weaker class as `automation`, and a
  `user_agent` match is not evidence about *who* answered.
  ⚠️ **A `false` does not exonerate the client — and that is the common case,
  measured rather than assumed.** A Playwright/CDP-driven Chrome reports
  `navigator.webdriver === false` (verified in-page 2026-09-26), so a scripted
  click stores `automation: false` and is **indistinguishable** from the
  operator's own click by every field this module reads. An extension driving
  Chrome through `chrome.debugger` behaves the same way. A `false` only fails
  to incriminate; it never clears.

⚠️ **Attribution cannot carry this — and a provenance rule could not either, so
it was withdrawn the day it shipped.** This module refuses the two decidable
cases — no client record, and `automation: true` — and that is the whole of its
enforcement. From 2026-09-27 it briefly also required `resolved_by`, a field the
arm sources from its own `CLAUDE_CODE_SESSION_ID` and the board's JavaScript
never sends. ⚠️ **That refused the operator's own board answer** — the answer the
board exists to take. With the board's form restored (`attention-controller`
PR #49) the card read `answered`, this module printed `NOT_OPERATOR_ANSWERED`,
and the asking session stayed frozen: the same silent failure this module exists
to remove, inverted, and worse because it looks like success.

  answered + a client + not positively automated        ->  attributed
  answered + no client at all                           ->  unattributed
  answered + `automation: true`                         ->  automated
  closed (a clear, not an answer)                       ->  nothing
  nothing recorded                                      ->  open / reaped

⚠️ **What carries the case instead is placement, not a predicate.** Every field
the store holds is producible by a scripted click, so no reading of the record
separates the operator from a script — but a script has to run *somewhere*, and
an agent running off this machine cannot reach a board on it. See the vault's
an agent security guide. Until the agents move, these refusals are
best-effort and a board answer is trusted.

⚠️ **A close is not a gate release.** `open` -> `closed` records that a card was
**cleared**: `answered_at` and `decision` stay unset and no answer is routed, so
the asking session stays frozen exactly as it was. Counting a close as an act
re-read the board's own Acknowledge control — and the corner X that aliases it —
as operator answers. Measured 2026-09-27 on a copy of the live store: **401** of
12,239 `closed` items carried `answered_by`, **387** of them `attention-board`.

The distinction matters because the client field is young: it landed with
attention-controller v0.12.0, so answers recorded before it carry no client and
are *unattributed* rather than operator-verified. That is the honest reading,
not a false negative — and it is why callers render the two differently instead
of collapsing them into one boolean.

Load it the way the tree loads its siblings (`fleet-board.py:77`):

    attribution = _load("answered_attribution", "answered-attribution.py")
"""

# The store's own state vocabulary. `closed` is **not** an act — see
# `was_acted_on`: a close records that a card was cleared, not that anything was
# answered. The state stays in the vocabulary because a sweep must still be able
# to name what it saw. ⚠️ `OPEN` is the only state no branch in this module
# compares against, and that is deliberate: it is the one live value, and
# `classify` must never *default* to it — an absent state is `unreadable`, not
# open, so a caller gating on `state == "open"` and this reason line agree.
OPEN = "open"
ANSWERED = "answered"
CLOSED = "closed"

# What the answer's client is.
ATTRIBUTED = "attributed"
UNATTRIBUTED = "unattributed"
AUTOMATED = "automated"
NOTHING = "nothing"

# What the answer's KIND says, which outranks what its client says.
#
# ⚠️ These are verdicts, not the poll terminals that render them, and they are
# checked BEFORE the client evidence. The reason is that a kind is a fact about
# what the operator did, while the client is evidence about who sent it: a
# decline is a decline whether a person or a script clicked it, and asking "was
# this positively flagged as automated?" first would answer ATTRIBUTED for a
# card the operator explicitly dismissed.
#
# ⚠️ The operator's ruling fixes the vocabulary at four — *"the rest api is able
# to tell the session what the state is — accepted, declined, skipped/hidden or
# not answered — one of these 4"* — and these two are the middle pair.
DECLINED = "declined"
HIDDEN = "hidden"


def answered_client(item):
    """The store-read client record, or None when the item carries none.

    A non-dict is treated as absent rather than iterated: a malformed value must
    not raise in a sweep, and it must not be read as evidence either.
    """
    client = (item or {}).get("answered_client")
    return client if isinstance(client, dict) else None


def was_acted_on(item):
    """True when the record carries an act, rather than a state alone.

    ⚠️ **An act is not a release — 2026-09-27.** This function answers "did the
    record move", and a close *is* a move: the board's Acknowledge control closes
    an item and stamps the arm that did it, leaving `answered_at` unset because
    nothing is routed back. So `closed` + `answered_by` stays an act here.

    What changed is downstream, in `classify`: a close is an act but **not a
    release**, because the asking session is still frozen — treating the clear as
    an answer opens a gate nobody opened. Splitting the two keeps a reap
    distinguishable from an acknowledgement, but **not by the poll's terminal
    word** — since 2026-10-28 both reach `NOT_OPERATOR_ANSWERED:`, and they are
    separated by the `ANSWERED_BY:` line, which an acknowledgement carries and a
    reap cannot. ⚠️ **This docstring said the opposite until then** — that a reap
    "reads as OPEN" — and `attention-ask.py`'s `cmd_poll` keyed its OPEN branch
    on it, so a reaped close printed the same word as a live gate. That is why
    the branch is now keyed on `state == "open"`: OPEN is the one terminal that
    means "still unanswered", and no close of any kind can support it.

    ⚠️ **`ON_BOARD: no` is a flag, not a sixth terminal, and it does not widen
    OPEN's meaning.** It rides beside `OPEN` (as `CARD_TARGET:` does) and
    records one orthogonal fact: the board's rendered set does not include this
    item, so the operator cannot answer it from there. `OPEN` still means
    exactly "still unanswered"; a caller that ignores the flag loses nothing
    and a caller that reads it gains the distinction this file's terminals were
    built to narrow — "not answered yet" versus "cannot be seen". The board
    withholds an operator-targeted open row in four documented cases
    (`attention-controller`'s `docs/attention-board.md`), and the answered twin
    withholds one indefinitely. The gate is NOT released either way.

    ⚠️ The reap reading this function was written for is unchanged. The dominant
    closed shape in the live store is a reap — `closed` with no `answered_at`,
    no `answered_by` and no client (9,339 of 9,454 rows measured 2026-09-26).
    Those carry no actor and read as NOTHING.
    """
    item = item or {}
    if item.get("answered_at"):
        return True
    return bool(item.get("answered_by")) and item.get("state") in (ANSWERED, CLOSED)


def answer_kind(item):
    """The kind the operator's answer took, or "" when the item carries none.

    Two fields carry it and they are mutually exclusive by construction: `answer`
    holds a single-question item's content and `answers` holds a multi-question
    item's, one entry per tab. A multi-question item is read as `hidden` or
    `skip` only when EVERY unit carries that kind — a card with one tab answered
    and one hidden is not a whole-card close, and reporting it as one would
    swallow the tab the operator actually answered.
    """
    item = item or {}
    units = item.get("answers")
    if isinstance(units, list) and units:
        kinds = {u.get("kind") for u in units if isinstance(u, dict)}
        if len(kinds) == 1:
            return kinds.pop() or ""
        return ""
    answer = item.get("answer")
    if isinstance(answer, dict):
        return answer.get("kind") or ""
    return ""


def classify(item):
    """Return (verdict, reason) for one item — the single rule every caller uses.

    verdict is one of NOTHING, UNATTRIBUTED, AUTOMATED or ATTRIBUTED. The reason
    is a short clause a sweep can print beside the verdict, so an operator
    reading "unattributed" learns which evidence was missing rather than having
    to re-derive it.
    """
    item = item or {}
    # ⚠️ **An OPEN item is a live gate — EXCEPT a HELD card, which is an answer
    # recorded and awaiting delivery.** The two shapes are told apart by the
    # store's own `answer_delivery` marker, not by the stale answer fields:
    #   - HELD (state open + answered_at set, answer_delivery absent) — the
    #     operator's live answer, delivery pending: fall through to the
    #     attribution rules below so the polling producer reads ANSWERED.
    #   - REOPENED after a failed delivery (`answer_delivery ==
    #     "failed_returned"`, or no answered_at) — the card is a live gate
    #     again: NOTHING, so `poll` prints OPEN.
    # Measured 2026-12-13: a card reopened by the delivery bound was read as
    # ATTRIBUTED and `poll` printed `ANSWERED: (no answer content recorded;
    # item is open)` on a card whose worker was still parked — that guard stays
    # for the reopened shape only.
    if item.get("state") == OPEN:
        if item.get("answer_delivery") == "failed_returned" or not item.get("answered_at"):
            return (
                NOTHING,
                "the card was reopened after its answer failed to deliver (state open), "
                "so the asking session is still parked",
            )
    if not was_acted_on(item):
        # ⚠️ **Never default this to `OPEN`.** `attention-ask.py`'s poll gates its
        # `OPEN` terminal on `state == "open"`, so a record with no readable
        # state is deliberately NOT claimed as open there. A fallback of `OPEN`
        # here made the reason line contradict that gate on the same record —
        # `NOT_OPERATOR_ANSWERED: … (state None) -- no answer recorded (state
        # open)` — naming the one state the caller had just rejected.
        state = item.get("state") or "unreadable"
        return NOTHING, f"no answer recorded (state {state})"

    # ⚠️ **A close is a clear, not an answer — 2026-09-27.** `was_acted_on` still
    # reports the close as an act, because the card did move. What it is not is a
    # *release*. `answered_at` is the discriminator: an item that was answered and
    # later closed carries it and its answer stands, while the board's
    # Acknowledge control — and the corner X that aliases it — closes a card with
    # `answered_at` unset and nothing routed back, leaving the asking session
    # frozen. Releasing on that opens a gate nobody opened. The board's corner X
    # makes this the widest surface on the board: it renders on 88 of the 90 rows
    # measured 2026-09-27.
    if item.get("state") == CLOSED and not item.get("answered_at"):
        return (
            UNATTRIBUTED,
            "the item was closed without an answer — a close is a clear, not an "
            "answer, so the asking session is still frozen and the gate is not "
            "released",
        )

    # ⚠️ The answer's KIND is read before the client evidence, and that ordering
    # IS the 2026-10-20 change. A decline or a hidden close is a fact about what
    # the operator did; asking "was this client positively flagged as automated?"
    # first answers ATTRIBUTED for a card the operator explicitly dismissed —
    # which is what shipped until this date, and what let a bottom-Dismiss
    # release a gate.
    kind = answer_kind(item)
    if kind == "skip":
        return (
            DECLINED,
            "the operator dismissed the card — a decline, not an acceptance, so "
            "the gate is not released",
        )
    if kind == "hidden":
        return (
            HIDDEN,
            "the card was closed as handled elsewhere — the operator answered in "
            "the asking session's own pane, so there is no answer here to release "
            "a gate with",
        )

    # The client evidence is read next, so an item that is positively flagged as
    # automated still reads AUTOMATED rather than being flattened into the
    # generic unattributed case. `automation: true` is the more specific fact.
    client = answered_client(item)
    if client is None:
        return (
            UNATTRIBUTED,
            "the record carries no answered_client, so the answering client is unknown "
            "(answers recorded before attention-controller v0.12.0 carry none)",
        )
    if client.get("automation") is True:
        return (
            AUTOMATED,
            "the answering client reported automation: true, so a scripted browser drove this",
        )

    # ⚠️ **The `resolved_by` requirement was withdrawn on 2026-09-27, hours after
    # it shipped.** It was unforgeable by a board click, which was its whole
    # point — but the board's JavaScript never sends it, so it refused the
    # operator's own board answer too. With the board's form restored
    # (`attention-controller` PR #49) that made the board record an answer and
    # release nothing: the card read `answered`, this module printed
    # NOT_OPERATOR_ANSWERED, and the asking session stayed frozen. A gate the
    # product's primary flow cannot satisfy is not a fix; it is the feature
    # deleted.
    #
    # `resolved_by` is still reported when an arm sends it — provenance worth
    # keeping — but it no longer decides the verdict. What decides it from here
    # is where the agent runs, not what the record says: see the module
    # docstring and the vault's an agent security guide.
    resolved_by = item.get("resolved_by")
    if isinstance(resolved_by, str) and resolved_by:
        return (
            ATTRIBUTED,
            f"answered by an arm carrying resolved_by ({resolved_by!r}) with no positive automation flag",
        )

    return (
        ATTRIBUTED,
        "answered by a client reporting no positive automation flag, so the answer "
        "stands (a board answer is trusted until the agents move off this machine)",
    )


def operator_answered(item):
    """True when an arm delivered the answer and nothing is positively flagged.

    ⚠️ **The name is the claim, and it is stronger than what this proves.** It
    does NOT mean "the operator personally answered": a board answer carries the
    operator's own signature whether a person or a script produced it, and an arm
    answer is attributable to *an arm* that a script may drive. What it means is
    the weaker, honest thing — an answer was recorded, with a client record
    present and no positive automation flag. ⚠️ The `resolved_by` requirement
    that briefly made this stronger was withdrawn on 2026-09-27, because it
    refused the operator's own board answer.

    The predicate a consumer gates on. It is deliberately not
    `state == "answered"` — see the module docstring for why that reading is the
    defect — and `closed` alone is no longer evidence either, because a close is
    a clear rather than an answer (see `was_acted_on`).
    """
    return classify(item)[0] == ATTRIBUTED
