#!/usr/bin/env python3
"""List Claude Code sessions that need the operator, joined to WezTerm panes.

Reads the attention store at `$ATTENTION_STORE_URL` (default `localhost:18080`)
when it answers, and falls back to the hook-written files when it does not, so a
stopped store blinds no manager. Which source answered is printed once.
  GET /api/1.0/attention  the store — authoritative for WHICH items are open; it
                      resolves the producer's liveness server-side and drops dead
                      askers as a side effect of the read
  <sid>.events.jsonl  append-only event log — one `open` line per item, one `close`
                      line when it clears; folded by `load_events()` into current
                      state. Also the join source for the event-time fields the
                      store deliberately does not carry (pane, cwd, host, transcript)
  <sid>.needs.json    the older one-file-per-session snapshot
  <sid>.tool.json     session inside a tool call (stale => probably stuck)
Sections:
  Needs you       — permission prompt or open question (oldest first)
  Probably stuck  — inside one tool call longer than --stuck-min (default 20)
  Reapable        — close gate whose anchored task is already finished
  Idle            — turn ended, waiting for a prompt (counted, never listed)
--jump PANE activates that WezTerm pane.

The feed answers "was a gate raised", never "is a gate open" — it is hook-written
and goes stale until the session's next tool call. Read the pane before reporting
any gate as open.

Only cards targeted at `operator` are rendered. The attention controller computes
each card's target (`goal:<title>` → `topic:<title>` → `fleet` → `operator`) and
climbs it one tier at `escalate_at`, so a manager-tier card is somebody else's to
answer and is not shown as the operator's. An empty target reads as `operator`, and
a row from the event-log fallback carries no target at all and is kept — the
fallback must not empty the feed (see `operator_targeted`).

A row is rendered only when its session is still live AND its pane still exists.
Liveness is read from the session registry `~/.claude/sessions/<pid>.json`, per
`vault-cli/docs/session-liveness.md`; the same source is read by the attention
store's `pkg/session-liveness-checker.go`. Pane existence alone is not liveness —
panes are renumbered and reused, and a session killed without `SessionEnd` leaves
its item open on a pane that outlives it, which is how orphans reached this feed.
"""
import argparse, glob, importlib.util, json, math, os, re, socket, ssl, subprocess, sys, time, urllib.error, urllib.parse, urllib.request
from datetime import datetime

STATE = os.environ.get("ATTENTION_STATE_DIR") or os.path.expanduser("~/.claude/state/attention")
OBSIDIAN = os.path.expanduser("~/Documents/Obsidian")
# The session registry: one `<pid>.json` per live session, deleted on exit, so its
# presence is the authoritative live-vs-exited probe. Overridable so the reader can
# be pointed at a fixture, and so a caller can mirror the store's own override.
SESSIONS_DIR = os.environ.get("SESSIONS_DIR") or os.path.expanduser("~/.claude/sessions")
PROJECTS_DIR = os.environ.get("PROJECTS_DIR") or os.path.expanduser("~/.claude/projects")
# Matched to vault-cli's per-session flock, per `session-liveness.md`. A transcript
# written inside this window counts as fresh.
LIVE_WINDOW = 5 * 60
# The sweep's `stalled` class needs a transcript-quiet bound, not only a task-file one:
# a session in a long turn writes its transcript continuously and edits its task file
# never, so task mtime alone reads it as stalled. Two consecutive sweeps at the loop's
# 15-min cadence. It shares its VALUE with `manager-predispatch`'s `STUCK_SECONDS`
# and nothing else — that rule measures the task file's mtime, this one the transcript's.
STALL_TRANSCRIPT_SECONDS = 30 * 60

# How long a posted-closer record stays authoritative. The echo it suppresses
# always lands at the END of the same turn as its post, so the window only has to
# outlast a turn. Unbounded, the record lives as long as the session id, so an
# IDENTICAL closer text re-raised on a genuinely later turn would be suppressed
# forever — "identity, not recency" is the right call for a *different* ask, but
# unbounded text equality is a weaker identity than it looks. Past the window the
# record is ignored and the closer is judged on its own merits.
def _ttl_from_env():
    """The posted-closer window, falling back to the default on a bad override.

    Guarded because this is a documented tunable, so an operator WILL set it, and
    an unguarded `float()` at module scope raises ValueError at import — killing
    the reader outright rather than costing it the window. The hook's
    `_ttl_from_env` carries the full rationale; the two halves must agree on the
    window, so the shape is mirrored here deliberately.
    """
    try:
        ttl = float(os.environ.get("ATTENTION_POSTED_CLOSER_TTL") or 6 * 3600)
    except ValueError:
        return 6 * 3600
    # `inf` and `nan` parse as floats but make every comparison false, so the
    # record would never expire — the same unbounded case a typo would have
    # caused, reached by a value that looks numeric. Zero and negatives would
    # silently disable suppression instead. Only a finite positive window is a
    # window; anything else falls back to the default rather than to no bound.
    if not math.isfinite(ttl) or ttl <= 0:
        return 6 * 3600
    return ttl


POSTED_CLOSER_TTL = _ttl_from_env()

# The attention store. Tried first; the event log is the fallback, so a stopped
# store degrades the feed rather than emptying it.
_HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(_HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def _ssl_context():
    """A verified TLS context from the CA bundle `claude-wrapper ca-bundle` names.

    The resolver lives in Go (`pkg/cabundle`): it prints the first of `$SSL_CERT_FILE`
    and the platform bundle paths that parses to at least one certificate, or nothing
    when none does — then the interpreter's default context is kept.
    """
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "ca-bundle"], capture_output=True, text=True, timeout=5)
        cafile = (proc.stdout or "").strip()
    except (OSError, subprocess.SubprocessError):
        cafile = ""
    if not cafile:
        return None
    try:
        return ssl.create_default_context(cafile=cafile)
    except (OSError, ssl.SSLError):
        return None

STORE = os.environ.get("ATTENTION_STORE_URL", "http://localhost:18080").rstrip("/")
# Short on purpose. The store is local, and this runs inside a manager's sweep:
# a hung store must cost a fallback, never a stalled manager. 3s is generous for
# a localhost socket and still far below any sweep's patience.
STORE_TIMEOUT = float(os.environ.get("ATTENTION_STORE_TIMEOUT", "3"))

# The watcher's working dir. It owns the enrichment records the store has no room
# for — `session_name`, `mode`, `owner`, `topic`, `task` — keyed by producer_id.
# The store carries exactly the schema's fourteen fields, so the name a manager
# reads off a row is joined from here, not fetched from the store.
WATCHER_DIR = os.environ.get("ATTENTION_WATCHER_DIR") or os.path.expanduser(os.path.join(
    os.environ.get("XDG_STATE_HOME") or "~/.local/state",
    "claude-supervisor",
    "attention-watcher",
))
ENRICHED = os.path.join(WATCHER_DIR, "enriched")
#: Pre-move enrichment dir, read as a fallback when the moved record is absent.
#: An explicit ATTENTION_WATCHER_DIR disables the fallback.
LEGACY_ENRICHED = (
    None
    if os.environ.get("ATTENTION_WATCHER_DIR")
    else os.path.expanduser(os.path.join("~/.claude/state/attention-watcher", "enriched"))
)

# The store's `answer_mechanism` enum is {message, permission, ack}; this
# reader's `kind` vocabulary is {permission, question}. `ack` maps to nothing —
# an acknowledgement is not a gate and must not be rendered as one. The mapping
# is the watcher's own (`MECHANISM`), inverted.
KIND_FROM_MECHANISM = {"permission": "permission", "message": "question"}

# The one `target` value this board renders. The controller computes a card's target
# from the producer's structural ownership and climbs it one tier at `escalate_at`;
# the operator is the terminal rung, so every other value belongs to a manager's
# feed. See `operator_targeted` for the two fail-open branches.
OPERATOR_TARGET = "operator"

# Rows rendered under `Needs you` before the list is cut. The manager reads a
# summary, not a wall — the point is to help the operator choose, and a reader
# that prints twenty-five undifferentiated rows has failed to triage rather than
# failed to report. `--all` lifts the cap.
CAP = 20

# The header line that says the store did not answer and the event log carried the
# read. Exported as a constant because a consumer that must not treat a fallback as
# a healthy empty queue matches THIS value, never the prose around it.
STORE_FALLBACK_NOTE = "store unreachable — reading event log"

# Which source answered the last `needs_source()` call: None for the store, or
# the one-line note printed when the fallback carried the read. A silent
# fallback would read as a working store and hide the outage.
SOURCE_NOTE = None

# Whether the last `needs_source()` store read SUCCEEDED -- True when the store
# answered (even with zero items), False when it raised and the event log carried
# the read. `board_flags()` reads it: an unreachable store must emit NO
# board-card flag, because "the store did not answer" and "the store answered and
# holds no card" are different facts and only the second is `board-card-missing`.
STORE_OK = None

# The event-log records the last `needs_source()` read folded. Held so
# `board_missing_gates()` can ask which gates the store did NOT carry without a
# SECOND `load_events()` -- that call globs and reads every session's log, and the
# two reads could disagree about what is open. `None` when the fallback carried the
# read, which is also when `board_missing_gates()` returns [].
STORE_EVENTS = None

# session_id -> enrichment record. One file per session, many items per session.
_ENRICHED_CACHE = {}

# sessions_dir -> {session_id: name}, or None when that dir cannot be read. The
# registry is read once per run and asked two questions of the same read — which
# sessions are live, and what each is called now.
_REGISTRY_CACHE = {}
# The same glob pass's `status` field, kept beside the names so `busy_session_ids()`
# reads the registry zero extra times. Two reads of this directory could disagree
# about which entries exist, which is why `read_registry()` shares one pass.
_REGISTRY_STATUS_CACHE = {}
# The same pass's FULL records (`pid`, `alive`, …), kept for `registry_records()`.
# `read_registry()` narrows each entry to its name because that is all the ownership
# check needs; the plausibility check needs the pid and the liveness verdict, and
# re-reading the directory for them would be the second instrument this module's
# header warns against — one glob, one read, three views.
_REGISTRY_RECORDS_CACHE = {}

# Closer verbs describing a parked wait rather than an open gate. `later (on
# <trigger>):` names the event that resumes the work; until it fires there is
# nothing for the operator to answer. Measured 2026-09-19: two such closers sat at
# the top of `Needs you` for over five hours, reported as neglect.
PARKED_VERBS = ("later (on ",)

# A close gate whose anchored task is finished is the operator's call but not an
# open gate — it is reapable, and is listed separately.
#
# Two closer forms are sanctioned and both must count. `vault-cli:sync-progress`
# Phase 6 emits `approve: /vault-cli:session-close` verbatim; the operator's global
# ⚪ DONE rule prescribes the `pick` form instead. Matching only the first silently
# ignored every session that followed the second (measured 2026-09-19, pane 17).
CLOSE_GATE = "approve: /vault-cli:session-close"
_CLOSE_TARGET = "/vault-cli:session-close"
# The first (recommended) disposition of a `pick` menu, up to the `· 2.` separator.
_PICK_FIRST = re.compile(r"^pick\s*[—–-]\s*1\.\s*(.*?)(?:\s*·\s*2\.|$)")

# `&nbsp;` is six literal characters, not whitespace, so strip() does not remove it.
_ENTITY = re.compile(r"&(?:nbsp|#160|#xa0);", re.I)
_PANE_REF = re.compile(r"\bpane\s*#?\s*(\d+)\b", re.I)
_TASK_LINK = re.compile(r"📌 Task: \[[^\]]*\]\(obsidian://open\?vault=[^&]+&file=([^)]+)\)")


def normalize_closer(text):
    """Reduce a closer verb to a comparable form.

    Panes have emitted `👤 You: &nbsp;&nbsp;&nbsp;&nbsp;nothing`. The entity is
    text, so `startswith("nothing")` missed it and a parked session was
    reclassified as an open question. Strip entities and collapse whitespace so
    the comparison sees the verb rather than its padding.
    """
    text = _ENTITY.sub(" ", text or "")
    return " ".join(text.split()).strip()


def is_parked_verb(detail):
    """True when a closer names the event that resumes the work.

    `later (on <trigger>):` is a parked wait: until that event fires there is
    nothing for the operator to answer, so it is not an open gate regardless of
    age. Measured 2026-09-19: two such closers sat at the top of `Needs you` for
    over five hours, reported as neglect.

    Checked on both paths on purpose. A parked closer reaches the feed two ways —
    re-derived from an `idle` record's transcript, or written straight in by the
    hook as `kind: "question"`. Both live instances measured 2026-09-19 arrived the
    second way, so a reclassify-only check would have missed every real one.
    """
    return normalize_closer(detail).startswith(PARKED_VERBS)


class StoreUnreachable(Exception):
    """The store did not answer. Retryable, and the event log covers it."""


def _parse_ts(value):
    """An RFC3339 timestamp as epoch seconds, or now when unparseable.

    `created_at` is `libtime.DateTime`, which marshals RFC3339Nano. Falling back
    to now is deliberate: a row with an unreadable timestamp must still render,
    and an age reading slightly young beats a row that vanishes.
    """
    try:
        return datetime.fromisoformat(str(value).replace("Z", "+00:00")).timestamp()
    except Exception:
        return time.time()


def store_items():
    """Open items from the attention store, or raise StoreUnreachable.

    The store is authoritative for WHICH items are open: it resolves the
    producer's liveness server-side and drops dead askers as a side effect of
    the read, so a dead producer costs this reader nothing. It is not
    authoritative for the event-time fields — `pane`, `cwd`, `host` and
    `transcript` belong to the event, not the session, so the store has no room
    for them and the hook wrote them on its own log line instead.
    """
    try:
        with urllib.request.urlopen(
            STORE + "/api/1.0/attention",
            timeout=STORE_TIMEOUT,
            context=_ssl_context(),
        ) as resp:
            return json.loads(resp.read().decode("utf-8") or "[]")
    except (urllib.error.URLError, OSError, ValueError) as e:
        raise StoreUnreachable(str(e)) from e


def enrichment(session_id):
    """The watcher's enrichment record for a session, or {}.

    This is where a row's `session_name` comes from. The store cannot carry it,
    so an absent record means an absent name — rendered absent, never guessed
    from the pane title or the session id.

    Cached per session: one file per session, but many items per session, and
    the caller runs inside a manager's sweep.
    """
    if session_id in _ENRICHED_CACHE:
        return _ENRICHED_CACHE[session_id]
    rec = {}
    for root in (ENRICHED, LEGACY_ENRICHED):
        if not root:
            continue
        try:
            with open(os.path.join(root, session_id + ".json"), encoding="utf-8") as f:
                rec = json.load(f)
            break
        except Exception:
            continue
    _ENRICHED_CACHE[session_id] = rec
    return rec


def normalize_store_item(item, events):
    """One store item as the record shape every classifier below already reads.

    The store is a THIRD producer of one shape, not a second code path:
    `answered()`, `is_open_gate()`, `is_reapable()` and `name_of()` stay
    untouched, so the store and the event log cannot drift apart in
    classification. Returns None for an item this reader has no kind for — an
    `ack` is an acknowledgement, not a gate, and rendering it as one would
    invent a block.
    """
    kind = KIND_FROM_MECHANISM.get(item.get("answer_mechanism") or "")
    if kind is None:
        return None
    # Join on `dedup_key`: the watcher sets it to the LOG's item_id, which is
    # what makes the event-time fields recoverable at all.
    ev = events.get(item.get("dedup_key") or "") or {}
    rec = {
        # The LOG's item_id, and the join key every classifier above already reads.
        # It is deliberately NOT the store's: `events` is keyed by the log's value,
        # so repointing this would silently break the event-time join.
        "item_id": item.get("dedup_key") or item.get("item_id"),
        # The STORE's own id, kept separately because it is the key that answers the
        # item. `attention-answer.py answer ITEM_ID` POSTs
        # /api/1.0/attention/{ITEM_ID}/answer, which resolves only against the store's
        # id — measured 2026-09-25, the two differ (`0f701f0b…` vs `f064a3c6…`), and a
        # handover built from `item_id` would be unresolvable by construction.
        "store_item_id": item.get("item_id") or "",
        "session_id": item.get("producer_id") or "",
        "kind": kind,
        "detail": item.get("payload") or "",
        "state": "open" if item.get("state") == "open" else "answered",
        "ts": _parse_ts(item.get("created_at")),
        "source": "store",
    }
    # The controller-computed tier that must answer this item. Absent stays absent,
    # like every other field here: the event-log fallback carries no target, and an
    # absent one must never read as "not the operator" (`operator_targeted`).
    if item.get("target") is not None:
        rec["target"] = item.get("target") or ""
    # Absent stays absent: only fields the event actually carried are copied, so
    # a missing pane is missing rather than defaulted to something plausible.
    for key in ("pane", "cwd", "host", "transcript", "event", "options", "tool_name"):
        if ev.get(key) is not None:
            rec[key] = ev[key]
    # The name the session actually holds, joined from the watcher's enrichment
    # record — the store has no room for it. Absent stays absent.
    enriched = enrichment(rec["session_id"])
    for key in ("session_name", "mode", "owner", "topic", "task"):
        if enriched.get(key):
            rec[key] = enriched[key]
    return rec


# The session_ids the STORE returned this run, INCLUDING rows the board does not
# render. `board_flags()` and `board_missing_gates()` ask "does a card exist for this
# session?", which is a question about the STORE — a `goal:`-targeted card is a real
# card — so the target filter must not turn its parked session into
# `board-card-missing`. None until a store read succeeds: the fallback must assert
# nothing about cards, exactly as `STORE_OK` does.
STORE_CARDED = None


