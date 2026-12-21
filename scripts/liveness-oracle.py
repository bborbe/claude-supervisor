#!/usr/bin/env python3
"""Is this session id live? One instrument, one answer, for the whole plugin.

Liveness is answered primarily by the attention store's **session-heartbeat endpoint**, which
holds every population in one store — an interactive tab, a headless in-process worker, a
cluster pod — so one channel answers for all of them, and the verdict is the store's own `live`
boolean (its age against its window), never a recomputation here. When that endpoint cannot be
read, the two on-disk channels answer instead; see the union paragraph below.

  --check <session-id>   LIVE (exit 0) / ABSENT (exit 1) / UNKNOWN (exit 2) / AMBIGUOUS (exit 3)
  --check <not-an-id>    MALFORMED (exit 4) — the argument is not a single session id at all
  --list                 one line per live session: `<session-id>  <where>  <name>  [<source>]`
  --coverage             endpoint-live vs registry-live counts; exit 1 when a registry-live
                         session has no live endpoint row

⚠️ **An id argument is a PREFIX, and a prefix is legal.** Callers pass prefixes: the sweep
digest carries 8-char prefixes, `[ref]` in a roster is 6 chars, `sid8` is the display
convention. A contract that rejects the input its own callers produce is the defect, not the
fix. A unique match resolves; an ambiguous one refuses rather than guesses — the semantics
`who-needs-me.py:pane_for()` already settled. The per-id route cannot resolve a prefix
(measured 2026-10-08: `/session-heartbeat/30fae0ae` → 404 for a live session), so a prefix is
resolved against the list route — and the list route is fetched FIRST, so a prefix costs ONE
round trip rather than the old 404-then-list pair; see `_check()`.

⚠️ **UNKNOWN is a third answer, not a flavour of ABSENT.** An unreachable endpoint, or a
response that is not 200 and not the store's 404, means the probe could not run — and a caller
that folds that into "not live" turns an I/O error into permission to resume, which is exactly
the double-writer this file exists to prevent. Exit 2 is deliberately distinct from exit 1.
Same rule as `live-workers.py`.

⚠️ **ABSENT is licensed only by a READABLE endpoint that positively reports the id as not
live** — a 200 carrying `live: false`, or a 404 from the store, or a readable list with no
matching id. ⚠️ **When the endpoint is UNREADABLE the licence narrows rather than widens:** the
only source that may then reach ABSENT is a registry entry the registry HOLDS and computes
`alive: False`, with no live headless stamp contradicting it. A missing entry never does — see
the union paragraph below. Nothing else may reach ABSENT either way.

⚠️ **A session with NO identity-registry entry is ABSENT only on a stale heartbeat record.**
Claude Code deletes the registry entry on exit, so an exited session has none; a session spawned
moments ago has none YET. The endpoint's record tells them apart: a `live: false` row with a
measured `age_seconds` (older than the endpoint's own window) is ABSENT, while no record at all
(the per-id 404) keeps UNKNOWN. See `_absent_licensed`.

⚠️ **A session with no registry entry AND no heartbeat row is ABSENT only on an idle transcript.**
The endpoint keeps heartbeat rows for a limited time, so a session quiet for days has neither
source left, and the stale-row rule above can never fire for it. Its transcript
(`<config dir>/projects/*/<sid>.jsonl`, newest match) disproves "spawned moments ago" when it
has been idle past `TRANSCRIPT_IDLE_SECONDS`. No transcript, a fresh one, or an unreadable
endpoint keeps UNKNOWN.

⚠️ **A registry entry that computes `alive: False` is ABSENT only while the session's transcript is
also quiet.** `alive: False` describes the RECORD's pid — gone, or the number recycled onto another
process — so a live session no longer represented by any record reads that way while it is still
writing. A transcript written within `TRANSCRIPT_RECENT_SECONDS` (120 s) keeps UNKNOWN; a transcript
that resolves to nothing keeps today's ABSENT. ⚠️ **Both ABSENT licences carry it** — the per-id
`_absent_licensed` and the endpoint-down `_local_verdict` — on one shared constant and one shared
resolver, so the two cannot drift apart.

⚠️ **ABSENT is licensed only while the endpoint's coverage of live sessions is COMPLETE, and
that is a precondition this file cannot establish for itself — it is established PER ID on the
one path that needs it.** Every verdict rests on the
store's `session-heartbeat` endpoint holding a row for EVERY live session — an interactive tab,
a headless worker, a cluster pod. While the fleet is fully stamped that holds; during a partial
rollout it does not, and then a session that is live but not yet stamping the store reads as
ABSENT. ⚠️ **That is the dangerous direction: ABSENT is the one verdict that authorises a
resume, so a partial rollout turns a live conversation into a second writer.** So do not deploy
this endpoint ahead of the sessions that must stamp it, and do not trust ABSENT until the
coverage has been MEASURED. Two measurements stand between a partial rollout and that second
writer, and both rest on ONE predicate — `alive is not False`, read from the identity registry,
the same predicate `coverage()` and `unstamped()` already use, so they cannot disagree:

  * **`--coverage` is the FLEET measurement** — it counts the endpoint's live rows against the
    identity registry's live sessions and exits non-zero while a registry-live session has no
    live endpoint row. See `coverage()`.
  * **`_absent_licensed` is the PER-ID measurement the verdict path pays**, and it is what stops
    a single `--check` from publishing ABSENT for a session the registry still calls non-dead.
    ⚠️ Until 2026-10-12 the verdict path paid neither, so a live session the endpoint had not yet
    seen read as a confident negative — measured 2026-10-10, where `--check` answered `ABSENT`
    for a session whose registry entry said `busy`, whose transcript had been written a minute
    earlier, and whose pane rendered with a live status bar.

⚠️ **ONE CLASS OF LIVE SESSION IS NEVER RE-STAMPED, and it is why a stale row is not death.**
The `mcp-timer` stamp is written by `claude-wrapper`'s heartbeat poster (`pkg/heartbeat.go`), which
posts every 30 s for each session the session registry lists with a live pid — and **deliberately
skips any session id the spawn ledger records terminal** (`done`/`error`), so a finished worker
does not read live. A session id reused by a later resume of the same id inherits that terminal
row — a resume writes no new ledger row — so the poster never posts for it again and its row
freezes at the last POST while its process runs. Measured 2026-11-11: `1c05c414` was
registry-alive on pid 81794 with its endpoint row frozen at `2026-11-09T22:09:51Z`, because its
ledger row has read `done` since `2026-11-07T08:49:12Z`. The verdict for this class is
**UNKNOWN**, never ABSENT, and the registry read in `_absent_licensed` is what keeps it there —
so that read must never be shortened to "the row says not-live, that is death". The poster's own
cadence and the ledger's terminal vocabulary are audited in `bborbe/claude-wrapper`, not here.

⚠️ **AMBIGUOUS is a fourth answer, and it is not a liveness verdict.** Two sessions sharing an
8-char prefix means the ARGUMENT did not identify one session; answering LIVE or ABSENT either
way would be a guess. Exit 3 names it and prints the candidates, so the caller can pass the
full id.

⚠️ **THE ENDPOINT IS THE PRIMARY CHANNEL AND THE ON-DISK CHANNELS ARE THE FALLBACK — a
union, never a priority flip.** The endpoint holds every population in one store (it serves
`source: cluster` and `source: mcp-timer` rows beside local ones), so while it is readable this
file reads it alone and nothing below changes. When it is NOT readable the fleet must not go
blind, because two channels still answer from disk:

  * the **identity registry**, `~/.claude/sessions/*.json` — pid-keyed, local-only: every
    session holding a socket. Blind to a session with no process of its own.
  * the **headless heartbeat store** — a file per in-process SDK worker, which has no pid and
    no registry entry. Blind to interactive tabs and to anything on another machine.

Measured 2026-11-18: `attention-controller` was down ~70 minutes, `--list --json` exited 2
with `ECONNREFUSED`, `--check` answered UNKNOWN for every id, 15 of 25 flagged rows read
`degraded` and nothing could be opened — while the registry sat readable on disk the whole
time. That is the outage this fallback removes.

⚠️ **The verdict table, and the rule each cell rests on.**

  | endpoint | registry | verdict | why |
  |---|---|---|---|
  | readable, row for id | (not consulted) | per `_verdict_for` | the store is the superset channel |
  | readable, no row | (read) | per `_absent_licensed` | unchanged since 2026-10-12 |
  | **unreadable** | `alive is True` | **LIVE** | the pid is occupied by the recorded process |
  | **unreadable** | `alive is None` | **UNKNOWN** | pid occupied, identity unprovable |
  | **unreadable** | `alive is False` | **ABSENT** | the registry HOLDS an entry and computes death |
  | **unreadable** | no entry | **UNKNOWN**, unless the headless store is live → LIVE | see below |

⚠️ **`ABSENT` is never licensed from a MISSING registry entry while the endpoint is down.**
The registry deletes an entry on exit, so "no entry" covers a session that died, a session
spawned moments ago, and — with the endpoint down — every cluster and a2a session, which has no
local entry by construction. Nothing distinguishes them without the endpoint, and `ABSENT` is
the one verdict that authorises a resume, so the answer is UNKNOWN. This is the same rule the
2026-11-17 startup-shape fix already applies on the endpoint-readable path, carried to the
fallback rather than relaxed there.

⚠️ **The predicate is `alive is not False`, the SAME one `_absent_licensed`, `coverage()` and
`unstamped()` use**, so the fallback and the primary path cannot disagree about what death is.

⚠️ **EVERY ABSENT licence runs `_holder_verdict` first, and the process table is the channel
that settles it.** `alive` is a statement about the RECORD's pid, so a record that is missing (a
session resumed before its entry was rewritten) or whose pid the OS recycled reads as death for
a session that is still running — measured 2026-12-01: `--check 4202db3e-…` answered ABSENT
while pid 64531 ran `claude --resume 4202db3e-…`, and `4046cac2` showed the same split. A
completed scan finding a live `--resume <sid>` holder licenses LIVE; an unreadable table or an
ambiguous prefix is UNKNOWN/AMBIGUOUS; only a completed scan that finds no holder lets the
wording-specific ABSENT through. The two ABSENT shapes keep distinct messages — "no
identity-registry record" vs "the registry holds it as dead" — so a reader can tell which
absence they are looking at.

⚠️ **`--list` degrades instead of refusing, and its consumer must degrade with it.** With the
endpoint unreadable the list is built from the two on-disk channels, every row carrying
`degraded: true`, and it exits 0 — a refusal blanks every caller, which is the outage. But a
registry-built list structurally OMITS cluster and a2a sessions, so `commands/open.md` Step 2C
must treat any `degraded` row as "cannot tell" and stop rather than fall through to its spawn
branch: a no-match there would otherwise spawn a duplicate onto a live cluster manager.

⚠️ **The registry read did not disappear; it moved.** The registry answers a different
question — identity, not liveness: the name a session holds, the names it used to hold, the
`cwd` to resume it into. That machinery now lives in `session-identity.py`, which this file
imports to join those fields onto `--list --json` (the shape `/supervisor:open` and
`agents/fleet-sweep-reader.md` resolve a roster row by). One reader over that store, still —
the 2026-09-26 near-miss that this file's history records was two readers over one directory
disagreeing about what an id argument means.
"""
import argparse
import errno
import glob
import importlib.util
import json
import os
import socket
import ssl
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

LIVE, ABSENT, UNKNOWN, AMBIGUOUS = 0, 1, 2, 3

# Exit code for a `--check` argument that could not have named a session at all.
# ⚠️ **Deliberately not 2.** argparse already exits 2 for its own usage errors (`--check` with
# no value at all), and `_check` returns UNKNOWN (2) for a zero-length argument. Three facts,
# three codes — reusing 2 would make a malformed VALUE indistinguishable from a missing one.
# the inbox view returns 4 for its own refusal, so the code is precedented in this tree.
MALFORMED = 4

#: The `claude-wrapper` binary — the Go `session-identity` and `live-workers` subcommands own
#: the registry read and the heartbeat-store read. `CLAUDE_WRAPPER_BIN` is the test/host
#: override.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)


def _go_timeout():
    """The outer subprocess timeout for a `claude-wrapper` read, ABOVE its internal ps budget.

    The Go `session-identity` read spends up to `SUPERVISOR_PS_BUDGET` seconds (default 20 s)
    inside its own `ps` probe and answers UNKNOWN when the budget is exhausted. An outer
    timeout equal to that budget kills the process at the same instant, before its answer is
    printed — turning a cannot-tell into an unreadable read.
    """
    raw = os.environ.get("SUPERVISOR_PS_BUDGET", "")
    try:
        budget = float(raw)
    except ValueError:
        budget = 20.0
    if not (budget > 0) or budget == float("inf"):
        budget = 20.0
    return budget + 10.0

