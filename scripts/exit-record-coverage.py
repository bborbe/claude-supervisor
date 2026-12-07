#!/usr/bin/env python3
"""Which live manager panes run without the exit recorder — so their death would leave no record.

**Why this exists.** `session-exit-record.py` records how a pane ended, but only for a pane
whose spawn installed the writer (`commands/open.md`, `server/tab-spawn.mjs`,
`scripts/restart-worker.py`). A manager opened by hand runs with no writer, and until this
script nothing read the store, so the absence was invisible until the manager died and left
nothing to attribute — measured 2026-11-01, when the fleet manager died at midday with no
record.

**The test is a spawn line whose pid is still alive, not "the pane has a log".** Three traps:

1. A fresh manager spawn writes `kind=spawn … session=-`: its session id does not exist until
   the tab registers one (`server/tab-spawn.mjs`), so requiring the line to name the session
   would flag every correctly-spawned manager (245 of 443 live spawn lines read `session=-`,
   measured 2026-11-02).
2. The store is keyed on the pane, and wezterm reuses pane ids. A record left by an earlier,
   dead pane would make a hand-opened manager on the reused id look recorded. A spawn line
   whose `pid` is dead is therefore no evidence for the pane's current occupant.
3. **A live spawn line proves the writer started, not that it is still running.** The observer
   is a detached child and nothing re-arms it: measured 2026-11-16, pane 59's writer died at
   `2026-11-15T19:14:17Z` while its wrapper pid stayed alive another 14 h 32 m, and this check
   read that pane **covered** for the whole gap. A live spawn must therefore be corroborated by
   a **fresh heartbeat** — every line's `pid=` is the *wrapped* pid, never the observer's, so
   heartbeat recency is the only evidence the writer lives. A pane whose newest heartbeat (or,
   with no heartbeat at all, whose newest live spawn line) is older than
   `HEARTBEAT_STALE_SECONDS` is UNRECORDED: its death would leave no end line.

**Pane resolution is by title, and an unresolved pane is UNKNOWN, never clean.** The registry
carries no pane id. The pane title is Claude Code's session name behind a leading status glyph
and, for a long name, truncated — so the join is exact first, then a unique prefix above a
length floor, and anything else is counted as `unknown`. A check that cannot run must not read
as one that found nothing.

Only manager-role sessions are checked; the caller supplies them (`fleet-board.py` owns the
role rule). Workers are out of scope — the recorder is not rolled out to them.
"""

import argparse
import importlib.util
import json
import os
import re
import sys
import unicodedata
from datetime import datetime, timezone

_HERE = os.path.dirname(os.path.abspath(__file__))

#: A shorter shared prefix is a coincidence, not a match.
PREFIX_FLOOR = 20


#: ANSI escape sequences, control characters (C0/C1) and the invisible format
#: characters (zero-width, bidi overrides, BOM) removed before a name reaches the
#: operator's terminal. `fleet-board.py`'s `cell()` folds whitespace for its
#: TAB-separated `--mismatches` path; that is not enough here — a BEL or an SGR
#: sequence survives a whitespace fold and executes in the terminal it is printed to.
#: The format characters matter for a second reason: they render as nothing, so a name
#: made only of them stays truthy and would defeat `unknown_line`'s session-id fallback.
_CONTROL = re.compile(
    r"\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b."
    r"|[\x00-\x1f\x7f-\x9f\u200b-\u200f\u202a-\u202e\u2060-\u206f\ufeff]")


def printable(text):
    """`text` safe to print: no ANSI escape sequences, no control or format characters.

    Deliberately stricter than `fleet-board.py`'s `cell()`, which is
    `" ".join(str(text).split())` and strips none of these — it only folds whitespace,
    so a tab-only fixture would pass on the unmodified code and prove nothing.
    """
    return _CONTROL.sub("", text or "")


def normalize(text):
    """Casefolded name without leading glyphs (`✳`, `⚙`, spinner frames) or doubled spaces."""
    text = unicodedata.normalize("NFKC", text or "").strip()
    text = re.sub(r"^[^\w(]+", "", text)
    return re.sub(r"\s+", " ", text).strip().casefold()