def operator_targeted(rec):
    """Whether this row belongs on the operator's board.

    The attention controller computes a card's `target` at raise — `goal:<title>` →
    `topic:<title>` → `fleet` → `operator` — and climbs it one tier at its
    `escalate_at` (`docs/permission-allowlist.md` § *The target, and when the
    manager does not act*). The board's contract is the terminal rung only, so a
    card still addressed to a manager tier must not be presented as the operator's.

    Two fail-open branches, both deliberate. An EMPTY target reads as `operator`
    (the doc's rule, and what an older controller wrote). An ABSENT `target` key —
    the event-log fallback, a legacy `.needs.json` snapshot — is kept: a stopped
    store must blind no manager, and dropping a row for a field the fallback never
    carried would empty the feed exactly when it is the only thing answering.
    """
    target = rec.get("target")
    if target is None:
        return True
    return target in ("", OPERATOR_TARGET)


def needs_source():
    """Open items from the store, or from the event log when it is unreachable.

    The store is tried first and wins when it answers. The log is the fallback,
    and which one carried the read is recorded in SOURCE_NOTE for the caller to
    print: a fallback that announced nothing would be indistinguishable from a
    healthy store, which is the failure this exists to prevent.
    """
    global SOURCE_NOTE, STORE_OK, STORE_EVENTS, STORE_CARDED
    try:
        items = store_items()
    except StoreUnreachable:
        STORE_OK = False
        STORE_EVENTS = None
        STORE_CARDED = None
        SOURCE_NOTE = STORE_FALLBACK_NOTE
        # Stamp every row this fallback produced, so the ROW says where it came from.
        # The note above is printed once, before any row, and every row then renders
        # through the same `row()` a live read uses — so a manager could not tell a
        # replayed gate from a live one and acted on gates answered hours ago.
        # Measured 2026-09-27: a 7 s store read against this reader's 3 s timeout
        # rendered 18 rows where the live store held 2, and no row said which read
        # produced it. `row()` renders this stamp.
        replayed = load_events()
        for rec in replayed:
            rec["replayed"] = True
        return replayed
    SOURCE_NOTE = None
    STORE_OK = True
    STORE_EVENTS = load_events()
    events = {r.get("item_id"): r for r in STORE_EVENTS}
    out = []
    carded = set()
    for item in items:
        rec = normalize_store_item(item, events)
        if rec is not None:
            # Every item the store returned is a CARD, whether or not the board
            # renders it — collected before the target filter for that reason.
            carded.add(rec.get("session_id"))
            # The board renders the operator rung only. Measured 2026-12-07: a
            # `goal:`-targeted card rendered in the operator's list 1m54s before
            # its `escalate_at` — a question the routing was still holding, shown
            # as if it had earned operator attention. The manager tier reads the
            # same store itself (`gate-owner-filter.py` scopes by its own subject
            # against `GET /api/1.0/attention`), so nothing here withholds a row
            # from the surface that should have it.
            if not operator_targeted(rec):
                continue
            # ⚠️ Mark the row as STORE-VOUCHED. The store resolves the producer's
            # liveness server-side and drops dead askers as a side effect of this very
            # read (`store_items()`), so a row that came back from it has ALREADY had
            # its liveness decided — by the component that owns that question, with a
            # better signal than this reader has. `quiet_session_ids()` reads this flag
            # and declines to re-decide it. The flag exists because the reader's own
            # re-judgment was wrong for exactly the class this feed protects: a session
            # blocked on a gate writes nothing, so its transcript ages past
            # `LIVE_WINDOW`, so the reader called it `provably finished` and dropped
            # the row the operator was being waited on. Measured 2026-09-28 on pane
            # 2555: row rendered 09:46:48, gone 09:51:48, back 10:01:49 — while the
            # store held its open item throughout.
            rec["store_vouched"] = True
            out.append(rec)
    STORE_CARDED = frozenset(carded)
    # The store carries only the kinds the watcher pushes — `permission` and
    # `question`. `idle` is not one of them, and it is not dead weight: the
    # reader PROMOTES an idle record to a real gate by reading its transcript
    # (`reclassify_idle`), so a store-only read silently drops every gate that
    # arrives that way. Measured 2026-09-21: the log held 16 open `idle` items
    # the store never received. Take them from the log, where they still are.
    seen = {r.get("item_id") for r in out}
    for ev in events.values():
        if ev.get("kind") == "idle" and ev.get("item_id") not in seen:
            out.append(ev)
    return out


def load(suffix):
    """Attention records, minus this session's own.

    A session is never its own attention item: its gate is already in front of the operator
    in its own pane. Listing it makes a manager surface its own question as a peer's, and
    under the ask-here-relay-back rule it would then relay the answer into its own pane.
    Measured 2026-09-17: the fleet-loop session appeared in its own blocked list (tab 0).

    Reads the store first and the hook files second, deliberately. The store is
    authoritative for which items are open, and the hook-written formats are the
    fallback that keeps a stopped store from emptying the feed. Two hook formats
    coexist while the fleet rolls over and both are still read: the append-only
    event log (`<sid>.events.jsonl`, one `open` line per item and one `close`
    line when it clears) and the older `.needs.json` snapshot — a session that
    has not yet restarted still has the latter, and dropping that branch before
    the last one ages out would silently lose it. The `.needs.json` branch is
    removed only once no session writes it.
    """
    me = os.environ.get("CLAUDE_CODE_SESSION_ID", "")
    out = []
    covered = set()
    if suffix == "needs":
        for rec in needs_source():
            if me and rec.get("session_id") == me:
                continue
            covered.add(rec.get("session_id"))
            out.append(rec)
    for p in glob.glob(os.path.join(STATE, f"*.{suffix}.json")):
        try:
            d = json.load(open(p))
        except Exception:
            continue
        if me and d.get("session_id") == me:
            continue
        # A legacy snapshot for a session the primary source already covers is a
        # stale duplicate, not a second item: `.needs.json` holds one record per
        # session, so merging it re-adds a row the store (or the event log) has
        # already resolved — and the store's whole point is that it resolved it.
        # Sessions the primary source does NOT cover are still merged, which is
        # what keeps a not-yet-rolled-over session from vanishing.
        if d.get("session_id") in covered:
            continue
        out.append(d)
    return out


def load_events():
    """Fold each session's event log into its currently-open items.

    The log is append-only and never rewritten: `open` lines carry the item,
    `close` lines carry only the `item_id` they clear. An item is open exactly
    when its `item_id` has an `open` line and no matching `close`.

    `state` is reconstructed here rather than read from the record, so the whole
    downstream classification (`answered()`, `is_open_gate()`) keeps working
    unchanged against the new format — the record shape stays what every other
    function already expects.

    A malformed line is skipped, not fatal: the hook appends while this reads, so
    a torn final line is expected rather than exceptional.
    """
    out = []
    for p in glob.glob(os.path.join(STATE, "*.events.jsonl")):
        opened, closed = {}, set()
        try:
            with open(p, encoding="utf-8") as f:
                for line in f:
                    line = line.strip()
                    if not line:
                        continue
                    try:
                        r = json.loads(line)
                    except Exception:
                        continue
                    iid = r.get("item_id")
                    if not iid:
                        continue
                    if r.get("type") == "open":
                        opened[iid] = r
                    else:
                        closed.add(iid)
        except Exception:
            continue
        for iid, rec in opened.items():
            # `state` mirrors the old on-disk marker so `answered()` is unchanged.
            out.append(dict(rec, state="answered" if iid in closed else "open"))
    return out


#: The budget for one pane-list read, and for its single retry. Measured on this
#: machine with the exact command below:
#:
#:   2026-11-08, load 21–102 on 18 cores, 51–52 panes — 0.05, 0.09, 2.10, 6.20, 88.78 s
#:   2026-11-09, load 54.76 on 18 cores, 19 panes — 0.05–0.39 s over 12 runs
#:
#: The distribution is bimodal: a quiet mux answers in well under a second, a contended
#: one answers in tens of seconds. The old 5 s budget sat *inside* that tail, so a
#: healthy mux read as a dead one — measured three watcher deaths in 15 minutes on
#: 2026-11-08, every one printing "the mux socket is not answering" while direct probes
#: answered. 120 s clears the observed 88.78 s maximum by 35 %. The retry is deliberately
#: shorter: a read that has already burned 120 s is unlikely to need another 120 s, and
#: the 60 s poll loop should not stall for four minutes.
PANE_LIST_TIMEOUT = 120
PANE_LIST_RETRY_TIMEOUT = 30

#: Why the last `wezterm_panes()` returned `None`. `None` alone cannot say which failure
#: happened, and the two want different words: a timed-out read is a mux that is ALIVE and
#: slow, a non-zero exit is a socket that is NOT answering. The refusal in `main()` is the
#: one place a human reads that difference, and before this it asserted "not answering"
#: for both — a claim a timeout cannot support, and one that sends the operator to
#: restart a GUI that is running.
PANE_FAIL_TIMEOUT = "timeout"
PANE_FAIL_UNREADABLE = "unreadable"
_pane_read_failure = None


def pane_read_failure():
    """Why the last `wezterm_panes()` returned `None`, or `None` if it did not fail."""
    return _pane_read_failure


WRAPPER_BASE_ENV = "SUPERVISOR_WRAPPER_URL"
WRAPPER_DEFAULT_BASE = "http://localhost:18090"


def _wrapper_base():
    raw = (os.environ.get(WRAPPER_BASE_ENV) or WRAPPER_DEFAULT_BASE).strip()
    parsed = urllib.parse.urlparse(raw)
    if parsed.scheme not in ("http", "https") or not parsed.netloc:
        return WRAPPER_DEFAULT_BASE
    return f"{parsed.scheme}://{parsed.netloc}"


def _wrapper_get(path, timeout):
    """GET one claude-wrapper pane route, returning (status, text).

    A transport failure raises; a timeout raises TimeoutError so the caller can retry.
    """
    req = urllib.request.Request(_wrapper_base() + path, method="GET")
    try:
        with urllib.request.urlopen(req, timeout=timeout, context=_ssl_context()) as resp:
            return resp.status, resp.read().decode("utf-8")
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read().decode("utf-8", "replace")


def _wrapper_post(path, body, timeout):
    """POST one claude-wrapper pane route, returning (status, text)."""
    data = None
    headers = {}
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["content-type"] = "application/json"
    req = urllib.request.Request(_wrapper_base() + path, data=data, headers=headers, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=timeout, context=_ssl_context()) as resp:
            return resp.status, resp.read().decode("utf-8")
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read().decode("utf-8", "replace")


def activate_command(pane):
    """The one-line command that activates a pane through the claude-wrapper route."""
    return f"curl -fsS -X POST '{_wrapper_base()}/api/1.0/panes/{pane}/activate'"


def wezterm_panes():
    """The live panes as `pane id -> the wezterm record`, or `None` if the query failed.

    `None` is a distinct answer from `{}` — a failed pane list read cannot prove
    a pane is gone any more than it can prove one is live, so no caller may read it
    as "no panes exist". Same convention as `read_registry()` below, same reason.

    A timeout is a third answer again, and it is why this retries: the measured tail
    includes single reads of 6.20 s and 88.78 s, and one such outlier must not kill a
    60 s poll loop. Two attempts are made — the second at the shorter budget — and
    `pane_read_failure()` names which failure ended the read, so the refusal can say
    "slow" instead of asserting a dead socket.

    ⚠️ **Read `pane_read_failure()` on the statement right after a `None` return.** This
    resets it on ENTRY, so any intervening call silently flips the verdict — and
    `panes()` is exactly such an intervening caller.

    ⚠️ **Worst case is 150 s, not 120 s** — 2.5× the 60 s poll interval this exists to
    protect. That is deliberate: one skipped tick is cheap, a dead push channel is not.
    """
    global _pane_read_failure
    _pane_read_failure = None
    failure = PANE_FAIL_UNREADABLE
    for budget in (PANE_LIST_TIMEOUT, PANE_LIST_RETRY_TIMEOUT):
        try:
            status, body = _wrapper_get("/api/1.0/panes", timeout=budget)
        except (TimeoutError, socket.timeout):
            # The one failure a retry can fix: a contended mux answers late, and the
            # next attempt may well answer in time.
            failure = PANE_FAIL_TIMEOUT
            continue
        except urllib.error.URLError as exc:
            if isinstance(exc.reason, (TimeoutError, socket.timeout)):
                failure = PANE_FAIL_TIMEOUT
                continue
            failure = PANE_FAIL_UNREADABLE
            break
        except Exception:
            # Deterministic — an unreachable wrapper. A second attempt cannot help, and
            # `break` keeps the refusal honest: the timeout wording is then only reachable
            # when EVERY attempt timed out.
            failure = PANE_FAIL_UNREADABLE
            break
        if status != 200:
            if status == 500 and "signal: killed" in body:
                # The wrapper cut the read off at its own subprocess deadline: the
                # mux is slow, not dead — the same timeout the old budget named.
                failure = PANE_FAIL_TIMEOUT
                continue
            failure = PANE_FAIL_UNREADABLE
            break
        try:
            return {str(p["pane_id"]): p for p in json.loads(body)["panes"]}
        except (ValueError, KeyError, TypeError):
            failure = PANE_FAIL_UNREADABLE
            break
    _pane_read_failure = failure
    return None


def live_pane_ids():
    """Confirmed pane ids, or `None` when the query failed — see `wezterm_panes()`."""
    p = wezterm_panes()
    return None if p is None else set(p)


_IDENTITY = None


class _GoIdentity:
    """The registry reader, delegating to `claude-wrapper session-identity --json` — the Go
    home of `session-identity.py`'s `read_registry()`."""

    def read_registry(self, registry_dir=None):
        """`{sessionId: {pid, status, name, ..., alive}}`, or `None` when unreadable."""
        args = [CLAUDE_WRAPPER, "session-identity", "--json"]
        if registry_dir:
            args += ["--dir", str(registry_dir)]
        try:
            proc = subprocess.run(args, capture_output=True, text=True,
                                  timeout=_go_timeout())
            payload = json.loads(proc.stdout or "")
        except (OSError, ValueError, subprocess.SubprocessError):
            return None
        if not isinstance(payload, dict) or not payload.get("ok"):
            return None
        registry = payload.get("registry")
        return registry if isinstance(registry, dict) else {}


def _session_identity():
    """The one registry reader — `claude-wrapper session-identity --json`."""
    global _IDENTITY
    if _IDENTITY is None:
        _IDENTITY = _GoIdentity()
    return _IDENTITY




_FLEET_SESSIONS = None



def _pid_ttys():
    """pid → tty for every live `claude` process, or `None` when the query failed.

    ⚠️ The Go subcommand, not a Python module import: `claude-wrapper fleet-colours
    --pid-ttys` (`pkg/fleetcolours.PIDTTYsOf`) was this file's last use of the script. A failed query exits 1 and yields `None`, which the
    caller already treats as "cannot prove" rather than "nothing attached" — the two
    must never collapse, or a broken transport reads as an empty machine.
    """
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "fleet-colours", "--pid-ttys"],
            capture_output=True, text=True, timeout=30,
        )
        if proc.returncode != 0:
            return None
        return {int(k): v for k, v in json.loads(proc.stdout).items()}
    except (OSError, ValueError, subprocess.SubprocessError):
        return None

class _GoFleetSessions:
    """The age formatter, delegating to `claude-wrapper fleet-sessions --human-age` — the Go
    home of `fleet-sessions.py`'s `human_age()`."""

    def human_age(self, seconds):
        try:
            proc = subprocess.run(
                [CLAUDE_WRAPPER, "fleet-sessions", "--human-age", str(float(seconds))],
                capture_output=True, text=True, timeout=20)
            if proc.returncode != 0:
                raise ValueError("fleet-sessions --human-age exited %d" % proc.returncode)
            return (proc.stdout or "").strip()
        except (OSError, ValueError, subprocess.SubprocessError):
            return "%ds ago" % int(seconds)


def _dtach_snapshot():
    """One `claude-wrapper dtach-sessions` read (the dtach join maps), or `None`.

    The Go subcommand runs one `ps` and returns the join maps (`tty_by_pid`,
    `socket_for_pid`, `socket_for_tty`, `client_tty_for_socket`). Split out so a test
    can stub the read: `pane_table_implausible` calls it per check, and a unit test
    may not depend on the live process table.
    """
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "dtach-sessions"],
            capture_output=True, text=True, timeout=15)
    except (OSError, subprocess.SubprocessError):
        return None
    if proc.returncode != 0:
        return None
    try:
        maps = json.loads(proc.stdout)
    except ValueError:
        return None
    return maps if isinstance(maps, dict) else None


def _fleet_sessions():
    """The one age formatter — `claude-wrapper fleet-sessions --human-age`.

    `human_age()` is what `fleet-board.py` renders its `Inactive` column with, so a second
    formatter here would drift the digest's age from the board's.
    """
    global _FLEET_SESSIONS
    if _FLEET_SESSIONS is None:
        _FLEET_SESSIONS = _GoFleetSessions()
    return _FLEET_SESSIONS


