#!/usr/bin/env python3
"""Ask the operator a question on the attention stack, and read the answer back.

This is the asking half of the board-answers pair; `attention-answer.py` is the
answering half. A manager uses this one to post a question and end its turn,
instead of blocking its whole turn on AskUserQuestion.

  post   POST /api/1.0/attention, then print the item id it created
  poll   GET /api/1.0/attention/{ITEM_ID}, print the answer, or OPEN

**Five poll terminals, and exactly four of them are states of the card.** The
operator's ruling fixes the state vocabulary: *"the rest api is able to tell the
session what the state is — accepted, declined, skipped/hidden or not answered —
one of these 4"*. So:

  OPEN       still unanswered
  ANSWERED   accepted — the operator picked an option or typed an answer
  DECLINED   the bottom Dismiss: a deliberate decline, and NOT an acceptance
  HIDDEN     the corner X: handled elsewhere, nothing routed back

The fifth, `NOT_OPERATOR_ANSWERED:`, is not a state of the card — it is a
refusal to treat the card's movement as the operator's answer, covering an item
that moved on evidence the operator did not supply (no `answered_client` on the
record, or a client that reported `automation: true`). A caller gating on it, on
`OPEN`, on `DECLINED` or on `HIDDEN` must read all four the same way: **the gate
is not released.** Only `ANSWERED:` releases one. Reading only `ANSWERED` is the
defect these terminals exist to narrow — the board's controls post a
caller-declared `answered_by` and nothing in the request separates a pointer
event from a synthesised one.

⚠️ `DECLINED` was added 2026-10-20 and is a behaviour change, not a rename: a
dismissed card used to arrive as `ANSWERED: declined (no answer given)`, so
every caller gating on `ANSWERED:` treated a decline as a release.

⚠️ **`ANSWERED:` is not proof the operator answered, and this arm does not claim
it is.** A Playwright/CDP-driven browser reports `navigator.webdriver === false`
(verified in-page 2026-09-26), so a scripted click stores `automation: false` and
prints `ANSWERED:` exactly as the operator's own click does. What is closed here
is the two decidable cases; a scripted browser click is **not** one of them, and
closing it needs something a scripted click cannot produce. The rule lives in
`answered-attribution.py`, which carries the full boundary — read it before
relying on this terminal.

**Why a manager polls rather than being sent to.** The asking session is the
item's `producer_id`, so it can read its own item back; no cross-session
SendMessage is involved. A browser button cannot send one, and neither can a
cron tick, so polling is the honest mechanism rather than a degraded one. The
cost is latency, and it is worth naming: the answer arrives on the manager's
next loop tick (~5 min for manager-loop, ~15 for fleet-loop), not instantly.

**Posting does not block.** The command returns as soon as the store has the
item. Nothing here waits for the operator.

Every field the producer owns is a declaration, so they are all flags: this
script never infers a dedup key, an interrupt class, or a liveness model from
the prose. The ones that would be silently wrong if guessed are defaulted rather
than inferred, and every default is visible in `--help`:

  --producer-id    defaults to $CLAUDE_CODE_SESSION_ID
  --liveness-ref   defaults to owner:<producer-id>
  --expires-at     defaults to now + $ATTENTION_ASK_TTL_HOURS (24)

⚠️ The `--liveness-ref` default is `owner:` and NOT `session:`, and the
difference decides whether the card survives at all rather than merely how it is
tagged: the store prunes an open item that asked (any mechanism but `ack`) whose
liveness subject is not live, and removes it from the history index too. A
`session:` default tied every card to the life of the session that posted it, so
a manager's card died with the manager — silently, after a `201`. See
`_producer_or_refuse` for the full account.

⚠️ Because the card now outlives its producer, it is bounded instead by
`--expires-at`, which is why that default exists: without it an `owner:` card
would stay on the board until something else closed it.

A spawned child is stripped of CLAUDE_CODE_SESSION_ID, so a missing producer id
is a real case rather than a bug, and it is refused rather than posted: an item
with no producer can never be polled back by anyone, so it would be a question
asked into a void.

`--closer` is the one declaration that is OPTIONAL at the CLI — but REQUIRED
whenever the closer repeats a card THIS session posted itself. It names the
`👤 You:` line this card answers, and it exists because a session that posts a
card and then ends its turn with the same ask on that line put ONE ask on the
board twice: the deliberate card declares a `dedup_key` slug while the hook's
echo derives sha256(sid:kind:detail), and those two keys can never collide.
Passing it writes <sid>.posted.json, which the hook's `Stop` branch and the
feed's `reclassify_idle` both read to decline the echo. Omitted, nothing is
recorded and the echo is raised exactly as before — so omitting it is correct
only when the closer asks something *else* or mints nothing.

⚠️ It holds ONE record per session, so a round that posts two cards overwrites
the first closer. And it does not apply to a relayed gate at all: the closer
there must be verb-free, so there is no ask for the record to match — whether or
not this session posted the card. See `commands/steps/needs-input.md`, the relay
bullet.

Run: python3 attention-ask.py post --dedup-key KEY --payload "..." [--option L]... [--closer "..."]
     python3 attention-ask.py post-batch --dedup-key KEY --task "..." [--task "..."]...
     python3 attention-ask.py poll ITEM_ID
"""

import argparse
import importlib.util
import json
import math
import os
import re
import ssl
import subprocess
import sys
import time
import urllib.error
import urllib.request
from datetime import datetime, timedelta, timezone

_HERE = os.path.dirname(os.path.abspath(__file__))
#: The `claude-wrapper` binary — the Go `manager-liveness` subcommand replaces the
#: former Python script. `CLAUDE_WRAPPER_BIN` is the test/host override.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(_HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


attribution = _load("answered_attribution", "answered-attribution.py")

STORE = os.environ.get("ATTENTION_STORE_URL", "http://localhost:18080").rstrip("/")

# Where a platform keeps its CA bundle when the interpreter knows of none.
# macOS, Debian/Ubuntu, and RHEL respectively.
CA_BUNDLE_PATHS = (
    "/etc/ssl/cert.pem",
    "/etc/ssl/certs/ca-certificates.crt",
    "/etc/pki/tls/certs/ca-bundle.crt",
)


def _ssl_context():
    """An SSL context that can verify a certificate, or None to keep the default.

    A python.org build ships no CA bundle, so `ssl.get_default_verify_paths()`
    returns None for both `cafile` and `capath` and `urllib` rejects every
    certificate before the request is sent:

        [SSL: CERTIFICATE_VERIFY_FAILED] unable to get local issuer certificate

    That reads as a bad server certificate and is not one — the chain validates
    under `curl` and `openssl s_client`, and the store answers normally once a
    bundle is supplied. This went unnoticed because every store this script had
    used was `http://localhost`, where no TLS is involved, so the first HTTPS
    store was also the first to fail.

    Resolution order, first hit wins: `$SSL_CERT_FILE` (the caller's explicit
    choice), then `certifi` when installed, then the platform bundle. A fix
    inside the script rather than a caller-side env var, because the next
    caller will not know to set one.

    Returns None when the interpreter's own default context actually loads
    roots, so `urlopen` keeps its default and a machine that was working is
    unchanged. Also None when no bundle is found anywhere: there is nothing to
    trust, and failing loudly beats silently trusting nothing.

    ⚠️ **"Loaded roots" is the test, never "a path is configured."** A bundle
    that exists but parses to zero certificates builds a context with no trust
    anchors; the original `CERTIFICATE_VERIFY_FAILED` then persists and the fix
    is a silent no-op, indistinguishable from the bug it was meant to cure. The
    same trap sits on the interpreter's own default: `get_default_verify_paths()`
    reports the **compiled-in** OpenSSL paths, not paths that were checked — a
    python.org macOS build names a `cert.pem` under its framework that does not
    exist until `Install Certificates.command` has run. So the default is probed
    by building it and counting its roots, and only a default that really trusts
    something is accepted. Each fallback candidate is validated the same way and
    a dud falls through to the next rather than being returned.
    """
    if _default_context_loads_roots():
        return None
    for cafile in _ca_bundle_candidates():
        if not os.path.exists(cafile):
            continue
        try:
            context = ssl.create_default_context(cafile=cafile)
        except OSError:
            continue
        if context.get_ca_certs():
            return context
    return None


def _default_context_loads_roots():
    """Whether the interpreter's own default context trusts any certificate.

    Probed rather than inferred from `get_default_verify_paths()`: that reports
    what OpenSSL was *compiled* to use, and a reported path may not exist.
    """
    try:
        context = ssl.create_default_context()
    except OSError:
        return False
    return bool(context.get_ca_certs())


def _ca_bundle_candidates():
    """The bundle paths to try, in the caller's order of intent."""
    env = os.environ.get("SSL_CERT_FILE") or ""
    if env:
        yield env
    try:
        import certifi

        yield certifi.where()
    except ImportError:
        pass
    yield from CA_BUNDLE_PATHS


# Bearer token for a store that requires authentication.
#
# Empty by default, so a local unauthenticated store behaves exactly as before.
# An in-cluster store answers 401 without it — and 401 reads to this script as
# "nothing was posted", which is the confusing failure this exists to remove.
# The token belongs to whoever runs the command: it is read from the
# environment and never written, logged or echoed.
TOKEN = os.environ.get("ATTENTION_STORE_TOKEN", "").strip()


def _headers(extra=None):
    """Request headers, carrying the bearer token when one is configured."""
    headers = dict(extra or {})
    if TOKEN:
        headers["Authorization"] = "Bearer " + TOKEN
    return headers


# The largest TTL this script will accept.
#
# ⚠️ An UPPER bound, and it is not belt-and-braces on the `isfinite` check below:
# `nan` and `inf` are caught there, but a large *finite* value is not. `1e30`
# passes every other guard and then raises `OverflowError` inside
# `timedelta(hours=...)` — uncaught, so the caller gets a bare traceback and exit
# `1`, which is this script's *store failed* code. That is the same failure the
# helper exists to prevent, one bound short. A year is far past any ask's useful
# life and sits well inside `timedelta`'s range.
MAX_ASK_TTL_HOURS = 24 * 365


class _ConfigRefused(Exception):
    """A malformed environment value, refused where a caller can report it.

    ⚠️ An exception rather than a `SystemExit`, and the distinction is the whole
    point: a refusal has to reach the arm that owns `out` so it can print
    `REFUSED:` and return `2` like every other refusal in this file. Exiting from
    the helper instead would put the message on stderr and the code at `1` —
    which is this script's *store failed* code, so a bad argument would read as a
    dead store to anything branching on the documented tokens.
    """


def _positive_float_env(name, default):
    """Read a POSITIVE, FINITE float from the env; unset OR empty means `default`.

    ⚠️ Empty is the case this exists for, and it is not hypothetical. `VAR= cmd`
    is exactly what an unset shell variable expands to, and a bare
    `ATTENTION_ASK_TTL_HOURS=` used to raise ValueError before any subcommand
    dispatched, taking down `poll`, which never reads the TTL at all. The script
    already treats an empty value as absent one layer down
    (`_expires_at_or_default` guards with `if args.expires_at`); this is the same
    rule at the layer that reads the environment.

    ⚠️ A value that is present but unusable is REFUSED by name rather than
    silently defaulted: a typo'd bound is a real misconfiguration, and this is the
    place it can be named.

    ⚠️ It raises `_ConfigRefused`, which `_post_and_report` reports — it is NOT a
    `SystemExit` from here, which is what an earlier revision of this helper did.
    That shape wrote the message to stderr and exited 1, breaking the file's own
    convention: every other refusal prints `REFUSED:` to `out` and returns 2, and
    `1` is this script's store-failed code. A caller branching on the stdout token
    the docs teach saw nothing and read a bad argument as a dead store.

    ⚠️ And the environment is read on the POSTING path, not at import — see
    `DEFAULT_ASK_TTL_HOURS`. Only `post` and `post-batch` reach this, so a bad
    value cannot take down `poll`.

    ⚠️ `nan`, `inf` and `<= 0` are refused alongside the unparseable, and each is
    a distinct defect rather than a tidiness check. `float("nan")` and
    `float("inf")` PARSE, so a bare `except ValueError` lets them through to fail
    in a different function: `timedelta(hours=nan)` raises ValueError and
    `timedelta(hours=inf)` raises OverflowError, neither caught on the post path —
    exactly the bare traceback this helper exists to prevent. And a non-positive
    TTL is worse than a crash: `ATTENTION_ASK_TTL_HOURS=0` yields an `expires_at`
    of *now*, which the store removes on the first read, recreating this change's
    own defect — a `201` on the producer's side and nothing on the board — from
    one env-var misconfiguration.
    """
    raw = os.environ.get(name, "").strip()
    if not raw:
        return default
    try:
        value = float(raw)
    except ValueError:
        value = None
    if value is None or not math.isfinite(value) or value <= 0 or value > MAX_ASK_TTL_HOURS:
        raise _ConfigRefused(
            f"{name}={raw!r} is not a number in (0, {MAX_ASK_TTL_HOURS}]. Unset it "
            f"to use the default ({default}), or give a value in that range."
        )
    return value


# Local store; a hung one must cost a clear failure, never a stalled loop tick.
#
# ⚠️ 10 s, and the raise is measured rather than defensive. The store's create
# path is O(items): `Push` walks the whole items bucket on every push, and it
# queues behind the read path on one BoltDB write lock
# (`attention-controller` `pkg/attention-store-impl.go:1845`; 38,194 items when
# this was measured). Measured 2026-10-12: 0.10–0.19 s idle, 0.42–1.11 s under 6
# concurrent readers, 2.26 s peak under 20 — under 1.5x headroom at the old 3 s,
# and a gate lost to a timeout is worse than a gate that arrives late. 10 s is
# the value two siblings already use (`attention-card-lookup.py`,
# the retired answered-card watcher).
#
# ⚠️ The repo therefore reads this variable with TWO defaults, and that is stated
# rather than hidden — it is the condition the note below sets. `attention-answer.py`,
# `pod-attention.py`, the delivery arm, `who-needs-me.py` and
# `notify-gate.py` still take 3 s, and unifying the policy is its own change.
# `post` is the deliberate exception: it raises a gate the OPERATOR answers, so it
# is the one call where paying latency beats losing the card.
#
# ⚠️ Deliberately left as the bare `float(...)` form rather than routed through
# `_positive_float_env`, and that is a scope decision, not an oversight: the same
# variable is read the same bare way by `pod-attention.py` and the retired answered-card watcher,
# so hardening one of the three would leave the repo reading one env var two
# different ways with nothing saying which was intended. Hardening all three
# belongs in its own change.
STORE_TIMEOUT = float(os.environ.get("ATTENTION_STORE_TIMEOUT", "10"))