# Why a registry-live session has no LIVE row at the endpoint — a CLOSED set, because a
# cause outside it is a classification bug, not a fourth kind of miss. Defined here, with the
# other module constants, because `_absent_licensed` uses one as a DEFAULT ARGUMENT and a
# default is evaluated when the `def` is executed, not when it is called.
CAUSE_NOT_REGISTERED = "not-registered"
CAUSE_EXPIRED = "expired"
CAUSE_KEY_MISMATCH = "key-mismatch"
CAUSES = (CAUSE_NOT_REGISTERED, CAUSE_EXPIRED, CAUSE_KEY_MISMATCH)

# A full session id is a UUID, so its hyphens sit at these offsets and nowhere else.
_UUID_SEPARATORS = frozenset((8, 13, 18, 23))
_ID_MAX = 36

# How long a session's transcript must have been idle before "spawned moments ago" is disproved.
# ⚠️ **A fresh transcript keeps UNKNOWN.** A session that is writing its transcript is live, so
# only a transcript idle past this threshold is evidence the process is gone. 15 minutes sits
# well past any tool call a live session sits inside without writing a record.
TRANSCRIPT_IDLE_SECONDS = 15 * 60

# How recent a transcript write must be to disprove a registry record's `alive: False`.
# ⚠️ **`alive: False` is a statement about the RECORD's pid, not the session.** `session-identity`
# answers it when the pid is gone or is held by a different process (`_pid_identity`), so a record
# that outlived its session plus a pid the OS has since recycled reads as death for a session that
# is demonstrably still writing. Measured 2026-11-17: two live sessions read ABSENT at 11 s and
# 34 s after a transcript write while the registry held them `busy` on a recycled pid. 120 s
# covers both with room; the cost is that a genuinely exited session reads UNKNOWN for at most
# 120 s after its last write, against a fleet round of 15 min — at most one round's delay on a
# reap, and only for a session that exited less than two minutes ago.
TRANSCRIPT_RECENT_SECONDS = 120

# The process table is the one channel that answers "is a live process holding this session?".
# ⚠️ **The registry's `alive` is a statement about the RECORD's pid, not the session.** A record
# that is missing (a session resumed before its registry entry was written) or whose pid the OS
# recycled reads as death for a session that is still running — measured 2026-12-01:
# `--check 4202db3e-…` answered ABSENT while pid 64531 ran `claude --resume 4202db3e-…`, and a
# second session reported the same split for `4046cac2`. No source above asks the process table,
# so this is the channel that licenses LIVE for the shape the other three cannot see.
# ⚠️ **ABSENT is only ever emitted after a COMPLETED scan finds no holder.** An unreadable table
# is UNKNOWN, never ABSENT — "I could not measure the precondition" is not "the precondition
# holds", the same rule the unreadable-registry and unreadable-endpoint arms already carry.
HOLDER_HELD = "held"
HOLDER_NONE = "none"
HOLDER_AMBIGUOUS = "ambiguous"
HOLDER_UNREADABLE = "unreadable"

# A wedged `ps` must not turn a `--check` into a hang. 5 s is far above the measured ~30 ms a
# full `ps -A` costs on this host, so the timeout only ever fires on a genuinely stuck table.
_PS_TIMEOUT_SECONDS = 5

# One `ps` read per process run. `--list` asks `_verdict_for` once per row, and every not-live
# row reaches the ABSENT licence — without this cache a fleet-sized list would shell out once
# per row. This file is a CLI, so "per process run" is exactly one invocation.
_PS_TABLE_CACHE = None


def _projects_dir(projects_dir=None):
    """Where transcripts live: `<config dir>/projects`, config dir = `$CLAUDE_CONFIG_DIR` or `~/.claude`."""
    if projects_dir is not None:
        return projects_dir
    config = os.environ.get("CLAUDE_CONFIG_DIR") or os.path.expanduser("~/.claude")
    return os.path.join(config, "projects")


def _transcript_idle_seconds(sid, projects_dir=None, now=None):
    """Seconds since the newest `<projects>/*/<sid>.jsonl` was written, or `None` when none exists.

    `sid` may be a prefix, so it is matched as a file-name prefix; glob metacharacters and path
    separators in it are refused, so a hostile id cannot widen the match. Several matches (one id
    resumed from two cwds, or a prefix shared by two sessions) use the NEWEST mtime: any recent
    write is a live writer, so the ambiguity can only keep UNKNOWN.
    """
    if not sid or any(c in sid for c in "*?[]/\\"):
        return None
    pattern = os.path.join(glob.escape(_projects_dir(projects_dir)), "*", sid + "*.jsonl")
    newest = None
    for path in glob.glob(pattern):
        try:
            mtime = os.stat(path).st_mtime
        except OSError:
            continue
        newest = mtime if newest is None else max(newest, mtime)
    if newest is None:
        return None
    return max(0.0, (time.time() if now is None else now) - newest)


# The attention store, resolved exactly as the rest of the plugin resolves it: the same
# variable and default `who-needs-me.py`, `attention-board.py` and `attention-ask` carry,
# so a store moved once moves everywhere and this file gains no second convention to drift.
ENDPOINT_DEFAULT = "http://localhost:18080"
HEARTBEAT_PATH = "/api/1.0/session-heartbeat"

# Seconds any one HTTP read may take. The store is local, but it is not fast under load: it
# rebuilds and serialises a 318 KB list per request, measured 2026-10-19 at ~0.95 s per concurrent
# read. 5 s sat inside the observed tail and refused healthy spawns fleet-wide, so it is 15 s.
#
# ⚠️ **Kept EQUAL to `server/session-heartbeat.mjs`'s `HEARTBEAT_TIMEOUT_MS`,
# `server/session-ledger.mjs`'s `SESSION_LEDGER_TIMEOUT_MS` and `spawn-ledger.py`'s copy.** The two
# halves of one count giving up at different points makes the failure depend on which store was
# slower, and the refusal then names a channel for a reason that is only about timing.
_HTTP_TIMEOUT = 15

# One retry, ~250 ms apart, before a read declares failure. The failure this covers is
# INTERMITTENT, not a dead store — measured 2026-10-19: the same `--count` returned UNKNOWN at
# 21:49 and succeeded 20/20 at 22:07. A retry does not weaken the refusal: two failed attempts
# still answer `None`.
_READ_ATTEMPTS = 2
_READ_RETRY_DELAY_S = 0.25


def _describe_read_failure(error):
    """The cause of a failed endpoint read, in the operator's terms.

    ⚠️ **This exists because `None` was the whole answer until 2026-10-19.** A timeout, a
    refused socket and a body that is not JSON all reached a caller as the same "could not read
    the session-heartbeat endpoint", so the next occurrence could not be attributed without a
    manual probe — measured on 2026-10-19, `worker-sessions.py --count` returned UNKNOWN at
    21:49 and succeeded 20/20 at 22:07 with no cause captured for the gap.

    The same vocabulary the `.mjs` twins use (`read-diagnostics.mjs`), so one failure reads the
    same whichever language reported it: `timeout`, `ECONNREFUSED`, `unparseable body: …`.
    """
    if isinstance(error, (TimeoutError, socket.timeout)):
        return "timeout"
    if isinstance(error, urllib.error.URLError):
        reason = error.reason
        if isinstance(reason, (TimeoutError, socket.timeout)):
            return "timeout"
        code = getattr(reason, "errno", None)
        name = errno.errorcode.get(code) if code is not None else None
        return "%s (%s)" % (name, reason) if name else "%s: %s" % (type(reason).__name__, reason)
    if isinstance(error, ValueError):
        # `json.JSONDecodeError` and `UnicodeDecodeError` both land here: the store answered, and
        # what it answered was not the JSON array this reader can use.
        return "unparseable body: %s" % error
    code = getattr(error, "errno", None)
    name = errno.errorcode.get(code) if code is not None else None
    return "%s (%s)" % (name, error) if name else "%s: %s" % (type(error).__name__, error)


def _log_read_failure(what, cause, started, on_failure=None):
    """One stderr line naming what failed, why, and how long it waited — always `None`.

    ⚠️ **The log line is emitted even when `on_failure` is passed.** The observer is how a caller
    puts the cause into its own message (the count's UNKNOWN, a refusal); it is not a replacement
    for the record. Without the line, a caller that collected the message and reported it as part
    of some other text would leave the cause out of the one stream an operator actually reads.
    """
    elapsed_ms = int(round((time.monotonic() - started) * 1000))
    message = "%s read failed after %d ms: %s" % (what, elapsed_ms, cause)
    print(message, file=sys.stderr)
    if on_failure is not None:
        on_failure(message)
    return None


_IDENTITY = None
_LIVE_WORKERS = None
_SPAWN_LEDGER = None


def endpoint_base(override=None):
    """The store's base URL: `--endpoint`, then `$ATTENTION_STORE_URL`, then localhost.

    A trailing slash is stripped so a path appended here cannot double it.
    """
    return (override or os.environ.get("ATTENTION_STORE_URL") or ENDPOINT_DEFAULT).rstrip("/")


class _GoIdentity:
    """The registry reader, delegating to `claude-wrapper session-identity --json` — the Go
    home of `session-identity.py`'s `read_registry()`."""

    def read_registry(self, registry_dir=None):
        """`{sessionId: {pid, status, name, ..., alive}}`, or `None` when unreadable."""
        args = [CLAUDE_WRAPPER, "session-identity", "--json"]
        if registry_dir:
            args += ["--dir", str(registry_dir)]
        try:
            proc = subprocess.run(args, capture_output=True, text=True, timeout=_go_timeout())
            payload = json.loads(proc.stdout or "")
        except (OSError, ValueError, subprocess.SubprocessError):
            return None
        if not isinstance(payload, dict) or not payload.get("ok"):
            return None
        registry = payload.get("registry")
        return registry if isinstance(registry, dict) else {}


class _GoLiveWorkers:
    """The heartbeat-store reader, delegating to `claude-wrapper live-workers --json` — the Go
    home of `live-workers.py`'s `read_live()`, `heartbeat_dir()` and `cluster_reachable()`."""

    def __init__(self, directory=None):
        self._directory = directory
        self._payload = None
        self._loaded = False

    def _load(self):
        if not self._loaded:
            args = [CLAUDE_WRAPPER, "live-workers", "--json"]
            if self._directory is not None:
                args += ["--dir", str(self._directory)]
            try:
                proc = subprocess.run(args, capture_output=True, text=True,
                                      timeout=_go_timeout())
                payload = json.loads(proc.stdout or "")
                self._payload = payload if isinstance(payload, dict) else None
            except (OSError, ValueError, subprocess.SubprocessError):
                self._payload = None
            self._loaded = True
        return self._payload

    def _payload_for(self, directory):
        """The payload for `directory`, reusing the cached read when it already covers it.

        `heartbeat_dir()` resolves the store path from a load; passing that path straight back
        into `cluster_reachable()` used to spawn a second `claude-wrapper live-workers`
        process because it differed from `self._directory` (None).
        """
        if directory is None or directory == self._directory:
            return self._load()
        if (self._loaded and self._payload is not None
                and self._payload.get("dir") == directory):
            return self._payload
        return _GoLiveWorkers(directory)._load()

    def heartbeat_dir(self):
        payload = self._load()
        if payload is not None and payload.get("dir"):
            return payload["dir"]
        return self._directory or ""

    def read_live(self, directory=None):
        payload = self._payload_for(directory)
        if payload is None or not payload.get("ok"):
            return None
        workers = payload.get("workers")
        return workers if isinstance(workers, list) else []

    def cluster_reachable(self, directory=None):
        payload = self._payload_for(directory)
        if payload is None or not payload.get("ok"):
            return None
        return bool(payload.get("cluster_reachable"))


def _identity():
    """The registry reader, lazy and cached — `claude-wrapper session-identity --json`.

    Lazy and cached: the verdict path (`--check`) never touches the registry, so a caller that
    only asks "is this id live?" must not pay for the identity probe. `--list` pays for it,
    because a names-less list is the shape `/supervisor:open` cannot join.
    """
    global _IDENTITY
    if _IDENTITY is None:
        _IDENTITY = _GoIdentity()
    return _IDENTITY


def _live_workers():
    """The heartbeat-store reader, lazy and cached — `claude-wrapper live-workers --json`.

    Lazy and cached, and here the laziness is the point: the marker is consulted ONLY for a
    not-live row whose `source` is `cluster` (see `_verdict_for`), so a probe that never meets
    one must not pay for a store read it will not use.
    """
    global _LIVE_WORKERS
    if _LIVE_WORKERS is None:
        _LIVE_WORKERS = _GoLiveWorkers()
    return _LIVE_WORKERS