def read_registry(sessions_dir=None):
    """The session registry as `session id -> the name it holds now`; `None` if unreadable.

    One read answers both questions the feed asks of this directory, so the two
    cannot disagree about which entries exist:

      * `live_session_ids()` takes the keys — an entry is deleted when its session
        exits, so presence means live.
      * the ownership check takes the values — the name the session holds *now*.

    The values are why this is a map rather than a set. `name` is rewritten on
    rename, while the watcher's enrichment record holds only the name as of the
    event, so the registry is the only source that survives a rename. Measured
    2026-09-21: a live session read `Sample Task` here against `Renamed Sample Task` in
    its enrichment record, the old name sitting in the registry's own
    `formerNames` — comparing a pane title against the snapshot marked that row
    unroutable while its pane was genuinely correct (1 false positive in 27).

    `None` is a distinct answer from `{}` — an unreadable registry cannot prove
    anything, so neither caller may read it as "nothing is there".
    """
    d = sessions_dir if sessions_dir is not None else SESSIONS_DIR
    if d in _REGISTRY_CACHE:
        return _REGISTRY_CACHE[d]
    # One reader for the whole plugin: `session-identity.py` owns the glob, the
    # `None`-on-unreadable rule and the pid check. Two instruments over one registry is what
    # let an 8-char prefix read as `ABSENT` on 2026-09-26 while its session was live, and
    # this reader was one of the copies.
    #
    # ⚠️ `alive` is deliberately NOT applied here. This feed's rule is **presence** — an
    # entry is deleted when its session exits — and that rule is out of this change's scope
    # (see the task's Out of Scope). The shared reader carries both signals so each caller
    # takes the one it owns; `live_session_ids()` is `set(registry)` either way, so applying
    # the pid check here would silently sweep items for a session whose entry outlived it.
    records = _session_identity().read_registry(d)
    if records is None:
        out, status = None, None
    else:
        out = {sid: rec.get("name") or "" for sid, rec in records.items()}
        status = {sid: rec.get("status") or "" for sid, rec in records.items()}
    _REGISTRY_CACHE[d] = out
    _REGISTRY_STATUS_CACHE[d] = status
    _REGISTRY_RECORDS_CACHE[d] = records
    return out


def registry_records(sessions_dir=None):
    """The full `session-liveness` records, or `None` when the registry is unreadable.

    The unnarrowed view of the same single read `read_registry()` performs, for
    callers that need a field the name/status maps drop — here `pid` (for the
    tty lookup) and `alive` (the three-state liveness verdict).

    ⚠️ `None` on an unreadable registry, and `None` again when the read never ran.
    Both are "cannot tell", never "nothing is there": the plausibility check fails
    OPEN on either, because refusing a feed on an unreadable registry would make a
    probe failure indistinguishable from the defect it looks for.
    """
    d = sessions_dir if sessions_dir is not None else SESSIONS_DIR
    if d not in _REGISTRY_RECORDS_CACHE:
        read_registry(d)  # one read populates all three caches
    return _REGISTRY_RECORDS_CACHE.get(d)


def live_session_ids(sessions_dir=None):
    """Session ids currently registered as live, or `None` if that cannot be told.

    A pane id is a lease, not an identifier — WezTerm renumbers and reuses them, so
    `str(rec["pane"]) in wezterm_panes()` answers "is some pane wearing this id", never "is
    the session that raised this item still running". A session killed without
    emitting `SessionEnd` (OOM, a killed worker, a crash) leaves its item open
    forever and its pane still alive, so pane-existence alone renders an item the
    operator can never clear. Measured 2026-09-21 against the live store: 4 such
    orphans were rendered, every one of them on a pane that still existed.

    The authority for liveness is the session registry `~/.claude/sessions/<pid>.json`
    — an entry is deleted when its session exits, so presence means live. This is the
    same source the attention store reads in
    `attention-controller/pkg/session-liveness-checker.go`; that file and
    `vault-cli/docs/session-liveness.md` are the rule, and this is its reader, not a
    second definition of it.

    `None` is a distinct answer from `set()`, and the distinction is the whole point:
    an unreadable registry cannot prove a session is dead, so reporting `set()` would
    sweep every legitimate item the moment the registry is absent. The caller keeps
    everything on `None` — the store's own rule at `session-liveness-checker.go:59-77`,
    where a failed read returns live rather than gone.
    """
    registry = read_registry(sessions_dir)
    return None if registry is None else set(registry)


def _transcript_age_read(sid):
    """`(age, failed)` — `age` is `inf` when the transcript is absent, `None` on a failed read.

    The two are different facts and only one of them is a reading. An absent transcript
    means nothing has ever been written for this session, which is honestly stale; a
    glob or stat that raised means the read did not happen, and reporting that as
    `quiet` is the same defect this module refuses one level up — an unreadable source
    rendered as a verdict. `session_transcript_age` keeps its `inf`-for-both contract
    for every existing caller; `--ages` reads the flag and reports `unknown`.
    """
    try:
        hits = glob.glob(os.path.join(PROJECTS_DIR, "*", f"{sid}.jsonl"))
    except Exception:
        return None, True
    if not hits:
        return float("inf"), False
    try:
        return time.time() - max(os.path.getmtime(h) for h in hits), False
    except Exception:
        return None, True


def session_transcript_age(sid):
    """Seconds since the session's transcript was last written; `inf` if absent.

    The second signal of the liveness rule. Unlike `fleet-sessions.py`'s
    `last_message_ts()`, which prefers the last transcript line's embedded
    `timestamp`, this reads the transcript file's own mtime — so `touch` moves this
    reading and not that one. The two answer different questions on purpose, and the
    idle check in `agents/goal-drive.md` reads this one. An absent transcript
    returns `inf` so it reads as stale, which is the honest answer: nothing has been
    written for a session with no transcript.

    Memoized: `quiet_session_ids()` asks per record, and several records share a
    session, so without this the same file is stat'ed once per item.
    """
    if sid in _AGE_CACHE:
        return _AGE_CACHE[sid]
    age, failed = _indexed_age_read(sid)
    if failed:
        age = float("inf")
    _AGE_CACHE[sid] = age
    return age


_AGE_CACHE = {}


def _transcript_index():
    """`{session id: [transcript paths]}` over `PROJECTS_DIR`, listed once; `None` on failure.

    `_transcript_age_read` globs `PROJECTS_DIR/*/<sid>.jsonl`, and each glob lists every
    project directory: measured 2026-12-07, `quiet_session_ids()` asked for 4,549 ids
    across 111 project dirs — ~500 k `lstat` calls, the largest syscall cost of a fleet-board
    render. One listing answers every id. Kept inside `_AGE_CACHE` (keyed on the dir) so
    whatever clears the age cache clears the index with it; the mtime itself is still read
    fresh per id, exactly as the glob path does.
    """
    key = ("__transcript_index__", PROJECTS_DIR)
    if key in _AGE_CACHE:
        return _AGE_CACHE[key]
    index = {}
    try:
        for proj in os.scandir(PROJECTS_DIR):
            # `glob`'s `*` skips dot-names on both levels; match it exactly.
            if proj.name.startswith(".") or not proj.is_dir():
                continue
            for entry in os.scandir(proj.path):
                if entry.name.endswith(".jsonl") and not entry.name.startswith("."):
                    index.setdefault(entry.name[: -len(".jsonl")], []).append(entry.path)
    except OSError:
        index = None
    _AGE_CACHE[key] = index
    return index


def _indexed_age_read(sid):
    """`_transcript_age_read` answered from `_transcript_index()`; the glob path on a failed listing."""
    index = _transcript_index()
    if index is None:
        return _transcript_age_read(sid)
    hits = index.get(sid)
    if not hits:
        return float("inf"), False
    try:
        return time.time() - max(os.path.getmtime(h) for h in hits), False
    except Exception:
        return None, True


def _resolve_session_id(sid):
    """`(full id, ambiguous)` — the digest renders 8-char prefixes, transcripts need the id.

    A prefix matching more than one transcript is reported rather than guessed: two
    sessions sharing a prefix would otherwise lend one session's age to the other. An
    argument that is not an id fragment at all is reported too — globbing it
    would treat `*`, `?` and `[` as metacharacters and `/` as a path step, so the read
    would silently widen past `PROJECTS_DIR`.
    """
    if len(sid) >= 36:
        if not re.fullmatch(r"[0-9a-fA-F-]{36}", sid):
            return sid, True
        return sid, False
    if not re.fullmatch(r"[0-9a-fA-F-]{1,35}", sid):
        return sid, True
    hits = {os.path.basename(p)[: -len(".jsonl")]
            for p in glob.glob(os.path.join(PROJECTS_DIR, "*", f"{sid}*.jsonl"))}
    if len(hits) == 1:
        return hits.pop(), False
    return sid, len(hits) > 1


def ages_row(sid):
    """One `--ages` row: `(sid8, seconds, human, quiet|active|ambiguous|unknown)`.

    Split out of `main` so each verdict is reachable from a test. The two failure
    shapes — an unresolvable id and a failed transcript read — must both be asserted
    as *not* `quiet`, and a subprocess test cannot make a read fail.
    """
    full, ambiguous = _resolve_session_id(sid)
    if ambiguous:
        # Never `quiet`: an unresolvable id read as quiet would render a live
        # session as stalled, the very defect this flag exists to remove.
        return sid[:8], "?", "?", "ambiguous"
    age, failed = _transcript_age_read(full)
    if failed:
        return sid[:8], "?", "?", "unknown"
    if math.isfinite(age):
        secs, human = str(int(age)), _fleet_sessions().human_age(age)
    else:
        secs, human = "inf", "no transcript"
    return sid[:8], secs, human, "quiet" if age >= STALL_TRANSCRIPT_SECONDS else "active"


def quiet_session_ids(records, live_ids):
    """Session ids that are provably finished — the `quiet` verdict of the rule.

    `quiet` is **both** signals, never one of them:

      * not in the registry (the session holds no `<pid>.json` entry), AND
      * its transcript is stale — last written more than `LIVE_WINDOW` ago.

    ⚠️ **Registry absence alone is not death, and reading it as death drops live
    work.** A headless worker is an in-process SDK `query()` inside the supervisor
    server: it holds no socket, so Claude Code never writes it a registry entry at
    all. Measured 2026-09-21: of the 21 headless workers the ledger called `running`,
    **0** appeared in the registry, while its 23 entries were interactive sessions
    only. So "absent from the registry" describes *every* headless worker, live or
    not, and a filter keyed on registry absence alone silently drops every gate a
    headless worker raises. The transcript is what separates the two cases — a live
    worker keeps writing it, a finished one stops. This is the documented decision
    table in `vault-cli/docs/session-liveness.md`, whose `stale + no process` row is
    exactly this predicate.

    `live_ids=None` means the registry could not be read; that cannot prove anything
    dead, so nothing is quiet.

    ⚠️ **A STORE-VOUCHED session is never quiet, and that is the whole correction.**
    `store_items()` resolves the producer's liveness **server-side** and drops dead
    askers as a side effect of the read, so a row that came back from a healthy store
    read has **already had its liveness decided** — by the component that owns that
    question. Re-deciding it here is not a second opinion; it is a **worse** one, and
    it is wrong for precisely the class this feed exists to protect: a session blocked
    on a gate writes nothing, so its transcript ages past `LIVE_WINDOW`, so the reader
    called it `provably finished` and **dropped the row the operator was being waited
    on** — the ask disappearing *because* nobody answered it. Measured 2026-09-28 on
    pane 2555: the row rendered at 09:46:48, `+LIVE_WINDOW` put its transcript stale
    at ~09:51, the row was gone at 09:51:48, and it returned at 10:01:49 once the
    session wrote again — while the store held its open item throughout. That is
    a recorded note § *A Liveness Signal the Watched
    Thing Must Maintain Fails for the Class That Is Blocked*. A larger `LIVE_WINDOW`
    only moves the cliff; re-judging a vouched row is the defect.

    ⚠️ **The clause must NOT be widened to "a session holding an open gate is never
    quiet".** That was tried first and the repo's own tests disprove it:
    `test_dead_session_with_live_pane_is_not_rendered` asserts that a session which is
    absent from the registry with a stale transcript and an open gate record must **not**
    render — and that record *is* an open gate by the text-only rule. **Blocked-live
    and dead are identical under registry-absence plus transcript-staleness**, so no
    predicate built on those two signals can separate them; only the store's own
    verdict can, which is why the flag above carries it. Do not re-propose the wider
    clause — it fails the same two tests.

    ⚠️ **The unvouched path keeps the old rule unchanged**, which is what keeps the
    orphan protection intact: rows from the log fallback (`replayed`) and the
    log-sourced `idle` promotions were never liveness-filtered by anything, so for
    them registry-absence plus staleness is still the best signal available.
    """
    if live_ids is None:
        return set()
    vouched = {
        rec.get("session_id")
        for rec in records
        if rec.get("session_id") and rec.get("store_vouched")
    }
    quiet = set()
    for rec in records:
        sid = rec.get("session_id")
        if not sid or sid in live_ids:
            continue
        if sid in vouched:
            continue
        if session_transcript_age(sid) > LIVE_WINDOW:
            quiet.add(sid)
    return quiet


def busy_session_ids(sessions_dir=None):
    """Session ids the registry marks `busy`; `set()` when that cannot be told.

    `busy` is the working state. A session parked on a prompt reads `waiting`, and one
    that has ended its turn reads `idle` -- so `busy` cannot be a session waiting on the
    operator, which is what makes it usable as a supersession signal. Measured
    2026-09-25 over the live registry: `idle` 15, `shell` 9, `busy` 4, `waiting` 1.

    Reads the same single glob pass as `read_registry()`, so the two can never disagree
    about which entries exist.

    `set()` on an unreadable registry, matching `quiet_session_ids()`: a failed read
    proves nothing, so the caller drops nothing.
    """
    d = sessions_dir if sessions_dir is not None else SESSIONS_DIR
    read_registry(d)
    status = _REGISTRY_STATUS_CACHE.get(d)
    if status is None:
        return set()
    return {sid for sid, value in status.items() if value == "busy"}


def turn_after_closer(rec):
    """True when the transcript holds a user or tool turn after its last closer line.

    A **position** read, not a contains read. Every real turn has tool calls in it, so
    "the transcript mentions a tool call" would supersede every panel; what matters is
    whether one lands *after* the closer. The closer is written by the `Stop` hook at
    the end of a turn, so anything after it is a new turn and the closer is stale.

    A later closer resets the reading: a session that took a turn and then parked again
    holds a fresh closer, and that panel is live.

    `False` when the transcript is unreadable -- the same rule as the registry reads: an
    absent probe proves nothing, so the row is kept rather than dropped.
    """
    return closer_turn_state(rec) is True


def closer_turn_state(rec):
    """`True` superseded · `False` the turn ended on the closer · `None` cannot tell.

    The three-state form of `turn_after_closer()`, for a caller that must not read
    "cannot tell" as "the turn ended": a `busy` session is parked only on positive
    evidence that its last closer is the last thing it did, because reading a stale
    closer off a running session would hand the operator a question it already left.
    `None` covers an unreadable transcript AND a tail window holding no closer at all.
    """
    sid = rec.get("session_id")
    path = rec.get("transcript")
    if not path and sid:
        path = next(iter(glob.glob(os.path.expanduser(
            f"~/.claude/projects/*/{sid}.jsonl"))), None)
    if not path or not os.path.exists(path):
        return None
    closer_at = -1
    superseded = False
    try:
        with open(path, "rb") as f:
            f.seek(max(0, os.path.getsize(path) - 200_000))
            for i, line in enumerate(f.read().decode("utf-8", "replace").splitlines()):
                try:
                    j = json.loads(line)
                except Exception:
                    continue
                kind = j.get("type")
                if kind == "assistant":
                    blocks = j.get("message", {}).get("content") or []
                    if any(isinstance(c, dict) and c.get("type") == "text"
                           and "👤 You:" in (c.get("text") or "") for c in blocks):
                        closer_at, superseded = i, False
                    elif closer_at >= 0 and any(isinstance(c, dict)
                                                and c.get("type") == "tool_use"
                                                for c in blocks):
                        superseded = True
                elif kind == "user" and closer_at >= 0:
                    superseded = True
    except Exception:
        return None
    if closer_at < 0:
        return None
    return superseded


def resumed_session_ids(records):
    """Sessions whose transcript shows a turn after their closer -- one read per session.

    Deduped deliberately: `records` carries several rows per session, and the tail read
    is a 200KB seek, so reading per record would repeat it for no new information.
    """
    seen = {}
    for rec in records:
        sid = rec.get("session_id")
        if sid and sid not in seen:
            seen[sid] = turn_after_closer(rec)
    return {sid for sid, resumed in seen.items() if resumed}


def is_superseded(rec, busy_ids=frozenset(), resumed_ids=frozenset()):
    """A rendered closer whose session has moved on -- nothing waits on the operator.

    Two independent signals, either sufficient:

      * the registry says the session is `busy` -- it is inside a turn; or
      * its transcript shows a user or tool turn after the closer.

    Each half covers what the other misses. The registry alone cannot speak for a
    headless worker (an in-process SDK `query()` holds no registry entry at all --
    measured 2026-09-21: 0 of 21 in the registry), which the transcript half covers;
    the transcript alone cannot speak for a session whose file is unreadable, which
    the registry covers.

    Deliberately **not** a parser. A session that is genuinely blocked emits the
    identical closer string, so no text rule can separate the two -- the signal has to
    come from session/turn state, which is why this reads neither `detail` nor the
    closer text.

    `False` for a record with no session id: there is nothing to look up, so it is kept.
    """
    sid = rec.get("session_id")
    if not sid:
        return False
    return sid in busy_ids or sid in resumed_ids


def is_live(rec, pmap, quiet):
    """A row is rendered only when its session is not provably finished AND its pane
    still exists.

    Both conditions are necessary. The pane check alone is what leaked the orphans;
    the session check alone would keep a row the operator cannot jump to, and the
    jump line is this feed's payload. `quiet` is a set of ids, and `None` (an
    unreadable registry) reads as empty — drop nothing. `pmap` follows the same
    convention: `None` is an unreadable pane list, which cannot prove a
    pane is gone, so the row is kept. Only a *readable* map that lacks the pane
    drops it — `{}` is a real "no panes exist" answer and still drops everything.

    ⚠️ **One class is exempt from the pane clause: a STORE-VOUCHED row with no pane.**
    A headless worker owns no pane by construction — `owned_pane()` refuses an
    unprovable pane, so the hook records `pane: ""` — and `""` is never a pane key, so
    this clause dropped every gate such a worker raised, one filter before `row()`,
    which already renders the actionable handover for a pane-less row
    (`answer_handover`, measured 2026-09-25). The store decides this row's liveness
    server-side and drops dead askers as a side effect of the same read
    (`store_items()`), so re-judging it here is the same worse-opinion defect
    `store_vouched` already corrects for transcript staleness — see
    `quiet_session_ids()`. Measured 2026-10-06: a parked headless worker's item sat
    `open`, `permission`-class, `pane: ""`, and the feed rendered no row in any
    section. The exemption is deliberately narrow — it needs BOTH an empty pane AND
    the store's own voucher, so an unvouched pane-less log row still follows the
    orphan rule.
    """
    if pmap is not None and str(rec.get("pane")) not in pmap:
        if rec.get("pane") or not rec.get("store_vouched"):
            return False
    return not quiet or rec.get("session_id") not in quiet