# How long a posted ask stays on the board before it expires. ⚠️ This exists
# because the `owner:` liveness default makes a card outlive the session that
# posted it, and `OwnerLivenessModel` probes NOTHING — so without a bound an
# unanswered card would stay until something else closed it and the board would
# only grow. The store enforces the field: `attention-controller` PR #95
# (`feat/expires-at-enforcement`, merged 2026-10-06) removes an item past its
# deadline on the read path, so this default is what that enforcement acts on.
#
# ⚠️ **Requires attention-controller ≥ `v0.42.0`**, which carries both features
# this default depends on — `owner:` (`feat/owner-liveness`, PR #94) and the
# `expires_at` enforcement (PR #95). Against an older store `owner` is absent
# from `AvailableLivenessModels` and the push is rejected with a 400 naming the
# field, so the default `post` path fails outright rather than degrading; that is
# a version mismatch, not a bad declaration.
#
# ⚠️ It is NOT reported as one, and this says so rather than claiming otherwise:
# the 400 surfaces through the generic `except urllib.error.HTTPError` as
# `FAILED: store returned 400 for the push -- <detail>` with exit 1, which is
# byte-identical to a dead store, a 500, or any other rejection. The store's own
# detail names the offending field, so the cause is readable — but a caller
# branching on exit codes cannot tell a version mismatch from an outage, and a
# retry loop keyed on 1 would retry a request that can never succeed. Giving it a
# distinct token is a real improvement and belongs with whoever owns the retry
# policy, not folded in here. Same floor convention as
# `commands/attention-next.md`'s attempt-endpoint note.
#
# ⚠️ A LITERAL, and deliberately NOT read from the environment here. Resolving
# `$ATTENTION_ASK_TTL_HOURS` at import meant a set-but-invalid value raised
# SystemExit before any subcommand dispatched — including `poll`, which never
# reads the TTL at all. That is the very failure `_positive_float_env` exists to
# prevent, and closing only the empty case left the other half open. The env is
# read where it is used (`_ask_ttl_hours`), so a refusal lands on the two arms
# that actually post. It also makes this constant env-independent, which is what
# lets a test pin the documented 24 without failing on the very host the knob
# exists for.
DEFAULT_ASK_TTL_HOURS = 24


def _ask_ttl_hours():
    """The TTL to apply: `$ATTENTION_ASK_TTL_HOURS` when set, else the default.

    Kept a function so the environment is read on the posting path rather than at
    import — see `DEFAULT_ASK_TTL_HOURS`.
    """
    return _positive_float_env("ATTENTION_ASK_TTL_HOURS", DEFAULT_ASK_TTL_HOURS)

# A store item id is the store's own: 32 lowercase hex characters, hex over 16
# random bytes (`attention-controller`, `pkg/item-id-generator.go`). `post`
# prints it on its `ITEM_ID:` line, and that line is the only place a pollable id
# comes from. Everything else that reaches `poll` is a different kind of id, and
# until this guard existed the difference was invisible: an 8-char id — a store
# id truncated by hand, or the `open-items` ledger's own display id — went to the
# store, 404'd, and printed `FAILED: no such item <id>`, which a manager read as
# the card being gone. Measured 2026-10-03 at tick 127 of the Manager Layer loop:
# a live card was recorded absent, and the false finding reached the goal page.
# Refusing the shape here is what lets the message name the mistake; the 404
# cannot, because by then both cases are one.
STORE_ITEM_ID_LEN = 32
_HEX_DIGITS = frozenset("0123456789abcdef")


def is_store_item_id(candidate):
    """Whether `candidate` has the shape the store mints for an item id.

    Shape only: this asks whether the string *could* be one of the store's ids,
    never whether the store holds it. A well-formed id that is unknown is a
    genuine absence, and still reaches the store to be told so.
    """
    return len(candidate) == STORE_ITEM_ID_LEN and all(c in _HEX_DIGITS for c in candidate)


# The answer mechanism this script posts by default. It asks questions, so
# `message` is the default.
MECHANISM = "message"

# The mechanisms a caller may select with `--mechanism`.
#
# ⚠️ **`permission` is deliberately absent, and the omission is the rule rather
# than an unfinished enum.** A `permission` item is approve-shaped: its verdict
# is `decision`, it carries no options, and the release path reads `resolved_by`
# — a field only an ARM writes, never the board (`attention-answer.py` records
# why, and `attention-store-impl.go` permits the arm's second write for exactly
# this class). A poster that minted one here would be creating a gate whose
# Allow/Deny the operator can click and which releases nothing, which is the
# defect this script must not be able to express.
#
# `ack` IS offered because it is the honest shape for a card that reports a
# condition and asks nothing: it renders no input field and no Allow/Deny, so it
# cannot offer an action it does not have. The re-registered-park arm uses it for
# a session parked on a native permission modal — the modal is answerable only in
# that session's pane, so a card there must say so and offer no field.
POSTABLE_MECHANISMS = (MECHANISM, "ack")


# The producer kinds the store accepts. It validates this field against a closed
# enum and rejects anything else with a `400` naming the field, so an invented
# value costs a round trip and still does not tell the caller what the valid set
# is — the failure reads as a store fault rather than a bad argument. Pinning the
# enum here lets argparse reject it before the request is sent, and list the
# accepted values in `--help`.
PRODUCER_KINDS = ("session", "manager", "agent", "cron", "dark-factory")
# The three levels the store's schema declares for `risk`. It is a producer
# declaration, stored unchanged; the board may render HIGHER than it and never
# lower, so a poster that under-declares still cannot make a destructive card
# render green. See [[Attention Item Schema]] § Fields.
RISKS = ("routine", "decision", "risk")


def resolved_session_id(environ=None):
    """The session id of whoever is running this arm, or "".

    Claude Code exports CLAUDE_CODE_SESSION_ID into any Bash a session runs, so
    the asker is resolvable here without the caller passing a flag. "" is a real
    case (a spawned child is deliberately stripped of it) and is refused by the
    caller rather than papered over.
    """
    return (os.environ if environ is None else environ).get("CLAUDE_CODE_SESSION_ID", "")


# Resolved exactly as `attention-log.py` resolves it, so the record lands where the
# hook's `Stop` branch looks for it. A mismatch here would be silent: the hook would
# simply never find the record and the echo would return, with nothing to see.
STATE_DIR = os.environ.get("ATTENTION_STATE_DIR") or os.path.expanduser(
    "~/.claude/state/attention")


def record_posted_closer(producer_id, closer, dedup_key, item_id=None):
    """Name the closer line this card corresponds to, for the hook's `Stop` branch.

    A session that posts a card and then ends its turn with the same ask on its
    `👤 You:` line used to produce TWO store items: this card, whose `dedup_key` is
    the declared slug, and the hook's echo, whose key is a derived sha256 of
    `sid:kind:detail`. Those keys can never collide, so the store's key-based
    suppression had nothing to match on and the board carried one ask twice —
    measured 2026-10-02, cards `d393d3e9…` and `3d9263ae…`, one session, two cards,
    one question.

    Writing the closer here is what supplies the identity the hook cannot derive:
    `attention-log.py`'s `Stop` branch reads `<sid>.posted.json` and declines to
    mint the echo when its closer matches.

    Best-effort by design. This is a local hint, not part of the question: if it
    cannot be written the card is still posted, and the hook falls back to today's
    behaviour rather than to a wrong suppression.
    """
    # `closer` arrives as a Mock under the test suite's `mock.Mock(**defaults)`
    # args, and a Mock is TRUTHY — so the type check, not just the emptiness
    # check, is what keeps the suite from writing into the real state dir.
    if not isinstance(closer, str) or not closer:
        return
    # Written under BOTH the producer id and this session's own id when they
    # differ. The hook keys the record by its `session_id` and the feed keys it by
    # the store item's `producer_id`; those agree only while `--producer-id` is
    # left to its default, so an explicit producer id would otherwise write the
    # record where nothing looks. The miss is silent — the echo just returns —
    # which is why both keys are written rather than one being chosen.
    for key in {producer_id, resolved_session_id()} - {""}:
        path = os.path.join(STATE_DIR, f"{key}.posted.json")
        # pid-suffixed: a fixed `.tmp` per session id lets two concurrent posts
        # interleave, and a crash between write and replace orphans it.
        tmp = f"{path}.{os.getpid()}.tmp"
        try:
            os.makedirs(STATE_DIR, exist_ok=True)
            with open(tmp, "w", encoding="utf-8") as f:
                rec = {"closer": closer, "dedup_key": dedup_key, "ts": time.time()}
                # The posted card's store id, so the hook can suppress a closer
                # that NAMES the card by id (a `pick — card <prefix>…` line), not
                # only one that repeats its text. Omitted when unknown so an older
                # caller / a failed post degrades the hook to today's text match.
                if item_id:
                    rec["item_id"] = item_id
                json.dump(rec, f)
            os.replace(tmp, path)
        except Exception:
            try:
                os.remove(tmp)
            except OSError:
                pass


# ── The manager-first carriers ──────────────────────────────────────────────
#
# Three per-worker records live in STATE_DIR beside `<sid>.posted.json`:
#
#   <sid>.asked.json    written by `post` when it refuses and routes a question
#   <sid>.answer.json   written by `decline` (a manager's answer or decline)
#   <sid>.decline.json  written by `decline --declined`
#
# They are keyed by the WORKER's session id, never the manager's, because the
# gate reads them on the worker's next post. The worker's own post writes the
# asked-at stamp; a manager writes the answer. Two writers, one key — which is
# what makes (b) and (d) decidable at post time without asking the manager.
#
# ⚠️ `answered` and `declined` are both written to `<sid>.answer.json`. Condition
# (d) is "the round elapsed AND no answer landed", so an answer must suppress it
# exactly as a decline does — reading only `<sid>.decline.json` would let a late
# answer produce a duplicate operator card.
ASKED_SUFFIX = ".asked.json"
ANSWER_SUFFIX = ".answer.json"
DECLINE_SUFFIX = ".decline.json"


def _carrier_path(producer_id, suffix):
    return os.path.join(STATE_DIR, f"{producer_id}{suffix}")


def _write_carrier(producer_id, suffix, record):
    """Write one carrier atomically. Best-effort: returns False, never raises.

    Mirrors `record_posted_closer`'s write — pid-suffixed temp then `os.replace`
    — so a concurrent post cannot interleave and a crash cannot orphan a temp
    under a fixed name.
    """
    if not isinstance(producer_id, str) or not producer_id:
        return False
    path = _carrier_path(producer_id, suffix)
    tmp = f"{path}.{os.getpid()}.tmp"
    try:
        os.makedirs(STATE_DIR, exist_ok=True)
        with open(tmp, "w", encoding="utf-8") as f:
            json.dump(record, f)
        os.replace(tmp, path)
        return True
    except Exception:
        try:
            os.remove(tmp)
        except OSError:
            pass
        return False


def read_carrier(producer_id, suffix):
    """The carrier's record, or `None` when it is absent or unreadable.

    ⚠️ `None` is "no record", which the gate must treat as UNKNOWN, not as a
    verdict — an unreadable file and a missing one are the same answer here
    because neither licenses a post.
    """
    if not isinstance(producer_id, str) or not producer_id:
        return None
    try:
        with open(_carrier_path(producer_id, suffix), encoding="utf-8") as f:
            record = json.load(f)
    except (OSError, ValueError):
        return None
    return record if isinstance(record, dict) else None


def record_asked(producer_id, dedup_key, manager_session_id, round_seconds):
    """Stamp that ONE question was routed to a manager, for condition (d).

    ⚠️ Keyed by `dedup_key`, not a single slot per worker. A worker can have
    several questions in flight (a denial card and the close ask are two); with
    one slot each refusal overwrote the other's record, so neither ever
    accumulated a full round and condition (d) was unreachable — the worker
    re-refused and re-delivered forever.
    """
    record = read_carrier(producer_id, ASKED_SUFFIX) or {}
    questions = record.get("questions")
    if not isinstance(questions, dict):
        questions = {}
    questions[dedup_key] = {
        "manager_session_id": manager_session_id,
        "round_seconds": round_seconds,
        "asked_at": time.time(),
    }
    return _write_carrier(producer_id, ASKED_SUFFIX, {"questions": questions})


def record_answer(producer_id, dedup_key, verdict, reason=""):
    """Record that a manager answered (`answered`) or refused (`declined`).

    ⚠️ Keyed by `dedup_key`, exactly as `record_asked` is. A single slot per
    worker let two in-flight questions overwrite each other's answer, so one
    question lost its decline (condition (b) never fired) and a later post
    could mint a duplicate operator card.
    """
    record = read_carrier(producer_id, ANSWER_SUFFIX) or {}
    answers = record.get("answers")
    if not isinstance(answers, dict):
        answers = {}
    answers[dedup_key] = {
        "verdict": verdict,
        "reason": reason,
        "answered_at": time.time(),
    }
    return _write_carrier(producer_id, ANSWER_SUFFIX, {"answers": answers})


def cmd_decline(args, out=sys.stdout):
    """A manager records that it declined — or answered — a worker's question.

    Run by the manager, not the worker. Writes `<worker>.answer.json` always and
    `<worker>.decline.json` when `--declined`, which are the two carriers `post`
    reads for conditions (b) and (d).

    ⚠️ This is the only producer of those files. `attention-answer.py` cannot
    serve: it writes only after a store item is answered, and a refusal creates
    no item.
    """
    worker = (getattr(args, "worker", "") or "").strip()
    if not worker:
        print(
            "REFUSED: --worker is required — the session id of the worker whose "
            "question you are answering.", file=out)
        return 2
    if "/" in worker or "\\" in worker or ".." in worker:
        # The id becomes a filename under STATE_DIR; a path would escape it.
        print(
            "REFUSED: --worker must be a session id, not a path.", file=out)
        return 2
    dedup_key = (getattr(args, "dedup_key", "") or "").strip()
    if not dedup_key:
        print(
            "REFUSED: --dedup-key is required — it ties this answer to the "
            "question that was routed, so a later post can match it.", file=out)
        return 2
    declined = bool(getattr(args, "declined", False))
    reason = getattr(args, "reason", "") or ""
    verdict = "declined" if declined else "answered"
    wrote_answer = record_answer(worker, dedup_key, verdict, reason)
    wrote_decline = True
    if declined:
        wrote_decline = _write_carrier(worker, DECLINE_SUFFIX, {
            "dedup_key": dedup_key,
            "reason": reason,
            "declined_at": time.time(),
        })
    if not (wrote_answer and wrote_decline):
        # Loud rather than silent: a manager that believes it declined and did
        # not leaves the worker refused forever, which is the lost-question
        # state this whole mechanism exists to prevent.
        print(f"FAILED: could not write the carrier under {STATE_DIR}", file=out)
        return 1
    print(f"RECORDED: {verdict} for {worker} ({dedup_key})", file=out)
    return 0