def _spawn_ledger():
    """Import `spawn-ledger.py` (hyphenated filename -> importlib) — the guard's population.

    Lazy and cached, and here the laziness matters for a different reason than the two
    above: the ledger is read ONLY by `unstamped()`, which is reached only by the two
    `--list` paths. A caller that asks `--check <id>` — the verdict path every resume
    decision goes through — must not pay for a whole-ledger read it will not use. The
    read was 1600 files until 2026-10-14 and is one request to the session-ledger
    endpoint now; the laziness is kept because the cost is smaller, not because it went
    away.

    ⚠️ **Why the ledger is a separate module and not `worker-sessions.py`.** That file
    already held this reader, but it loads *this* file through `_load` to reach
    `read_endpoint()`, so importing it back from here closes a cycle the `_load` idiom
    does not expect. Extracting the reader to `spawn-ledger.py` is the same move this
    codebase made for the registry, and it keeps the dependency direction one-way.
    """
    global _SPAWN_LEDGER
    if _SPAWN_LEDGER is None:
        path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "spawn-ledger.py")
        spec = importlib.util.spec_from_file_location("spawn_ledger", path)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        _SPAWN_LEDGER = mod
    return _SPAWN_LEDGER


def _cluster_reachable():
    """True when the mirror refreshed the cluster reachability marker inside its TTL.

    ⚠️ **This is the signal the endpoint does NOT carry, and losing it was a safety
    regression.** On the wire a heartbeat row's `state` is the session's ACTIVITY
    (`busy` / `idle` / `waiting-on-operator`), never whether the cluster was reachable — so the
    reachability fact lives only in the LOCAL heartbeat store, in `_cluster-reachability.json`,
    which `live-workers.py` reads. A cluster worker's stamp goes stale the moment the mirror
    stops reading the cluster, and a stale stamp is indistinguishable from a dead worker in the
    store; without the marker a network fault would read as ABSENT and authorise a resume onto a
    worker that is alive behind it.

    ⚠️ **Reading the marker is not reading the registry.** The heartbeat store is a different
    directory from the session registry, so SC9's "no registry read" holds; this file still
    never opens the registry on the verdict path.

    Resolution (which directory, how old is old) is DELEGATED to `live-workers.py` rather than
    re-derived here, so the two readers cannot drift: the file that writes the marker's meaning
    is the file that reads it. A missing marker is `False` (no mirror has run) — which errs
    toward UNKNOWN for a cluster row, the safe direction.

    ⚠️ **Three states, not two: `True`, `False`, and `None`.** `False` is the definite "no mirror
    has run" (or the marker aged out); `None` is "the marker's meaning could not be resolved at
    all" — `live-workers.py` could not be imported or executed, or its API moved. `None` is
    returned rather than raised, because this runs ON the ABSENT-licensing path (a not-live
    `source: cluster` row) and an exception here would otherwise escape `_check` as exit 1 =
    ABSENT — turning "cluster reachability unknown" into "the worker is dead". `_verdict_for`
    folds both `False` and `None` to UNKNOWN.
    """
    try:
        lw = _live_workers()
        return lw.cluster_reachable(lw.heartbeat_dir())
    except Exception:  # noqa: BLE001 — an unresolvable marker is UNKNOWN, never a confident ABSENT
        return None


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


def _get_json(url, timeout=_HTTP_TIMEOUT):
    """`(status, payload)` for a GET. Raises `OSError`/`ValueError` when the read could not run.

    ⚠️ **A structured HTTP error is returned as its status, and a transport failure raises.**
    They are different facts and must stay so: a 404 or a 500 is the store speaking, and the
    caller decides what it means; an unreachable socket, a timeout, or a body that is not JSON
    is the probe failing to run, and folding either into a status is the collapse this file's
    UNKNOWN exists to prevent.
    """
    req = urllib.request.Request(url, headers={"Accept": "application/json"})
    try:
        with urllib.request.urlopen(
            req, timeout=timeout, context=_ssl_context()
        ) as resp:
            raw = resp.read().decode("utf-8")
            return resp.status, (json.loads(raw) if raw.strip() else None)
    except urllib.error.HTTPError as exc:
        try:
            raw = exc.read().decode("utf-8")
        except OSError:
            raw = ""
        try:
            return exc.code, (json.loads(raw) if raw.strip() else None)
        except ValueError:
            return exc.code, None


def read_endpoint(endpoint=None, timeout=_HTTP_TIMEOUT, on_failure=None):
    """Every row the heartbeat store serves, or `None` when the endpoint could not be read.

    `None` and `[]` are different answers and must stay so: `[]` is "read it, the store holds
    nothing", `None` is "could not read it". Collapsing them turns an unreachable store into a
    confident empty fleet — the failure this file exists to correct. A non-200 is not a
    liveness answer either, so it too is `None`.

    ⚠️ **Every `None` is LOGGED with its cause and elapsed milliseconds**, and reported to
    `on_failure` when the caller passes one — see `_describe_read_failure`. A bare `None` was the
    whole answer until 2026-10-19, which is why the fleet's lost spawns could not be attributed:
    a timeout, a refused socket and an unparseable body all read as the same message.
    """
    url = endpoint_base(endpoint) + HEARTBEAT_PATH
    started = time.monotonic()
    cause = "the read was never attempted"
    for attempt in range(1, _READ_ATTEMPTS + 1):
        if attempt > 1:
            time.sleep(_READ_RETRY_DELAY_S)
        payload, cause = _read_once(url, timeout)
        if payload is not None:
            return payload
        if attempt < _READ_ATTEMPTS:
            _log_read_failure(
                "session-heartbeat",
                "%s (attempt %d of %d, retrying)" % (cause, attempt, _READ_ATTEMPTS),
                started,
                on_failure,
            )
    return _log_read_failure("session-heartbeat", cause, started, on_failure)


def _read_once(url, timeout):
    """`(payload, cause)` — the rows when the read succeeded, the failure cause otherwise."""
    try:
        status, payload = _get_json(url, timeout)
    except (OSError, ValueError) as exc:
        return None, _describe_read_failure(exc)
    if status != 200:
        return None, "HTTP %s" % status
    if not isinstance(payload, list):
        return None, "unparseable body: expected a JSON array, got %s" % type(payload).__name__
    return payload, None


def _get_json_with_retry(url, timeout=_HTTP_TIMEOUT):
    """`(status, payload)` from `_get_json`, with one retry; re-raises the last transport error.

    ⚠️ **The last error is RE-RAISED, not returned**, so `_check`'s existing handlers keep deciding
    UNKNOWN-vs-ABSENT and the cause they print is the one that actually ended the read.
    """
    for attempt in range(1, _READ_ATTEMPTS + 1):
        if attempt > 1:
            time.sleep(_READ_RETRY_DELAY_S)
        try:
            return _get_json(url, timeout)
        except (OSError, ValueError):
            if attempt >= _READ_ATTEMPTS:
                raise


#: The wrapper's extended oracle. This file's CLI is unchanged; only the VERDICT
#: source moved from the attention store to the wrapper, which owns the probe now.
ORACLE_URL_DEFAULT = "http://127.0.0.1:18090/api/1.0/liveness/oracle"
_ORACLE_TIMEOUT = 15
_ORACLE_CACHE = {"read": False, "key": (), "rows": None}
_ORACLE_LOCK = threading.Lock()
_EXIT_BY_STATE = {"live": LIVE, "not-live": ABSENT, "unknown": UNKNOWN,
                  "ambiguous": AMBIGUOUS, "malformed": MALFORMED}


def _oracle_url():
    return os.environ.get("WRAPPER_LIVENESS_ORACLE_URL") or ORACLE_URL_DEFAULT


def _oracle_fetch(url):
    """`{session_id: row}`, or `None` when the oracle could not be read."""
    try:
        with urllib.request.urlopen(
            url, timeout=_ORACLE_TIMEOUT, context=_ssl_context()
        ) as resp:
            if resp.status == 200:
                payload = json.loads(resp.read().decode("utf-8"))
                if isinstance(payload, list):
                    return {r["session_id"]: r for r in payload
                            if isinstance(r, dict) and isinstance(r.get("session_id"), str)}
    except (urllib.error.URLError, OSError, ValueError):
        # ⚠️ UNKNOWN, never ABSENT: an unreadable oracle is not a dead session.
        return None
    return None


def _oracle_rows(session_ids=()):
    """`{session_id: row}`, or `None` when the oracle could not be read.

    With ids, the request asks the oracle for exactly those sessions (`?session=<id>`);
    without them it reads the whole list.

    ⚠️ **The whole-list read stays the fallback.** A filtered read that fails — a
    transport error, a non-200, an older daemon that ignores the parameter and answers
    nothing — must not turn every verdict UNKNOWN, which is the direction that hides a
    live session. The fallback costs one extra request only on the failure path.

    ⚠️ Only a full id is worth filtering on. `--check` accepts an 8-character prefix and
    the endpoint's filter is an exact match, so a prefix sent as `?session=` would come
    back with no rows; a short id therefore reads the whole list, exactly as it did before.
    """
    key = tuple(sorted({sid for sid in session_ids if sid and len(sid) >= 32}))
    with _ORACLE_LOCK:
        if _ORACLE_CACHE["read"] and _ORACLE_CACHE["key"] == key:
            return _ORACLE_CACHE["rows"]
        rows = None
        if key:
            query = urllib.parse.urlencode([("session", sid) for sid in key])
            rows = _oracle_fetch("%s?%s" % (_oracle_url(), query))
        if rows is None:
            rows = _oracle_fetch(_oracle_url())
        _ORACLE_CACHE["read"] = True
        _ORACLE_CACHE["key"] = key
        _ORACLE_CACHE["rows"] = rows
        return rows


def _oracle_check(session_id, endpoint=None, timeout=_HTTP_TIMEOUT, registry_dir=None,
                  projects_dir=None):
    """`(verdict, message, row)` from the wrapper's oracle — the same triple `_check` returns.

    ⚠️ **The verdict comes from Go; the CLI around it is this file's.** `main()`,
    `_list_payload`, every flag and every output shape are untouched, so the fifteen
    consumers that parse them need no change.

    ⚠️ **An `unknown` verdict (or an id the oracle holds no row for) falls back to
    `_check`.** The suites exercise the real scripts against a fixture STORE whose
    session ids the wrapper has never seen; answering UNKNOWN for those would turn every
    store-backed test into a false "cannot tell". The wrapper's decided verdicts (live,
    not-live, ambiguous, malformed) are returned as-is, and only "cannot tell" asks the
    store — the same keying the shim used (2026-12-12). It is the bridge that lets this
    file be the deleted script's replacement while the tests still stub a store.
    """
    sid = (session_id or "").strip().lower()
    if not sid:
        return UNKNOWN, "no session id given", None
    rows = _oracle_rows([sid])
    if rows is None:
        return _check(session_id, endpoint, timeout, registry_dir, projects_dir)
    row = rows.get(sid)
    if row is None:
        matches = [k for k in rows if k.lower().startswith(sid)]
        if len(matches) > 1:
            return AMBIGUOUS, "%d session ids match %s — pass a longer id: %s" % (
                len(matches), sid, ", ".join(sorted(m[:12] for m in matches))), None
        if not matches:
            # Not in the wrapper's fleet — ask the store, exactly as before.
            return _check(session_id, endpoint, timeout, registry_dir, projects_dir)
        row = rows[matches[0]]
    code = _EXIT_BY_STATE.get(row.get("state"))
    if code is None:
        return UNKNOWN, "the liveness oracle answered an unusable state %r for %s" % (
            row.get("state"), sid), None
    if code == UNKNOWN:
        # ⚠️ **The bridge, and it is deliberate.** The wrapper answers `unknown` for an id
        # it has no record of (when asked directly with `?session=`) and for a read that
        # could not run. Answering UNKNOWN there would turn every store-backed suite case
        # into a false "cannot tell", so a "cannot tell" verdict falls back to the store
        # read this CLI has always done — the same keying the shim used (2026-12-12).
        return _check(session_id, endpoint, timeout, registry_dir, projects_dir)
    return code, row.get("message") or row.get("session_id") or sid, None