_TEXT_CACHE = {}
_BLOCKS_CACHE = {}

# How many trailing assistant text blocks the closer reader considers. A closer is the
# newest block carrying a `👤 You:` line; a block appended AFTER the turn ended — an idle
# compaction notice, a `recap:` block — must not hide it. The single-final-block read
# returned `class=none` whenever anything trailed the closer (measured 2026-11-28, panes
# 293 and 212). Bounded so a long transcript never becomes a whole-file scan; 8 is
# generous — a real turn appends at most one or two trailing blocks.
_CLOSER_BLOCK_SCAN = 8

# Lines that mark a block as a trailing notice rather than a turn's answer.
_COMPACTION_MARKERS = ("⮾ Compacted", "Compacted while idle")


def recent_assistant_texts(rec):
    """The last `_CLOSER_BLOCK_SCAN` assistant text blocks, oldest→newest, memoized.

    Always reads the full scan window and caches it whole, so a later single-block
    caller (`last_assistant_text`) cannot truncate the list the closer scan needs.
    """
    key = rec.get("session_id")
    if key is not None and key in _BLOCKS_CACHE:
        return _BLOCKS_CACHE[key]
    blocks = _read_recent_assistant_texts(rec, _CLOSER_BLOCK_SCAN)
    if key is not None:
        _BLOCKS_CACHE[key] = blocks
    return blocks


def last_assistant_text(rec):
    """The transcript's last assistant text block, memoized per session.

    Memoized because classification now asks for it more than once per record —
    `is_reapable()` resolves the live closer from it while `task_status_from_closer()`
    resolves the anchored task from it — and the read is a 200KB tail seek. The
    script is one-shot, so a per-run cache cannot go stale within a run.

    ⚠️ This is the SINGLE final block on purpose. `closer_from_transcript()` scans a
    bounded window (`recent_assistant_texts`) so a trailing compaction/recap block
    cannot hide a closer; the task-link and cap-refusal readers want the final block
    itself and keep it through this function.
    """
    blocks = recent_assistant_texts(rec)
    return blocks[-1] if blocks else ""


# Widening tail windows: most transcripts end their last assistant text inside the
# first 200 KB, but records written after a closer can outgrow it — pane 955's
# `later (on …)` closer sat behind ~260 KB of `attachment` records on 2026-10-19 and
# read as `transcript unreadable`. A window is widened only when it held no assistant
# text at all; the cap keeps a multi-GB transcript from being read whole.
_TAIL_WINDOWS = (200_000, 2_000_000, 20_000_000)


_PATH_CACHE = {}


def transcript_path(session_id):
    """The session's transcript file, or `None`. One resolver for every caller.

    Reads `PROJECTS_DIR`, the same root `session_transcript_age()` uses, so a
    `PROJECTS_DIR` override cannot make the closer read and the age probe consult
    different trees. Memoized: the synthetic `CLOSERS` pass asks once per session and
    the reader asks again per record.
    """
    if not session_id:
        return None
    if session_id in _PATH_CACHE:
        return _PATH_CACHE[session_id]
    path = next(iter(glob.glob(os.path.join(
        PROJECTS_DIR, "*", f"{session_id}.jsonl"))), None)
    path = path if path and os.path.exists(path) else None
    _PATH_CACHE[session_id] = path
    return path


def _transcript_mtime(session_id):
    """The transcript's mtime as epoch seconds, or now when it cannot be read.

    Used only as a row's age. A session with no readable transcript is still live —
    the registry says so — so an unreadable mtime must not drop the row.
    """
    try:
        return os.path.getmtime(transcript_path(session_id))
    except (TypeError, OSError):
        return time.time()


def _read_recent_assistant_texts(rec, limit):
    """The last `limit` assistant text blocks (oldest→newest); `[]` when unreadable.

    Reads the tail window that first holds any assistant text. A block is one
    assistant text `content` part; the caller decides which block is the closer.
    """
    path = rec.get("transcript") or transcript_path(rec.get("session_id"))
    if not path or not os.path.exists(path):
        return []
    try:
        size = os.path.getsize(path)
        with open(path, "rb") as f:
            for window in _TAIL_WINDOWS:
                f.seek(max(0, size - window))
                blocks = []
                for line in f.read().decode("utf-8", "replace").splitlines():
                    if '"type":"assistant"' not in line and '"type": "assistant"' not in line:
                        continue
                    try:
                        j = json.loads(line)
                    except Exception:
                        continue
                    for c in j.get("message", {}).get("content", []):
                        if isinstance(c, dict) and c.get("type") == "text":
                            blocks.append(c["text"])
                if blocks or window >= size:
                    return blocks[-limit:] if limit else blocks
    except Exception:
        pass
    return []


def _read_last_assistant_text(rec):
    blocks = _read_recent_assistant_texts(rec, 1)
    return blocks[-1] if blocks else ""


def _is_non_answer(block):
    """True when `block` is a trailing compaction/recap notice, not a turn's answer.

    A `⮾ Compacted while idle` line or a `recap:` block is appended AFTER the turn
    ends; it carries no `👤 You:` line of its own and must never be read as one.
    """
    body = block.strip()
    if not body:
        return True
    lines = [l.strip() for l in body.splitlines() if l.strip()]
    return all(
        any(marker in line for marker in _COMPACTION_MARKERS) or line.startswith("recap:")
        for line in lines
    )


#: A `📌` line counts as a condensed closer only when it also carries one of these, or an
#: `⏰ Ends:` -- see `_panel_closer()`. A bare `📌 Task:` anchor is on every session.
_STATE_TOKENS = ("🟢", "🟡", "🔴", "🔵", "⚪")

#: What a resume block's `Open decision:` reads when the block carries no decision. The
#: block's way of saying "nothing needed" is normalised into the `nothing …` form
#: `closer_class()` already recognises, rather than growing a second vocabulary.
_NO_DECISION = ("", "none", "nothing", "n/a", "-")


def _resume_closer(block):
    """The closer a `/vault-cli:post-compact` resume block carries, or "" when none.

    The block is a schema rather than a sentence: `commands/post-compact.md` fixes its
    four labels, forbids renaming them, and the block carries **no `👤 You:` line at all**
    -- by contract, not by omission. So every manager that compacted rendered as
    `class=none` and got an "unverifiable" card (measured 2026-12-08, pane 18).

    Of the four labels only `Open decision:` can name something the operator must settle;
    the other three are status. A decision that is empty / `none` / `nothing` is the
    block's way of saying the session needs nothing, so it is returned in the `nothing …`
    form `closer_class()` already understands.
    """
    decision = None
    for line in (block or "").splitlines():
        stripped = line.strip()
        if stripped.startswith("Open decision:"):
            decision = normalize_closer(stripped.split(":", 1)[1])
    if decision is None:
        # No `Open decision:` label -> this block is not a resume block at all. Returning
        # the "nothing" form here would class every ordinary block as a routine turn end
        # and erase `none` entirely.
        return ""
    if decision.lower() not in _NO_DECISION:
        return decision
    return "nothing — post-compact resume block"


def _panel_closer(block):
    """The newest closer a block renders in a *panel* shape, or "" when it renders none.

    Two shapes qualify, and both are missed by a `👤 You:`-only read:

    * A standalone `⏰ Ends:` line — a clock-bound wait declared on its own line.
    * A condensed `📌` line, which carries the state inline —
      `📌 No task anchor — goal manager · 🟡 WAITING on 3 workers · … · ⏰ Ends: …`. A
      manager that writes this never emits a `👤 You:` line at all (measured 2026-11-22,
      session `da114b4b`, three consecutive rounds of `unverifiable`).

    A `📌` line with no state token and no `⏰ Ends:` is the bare anchor line every session
    renders; returning it would class every row `ask`, so it is not a closer.
    """
    found = ""
    for line in (block or "").splitlines():
        stripped = line.strip()
        if stripped.startswith("⏰ Ends:"):
            found = stripped
        elif stripped.startswith("📌") and (
            "⏰ Ends:" in stripped or any(t in stripped for t in _STATE_TOKENS)
        ):
            found = stripped
    return found


def _closer_line(block):
    """The closer a single assistant block renders, in whichever dialect; "" when none.

    Ordered by specificity, and the order is the rule:

    1. A `👤 You:` line always wins -- it is the one shape that states the ask outright.
    2. A resume block is read only when no `👤 You:` line exists; its four labels are
       frozen and it carries no `👤 You:` line by contract.
    3. A condensed `📌` closer or a standalone `⏰ Ends:` line is returned whole. The
       caller extracts the declaration it needs (`declared-wait.py`'s `ends_text()`),
       rather than this function inventing a second extractor.
    """
    lines = [l.strip() for l in (block or "").splitlines() if l.strip()]
    you = [l for l in lines if l.startswith("👤 You:")]
    if you:
        return normalize_closer(you[-1].split(":", 1)[1])
    resume = _resume_closer(block)
    if resume:
        return resume
    return _panel_closer(block)


def closer_from_transcript(rec):
    """The newest closer line in the last N assistant blocks; "" when absent.

    The final block is read first (the historical read, and the seam every test stubs
    through `last_assistant_text`). Only when that block carries no closer — because a
    trailing compaction/recap notice was appended after the closer — does it scan the
    bounded window (`_CLOSER_BLOCK_SCAN`) for the newest block that does. The
    single-final-block read returned `class=none` whenever anything trailed the closer
    (measured 2026-11-28, panes 293 and 212).

    ⚠️ **The `👤 You:` prefix is one dialect among several, not the definition.** A
    closer is recognised in whichever shape the session's tier prescribes — see
    `_closer_line()`. Keying on the prefix alone reported a healthy session as `none`
    round after round (2026-11-22 condensed goal-manager closer; 2026-11-23 an
    `⏰ Ends:`-only closer; 2026-12-08 a post-compact resume block).
    """
    final = last_assistant_text(rec)
    if not _is_non_answer(final):
        got = _closer_line(final)
        if got:
            return got
    for block in reversed(recent_assistant_texts(rec)):
        if _is_non_answer(block):
            continue
        got = _closer_line(block)
        if got:
            return got
    return ""


#: The four shapes a session's turn can end on, as the digest's `CLOSERS` class
#: token. Only `ask` is a question for the operator; the other three exist so a
#: consumer can tell "this session asked nothing" from "nothing was captured".
#: `agents/fleet-drive.md` step 4a fail-closes a candidate with no `CLOSERS` row to
#: `unverifiable`, and without these classes a routine turn end is indistinguishable
#: from an uncaptured one.
CLOSER_CLASSES = ("ask", "routine", "parked-wait", "none")

#: The destructive verbs the routine-continue table's test 3 blacklists, applied to a
#: `routine` row as well. A `nothing …` closer is never promoted to a `BLOCKED` row
#: (`reclassify_idle` leaves it `idle`, and `is_open_gate` needs kind
#: permission/question), so step 4a test 4 can never fire on one and test 3 would
#: otherwise be skipped entirely — `nothing — approve: deploy prod` would reach
#: `revive` with no text test at all. Substring matching over-matches on purpose
#: (`produce` trips `prod`); the direction is fail-closed, an over-match is `ask`.
_DESTRUCTIVE = ("push", "merge", "deploy", "release", "tag", "apply", "buca",
                "kubectl", "delete", "rm ", "trade", "session-close", "prod")

#: The `⏰ Ends:` extractor's one home is the Go subcommand that replaced
#: `declared-wait.py` on 2026-12-12 (arguments, stdout and exit codes unchanged).
#: ⚠️ An ABSOLUTE default, never a bare name: a launchd-run sweep has
#: PATH=/usr/bin:/bin:/usr/sbin:/sbin and no CLAUDE_WRAPPER_BIN.
ENDS_MARKER = "⏰ Ends:"

CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)


def _go_timeout():
    """The outer subprocess timeout for a `claude-wrapper` read, ABOVE its internal ps budget.

    The Go `session-identity` read spends up to `SUPERVISOR_PS_BUDGET` seconds (default 20 s)
    inside its own `ps` probe and answers UNKNOWN when the budget is exhausted. An outer
    timeout equal to that budget kills the process at the same instant, before its answer is
    printed.
    """
    raw = os.environ.get("SUPERVISOR_PS_BUDGET", "")
    try:
        budget = float(raw)
    except ValueError:
        budget = 20.0
    if not (budget > 0) or budget == float("inf"):
        budget = 20.0
    return budget + 10.0


def ends_text(detail):
    """The `⏰ Ends:` declaration in `detail`, or "" when it declares none.

    ⚠️ **In-process on purpose, and this is the ONE place it is.** The slot is a pure
    string extraction: no store read, no verdict, no clock. Routing it through the
    binary made a per-row `subprocess` call whose failure mode is a silent `""` — a
    missing or stale `claude-wrapper` degraded every closer's class to `ask` with no
    error, which `test_closer_dialects` caught. The authority for the store read and
    the verdict is still `claude-wrapper declared-wait`; this mirrors only the marker
    extraction, and `test_closer_dialects` pins the two to agree.
    """
    if not isinstance(detail, str):
        return ""
    idx = detail.find(ENDS_MARKER)
    if idx < 0:
        return ""
    return detail[idx + len(ENDS_MARKER):].strip()


def closer_class(rec):
    """What this session's last turn ended on — `ask` | `routine` | `parked-wait` | `none`.

    Deliberately a SECOND question from `is_open_gate()`, never a replacement for it.
    `is_open_gate` answers "is the operator being asked something" — the feed's
    question, and the one that keeps a routine closer out of `Needs you`. This answers
    "what did the turn end on" — the digest's question, and the one `CLOSERS` needs in
    order to be read at all. Measured 2026-10-29 on round `2026-10-29T08-28-15Z`: 7
    parked rows, 4 `CLOSERS` rows, and the three uncaptured parked rows split across
    every class this function names — `nothing — I continue …` (routine), `later (on …)`
    (parked-wait), and no closer line at all (none) — so a consumer reading only
    "row present / row absent" could not tell a routine turn end from a lost capture.

    The split reuses the two filters `reclassify_idle()` already applies rather than
    re-deriving them: `startswith("nothing")` and `is_parked_verb()` are exactly the
    classes the digest must never nudge, and a second copy of the test here would let
    the two drift apart.

    ⚠️ **`ask` is a catch-all, not a verb list.** It is every closer that is neither a
    routine turn end nor a clock-bound park — including a plain status line
    (`👤 You: done — all green`, `waiting for CI`), which is not a question at all.
    That is deliberate and it is the safe direction: an unrecognised closer reaches the
    drive leg as `blocked`, never as `revivable`, and step 4a's routine-continue table
    is what re-admits the ones that only look like asks. Narrowing this to the
    documented verbs would make every unlisted closer `revivable`, which is the
    fail-open direction the `CLOSERS` fail-closed rule exists to prevent.
    """
    ask = closer_from_transcript(rec)
    if not ask:
        return "none"
    if is_parked_verb(ask):
        return "parked-wait"
    if ask.startswith("nothing"):
        # A `nothing …` closer that still names a destructive verb is self-
        # contradictory, and no later test can catch it — see `_DESTRUCTIVE`.
        return "ask" if any(v in ask.lower() for v in _DESTRUCTIVE) else "routine"
    if ends_text(ask):
        # A closer that names a re-probeable `⏰ Ends:` is a clock-bound wait, whatever
        # else the line carries. This is the condensed form — `📌 No task anchor — goal
        # manager · 🟡 WAITING on 3 workers · … · ⏰ Ends: …` — which has no `👤 You:`
        # line and which the prefix-only read called `none` for three consecutive rounds
        # (measured 2026-11-22, session `da114b4b`). Checked AFTER `nothing` on purpose:
        # a closer that explicitly says it needs nothing keeps its existing class, so
        # this branch can only ever move a row out of `ask`/`none`, never out of `routine`.
        return "parked-wait"
    return "ask"


def current_closer(rec):
    """The session's live closer text — re-derived from the transcript, not cached.

    `detail` is written once by the hook and never refreshed, so a hook-written
    `question` record goes stale the moment its session clears one gate and raises
    another. `reclassify_idle()` already re-derives from the transcript, but it
    returns early on `kind != "idle"`, so every hook-written gate kept the old text.
    Measured 2026-09-19: panes 338 and 254 carried a cleared `you run:` push gate in
    `detail` while their live closer was `approve: /vault-cli:session-close`.

    Falls back to `detail` when no transcript is readable, so a record whose session
    file is gone is classified on what the hook recorded rather than dropped.
    """
    return closer_from_transcript(rec) or (rec.get("detail") or "")