# ── The manager-first gate ──────────────────────────────────────────────────
#
# Operator ruling 2026-11-28: a session posts its own operator card only when
#   (a) the gate is operator-only by form,
#   (b) the manager above declined,
#   (c) no manager above is live, or
#   (d) the manager above did not answer within one of its own rounds.
# Every other post is refused and delivered to that manager.
#
# ⚠️ The decision is a PURE function and every input is resolved by a thin
# wrapper below. That split is deliberate: the branches are what a test must
# pin, and a test that has to fake subprocess calls pins the plumbing instead of
# the rule.

FLEET_SUBJECT = "Fleet Manager"
FLEET_BRANCH = "fleet"
DEFAULT_ROUND_SECONDS = 900
# States in which the fleet rung is genuinely unowned. `--branch fleet` skips the
# page test, so a missing record is `UNARMED` at exit 0 — a real fact, not an
# unknown. Every other state (OK / WORKING / IDLE / STALE / LAPSED / SLEEPING)
# is a manager that exists, so it does NOT licence (c).
FLEET_UNOWNED = ("UNARMED", "STOPPED", "EXITED")
FLEET_UNKNOWN = ("INVALID",)


#: The dedup-key prefix an approve-run card carries — `attention-controller`
#: `cmd/approve-run` builds `command-approval:<key>`. It is what proves the cited
#: card came from the approve-run helper rather than from another approve-class
#: card, and it is the first thing the decline verifier checks.
APPROVE_DEDUP_PREFIX = "command-approval:"

#: The `target` prefixes that mean MANAGER tier. `attention-controller` PR #418
#: splits a manager decline from the operator's on exactly this field, and its own
#: body records why: `answered_by` / `resolved_by` carry the answerer's identity
#: (`supervisor:gate-answerer`) and the answering session id, not the kinded
#: subject, so neither can say which tier the card was aimed at.
MANAGER_TARGET_PREFIXES = ("goal:", "topic:", "fleet")

#: An answer whose value starts here RELEASES the command. `cmd/approve-run`'s
#: `verdict()` is the authority; this mirrors it narrowly for the decline check.
RELEASING_ANSWER_PREFIX = "run it"

#: The `decision` value that means declined. `attention-answer.py`'s vocabulary is
#: `DECISIONS = ("allow", "deny")`, and it writes the value into the card's
#: `decision` field rather than into `answer`.
DECLINING_DECISION = "deny"


def manager_decline_verdict(card, producer_id, dedup_key):
    """`(declined, refusal)` for a cited approve card, from its stored record.

    Pure: the caller fetches, this decides. `(True, "")` only when the card is a
    real store item, approve-class, manager-tier, NOT released, and **bound to
    this post** — every other shape returns `(False, <clause naming the check>)`.

    ⚠️ The binding is load-bearing, not decoration. Without it a worker that once
    held a single genuine `DECLINED (manager): <id>` could pass that same id on
    every later post and lift the gate each time — the id would be verified as
    real while the guarantee it was verified FOR (this decline, this question)
    was not. So the cited card must be the posting worker's own
    (`producer_id`) and must answer the same question (`dedup_key`), which is
    why a re-post reuses the approve card's own key.

    ⚠️ Fail closed on every branch. A worker passes this id as a string it typed,
    so an unverified input would let any worker skip its manager by naming a card
    it holds no decline for — the provenance hole `cmd_decline`'s docstring exists
    to close ("This is the only producer of those files"). Unknown is not consent:
    an absent field, an unreadable record and a non-item id all refuse.
    """
    if not isinstance(card, dict) or not card.get("item_id"):
        return False, "the cited card did not resolve in the store"
    item_id = card.get("item_id")
    key = str(card.get("dedup_key") or "")
    if not key.startswith(APPROVE_DEDUP_PREFIX):
        return False, (
            f"card {item_id} is not approve-class: its dedup_key does not start "
            f"{APPROVE_DEDUP_PREFIX!r}")
    target = str(card.get("target") or "")
    if not target.startswith(MANAGER_TARGET_PREFIXES):
        return False, (
            f"card {item_id} is not manager-tier: its target is {target[:40]!r}, "
            "which is not goal:/topic:/fleet")
    if not producer_id or not dedup_key:
        return False, (
            f"card {item_id} cannot be bound: the post names no producer or no "
            "dedup key to bind it to")
    owner = str(card.get("producer_id") or "")
    if owner != producer_id:
        return False, (
            f"card {item_id} belongs to another producer ({owner[:20]!r}), not "
            "the session citing it")
    if key != dedup_key:
        return False, (
            f"card {item_id} answers a different question: its dedup_key is "
            f"{key[:40]!r}, not {dedup_key[:40]!r}")
    answer = card.get("answer") if isinstance(card.get("answer"), dict) else {}
    kind = str(answer.get("kind") or "")
    value = str(answer.get("value") or "")
    decision = str(card.get("decision") or "")
    # ⚠️ The verdict is stored in ONE OF TWO FIELDS, and both must be read.
    # `attention-answer.py` writes `--decision allow|deny` into `decision` and
    # `--decision 'run it'` (an option label) into `answer: {kind, value}` —
    # measured 2026-12-06 on the fixed script (v0.407.3, `DECISIONS =
    # ("allow", "deny")`). Reading only `answer` would refuse every `--decision
    # deny` card, which is the shape a manager's decline actually takes.
    if decision:
        if decision != DECLINING_DECISION:
            return False, (
                f"card {item_id} was decided {decision!r}, not denied: only "
                f"{DECLINING_DECISION!r} is a manager decline")
    # ⚠️ A card can sit `closed` with NO answer recorded — that is a CLEAR
    # (filed elsewhere / settled), not a decline. `attention-card-lookup.py`
    # draws the same distinction: "a card can sit in `closed` with no answer
    # recorded … treating that as an answer would let it outrank a real one".
    # An absent answer is therefore UNKNOWN, and unknown never licences the
    # bypass. `skip` is a decline and carries a `kind` with no value, so this
    # tests for an ABSENT answer, not for an empty one.
    elif not kind and not value:
        return False, (
            f"card {item_id} carries no recorded answer: a cleared or unanswered "
            "card is not a manager decline")
    if value.startswith(RELEASING_ANSWER_PREFIX):
        return False, (
            f"card {item_id} was approved, not declined: its stored answer "
            f"releases ({RELEASING_ANSWER_PREFIX!r})")
    # ⚠️ WHO answered, not only what — and the discriminator is `resolved_by`,
    # not the answerer's name. Measured over the last 5,000 store items: all 331
    # operator answers carry `answered_by: attention-board` and NO `resolved_by`,
    # while every manager answer carries a `resolved_by` naming the answering
    # manager session. Keying on the name would be too narrow — it misses any
    # operator surface that is not the board — whereas an absent `resolved_by` is
    # the operator's own arm by construction, the same field the permission arm
    # requires before it releases a gate. Re-posting an operator decline would
    # ask the same question twice and bypass the 2 h `withinDeclineCooldown`.
    if not str(card.get("resolved_by") or ""):
        return False, (
            f"card {item_id} carries no resolved_by: an operator answer, not a "
            "manager one — an operator decline keeps its cooldown and is not "
            "re-posted")
    return True, ""


def manager_first_verdict(*, is_worker, operator_only, declined, answered,
                          asked_at, round_seconds, now, tier, manager_sid,
                          fleet_state):
    """`(accept, reason)` for one post. Pure — no IO, no clock read.

    `accept=False` means refuse and route; `reason` names the cause and is what
    the caller prints and delivers.

    ⚠️ UNKNOWN NEVER LICENCES A POST. An unreadable tier, an unreadable fleet
    state and a missing record all refuse — and a refusal always delivers, so
    being wrong here costs a routed question, never a lost one.
    """
    if not is_worker:
        return True, "not-a-worker"
    if operator_only:
        return True, "operator-only-by-form"
    if declined:
        return True, "manager-declined"

    # (c) no manager above is live.
    if tier == "fleet" and fleet_state in FLEET_UNOWNED:
        return True, "no-manager-live"

    # Unknown is not absence: it does not licence a post.
    if tier in (None, "unknown"):
        return False, "manager-unknown"
    if tier == "fleet" and (fleet_state is None or fleet_state in FLEET_UNKNOWN):
        return False, "manager-liveness-unknown"

    # (d) a manager exists but did not answer within one of its rounds.
    if asked_at is not None:
        if answered:
            return False, "manager-answered"
        if (now - asked_at) >= (round_seconds or DEFAULT_ROUND_SECONDS):
            return True, "manager-silent-one-round"
        return False, "manager-asked-not-yet-a-round"

    # A live manager exists and has not been asked yet.
    return False, f"manager-live:{tier or 'unknown'}"


def _scripts_dir():
    return os.path.dirname(os.path.abspath(__file__))


def _run_script(name, argv, timeout=20):
    """Run a sibling script; its stdout, or None on any failure."""
    try:
        proc = subprocess.run(
            [sys.executable, os.path.join(_scripts_dir(), name)] + list(argv),
            capture_output=True, text=True, timeout=timeout)
    except (OSError, subprocess.SubprocessError):
        return None
    return proc.stdout if proc.returncode == 0 else None


def _read_json_file(path):
    try:
        with open(path, encoding="utf-8") as f:
            return json.load(f)
    except (OSError, ValueError):
        return None


def is_worker_poster(producer_id, guard=None):
    """True only on a POSITIVE worker identification.

    ⚠️ Never `not is_manager_session(...)`: that function returns False for a
    missing registry entry *and* for any error, so its boolean would gate a
    manager's own `post-batch` approval card — the exact card the exemption
    exists to protect. Here a missing entry, an unloadable guard and any error
    all mean "do not gate".
    """
    guard = guard if guard is not None else manager_guard()
    if guard is None:
        return False
    try:
        entry = guard.registry_entry(producer_id)
    except Exception:
        return False
    if not entry:
        return False
    try:
        topics, goals = guard.vault_page_names()
        return guard.manager_arm(entry, topics, goals) is None
    except Exception:
        return False


def _self_goals(producer_id):
    out = _run_script("session-scope.py", ["--self", producer_id, "--json"])
    if not out:
        return []
    try:
        data = json.loads(out)
    except ValueError:
        return []
    goals = data.get("self_goals") if isinstance(data, dict) else None
    if not isinstance(goals, list):
        return []
    return [g for g in goals if isinstance(g, str) and g]


def _keeper(goals, vault):
    """`(tier, manager_sid)` from `owner.py --keeper`, or `(None, "")`.

    ⚠️ EVERY goal the session declares is passed: `keeper_detail()` walks the
    list in order, so a worker whose first goal has no live manager but whose
    second does would otherwise read as `fleet` — and the fleet rung's unowned
    state would then licence the post, bypassing a live manager on incomplete
    input.

    ⚠️ `cannot-tell` is UNKNOWN, not a tier. `owner.py` prints it on line 1 when
    the rung that stopped the walk could not be measured, and field 3 carries
    the literal `NONE` when that rung records no session. Reading either as a
    real keeper makes the refusal name a manager that cannot be addressed, so
    the worker could never post at all. Both degrade to `(None, "")`, which
    sends the caller to the fleet rung.
    """
    argv = ["--keeper", "--vault", vault]
    for goal in goals:
        argv += ["--goal", goal]
    out = _run_script("owner.py", argv)
    if not out:
        return None, ""
    lines = [ln for ln in out.splitlines() if ln.strip()]
    tier = lines[0].strip() if lines else ""
    if tier == "cannot-tell":
        # ⚠️ UNKNOWN, and it must NOT degrade to the fleet rung. The rung that
        # stopped the walk could not be measured, so a live manager may well
        # exist above this row; degrading would let the fleet rung's unowned
        # state licence (c) on an unmeasurable manager — the exact inversion
        # `manager_first_verdict`'s "unknown never licences" forbids. The
        # caller's delivery fallback keeps this from bricking the worker.
        return "unknown", ""
    if tier not in ("goal", "topic", "fleet"):
        return None, ""
    sid = ""
    if len(lines) > 1:
        fields = lines[1].split("\t")
        if len(fields) >= 4:
            sid = fields[3].strip()
    if sid in ("NONE", "-", ""):
        return (tier, "") if tier == "fleet" else (None, "")
    return tier, sid


def _fleet_state():
    """The fleet rung's state, or None when unreadable (which is unknown)."""
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "manager-liveness",
             "--state", "--subject", FLEET_SUBJECT, "--branch", FLEET_BRANCH],
            capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.SubprocessError):
        return None
    if proc.returncode != 0:
        return None
    out = proc.stdout or ""
    if not out.strip():
        return None
    return out.split("\t")[0].strip() or None


def _worker_manager_dir():
    """The worker-manager registration dir — the same resolution as its writer.

    ⚠️ `gate-owner-filter.py`'s `WORKER_MANAGER_DIR` reads the same two
    overrides. A writer pointed at one directory while a reader reads another is
    a silent no-op, and the scripted E2E drives this path through
    `SUPERVISOR_WORKER_MANAGER_DIR`, so ignoring it makes that fixture inert.
    """
    return os.path.expanduser(
        os.environ.get("SUPERVISOR_WORKER_MANAGER_DIR")
        or os.environ.get("WORKER_MANAGER_STATE_DIR")
        or "~/.claude/state/worker-manager")


def _obsidian_root():
    """The Obsidian root — `OBSIDIAN_DIR`, as `manager-menu-guard.py` resolves it."""
    return os.path.expanduser(os.environ.get("OBSIDIAN_DIR", "~/Documents/Obsidian"))