def resolve_pane(name, panes):
    """The one pane id whose title names `name`, or `None`.

    `panes` is `{pane_id: title}`. Exact normalized equality wins; otherwise one side must
    be a prefix of the other (either may be the truncated one) for exactly one pane, with
    the shorter side at least `PREFIX_FLOOR` characters. Ambiguity resolves to `None`.
    """
    key = normalize(name)
    if not key:
        return None
    titles = {pid: normalize(t) for pid, t in panes.items()}
    exact = [pid for pid, t in titles.items() if t == key]
    if len(exact) == 1:
        return exact[0]
    if exact:
        return None
    hits = [
        pid for pid, t in titles.items()
        if t and min(len(t), len(key)) >= PREFIX_FLOOR and (t.startswith(key) or key.startswith(t))
    ]
    return hits[0] if len(hits) == 1 else None


def field(line, name):
    """One `name=value` field of a tab-separated record line, or `""`."""
    for part in line.split("\t"):
        if part.startswith(name + "="):
            return part[len(name) + 1:]
    return ""


def has_live_spawn(lines, alive):
    """Does any `kind=spawn … writer=trap` line name a pid `alive()` reports running?"""
    for line in lines:
        if field(line, "kind") != "spawn" or field(line, "writer") != "trap":
            continue
        pid = field(line, "pid")
        if pid.isdigit() and alive(int(pid)):
            return True
    return False


def resolve_pane_by_session(session_id, records, alive):
    """The pane whose record carries `session_id`, or `None`.

    ⚠️ **A title match is the only join `resolve_pane()` has, and it breaks whenever a tab is
    retitled or a session is renamed** — measured 2026-11-18: all eight live manager rows
    resolved to `None`, so every one landed in `unknown` carrying no `pane`, and the keeper
    built an EMPTY watch set. `unrecorded: 0` then read as "all healthy" while nothing was
    being checked at all. The store already holds this join — each record line carries
    `session=` — so fall back to it rather than reporting the pane unresolvable.

    Prefers a pane with a live spawn line (the current run of that pane). Pane ids are
    reused, so a session id can survive in an earlier pane's log: with more than one
    candidate the newest record wins, and an unbreakable tie resolves to `None` rather than
    a guess — the same discipline `resolve_pane()` uses.
    """
    if not session_id:
        return None
    hits = [pane for pane, lines in records.items()
            if any(field(line, "session") == session_id for line in lines)]
    if not hits:
        return None
    live = [pane for pane in hits if has_live_spawn(records[pane], alive)]
    pool = live or hits
    if len(pool) == 1:
        return pool[0]
    newest = {pane: last_seen(records[pane], alive) for pane in pool}
    if any(stamp is None for stamp in newest.values()):
        # A missing stamp is a TIE, not a loss: dropping it would let a stamped stale
        # pane beat the unstamped current one. The writer always stamps, so this is
        # theoretical — which is why it is stated rather than assumed away.
        return None
    top = max(newest.values())
    winners = [pane for pane, stamp in newest.items() if stamp == top]
    return winners[0] if len(winners) == 1 else None


HEARTBEAT_STALE_SECONDS = 45
"""How old a writer's last evidence may be before its pane counts as UNRECORDED.

`cmd_observe` appends a heartbeat every `--interval` (default 30 s) on both its kqueue and
its polling path, so 45 s is 1.5 intervals: a writer killed just after a beat is caught
45 s later, one killed just before is caught after 15 s, and both land inside the 60 s
bound the response has to meet. Raising it lets a dead writer hide longer; lowering it
flags a writer that is merely between beats.
"""


def _stamp(line):
    """A record line's UTC timestamp, or `None` when the line carries no parseable one."""
    try:
        return datetime.strptime(line.split("\t", 1)[0], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=timezone.utc)
    except ValueError:
        return None