def posted_closer(session_id):
    """The closer this session already posted a card for, or "".

    A session that posts a card and then ends its turn with the same ask on its
    `👤 You:` line puts ONE ask on the board twice. The hook's `Stop` branch now
    declines to mint the echo and writes an `idle` row instead — but this reader
    promotes an `idle` row back to `question` from the transcript, so without
    this check it re-derives the very echo the hook suppressed and the row
    returns. Measured 2026-10-03: the store carried one item while the feed still
    rendered the echo.

    Written by `attention-ask`'s `record_posted_closer`. Absent or unreadable,
    this returns "" and the reader behaves exactly as it did before — the fix
    degrades to a no-op, never to a wrong suppression.

    Bounded by `POSTED_CLOSER_TTL` against the record's own `ts`, so the identity
    expires with the turn that produced it rather than lasting as long as the
    session id. A record past the window is ignored, not deleted.
    """
    if not session_id:
        return ""
    try:
        with open(
            os.path.join(STATE, f"{session_id}.posted.json"), encoding="utf-8"
        ) as f:
            rec = json.load(f)
    except Exception:
        return ""
    # Valid JSON is not necessarily an OBJECT. A list, string, number or null
    # parses cleanly and then raises `AttributeError` on `.get` — which is not a
    # TypeError, so the guard below would not catch it and a single bad file
    # would take the whole feed down. Same fail-open direction as the rest: an
    # unreadable record means the echo returns, never a wrong suppression.
    if not isinstance(rec, dict):
        return ""
    # A record with no usable `ts` is treated as expired rather than as
    # unbounded: failing open here means the echo returns, which is the safe
    # direction — the alternative suppresses a closer on an unreadable clock.
    # `OverflowError` is in the tuple because a bare integer literal of unbounded
    # size decodes to a Python `int`, and `float()` of one beyond the float range
    # raises it — neither a `TypeError` nor a `ValueError`, so it would escape
    # this function entirely and take the render down with it, the exact class of
    # failure this guard exists to prevent. `math.isfinite` below cannot help:
    # the raise happens before `ts` exists. The tuple is now total for JSON —
    # `float()` on a decoded str/int/float/bool/list/dict/None raises only these
    # three.
    try:
        ts = float(rec.get("ts") or 0)
    except (TypeError, ValueError, OverflowError):
        return ""
    # A future-dated `ts` makes the delta negative, so it would never exceed the
    # TTL and the record would stay authoritative indefinitely — the unbounded
    # case the docstring above says it prevents. A clock-skewed or buggy poster
    # is enough to trigger it, so anything meaningfully ahead of now expires too.
    # Mirrors the hook's guard; the two halves must agree on the window. The
    # counterpart is NOT in this repository — it is `hooks/attention-log.py` in
    # `bborbe/claude` (its `Stop` branch), so a reader here has no local file to
    # follow and the agreement cannot be verified from this worktree.
    #
    # `NaN` reaches the same unbounded case by another route, so it is rejected
    # here rather than left to the comparisons: `json.load` accepts a bare `NaN`
    # by default (`allow_nan=True` on decode), and `nan > x` and `x - nan > y`
    # are BOTH False — a non-finite `ts` would pass every clause below and keep
    # the record authoritative forever. That is the identical reasoning applied
    # to the TTL override above ("inf and nan parse as floats but make every
    # comparison false"), and it has to hold for the record's own clock too.
    # `isfinite` covers `inf` and `-inf` with it.
    now = time.time()
    if not math.isfinite(ts) or ts > now + 60 or now - ts > POSTED_CLOSER_TTL:
        return ""
    # A record is a local hint written by another process, so its shape is not
    # guaranteed: `normalize_closer` calls `.sub()` on the value and raises on a
    # non-string, which would take the whole feed down for one bad file.
    closer = rec.get("closer")
    if not isinstance(closer, str):
        return ""
    return normalize_closer(closer)


def reclassify_idle(rec):
    """Stop hook may predate the closer-panel rule; re-derive from the transcript.

    Handles the two text-only false-positive classes. A closer that is absent,
    `nothing`, or a `later (on <trigger>):` parked wait is left as `idle` — it is
    genuinely idle, and stays out of the gate list.
    """
    if rec.get("kind") != "idle":
        return rec
    ask = closer_from_transcript(rec)
    if not ask or ask.startswith("nothing") or is_parked_verb(ask):
        return rec
    # Identity, not recency: a closer carrying a DIFFERENT ask than the one this
    # session posted must still reach the board, so the comparison is on the text
    # the poster recorded rather than on "this session has a card".
    if ask == posted_closer(rec.get("session_id")):
        return rec
    return dict(rec, kind="question", detail=ask)


def answered(rec):
    """True once the hook marked the record answered — the operator has acted."""
    return rec.get("state") == "answered"


def read_status(path):
    """The `status:` value from a vault task's frontmatter, or None."""
    try:
        with open(path, encoding="utf-8") as f:
            head = f.read(4000)
    except Exception:
        return None
    if not head.startswith("---"):
        return None
    parts = head.split("---", 2)
    if len(parts) < 3:
        return None
    m = re.search(r"^status:\s*(\S+)", parts[1], re.M)
    return m.group(1).strip().strip("\"'") if m else None


def task_status_from_closer(rec):
    """`status:` of the vault task this session anchored, read from its closer.

    The closer names its own task (`📌 Task: [..](obsidian://open?vault=..&file=..)`),
    so no vault scan is needed. Returns None when there is no anchor or the file is
    not on disk — which keeps the record an open gate rather than suppressing it.
    """
    m = _TASK_LINK.search(last_assistant_text(rec))
    if not m:
        return None
    rel = urllib.parse.unquote(m.group(1))
    for vault in sorted(glob.glob(os.path.join(OBSIDIAN, "*"))):
        path = os.path.join(vault, rel + ".md")
        if os.path.exists(path):
            return read_status(path)
    return None


def is_close_gate_closer(text):
    """A closer whose decision is closing this session.

    Both sanctioned forms count — the `approve:` form and the `pick` form.

    Rejected on purpose, one for each direction of error:
      * a `later (on <trigger>):` line that merely mentions session-close — that is
        a deferral, not a close gate. `is_parked_verb()` is checked first, so
        widening a prefix test into a containment test cannot turn a parked wait
        into a close gate. This is the trap: a false-negative fix becoming a false
        positive.
      * a `pick` menu whose first/recommended disposition is not session-close —
        the operator is being offered other work, so it is not a close gate. The
        fleet emits these routinely (`pick — 1. keep SC3 as designed; …`).
    """
    text = normalize_closer(text)
    if not text or is_parked_verb(text):
        return False
    if text.startswith(CLOSE_GATE):
        return True
    m = _PICK_FIRST.match(text)
    return bool(m) and _CLOSE_TARGET in m.group(1)


def is_reapable(rec, task_status):
    """A close gate whose anchored task already reads `status: completed`.

    The close is genuinely the operator's call, so it stays visible — but the work
    is done and nothing is blocked, so it is not an open gate. Listed separately
    rather than counted under `Needs you`.

    Reads the *live* closer rather than the record's cached `detail`, and accepts
    both sanctioned close forms — the two defects measured 2026-09-19, which left
    `Reapable (0)` while three finished sessions sat in `Needs you` in the same run.

    Fails safe: no resolver, or an unresolvable task, leaves it an open gate.
    """
    if not is_close_gate_closer(current_closer(rec)):
        return False
    if task_status is None:
        return False
    return task_status(rec) == "completed"


def names_peer_gate(rec, open_panes):
    """True when this closer restates another pane's gate rather than raising its own.

    A session relaying "the approval in pane 285 is yours alone" is not a second
    decision — pane 285 already carries it, and the operator's action belongs
    there. Suppressed only when the named pane is *itself* an open gate in this
    run, so a closer that merely mentions a pane id (a ticket reference, a log
    line) is left alone and a real gate is never silently eaten.
    """
    if not open_panes:
        return False
    mine = str(rec.get("pane"))
    for named in _PANE_REF.findall(rec.get("detail") or ""):
        if named != mine and named in open_panes:
            return True
    return False


def is_rendered_panel(rec):
    """A closer panel the `Stop` handler rendered — not a parked gate.

    `kind` cannot tell them apart: the `Stop` panel path and the `Notification`
    elicitation path both write `kind="question"` with an identical `cleared_by`
    (`{"event": "UserPromptSubmit"}`), and the two `idle` paths collide the same
    way. The writer is recorded in `event`: `Stop` means the session ended its
    turn and rendered a line describing what waiting looks like; anything else
    is a real parked tool call.

    A record with no `event` predates the marker and keeps the old behaviour —
    counted as a gate — so nothing is silently reclassified by this change.
    """
    return rec.get("event") == "Stop"


def is_open_gate(rec, open_panes=frozenset(), task_status=None, include_panels=False):
    """A gate the operator has not answered yet.

    The record carries `state` ("open" until its answering event fires, then "answered")
    and `cleared_by`, naming that event. The old rule was file-existence — the hook
    deleted the record on ANY later event, so a background task completing erased an open
    gate and the pane vanished from the feed with nothing left to classify. Reproduced
    2026-09-18 on a throwaway pane: Stop wrote the gate, PostToolUse removed it, and the
    feed could not tell that apart from the operator having answered.

    `open_panes` and `task_status` carry the context the context-dependent classes
    need; both default to absent, which degrades to the text-only rule.

    `include_panels` is the one knob that separates a *block* from a *soft signal*.
    A rendered closer panel is not waiting on the operator, so it must not be
    counted as a block — but it must still be listed, or `/who-needs-me` silently
    starts hiding panes. Callers pass True to enumerate the panel group through
    this same predicate, so the two surfaces cannot disagree about which rows are
    panels.
    """
    if answered(rec) or rec.get("kind") not in ("permission", "question"):
        return False
    if is_parked_verb(rec.get("detail")):
        return False
    if is_reapable(rec, task_status):
        return False
    if names_peer_gate(rec, open_panes):
        return False
    if is_rendered_panel(rec) and not include_panels:
        return False
    return True


def rendered_panels(records, open_panes=frozenset(), task_status=None,
                    busy_ids=frozenset(), resumed_ids=frozenset()):
    """The Rendered-panels list: closers still waiting on the operator, oldest first.

    One home for the composition, so `main()`'s render and any test asking "is this row
    listed" cannot drift apart -- the same reason `is_open_gate(include_panels=True)` is
    already shared between the block count and this list rather than written twice.

    A superseded row leaves the list. The sibling rule that forbids hiding panes
    ("panel rows stay visible ... a panel disappearing from the render is a failure of
    this criterion, not a pass") protects a **live** closer panel; a superseded row is
    no longer a panel row, so removing it is a reclassification, not a hidden pane. The
    `busy`/`resumed` sets are the only input that can remove one, and both are empty
    when their probe fails -- so a blind reader lists more, never fewer.
    """
    return sorted([r for r in records
                   if is_rendered_panel(r) and not answered(r)
                   and not is_superseded(r, busy_ids, resumed_ids)
                   and is_open_gate(r, open_panes=open_panes, task_status=task_status,
                                    include_panels=True)],
                  key=lambda r: r["ts"])


# --- Cause classification ---------------------------------------------------
#
# The feed answers "is a gate open". This answers "WHY is this pane parked" -- a
# SECOND AXIS, not a rival to the runbook's A-E gate triage classes
# (`65 Runbooks/Manager Session.md` § Gate triage -- who clears what). A-E says who
# may CLEAR a gate; this says why the pane is PARKED. The two co-occur on one pane
# -- a pane can be class D and `board-card-expired` at once -- so folding either
# into the other would drop a dimension rather than simplify.
#
# One cause class per parked pane, first match wins. Board flags are orthogonal and
# layer on top.

CAUSE_OPERATOR = "awaiting-operator"
CAUSE_TASK = "waiting-on-task"
CAUSE_CLOCK = "waiting-on-clock"
CAUSE_CAP = "cap-blocked"
CAUSE_UNKNOWN = "unknown"
CAUSE_CLASSES = (CAUSE_OPERATOR, CAUSE_TASK, CAUSE_CLOCK, CAUSE_CAP, CAUSE_UNKNOWN)

FLAG_CARD_MISSING = "board-card-missing"
FLAG_CARD_EXPIRED = "board-card-expired"

CAUSE_STATE_DIR = os.environ.get("WHO_NEEDS_ME_STATE_DIR") or os.path.expanduser(os.path.join(
    os.environ.get("XDG_STATE_HOME") or "~/.local/state",
    "claude-supervisor",
    "who-needs-me",
))
CAUSE_STATE_PATH = os.path.join(CAUSE_STATE_DIR, "causes.json")
#: Pre-move cause tally, read as a fallback when the moved file is absent.
#: An explicit WHO_NEEDS_ME_STATE_DIR disables the fallback.
LEGACY_CAUSE_STATE_PATH = (
    None
    if os.environ.get("WHO_NEEDS_ME_STATE_DIR")
    else os.path.expanduser(os.path.join("~/.claude/state/who-needs-me", "causes.json"))
)

# Distinct DAYS a class must recur before "no owning task" is worth raising. One
# run is one invocation, deduped per calendar day, so the attention watcher's
# polling cannot inflate the count -- without the dedup, a class seen on three
# consecutive sweeps of one afternoon would read as recurring.
OWNER_TASK_THRESHOLD = 3

# The supervisor's spawn-cap refusal, as the manager's own transcript records it.
# The manager pair (`docs/fleet-surface.md` § Spawn a worker item 5) and the worker pair
# (`maxWorker*`). ⚠️ BOTH spellings of each axis, because the pre-rename names still parse
# and a refusal can name either: matching only the current names drops a relayed
# worker-cap refusal to `unknown`, which reads as "no cause found" rather than "capped".
_CAP_REFUSAL = re.compile(
    r"maxWorker(Soft|Hard)|maxManagers(Soft|Hard)|maxConcurrent(Hard)?", re.I
)

_TRIGGER = re.compile(r"later\s*\(on\s+([^)]+)\)", re.I)


def cause_class(rec, open_panes=frozenset(), task_status=None):
    """Why this pane is parked -- one class from `CAUSE_CLASSES`.

    Order is load-bearing: it mirrors `is_open_gate`'s own exclusions, so the two
    cannot disagree about which rows are gates.

      1. `is_parked_verb` FIRST -- a `later (on <trigger>):` closer. Checked before
         the gate test because `is_open_gate` already excludes it; classifying it
         `awaiting-operator` would invent a gate the feed does not list.
      2. a peer-gate restatement -- the session waits on ANOTHER pane's decision.
         Today `is_open_gate` suppresses these rows entirely; naming them here is
         the point of the class, not a leak.
      3. `is_open_gate` -- the pane holds a decision only the operator can make.
      4. the spawn cap.
    """
    if is_parked_verb(rec.get("detail")):
        return CAUSE_CLOCK
    if names_peer_gate(rec, open_panes):
        return CAUSE_TASK
    if is_open_gate(rec, open_panes=open_panes, task_status=task_status,
                    include_panels=True):
        return CAUSE_OPERATOR
    if _cap_blocked(rec):
        return CAUSE_CAP
    return CAUSE_UNKNOWN


def _cap_blocked(rec):
    """A manager whose spawn the cap refused.

    Read from the TRANSCRIPT, not from the live config: the config says what the
    cap IS, the transcript says whether THIS session hit it, and only the second is
    a reason a pane is parked. A config-only test would label every manager
    `cap-blocked` whenever the fleet merely sits at the cap.
    """
    if (rec.get("role") or "").lower() != "manager":
        return False
    return bool(_CAP_REFUSAL.search(last_assistant_text(rec) or ""))


def cause_label(rec, cause, peers=None, pmap=None, registry=None):
    """The class plus its parameter: `waiting-on-clock 2026-10-15`.

    A class whose parameter does not resolve renders BARE rather than with a
    placeholder -- `waiting-on-task` with no resolvable peer is still true, and
    inventing a name for it is the stale join `pane_for()` warns about.
    """
    if cause == CAUSE_CLOCK:
        m = _TRIGGER.search(rec.get("detail") or "")
        return f"{cause} {m.group(1).strip()}" if m else cause
    if cause == CAUSE_TASK:
        peer = _peer_pane(rec, peers or [])
        if peer:
            return f"{cause} {name_of(peer, pmap or {}, registry)}"
    return cause


def _peer_pane(rec, peers):
    """The peer record this closer restates, or None."""
    mine = str(rec.get("pane"))
    named = set(_PANE_REF.findall(rec.get("detail") or "")) - {mine}
    for r in peers:
        if str(r.get("pane")) in named:
            return r
    return None


def board_flags(rec, cause, carded=None, store_ok=True):
    """Board-hygiene flags for a pane, orthogonal to its cause class.

    `carded` is the set of session_ids the STORE returned this run -- the set a
    board card exists for. It is passed in rather than re-derived here, so a
    caller cannot accidentally compute it from a list that has already been
    filtered.

    ⚠️ **A FAILED STORE READ EMITS NO FLAG.** `store_items()` raises
    `StoreUnreachable`; collapsing that to "no card" would mark every parked pane
    `board-card-missing` during an outage -- the `docs/pane-reads.md` rule ("Return
    None on failure -- never {} / [] / 0; callers must not re-collapse with
    `or {}`"). `store_ok=False` is that distinction, and it is why the parameter is
    a boolean rather than the caller passing an empty set.
    """
    if cause != CAUSE_OPERATOR or not store_ok:
        return []
    sid = rec.get("session_id")
    if sid in (carded or set()):
        return []
    # A card was posted and is no longer open: expired, not never-created. The
    # distinction is the whole reason `posted_closer` is consulted rather than the
    # store alone -- an empty store is otherwise the same shape either way.
    return [FLAG_CARD_EXPIRED] if posted_closer(sid) else [FLAG_CARD_MISSING]


def store_session_ids(records):
    """The session_ids the STORE returned this run -- the set a card exists for.

    Read from the store read's own snapshot (`STORE_CARDED`), not from `records`:
    the board drops rows it does not render, and a `goal:`-targeted card is still a
    card, so deriving this from the rendered rows would mark that session
    `board-card-missing`. Falls back to the provenance scan when no store read has
    run in this process (`STORE_CARDED is None`), which keeps the function usable on
    an explicit record list.
    """
    if STORE_CARDED is not None:
        return set(STORE_CARDED)
    return {r.get("session_id") for r in records if r.get("store_vouched")}


