#!/usr/bin/env python3
"""plugin-version-census — which supervisor plugin version each LIVE session is serving.

A plugin command body is read from disk when the session starts, so installing a newer
plugin does not reach a session that is already running. The per-session probe is
documented in `docs/fleet-surface.md` § *A plugin install does not reach a running
session — the probe and the lever*; what did not exist is the **fleet** reading: how
many live sessions are behind, which ones, and how to reach each.

  (default)   human report — `installed: <ver> · live: N · stale: S` (plus `· unknown: N`
              when any live session has no marker), then one line per stale session:
              `<sid8>  loaded <ver>  <name>` plus its jump target
  --json      the same rows as JSON, for a caller that renders its own table
  --reload    THE LEVER — for every stale session whose pane resolves, type
              `/reload-plugins` into it without activating, then re-read the markers and
              print the delta

⚠️ **The marker count is not the session count, and reading it as one is the trap this
script exists to avoid.** The harness writes `.../<version>/.in_use/<pid>` at session
start, and a reload writes a NEW entry **and never removes the old one**, so one pid sits
in several version directories at once (measured 2026-10-07: pid 25483 in 5, pid 56704 in
9). Counting markers over the whole cache reported **17 versions / 81 markers** against a
fleet of **44 live sessions across 8 versions** — a five-fold overstatement, in the
direction that looks like more evidence. The reading is therefore **the newest marker
carrying a live pid**, newest by mtime, which is the same `ls -dt … | head -1` rule the
probe uses; `-t` is load-bearing there and it is load-bearing here.

⚠️ **Liveness comes from `liveness-oracle.py`, never from the cache.** The cache keeps a
marker for every session that has ever run, so it cannot answer "is this one live"; the
registry deletes an entry when its session exits. A second registry reader is the exact
defect `liveness-oracle.py`'s own header documents, so this script shells out to it and
holds no reading of its own.

⚠️ **`unknown` is never `stale`, and it covers two different facts.** A session with no
marker: a headless worker is an in-process `query()` and a cluster worker runs in a pod on
another machine, so neither necessarily holds a local `.in_use` entry, and reporting them
stale would name a fix for a session the lever cannot even reach. And an **unreadable
installed version**: with no baseline to compare against, every session would read
`current` and the header would print `stale: 0` — a clean fleet derived from a probe that
could not read its own reference.

⚠️ **`--reload` types into panes without taking focus, and only reaches a TAB session.** It
is the one mutating mode; the census itself is read-only. A session with no resolvable pane
is skipped and named, never guessed at. ⚠️ **Success is the newest marker for that pid
moving** — never the pre-reload version directory's mtime, which a reload never touches.
"""
import argparse
import glob
import json
import os
import re
import subprocess
import sys
import socket
import time
import urllib.error
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
DEFAULT_SESSIONS = os.path.expanduser("~/.claude/sessions")
DEFAULT_CACHE = os.path.expanduser("~/.claude/plugins/cache")
DEFAULT_INSTALLED = os.path.expanduser("~/.claude/plugins/installed_plugins.json")
DEFAULT_MARKETPLACE = "claude-supervisor"
DEFAULT_PLUGIN = "supervisor"
LIVENESS = os.path.join(HERE, "liveness-oracle.py")

# Mirrors server/tab.mjs: readiness is the composer glyph, not a fixed sleep.
COMPOSER = "❯"  # ❯
RELOAD_READY_TIMEOUT = 15.0
RELOAD_SETTLE_TIMEOUT = 30.0

# SGR / charset escapes, so the glyph can be matched on the visible text of a line read with
# `get-text --escapes` — the placeholder hint is only distinguishable from typed text by its
# styling, and that styling is not in the plain read.
# Every escape shape a real `get-text --escapes` read carries, not just the SGR ones: CSI with
# private/intermediate bytes (`\x1b[?25h`, cursor visibility — ink emits it around the
# composer), OSC/DCS, charset selection (`\x1b(B`) and the remaining two-char escapes. A
# narrower pattern leaves those bytes in the visible text, where they read as non-faint
# characters and turn a genuinely empty composer into `not ready`.
_SGR = re.compile(
    r"\x1b\[[0-?]*[ -/]*[@-~]"                    # CSI, private + intermediate bytes included
    r"|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)"         # OSC … BEL / ST
    r"|\x1b[()][A-Za-z0-9]"                       # charset selection
    r"|\x1b[@-Z\\-_]"                             # other two-char escapes
)
_SGR_ATTRS = re.compile(r"\x1b\[([0-?]*)[ -/]*m")