def last_seen(lines, alive):
    """When the writer was last provably alive: newest heartbeat, else newest live spawn.

    `None` means no line proves the writer ever ran. Every line's `pid=` is the *wrapped*
    pid, so a heartbeat's presence is the only liveness signal the store carries — its
    timestamp is the reading, and the spawn line is the fallback for a writer that died
    before its first beat.

    Only heartbeats **at or after** the newest live spawn line count. A reused pane id
    (trap 2) leaves the previous occupant's heartbeats in the same file, and reading those
    would mark a pane that was just re-spawned stale in the moment before its new observer's
    first beat — the first beat lands immediately, so that window is small but real.
    """
    # Fast path: the stamp is fixed-width `%Y-%m-%dT%H:%M:%SZ`, so its string order IS its
    # time order — compare the raw strings and parse only the winner. Measured 2026-12-07:
    # `stale_panes()` calls this once per pane log (818 logs, ~1.8 M lines), and parsing
    # every line with `strptime` cost 24 s of a 94 s fleet-board run. A winner that does not
    # parse (a shape-valid but impossible date) drops to the exact slow path below.
    spawn_raw, beat_raws = None, []
    for line in lines:
        kind = field(line, "kind")
        if kind == "spawn":
            if field(line, "writer") != "trap":
                continue
            raw, pid = _raw_stamp(line), field(line, "pid")
            if raw and pid.isdigit() and alive(int(pid)) and (spawn_raw is None or raw > spawn_raw):
                spawn_raw = raw
        elif kind == "heartbeat":
            raw = _raw_stamp(line)
            if raw:
                beat_raws.append(raw)
    best = max((b for b in beat_raws if spawn_raw is None or b >= spawn_raw), default=None) or spawn_raw
    if best is None:
        return None
    parsed = _stamp(best)
    if parsed is not None:
        return parsed
    return _last_seen_slow(lines, alive)