def resolve_vault(producer_id, goals, explicit=""):
    """The vault root, in the plan's order; "" when nothing resolves.

    `--vault` → the worker-manager registration's `vault` → the configured vault
    holding one of `self_goals` → cwd.

    ⚠️ Never `SUPERVISOR_VAULTS_ROOT`: that is the *parent* of vaults, and
    `owner.py --keeper` joins `<vault>/24 Goals`, so the parent resolves nothing
    and answers `fleet` for every session.
    """
    if explicit and os.path.isdir(explicit):
        return explicit
    reg = _read_json_file(os.path.join(_worker_manager_dir(), f"{producer_id}.json"))
    name = reg.get("vault") if isinstance(reg, dict) else None
    if isinstance(name, str) and name:
        candidate = os.path.join(_obsidian_root(), name)
        if os.path.isdir(candidate):
            return candidate
    root = _obsidian_root()
    try:
        for entry in sorted(os.listdir(root)):
            path = os.path.join(root, entry)
            if not os.path.isdir(path):
                continue
            for goal in goals:
                if os.path.isfile(os.path.join(path, "24 Goals", goal + ".md")):
                    return path
    except OSError:
        pass
    return os.getcwd()


def operator_only_by_form(args, payload):
    """Condition (a): is this card one only the operator may answer?

    Two hooks, both derived rather than declared:
      * a `--closer` beginning `approve:` — the consent channel for an
        irreversible action, and the only marker `post` carries
        (`--interrupt-class` defaults to `pick` and the payload is free text).
      * `permission-tier.py`'s own return shape: `tier == "operator"` **with a
        concrete form**. `form == "unverifiable"` is deliberately NOT a match —
        that classifier reads an unreadable payload as `operator`, so accepting
        it would route every prose question to the operator and refuse every
        benign denial: the gate inverted.
    """
    closer = getattr(args, "closer", "") or ""
    if closer.strip().lower().startswith("approve:"):
        return True
    try:
        spec = importlib.util.spec_from_file_location(
            "permission_tier", os.path.join(_scripts_dir(), "permission-tier.py"))
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        # `capped=False`: this payload is the producer's own, handed straight to `post` — no
        # store has copied or truncated it, so the store-cap refusal would fire on length alone
        # (measured 2026-12-06: a 2500-character ask refused as "truncated at the store cap").
        verdict = module.tier_for_payload(payload, capped=False)
    except Exception:
        return False
    if not isinstance(verdict, dict):
        return False
    return (verdict.get("tier") == "operator"
            and verdict.get("form") not in (None, "unverifiable"))


def keeper_tag(tier, manager_sid, fleet_state):
    """The `context` stamp that makes the gate's decision auditable later.

    `keeper=<tier>/<sid>/<loop> tier=<operator|manager>` — without it the store
    cannot say whether a manager was live at post time, and any absence claim
    about "while a manager above was live" returns zero for the wrong reason.
    """
    loop = fleet_state or ""
    parts = [f"keeper={tier or 'unknown'}/{manager_sid or '-'}/{loop or '-'}"]
    parts.append("tier=manager" if tier in ("goal", "topic", "fleet") else "tier=operator")
    return " ".join(parts)


def manager_first_inputs(producer_id, dedup_key, explicit_vault="", operator_only=False,
                         manager_declined=False):
    """Resolve every input `manager_first_verdict` needs, then decide.

    `manager_declined` is the STORE-VERIFIED decline a caller passes after
    `manager_decline_verdict` accepted the card it cited. It is ORed with the
    carrier-derived answer, never substituted for it: a manager that declined an
    approve card writes no `.answer.json` (only `cmd_decline` writes those, and it
    never sees an approve card), so without this input condition (b) is
    unreachable for the one card class the split exists for.

    Returns `(accept, reason, manager_sid, round_seconds, keeper_tag)`.
    """
    if not is_worker_poster(producer_id):
        return True, "not-a-worker", "", DEFAULT_ROUND_SECONDS, ""
    goals = _self_goals(producer_id)
    vault = resolve_vault(producer_id, goals, explicit_vault)
    tier, manager_sid = (None, "")
    if goals and vault:
        tier, manager_sid = _keeper(goals, vault)
    if tier is None and vault:
        # No goal, or the vault resolved but the keeper did not: the fleet rung
        # still answers, so probe it rather than falling to "unknown", which
        # would refuse every repo-cwd worker.
        tier = "fleet"
    fleet_state = _fleet_state() if tier == "fleet" else None
    asked = read_carrier(producer_id, ASKED_SUFFIX) or {}
    questions = asked.get("questions") if isinstance(asked.get("questions"), dict) else {}
    entry = questions.get(dedup_key) if isinstance(questions.get(dedup_key), dict) else None
    answer_record = read_carrier(producer_id, ANSWER_SUFFIX) or {}
    answers = (answer_record.get("answers")
               if isinstance(answer_record.get("answers"), dict) else {})
    answer = answers.get(dedup_key) if isinstance(answers.get(dedup_key), dict) else None
    answer_matches = answer is not None
    round_seconds = (entry.get("round_seconds") if entry else None) \
        or DEFAULT_ROUND_SECONDS
    accept, reason = manager_first_verdict(
        is_worker=True,
        operator_only=operator_only,
        declined=bool(manager_declined or (
            answer_matches and answer.get("verdict") == "declined")),
        answered=bool(answer_matches or manager_declined),
        asked_at=(entry.get("asked_at") if entry else None),
        round_seconds=round_seconds,
        now=time.time(),
        tier=tier,
        manager_sid=manager_sid,
        fleet_state=fleet_state,
    )
    return accept, reason, manager_sid, round_seconds, keeper_tag(
        tier, manager_sid, fleet_state)


def build_options(labels, recommended):
    """Return the `options` list, or raise ValueError naming the bad input.

    The store enforces the same two rules (a label is required; at most one is
    recommended), but checking here costs no round trip and lets the error name
    the fix rather than quoting a store payload.
    """
    options = []
    for label in labels:
        if not label.strip():
            raise ValueError("--option must not be empty")
        options.append({"label": label, "recommended": label == recommended})
    if recommended:
        if recommended not in labels:
            raise ValueError(f"--recommend {recommended!r} is not one of the --option labels")
    return options


GUARD = os.path.join(os.path.dirname(os.path.abspath(__file__)),
                     "manager-menu-guard.py")
# ⚠️ `manager-menu-corpus.py` carries a `_load(module_name, filename)` helper for
# this same guard. Kept separate rather than shared: both are standalone scripts,
# and importing one from the other drags its argparse into this path.


def _warn(msg):
    """Record a fail-open on stderr. stdout carries ITEM_ID / REFUSED only."""
    print(f"attention-ask: {msg}", file=sys.stderr)


def manager_guard():
    """The canonical predicate module, or None when it cannot be loaded.

    Loaded, never mirrored. `manager-menu-guard.py`'s docstring records that the
    naive ONE-CLAUSE predicate — a bare word-boundary match on any option label —
    was MEASURED WRONG on 2026-10-16, and that its two-clause
    `names_manager_owned_action` is the corrected form. The corrected form is
    what is loaded here.
    """
    try:
        spec = importlib.util.spec_from_file_location("manager_menu_guard", GUARD)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return mod if hasattr(mod, "names_manager_owned_action") else None
    except Exception as err:
        _warn(f"manager guard unavailable ({err}) — manager-owned check skipped")
        return None


WIDE_REACH_GUARD = os.path.join(
    os.path.dirname(os.path.abspath(__file__)), "task-decision-resolver.py")


def wide_reach_guard():
    """The task-decision resolver, or None when it cannot load.

    Loaded the same way `manager_guard` loads its module — never mirrored. A
    load failure is NOT a silent allow: `wide_reach_refusal` refuses on it.
    """
    try:
        spec = importlib.util.spec_from_file_location(
            "task_decision_resolver", WIDE_REACH_GUARD)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return mod if hasattr(mod, "resolve_for_session") else None
    except Exception as err:
        _warn(f"task-decision resolver unavailable ({err})")
        return None


def wide_reach_refusal(options, producer_id):
    """Refuse a deciding card when the asking task waits on a wide-reach decision.

    The resolver returns four verdicts and this function maps them:

      * `pending`     -> refuse: the card asks for a wide-reach decision
      * `scan-failed` -> refuse: the lookup failed, so we do not know
      * `no-task`     -> allow: the scan ran and this producer has no task
      * `none` / `accepted` -> allow

    The split matters. Refusing `no-task` blocks every script- and cron-posted
    card fleet-wide (measured: 16 test failures); allowing `scan-failed` is the
    fail-open hole the whole change exists to close. A resolver that cannot
    load is treated as `scan-failed` for the same reason.
    """
    # A card with no options asks nothing — it is the announcement route the
    # refusal message below tells the operator to post. Refusing it too would
    # leave no legal way to announce a pending decision, so this precedes every
    # failure path including an unavailable resolver.
    if not options:
        return None
    guard = wide_reach_guard()
    if guard is None:
        return ("the wide-reach decision resolver is unavailable, so this card "
                "cannot be checked. Re-run with --force if the card is deliberate.")
    try:
        result = guard.resolve_for_session(producer_id)
    except Exception as err:
        _warn(f"wide-reach resolve failed ({err}) — refusing the card")
        return (f"the wide-reach decision check failed ({err}), so this card "
                "cannot be verified. Re-run with --force if the card is deliberate.")
    status = result.get("status")
    if status in ("no-task", "none", "accepted"):
        return None
    if status == "pending":
        return (f"this card asks for a decision, and the asking task has a "
                f"wide-reach decision pending ({result.get('record')}). A "
                "one-way door with wide reach gets a written decision record and "
                "an interactive talk-through, never a board card — see "
                "`One-Way and Two-Way Door Decisions` § Where the decision is "
                "made. Post the wait-only announcement instead, or re-run with "
                "--force if the card is deliberate.")
    return (f"the wide-reach decision check could not run ({result.get('reason')}), "
            "so this card cannot be verified against the rule. Re-run with "
            "--force if the card is deliberate.")


_SESSION_ROLE = None


def session_role():
    """The declared-role resolver, loaded ONCE and reused.

    ⚠️ Lazily loaded but memoized, **including a failure** — the `False`
    sentinel stops a retry storm. Re-execing the module on every post would also
    rebuild `session-role.py`'s own role cache from empty, turning its
    one-call-per-session promise into a file read + compile + HTTP call per card.

    A card must still post when the resolver is missing, so a load failure is a
    warning and the declared `--producer-kind` stands — the pre-change behaviour,
    which is the safe direction.
    """
    global _SESSION_ROLE
    if _SESSION_ROLE is None:
        try:
            mod = _load("session_role", "session-role.py")
            _SESSION_ROLE = mod if hasattr(mod, "resolve_producer_kind") else False
        except Exception as err:
            _warn(f"session-role unavailable ({err}) — producer_kind stays as declared")
            _SESSION_ROLE = False
    return _SESSION_ROLE or None


def producer_kind_for(producer_id, declared):
    """The kind to post: the declared value, or the session's ledger role.

    ⚠️ Keyed on `producer_id` — the session the item is ABOUT — never on the
    invoking process. The delivery arm posts on behalf of a parked
    worker: the caller is a manager, the `producer_id` is the worker, and the
    card must read `session`. Reading `$CLAUDE_CODE_SESSION_ID` here instead
    would relabel exactly the cards this resolver exists to get right.

    The TLS context and auth headers are forwarded so an HTTPS or authenticated
    store resolves the same way every other call in this file does; without them
    the resolver would silently answer `session` for every session there.
    """
    mod = session_role()
    if mod is None:
        return declared
    try:
        return mod.resolve_producer_kind(
            producer_id,
            declared,
            ssl_context=_ssl_context(),
            headers=_headers(),
        )
    except Exception as err:
        _warn(f"producer_kind resolution failed ({err}) — using {declared!r}")
        return declared


def is_manager_session(guard, producer_id):
    """True when `producer_id` is a manager arm, by the guard's own rule.

    ⚠️ **Load-bearing scope, and the first draft of this rule got it wrong.** The
    guard's `evaluate()` refuses a manager-owned menu ONLY for a session that is
    a manager; a worker offering one is explicitly allowed (`REASON_NON_MANAGER`,
    verbs recorded so the occurrence stays visible), because a worker cannot take
    the action itself. Refusing a worker's card would tell it to do something it
    is not allowed to do.
    """
    if not producer_id:
        return False
    try:
        entry = guard.registry_entry(producer_id)
        if not entry:
            return False
        topics, goals = guard.vault_page_names()
        return guard.manager_arm(entry, topics, goals) is not None
    except Exception as err:
        _warn(f"manager scoping failed ({err}) — card allowed")
        return False


RELOAD_ROUTE_RE = re.compile(r"/reload-plugins", re.IGNORECASE)


def _option_labels(options):
    return [o.get("label") or "" for o in (options or []) if isinstance(o, dict)]


def names_reload_route(options, payload):
    """True when an option offers `/reload-plugins`, or the payload names it."""
    if any(RELOAD_ROUTE_RE.search(label) for label in _option_labels(options)):
        return True
    return bool(RELOAD_ROUTE_RE.search(payload or ""))


def _liveness_rows(script_dir=None, timeout=20):
    """The `session-liveness.py --list --json` rows, or `None` when unreadable."""
    path = os.path.join(
        script_dir or os.path.dirname(os.path.abspath(__file__)),
        "session-liveness.py")
    if not os.path.exists(path):
        return None
    try:
        proc = subprocess.run(
            [sys.executable, path, "--list", "--json"],
            capture_output=True, text=True, timeout=timeout)
    except Exception:
        return None
    if proc.returncode != 0:
        return None
    # The render prints a `rows=… registry_live=… degraded=…` header before the
    # JSON body, so parse from the first `[` rather than the whole stdout.
    start = (proc.stdout or "").find("[")
    if start < 0:
        return None
    try:
        rows = json.loads(proc.stdout[start:])
    except Exception:
        return None
    return rows if isinstance(rows, list) else None