def check(session_id, endpoint=None, timeout=_HTTP_TIMEOUT, registry_dir=None, projects_dir=None):
    """`(verdict, message, row)` for one id argument — `_check` guarded so it never crashes.

    ⚠️ **An exception escaping here would exit 1, which is this file's ABSENT code, so no
    exception may escape.** `main()` returns `_check`'s verdict to `sys.exit()`, and that call is
    reached only if `main()` returns at all — an uncaught exception propagates past it and Python
    exits 1, the very code every caller maps to "not live, resume is authorised". That is the
    defect class this file's history already records for `_load_start_cache`'s `OverflowError`:
    an unexpected failure answered as permission to start a second writer. So the WHOLE probe is
    wrapped: a `check()` that cannot complete answers UNKNOWN (exit 2), never a crash that reads
    as ABSENT. `_check` also returns UNKNOWN on its own terms for the two failures it can name —
    a non-string `session_id`, and an unresolvable cluster-reachability marker.

    `registry_dir` is threaded to `_check` and read **only** on the path that would otherwise
    license ABSENT — see `_absent_licensed`. The LIVE path never touches it, so a caller asking
    about a live session still pays no identity probe.
    """
    try:
        return _oracle_check(session_id, endpoint, timeout, registry_dir, projects_dir)
    except Exception as exc:  # noqa: BLE001 — any escape here is ABSENT-shaped to a caller
        return UNKNOWN, "the liveness oracle could not complete the check for %r: %s: %s" % (
            (session_id or "").strip(),
            type(exc).__name__,
            exc,
        ), None


def _stale_heartbeat_row(row):
    """True when `row` is the endpoint's own positive statement that the session went quiet long ago.

    ⚠️ **The freshness window is the ENDPOINT's, not a constant here.** `live` is the store's age
    against its window (the module docstring: "never a recomputation here"), so `live is False`
    already means "older than the window" and a second threshold would only drift from it.
    `age_seconds` must also be a number: a row that carries a not-live flag but no measurable age
    is not evidence of how long the session has been quiet, so it stays UNKNOWN. A `bool` is an
    `int` in Python and is refused explicitly.
    """
    if not isinstance(row, dict) or row.get("live") is not False:
        return False
    age = row.get("age_seconds")
    return isinstance(age, (int, float)) and not isinstance(age, bool) and age > 0


def _empty_heartbeat_row(row):
    """True when a 200 per-id row carries neither a `live` flag nor an `age_seconds`.

    The store keeps heartbeat rows for a limited time; an expired one can answer 200 with every
    field null. That is "the endpoint holds no usable record", the same fact as a 404.
    """
    return isinstance(row, dict) and row.get("live") is None and row.get("age_seconds") is None