_RAW_STAMP = re.compile(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z")


def _raw_stamp(line):
    """A record line's leading stamp string when it has the stamp's shape, else `None`."""
    head = line.split("\t", 1)[0]
    return head if _RAW_STAMP.fullmatch(head) else None


def _last_seen_slow(lines, alive):
    """`last_seen()` parsing every stamp — the reference the fast path must agree with."""
    spawns = []
    for line in lines:
        if field(line, "kind") != "spawn" or field(line, "writer") != "trap":
            continue
        pid, stamp = field(line, "pid"), _stamp(line)
        if stamp and pid.isdigit() and alive(int(pid)):
            spawns.append(stamp)
    spawn = max(spawns) if spawns else None
    beats = [t for t in (_stamp(ln) for ln in lines if field(ln, "kind") == "heartbeat")
             if t and (spawn is None or t >= spawn)]
    if beats:
        return max(beats)
    return spawn


def stale_panes(records, alive, now, threshold=HEARTBEAT_STALE_SECONDS):
    """`{pane: age_in_seconds}` for panes whose writer has gone silent past `threshold`.

    A pane with no record at all is absent here — it is already UNRECORDED for having no
    spawn line, and giving it a second reason would only blur the two cases.
    """
    out = {}
    for pane, lines in records.items():
        seen = last_seen(lines, alive)
        if seen is None:
            continue
        age = (now - seen).total_seconds()
        if age > threshold:
            out[str(pane)] = int(age)
    return out


def coverage(managers, panes, records, alive, stale=None):
    """`{"unrecorded": [...], "unknown": [...]}` for the given manager sessions.

    `managers` is `{session_id: name}`, `panes` `{pane_id: title}`, `records`
    `{pane_id: [record lines]}`. Each unrecorded entry carries `session_id`, `name`, `pane`
    and the rendered `line`. Pure — the caller reads the live stores.

    `stale` is `stale_panes()`'s `{pane: age_seconds}`: a pane with a live spawn line but a
    silent writer is unrecorded too, and its line says which of the two failures it is.

    ⚠️ **`recorded` is not decoration — it is the keeper's watch list.** A response that
    watches only the panes already reported broken can never see the FIRST death: the
    healthy pane it would have to notice is not in its set. Measured 2026-11-18 — the keeper's
    watch set was empty while eight manager panes carried live writers, so a kill inside any
    60 s window would have gone unnoticed until the next 600 s sweep. Every resolved, covered
    pane is therefore reported too, and the caller decides what to watch.
    """
    unrecorded, unknown, recorded = [], [], []
    stale = stale or {}
    for sid in sorted(managers):
        name = managers[sid]
        pane = resolve_pane(name, panes)
        if pane is None:
            # ⚠️ A manager whose tab was retitled is still a manager with a pane. Without
            # this fallback it lands in `unknown` with no `pane`, and every consumer that
            # keys on `pane` — the keeper's watch set above all — silently watches nothing.
            pane = resolve_pane_by_session(sid, records, alive)
        if pane is None:
            unknown.append({"session_id": sid, "name": name})
            continue
        age = stale.get(str(pane))
        if has_live_spawn(records.get(str(pane), []), alive) and age is None:
            recorded.append({"session_id": sid, "name": name, "pane": str(pane)})
            continue
        reason = ("runs with a silent exit recorder (last heartbeat %d s old)" % age
                  if age is not None else
                  "runs without the exit recorder (no live `kind=spawn` line)")
        unrecorded.append({
            "session_id": sid,
            "name": name,
            "pane": str(pane),
            "line": (
                f"⚠️ UNRECORDED: {printable(name)} — pane {pane}, session {sid[:8]} {reason}; "
                "its death would leave no record"
            ),
        })
    return {"unrecorded": unrecorded, "unknown": unknown, "recorded": recorded}


def unknown_line(result):
    """The `unknown` count as an action line, or `None` when every pane resolved."""
    n = len(result["unknown"])
    if not n:
        return None
    names = ", ".join(printable(u["name"]).strip() or u["session_id"][:8] for u in result["unknown"])
    return f"⚠️ UNRECORDED unknown: {n} manager pane(s) unresolvable from `wezterm cli list` — {names}"


_RECORD = None


def _record_module():
    """`session-exit-record.py`, imported once — its `state_dir()` and `alive()` are the store's own."""
    global _RECORD
    if _RECORD is None:
        spec = importlib.util.spec_from_file_location(
            "session_exit_record", os.path.join(_HERE, "session-exit-record.py"))
        _RECORD = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(_RECORD)
    return _RECORD


def read_records(directory=None, panes=None):
    """`{pane_id: [lines]}` from the store. Absent store reads as `{}`.

    `panes` narrows the read to those pane ids — the ones that actually resolved to a
    manager. `None` reads the whole store, which is what a caller with no resolved set
    still gets; the board always has one, and scanning every file per render is the
    cost this argument removes (443 spawn lines measured 2026-11-02).

    A torn write by the trap can leave invalid UTF-8, so bytes are replaced rather than
    raised on — one damaged record must not blind the check to every other pane.
    """
    directory = directory or _record_module().state_dir()
    out = {}
    try:
        names = os.listdir(directory)
    except FileNotFoundError:
        return out
    wanted = None if panes is None else {str(p) for p in panes}
    for name in names:
        if not (name.startswith("pane-") and name.endswith(".log")):
            continue
        pane = name[len("pane-"):-len(".log")]
        if wanted is not None and pane not in wanted:
            continue
        try:
            with open(os.path.join(directory, name), encoding="utf-8", errors="replace") as handle:
                out[pane] = [ln.rstrip("\n") for ln in handle if ln.strip()]
        except OSError:
            continue
    return out


def all_unknown(managers):
    """Every manager as `unknown` — the answer when the check itself cannot run."""
    return {"unrecorded": [], "unknown": [{"session_id": s, "name": n} for s, n in sorted(managers.items())]}


KEEPER_STALE_SECONDS = 300


def keeper_health(now=None, path=None):
    """`(state, age_seconds)` for the exit-observer keeper's own heartbeat.

    The keeper re-arms dead writers and cards them; if it dies, nothing does. Its liveness is a
    file rather than a probe, so this — the sweep a round already runs — is what reads it: one
    existing reader, no second instrument nobody consumes. `state` is `ok`, `stale`, or
    `absent`; an `absent` file is not `ok`, because a keeper that never ran looks exactly like
    one that stopped.
    """
    now = now if now is not None else datetime.now(timezone.utc).timestamp()
    path = path or os.path.join(_record_module().state_dir(), "keeper-heartbeat")
    try:
        with open(path, encoding="utf-8") as handle:
            beat_at = float(handle.read().strip() or 0)
    except (OSError, ValueError):
        return "absent", None
    age = int(now - beat_at)
    return ("ok" if age <= KEEPER_STALE_SECONDS else "stale"), age


def keeper_line(state, age):
    """The keeper's state as an action line, or `None` when it is healthy."""
    if state == "ok":
        return None
    if state == "absent":
        return ("⚠️ The exit-observer keeper has never written a heartbeat — nothing is re-arming "
                "a dead writer, so every pane above can stay unrecorded indefinitely.")
    return (f"⚠️ The exit-observer keeper's heartbeat is {age} s old — if it has died, nothing is "
            f"re-arming a dead writer and every pane above stays unrecorded.")


def live_coverage(managers, pane_map, now=None):
    """`coverage()` over the live store. `pane_map` is `wezterm_panes()`'s answer or `None`.

    `None` (an unreadable `wezterm cli list`) makes every manager `unknown` — it cannot
    prove a pane either way. `now` is injected so a test can pin the clock the staleness
    threshold is measured against.

    ⚠️ Known limit: `alive()` is `kill(pid, 0)`, so a dead spawn's pid recycled by an
    unrelated process reads as live and the pane as recorded — a false clean. It needs a
    pane id AND a pid reused together, which is rare; closing it would mean comparing the
    process start time with the spawn line's timestamp.
    """
    if pane_map is None:
        return all_unknown(managers)
    panes = {pid: (rec.get("title", "") if isinstance(rec, dict) else "") for pid, rec in pane_map.items()}
    # Resolve first, then read only the panes that resolved: `coverage()` looks up a
    # record by the pane it resolved, so a file for any other pane can never be
    # consulted. Resolving here costs one extra pass over the pane titles (tens of
    # panes against a handful of managers) and saves opening every file in the store.
    #
    # ⚠️ **The narrowing is conditional, and that condition is load-bearing.** When any
    # manager fails the title join, its `pane-<id>.log` is exactly the file that would
    # resolve it — `coverage()`'s session fallback reads the session id out of that log.
    # Narrowing to the resolved panes first would leave the fallback scanning a dict that
    # cannot contain the answer, so the row would land in `unknown` anyway and the whole
    # fallback would be a no-op on the only path production uses. Measured 2026-11-18:
    # every manager failed the title join, so this read was the difference between a
    # watch set of 0 and of 12. The full read happens only in that failure case; the
    # all-resolved case keeps the cheap narrowed read.
    resolved = {resolve_pane(name, panes) for name in managers.values()}
    records = read_records(
        panes=None if None in resolved else {p for p in resolved if p is not None})
    alive = _record_module().alive
    return coverage(managers, panes, records, alive,
                    stale=stale_panes(records, alive, now or datetime.now(timezone.utc)))


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--json", action="store_true")
    args = ap.parse_args(argv)
    board = importlib.util.spec_from_file_location("fleet_board", os.path.join(_HERE, "fleet-board.py"))
    fb = importlib.util.module_from_spec(board)
    board.loader.exec_module(fb)
    managers = fb.manager_sessions()
    if managers is None:
        print("exit-record-coverage: session registry unreadable", file=sys.stderr)
        return 1
    result = live_coverage(managers, fb.wnm.wezterm_panes())
    state, age = keeper_health()
    result["keeper"] = {"state": state, "age": age}
    if args.json:
        print(json.dumps(result, indent=2))
    else:
        for row in result["unrecorded"]:
            print(row["line"])
        line = unknown_line(result)
        if line:
            print(line)
        keeper = keeper_line(state, age)
        if keeper:
            print(keeper)
        print(f"checked {len(managers)} manager(s): {len(result['unrecorded'])} unrecorded, "
              f"{len(result['unknown'])} unknown, keeper {state}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