def subject_live(subject, script_dir=None):
    """`True` live · `False` absent · `None` unknown (the read failed).

    ⚠️ **Unknown is not absent.** A missing script, a timeout, an unparseable
    payload and a failed exit all return `None`, and the caller refuses nothing
    on an unknown — turning a broken probe into "no session there" would let
    every card through on the day the probe breaks, which is the failure mode
    `manager_settleable_only` already refuses to take.
    """
    wanted = (subject or "").strip().lower()
    if not wanted:
        return None
    rows = _liveness_rows(script_dir)
    if rows is None:
        return None
    for row in rows:
        if not isinstance(row, dict):
            continue
        sid = str(row.get("sessionId") or row.get("session_id") or "").lower()
        if sid.startswith(wanted):
            return bool(row.get("alive"))
    return False


def reload_route_verdict(options, payload, subject, script_dir=None):
    """`(refusal, note)` for a card that offers `/reload-plugins`.

    Four outcomes, and the third is the one this rule exists for:

      * no `/reload-plugins` anywhere              → `(None, None)` — not this rule
      * `/reload-plugins`, no `--subject`           → refusal, so the guard cannot
        be bypassed by omitting the flag
      * `/reload-plugins`, subject live             → refusal: the asking manager
        can run `/supervisor:restart <sid>` itself
      * `/reload-plugins`, subject absent/unknown   → accepted, with the
        `no addressable session` note printed before the post

    ⚠️ The route rule is *not* conditional on a `/supervisor:restart` option
    being present. A reload-only card is the shape the rewrite of the guidance
    leaves as the remaining defect, so it is refused on exactly the same grounds.
    """
    if not names_reload_route(options, payload):
        return None, None
    subject = (subject or "").strip()
    if not subject:
        return (
            "--subject is required when an option or payload names "
            "/reload-plugins: the route rule cannot tell whether the target "
            "session is addressable without it. Pass --subject <sid>, or drop "
            "the reload option.", None)
    if subject_live(subject, script_dir):
        return (
            f"session {subject} is addressable, so the route is "
            f"/supervisor:restart {subject} — a script the asking manager runs "
            "itself. Offering /reload-plugins spends the operator's attention on "
            "a route the manager could have taken. Replace the option, or re-run "
            "with --force if the reload really is the only route.", None)
    return None, (f"no addressable session for {subject} — "
                  "/reload-plugins is the remaining route")


def manager_settleable_only(options, producer_id=""):
    """True when EVERY option names a manager-owned action AND the asker is a manager.

    The board-noise task's **class 2**: a card whose every choice is a move the
    asking session could have taken itself is a decision already made, and the
    operator spends a click ratifying it.

    ⚠️ Distinct from `~/.claude/hooks/attention-log.py`'s `manager_settleable`,
    which judges only the RECOMMENDED option. There an operator-owned
    alternative may still sit beside it, so the card is a real question. Here
    there is none.

    ⚠️ **`all`, not `any`.** The guard has one-option false positives — its
    proper-noun fallback makes `Open IntelliJ` manager-owned. With `any`, one
    misclassification would refuse a card that carries a genuine operator
    option; with `all`, it cannot.

    ⚠️ **Fails OPEN everywhere.** No guard, no registry entry, no manager arm, or
    any raise all return False, so the card posts — and every one of those paths
    writes a stderr line, because a rule that dies silently reads exactly like a
    rule that is working. Refusing a real question strands the asking session,
    which is strictly worse than one low-value card: the same trade the
    `Stop`-closer rule already refuses to make.

    ⚠️ An option-less card is never settleable: it carries no recommendation to
    judge, and `kind: text` is a legitimate answer shape for it.
    """
    labels = [o.get("label") or "" for o in (options or []) if isinstance(o, dict)]
    if not labels:
        return False
    guard = manager_guard()
    if guard is None:
        return False
    if not is_manager_session(guard, producer_id):
        return False
    try:
        return all(guard.names_manager_owned_action(label) for label in labels)
    except Exception as err:
        _warn(f"manager-owned check raised ({err}) — card allowed")
        return False


def build_batch_payload(tasks, intro=None):
    """Return the ONE batched card's payload, or raise ValueError naming the bad input.

    The batch is a single `message` item listing every unapproved ready row, not
    one item per row. That is the whole point: a manager posting one card per
    unapproved row has reintroduced the per-item reporting this exists to remove,
    and it asks the operator the same question N times instead of once.

    The rows are numbered because the answer names them back — the caller approves
    exactly the rows the operator's words name, so the card has to make each row
    nameable. Names are printed **verbatim**: a task's name is the key
    `vault-cli task approve` takes, so abbreviating one here would produce a card
    whose answer cannot be acted on.
    """
    names = [task.strip() for task in tasks]
    if not names:
        raise ValueError("--task must be given at least once")
    empty = next((i for i, name in enumerate(names, 1) if not name), None)
    if empty is not None:
        raise ValueError(f"--task must not be empty (entry {empty})")
    numbered = "\n".join(f"{i}. {name}" for i, name in enumerate(names, 1))
    if intro is not None:
        # A caller whose rows are not all "unapproved at todo" states its own lead-in —
        # the fleet round's blocker card (`commands/steps/flagged-drive.md`) lists rows that
        # need opening, deciding or dropping, so the default sentence would be false there.
        # The default below stays byte-identical for every caller that passes no intro.
        intro = intro.strip()
        if not intro:
            raise ValueError("--intro must not be empty")
        return f"{intro}\n\n{numbered}"
    return (
        f"{len(names)} task(s) are ready but unapproved — each sits at `phase: todo`, so "
        "nothing has been opened and no worker is on them. Reply naming the ones to "
        "approve; each is approved, then verified and planned, before any session opens."
        f"\n\n{numbered}"
    )


def subject_of(value):
    """Parse `--subject-page kind:vault:name` into the store's `subject` object.

    ⚠️ Split from the RIGHT: a vault name carries no colon, but a page title
    routinely does ("Re: the 2026-12-09 probe"), so a left-split would truncate
    the name the store then fails to find. An empty value means the card is about
    itself, which is the ordinary case and sends no field at all.
    """
    raw = value.strip() if isinstance(value, str) else ""
    if not raw:
        return None
    parts = raw.split(":", 2)
    if len(parts) != 3 or not all(p.strip() for p in parts):
        raise SystemExit(
            f'REFUSED: --subject-page "{raw}" is not kind:vault:name'
        )
    kind, vault, name = (p.strip() for p in parts)
    return {"kind": kind, "vault": vault, "name": name}


def post_question(
    producer_id,
    producer_kind,
    liveness_ref,
    dedup_key,
    interrupt_class,
    risk,
    payload,
    context,
    options,
    expires_at,
    mechanism=MECHANISM,
    operator_only=False,
    subject=None,
):
    body = {
        "producer_id": producer_id,
        "producer_kind": producer_kind,
        "liveness_ref": liveness_ref,
        "dedup_key": dedup_key,
        "interrupt_class": interrupt_class,
        "payload": payload,
        "answer_mechanism": mechanism,
    }
    # ⚠️ `operator_only` is the store's ONE producer lever over routing, and the
    # only way an arm can say "this card is the operator's": the store derives
    # `target` from the producer and the payload, so a card that is not
    # operator-only BY FORM lands on the producer's structural owner however the
    # arm meant it. That is what defeated the manager-declined re-post — the flag
    # was accepted and the card went straight back to the goal manager that had
    # just declined it (measured 2026-12-08: re-post item `733550bb…` carried
    # `target: goal:Only Operator-Worthy…`, and the goal manager skipped it).
    # Sent only when the caller declares it, so every other post keeps the
    # store's own resolution.
    if operator_only:
        body["operator_only"] = True
    # ⚠️ `subject` names what the card is ABOUT when that is not the asking
    # session — a manager's card about a task row it does not own. Omitted rather
    # than sent empty: an absent subject is the ordinary card, which is about
    # itself. The store validates the kind and rejects a name carrying a path.
    if subject:
        body["subject"] = subject
    # Omitted rather than sent empty. The schema treats an absent `context` and
    # an absent `expires_at` as pre-change/optional values, while "" would be a
    # *present* field holding nothing — the same distinction attention-answer.py
    # draws for resolved_by and decision.
    # Omitted rather than sent empty, for the reason `context` below gives: an
    # absent `risk` is the schema's "declared nothing" and renders `decision`,
    # while "" would be a present field holding an undeclared value.
    if risk:
        body["risk"] = risk
    if context:
        body["context"] = context
    if options:
        body["options"] = options
    if expires_at:
        body["expires_at"] = expires_at
    req = urllib.request.Request(
        f"{STORE}/api/1.0/attention",
        data=json.dumps(body).encode(),
        headers=_headers({"Content-Type": "application/json"}),
        method="POST",
    )
    with urllib.request.urlopen(
        req, timeout=STORE_TIMEOUT, context=_ssl_context()
    ) as resp:
        return json.load(resp)


def fetch_item(item_id):
    req = urllib.request.Request(
        f"{STORE}/api/1.0/attention/{item_id}", headers=_headers()
    )
    with urllib.request.urlopen(
        req, timeout=STORE_TIMEOUT, context=_ssl_context()
    ) as resp:
        return json.load(resp)


def fetch_board_ids():
    """The ids the board's own read renders, or None when it could not be read.

    ⚠️ **`None` and an empty set are different facts and must never render the
    same.** Only a 200 carrying a JSON list is a reading. Every other outcome —
    refused, timed out, unparseable, a non-list body, or a 404 — is `None`, and
    a caller that reported `None` as "absent" would call every card on the
    machine missing.

    The 404 is the ordinary case on a remote store, not an error: the board
    route is mounted on the host-local board router only (`board_routes.go`),
    so an `ATTENTION_STORE_URL` pointing anywhere but this host answers 404 for
    a path that exists. `attention-controller`'s `docs/attention-board.md` owns
    the population; this reads it and decides nothing.
    """
    req = urllib.request.Request(
        f"{STORE}/api/1.0/attention/board", headers=_headers()
    )
    try:
        with urllib.request.urlopen(
            req, timeout=STORE_TIMEOUT, context=_ssl_context()
        ) as resp:
            items = json.load(resp)
    except (
        urllib.error.HTTPError,
        urllib.error.URLError,
        TimeoutError,
        OSError,
        ValueError,
    ):
        return None
    if not isinstance(items, list):
        return None
    return {
        row.get("item_id") for row in items if isinstance(row, dict) and row.get("item_id")
    }


def describe_one(answer):
    """Render one `answer` / `answers` entry, or None when it carries no kind.

    The shape is the schema's `answer`: `{kind: option|skip|text, value, values}`.
    A `skip` carries no value, so it is rendered as the bare word rather than as
    an empty one — printing `skip ` with nothing after it reads as a truncated
    option answer. `values` is a `multiple` question's several labels, and it is
    carried by the answer shape rather than by the `answers` entry alone.
    """
    answer = answer or {}
    kind = answer.get("kind")
    if not kind:
        return None
    values = answer.get("values") or []
    if values:
        return f"{kind}: {', '.join(str(v) for v in values)}"
    value = answer.get("value") or ""
    return f"{kind}: {value}" if value else kind


def describe_answer(item):
    """Render the stored answer, or None when the item carries no answer content.

    ⚠️ **Two fields carry the operator's content and they are mutually
    exclusive by construction**, so a reader that stops at one is reading half
    the schema: `answer` holds a **single-question** item's content, and
    `answers` holds a **multi-question** item's, one entry per tab. The rule is
    the store's, not this arm's — an item carrying `questions` is answered
    through `answers` and an item carrying both is rejected — and it means an
    arm that read only `answer` would report a multi-question item as having no
    answer at all, which is the state a manager polls to escape.

    `decision` is deliberately NOT read here even though it is the third shape
    a store item can carry: it holds a `permission` item's **verdict**, and the
    schema is explicit that `decision` and `answer` *"neither substitutes for
    the other"*. Folding a verdict into a function named for the answer would
    blur exactly the distinction that sentence draws, and `poll` is not the
    permission reader anyway — `cmd_answer` refuses a permission item outright.
    Such an item still reaches the attributed branch and is named as
    contentless there rather than being silently reported as `OPEN`.
    """
    answers = item.get("answers")
    if isinstance(answers, list) and answers:
        rendered = [
            f"{a.get('question')}: {d}"
            for a in answers
            if (d := describe_one(a)) is not None
        ]
        if rendered:
            return "; ".join(rendered)
    return describe_one(item.get("answer"))


# ⚠️ A hex-only `--liveness-ref` subject that is not a UUID is the shape a caller
# copies out of a dedup key, and the store cannot tell it from a label: it
# accepts the post, and the card later dies at delivery as "has no live process
# with a tty" — a dead session that never existed. Refuse it before the store
# call instead. Scoped to an EXPLICIT ref (the default is a full id by
# construction) and to hex-only subjects: every producer label in the tree
# (`drive-escalate`, `keeper-census`, `sweep-gate`, …) carries a non-hex
# character, so the rule needs no allowlist.
_REF_SUBJECT = re.compile(r"^(?:owner|session):([0-9a-fA-F]+)$")
_DASHLESS_UUID_LEN = 32


def _truncated_ref(ref):
    """The explicit `--liveness-ref` when its subject is a truncated id, else None.

    A 32-character hex subject is a valid dashless UUID and is accepted; every
    other hex-only length is not a session id at all, and the short ones are the
    truncation this catches. A dashed UUID never matches the hex-only pattern.
    """
    if not ref:
        return None
    match = _REF_SUBJECT.match(ref)
    if not match:
        return None
    if len(match.group(1)) == _DASHLESS_UUID_LEN:
        return None
    return ref