def board_missing_gates(records, open_panes=frozenset(), task_status=None,
                        busy_ids=frozenset(), resumed_ids=frozenset()):
    """Open gates the EVENT LOG holds and the STORE did not return.

    These are the panes the board hid: the session is parked, the hook logged the
    gate, and no card is open for it. They are deliberately NOT folded into
    `Needs you`, and the separation is the design rather than a convenience:

      * the store read resolves the producer's liveness **server-side** and drops
        dead askers as a side effect of that read, which is why `store_vouched`
        exists and why `quiet_session_ids()` declines to re-judge a store row.
        Measured 2026-09-28 on pane 2555: a session blocked on a gate writes
        nothing, its transcript ages past `LIVE_WINDOW`, and this reader called a
        LIVE gate `provably finished` and dropped the row the operator was being
        waited on. Folding event-log rows into `blocked` would re-admit exactly
        those rows.
      * so they get their own section, where a mis-judged row costs one visible
        extra line instead of a wrong block count. Callers still pass these
        through `is_live()` -- the re-judgment is kept, it is just kept where it
        cannot corrupt the count.

    ⚠️ **Returns [] unless a store read SUCCEEDED.** With the store unreachable
    the event log is the PRIMARY source, every row is store-less by construction,
    and "no card" would be asserted about every pane on the machine -- the
    `docs/pane-reads.md` rule again. `STORE_OK` is that distinction.
    """
    if STORE_OK is not True:
        return []
    carded = store_session_ids(records)
    return sorted(
        [r for r in (STORE_EVENTS or [])
         if r.get("session_id") not in carded
         and not is_superseded(r, busy_ids, resumed_ids)
         and is_open_gate(r, open_panes=open_panes, task_status=task_status)],
        key=lambda r: r["ts"],
    )


def cause_cell(rec, peers, pmap, registry, carded):
    """The `cause · flags` prefix a row renders ahead of its kind."""
    cause = cause_class(rec, {str(p.get("pane")) for p in peers},
                        task_status_from_closer)
    label = cause_label(rec, cause, peers, pmap, registry)
    flags = board_flags(rec, cause, carded, store_ok=STORE_OK is True)
    return f"{label} [{' '.join(flags)}] · " if flags else f"{label} · "


def _empty_state():
    return {"version": 1, "days": {}, "counts": {}, "owners": {}}


def read_causes(path=None):
    """The tally, or an empty one. A corrupt file is treated as absent.

    Fails OPEN: the tally is a diagnostic, and refusing the feed because its own
    counter is unreadable would make the counter's failure indistinguishable from
    the defect it counts.
    """
    candidates = [path] if path else [CAUSE_STATE_PATH, LEGACY_CAUSE_STATE_PATH]
    state = None
    for candidate in candidates:
        if not candidate:
            continue
        try:
            with open(candidate, encoding="utf-8") as f:
                state = json.load(f)
            break
        except Exception:
            continue
    if state is None:
        return _empty_state()
    if not isinstance(state, dict):
        return _empty_state()
    for key in ("days", "counts", "owners"):
        if not isinstance(state.get(key), dict):
            state[key] = {}
    state.setdefault("version", 1)
    return state


def write_causes(state, path=None):
    """Persist the tally atomically. Never raises.

    Temp-file + `os.replace` because two sessions can sweep at once, and a
    truncated `causes.json` reads as an empty tally -- a silent reset of every
    count, which is the failure mode a plain `open(..., "w")` produces.
    """
    path = path or CAUSE_STATE_PATH
    try:
        os.makedirs(os.path.dirname(path), exist_ok=True)
        tmp = "%s.tmp.%d" % (path, os.getpid())
        with open(tmp, "w", encoding="utf-8") as f:
            json.dump(state, f, indent=2, sort_keys=True)
            f.write("\n")
        os.replace(tmp, path)
    except Exception:
        pass


def record_causes(classes, path=None, today=None):
    """Fold this run's classes into the tally; return the new state.

    One run is one invocation, DEDUPED PER CALENDAR DAY: a class's count rises by
    exactly 1 on the first run of a date that sees it, and a second run the same
    date adds nothing.
    """
    today = today or time.strftime("%Y-%m-%d")
    state = read_causes(path)
    seen = set(state["days"].get(today) or [])
    changed = False
    for cause in classes:
        if cause in seen:
            continue
        seen.add(cause)
        state["counts"][cause] = state["counts"].get(cause, 0) + 1
        changed = True
    if not changed:
        # Nothing new today -- skip the write. A manager's attention watcher polls
        # this command on `--section needs-you`, so an unconditional write would
        # rewrite the file on every tick to produce byte-identical content.
        return state
    state["days"][today] = sorted(seen)
    write_causes(state, path)
    return state


def unowned_causes(state, threshold=None):
    """Classes at or over the threshold that no task owns.

    Reads the `owners` map only -- no subprocess, no network. The feed runs inside
    a manager's sweep, and `vault-cli task search` loads a sentence-transformer
    model (~10s, and it writes its INFO logs to stdout as JSON array elements), so
    resolving owners inline would make this command slow AND its output
    unparseable. Owner RESOLUTION is the separate, opt-in pass below; this is the
    read.
    """
    threshold = OWNER_TASK_THRESHOLD if threshold is None else threshold
    return sorted(c for c, n in state.get("counts", {}).items()
                  if n >= threshold and not state.get("owners", {}).get(c))


def resolve_owners(causes, path=None, timeout=30):
    """Best-effort: fill `owners` for classes from `vault-cli task search`.

    Opt-in (`--resolve-owners`), never on the render path -- see
    `unowned_causes`. A class the search cannot resolve is left UNMAPPED, which is
    the same state as "no owning task": the flag names a gap in the map, and the
    operator closes it. Deliberately not recorded as resolved-but-empty, so a
    failed search cannot silently suppress the flag it exists to raise.
    """
    state = read_causes(path)
    changed = False
    for cause in causes:
        if state["owners"].get(cause):
            continue
        name = _search_owner(cause, timeout)
        if name:
            state["owners"][cause] = name
            changed = True
    if changed:
        write_causes(state, path)
    return state