def _plain(line):
    """The line's visible text, with escape sequences removed."""
    return _SGR.sub("", line)


def _sgr_attrs(escape):
    """The parameter list of an SGR (`…m`) escape, as ints. `[]` for anything else.

    ⚠️ **An omitted parameter is `0`, not a dropped one.** `\\x1b[m` is the reset form and
    `\\x1b[1;;2m` carries an empty middle parameter; filtering empties out leaves `[]` — no
    state change at all — so a bare reset would **fail to clear faint** and a composer that
    was dimmed and then reset would keep reading as empty. That is the same hazard as the
    positional-parse defect, reached by a different route.
    """
    match = _SGR_ATTRS.fullmatch(escape)
    if not match:
        return []
    body = match.group(1)
    if body == "":
        return [0]
    return [int(p) if p.isdigit() else 0 for p in body.split(";")]


def _visible_is_dim(segment):
    """True when every visible character in `segment` is drawn faint (SGR 2), and some is.

    ⚠️ **Parsed positionally, never by membership.** A bare `2` is a *parameter* in
    `38;2;r;g;b` (truecolor) and in `38;5;2` (256-colour index 2) as well as the faint
    attribute, so a `2 in params` test reads **every truecolor escape as faint** — and a
    composer holding the operator's colourised text would then read as empty, which is the
    one thing this gate exists to refuse. `38`/`48` introduce a colour whose sub-parameters
    are skipped; `2` sets faint and `22` cancels it.

    ⚠️ **Scoped to the visible text, not the whole segment.** `❯ \\x1b[0;2mghost\\x1b[0mdraft ok`
    carries a dim span *and* real typed text; an any-dim-span test calls that empty. Dim must
    hold for every visible character, so a reset followed by typed text fails it.
    """
    dim = False
    saw_visible = False
    pos = 0
    for match in _SGR.finditer(segment):
        for ch in segment[pos:match.start()]:
            if not ch.isspace():
                saw_visible = True
                if not dim:
                    return False
        params = _sgr_attrs(match.group(0))
        index = 0
        while index < len(params):
            param = params[index]
            if param in (38, 48):          # colour: skip its sub-parameters
                index += 1
                if index < len(params) and params[index] == 5:
                    index += 2             # 38;5;n
                elif index < len(params) and params[index] == 2:
                    index += 4             # 38;2;r;g;b
                continue
            if param == 0:              # reset: clears faint along with every other attribute
                dim = False
            elif param == 2:
                dim = True
            elif param == 22:
                dim = False
            index += 1
        pos = match.end()
    for ch in segment[pos:]:
        if not ch.isspace():
            saw_visible = True
            if not dim:
                return False
    return saw_visible


def installed_version(path=DEFAULT_INSTALLED, plugin=DEFAULT_PLUGIN, marketplace=DEFAULT_MARKETPLACE):
    """The version the next session to start will load, or None when unreadable.

    Read from `installPath`'s basename rather than the sibling `version` key: the path is
    what the cache actually holds, and the two disagreeing would make the census compare
    against a number no directory carries.
    """
    try:
        with open(path) as handle:
            data = json.load(handle)
    except (OSError, ValueError):
        return None
    entries = (data.get("plugins") or {}).get(f"{plugin}@{marketplace}") or []
    if not entries:
        return None
    # `entries[0]` is the only record this key carries in practice (one marketplace, one
    # install). A second would mean two install paths for one plugin@marketplace, which the
    # harness does not produce — and if it ever did, the newest `lastUpdated` would be the
    # one a session loads. Named rather than silently first-wins.
    install = entries[0].get("installPath") or ""
    return os.path.basename(install.rstrip("/")) or None