def _producer_or_refuse(args, out):
    """Return `(producer_id, liveness_ref)`, or None once the refusal is printed.

    Shared by both posting arms so the producer gate cannot drift between them:
    an item's `producer_id` is the only thing that can poll it back, so an item
    with none is a question asked into a void.
    """
    producer_id = args.producer_id or resolved_session_id()
    if not producer_id:
        print(
            "REFUSED: no --producer-id and CLAUDE_CODE_SESSION_ID is unset, so this item "
            "would have no producer to poll it back. Pass --producer-id explicitly.",
            file=out,
        )
        return None
    # ⚠️ `owner:`, not `session:` — and the difference decides whether the card
    # SURVIVES at all, not merely how it is tagged. The store prunes an open item
    # that *asked* (any mechanism but `ack`) whose liveness subject is not live
    # (`attention-controller` `pkg/attention-store-impl.go` `classifyForRead`:
    # `isAsked` + `!live` → `remove`), and `removeItem` clears the item from the
    # items bucket and every index — so the card leaves no history row either.
    # A `session:<producer-id>` default therefore tied every card this script
    # posts to the life of the session that posted it, and a session ends on
    # every turn boundary, every fleet restart and every crash: the card was
    # created with a `201` and deleted on the first read after the poster
    # exited. Measured 2026-10-06 — a fleet restart killed the posting session
    # and the operator's approval question vanished silently, with a `201` on
    # the producer's side and no history row on the store's.
    #
    # The `owner:` model is the one built for this: `isProducerLiveWith` returns
    # true for it unconditionally and deliberately, because a human owner's
    # absence cannot be read from the session registry (a never-registered owner
    # and an exited one produce the same signal, so reading either as gone
    # prunes a gate the operator can still answer). Every card this script posts
    # is an ask the OPERATOR answers on the board — the asking session only
    # polls the answer back — so the operator's liveness is the honest subject
    # and the poster's is not. An explicit `--liveness-ref` still wins.
    #
    # ⚠️ This makes the card outlive its producer, so it must also be BOUNDED —
    # which is why `_expires_at_or_default` moves with it and why the store's
    # own `expires_at` enforcement is the other half of this change.
    # ⚠️ An explicit ref is taken on trust by the store, which cannot tell a
    # truncated session id from a label — so a prefix copied out of a dedup key
    # posts successfully and the card dies later as a dead session. Refuse it
    # here, before the store call, where the caller still reads the argument it
    # typed.
    truncated = _truncated_ref(args.liveness_ref)
    if truncated:
        print(
            f'REFUSED: --liveness-ref "{truncated}" is a truncated session id — '
            f"{len(truncated.split(':', 1)[1])} hex characters where a full "
            "36-character UUID (or a 32-character dashless one) belongs. Pass the "
            "full session id, or a producer label such as `drive-escalate`.",
            file=out,
        )
        return None
    return producer_id, (args.liveness_ref or f"owner:{producer_id}")


def _validated_expires_at(raw):
    """The caller's `--expires-at`, refused when it cannot be a usable deadline.

    ⚠️ The FLAG path needs the same guard as the environment path, and for the
    same reason — the two differ only in where the value comes from, so bounding
    one and not the other is the asymmetry rather than a scoping decision. A
    deadline already in the past is removed by the store on the first read, so
    the card vanishes after a `201`: this change's own defect, reachable here
    with no clock skew and no env var at all. Unparseable input is refused here
    too rather than left to the store's 400, so the failure names the argument a
    caller actually typed.
    """
    try:
        parsed = datetime.fromisoformat(raw.replace("Z", "+00:00"))
    except ValueError:
        raise _ConfigRefused(
            f"--expires-at {raw!r} is not an RFC3339 timestamp."
        ) from None
    if parsed.tzinfo is None:
        raise _ConfigRefused(
            f"--expires-at {raw!r} carries no timezone offset, so it cannot be "
            f"compared against the store's clock."
        )
    if parsed <= datetime.now(timezone.utc):
        raise _ConfigRefused(
            f"--expires-at {raw!r} is already in the past, so the store would "
            f"remove the card on its first read."
        )
    return raw


def _expires_at_or_default(args):
    """The `expires_at` to send: the caller's, or now + `_ask_ttl_hours()`.

    ⚠️ Name the ACCESSOR, not the constant: `_ask_ttl_hours()` honours
    `$ATTENTION_ASK_TTL_HOURS` first and falls back to `DEFAULT_ASK_TTL_HOURS`,
    so the two differ exactly when the env knob is set — the case a reader
    checking this is most likely to be in.

    ⚠️ A DEFAULT rather than leaving the field absent, and that is the point of
    the change it ships with. `--expires-at` used to default to `""`, so every
    card went out unbounded — harmless while the store pruned a dead producer's
    ask on the next read, and a leak the moment the `owner:` default stopped
    that prune. The schema reads an absent `expires_at` as "no bound", so
    omitting it is the thing that had to change; `""` would be a *present* field
    holding nothing, which is the distinction `post_question` already draws for
    `context`.

    ⚠️ The deadline is computed from THIS host's clock and compared by the store
    against its own, so the bound assumes the two are within the TTL of each
    other. A producer whose clock runs more than `DEFAULT_ASK_TTL_HOURS` ahead
    posts a card that is born already expired — the store removes it on the first
    read, and the producer still sees its `201`. That is this change's own defect
    reachable from one misconfigured host rather than one env var, and it is
    stated rather than fixed here because the clamp belongs on the store side,
    where the authoritative clock is. NTP-synced hosts are the assumption; a
    `TZ`-only mistake is not one, since the value is absolute UTC.
    """
    if args.expires_at:
        return _validated_expires_at(args.expires_at)
    return (datetime.now(timezone.utc) + timedelta(hours=_ask_ttl_hours())).isoformat()


def _report_transport_failure(reason, item_may_exist, out):
    """Print a transport failure, naming a timeout as a timeout. Returns 1.

    ⚠️ **A timeout is not an unreachable store, and one `except` clause used to
    say it was.** `socket.timeout` is an alias of `TimeoutError`, which subclasses
    `OSError`, so a single `except (urllib.error.URLError, OSError)` swallowed
    both and printed "unreachable at <url>" for a store that had accepted the
    connection and was merely slow. Measured 2026-10-12 against a listener that
    accepts and never answers: `FAILED: attention store unreachable at
    http://127.0.0.1:18099 (timed out)` — the timeout was the fact, the store was
    reachable, and the message sent the reader to the network instead.

    ⚠️ Nor is reachability decidable from the error, which is why the old wording
    was never something this branch could know: an unroutable host raises a
    `URLError` whose `reason` is a `TimeoutError` — a connect that TIMED OUT, not
    one that was refused — so only the timeout is observable. A genuinely refused
    connection arrives as `URLError(reason=ConnectionRefusedError)` and keeps the
    unreachable wording; that is the negative control the tests pin, because a
    blanket relabel of every transport failure would pass the positive probe
    while making the message useless in the case it was written for.

    ⚠️ **On `post` the timeout also leaves the item's existence UNKNOWN, and the
    message has to say so.** The store may have committed the card while this
    client gave up waiting for the response, so a bare "failed" reads as "nothing
    happened" when a live card may be sitting on the board. Measured 2026-10-12:
    at a 0.15 s timeout against a store whose create path takes ~0.13 s, the
    client printed `FAILED` and the store had committed the item. The retry is
    safe and non-duplicating — the store suppresses a re-push on the same
    `producer_id` + `dedup_key` — so the message names that rather than leaving
    the caller to guess.

    ⚠️ That is why `item_may_exist` is a PARAMETER and not a property of the
    error: it is a fact about the CALLER, not about the failure. `poll` writes
    nothing, so the same timeout there carries no ambiguity and must not claim
    one.
    """
    if isinstance(reason, TimeoutError):
        print(
            f"FAILED: attention store at {STORE} did not answer within "
            f"{STORE_TIMEOUT:g}s (timed out — which is NOT proof the store is "
            "unreachable).",
            file=out,
        )
        if item_may_exist:
            print(
                "  ⚠️ The item's existence is UNKNOWN: the store may have created "
                "the card before this client gave up waiting. Re-post the SAME "
                "--dedup-key to retry — the store suppresses a duplicate push on "
                "the same producer_id + dedup_key, so the retry cannot post twice.",
                file=out,
            )
        return 1
    print(f"FAILED: attention store unreachable at {STORE} ({reason})", file=out)
    return 1


def _fleet_manager_sid():
    """The registered Fleet Manager session id, or "".

    Reads the registration `scripts/fleet-register.py` writes — the same store
    `gate-owner-filter.py`'s `fleet_manager()` reads. Liveness is NOT checked
    here: `deliver-message.py` reports a dead session as a refusal, and a
    delivery failure is surfaced rather than swallowed.
    """
    directory = _worker_manager_dir()
    best_sid, best_at = "", ""
    try:
        names = os.listdir(directory)
    except OSError:
        return ""
    for name in names:
        if not name.endswith(".json"):
            continue
        rec = _read_json_file(os.path.join(directory, name))
        if not isinstance(rec, dict) or rec.get("branch") != FLEET_BRANCH:
            continue
        at = str(rec.get("resolved_at") or "")
        if at >= best_at:
            best_sid, best_at = name[: -len(".json")], at
    return best_sid


def _deliver_to_manager(manager_sid, payload, reason, tag="", worker="", dedup_key=""):
    """Deliver the refused question. `"delivered"` / `"refused"` / `"unknown"`.

    ⚠️ A Python script cannot call `SendMessage`; `deliver-message.py` is the
    script-side carrier, and its exit 2 means delivery-unknown — never "not
    delivered", because the request may have landed.

    ⚠️ The text carries the WORKER's session id and the dedup key, and names the
    `decline` command. Without them the manager who receives the question cannot
    run the one verb that records a decline, so condition (b) could never fire
    from the only delivery channel and the refusal would be delivered but not
    actionable.
    """
    address = manager_sid or _fleet_manager_sid()
    if not address:
        return "no-address"
    text = f"[manager-first] {reason}: {payload}"
    if tag:
        text += f" ({tag})"
    if worker:
        text += (f" worker={worker} dedup={dedup_key}"
                 f" — answer with: attention-ask.py decline --worker {worker}"
                 f" --dedup-key {dedup_key} [--declined] --reason '...'")
    try:
        proc = subprocess.run(
            [sys.executable, os.path.join(_scripts_dir(), "deliver-message.py"),
             "--session-id", address, "--text", text],
            capture_output=True, text=True, timeout=30)
    except (OSError, subprocess.SubprocessError):
        return "unknown"
    if proc.returncode == 0:
        return "delivered"
    if proc.returncode == 2:
        return "unknown"
    return "refused"


def _refuse_and_route(args, producer_id, reason, manager_sid, round_seconds,
                      payload, out, tag=""):
    """Print the refusal, deliver the question, stamp asked-at. Returns the code.

    ⚠️ The asked-at stamp is written only AFTER a delivery succeeds: stamping
    first would let (d) licence a later post for a question nobody received.
    """
    delivery = _deliver_to_manager(manager_sid, payload, reason, tag,
                                   worker=producer_id, dedup_key=args.dedup_key)
    if delivery != "delivered":
        # One retry through the fleet registration: a manager whose wrapper row
        # offers no message control is a real state, and the fleet is the next
        # rung in the same chain rather than a different mechanism.
        fleet = _fleet_manager_sid()
        if fleet and fleet != manager_sid:
            delivery = _deliver_to_manager(fleet, payload, reason, tag,
                                           worker=producer_id,
                                           dedup_key=args.dedup_key)
    if delivery != "delivered":
        # ⚠️ NEVER BRICK THE WORKER. Returning non-zero here blocks the post
        # forever: asked-at is stamped only on success, so condition (d) can
        # never elapse either. Posting the card is the safe fallback — the
        # question reaches the operator's board, which is where it would have
        # gone before this gate existed.
        print(f"WARNING: refused ({reason}) but no manager accepted delivery "
              f"({delivery}) — posting the card instead so the question is not "
              f"lost.", file=out)
        return None
    record_asked(producer_id, args.dedup_key, manager_sid or _fleet_manager_sid(),
                 round_seconds)
    print(
        f"REFUSED: {reason} — the question was delivered to the manager. Post "
        f"again once it answers or one round ({round_seconds}s) has elapsed.",
        file=out)
    return 2