def _search_owner(cause, timeout=30):
    """The top task `vault-cli task search <cause>` names, or None.

    The search interleaves its own INFO log lines with the results, so entries
    carrying log markers are skipped rather than returned as a task name.
    """
    try:
        out = subprocess.run(
            ["vault-cli", "task", "search", cause, "--output", "json"],
            capture_output=True, text=True, timeout=timeout,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    if out.returncode != 0:
        return None
    try:
        hits = json.loads(out.stdout or "[]")
    except ValueError:
        return None
    if not isinstance(hits, list):
        return None
    for hit in hits:
        if isinstance(hit, dict):
            for key in ("name", "title", "task", "identifier"):
                if hit.get(key):
                    return str(hit[key])
            continue
        text = str(hit).strip()
        if text and not re.search(r"\b(INFO|WARNING|httpx|sentence_transformers)\b", text):
            return text
    return None


def age(ts):
    m = int((time.time() - ts) // 60)
    return f"{m}m" if m < 60 else f"{m // 60}h{m % 60:02d}m"


def strip_status_glyph(text):
    """A name without Claude Code's leading status glyph.

    Claude Code prefixes the pane title with a status glyph (✳ ◐ ◑ ◒ ◓ ⠿ …) and a
    session's own name may carry one too (`⚙ …`), so the strip is applied to *both*
    sides of the ownership comparison. Extracted from `name_of()` so the display path
    and the ownership check cannot drift on what "the name" is.
    """
    text = (text or "").strip()
    while text and not (text[0].isalnum() or text[0] in "/~._-"):
        text = text[1:].lstrip()
    return text


def current_session_name(rec, registry=None):
    """The session's name as it stands NOW, or "" when it cannot be told.

    The registry wins while the session is registered: it rewrites `name` on rename,
    while the watcher's enrichment record holds only the name as of the event.
    Measured 2026-09-21 — a live session read `Sample Task` in the registry against
    `Renamed Sample Task` in its enrichment record, the old name sitting in the
    registry's own `formerNames`. Reading the snapshot as current shows a stale name
    as resolved, which is the same defect as a recycled pane wearing another
    session's route.

    A session the registry does not carry is not therefore nameless: a headless worker
    is an in-process SDK query holding no entry at all, so the enrichment record is
    the fallback — and it is what keeps a headless worker's inherited pane detectable,
    since the worker's own name is what the spawner's pane title disagrees with.
    """
    if registry:
        name = registry.get(rec.get("session_id") or "")
        if name:
            return name
    return rec.get("session_name") or ""


def pane_owner(rec, pmap, registry=None):
    """The registry session whose name the recorded pane's title matches, or "".

    Ownership by elimination, and the complement of `is_routable()`: that proves a pane
    is *this* session's by matching its title to this session's name, and is silent
    when the session has no name to compare. This asks the other question — whose pane
    is it — which is the one that survives a nameless session.

    It exists because a nameless row used to borrow the pane's title as its identity,
    and a headless worker inherits its spawner's `WEZTERM_PANE`. Measured 2026-09-25:
    session `50193c14` (headless) carried pane 0, whose title is `◐ Fleet Manager`, so
    the fallback rendered the SPAWNER's name as the worker's row identity.

    Only a registry match counts. A title matching no registered session proves nothing,
    and treating that as a borrow would strip identity from every row whose pane belongs
    to a session the registry cannot speak for — the same false-positive shape
    `is_routable()`'s docstring records for renames.
    """
    if not registry:
        return ""
    title = strip_status_glyph(pmap.get(str(rec.get("pane")), {}).get("title"))
    if not title:
        return ""
    for sid, name in registry.items():
        if sid != rec.get("session_id") and strip_status_glyph(name) == title:
            return sid
    return ""


def resolve_missing_panes(records, pmap, registry=None):
    """Fill in a pane for rows the event log could not locate one for.

    ⚠️ **Why a row has no pane at all.** A store row takes its pane from the hook's
    own log, joined on `dedup_key` (`normalize_store_item`). Two live producers write
    no line under that key, so the row carries no pane and `is_live()`'s pane clause
    drops it before any classifier sees it — the operator is never told the session is
    parked, so it waits indefinitely. Measured 2026-10-01 on pane 479 (session
    `29d4464c`): the store item open, the modal footer on screen, and the feed
    rendering the pane `absent`.

    The two producers are `attention-push.py` (a `session:`-marked declaration, not a
    hook event, so it has no log line by construction) and any session that
    **inherits** `WEZTERM_PANE` from its spawner — a headless worker does this by
    construction, and since `owned_pane()` began refusing an unprovable pane such a
    session records an empty pane by design.

    **The join is the one the board already uses, and this reader already has it.**
    `attention-controller` resolved the same class with a second source beside the log:
    name the item's session from its registry entry, then match that name against the
    live panes' glyph-stripped titles. `is_routable()` proves a *recorded* pane by
    exactly that comparison, so this reaches the same predicate from the other side
    rather than inventing one.

    ⚠️ **It only fills a gap; a recorded pane always wins.** The logged pane is the
    event-time fact, and re-resolving it would swap a fact for a name-guess — the
    confident-wrong-direction defect `is_routable()` refuses. The controller draws the
    same line ("the logged path is unchanged and still wins wherever a line exists").

    ⚠️ **An unresolvable session yields no pane, and that is the safety property.**
    `pmap` `None` (unreadable) and `registry` `None` (unreadable) both mean the
    question was never answerable, so no claim is made; a session the registry cannot
    name, or whose name matches no live pane title, likewise claims nothing. Handing
    an unnamed session the first pane on screen would mark every pane as its own and
    stamp a confident route onto a row this reader knows nothing about — § Silence 7's
    failure, which is why the join is keyed on the registry's name and not on
    proximity.

    Mutates each record in place and returns the list, so callers keep the shape they
    already iterate.
    """
    if not pmap or not registry:
        return records
    for rec in records:
        if rec.get("pane"):
            continue
        sid = rec.get("session_id")
        name = registry.get(sid) if sid else None
        if not name:
            continue
        wanted = strip_status_glyph(name)
        for pane_id, pane in pmap.items():
            if strip_status_glyph(pane.get("title")) == wanted:
                rec["pane"] = pane_id
                break
    return records


def short_id(sid):
    """A session id as a row's identity, for a row that has no name to render."""
    return f"session {(sid or '?')[:8]}"


def name_of(rec, pmap, registry=None):
    """The session's name, preferring the name it actually holds.

    A store row carries `session_name` from the watcher's enrichment record, but that
    is a snapshot taken at event time and a rename never reaches it — so the registry's
    current name is preferred and the snapshot is the fallback for a session the
    registry cannot speak for.

    Rows with neither fall back to the pane title ONLY when that pane is not provably
    another session's. Borrowing it otherwise renders a different session's name as this
    row's identity — the mis-attribution measured 2026-09-25 — so a borrowed pane's
    title is refused and the row carries its own session id instead. A pane whose owner
    cannot be established keeps the old fallback: an absence is not a verdict, and
    stripping identity from an unprovable row would be a regression dressed as a fix.
    """
    name = current_session_name(rec, registry)
    if name:
        return name
    if pane_owner(rec, pmap, registry):
        return short_id(rec.get("session_id"))
    p = pmap.get(str(rec.get("pane")))
    if p:
        return strip_status_glyph(p.get("title")) or os.path.basename(rec.get("cwd", ""))
    return os.path.basename(rec.get("cwd", "")) + " (pane gone)"


def is_routable(rec, pmap, registry=None):
    """True when this row's recorded pane is proven to be *this* session's pane.

    A pane written at event time is not proof it is still this session's: pane ids are
    recycled across tab moves and WezTerm restarts, so a stale lookup returns *another*
    session's pane — a wrong answer wearing the appearance of a resolved one, which
    § Silence 7 of the attention-item schema calls strictly worse than a blank.

    Existence is necessary but not sufficient, and it was all this check used to ask:
    `str(pane) in pmap` rejects a pane that is *gone*, never one that exists and
    belongs to a different session. Measured 2026-09-21 — a headless worker inherits
    its spawner's `WEZTERM_PANE`, so its item carries the spawner's pane id, which
    exists, and the row rendered a confident jump to the wrong tab.

    Ownership is proven by the name: the pane's title against the session's current
    name, both glyph-stripped. Measured 2026-09-21 against the 27 rendered rows whose
    session had a name — the registry-first comparison matched 27, while reading the
    enrichment snapshot matched 26 and marked a renamed session unroutable while its
    pane was genuinely correct.

    A *mismatch* is required, not merely an absence. A session with no name to compare
    (neither a registry entry nor an enrichment record) has unprovable ownership, and
    reporting that as unroutable would strip the jump from every such row; the row is
    kept and `name_of()` still serves it from the pane title.
    """
    pane = rec.get("pane")
    if not pane or str(pane) not in pmap:
        return False
    # Provably ANOTHER session's pane, refused before the name test below — which
    # cannot see this case at all. That test needs a name to compare, so a nameless
    # session reaches `return True` by design ("an absence is not a verdict") and
    # keeps a jump to a pane it does not own. Measured 2026-09-25 by exercising the
    # nameless branch directly: the row rendered `activate-pane --pane-id 0` — the
    # spawner's tab — which is the confident-wrong-direction defect this reader exists
    # to prevent, and it survived the name-mismatch fix precisely because that fix
    # only fires when a name is present.
    if pane_owner(rec, pmap, registry):
        return False
    name = current_session_name(rec, registry)
    if not name:
        return True
    title = strip_status_glyph(pmap.get(str(pane), {}).get("title"))
    if not title:
        return True
    return title == strip_status_glyph(name)


def provenance_of(rec):
    """The row's provenance line — host, cwd and tool, each absent-marked when absent.

    These are the *event's* fields: the store carries none of them, so they arrive
    from the hook's own log line and are missing for any item whose producer wrote
    no log. An absent value renders as `—`, never as a blank — a missing host and a
    host that is genuinely empty are different claims, and a blank reads as the
    second. Never defaulted to something plausible: the whole point of this line is
    that the operator can walk to the thing that needs them.
    """
    host = rec.get("host") or "—"
    cwd = rec.get("cwd") or "—"
    tool = rec.get("tool_name") or "—"
    return f"{host}:{cwd} · {tool}"


# The answering arm is the Go subcommand (`claude-wrapper attention-answer`), so the
# handover names the binary and not a script path: the reader and the answerer ship in
# the same release, and the wrapper is on PATH wherever the reader runs.
ANSWER_SCRIPT = "claude-wrapper attention-answer"


def answer_handover(rec):
    """The command that answers this item, or "" when there is nothing to answer.

    Rendered only where there is no pane this session provably owns. There is no jump
    to hand over, and stopping at `unroutable` told the operator the row could not be
    reached without ever saying how to clear it — the gate is real, open, and
    answerable, so the row must name the way (measured 2026-09-25, session `50193c14`).

    A STORE row's id is the store's, never the row's `item_id` — see
    `normalize_store_item`; there the row's value is the log's join key and does not
    resolve against the answer endpoint. A `permission` item needs an explicit verdict
    and neither default is safe, so both are named and neither is chosen, matching the
    refusal `attention-answer.py` enforces.

    ⚠️ **A row with no `store_item_id` is a MIRROR, not an unanswerable row.** Every
    `board_missing` row comes from `load_events()` and carries none, so returning ""
    here made the routing shipped in `attention-answer.py`'s 404 arm unreachable: no
    operator-facing surface ever printed a mirror card's id, and a card with no way to
    answer it is the same dead end one layer down. For a `question` mirror the LOG id
    is exactly what that arm resolves (`mirror_gate`), so the handover carries it and
    says `relay-only` — the answer is relayed to the producing session, never recorded,
    which is why `attention-answer.py` prints `(no store record)` to match.

    ⚠️ **A `permission` mirror gets no command at all.** `attention-answer.py` refuses
    one as permission laundering (`:517`), so a handover here would be an action handed
    to the operator and then refused. The channel that CAN release a parked permission
    gate is `answer_permission`, and its id is deliberately NOT this record's:
    `docs/permission-allowlist.md:242-243` says take the request id from
    `GET /api/1.0/sessions` (`question.request_id`), never from the feed, whose ids are
    store/log ids and answer `409 no pending request` — which reads exactly like
    "already answered". So the line names the channel and where its id comes from, and
    prints no id of its own.
    """
    kind = rec.get("kind")
    if kind not in ("permission", "question"):
        return ""
    item = rec.get("store_item_id")
    if item:
        cmd = f"answer: {ANSWER_SCRIPT} answer {item}"
        return cmd + " --decision allow|deny" if kind == "permission" else cmd
    log_id = rec.get("item_id")
    if not log_id:
        return ""
    if kind == "permission":
        return ("answer_permission: no store record for this card — take the request id "
                "from pending_permissions / GET /api/1.0/sessions (question.request_id), "
                "never from this feed")
    return f"answer (relay-only): {ANSWER_SCRIPT} answer {log_id}"


def one_line(text, limit):
    """One rendered field, collapsed to a single line and clipped to `limit`.

    The feed is a LINE-oriented format: `feed_rows`, `headless_key` and `owner_of` all
    find a row's continuation block by scanning until the next `[...]` marker. A value
    carrying a newline therefore forges lines — a gate detail containing
    `\\nowner: <session>` would hand `owner_of` an owner the row never had, and the
    readings leg would mark a tracked row gated on a stranger's gate. Collapsing all
    whitespace first makes the injection impossible regardless of what the producer
    put in the payload.
    """
    return " ".join(str(text).split())[:limit]


LIVENESS_SCRIPT = os.path.join(os.path.dirname(os.path.abspath(__file__)),
                               "liveness-oracle.py")


def liveness_rows():
    """Every row the heartbeat store lists, or `None` when the read failed.

    The plugin's one liveness reader, and the only population that includes an
    in-process SDK headless worker — such a session holds **no** session-registry
    entry, so `read_registry()` cannot see it. `--list --json` also lists
    endpoint-only rows, which the registry cannot name at all.

    `None` (refused, timed out, unparseable) is deliberately not `[]`: it means the
    population could not be read, and the caller must add nothing rather than
    presenting a failed read as an empty fleet.
    """
    try:
        out = subprocess.run([sys.executable, LIVENESS_SCRIPT, "--list", "--json"],
                             capture_output=True, text=True, timeout=60)
    except (OSError, subprocess.SubprocessError):
        return None
    if out.returncode != 0:
        return None
    try:
        rows = json.loads(out.stdout)
    except ValueError:
        return None
    return rows if isinstance(rows, list) else None


def pane_free_closer_rows(rows, by_session, pmap, registry):
    """`CLOSERS` records for live sessions the attention store never saw.

    A headless worker raises no gate, so it has no store record and — before this —
    no `CLOSERS` row at all, which `agents/fleet-drive.md` step 4a fail-closes to
    `unverifiable` on every round. Its closer is read from the transcript, so the row
    needs no pane.

    ⚠️ **`alive is True` is the admission test, not presence.** A crashed session can
    leave a stale row behind, and a transcript whose last line reads `nothing` would
    then revive a dead worker — the fail-open this channel must not introduce. `False`
    and `None` both fail closed, which is the pre-change behaviour.
    """
    out = []
    covered = {str(k) for k in by_session}
    for row in rows or []:
        sid = row.get("sessionId") or row.get("session_id")
        if not sid or row.get("alive") is not True:
            continue
        s = str(sid)
        # A store record may key on an 8-char prefix while the heartbeat row carries
        # the full id, so the dedup runs both directions — an exact test alone would
        # render one session twice, once from each source.
        if any(s == c or s.startswith(c) or c.startswith(s) for c in covered):
            continue
        rec = {
            "session_id": sid,
            "pane": "",
            "cwd": row.get("cwd") or "",
            "kind": "idle",
            "detail": "",
            "ts": _transcript_mtime(sid),
            "state": "open",
            "event": "LastCloser",
            "session_name": row.get("name") or "",
        }
        resolve_missing_panes([rec], pmap, registry)
        # A resolved pane is proof the session owns one; an unresolved one keeps the
        # marker `row()` renders as `hst`.
        rec["headless"] = not rec.get("pane")
        out.append(rec)
    return out


def renders_headless(rec):
    """True when this row will render `hst` — no pane, and known live or answerable.

    One predicate for the render and for the `headless=<H>` count, so the header can
    never disagree with the rows beneath it. A synthetic `CLOSERS` row carries
    `headless: True` from the registry-live pass; a store row reaches the same state
    through `answer_handover()`. `?` — this column's marker for "may be an exited
    session" — would be a claim either record disproves.
    """
    return not rec.get("pane") and bool(rec.get("headless") or answer_handover(rec))


def row(rec, pmap, what, registry=None, store_ref=False):
    """One feed row. `store_ref` adds the store item id to the provenance line.

    ⚠️ The id rides the PROVENANCE line, never `what`. `what` is capped at 60
    chars and carries the closer class plus the closer's own words, which the
    routine-continue table reads verbatim — appending there would truncate the
    closer, or worse, silently alter the text a test-3 blacklist scan runs over.
    The first line's columns (`[pane] age name what`) are untouched, so the
    `[<pane>]` join `gate-owner-filter.py` keys on still resolves, and the row
    stays three lines, so the digest's 40-line payload cap is unaffected.

    Absent stays absent: a synthetic pane-free row (`pane_free_closer_rows`)
    owns no store item, and renders exactly as before.
    """
    pane = rec.get("pane")
    headless = renders_headless(rec)
    if pane and is_routable(rec, pmap, registry):
        jump = activate_command(pane)
    else:
        if pane:
            # Present but unvalidatable. Never rendered as a route: the id may now
            # belong to a different session entirely.
            jump = f"unroutable — pane {pane} does not resolve to this session"
        elif headless:
            # Not "by construction": an interactive session whose registry name no
            # longer matches a pane title lands here too, so the claim is what the
            # record proves — no pane resolved — not how the session was spawned.
            jump = "headless — no pane resolved for this session"
        else:
            jump = "unroutable — no pane recorded for this item"
        # This branch is where the dead end used to be: no jump to hand over, and the
        # gate is still real. Name the way out of it — and ONLY here, so a routable row
        # is untouched and keeps the single jump line it has always rendered.
        answer = answer_handover(rec)
        if answer:
            if not pane:
                # A headless worker owns no pane by construction (`owned_pane()`
                # refuses an unprovable pane, so the hook records `pane: ""`), so the
                # row is answerable with no jump to offer. Calling it unroutable made
                # it read as an exited session and it went unacted on — measured
                # 2026-10-24, four such gates in one sweep, each cleared only by a
                # manager reading the store directly.
                headless = True
                jump = "headless — no pane to jump to; answer with the command below"
            jump = f"{jump}\n         {answer}"
    # A replayed row says so ON THE ROW, in the scan position a manager reads first.
    # The marker is EMPTY when the store answered, so a live read renders
    # byte-identically to what it always did — the no-regression requirement is that
    # a responsive store's output is unchanged, and a marker that was always present
    # would fail it. `replayed` is set by `needs_source()` on the fallback branch.
    mark = "⟳replay  " if rec.get("replayed") else ""
    # `hst` is scoped exactly like the jump relabel above — it marks a row we can
    # route to an answer, not merely one with no pane. A pane-less row with nothing
    # to answer (a replayed log row, or one kept because the pane list was
    # unreadable) may be an exited session, so it keeps `?`: claiming a live
    # headless worker there would be the same overstatement this change removes
    # one branch up. Column width is unchanged, so the table does not shift.
    pane_col = pane if pane else ("hst" if headless else "?")
    # A pane-less row carries its OWNER on the row, because no pane-based join can
    # reach it. `round-readings.py` needs the session behind every gate to say
    # whether a tracked row is gated, and without this line its only route to the
    # owner of an `hst:` key was a SECOND attention-store read — one 3 s timeout
    # there blanked every row's feed verdict for a whole manager round (measured
    # 2026-11-08 05:06:29Z: `gated=0 · clear=0 · unread=11` for 11 rows, while the
    # feed itself was answering). This row already knows the owner; rendering it
    # removes that read and the failure with it. Scoped to pane-less rows so a
    # routable row keeps the three lines it has always rendered.
    owner_line = ""
    if not pane and rec.get("session_id"):
        owner_line = f"\n         owner: {rec['session_id']}"
    prov = provenance_of(rec)
    # The store id is what a reader needs to trace an answered item — it is the
    # key `attention-answer.py` and `attention-ask poll` both take, and
    # without it a CLOSERS row names a session whose item cannot be found. Only
    # a store-sourced record has one; a synthetic pane-free row has none and
    # renders unchanged.
    if store_ref and rec.get("store_item_id"):
        prov = f"{prov} · item={rec['store_item_id']}"
    return (f"  [{pane_col:>4}] {age(rec['ts']):>6}  {mark}"
            f"{one_line(name_of(rec, pmap, registry), 50):<50}  {one_line(what, 60)}\n"
            f"         {prov}\n"
            f"         {jump}{owner_line}")


def capped(rows, show_all):
    """The rows to render, and how many were withheld.

    Split out from main() so the cap is testable without driving the render, and
    so the omitted count is computed from the same slice that is printed — the
    two cannot disagree.
    """
    if show_all or len(rows) <= CAP:
        return rows, 0
    return rows[:CAP], len(rows) - CAP


def pane_for_maps(session_id, registry, pmap, records):
    """Resolve one session id against an ALREADY-READ registry, pane map and store.

    Returns `(pane, None)` on success, else `(None, reason)` where `reason` is the
    exact line `pane_for` writes to stderr. `pane_for` is a thin wrapper over this
    function, so the CLI's refusals and a batch caller's cannot drift: the rules live
    here once and the caller supplies only the three inputs it read.

    A batch caller reads those three ONCE per run. `pane_for` re-reads them per call
    because its callers are one-shot; `flagged-rows.py` resolves ~17 rows a run, and
    re-reading them cost 17 pane-list reads and 40.7 s of a 51 s run. The
    import is not what cost that: measured 2026-11-17 at ~0.09 s per spawn, the time
    was the per-spawn I/O — one registry read and one pane list per child.
    """
    sid = (session_id or "").strip().lower()
    if not sid:
        return None, "pane-for: no session id given"
    if registry is None:
        return None, "pane-for: session registry unreadable — cannot decide liveness"
    matches = sorted(str(i) for i in registry if str(i).lower().startswith(sid))
    if not matches:
        return None, "pane-for: no live session id matches %s" % sid
    if len(matches) > 1:
        return None, ("pane-for: %d live session ids match %s — pass the full id"
                      % (len(matches), sid))
    full = matches[0]
    name = strip_status_glyph(registry.get(full))
    if pmap is None:
        # The same distinction `main()` makes, and for the same reason: `--pane-for` is
        # the per-row lookup every fleet sweep takes, so it is the path most likely to
        # meet a contended mux — and a failed read cannot prove a pane is gone any more
        # than it can prove one is live.
        return None, "pane-for: " + pane_read_refusal(
            subject="pane can be proven live", consequence="answer")

    # A session holds several records at once — the store returns one item per open
    # item, and `load` folds the event log per item — so take the first that carries a
    # pane rather than the first record outright, which may have none while a sibling
    # does.
    recorded = next(
        (str(r["pane"]) for r in records
         if r.get("session_id") == full and r.get("pane")),
        None,
    )
    if recorded and recorded in pmap:
        # Existence is not ownership. A pane id is recycled across tab moves and
        # WezTerm restarts, so an existing pane can be *another* session's — the
        # wrong answer wearing the appearance of a resolved one, which is strictly
        # worse than a blank. `is_routable` asks for the title as well, for exactly
        # this reason; the same rule applies here, or this path hands over a
        # confident link to the wrong tab.
        title = strip_status_glyph(pmap[recorded].get("title"))
        if not name or not title or title == name:
            return recorded, None

    if not name:
        return None, (
            "pane-for: session %s is live but carries no name, and its recorded pane %s is gone"
            % (full[:8], recorded or "(none)")
        )
    hits = sorted(pid for pid, p in pmap.items() if strip_status_glyph(p.get("title")) == name)
    if len(hits) == 1:
        return hits[0], None
    if not hits:
        return None, (
            "pane-for: session %s is live but no pane resolves — recorded pane %s is gone and no "
            "WezTerm pane is titled %r" % (full[:8], recorded or "(none)", name)
        )
    return None, (
        "pane-for: session %s is live but %d WezTerm panes are titled %r — ambiguous"
        % (full[:8], len(hits), name)
    )


def pane_for(session_id):
    """Print the pane of one live session, or exit non-zero.

    Liveness comes from the **session registry**, never from the recorded pane. An
    entry is deleted when its session exits, so presence means live — the authority
    `session-liveness.md` names. Asking instead whether the *recorded* pane still
    exists answers a different question, and gets it wrong in the direction that
    costs the operator a jump: a pane id is a lease, WezTerm renumbers and reuses
    them, so a live session whose item predates a renumber carries a pane that is
    gone. Measured 2026-09-24: `Sample Task` was live in the registry on pane 1391
    while all eight of its attention records carried pane 85, and the old check
    reported the session **dead** — a refusal that hid a session the operator could
    have jumped to, which is the exact failure this path exists to prevent.

    Resolution order, and the reason for it:

      1. the recorded pane, when it still exists — it is the pane the sweep itself
         resolved, so it is preferred whenever it is still good;
      2. otherwise the registry's **current** name against the WezTerm titles.

    Step 2 is a name match, which is only sound because of *which* name: it is read
    from the registry at call time, so `/rename` is tracked rather than broken. A
    name carried in from anywhere else — a task title, an enrichment snapshot, the
    caller's prompt — is the stale join that goes wrong silently, and is not used.

    The caller passes the 8-char prefix the sweep digest carries, so a unique prefix
    resolves and an ambiguous one refuses rather than guesses. Two panes sharing a
    title refuse too. Every failure names what it saw: the caller renders
    `no pane — <reason>`, so a vague reason leaves the operator with a dead end.

    ⚠️ The rules themselves live in `pane_for_maps`, which this function only wraps —
    a batch caller reads the registry, the pane list and the store once and calls
    that directly. Keep every refusal there, or the two paths drift.
    """
    pane, reason = pane_for_maps(
        session_id, read_registry(), wezterm_panes(), load("needs"))
    if reason:
        sys.stderr.write(reason + "\n")
        return 1
    print(pane)
    return 0


# The seven sections this feed can render, in render order. `--section` names them;
# a manager's attention watcher arms on `needs-you` alone. The first six are the
# default render; `last-closers` is opt-in and never prints without `--section`.
#
# `board-missing` is its own section rather than a member of `needs-you`
# deliberately -- see `board_missing_gates()`: those rows have NOT had their
# liveness decided by the store, so counting them as blocks would put a
# re-judged row into the number a manager triages by.
SECTIONS = ("needs-you", "board-missing", "rendered-panels", "stuck", "reapable",
            "idle", "last-closers")


def section_filter(names):
    """Predicate over section names; no names selects every section.

    Extracted from `main()` so the scoping is testable without driving the whole
    render (which needs a live WezTerm and session registry). `--section` exists
    because the consumer, `gate-owner-filter.py`'s `panes_from_feed`, matches
    `[<pane>]` on ANY line regardless of the section header above it — so a
    whole-feed arm fires on every `Rendered panels` closer, a line this feed's own
    header labels "not a parked gate".
    """
    want = set(names) if names else None

    def wanted(name):
        return want is None or name in want

    return wanted


# The one token `gate-owner-filter.py` keys on. It is written to STDOUT, not stderr,
# because the documented arm is a PIPE:
#
#   who-needs-me.py --section needs-you | gate-owner-filter.py --feed --self <sid>
#
# and a pipe carries stdout only. The refusal was stderr-only, so the filter read an
# empty feed, reported `gates: 0`, and exited 0 — a confident clear queue certified by
# the success code, for a transport that never answered. Measured 2026-10-06 against
# v0.106.0: with the mux socket unreachable the pipeline printed `gates: 0  emit: 0 …`
# and exited 0 (1 under `set -o pipefail`, from this script), while the refusal text
# reached only the terminal.
#
# ⚠️ A MARKER, not a second copy of the message. The filter must be able to tell a
# REFUSAL from a genuinely empty feed, because an empty feed is a real answer that must
# keep exiting 0: the two were once collapsed and a `Monitor` armed on this pipeline
# died with `script failed (exit 2)` on every quiet tick (measured 2026-10-05). The
# marker is the third state that makes the two distinguishable downstream.
REFUSAL_MARKER = "WHO-NEEDS-ME-REFUSED"


def refuse(reason):
    """Refuse the read on BOTH streams, then exit non-zero. Never returns.

    stdout carries the machine-readable marker, so the refusal survives the pipe;
    stderr carries the same text for a human reading the terminal. `docs/pane-reads.md`
    § The three responses puts this site in its third row — *"already exits non-zero on
    failure → refuse non-zero, naming the transport"* — and the missing half was never
    the exit code, it was that nothing reached the consumer.
    """
    sys.stdout.write(f"{REFUSAL_MARKER}: {reason}\n")
    sys.stdout.flush()
    sys.stderr.write(f"who-needs-me: {reason}\n")
    sys.stderr.flush()
    sys.exit(1)


def pane_read_refusal(subject="record can be proven live",
                      consequence="print a feed that would read as an empty queue"):
    """The refusal text for a failed pane read, naming WHICH failure happened.

    A timed-out read and an unanswering socket both yield `None`, and this site used to
    report both as "the mux socket is not answering" — a claim a timeout cannot support,
    and one that sends the operator to restart a GUI that is running. Measured
    2026-11-08: three watcher deaths in 15 minutes on a healthy mux whose worst read was
    88.78 s against a 5 s budget, every one of them asserting the socket was down.

    `subject` and `consequence` are the only parts that differ between callers — the
    sentence itself is one definition, so a wording fix cannot leave a sibling asserting
    the claim this exists to retire. `claude-wrapper who-needs-my-help` and the menu-footer consumer both call this rather than
    carrying a copy.
    """
    kind = pane_read_failure()
    if kind == PANE_FAIL_TIMEOUT:
        # Reached only when EVERY attempt timed out — `wezterm_panes()` breaks out on a
        # deterministic failure — so "neither attempt answered" is a fact, not a guess.
        return (
            f"WezTerm pane list slow — neither attempt answered within "
            f"{PANE_LIST_TIMEOUT} s then {PANE_LIST_RETRY_TIMEOUT} s, so no {subject}. "
            "The socket is not proven dead; it is too slow to certify. "
            f"Refusing to {consequence}."
        )
    if kind in (None, PANE_FAIL_UNREADABLE):
        return (
            f"WezTerm pane list unreadable — the mux socket is not answering, so no "
            f"{subject}. Refusing to {consequence}."
        )
    # A kind this renderer does not know must not silently borrow the socket wording —
    # that would be the same defect one level up, introduced by adding a third kind.
    return (
        f"WezTerm pane list unreadable ({kind}) — the read failed for a reason this "
        f"message does not model, so no {subject}. Refusing to {consequence}."
    )


def pane_table_implausible(pmap, registry):
    """True when a READABLE socket's pane table cannot be this machine's.

    The caller's `pmap is None` guard tests the socket's READABILITY; this tests the
    pane table's PLAUSIBILITY, and the two fail independently. Pointed at a
    different-but-live socket — a stray `wezterm-mux-server` whose pane table held ONE
    bare default pane — the readability guard passes and the feed returns a confident
    "Needs you (0)" against 26 live claude processes. Measured 2026-10-06 ~08:10.

    Rule: take the live registered sessions (from the same single `session-liveness`
    read the rest of the feed uses), resolve each one's tty through
    `claude-wrapper fleet-colours --pid-ttys`, and ask how many of those ttys the pane table
    carries as `tty_name`. Refuse when at least one is missing AND fewer than half are
    accounted for.

    ⚠️ **The denominator is the sessions whose tty is RESOLVABLE, not every live
    registered session.** A headless session reports `??` and can never appear in any
    pane table, so counting it as unaccounted-for would fire this check on fleet
    composition rather than on transport health — the FALSE REFUSAL `docs/pane-reads.md`
    names as this defect class's mirror, and the one a naive "always warn" fix produces.
    Dropping them keeps the broken-socket case firing (3 tab sessions, 0 matched) while
    a healthy headless-heavy fleet stays quiet. Measured 2026-10-06 on this machine:
    28 live registered sessions, 26 matched, 2 unmatched — well clear of the threshold.

    Fails OPEN — returns False — on every input that cannot be read: an unreadable
    registry, a failed `ps`, or a pane table carrying no `tty_name` at all. Each is
    "cannot tell", and refusing a feed on a failed probe would make the probe's own
    failure indistinguishable from the defect it looks for.
    """
    if registry is None:
        return False
    # Cheapest test first: a pane table carrying no `tty_name` anywhere is not the
    # shape the wrapper pane list emits, so the comparison cannot be made
    # and the `ps` below would be spent to learn nothing.
    pane_ttys = {p.get("tty_name") for p in pmap.values() if p.get("tty_name")}
    if not pane_ttys:
        return False
    live = [rec for rec in registry.values() if rec.get("alive") is True]
    if not live:
        return False
    ttys = _pid_ttys()
    if ttys is None:
        return False
    resolvable = matched = 0
    snap = _dtach_snapshot()
    for rec in live:
        pid = rec.get("pid")
        tty = ttys.get(pid)
        if not tty:
            continue
        # A dtach-wrapped session's `claude` runs on the pty the dtach server
        # allocated, not on the pane's tty, so compare the pane-facing tty: the
        # tty of the `dtach -A <socket>` attach client. A detached dtach session
        # has no client and so no pane to account for — skipped from the
        # denominator like a headless session, or a healthy detached fleet would
        # fire this check.
        socket = (snap.get("socket_for_pid") or {}).get(str(pid)) if snap is not None else None
        if socket:
            client_tty = (snap.get("client_tty_for_socket") or {}).get(socket)
            if not client_tty:
                continue
            tty = client_tty
        resolvable += 1
        if tty in pane_ttys:
            matched += 1
    if not resolvable:
        return False
    return resolvable - matched >= 1 and matched < resolvable / 2


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--stuck-min", type=int, default=20)
    ap.add_argument(
        "--all",
        action="store_true",
        help=f"list every open item instead of the first {CAP}",
    )
    ap.add_argument(
        "--section",
        action="append",
        choices=SECTIONS,
        help="render only this section (repeatable); the default renders the feed's "
        "six and never `last-closers`, which is opt-in because its rows are not "
        "gates and no watcher should arm on them. A manager's attention watcher arms "
        "on `--section needs-you`: the others are not gates either, and an unscoped "
        "feed makes that watcher fire on every peer's rendered closer.",
    )
    ap.add_argument(
        "--resolve-owners",
        action="store_true",
        help="fill the `owners` map in causes.json via `vault-cli task search`. "
        "Slow — the search loads a model — and never on the default path.",
    )
    ap.add_argument(
        "--ages",
        nargs="+",
        metavar="SESSION_ID",
        help="print '<sid8>\\t<seconds>\\t<human>\\t<quiet|active|ambiguous|unknown>' per id "
        "and exit — the transcript clock the fleet digest renders its age from, and the "
        "quiet test its `stalled` class needs. `inf` when the session has no "
        "transcript; `unknown` when the transcript read itself failed; `ambiguous` when a "
        "prefix matches more than one transcript, or the argument is not an id fragment "
        "at all.",
    )
    ap.add_argument("--jump", metavar="PANE", help="activate this WezTerm pane and exit")
    ap.add_argument(
        "--pane-for",
        metavar="SESSION_ID",
        help="print the pane of this session (full id or unique 8-char prefix) and exit; "
        "non-zero when no live session resolves",
    )
    a = ap.parse_args()
    if a.ages:
        for sid in a.ages:
            print("\t".join(ages_row(sid)))
        sys.exit(0)
    if a.jump:
        try:
            status, body = _wrapper_post(f"/api/1.0/panes/{a.jump}/activate", None, 20)
        except Exception as exc:
            print(f"❌ activate pane {a.jump} failed: {exc}", file=sys.stderr)
            sys.exit(1)
        if status != 200:
            print(f"❌ activate pane {a.jump} answered {status}: {body.strip()}",
                  file=sys.stderr)
            sys.exit(1)
        sys.exit(0)
    if a.pane_for:
        sys.exit(pane_for(a.pane_for))

    # `wezterm_panes()` directly, not `panes()`: the latter folds a failed query into
    # `{}`, and every record below is filtered through `is_live()`, whose test is
    # membership in this map. A failed pane list read therefore drops *every*
    # record and this command prints `Needs you (0)` / `Nothing needs you.` and exits
    # 0 — a confident clear fleet, certified by the success code, for a transport it
    # never reached. Measured 2026-09-25: with the mux socket unreachable the feed
    # lost 4 rendered panels and 16 idle rows and still exited 0 with an empty
    # stderr. The `is None` test is deliberate, not `not pmap`: a reachable WezTerm
    # with no panes is a real empty answer and must keep rendering, which is the
    # same distinction `wezterm_panes()` documents.
    pmap = wezterm_panes()
    if pmap is None:
        refuse(pane_read_refusal())
    # One registry read serves both questions: which sessions are live (the `quiet`
    # pass) and what each is called now (the ownership check). Reading it twice would
    # let the two disagree about which entries exist.
    registry = read_registry()
    # The socket answered — but a live socket is not proof it is THIS machine's. The
    # readability guard above cannot see the difference: a stray mux server's one-pane
    # table passes it while every real record is filtered out one line below. Checked
    # here, before the store read, so a refusal costs one `ps` rather than a full feed
    # build. `registry_records()` is the same read `read_registry()` just performed —
    # no second glob, no second instrument.
    if pane_table_implausible(pmap, registry_records()):
        refuse(
            "WezTerm pane table does not account for the live registered sessions — "
            "the socket answered, but its pane table is not this machine's, so no "
            "record can be proven live. Refusing to print a feed that would read as "
            "an empty queue."
        )
    live_ids = None if registry is None else set(registry)
    # Read the store once: load("needs") folds every event log, so a second call for
    # the quiet pass would double that cost.
    records = load("needs")
    # Fill a pane for rows the event log could not locate one for, BEFORE the liveness
    # filter — `is_live()` drops a row whose pane is absent, so a store item with no log
    # line (an `attention-push.py` declaration, or a session that inherits its spawner's
    # `WEZTERM_PANE`) would otherwise vanish from the feed entirely. The resolution only
    # fills a gap: a pane the log recorded always wins.
    resolve_missing_panes(records, pmap, registry)
    quiet = quiet_session_ids(records, live_ids)
    # The registry half of supersession rides the same read as `quiet` — one glob pass,
    # no second look at the directory.
    busy = busy_session_ids()
    live = lambda r: is_live(r, pmap, quiet)
    needs = [reclassify_idle(r) for r in records if live(r)]
    # The transcript half is deferred until after the liveness filter, and that ordering
    # is load-bearing: the read is a 200KB tail seek per session, and `records` holds
    # every session the store has ever seen. A superseded row must be live to be listed
    # at all, so a dead session's tail can never change the answer — reading it would be
    # pure cost in a manager's sweep.
    resumed = resumed_session_ids(needs)
    tools = [r for r in load("tool") if live(r)]

    # Two passes: the pane set that carries a gate is computed without peer-dedup,
    # so a restating pane is dropped only when the pane it names is itself a gate.
    open_panes = {str(r.get("pane")) for r in needs
                  if is_open_gate(r, task_status=task_status_from_closer)}
    blocked = sorted([r for r in needs
                      if is_open_gate(r, open_panes=open_panes, task_status=task_status_from_closer)],
                     key=lambda r: r["ts"])
    # Rendered closer panels: the same predicate with `include_panels=True`, so the
    # block count and the panel list can never disagree about which rows are panels.
    # They stay VISIBLE — the soft signal is what this command is for — and are
    # simply not counted as blocks.
    panels = rendered_panels(needs, open_panes, task_status_from_closer, busy, resumed)
    reapable = sorted([r for r in needs if not answered(r)
                       and is_reapable(r, task_status_from_closer)], key=lambda r: r["ts"])
    stuck = sorted([r for r in tools if time.time() - r["ts"] > a.stuck_min * 60], key=lambda r: r["ts"])
    idle = sorted([r for r in needs if r["kind"] == "idle" and not answered(r)], key=lambda r: r["ts"])
    # Every live record's last-turn closer, WITH its class. This is the digest's input,
    # not the feed's: `panels` answers "is the operator being asked something" and
    # therefore carries real asks only, while `CLOSERS` in the sweep digest has to say
    # what each parked session's turn ended on — `agents/fleet-drive.md` step 4a
    # fail-closes a candidate with no row to `unverifiable`, so a class-less absence
    # reads the same whether the turn ended on `nothing` or was never captured.
    # Rendered only on request (see below); the six default sections are read by the
    # manager's watchers and a row here is not a gate.
    # One row per SESSION, not per open item. `needs` holds one record per open item,
    # so a session carrying both a permission prompt and a question would otherwise
    # render twice and spend the digest's 40-line payload cap on a duplicate. The
    # newest record per session wins, since the sort is oldest-first.
    _by_session = {}
    for r in sorted([r for r in needs if not answered(r)], key=lambda r: r["ts"]):
        _by_session[r.get("session_id") or id(r)] = r
    # ⚠️ **A live session that never raised a gate has no store record at all**, so
    # building this map from `needs` alone left it with no `CLOSERS` row — and step 4a
    # fail-closes a candidate with no row to `unverifiable`, so a headless worker was
    # unverifiable in every round, forever. Measured 2026-11-07: 237 of 242 drive
    # candidates carried no pane, 232 landed `unverifiable`, and only 14 rows reached
    # the closer probe at all. The registry is the population authority for liveness
    # (an entry is deleted when its session exits), and the closer is read from the
    # **transcript** — never from a pane — so the row can be built for a session that
    # owns no pane. `resolve_missing_panes()` fills a pane where the registry's current
    # name matches a live pane title, and leaves it empty otherwise; `row()` renders
    # that as headless rather than as an exited session.
    last_closers = list(_by_session.values())

    # Say which source answered, once, before any row. A silent fallback would
    # be indistinguishable from a healthy store — which is the whole failure
    # this note exists to prevent.
    # `--section` scopes the render to the named sections; with no flag all six
    # render, byte-for-byte as before. The scoping exists because the consumer,
    # `gate-owner-filter.py`'s `panes_from_feed`, matches `[<pane>]` on ANY line
    # regardless of the section header above it — so a whole-feed arm fires on every
    # `Rendered panels` closer, a line this feed's own header labels "not a parked
    # gate". Measured 2026-10-01 on the Manager Layer arm: 8 wakes in ~55 minutes,
    # 1 actionable, each wake a full manager turn.
    wanted = section_filter(a.section)

    if SOURCE_NOTE:
        print(SOURCE_NOTE)
    # The gates the store did not carry -- see `board_missing_gates()`. Computed
    # here, after `live`/`busy`/`resumed` exist and before any render, so the
    # section and each row's flag cannot disagree about which rows are uncarded.
    carded = store_session_ids(needs)
    board_missing = [r for r in board_missing_gates(needs, open_panes,
                                                    task_status_from_closer,
                                                    busy, resumed) if live(r)]

    if wanted("needs-you"):
        print(f"Needs you ({len(blocked)})")
        # Capped: the manager reads a summary. A reader that prints thirty
        # undifferentiated rows has failed to triage, not failed to report — and the
        # count of what it omitted is what keeps the cap honest rather than silent.
        shown, withheld = capped(blocked, a.all)
        for r in shown:
            print(row(r, pmap, f"{cause_cell(r, blocked, pmap, registry, carded)}"
                              f"{r['kind']}: {r['detail']}", registry))
        if withheld:
            print(f"{withheld} more — pass --all")
    if wanted("board-missing"):
        print(f"\nBoard card missing ({len(board_missing)})"
              f"  — parked, but the board carries no card")
        for r in board_missing:
            print(row(r, pmap, f"{cause_cell(r, board_missing, pmap, registry, carded)}"
                              f"{r['kind']}: {r['detail']}", registry))
    if wanted("rendered-panels"):
        print(f"\nRendered panels ({len(panels)})  — a closer line, not a parked gate")
        for r in panels:
            print(row(r, pmap, r["detail"], registry))
    # Opt-in only: `a.section` is required, so the no-flag render keeps its six
    # sections byte-for-byte. A consumer that asks for it gets every live session's
    # last-turn closer and its class — the digest's `CLOSERS` source.
    if a.section and wanted("last-closers"):
        # ⚠️ **The registry is not the population — the heartbeat store is.** An
        # in-process SDK headless worker holds no registry entry at all (this file's
        # own `current_session_name()` says so: "0 of 21 in the registry"), so a
        # `CLOSERS` section built from the registry alone still carried no row for
        # exactly the sessions this channel exists for. `liveness-oracle.py --list`
        # is the plugin's one reader over that store and lists endpoint-only rows
        # too, so it is the population source. Paid only here, inside the opt-in
        # section: the default render must not buy a subprocess and an HTTP read.
        last_closers.extend(pane_free_closer_rows(liveness_rows(), _by_session,
                                                  pmap, registry))
        # The headless count is printed, not implied: it is the population the
        # pane-free channel classified, and the drive leg's own `headless=<H>` count
        # is checked against it (a printed 0 and a genuinely empty set must not read
        # the same).
        headless_n = sum(1 for r in last_closers if renders_headless(r))
        print(f"\nLast closers ({len(last_closers)}, headless={headless_n})"
              f"  — last-turn closer and class (ask | routine | parked-wait | none)")
        for r in last_closers:
            print(row(r, pmap, f"{closer_class(r)}: "
                               f"{closer_from_transcript(r) or 'no closer line'}",
                      registry, store_ref=True))
    if wanted("stuck"):
        print(f"\nProbably stuck > {a.stuck_min}m ({len(stuck)})")
        for r in stuck:
            print(row(r, pmap, r["detail"], registry))
    if wanted("reapable"):
        print(f"\nReapable ({len(reapable)})  — finished work on a close gate, yours to close")
        for r in reapable:
            print(row(r, pmap, r["detail"], registry))
    if wanted("idle"):
        print(f"\nIdle, turn ended: {len(idle)}")
    if wanted("needs-you") and not blocked and not stuck:
        print("\nNothing needs you.")
    if wanted("needs-you"):
        # The tally records the BLOCKED set only: it answers "which cause keeps
        # recurring", and the uncarded rows above are already a board defect
        # rather than a distinct reason a pane is parked.
        state = record_causes({cause_class(r, open_panes, task_status_from_closer)
                               for r in blocked})
        if a.resolve_owners:
            state = resolve_owners(sorted(unowned_causes(state)))
        for cause in unowned_causes(state):
            print(f"\n⚠ recurring cause with no owning task: {cause} "
                  f"({state['counts'][cause]} days) — map it in {CAUSE_STATE_PATH}")


if __name__ == "__main__":
    main()