def newest_marker(cache_dir, marketplace, plugin, pid):
    """(version, mtime) for the newest `.in_use/<pid>` under the plugin's cache, else None.

    Newest **by mtime alone**. Sorting `(mtime, version)` tuples would break an mtime tie
    lexicographically on the version string, so under coarse filesystem mtime granularity
    two markers written in the same tick would resolve to `0.9.0` over `0.114.1` — a wrong
    answer that reads as a measurement. A tie on mtime is genuinely ambiguous, so the tie
    is broken by the largest mtime and nothing else.
    """
    pattern = os.path.join(cache_dir, marketplace, plugin, "*", ".in_use", str(pid))
    hits = []
    for path in glob.glob(pattern):
        try:
            hits.append((os.path.getmtime(path), path.split(os.sep)[-3]))
        except OSError:
            continue
    if not hits:
        return None
    mtime, version = max(hits, key=lambda hit: hit[0])
    return version, mtime


def live_sessions(liveness=LIVENESS):
    """The live-session records, from `liveness-oracle.py --list --json`.

    Returns (records, error). An unreadable probe is an error, never an empty list: the
    census would then report `live: 0 · stale: 0`, which reads as a healthy fleet.

    ⚠️ **A DEGRADED probe is not an unreadable one, and this is the caller the 2026-10-18
    per-row degrade unblocked.** `--list` used to exit 2 whenever any ledger worker lacked
    a heartbeat row, so this census — the one tool that names the stale sessions — was
    blocked by the very condition it exists to report, and printed `exited 2: UNKNOWN`
    instead of a census. It now exits 0 carrying those sessions with `degraded: true`, and
    they are exactly the stale-plugin population this reads for, so they belong in the
    records. The non-zero branch below still means "could not measure" and is unchanged.
    """
    if not os.path.exists(liveness):
        return None, f"liveness-oracle.py not found at {liveness}"
    try:
        proc = subprocess.run(
            [sys.executable, liveness, "--list", "--json"],
            capture_output=True, text=True, timeout=60,
        )
    except (OSError, subprocess.SubprocessError) as exc:
        return None, f"could not run liveness-oracle.py: {exc}"
    if proc.returncode != 0:
        return None, f"liveness-oracle.py exited {proc.returncode}: {proc.stderr.strip()}"
    try:
        return json.loads(proc.stdout), None
    except ValueError as exc:
        return None, f"liveness-oracle.py emitted unparseable JSON: {exc}"


def census(sessions, installed, cache_dir=DEFAULT_CACHE, marketplace=DEFAULT_MARKETPLACE,
           plugin=DEFAULT_PLUGIN):
    """One row per live session: what it serves, and whether that is the installed version.

    `state` is `current` / `stale` / `unknown`. `unknown` covers two different facts a
    caller must not fold into the others: a session with **no marker** (a headless or
    cluster worker), and an **unreadable installed version**. The second is the collapse
    `live_sessions()` refuses one level up — with no baseline to compare against, every
    session would read `current` and the header would print `stale: 0`, a clean fleet
    derived from a probe that could not read its own reference.
    """
    rows = []
    for session in sessions:
        pid = session.get("pid")
        marker = newest_marker(cache_dir, marketplace, plugin, pid) if pid else None
        loaded, mtime = marker if marker else (None, None)
        if loaded is None or installed is None:
            state = "unknown"
        elif loaded != installed:
            state = "stale"
        else:
            state = "current"
        rows.append({
            "session_id": session.get("sessionId") or "",
            "sid8": (session.get("sessionId") or "")[:8],
            "name": session.get("name") or "",
            "pid": pid,
            "loaded": loaded,
            "marker_mtime": mtime,
            "state": state,
        })
    rows.sort(key=lambda r: (r["state"] != "stale", r["loaded"] or "", r["name"]))
    return rows


WRAPPER_BASE_ENV = "SUPERVISOR_WRAPPER_URL"
WRAPPER_DEFAULT_BASE = "http://localhost:18090"


def _wrapper_base():
    return (os.environ.get(WRAPPER_BASE_ENV) or WRAPPER_DEFAULT_BASE).rstrip("/")