def _post_and_report(args, producer_id, liveness_ref, payload, options, out,
                     mechanism=MECHANISM):
    """POST one item and print its id and poll line. Returns the exit code."""
    # ⚠️ Resolved BEFORE the store call, and reported HERE rather than raised out
    # of the helper, so a bad `$ATTENTION_ASK_TTL_HOURS` follows the file's own
    # refusal convention: `REFUSED:` on stdout and exit 2, like every other
    # refusal. Exiting from deep in the parse instead put the message on stderr
    # and the code at 1 — this script's *store failed* code — so a caller
    # branching on the documented token read a bad argument as a dead store.
    # Nothing is posted and no closer is recorded on this path.
    try:
        expires_at = _expires_at_or_default(args)
    except _ConfigRefused as err:
        print(f"REFUSED: {err}", file=out)
        return 2

    # ── A cited manager decline is VERIFIED against the store ──────────────
    # ⚠️ The id arrives as a string the caller typed, so trusting it would let
    # any worker skip its manager by naming a card it holds no decline for —
    # exactly the provenance hole `cmd_decline`'s docstring exists to close.
    # Fail closed on every branch: an unreadable store REFUSES rather than
    # falling through to the manager-live arm, because a fall-through would
    # quietly re-route the question to the manager the caller says declined it.
    manager_declined = False
    cited = getattr(args, "manager_declined", "") or ""
    # ⚠️ `cmd_post_batch` shares this helper and its parser has no such flag, and
    # the test harness passes a `Mock` namespace whose attributes auto-exist.
    # Neither is a string, and neither is a decline: read only a real one.
    if not isinstance(cited, str):
        cited = ""
    cited = cited.strip()
    if cited:
        if not is_store_item_id(cited):
            print(f"REFUSED: --manager-declined {cited!r} is not a store item id",
                  file=out)
            return 2
        try:
            card = fetch_item(cited)
        except urllib.error.HTTPError as err:
            # ⚠️ Above the URLError clause: HTTPError is its subclass.
            print(f"REFUSED: --manager-declined {cited}: the store answered "
                  f"{err.code}; a decline must be verifiable", file=out)
            return 2
        except (urllib.error.URLError, TimeoutError, OSError) as err:
            print(f"REFUSED: --manager-declined {cited}: the store could not be "
                  f"read ({err}); a decline must be verifiable", file=out)
            return 2
        except ValueError as err:
            # `json.JSONDecodeError` is a `ValueError`; a malformed reply is not
            # a card and must not be read as one.
            print(f"REFUSED: --manager-declined {cited}: the store's reply did "
                  f"not parse ({err})", file=out)
            return 2
        declined, refusal = manager_decline_verdict(
            card, producer_id, args.dedup_key)
        if not declined:
            print(f"REFUSED: {refusal}", file=out)
            return 2
        manager_declined = True

    # ── The manager-first gate — one helper, both posting arms ─────────────
    # ⚠️ `--force` does NOT bypass this. The other refusals in this file honour
    # it; a rule a worker can switch off with a flag is advisory, and this one
    # is the operator's ruling.
    accept, reason, manager_sid, round_seconds, tag = manager_first_inputs(
        producer_id, args.dedup_key, getattr(args, "vault", "") or "",
        operator_only=operator_only_by_form(args, payload),
        manager_declined=manager_declined)
    if not accept:
        code = _refuse_and_route(args, producer_id, reason, manager_sid,
                                 round_seconds, payload, out, tag)
        if code is not None:
            return code
        # `None` means the refusal could not be delivered — fall through and
        # post the card, so a delivery outage never loses the question.
    if tag:
        # ⚠️ Stamped on EVERY gated post, accepted or refused: the store has no
        # other record of whether a manager was live at post time, so without
        # this an absence claim returns zero for the wrong reason.
        args.context = (args.context + " | " + tag) if args.context else tag

    try:
        item = post_question(
            producer_id=producer_id,
            # Resolved from the card's `producer_id`, not the caller — see
            # `producer_kind_for`. An explicit non-`session` flag still wins.
            producer_kind=producer_kind_for(producer_id, args.producer_kind),
            liveness_ref=liveness_ref,
            dedup_key=args.dedup_key,
            interrupt_class=args.interrupt_class,
            risk=args.risk,
            payload=payload,
            context=args.context,
            options=options,
            expires_at=expires_at,
            mechanism=mechanism,
            # ⚠️ A manager-declined re-post is the operator's by definition — the
            # manager has already said no, so the card must not resolve back to
            # that same manager. `operator_only` is the store's sanctioned lever
            # for exactly this ("a producer can say 'this is yours'"), and it is
            # set from the VERIFIED decline only: `manager_declined` is true just
            # after `manager_decline_verdict` accepted the cited card, so a
            # worker cannot steer its own card at the operator by posting a flag.
            operator_only=manager_declined,
            subject=subject_of(getattr(args, "subject_page", "")),
        )
    except urllib.error.HTTPError as err:
        detail = err.read().decode(errors="replace")
        print(f"FAILED: store returned {err.code} for the push -- {detail}", file=out)
        return 1
    except urllib.error.URLError as err:
        # ⚠️ `HTTPError` is a `URLError` subclass, so its clause must stay ABOVE
        # this one. A timeout can arrive either way and both are one fact:
        # `urlopen` wraps an `OSError` raised around the request write, so a
        # connect that timed out reaches here as `URLError(reason=TimeoutError)`,
        # while a response read that timed out raises a bare `TimeoutError` past
        # the wrapper.
        #
        # `item_may_exist=True` — this is the POST path, and that is the whole
        # reason the parameter exists. See `_report_transport_failure`.
        return _report_transport_failure(err.reason, True, out)
    except TimeoutError as err:
        return _report_transport_failure(err, True, out)
    except OSError as err:
        return _report_transport_failure(err, True, out)
    record_posted_closer(producer_id, getattr(args, "closer", ""), args.dedup_key, item.get("item_id"))
    print(f"ITEM_ID: {item.get('item_id')}", file=out)
    print(f"POLL: python3 attention-ask.py poll {item.get('item_id')}", file=out)
    return 0


def _mechanism_or_default(args):
    """`args.mechanism`, the default when the caller supplied none, else a refusal.

    ⚠️ Not a bare `getattr(args, "mechanism", MECHANISM)`. `getattr` only falls
    back when the ATTRIBUTE is absent, and callers that build their args from a
    mock or a hand-made namespace carry one that is not a legal mechanism — which
    is how a test fixture's placeholder reached the request body and made the
    store's own field unserialisable. A placeholder is silently defaulted.

    ⚠️ **A real string outside the set is REFUSED, not defaulted.** argparse
    already rejects every bad typed value, so reaching here with one means a
    programmatic caller — and silently downgrading `"ack "` or `"ACK"` to
    `message` would post exactly the misleading question card this change
    exists to remove, with no error anywhere. A value that is not a string at
    all is a placeholder and takes the default.
    """
    mechanism = getattr(args, "mechanism", MECHANISM)
    if mechanism in POSTABLE_MECHANISMS:
        return mechanism, None
    if isinstance(mechanism, str) and mechanism.strip():
        return None, (
            f"--mechanism {mechanism!r} is not one of "
            f"{', '.join(POSTABLE_MECHANISMS)}")
    return MECHANISM, None


# A card that tells the operator to type into a pane asks for something the
# asking session owns: it has `wezterm cli send-text`. Measured 2026-11-19, a
# card carried "you run: type anything in pane 229 and press Enter" for a pane
# that no longer existed.
_PANE_ASK_PATTERN = re.compile(
    r"\btype\s+(?:anything|something|this|that)\s+in(?:to)?\s+pane\s+(\d+)\b"
    r"|\bin\s+pane\s+(\d+)\s+and\s+press\s+enter\b",
    re.IGNORECASE,
)


def pane_ask_refusal(payload, context=None):
    """Refuse a card whose text asks the operator to type into a pane.

    ⚠️ BOTH pane states refuse, and the refusal names the action the posting
    session must take itself: `wezterm cli send-text --pane-id N`. A live pane is
    still not the operator's to poke — the keystroke is the session's own — and a
    dead pane has nothing to poke at all, so there is no card worth posting
    either way.
    """
    text = " ".join(part for part in (payload, context) if part)
    match = _PANE_ASK_PATTERN.search(text)
    if not match:
        return None
    pane = match.group(1) or match.group(2)
    return (
        f"this card asks the operator to type into pane {pane}, which is the "
        f"asking session's own action: run `wezterm cli send-text --pane-id "
        f"{pane}` and Enter yourself, or drop the ask if that pane is gone."
    )


def cmd_post(args, out=sys.stdout):
    producer = _producer_or_refuse(args, out)
    if producer is None:
        return 2
    mechanism, refusal = _mechanism_or_default(args)
    if refusal:
        print(f"REFUSED: {refusal}", file=out)
        return 2
    if mechanism == "ack" and (args.option or args.recommend):
        # The store rejects `options` on an `ack` item (the schema gives the
        # mechanism no choices), so the refusal has to land here where it reads
        # as a bad argument rather than a store fault.
        print(
            "REFUSED: --mechanism ack asks nothing, so --option and --recommend "
            "are not allowed — post the card with no choices, or drop the "
            "--mechanism flag to ask a message question.",
            file=out)
        return 2
    try:
        options = build_options(args.option, args.recommend)
    except ValueError as err:
        print(f"REFUSED: {err}", file=out)
        return 2
    # The route rule: a manager offers `/supervisor:restart <sid>`, which it runs
    # itself, rather than the operator-only `/reload-plugins` — and says why when
    # there is genuinely no addressable session to restart.
    route_refusal, route_note = reload_route_verdict(
        options, args.payload, getattr(args, "subject", ""))
    if route_refusal and not getattr(args, "force", False):
        print(f"REFUSED: {route_refusal}", file=out)
        return 2
    if route_note:
        print(route_note, file=out)
    # Class 2 of the board-noise task: every choice is a manager-owned action, so
    # the card asks the operator to ratify a decision already made. Refused by
    # default for a MANAGER asker only (see `is_manager_session`); `--force`
    # keeps a deliberate card postable.
    if not getattr(args, "force", False) and manager_settleable_only(
            options, producer[0]):
        print(
            "REFUSED: every --option names a manager-owned action, so this card "
            "asks the operator to ratify a decision the asking session could "
            "have taken itself. Take the action; if you need the operator to "
            "CHOOSE between manager-owned actions (a priority call), post it "
            "with no --option and let the answer be free text; or re-run with "
            "--force if the card is deliberate.",
            file=out)
        return 2
    refusal = pane_ask_refusal(args.payload, getattr(args, "context", None))
    if refusal:
        print(f"REFUSED: {refusal}", file=out)
        return 2
    # The wide-reach rule: a one-way door with wide reach gets a written decision
    # record and an interactive talk-through, never a board card — the card only
    # announces the decision. Refused by default; `--force` keeps a deliberate
    # card postable.
    wide_reach = wide_reach_refusal(options, producer[0])
    if wide_reach and not getattr(args, "force", False):
        print(f"REFUSED: {wide_reach}", file=out)
        return 2
    return _post_and_report(args, *producer, args.payload, options, out,
                            mechanism=mechanism)


def cmd_post_batch(args, out=sys.stdout):
    """Post ONE card listing every unapproved ready row — never one card per row.

    ⚠️ **No options are offered, deliberately.** The answer is the operator's own
    words naming which rows to approve, and the caller matches that set against
    the rows it flips. A fixed option list would make an all-or-nothing click the
    only answer to a question whose real answer is a subset — and the subset is
    the thing the criterion measures.
    """
    producer = _producer_or_refuse(args, out)
    if producer is None:
        return 2
    try:
        payload = build_batch_payload(args.task, getattr(args, "intro", None))
    except ValueError as err:
        print(f"REFUSED: {err}", file=out)
        return 2
    return _post_and_report(args, *producer, payload, [], out)


def describe_client(item):
    """Render the store-recorded answering client, or "" when it recorded none.

    The controller writes `answered_client` from the request itself — `user_agent`
    and `remote_addr` are read by the store and never accepted from a body — so
    this is evidence about the client rather than a declaration like
    `answered_by`. Rendering it in `poll` is what makes "who answered this" one
    command away instead of a grep of the controller's stderr log.

    ⚠️ **`forwarded_for` renders in its own parenthetical and never replaces
    `remote_addr`.** The header is caller-set, so it belongs to the same weaker
    class as `user_agent`; flattening it into the address would read as though
    the store had proven it.

    An item answered before the field existed, or by a caller that sent no user
    agent and no address, returns "" — the caller prints no line, which reads as
    "the store recorded nothing about the client" rather than as a blank client.
    """
    client = item.get("answered_client")
    if not isinstance(client, dict):
        return ""
    parts = []
    if client.get("user_agent"):
        parts.append(str(client["user_agent"]))
    if client.get("remote_addr"):
        parts.append("@ " + str(client["remote_addr"]))
    rendered = " ".join(parts)
    forwarded_for = client.get("forwarded_for")
    if forwarded_for:
        if rendered:
            rendered = f"{rendered} (forwarded_for: {forwarded_for})"
        else:
            rendered = f"forwarded_for: {forwarded_for}"
    return rendered


def describe_target(item):
    """The item's target, with the schema's fail-open reading of an empty one.

    ⚠️ An empty `target` reads as `operator`: that is the schema's own default
    and the same reading the controller's `IsOperator()` gives it. Printing the
    raw value would leave a pre-migration card looking like a tier the reader
    could not name — the ambiguity a woken manager needs resolved, not restated.
    """
    return (item.get("target") or "").strip() or "operator"