def _absent_licensed(sid, registry_dir=None, endpoint_state="holds no row for it",
                     cause=CAUSE_NOT_REGISTERED, row=None, no_heartbeat_row=False,
                     projects_dir=None):
    """`(verdict, message, None)` for an id the endpoint holds NO row for — the ABSENT licence.

    ⚠️ **The three-tuple is `_check`'s contract, and the `None` row is part of it.** `_check`
    returns `(verdict, message, row)` and every caller unpacks three; returning a two-tuple here
    raises `ValueError: not enough values to unpack` out of `main()` — caught by `check()`'s
    blanket guard, so it degrades to UNKNOWN rather than to ABSENT, but it would have made the
    whole verdict path UNKNOWN. Measured by the reproduction harness before the suite ran.

    ⚠️ **This is the precondition the module docstring says the file "cannot establish for
    itself", established per id.** ABSENT is the one verdict that authorises a resume, and it is
    safe only while the endpoint holds a row for every live session. A session the **identity
    registry** still holds as non-dead, for which the endpoint holds **no row at all**, is exactly
    the rollout gap that docstring warns about: the endpoint has never heard of it, which is a
    statement about the endpoint's coverage and not about the session. Measured 2026-10-10: the
    probe answered `ABSENT` for a session three independent signals read live — the registry
    listed it `busy`, its transcript had been written a minute earlier, and its pane rendered.

    ⚠️ **The predicate is `alive is not False`, and it is deliberately the SAME one `coverage()`
    and `unstamped()` already use.** `session-identity.py`'s `alive` is a THREE-state — `True`
    (pid occupied and the record's `procStart` matches the live holder), `False` (the pid is gone,
    or is held by another process), and `None` (the pid is occupied but identity cannot be
    proved). Only `False` is death; `None` is "cannot tell", and reading it as death is the
    direction that resumes onto a live conversation. One predicate across the three call sites is
    what keeps `--coverage` and `--check` from disagreeing: `coverage()` reports `missing >= 1` in
    exactly the state this function refuses, which is what SC3 of the filing task asserts.

    ⚠️ **An unreadable registry is UNKNOWN, never ABSENT.** `read_registry` returns `None` for a
    missing or unreadable directory — distinct from `{}` — and "I could not measure the
    precondition" is not "the precondition holds". Same rule `coverage()` carries at exit 2, and
    the same reason `--list` refuses on an unreadable registry: absence of evidence is not
    evidence of death.

    ⚠️ **A prefix is resolved the way `_check` resolves one against the endpoint**, because the
    argument is a full id or a prefix and `read_registry` is keyed by the full id only.
    ⚠️ **A match set that is EMPTY is UNKNOWN, never ABSENT — and this inverts the 2026-10-12
    contract deliberately.** The earlier rule was that an id matching no registry entry "keeps
    its ABSENT — so the genuinely-dead case is not lost to this guard". Measured 2026-11-17:
    four live sessions read ABSENT during their startup window, because a freshly spawned
    session has no registry entry until Claude Code writes one — seconds to minutes after the
    process starts. "The registry has not heard of it" is a statement about the registry's
    COVERAGE, exactly like the endpoint's, so it cannot license the one verdict that authorises
    a resume. The trade-off is real and is accepted: a genuinely dead id whose entry has already
    been deleted can no longer be called ABSENT, so a reaper relying on this verdict must
    corroborate with the registry or a process check. An entry the registry DOES hold and
    computes as `alive: False` is death, and still ABSENT — the `non_dead` guard below.
    ⚠️ **Narrowed 2026-11-17, the same day: an empty match set is UNKNOWN unless `row` proves the
    session is not "spawned moments ago".** Claude Code DELETES the registry entry when a session
    exits, so the first rule read every EXITED worker as UNKNOWN forever — measured: 21 of 21
    flagged rows with a recorded session read `degraded/UNKNOWN`, 0 read `resume`, and 16 rows
    sat idle 20-66 min. The startup shape and the exited shape both have no registry entry; what
    tells them apart is the heartbeat endpoint's record: a just-spawned session has NO record or
    a FRESH one (`live: true`, which never reaches this function), while an exited one has a
    record the endpoint itself calls not live (`_stale_heartbeat_row`). So with no registry entry
    the answer is ABSENT only when `row` is such a record; no record (the per-id 404), or any
    unreadable one, keeps UNKNOWN.

    ⚠️ **`alive: False` is a statement about the RECORD's pid, so a recent transcript write
    disproves it.** `_pid_identity` answers `False` when the pid is gone or is held by a DIFFERENT
    process, and a record that outlived its session leaves exactly that shape once the OS recycles
    the number — while the session itself keeps writing its transcript. Measured 2026-11-17: two
    live sessions read ABSENT at 11 s and 34 s after a transcript write, both held `busy` in the
    registry on a recycled pid. So the last check before ABSENT is `_transcript_idle_seconds`:
    inside `TRANSCRIPT_RECENT_SECONDS` the answer is UNKNOWN, and a transcript that resolves to
    nothing (or is older) leaves today's ABSENT — the reaper's case, asserted independently.

    Returns `(ABSENT, "no session id matches <sid>", None)` — the original wording, byte for
    byte, so no caller's message parsing moves — or `(UNKNOWN, <why>, None)`.
    """
    # ⚠️ **The process table runs FIRST, before the registry read.** A live `--resume <sid>`
    # holder outranks a missing, dead, or unreadable record: `alive` describes the RECORD's pid,
    # so it cannot disprove a running process. An unreadable table or an ambiguous prefix stops
    # the licence here as UNKNOWN/AMBIGUOUS; only `(None, None)` — a completed scan finding no
    # holder — lets the arms below reach ABSENT.
    verdict, message = _holder_verdict(sid)
    if verdict is not None:
        return verdict, message, None
    identity = _identity().read_registry(registry_dir)
    if identity is None:
        return UNKNOWN, (
            "the identity registry could not be read (%s), so the endpoint's coverage of live "
            "sessions could not be measured and ABSENT cannot be licensed for %s"
            % (registry_dir or "default path", sid)
        ), None
    keys = list(identity)
    exact = next((k for k in keys if k.lower() == sid), None)
    matched = [exact] if exact is not None else [k for k in keys if k.lower().startswith(sid)]
    if not matched:
        if _stale_heartbeat_row(row):
            # The exited shape: Claude Code deleted the registry entry on exit, and the endpoint
            # still holds a record it calls not live. Nothing here is "spawned moments ago".
            # ⚠️ **But "no record" is not "no holder".** A session resumed before its registry
            # entry was rewritten has exactly this shape while a live `claude --resume <sid>`
            # runs; `_holder_verdict` above has already ruled that out, so this wording is
            # reached only after a completed scan found no holder.
            return ABSENT, "no identity-registry record and no live process holds %s" % sid, None
        # ⚠️ **The expired-row shape.** No registry entry and the endpoint's row has expired
        # (404 or all-null), so neither source tells "exited long ago" from "spawned moments
        # ago". The session's own transcript does: one idle past the threshold disproves the
        # "moments ago" caveat. No transcript, or a fresh one, keeps UNKNOWN. A false ABSENT puts
        # two processes on one session, which is why every condition is required.
        if no_heartbeat_row:
            idle = _transcript_idle_seconds(sid, projects_dir)
            if idle is not None and idle > TRANSCRIPT_IDLE_SECONDS:
                return ABSENT, (
                    "no identity-registry record, no heartbeat row, and no live process holds "
                    "%s (transcript idle for %d minutes)" % (sid, int(idle // 60))
                ), None
        # ⚠️ **The startup shape, and the whole point of this branch.** A session spawned
        # moments ago is absent from the registry until it is written; an id that no entry
        # matches is therefore a measurement this probe cannot make, not a session it can call
        # dead. This is the same rule as an unreadable registry two blocks up — "I could not
        # measure the precondition" is never "the precondition holds".
        return UNKNOWN, (
            "the identity registry holds no entry for %s, so the endpoint's coverage of live "
            "sessions could not be measured for it and ABSENT cannot be licensed (a session "
            "spawned moments ago is absent from the registry until it is written)"
            % sid
        ), None
    non_dead = [k for k in matched if (identity.get(k) or {}).get("alive") is not False]
    if non_dead:
        # ⚠️ **The cause is part of the message, not a new exit code.** A distinct code would
        # change what every caller maps to "not live, resume is authorised"; UNKNOWN already
        # means "cannot tell", and `cause=` is what lets a reader tell a registration gap from a
        # lapsed stamp without moving the verdict.
        return UNKNOWN, (
            "%s is held by the identity registry as non-dead while the session-heartbeat "
            "endpoint %s — the endpoint's coverage of live sessions is "
            "incomplete, so ABSENT cannot be licensed (cause: %s)" % (non_dead[0], endpoint_state, cause)
        ), None
    # ⚠️ **`alive: False` is a statement about the RECORD, not the session.** Every matched entry
    # has a pid the OS no longer holds for it — which is exactly what a record that outlived its
    # session looks like AFTER the pid number is recycled onto another process. So the last
    # question before ABSENT is whether the session is still writing: a transcript written inside
    # `TRANSCRIPT_RECENT_SECONDS` disproves death, and the record's pid is the stale half.
    # ⚠️ **`idle is None` keeps today's answer.** A transcript that resolves to nothing is no
    # evidence either way, so the genuinely-dead id whose transcript was cleaned up still reads
    # ABSENT — the reaper keeps the one verdict it reclaims on (SC2 of the filing task).
    idle = _transcript_idle_seconds(sid, projects_dir)
    if idle is not None and idle <= TRANSCRIPT_RECENT_SECONDS:
        return UNKNOWN, (
            "%s is held by the identity registry as dead (alive: False) while its transcript "
            "was written %ds ago — a live session whose record's pid was recycled reads this "
            "way, so ABSENT cannot be licensed (cause: %s)" % (matched[0], int(idle), cause)
        ), None
    return ABSENT, "the identity registry holds %s as dead and no live process holds it" % matched[0], None


def _headless_live_ids():
    """`{session_id}` the headless heartbeat store calls live, or `None` when it cannot be read.

    ⚠️ **`None` and `set()` are different answers** — the same rule `read_live` carries. An
    unreadable store must not read as "no headless worker is live", because that is the
    resume-authorising direction. `live-workers.py` already owns the resolution (which
    directory, what TTL, what a stale cluster stamp means), so this delegates rather than
    re-deriving a second reader over the same files.
    """
    try:
        lw = _live_workers()
        stamps = lw.read_live(lw.heartbeat_dir())
        if stamps is None:
            return None
        # ⚠️ **The comprehension is INSIDE the guard, and the `isinstance` check is on the id.**
        # A stamp whose `session_id` is a list or a dict is unhashable, so the set build would
        # raise `TypeError` — and on the `--list` path that escape is a traceback with exit 1,
        # this file's ABSENT code. `--check` is saved by `check()`'s blanket guard; `--list` is
        # not. The same rule `coverage()` applies to a malformed endpoint row.
        return {
            s["session_id"]
            for s in stamps
            if isinstance(s, dict)
            and s.get("state") == "live"
            and isinstance(s.get("session_id"), str)
            and s["session_id"]
        }
    except Exception:  # noqa: BLE001 — an unreadable store is UNKNOWN, never a confident empty
        return None


def _ps_table(refresh=False):
    """`[(pid, command)]` from one `ps -A -o pid=,command=`, or `None` when it cannot be read.

    ⚠️ **One call, cached for the process run.** `--list` reaches the ABSENT licence once per
    not-live row, so an uncached table would shell out once per row. The cache is deliberately
    per-process: this file is a CLI, and a fresh `ps` on every invocation is what keeps a
    session that started *after* the last read visible.

    `None` (not `[]`) on failure — an empty list would read as "no process holds anything",
    which is the direction that licenses a wrong ABSENT.
    """
    global _PS_TABLE_CACHE
    if _PS_TABLE_CACHE is not None and not refresh:
        return _PS_TABLE_CACHE
    try:
        out = subprocess.run(
            ["ps", "-A", "-o", "pid=,command="],
            capture_output=True,
            text=True,
            timeout=_PS_TIMEOUT_SECONDS,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    if out.returncode != 0:
        return None
    rows = []
    for line in out.stdout.splitlines():
        parts = line.strip().split(None, 1)
        if len(parts) == 2:
            rows.append((parts[0], parts[1]))
    _PS_TABLE_CACHE = rows
    return rows


def _resume_targets(command):
    """The session ids one process's argv names via `--resume <id>`, `--resume=<id>` or `--session-id <id>`.

    ⚠️ **Both spellings are read, and `--session-id` is not an afterthought.** Measured on this
    host 2026-12-04: the fleet's headless workers are started with `--session-id <uuid>` (the
    `claude-wrapper` daemon's spawn form) while resumed tab sessions use `--resume <uuid>`. A
    parser that read only `--resume` would leave the whole headless population invisible to this
    channel — the population whose registry record is most likely to lag.

    `--continue` names no id and is deliberately not matched; a session resumed that way is
    still invisible here, and this function does not guess.
    """
    tokens = (command or "").split()
    targets = []
    for index, token in enumerate(tokens):
        if token in ("--resume", "--session-id") and index + 1 < len(tokens):
            targets.append(tokens[index + 1])
        elif token.startswith("--resume=") or token.startswith("--session-id="):
            targets.append(token.split("=", 1)[1])
    return targets


def _live_holder(sid, ps_reader=None):
    """`(state, detail)` — whether a live process holds `sid`.

    `state` is one of `HOLDER_HELD` (exactly one id matching `sid` is held), `HOLDER_AMBIGUOUS`
    (a prefix names more than one held id), `HOLDER_NONE` (the table was read and nothing holds
    it), or `HOLDER_UNREADABLE` (the table could not be read).

    ⚠️ **`sid` is a prefix as well as a full id**, because `_check` accepts both and this gate
    sits behind the same argument. A prefix that matches two live holders is AMBIGUOUS rather
    than a guess — the same refusal `_check` already makes against the endpoint's list.

    `ps_reader` is the test seam: the suite substitutes a synthetic table so a fixture's verdict
    does not depend on which sessions happen to be running on the host.
    """
    sid = (sid or "").strip().lower()
    if not sid:
        return HOLDER_UNREADABLE, "no session id given"
    reader = ps_reader or _ps_table
    rows = reader()
    if rows is None:
        return HOLDER_UNREADABLE, "the process table could not be read"
    hits = {}
    for pid, command in rows:
        for target in _resume_targets(command):
            low = target.lower()
            if low == sid or low.startswith(sid):
                hits.setdefault(target, pid)
    if not hits:
        return HOLDER_NONE, "no live process holds it"
    if len(hits) > 1:
        return HOLDER_AMBIGUOUS, "%d live processes hold ids matching it (%s)" % (
            len(hits),
            ", ".join(sorted(hits)[:3]),
        )
    target, pid = next(iter(hits.items()))
    return HOLDER_HELD, "live process %s holds %s" % (pid, target)


def _holder_verdict(sid):
    """`(verdict, message)` from the process table, or `(None, None)` when no holder is found.

    ⚠️ **This is the guard that separates "no record" from "the session is gone", and it runs
    FIRST in both ABSENT licences — before the registry read.** A proven live holder outranks a
    missing, dead, or unreadable record: `alive` describes the RECORD's pid, so it cannot
    disprove a live `--resume <sid>` process. Returning `(None, None)` is what lets the caller
    continue to its own wording-specific ABSENT once a completed scan finds no holder.

    ⚠️ **An unreadable table and an ambiguous prefix stop the licence here**, as UNKNOWN and
    AMBIGUOUS — neither is ABSENT, and only ABSENT authorises a resume.
    """
    state, detail = _live_holder(sid)
    if state == HOLDER_HELD:
        return LIVE, "%s — %s, so the record's death is not believed" % (sid, detail)
    if state == HOLDER_AMBIGUOUS:
        return AMBIGUOUS, "%s — %s, so ABSENT cannot be licensed" % (sid, detail)
    if state == HOLDER_UNREADABLE:
        return UNKNOWN, "%s — %s, so ABSENT cannot be licensed" % (sid, detail)
    return None, None


def _local_verdict(sid, registry_dir=None, why="", projects_dir=None):
    """`(verdict, message, row)` from the on-disk channels, for when the endpoint cannot be read.

    ⚠️ **This is the fallback half of the union and it may never license `ABSENT` from a
    missing registry entry.** The registry deletes an entry on exit, so "no entry" covers a
    session that died, one spawned moments ago, and — with the endpoint down — every cluster
    and a2a session, which has no local entry by construction. Nothing distinguishes them
    without the endpoint, and `ABSENT` authorises a resume, so that cell is UNKNOWN.

    The registry's three-state `alive` maps exactly as `_absent_licensed` maps it, on the same
    `alive is not False` predicate, so the two paths cannot disagree: `True` → LIVE, `None` →
    UNKNOWN, `False` → ABSENT (the registry HOLDS an entry and computes death).

    ⚠️ **`alive: False` is a statement about the RECORD's pid, so a recent transcript write
    disproves it — the same arm `_absent_licensed` carries.** `_pid_identity` answers `False`
    when the pid is gone or is held by a DIFFERENT process, so a record that outlived its
    session reads that way once the OS recycles the number, while the session keeps writing.
    A transcript written within `TRANSCRIPT_RECENT_SECONDS` therefore keeps UNKNOWN here too;
    one that resolves to nothing, or is older, leaves today's ABSENT. ⚠️ **One window, two
    arms**: the constant and the resolver are shared with `_absent_licensed` deliberately, so
    the two ABSENT licences cannot drift apart.

    The `row` returned is `None` on every branch: there is no heartbeat row to carry, and
    `_check`'s callers unpack three values.
    """
    # ⚠️ **The process table runs FIRST here too.** The fallback's other channels are all
    # record-shaped, so a live `--resume <sid>` holder must outrank them — the same rule
    # `_absent_licensed` carries, so the two ABSENT licences cannot disagree.
    verdict, message = _holder_verdict(sid)
    if verdict is not None:
        return verdict, message, None
    identity = _identity().read_registry(registry_dir)
    if identity is None:
        return UNKNOWN, (
            "%s — and the identity registry could not be read either (%s), so liveness cannot "
            "be measured for %s" % (why, registry_dir or "default path", sid)
        ), None
    keys = list(identity)
    exact = next((k for k in keys if k.lower() == sid), None)
    matched = [exact] if exact is not None else [k for k in keys if k.lower().startswith(sid)]
    # ⚠️ **Both channels are matched BEFORE any verdict is returned.** The headless store is the
    # endpoint-down substitute for a heartbeat row, so consulting it only after a registry miss
    # would let a dead registry row answer ABSENT while a live headless stamp for the same id
    # sat unread — the resume-authorising direction this fallback exists to keep shut. The
    # union also means a prefix that names one dead registry entry and one live headless id is
    # AMBIGUOUS rather than a guess.
    headless = _headless_live_ids()
    hits = sorted(
        h for h in (headless or ())
        if isinstance(h, str) and (h.lower() == sid or h.lower().startswith(sid))
    )
    all_matches = sorted(set(matched) | set(hits))
    if len(all_matches) > 1:
        return AMBIGUOUS, "%d session ids match %s — pass a longer id: %s" % (
            len(all_matches), sid, ", ".join(m[:12] for m in all_matches)
        ), None
    if hits:
        # A live headless stamp is a POSITIVE answer, and it outranks a dead registry row for
        # the same id: the store's stamp is refreshed while the turn runs, the registry row can
        # lag or be stale. A positive from any channel is an answer.
        return LIVE, "%s (live headless stamp)" % why, None
    if matched:
        rec = identity.get(matched[0]) or {}
        alive = rec.get("alive")
        if alive is True:
            return LIVE, "%s (identity registry reports pid %s alive)" % (
                why, rec.get("pid")
            ), None
        if alive is None:
            return UNKNOWN, (
                "%s — %s holds a pid the identity registry cannot prove, so liveness cannot be "
                "decided from disk" % (why, matched[0])
            ), None
        # `alive is False`: the registry HOLDS the entry and computes death — but that only
        # licenses ABSENT when the OTHER channel could be read. ⚠️ **An unreadable headless
        # store is `None`, not an empty set**, and collapsing the two would let a dead registry
        # row answer ABSENT while a live headless stamp sat unread — the resume-authorising
        # direction this whole fallback exists to keep shut, and the union rule stated above.
        if headless is None:
            return UNKNOWN, (
                "%s — %s computes dead, but the headless heartbeat store could not be read, so "
                "ABSENT cannot be licensed" % (why, matched[0])
            ), None
        # ⚠️ **The record's death is disproved by a transcript written moments ago.** This is
        # the second ABSENT licence in the file, so it carries the same guard `_absent_licensed`
        # carries: a recycled pid on a record that outlived its session reads as death for a
        # session that is demonstrably still writing. `idle is None` keeps today's ABSENT — a
        # transcript that resolves to nothing is no evidence either way.
        idle = _transcript_idle_seconds(sid, projects_dir)
        if idle is not None and idle <= TRANSCRIPT_RECENT_SECONDS:
            return UNKNOWN, (
                "%s — %s computes dead, but its transcript was written %ds ago; a live session "
                "whose record's pid was recycled reads this way, so ABSENT cannot be licensed"
                % (why, matched[0], int(idle))
            ), None
        return ABSENT, "%s (identity registry reports the pid gone for %s, and no live process holds it)" % (
            why, matched[0]
        ), None
    return UNKNOWN, (
        "%s — and no identity registry entry and no live headless stamp exist for %s; a session "
        "spawned moments ago and a cluster session look identical here, so ABSENT cannot be "
        "licensed" % (why, sid)
    ), None


def is_session_id(value):
    """Could `value` name a session — a prefix of one, or a full UUID?

    ⚠️ **This validates the argument's SHAPE, never its existence.** `True` here still reaches
    the verdict path, where a well-formed id matching nothing is the genuine ABSENT. The two
    must not be collapsed: ABSENT is the one verdict that authorises a resume, so it may only be
    reached by an argument that could have named a session in the first place.

    ⚠️ **Loose about length on purpose, and that is load-bearing.** `_check` matches by
    `startswith`, so *any* prefix of a real id is a legitimate argument — and on a collision it
    answers `AMBIGUOUS — … pass a longer id: <m[:12]>`, handing the caller a **12-char prefix**
    as the recovery input. A rule demanding exactly 8 characters would refuse the instrument's
    own instruction, which is a regression rather than a tightening.

    ⚠️ **Strict about hyphens, and that is what separates a prefix from prose.** They are
    admitted only at the UUID separator offsets, so the 12-char recovery prefix of a hyphenated
    id (`fa2dc5f3-8dd`) passes while `not-an-id-at-all` — hyphens at 3/6/9/12 — does not.

    Case is folded because `_check` folds it: a guard stricter than the function it fronts would
    turn an id that resolves today into an input error.

    ⚠️ **The caller must not strip before calling this.** A whitespace-only argument is malformed
    here and is *not* the same fact as a zero-length one — `_check`'s own `.strip()` would fold
    the two together, which is why the empty case is settled by the caller instead.
    """
    if not value or len(value) > _ID_MAX:
        return False
    for index, char in enumerate(value.lower()):
        if char == "-":
            if index not in _UUID_SEPARATORS:
                return False
        elif not ("0" <= char <= "9" or "a" <= char <= "z"):
            return False
    return True


def _check(session_id, endpoint=None, timeout=_HTTP_TIMEOUT, registry_dir=None, projects_dir=None):
    """`(verdict, message, row)` for one id argument, from the endpoint with a disk fallback.

    ⚠️ **The list route is fetched FIRST, and that is a cost fix, not a taste.** The per-id
    route is an EXACT lookup and 404s on a prefix (measured 2026-10-08:
    `/session-heartbeat/30fae0ae` → 404 for a live session), so resolving a prefix through it
    cost TWO round trips — the 404, then the whole-store list. Prefixes are what the fleet
    actually passes (`agents/fleet-sweep-reader.md` documents 8-char prefixes), so every probe
    doubled into a full-store fetch. The list route resolves BOTH a full id and a prefix in ONE
    fetch, so it is the primary route and the argument is matched against it:

      1. the **list** route. HTTP 200 carries every row the store holds — live and stale. An
         EXACT match is a dict lookup (the fast path, no prefix scan); otherwise the argument is
         a PREFIX and is matched by `startswith`. ⚠️ **Any status other than 200, and any
         unreachable endpoint, is UNKNOWN — never ABSENT.**
      2. only when step 1 was readable and matched NOTHING, the **per-id** route confirms the
         would-be ABSENT — because ABSENT is the one verdict that authorises a resume, it is the
         one verdict that pays for a second look. A 404 → ABSENT; a row → LIVE/ABSENT by its
         `live`; anything else → UNKNOWN.

    ⚠️ **The id is percent-encoded into the per-id URL (`quote(sid, safe="")`), and that is the
    only thing between a hostile argument and a path traversal or a query injection.** The id
    comes from a roster digest rather than a user, but it is still an argument — the suite drives
    `../`, `?` and `%2f` through it and asserts the wire never carries them raw.

    ⚠️ **A row whose `live` is not a boolean is UNKNOWN, never ABSENT.** The store computes
    `live` from age against its window and always sends it; a row that carries something else
    is a store this reader does not understand, and "I do not understand this row" must not
    become permission to resume onto a live conversation.
    """
    sid = (session_id or "").strip().lower()
    if not sid:
        return UNKNOWN, "no session id given", None
    base = endpoint_base(endpoint)

    started = time.monotonic()
    try:
        status, rows = _get_json_with_retry(base + HEARTBEAT_PATH, timeout)
    except (OSError, ValueError) as exc:
        # ⚠️ **The fallback, not a bare UNKNOWN.** An unreachable endpoint used to answer
        # UNKNOWN for every id, which blanked the fleet whenever one local process restarted
        # (measured 2026-11-18). The on-disk channels still answer, and `_local_verdict` may
        # only ever return LIVE from a positive — it can never license ABSENT without an entry.
        return _local_verdict(
            sid,
            registry_dir,
            "session-heartbeat endpoint unreachable at %s after %d ms (%s)" % (
                base,
                int(round((time.monotonic() - started) * 1000)),
                _describe_read_failure(exc),
            ),
            projects_dir=projects_dir,
        )
    if status != 200 or not isinstance(rows, list):
        # ⚠️ **Not ABSENT.** A 5xx, a 403, a body that is not JSON — none of them is the store
        # saying "this session is gone", and reading one as ABSENT is the resume-onto-a-live-
        # conversation this file exists to prevent. A store that is up but broken is still a
        # store this probe cannot read, so it takes the same fallback.
        #
        # The elapsed time is reported here too: a slow store that answered with a wrong shape is
        # a different fact from one that answered instantly, and the difference is what tells a
        # loaded host from a misrouted endpoint.
        return _local_verdict(
            sid,
            registry_dir,
            "session-heartbeat endpoint returned HTTP %s after %d ms" % (
                status,
                int(round((time.monotonic() - started) * 1000)),
            ),
            projects_dir=projects_dir,
        )

    # The list carries every session the store has ever seen, live or stale — a stale row is
    # matched too, exactly as the registry's own keys were: the argument identifies a session,
    # and whether that session is live is the verdict that follows, not part of the match.
    # ⚠️ **A `session_id` that is not a string is UNKNOWN, never matched and never ABSENT** — the
    # same rule `_verdict_for` applies to a non-boolean `live`: the argument is a string, so a row
    # whose id is not a string cannot be compared to it, and "I cannot rule this row out" is not
    # "this session is gone". Checking the type here (rather than trusting the `.lower()` below)
    # is also what keeps an `AttributeError` from escaping `_check` as exit 1 = ABSENT.
    malformed = [
        r for r in rows
        if isinstance(r, dict) and r.get("session_id") and not isinstance(r.get("session_id"), str)
    ]
    if malformed:
        return UNKNOWN, (
            "the session-heartbeat endpoint served %d row(s) whose `session_id` is not a string "
            "— cannot match the argument against them" % len(malformed)
        ), None
    by_id = {
        r["session_id"]: r
        for r in rows
        if isinstance(r, dict) and r.get("session_id")
    }
    # ⚠️ **`by_id` spans STALE rows too, so a prefix shared with a long-dead session now reads
    # AMBIGUOUS where it used to resolve.** The old per-id route was an exact lookup that only
    # ever saw a live row; matching against the whole list means a prefix can collide with a row
    # the store has kept since a session died. That is a trade-off, not a bug: it fails SAFE —
    # AMBIGUOUS is a refusal, never a wrong LIVE or ABSENT — and the caller resolves it by
    # passing a longer id, which the AMBIGUOUS message names. See the module docstring on why a
    # prefix is legal input in the first place.
    #
    # ⚠️ **The full-id case now transfers the WHOLE store, not one row.** The list route is
    # fetched first so a prefix costs one round trip instead of two, and that makes a full-id
    # probe pay for every row the store holds — the price of resolving both input shapes on one
    # route. The exact-match fast path below is still a single dict lookup, so the added cost is
    # bandwidth, not CPU.
    # The exact-match fast path: a full id is one dict lookup, and the prefix scan is skipped.
    exact = next((k for k in by_id if k.lower() == sid), None)
    if exact is not None:
        return _verdict_for(by_id[exact], sid, registry_dir, projects_dir)
    matches = sorted(sid_ for sid_ in by_id if sid_.lower().startswith(sid))
    if len(matches) > 1:
        # 12 chars, not 8: the caller already passed a prefix long enough to collide, so
        # echoing 8 back hands them two identical strings and no way to tell them apart.
        return AMBIGUOUS, "%d session ids match %s — pass a longer id: %s" % (
            len(matches),
            sid,
            ", ".join(m[:12] for m in matches),
        ), None
    if len(matches) == 1:
        return _verdict_for(by_id[matches[0]], sid, registry_dir, projects_dir)

    # The list was readable and matched nothing. Confirm against the per-id route before
    # licensing ABSENT — the one verdict a caller acts on by starting a second writer.
    #
    # ⚠️ **And a 404 from that route is NOT sufficient on its own: the identity registry is read
    # before ABSENT is licensed.** `_absent_licensed` holds the rule and the reasoning; the short
    # version is that "the endpoint has no row" is a fact about the endpoint's COVERAGE, and a
    # session the registry still calls non-dead is one the endpoint has simply never heard of.
    # The `--list` path already pays this precondition (`unstamped()`); until 2026-10-12 the
    # verdict path did not, which is how `ABSENT` was published for a demonstrably live session.
    started = time.monotonic()
    try:
        status, row = _get_json_with_retry(
            "%s%s/%s" % (base, HEARTBEAT_PATH, urllib.parse.quote(sid, safe="")), timeout
        )
    except (OSError, ValueError) as exc:
        return _local_verdict(
            sid,
            registry_dir,
            "session-heartbeat endpoint unreachable at %s after %d ms (%s)" % (
                base,
                int(round((time.monotonic() - started) * 1000)),
                _describe_read_failure(exc),
            ),
            projects_dir=projects_dir,
        )
    if status == 200 and isinstance(row, dict):
        return _verdict_for(row, sid, registry_dir, projects_dir)
    if status == 404:
        return _absent_licensed(sid, registry_dir, no_heartbeat_row=True, projects_dir=projects_dir)
    return UNKNOWN, "session-heartbeat endpoint returned HTTP %s for %s after %d ms" % (
        status,
        sid,
        int(round((time.monotonic() - started) * 1000)),
    ), None


def _registry_has_entry(sid, registry_dir=None):
    """`True` when the identity registry holds a record for `sid`, `False` when it does not,
    `None` when the registry could not be read.

    ⚠️ **A live heartbeat with no registry entry is the unaddressable shape.** The registry is
    pid-keyed and Claude Code writes it, so a session that is alive and stamping the endpoint
    can still have no entry — a wrapper-spawned headless run, or one resumed without a fresh
    write. Every registry-keyed verb (`restart-precheck.py`, `close-worker.py`,
    `send_agent_message`) then refuses it with `unknown-session-id`, while this reader answers
    LIVE from the heartbeat. The marker lets a caller see the split instead of having to join
    the two sources itself.
    """
    identity = _identity()
    try:
        registry = identity.read_registry(registry_dir)
    except Exception:  # noqa: BLE001 — an unreadable registry is `None`, never a crash
        return None
    if registry is None:
        return None
    return any(k.lower() == sid.lower() for k in registry)


def _verdict_for(row, sid, registry_dir=None, projects_dir=None):
    """`(verdict, message, row)` for a single heartbeat row. UNKNOWN when `live` is unusable.

    ⚠️ **A not-live CLUSTER row is UNKNOWN while the local reachability marker is stale.** The
    endpoint's `state` field is the session's ACTIVITY and says nothing about reachability, so
    the fact that the cluster could not be read survives only in the local heartbeat store — see
    `_cluster_reachable`. A cluster worker whose stamp has gone stale because the mirror lost the
    cluster is a worker that may be ALIVE behind a network fault; folding that into ABSENT would
    authorise a resume onto it. `UNKNOWN` never authorises a resume, so it is the safe direction.
    A cluster row with a FRESH marker, and any non-cluster row, then have their death decided by
    the identity registry rather than by the row — see `_absent_licensed`. A row that says
    `live: false` for a session whose process is still running is exactly the stale-row case this
    gate exists to catch, and it is the same predicate the no-row path already pays.
    """
    full = row.get("session_id") or sid
    live = row.get("live")
    if live is True:
        # A live heartbeat with NO identity-registry entry is the unaddressable shape: every
        # registry-keyed verb (`restart-precheck`, `close-worker`, `send_agent_message`)
        # refuses it while this reader answers LIVE. Mark it, so a caller sees the split
        # instead of having to join the two sources itself.
        # ⚠️ **Cluster and a2a sessions are excluded.** They have no LOCAL entry by
        # construction — they are registered elsewhere — so the marker would fire on the
        # whole remote fleet and mean nothing.
        source = (row.get("source") or "").lower()
        if not source.startswith("a2a") and source != "cluster":
            if _registry_has_entry(full, registry_dir) is False:
                return LIVE, "%s (UNREGISTERED — live heartbeat, no identity-registry entry)" % full, row
        return LIVE, full, row
    if live is False:
        if row.get("source") == "cluster":
            reachable = _cluster_reachable()
            # `True` is the only value that licenses ABSENT here. `False` is a stale marker (no
            # mirror has run, or it aged out); `None` is a marker whose meaning could not be
            # resolved (the `live-workers.py` sibling unavailable). Both mean the cluster could
            # not be read, so the row's staleness proves nothing — see `_cluster_reachable`.
            if reachable is not True:
                why = (
                    "the local reachability marker could not be resolved (`live-workers.py` is "
                    "unavailable or unreadable)"
                    if reachable is None
                    else "the local reachability marker is stale"
                )
                return UNKNOWN, (
                    "%s is a cluster session and %s — the cluster could not be read, so this "
                    "row's staleness proves nothing" % (full, why)
                ), row
        verdict, why, _ = _absent_licensed(
            full, registry_dir, "serves a stale `live: false` row for it", CAUSE_EXPIRED, row
        )
        return verdict, why, row
    if _empty_heartbeat_row(row):
        # An expired row served with every field null: the same fact as a 404 — the endpoint
        # holds no usable record. See `_empty_heartbeat_row`.
        verdict, why, _ = _absent_licensed(
            full, registry_dir, no_heartbeat_row=True, projects_dir=projects_dir
        )
        return verdict, why, row
    return UNKNOWN, (
        "%s has a heartbeat row with no usable `live` flag — cannot decide liveness" % full
    ), row


def _miss_cause(sid, by_id):
    """`(cause, extra)` — WHY the endpoint holds no LIVE row for a registry-live session.

    ⚠️ **A closed set, and every member names a different repair.** `missing` alone folded
    three unlike facts into one number, so a fleet reading `missing=12` could not tell a
    registration outage from twelve idle sessions whose stamp lapsed — measured 2026-11-15:
    all twelve held a row reading `live: false` with `source: mcp-timer` and an `age_seconds`
    of ~14 900 s, i.e. the store could see every one of them and was answering about them.
    Labelling those `not-registered` would have been a false report of a registration fault.

      * `expired` — the endpoint HAS a row keyed by this id and reports it not live. The
        session's own stamp lapsed; nothing about registration is broken. Carries the row's
        `age_seconds`, so a blanket label is distinguishable from a measured one.
      * `key-mismatch` — no row under this id, but one whose key is the same id under a
        different shape (case or hyphenation). The session announced itself under a key this
        reader cannot match. Carries `found_as`, the key it was found under.
      * `not-registered` — no row at all, under this id or a normalised variant. The endpoint
        has never heard of the session: the only member that is a genuine coverage gap.
    """
    row = by_id.get(sid)
    if row is not None:
        return CAUSE_EXPIRED, {"age_seconds": row.get("age_seconds")}
    flat = sid.replace("-", "").lower()
    for key in by_id:
        if key.replace("-", "").lower() == flat:
            return CAUSE_KEY_MISMATCH, {"found_as": key}
    return CAUSE_NOT_REGISTERED, {}


def coverage_report(endpoint=None, registry_dir=None, timeout=_HTTP_TIMEOUT):
    """`(verdict, line, misses)` — the coverage counts plus one classified entry per miss.

    `misses` is `None` when the measurement could not be taken (the same UNKNOWN case the
    line already names), `[]` when complete, and otherwise one dict per missing id carrying
    `session_id`, `cause` and the cause's own evidence (`age_seconds` / `found_as`).
    """
    rows = read_endpoint(endpoint, timeout)
    if rows is None:
        return UNKNOWN, "UNKNOWN — cannot read the session-heartbeat endpoint at %s" % endpoint_base(endpoint), None
    identity = _identity().read_registry(registry_dir)
    if identity is None:
        return UNKNOWN, "UNKNOWN — cannot read the identity registry (%s)" % (registry_dir or "default path"), None
    # ⚠️ **The `isinstance(..., str)` guard is what keeps a malformed row from crashing the
    # measurement.** A row carrying `live: true` and a non-string `session_id` (a list or a
    # dict) is unhashable, so the set build would raise `TypeError` out of `main()` and Python
    # would exit 1 — this file's ABSENT code. `_check` guards the identical case at the verdict
    # path; the diagnostic path is not a place to be looser.
    by_id = {}
    for r in rows:
        if not isinstance(r, dict):
            continue
        row_sid = r.get("session_id")
        if not (isinstance(row_sid, str) and row_sid):
            continue
        # A live row wins over a stale one for the same id: the store should hold one row per
        # session, and if it ever holds two, the classification must not depend on row order.
        if r.get("live") is True or row_sid not in by_id:
            by_id[row_sid] = r
    endpoint_live = {sid for sid, r in by_id.items() if r.get("live") is True}
    registry_live = {sid for sid, rec in identity.items() if rec.get("alive") is not False}
    missing = sorted(registry_live - endpoint_live)
    misses = []
    for sid in missing:
        cause, extra = _miss_cause(sid, by_id)
        entry = {"session_id": sid, "cause": cause}
        entry.update(extra)
        misses.append(entry)
    counts = {cause: sum(1 for m in misses if m["cause"] == cause) for cause in CAUSES}
    line = "endpoint_live=%d registry_live=%d missing=%d %s" % (
        len(endpoint_live),
        len(registry_live),
        len(missing),
        " ".join("%s=%d" % (cause, counts[cause]) for cause in CAUSES),
    )
    return (ABSENT if missing else LIVE), line, misses


def coverage(endpoint=None, registry_dir=None, timeout=_HTTP_TIMEOUT):
    """`(verdict, line)` — the countable stamp-coverage state the ABSENT precondition needs.

    ⚠️ **It reads the endpoint and `session-identity.py` and NOTHING else** — deliberately not
    the heartbeat store's stamps, so it measures the same two sources `--check` decides from. It
    answers one question: does every session the identity registry calls live have a live row at
    the endpoint? `endpoint_live` counts the endpoint's `live: true` rows; `registry_live`
    counts the registry's NON-DEAD sessions (`alive is not False` — a session whose pid is
    occupied but whose identity cannot be proven is still one that must be stamped, so counting
    only `alive is True` would read a partial rollout as complete, the exact direction that makes
    ABSENT unsafe); `missing` is the difference.

    The line also carries a count per cause (`not-registered` / `expired` / `key-mismatch`);
    `coverage_report()` holds the classification and the reasoning behind it.

    Exit codes: 0 complete, 1 incomplete (a registry-live session has no live endpoint row), 2
    the measurement could not be taken (an unreadable endpoint or registry) — never a fabricated
    `0`, because "could not measure" and "measured complete" are different facts.
    """
    verdict, line, _misses = coverage_report(endpoint, registry_dir, timeout)
    return verdict, line


def safe_coverage_report(endpoint=None, registry_dir=None, timeout=_HTTP_TIMEOUT):
    """`coverage_report()` guarded so no exception can escape `main()` as exit 1.

    ⚠️ **Same invariant `check()` carries, and for the same reason.** `coverage_report()`
    reaches the registry through `_identity()`, which `exec_module`s a sibling file with no
    guard — so a missing or unparseable `session-identity.py` raises straight out of it, and
    `main()` returning is the only thing between that and `sys.exit(1)`. One is this file's
    ABSENT code, which every caller reads as "not live, resume is authorised"; a diagnostic
    that cannot be taken is UNKNOWN (exit 2), never a crash wearing ABSENT's exit code.

    ⚠️ **One guard, not two.** This replaces `safe_coverage()`, which wrapped the older
    `(verdict, line)` reader: with `--coverage` now reading the richer report, keeping both
    would have left two functions enforcing one invariant, and the day one of them drifted
    the difference would be invisible from the call site. `coverage()` stays as the thin
    `(verdict, line)` view over `coverage_report()`, so a caller that only wants the line
    still has one.
    """
    try:
        return coverage_report(endpoint, registry_dir, timeout)
    except Exception as exc:  # noqa: BLE001 — any escape here is ABSENT-shaped to a caller
        return UNKNOWN, "UNKNOWN — the stamp-coverage measurement could not be taken: %s: %s" % (
            type(exc).__name__,
            exc,
        ), None


def unstamped(endpoint=None, registry_dir=None, timeout=_HTTP_TIMEOUT):
    """`(verdict, line)` — sessions that SHOULD stamp and the endpoint holds NO row for.

    ⚠️ **The population is `registry_live ∩ spawn ledger`, not `registry_live`.** Until
    2026-10-09 this compared row presence against **every** registry-live session, and
    that guard can never pass on a real fleet: measured live, `--list --json` exited 2
    with `unstamped=11 registry_live=27`, and **9 of the 11 were managers, bots and the
    operator's own sessions** — sessions that never load this plugin and so cannot stamp
    by construction. A precondition that refuses forever is not a precondition; it is an
    outage, and `approved-not-started.py` rendered `unknown` behind it.
    **Operator ruling 2026-10-09: narrow the guard to the spawn ledger's workers — the
    set that should stamp.** The ledger is what makes a session one the supervisor
    opened, which is exactly the set the 30 s stamp timer runs inside.

    ⚠️ **Residual, carried rather than hidden.** Narrowing re-opens the hazard this guard
    was added for, for any live session that is **not** a ledger worker: a manager with
    no endpoint row no longer withholds the list, so `commands/open.md` Step 2C could
    match nothing and spawn a duplicate onto a live topic manager. That is the trade the
    ruling accepts, and it is recorded where Step 2C is read, not only here.

    ⚠️ **This is NOT `coverage()`, and the difference is the whole point of it existing.**
    `coverage()`'s `missing` is `registry_live - endpoint_live`, which folds two unlike
    facts into one number: a session the endpoint has never heard of — a genuine ROLLOUT
    GAP, where a list would omit a session that is really live — and a session it holds a
    row for that reads `live: false`, which is a dead or hung session the endpoint can see
    and is answering about. Only the first is a reason to withhold a list. `--coverage`
    keeps that broader definition deliberately: it is a fleet stamping metric, and its
    denominator is the whole registry on purpose.

    ⚠️ **Measured, not reasoned:** applying `coverage()` to the non-empty `--list` path refused
    an ordinary steady state — a registered session whose heartbeat had lapsed, planted by
    `test_list_shows_only_live_sessions`, which expects the live one to be listed. The
    regression surfaced as that suite's own failure, which is why this measures row PRESENCE
    rather than liveness.

    Exit codes: 0 complete, 1 a ledger worker is registry-live with no row, 2 the
    measurement could not be taken — an unreadable heartbeat endpoint, session-ledger
    endpoint or registry, never a fabricated `0`, because "could not measure" and
    "measured complete" are different facts. The line carries `ledger_workers`, the narrowed denominator, so a reader can
    see what the guard now covers rather than having to infer it.
    """
    rows = read_endpoint(endpoint, timeout)
    if rows is None:
        return UNKNOWN, "UNKNOWN — cannot read the session-heartbeat endpoint at %s" % endpoint_base(endpoint)
    identity = _identity().read_registry(registry_dir)
    if identity is None:
        return UNKNOWN, "UNKNOWN — cannot read the identity registry (%s)" % (registry_dir or "default path")
    # ⚠️ An unreadable ledger is UNKNOWN, never a pass. `{}` (nobody recorded) and None
    # (could not read) are different answers, and folding the second into the first would
    # let a failed read satisfy the guard — the resume-authorising direction.
    ledger = _spawn_ledger().read_ledger(endpoint)
    if ledger is None:
        return UNKNOWN, "UNKNOWN — cannot read the session-ledger endpoint at %s" % _spawn_ledger().endpoint_base(endpoint)
    stamped = {
        r["session_id"]
        for r in rows
        if isinstance(r, dict) and isinstance(r.get("session_id"), str) and r["session_id"]
    }
    registry_live = {sid for sid, rec in identity.items() if rec.get("alive") is not False}
    expected = registry_live & set(ledger)
    unstamped_ids = expected - stamped
    return (ABSENT if unstamped_ids else LIVE), "unstamped=%d ledger_workers=%d registry_live=%d" % (
        len(unstamped_ids),
        len(expected),
        len(registry_live),
    )


def safe_unstamped(endpoint=None, registry_dir=None, timeout=_HTTP_TIMEOUT):
    """`unstamped()` guarded — see `safe_coverage_report` for why no exception may escape `main()`."""
    try:
        return unstamped(endpoint, registry_dir, timeout)
    except Exception as exc:  # noqa: BLE001 — any escape here is ABSENT-shaped to a caller
        return UNKNOWN, "UNKNOWN — the stamp-coverage measurement could not be taken: %s: %s" % (
            type(exc).__name__,
            exc,
        )


def _list_payload(identity, live_rows):
    """`(payload, registry_live, degraded)` — every registry-live session, plus endpoint-only rows.

    ⚠️ **A session the endpoint holds no `live: true` row for is DEGRADED, not omitted.** This
    output is what `commands/open.md` Step 2C matches a roster row against, and an omitted
    session reads there as "no such session" — the duplicate-spawn failure the coverage guard
    was added for. Carrying the finding ON the row keeps both properties at once: every
    registry-live session is listed, and the caller can see exactly which rows it cannot trust.

    ⚠️ **Endpoint-only rows are listed too.** A cluster or a2a worker has a heartbeat row and no
    registry entry — the registry is pid-keyed and local-only — so building the list from the
    registry alone would drop exactly the population the endpoint exists to cover.
    """
    live_by_id = {}
    for row in live_rows:
        sid = row.get("session_id")
        if isinstance(sid, str) and sid:
            live_by_id[sid] = row

    payload = []
    registry_live = 0
    for sid in sorted(identity):
        ident = identity[sid]
        if ident.get("alive") is False:
            continue
        registry_live += 1
        row = live_by_id.pop(sid, None) or {}
        payload.append(
            {
                "sessionId": sid,
                "pid": ident.get("pid"),
                "status": ident.get("status", ""),
                "name": ident.get("name", ""),
                "formerNames": ident.get("formerNames") or [],
                "cwd": ident.get("cwd", ""),
                "nameSource": ident.get("nameSource", ""),
                "alive": True,
                "source": row.get("source") or "none",
                "state": row.get("state") or "unstamped",
                "age_seconds": row.get("age_seconds"),
                "degraded": not row,
            }
        )
    for sid in sorted(live_by_id):
        row = live_by_id[sid]
        payload.append(
            {
                "sessionId": sid,
                "pid": None,
                "status": "",
                "name": "",
                "formerNames": [],
                "cwd": "",
                "nameSource": "",
                "alive": True,
                "source": row.get("source") or "heartbeat",
                "state": row.get("state") or "live",
                "age_seconds": row.get("age_seconds"),
                "degraded": False,
            }
        )
    degraded = sum(1 for rec in payload if rec["degraded"])
    return payload, registry_live, degraded


def main(argv=None):
    parser = argparse.ArgumentParser(description="Is this session id live? (session-heartbeat endpoint)")
    parser.add_argument("--check", metavar="SESSION_ID", help="full id or an 8-char prefix")
    parser.add_argument("--list", action="store_true", help="print every live session")
    parser.add_argument(
        "--endpoint",
        default=None,
        help="override the attention store base URL (default $ATTENTION_STORE_URL, else "
        "http://localhost:18080) — a test points this at a fixture server",
    )
    parser.add_argument(
        "--dir",
        default=None,
        help="override the identity registry path — the source of the `--list` name, "
        "formerNames and cwd fields",
    )
    parser.add_argument(
        "--heartbeat-dir",
        default=None,
        help="accepted for backward compatibility and NOT honoured. The session-heartbeat "
        "endpoint computes freshness itself, and when that endpoint is unreadable the "
        "fallback reads the headless store at ITS default location — never the directory "
        "passed here. A caller relying on this flag is reading a store it did not choose.",
    )
    parser.add_argument(
        "--ttl",
        type=int,
        default=None,
        help="accepted for backward compatibility; the endpoint computes freshness itself",
    )
    parser.add_argument(
        "--json",
        action="store_true",
        help="with --list, emit the records as JSON — the shape `/supervisor:open` reads to "
        "resolve a topic's manager, so it stops opening the registry itself",
    )
    parser.add_argument(
        "--coverage",
        action="store_true",
        help="print the countable stamp-coverage state — how many live sessions the endpoint "
        "reports, how many the identity registry holds, and the difference — and exit non-zero "
        "while a registry-live session has no live endpoint row (the state in which ABSENT is "
        "unsafe)",
    )
    args = parser.parse_args(argv)

    # ⚠️ Two flags are accepted and IGNORED, and saying so out loud is not optional. Both existed
    # because the old design read two LOCAL sources with a caller-chosen window; the endpoint
    # replaces both and computes freshness itself, so a caller's `--ttl` can no longer be
    # honoured here. Removing the flags would break the callers that still pass them
    # (`approved-not-started.py` passes `--heartbeat-dir`), and accepting them in silence would
    # let a caller believe a window is in force when it is not — a flag that resolves to nothing
    # is the failure shape this repo treats as worse than a refusal. So: accept, warn, continue.
    if args.heartbeat_dir is not None or args.ttl is not None:
        print(
            "WARNING — --heartbeat-dir and --ttl are NOT honoured: the session-heartbeat "
            "endpoint computes freshness itself, and the unreadable-endpoint fallback reads "
            "the headless store at its own default location, not the one passed here",
            file=sys.stderr,
        )

    if args.coverage:
        # ⚠️ A countable line on stdout and nothing else, so `$(... --coverage)` reads a value;
        # the unmeasurable case keeps its message on stderr, where `$(...)` cannot capture it.
        # Exit 1 while the fleet is not fully stamped — see the module docstring on why a partial
        # rollout makes ABSENT unsafe.
        #
        # `--json` emits the same counts plus one classified entry per miss, so a consumer can
        # tell a registration gap (`not-registered`) from a lapsed stamp (`expired`) without
        # parsing the line. The verdict is unchanged: a residual miss still exits 1.
        verdict, line, misses = safe_coverage_report(args.endpoint, args.dir)
        if verdict == UNKNOWN:
            print(line, file=sys.stderr)
        elif args.json:
            json.dump(
                {
                    "verdict": "complete" if verdict == LIVE else "incomplete",
                    "line": line,
                    "misses": misses or [],
                },
                sys.stdout,
                indent=2,
            )
            sys.stdout.write("\n")
        else:
            print(line)
        return verdict

    # ⚠️ **`is not None`, never truthiness — and that one word is half this fix.** A truthy test
    # sent `--check ""` past this branch and into the `--list` fall-through below, so an empty
    # argument silently changed the command's MODE and a caller reading the roster as a verdict
    # saw a non-empty result. An empty argument is still not a verdict: it is UNKNOWN, which is
    # what `_check` already returns for it, so the guard admits it and the verdict path answers.
    if args.check is not None:
        # ⚠️ **A value that could not have named a session must not reach a verdict at all.**
        # The caller-side bug this stops is a shell loop that expanded a multi-id string
        # unquoted; under zsh that is not word-split, so the whole blob arrived as ONE argument
        # and the probe answered ABSENT — the one verdict that authorises a resume onto a
        # session that is already running. Refusing the shape here turns a confident negative
        # into the input error it always was. See `is_session_id` for the rule itself.
        if args.check and not is_session_id(args.check):
            print(
                "MALFORMED — %r is not a single session id: the argument is malformed "
                "(expected one id, or a prefix of one — 8+ lowercase alphanumerics, hyphens "
                "only at UUID separator positions)" % args.check,
                file=sys.stderr,
            )
            return MALFORMED
        verdict, message, row = check(args.check, args.endpoint, registry_dir=args.dir)
        if verdict == LIVE:
            # ⚠️ **`row` is None on the fallback path.** The identity registry and the headless
            # store answer without a heartbeat row, so the age/source suffix is omitted rather
            # than dereferenced — an unconditional `row.get` crashed the LIVE verdict the moment
            # the endpoint was unreachable, which is the one case the fallback exists for.
            if row is None:
                print("LIVE — %s" % message)
            else:
                print(
                    "LIVE — %s  heartbeat age %ss  source %s"
                    % (message, row.get("age_seconds"), row.get("source") or "heartbeat")
                )
        elif verdict == ABSENT:
            print("ABSENT — %s" % message, file=sys.stderr)
        elif verdict == AMBIGUOUS:
            print("AMBIGUOUS — %s" % message, file=sys.stderr)
        else:
            print("UNKNOWN — %s" % message, file=sys.stderr)
        return verdict

    # A list needs BOTH halves readable, and for the same reason it always did: a partial list
    # presented as complete reads as "this session is not live" for every session in the half
    # that failed. The halves changed with the source — the endpoint is the live set, the
    # identity registry is the names — and the names are load-bearing: a names-less list makes
    # `/supervisor:open`'s topic→manager join match nothing and spawn a SECOND manager onto a
    # live topic (observed 2026-09-18), which is the dangerous direction.
    rows = read_endpoint(args.endpoint)
    degraded_mode = rows is None

    if degraded_mode:
        # ⚠️ **The fallback, and it DEGRADES rather than refuses.** Until 2026-11-18 an
        # unreadable endpoint made this whole command exit 2, so a single local process
        # restarting blanked every caller: measured that day, `--list --json` exited 2 with
        # `ECONNREFUSED` for ~70 minutes and 15 of 25 flagged rows could not be opened, while
        # the identity registry sat readable on disk the whole time. A refusal is not a safe
        # answer here — it is the outage.
        #
        # ⚠️ **Every row is `degraded: true`, and that is load-bearing.** `_list_payload` with
        # an empty `live_rows` marks every registry row degraded, and the headless-only rows
        # below are marked explicitly. A registry-built list structurally OMITS cluster and a2a
        # sessions (no local pid, no entry), so `commands/open.md` Step 2C must stop on a
        # degraded row instead of falling through to its spawn branch — a no-match there would
        # spawn a duplicate onto a live cluster manager. That guard is the price of exiting 0.
        identity = _identity().read_registry(args.dir)
        if identity is None:
            print(
                "UNKNOWN — the session-heartbeat endpoint at %s is unreadable and the identity "
                "registry (%s) could not be read either, so no channel answers"
                % (endpoint_base(args.endpoint), args.dir or "default path"),
                file=sys.stderr,
            )
            return UNKNOWN
        print(
            "WARNING — the session-heartbeat endpoint at %s is unreadable; this list is built "
            "from the identity registry and the headless heartbeat store. Every row is "
            "degraded, and cluster/a2a sessions are absent from it."
            % endpoint_base(args.endpoint),
            file=sys.stderr,
        )
        payload, registry_live, _ = _list_payload(identity, [])
        known = {rec["sessionId"] for rec in payload}
        for sid in sorted(_headless_live_ids() or ()):
            if sid in known:
                continue
            payload.append(
                {
                    "sessionId": sid,
                    "pid": None,
                    "status": "",
                    "name": "",
                    "formerNames": [],
                    "cwd": "",
                    "nameSource": "",
                    "alive": True,
                    "source": "headless",
                    "state": "live",
                    "age_seconds": None,
                    "degraded": True,
                }
            )
        degraded = len(payload)
        # ⚠️ **An EMPTY degraded list must not read as an empty fleet.** `[]` with exit 0 is the
        # one shape that carries no `degraded` row for `commands/open.md` Step 2B/2C to key on,
        # so it would be read as "none is running now" and fall through to a spawn — the
        # duplicate-spawn hazard this whole guard exists to close, on a restarted machine where
        # the registry has not been written yet. "I could not measure" is UNKNOWN, never a
        # confident zero.
        if not payload:
            print(
                "UNKNOWN — the session-heartbeat endpoint at %s is unreadable and the on-disk "
                "channels hold no live session, so an empty list here is a measurement this "
                "probe could not take, not an empty fleet"
                % endpoint_base(args.endpoint),
                file=sys.stderr,
            )
            return UNKNOWN
    else:
        # Only a live row is listed — the store keeps a row for a session long after it dies, and
        # a `--list` that echoed them would count a dead fleet as a live one.
        live_rows = [
            row for row in rows
            if isinstance(row, dict) and row.get("session_id") and row.get("live") is True
        ]
        # ⚠️ **An empty list is a POSITIVE claim about the whole fleet, so it still pays the
        # coverage precondition — but the precondition DEGRADES, it no longer REFUSES.** "No
        # live rows" reads as "no session is live anywhere", which is the ABSENT shape: during a
        # partial rollout the endpoint holds no live row while the identity registry still lists
        # live sessions, and `commands/open.md` Step 2C reads THIS call to decide whether to
        # open a session — so a confident empty fleet there spawns a second session onto a live
        # topic (the 2026-09-18 failure the names rule below guards against).
        #
        # ⚠️ **Until 2026-10-18 both `--list` paths refused the WHOLE list on `ABSENT`, and that
        # is the defect this change removes.** Measured live: `--list --json` exited 2 with
        # `unstamped=12 ledger_workers=23 registry_live=43`, so a fleet carrying twelve
        # stale-plugin sessions could not be listed AT ALL — and `plugin-version-census`,
        # whose entire job is naming those stale sessions, was blocked by the same exit 2 and
        # could not name them. The twelve are interactive sessions running a supervisor older
        # than v0.171.1; they recur at EVERY plugin release, so a guard that fails the whole
        # list on them is not a precondition but an outage. The finding now rides ON the row
        # (`degraded: true`), so a caller sees which rows it cannot trust instead of losing
        # every row it could.
        #
        # ⚠️ **UNKNOWN still refuses here.** "Could not measure" is neither "measured complete"
        # nor "degraded": a store that answered but could not be measured must never read as a
        # listed fleet. The unreadable-store case took the fallback above, where the registry
        # itself is the measurement.
        verdict, line = safe_unstamped(args.endpoint, args.dir)
        if verdict == UNKNOWN:
            print(
                "UNKNOWN — the stamp-coverage measurement could not be taken (%s), so this list "
                "cannot be presented as the whole live fleet" % line,
                file=sys.stderr,
            )
            return UNKNOWN

        identity = _identity().read_registry(args.dir)
        if identity is None:
            print("UNKNOWN — cannot read the identity registry (%s)" % (args.dir or "default path"), file=sys.stderr)
            return UNKNOWN

        payload, registry_live, degraded = _list_payload(identity, live_rows)
    print(
        "rows=%d registry_live=%d degraded=%d" % (len(payload), registry_live, degraded),
        file=sys.stderr,
    )

    if not payload:
        if args.json:
            json.dump([], sys.stdout, indent=2)
            sys.stdout.write("\n")
            return LIVE
        print("no live sessions on the session-heartbeat endpoint")
        return LIVE

    if args.json:
        json.dump(payload, sys.stdout, indent=2)
        sys.stdout.write("\n")
        return LIVE

    for rec in sorted(payload, key=lambda r: r["sessionId"]):
        pid = rec["pid"]
        where = "pid %s" % pid if pid is not None else "age %ss" % rec["age_seconds"]
        mark = "  DEGRADED (no live heartbeat row)" if rec["degraded"] else ""
        print("%s  %s  %s  [%s]%s" % (
            rec["sessionId"], where, rec["name"] or "(no name)", rec["source"], mark))
    return LIVE


if __name__ == "__main__":
    sys.exit(main())