def _wrapper_request(method, path, body=None, timeout=20):
    """Call one claude-wrapper pane route and return (status, text).

    Transport errors (unreachable wrapper, timeout) raise; a non-2xx answer is returned as
    its status so the caller can report it as a read failure rather than a busy pane.
    """
    data = None
    headers = {}
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["content-type"] = "application/json"
    req = urllib.request.Request(_wrapper_base() + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, resp.read().decode("utf-8")
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read().decode("utf-8", "replace")


def wezterm_panes():
    """{pane_id(str): {"tty": tty_name}} or None when the query could not run.

    None, never {}: a failed pane list read cannot prove a pane is absent any more
    than it can prove one is live, so no caller may read it as "nothing to reach".
    """
    try:
        status, text = _wrapper_request("GET", "/api/1.0/panes", timeout=20)
    except Exception:
        return None
    if status != 200:
        return None
    try:
        return {str(p["pane_id"]): {"tty": p.get("tty_name") or ""} for p in json.loads(text)["panes"]}
    except (ValueError, KeyError, TypeError):
        return None


def _pid_ttys(pids):
    """{pid(int): tty(str)} for the pids `ps` knows about, or None when `ps` could not run.

    Three states, as every transport read in this repo must have: None for a query that
    failed, `{}` for a `ps` that answered with nothing, a map for content. Collapsing the
    first into the second would report "no session has a terminal" — a reading that looks
    like a fleet with nothing to reach.
    """
    if not pids:
        return {}
    try:
        proc = subprocess.run(["ps", "-o", "pid=,tty=", "-p", ",".join(str(p) for p in pids)],
                              capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.SubprocessError):
        return None
    out = {}
    for line in proc.stdout.splitlines():
        parts = line.split()
        if len(parts) == 2 and parts[0].isdigit():
            out[int(parts[0])] = parts[1]
    return out


def panes_for_pids(pids, panes=None):
    """{pid(int): pane_id(str)} — the join is the tty, which both `ps` and wezterm carry.

    Three states, and the join is where both halves' contracts are easiest to lose: `None`
    when either read failed, `{}` when both answered and nothing joined, a map otherwise.
    Collapsing a failed read into `{}` here would put "this fleet has no panes" on screen
    for a `wezterm` that is simply unreachable — and the caller prints exactly that string
    per stale row, so the collapse would be reported as a measurement.
    """
    panes = wezterm_panes() if panes is None else panes
    if panes is None:
        return None
    by_tty = {}
    for pane_id, info in panes.items():
        tty = (info.get("tty") or "").replace("/dev/", "")
        if tty:
            by_tty.setdefault(tty, pane_id)
    ttys = _pid_ttys(pids)
    if ttys is None:
        return None
    return {pid: by_tty[tty] for pid, tty in ttys.items() if tty in by_tty}


def composer_line(text):
    """The LAST line whose visible text starts with the prompt glyph, or None.

    Mirrors `server/tab.mjs:composerLine()` for the position rule. Every echoed submitted
    prompt above it carries the same glyph, so **position** — not the glyph alone — is what
    identifies the composer; a `COMPOSER in text` substring test matches any echoed prompt in
    scrollback and passes on the first poll whatever the pane is doing. Reads escape-laden
    text (see `pane_is_ready`), so the glyph is matched after stripping SGR sequences.
    """
    for line in reversed(str(text).split("\n")):
        if _plain(line).startswith(COMPOSER):
            return line
    return None


def pane_is_ready(text):
    """True when the composer is EMPTY — including when it holds only the TUI's placeholder.

    ⚠️ **A placeholder is not text.** Measured 2026-10-07 on an idle pane: the composer reads
    `❯\\xa0\\x1b[0;2mTry "how does … work?"` — the hint is drawn **dim** (SGR 2) and is not
    something anyone typed. `server/tab.mjs:isReady()` deliberately refuses it, because a
    submit sent while the TUI is still *painting* can be swallowed (measured 2026-09-20). That
    is the right rule for a **spawn**, where the paint is in flight; it is the wrong one for
    this lever, whose whole job is a **long-idle** session — where the placeholder is always
    present, and where the same send lands (measured 2026-10-07: `/reload-plugins` into a
    placeholder composer executed and moved the marker). Mirroring it unchanged refused every
    idle session the lever exists to reach.

    What the gate is actually for is kept: **text somebody typed** is not dim, so a composer
    holding the operator's unsent answer — the 2026-10-05 case, `❯ draft ok` parked 3h22m — is
    still refused rather than concatenated with a reload command.
    """
    line = composer_line(text)
    if line is None:
        return False
    plain = _plain(line)
    if plain[len(COMPOSER):].strip() == "":
        return True
    return _visible_is_dim(line[line.index(COMPOSER) + len(COMPOSER):])


def reload_pane(pane_id, pid, cache_dir, marketplace, plugin):
    """Type `/reload-plugins` into an idle pane and confirm the reload landed.

    Nothing is activated: `send-text --pane-id` reaches a pane in an inactive tab (measured
    2026-11-09 — 6/6 bytes with `focused_pane_id` unchanged; the earlier "activate first"
    reading was a canonical-mode artefact). Readiness is an empty composer, not a sleep.

    ⚠️ **Success is the newest marker for this pid changing — never the pre-reload version
    directory's mtime.** A reload writes a NEW `.in_use/<pid>` entry under the *installed*
    version and **never touches the old one**, so watching `row['loaded']`'s marker can
    never fire: a stale session that reloads correctly would report `unconfirmed` after the
    full settle timeout, once per pane, serially. The comparison is therefore the
    `newest_marker()` pair — version or mtime — which is the same rule the census reads.
    """
    before = newest_marker(cache_dir, marketplace, plugin, pid)
    if before is None:
        # No marker to compare against: the send could land, but nothing could confirm it.
        return {"pane": pane_id, "ok": False, "why": "no marker before the send — unverified"}

    deadline = time.time() + RELOAD_READY_TIMEOUT
    while time.time() < deadline:
        try:
            status, text = _wrapper_request(
                "GET", f"/api/1.0/panes/{pane_id}/text?escapes=1", timeout=20)
        except (TimeoutError, socket.timeout):
            # ⚠️ A slow read is retried inside the readiness deadline, never aborted on:
            # a busy machine — exactly when the pane is least likely to be idle — would
            # otherwise end the whole lever here.
            continue
        except urllib.error.URLError as exc:
            if isinstance(exc.reason, (TimeoutError, socket.timeout)):
                continue
            return {"pane": pane_id, "ok": False, "why": f"get-text failed: {exc}"}
        except Exception as exc:
            return {"pane": pane_id, "ok": False, "why": f"get-text failed: {exc}"}
        # ⚠️ A non-2xx answer is a READ failure, not a busy pane. Discarding the status would
        # make the text empty, `pane_is_ready("")` false, and the loop report `composer not
        # empty` for every stale row — the same collapse-into-empty `_pid_ttys` was fixed
        # for, re-entered under a new cause.
        if status != 200:
            if status == 500 and "signal: killed" in text:
                # The wrapper cut the read off at its own subprocess deadline — a slow
                # pane, not a failed one: retry inside the readiness deadline.
                continue
            return {"pane": pane_id, "ok": False,
                    "why": f"get-text exited {status}: {text.strip()}"}
        try:
            visible = json.loads(text).get("text", "")
        except ValueError:
            return {"pane": pane_id, "ok": False, "why": "get-text returned unparseable JSON"}
        if pane_is_ready(visible):
            break
        time.sleep(1)
    else:
        return {"pane": pane_id, "ok": False, "why": "composer not empty — pane not idle at a prompt"}

    try:
        status, text = _wrapper_request(
            "POST", f"/api/1.0/panes/{pane_id}/text", body={"text": "/reload-plugins\r"}, timeout=20)
    except Exception as exc:
        return {"pane": pane_id, "ok": False, "why": f"send-text failed: {exc}"}
    if status != 200:
        return {"pane": pane_id, "ok": False,
                "why": f"send-text exited {status}: {text.strip()}"}

    deadline = time.time() + RELOAD_SETTLE_TIMEOUT
    while time.time() < deadline:
        after = newest_marker(cache_dir, marketplace, plugin, pid)
        if after and (after[0] != before[0] or after[1] > before[1]):
            return {"pane": pane_id, "ok": True, "why": f"marker moved {before[0]} → {after[0]}"}
        time.sleep(1)
    return {"pane": pane_id, "ok": False, "why": "marker did not move — reload unconfirmed"}


def render(rows, installed):
    stale = [r for r in rows if r["state"] == "stale"]
    unknown = [r for r in rows if r["state"] == "unknown"]
    head = f"installed: {installed or 'unknown'} · live: {len(rows)} · stale: {len(stale)}"
    if unknown:
        head += f" · unknown: {len(unknown)}"
    lines = [head]
    for row in stale:
        jump = row.get("jump") or "—"
        lines.append(f"  {row['sid8']}  loaded {row['loaded']}  {row['name']}  {jump}")
    return "\n".join(lines)


def main(argv=None):
    parser = argparse.ArgumentParser(description="Which supervisor plugin version is each live session serving?")
    parser.add_argument("--json", action="store_true", help="emit the rows as JSON")
    parser.add_argument("--reload", action="store_true",
                        help="THE LEVER: type /reload-plugins into every stale session's pane, then re-read")
    parser.add_argument("--marketplace", default=DEFAULT_MARKETPLACE)
    parser.add_argument("--plugin", default=DEFAULT_PLUGIN)
    parser.add_argument("--cache-dir", default=DEFAULT_CACHE)
    parser.add_argument("--installed-json", default=DEFAULT_INSTALLED)
    parser.add_argument("--sessions-json", default=None,
                        help="read the live-session records from this file instead of liveness-oracle.py")
    parser.add_argument("--no-panes", action="store_true", help="skip pane resolution (no jump targets)")
    args = parser.parse_args(argv)

    # A lever that cannot reach a pane is not a degraded lever, it is a no-op that would
    # report `no resolvable pane` for the whole fleet and read as "nothing was stale enough".
    if args.reload and args.no_panes:
        print("--reload needs pane resolution; --no-panes disables it", file=sys.stderr)
        return 2

    installed = installed_version(args.installed_json, args.plugin, args.marketplace)
    if args.sessions_json:
        try:
            with open(args.sessions_json) as handle:
                sessions = json.load(handle)
        except (OSError, ValueError) as exc:
            print(f"could not read {args.sessions_json}: {exc}", file=sys.stderr)
            return 2
        if not isinstance(sessions, list) or not all(isinstance(s, dict) for s in sessions):
            print(f"{args.sessions_json} must hold a list of session records", file=sys.stderr)
            return 2
    else:
        sessions, error = live_sessions()
        if error:
            print(error, file=sys.stderr)
            return 2

    rows = census(sessions, installed, args.cache_dir, args.marketplace, args.plugin)

    stale = [r for r in rows if r["state"] == "stale"]
    panes = None
    if stale and not args.no_panes:
        panes = panes_for_pids([r["pid"] for r in stale if r["pid"]])
        if panes is None:
            # The pane read failed. Say so once, and do not let the per-row fallback below
            # print `no resolvable pane` — that string would be a measurement this run did
            # not take.
            print("pane read failed (wezterm or ps unreachable) — no jump targets resolved",
                  file=sys.stderr)
            panes = {}
        for row in stale:
            row["pane"] = panes.get(row["pid"])
            row["jump"] = f"/supervisor:jump {row['pane']}" if row["pane"] else None

    lever = None
    if args.reload:
        results = {}
        reached = 0
        for row in stale:
            pane = row.get("pane")
            if not pane:
                results[row["session_id"]] = {"ok": False, "why": "no resolvable pane"}
                continue
            results[row["session_id"]] = reload_pane(pane, row["pid"], args.cache_dir,
                                                     args.marketplace, args.plugin)
            reached += 1 if results[row["session_id"]]["ok"] else 0
        if not args.json:
            for row in stale:
                result = results[row["session_id"]]
                verdict = "reloaded" if result.get("ok") else "not reloaded"
                print(f"  {row['sid8']}  pane {row.get('pane') or '—'}  {verdict}  ({result.get('why')})")
        # Re-read after the lever so the delta is measured, not inferred. `census` rebuilds
        # every row, so both the results and the jump targets have to be carried back on —
        # attaching them to the pre-lever rows would drop them from `--json` entirely, and
        # the fresh rows would render an em-dash where the jump target belongs.
        rows = census(sessions, installed, args.cache_dir, args.marketplace, args.plugin)
        for row in rows:
            if row["state"] == "stale" and panes is not None:
                row["pane"] = panes.get(row["pid"])
                row["jump"] = f"/supervisor:jump {row['pane']}" if row["pane"] else None
        lever = {"reached": reached, "results": results}

    if args.json:
        payload = {"installed": installed, "rows": rows}
        if lever is not None:
            payload["lever"] = lever
        print(json.dumps(payload, indent=2))
        return 0
    print(render(rows, installed))
    if lever is not None:
        print(f"lever: reached {lever['reached']} pane(s)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