def cmd_poll(item_id, out=sys.stdout, answered_at=False, target=False):
    if not is_store_item_id(item_id):
        # ⚠️ Refused here rather than at the store's 404, and that placement is
        # the whole point: a short id and an unknown full id both printed
        # `FAILED: no such item <id>`, so a caller could not tell "you polled
        # the wrong id" from "the card is gone" — and read a live card as gone.
        # The exit code is 2 for the same reason: this is a bad argument, not a
        # failed lookup, and it must not read as the `1` a real absence returns.
        print(
            f"REFUSED: {item_id!r} is not a store item id — one is "
            f"{STORE_ITEM_ID_LEN} hex characters, and this is {len(item_id)}. "
            "A store id truncated by hand and the open-items ledger's own "
            "display id both land here. Neither is pollable and NEITHER MEANS "
            "THE ITEM IS GONE: poll the id from the post's `ITEM_ID:` line.",
            file=out,
        )
        return 2
    try:
        item = fetch_item(item_id)
    except urllib.error.HTTPError as err:
        # Handled here rather than in main so the message can name the item and
        # carry the store's explanation. A poll runs unattended on a loop tick,
        # so "FAILED: store returned 500" naming nothing is not something a
        # manager can act on. The 404 is the ordinary case: the item was
        # answered, closed or pruned between ticks.
        if err.code == 404:
            print(f"FAILED: no such item {item_id}", file=out)
        else:
            detail = err.read().decode(errors="replace")
            print(f"FAILED: store returned {err.code} for {item_id} -- {detail}", file=out)
        return 1
    except urllib.error.URLError as err:
        # `item_may_exist=False`, and the asymmetry with `_post_and_report` is the
        # point: a poll writes nothing, so a timeout here carries no ambiguity
        # about what the store holds. The timeout itself is still named as one —
        # measured 2026-10-12, `poll` printed the same `unreachable … (timed out)`
        # misreport that the post path printed.
        return _report_transport_failure(err.reason, False, out)
    except TimeoutError as err:
        return _report_transport_failure(err, False, out)
    except OSError as err:
        return _report_transport_failure(err, False, out)
    verdict, reason = attribution.classify(item)
    described = describe_answer(item)
    # `OPEN` is the one terminal that means "still unanswered", and it is
    # reached only when the record is still open AND carries neither an answer
    # nor an act. An item that moved but whose mover cannot be attributed falls
    # through to NOT_OPERATOR_ANSWERED rather than being read as open — failing
    # closed in that direction is what keeps a re-ask from looking like a lost
    # gate.
    #
    # ⚠️ **This branch IS keyed on `state`, and the 2026-09-27 note it replaces
    # is why.** That note argued the opposite: a record with no actor at all —
    # the reaped close — should reach OPEN, so a reap and an acknowledgement
    # stay distinguishable in the terminal. The reasoning holds; the terminal it
    # picked does not. A reap is not the only record with no actor. Every one of
    # these posts an empty body and lands here with no `answered_by`:
    # `sweep_dead_sessions` (attention-watcher.py:668), the compact-crossing
    # clear (:1327), a forwarded `SessionEnd` (:2991), and
    # `close_session_approval` (:1213) — and the last is not a producer exit at
    # all. So "no actor" cannot stand in for "open", and printing OPEN for it
    # made a reaped close read exactly like a live gate: measured 2026-10-27,
    # `poll` and `answer` disagreed about one card seconds apart because of it.
    #
    # The separation the old note protected survives, but on a different field,
    # and saying so plainly is the point of this paragraph. A reaped close now
    # falls through to NOT_OPERATOR_ANSWERED — and so does an acknowledgement,
    # the actor-carrying close (`state: closed` + `answered_by`, no
    # `answered_at`), which `answered-attribution.py` deliberately does not
    # treat as a release (pinned by
    # `test_ack_close_with_no_client_is_not_operator_answered`). The two stay
    # distinguishable by `ANSWERED_BY:` — an acknowledgement carries an actor
    # and a reap carries none — not by the terminal word. What the old branch
    # actually bought was a word that also meant "a live gate is waiting", and
    # that overload is what this change gives up. `state` is the only field that
    # can carry the open/not-open distinction: the store refuses an arm-caused
    # close of an open `permission` gate (attention-store-impl.go:1498-1506),
    # so the reaped record has no `answered_by` to read. A record whose `state`
    # is unreadable is not claimed as open either; failing closed is the point.
    # ⚠️ `described is None` is deliberately NOT part of this test. A card the store
    # reopened after a failed delivery keeps its stored answer, so `described` is the
    # answer content while `state` is `open` — and requiring `described is None` printed
    # `ANSWERED: <text>` for a gate that is live again. `state` is the field that decides,
    # and `answered-attribution.classify` now returns NOTHING for every open item.
    if (
        verdict == attribution.NOTHING
        and item.get("state") == "open"
    ):
        print("OPEN", file=out)
        # OPEN is exactly the state a manager faces when it needs to know whose
        # card it is looking at, so the flag covers this terminal too.
        if target:
            print(f"CARD_TARGET: {describe_target(item)}", file=out)
        # `OPEN` is true of the item and silent about whether the operator can
        # SEE it. The board is the operator's surface, and it withholds an
        # operator-targeted open row in four documented cases —
        # `attention-controller`'s `docs/attention-board.md` § Why they differ.
        # The answered twin is the one that withholds a row indefinitely: the
        # suppression is keyed on dedup key + payload against a DURABLE index,
        # so it outlives the twin's own record and refuses every later re-raise.
        # A manager polling such a re-raise read `OPEN` on every tick and waited
        # on a card that was never rendered. Measured 2026-12-13: 4 of 108
        # operator-targeted open items were withheld this way, all still
        # `state: open`.
        #
        # ⚠️ Scoped to `target == operator`: a `goal:`/`topic:` card is withheld
        # BY DESIGN, and reporting that as absent would fire on every manager
        # card. ⚠️ Printed only when the board read SUCCEEDED — `None` is "could
        # not read", never "absent" (see `fetch_board_ids`). A flag line rather
        # than a sixth terminal, following `CARD_TARGET:`: `OPEN` stays the one
        # word that means "still unanswered", and every existing consumer's
        # output is byte-identical when the board cannot be read.
        if describe_target(item) == "operator":
            board_ids = fetch_board_ids()
            if board_ids is not None and item_id not in board_ids:
                print("ON_BOARD: no", file=out)
        return 0
    answered_by = item.get("answered_by") or ""
    # The client evidence rides with the actor on every terminal that names an
    # actor: `answered_by` says which surface moved the item, this says which
    # client did — the distinction that separates a board click from a script.
    answered_client = describe_client(item)
    # `state`, never the word "closed": an attributed item that renders no
    # content is `answered` with nothing this renderer reads, and naming the
    # other state would misdescribe the transition that happened.
    # ⚠️ A `permission` item's answer IS its verdict — the store records
    # `decision` and no `answer` text — so a reader that stops at
    # `describe_answer` renders an answered permission card as carrying nothing,
    # which is the same line a failed delivery produces and reads as the bug it
    # is not. `decision` is deliberately not read inside `describe_answer` (that
    # function is named for the answer, and the schema says the two "neither
    # substitute for the other"), so it is rendered here, at the poll site.
    decision = item.get("decision")
    content = (
        described
        or (f"decision: {decision}" if decision else None)
        or f"(no answer content recorded; item is {item.get('state')})"
    )
    if verdict == attribution.ATTRIBUTED:
        print(f"ANSWERED: {content}", file=out)
        if answered_by:
            print(f"ANSWERED_BY: {answered_by}", file=out)
        if answered_client:
            print(f"ANSWERED_CLIENT: {answered_client}", file=out)
        # Opt-in, so every existing consumer's output is byte-identical. The fleet keeper
        # bounds how long an answered resume may wait from when the OPERATOR answered, not
        # from when the keeper first noticed — a keeper asleep for hours must not hand an
        # hours-old answer a fresh window.
        if answered_at and item.get("answered_at"):
            print(f"ANSWERED_AT: {item.get('answered_at')}", file=out)
        if target:
            print(f"CARD_TARGET: {describe_target(item)}", file=out)
        return 0
    # ⚠️ Two terminals of their own, from 2026-10-20. Both are answers the
    # operator GAVE, so neither is `NOT_OPERATOR_ANSWERED`, and neither is
    # `ANSWERED` — a decline is not an acceptance and a hidden close carries no
    # answer at all. The operator's ruling fixes the vocabulary at four: *"the
    # rest api is able to tell the session what the state is — accepted,
    # declined, skipped/hidden or not answered — one of these 4"*.
    #
    # ⚠️ Neither releases a gate, and a caller must read them the way it reads
    # `OPEN`. `DECLINED` used to arrive as `ANSWERED: declined (no answer
    # given)`, which every command gating on `ANSWERED:` treated as a release.
    if verdict == attribution.DECLINED:
        print(f"DECLINED: {content}", file=out)
        if answered_by:
            print(f"ANSWERED_BY: {answered_by}", file=out)
        if answered_client:
            print(f"ANSWERED_CLIENT: {answered_client}", file=out)
        if target:
            print(f"CARD_TARGET: {describe_target(item)}", file=out)
        return 0
    if verdict == attribution.HIDDEN:
        print("HIDDEN", file=out)
        if answered_by:
            print(f"ANSWERED_BY: {answered_by}", file=out)
        if answered_client:
            print(f"ANSWERED_CLIENT: {answered_client}", file=out)
        if target:
            print(f"CARD_TARGET: {describe_target(item)}", file=out)
        return 0
    # ⚠️ Not a failure of the poll — the poll succeeded and the item DID move.
    # It is a refusal to treat that movement as the operator's answer, so a
    # caller gating on this must read it the way it reads `OPEN`: the gate is
    # not released. Both terminals return 0 for that reason; a non-zero exit
    # would read as a broken poll and invite a retry.
    print(f"NOT_OPERATOR_ANSWERED: {content} -- {reason}", file=out)
    if answered_by:
        print(f"ANSWERED_BY: {answered_by}", file=out)
    if answered_client:
        print(f"ANSWERED_CLIENT: {answered_client}", file=out)
    if target:
        print(f"CARD_TARGET: {describe_target(item)}", file=out)
    return 0


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    sub = parser.add_subparsers(dest="cmd", required=True)

    post = sub.add_parser(
        "post",
        description=(
            "Post one card. A worker's post is refused and delivered to its "
            "nearest live manager unless the gate is operator-only by form, the "
            "manager declined, no manager above is live, or the manager did not "
            "answer within one round. Unknown never licences a post."))
    post.add_argument("--dedup-key", required=True)
    post.add_argument("--payload", required=True)
    post.add_argument("--context", default="")
    post.add_argument(
        "--vault",
        default="",
        help="the vault root the manager-first gate reads to resolve this "
             "session's goal. Optional: the worker-manager registration, then "
             "the configured vaults holding the session's goals, then the cwd",
    )
    post.add_argument(
        "--mechanism",
        default=MECHANISM,
        choices=POSTABLE_MECHANISMS,
        help="how this item is answered; default message. `ack` reports a "
             "condition and asks nothing (no input field, no options). "
             "`permission` is not offered: a permission gate is released only "
             "by an arm answer carrying resolved_by, which the board never "
             "sends, so a card minted here could not release one.",
    )
    post.add_argument("--option", action="append", default=[])
    post.add_argument("--recommend", default="")
    post.add_argument(
        "--force",
        action="store_true",
        help="post even when every --option names a manager-owned action "
             "(refused by default: such a card asks the operator to ratify a "
             "decision the asking session could have taken itself)",
    )
    post.add_argument(
        "--producer-id",
        default="",
        help="the session that owns this item and polls it back; default $CLAUDE_CODE_SESSION_ID",
    )
    post.add_argument("--producer-kind", default="session", choices=PRODUCER_KINDS)
    post.add_argument(
        "--liveness-ref",
        default="",
        help="<model>:<value> deciding whether the store prunes this item; default owner:<producer-id>",
    )
    post.add_argument(
        "--subject-page",
        default="",
        help="kind:vault:name — what the card is ABOUT when that is not the asking "
             "session (e.g. task:private-personal:Some Task Title). Omitted on the "
             "ordinary card, which is about itself.",
    )
    post.add_argument("--interrupt-class", default="pick")
    # The producer's declaration of how much care this deserves. Optional:
    # omitted, nothing is recorded and the board renders `decision`, which is
    # what every card posted before this flag existed reads as. The board may
    # render higher than whatever is passed here and never lower, so this is a
    # convenience for the poster rather than the safety rule itself.
    post.add_argument("--risk", default="", choices=("",) + RISKS)
    post.add_argument(
        "--expires-at",
        default="",
        help="RFC3339 deadline; default now + $ATTENTION_ASK_TTL_HOURS (24 h)",
    )
    # The `👤 You:` line this card answers, when the poster knows it. Optional:
    # omitted, nothing is recorded and the hook behaves exactly as it did before.
    post.add_argument("--closer", default="")
    # The session this card is ABOUT (not the asker), for the route rule: a card
    # offering `/reload-plugins` must name its target so the composer can tell
    # whether the manager could restart it instead. Required exactly then.
    post.add_argument(
        "--subject",
        default="",
        help="the session this card is about (id or prefix); required when an "
             "option or payload names /reload-plugins",
    )
    # The worker-side half of the manager-decline split. `attention-controller`
    # `cmd/approve-run` exits 6 with `DECLINED (manager): <id>` when a MANAGER
    # declined an approve card; the worker re-posts the question here with that
    # id, and the gate's `manager-declined` arm accepts it. ⚠️ The id is
    # VERIFIED against the store before it can lift the gate — see
    # `manager_decline_verdict`; a self-asserted id would be a provenance forge.
    post.add_argument(
        "--manager-declined",
        default="",
        help="the store item id of an approve card a MANAGER declined (the id "
             "in `DECLINED (manager): <id>`, exit 6). Verified against the "
             "store: approve-class, manager-tier by target, and not released",
    )

    batch = sub.add_parser("post-batch")
    batch.add_argument("--dedup-key", required=True)
    # `required=True` on an append action means "at least one occurrence", which
    # is the shape the batch needs: a batch of zero rows is not a question.
    batch.add_argument("--task", action="append", default=[], required=True)
    batch.add_argument("--context", default="")
    batch.add_argument(
        "--intro",
        default=None,
        help="replace the default lead-in sentence; the numbered rows follow it unchanged",
    )
    batch.add_argument(
        "--producer-id",
        default="",
        help="the session that owns this item and polls it back; default $CLAUDE_CODE_SESSION_ID",
    )
    batch.add_argument("--producer-kind", default="session", choices=PRODUCER_KINDS)
    batch.add_argument(
        "--liveness-ref",
        default="",
        help="<model>:<value> deciding whether the store prunes this item; default owner:<producer-id>",
    )
    batch.add_argument("--interrupt-class", default="pick")
    # Carried here as well as on `post`, because both reach the same
    # `_post_and_report` and therefore the same `post_question`: a flag on one
    # subcommand and not the other would leave the shared helper reading an
    # attribute half its callers never set.
    batch.add_argument("--risk", default="", choices=("",) + RISKS)
    batch.add_argument(
        "--expires-at",
        default="",
        help="RFC3339 deadline; default now + $ATTENTION_ASK_TTL_HOURS (24 h)",
    )

    decline = sub.add_parser("decline")
    decline.add_argument(
        "--worker", required=True,
        help="the session id of the worker whose question you are answering")
    decline.add_argument(
        "--dedup-key", required=True,
        help="the dedup key the worker's refused post used, so a later post "
             "can match this answer")
    decline.add_argument(
        "--declined", action="store_true",
        help="record a decline (condition b); omit to record an answer")
    decline.add_argument("--reason", default="")

    poll = sub.add_parser("poll")
    poll.add_argument("item_id")
    poll.add_argument("--answered-at", action="store_true",
                      help="also print `ANSWERED_AT: <rfc3339>` for an answered item (opt-in; "
                           "the default output is unchanged)")
    poll.add_argument("--target", action="store_true",
                      help="also print `CARD_TARGET: <value>` — the tier that must answer the card "
                           "(opt-in; the default output is unchanged)")

    args = parser.parse_args(argv)
    try:
        if args.cmd == "post":
            return cmd_post(args)
        if args.cmd == "post-batch":
            return cmd_post_batch(args)
        if args.cmd == "decline":
            return cmd_decline(args)
        return cmd_poll(args.item_id, answered_at=args.answered_at, target=args.target)
    except urllib.error.HTTPError as err:
        # Each command handles its own HTTP errors, so reaching here means the
        # failure predates the item lookup — which is why no item is named: this
        # branch cannot know one. It previously read `args.item_id`, which only
        # `poll` carries; that was unreachable rather than live, because
        # `cmd_post` catches its own HTTPError first. It was one refactor away
        # from an AttributeError, not a defect in the shipped path.
        print(f"FAILED: store returned {err.code}")
        return 1
    except urllib.error.URLError as err:
        # The backstop. `_post_and_report` and `cmd_poll` catch their own
        # transport failures, so reaching here means the failure predates the
        # store call — and a caller that never reached the store cannot know
        # whether an item was involved, so this claims no ambiguity. That is the
        # honest default: `item_may_exist=True` is a fact about the POST path,
        # and only the two commands that own that fact pass it.
        #
        # ⚠️ `HTTPError` is a `URLError` subclass and its clause above must stay
        # first, or every store rejection would be reported as a transport
        # failure. `TimeoutError` is not a `URLError`, so it needs its own clause
        # below — it is an `OSError`, and the ordering is what keeps the timeout
        # out of the unreachable wording.
        return _report_transport_failure(err.reason, False, sys.stdout)
    except TimeoutError as err:
        return _report_transport_failure(err, False, sys.stdout)
    except OSError as err:
        return _report_transport_failure(err, False, sys.stdout)


if __name__ == "__main__":
    sys.exit(main())
