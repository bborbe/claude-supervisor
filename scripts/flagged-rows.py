#!/usr/bin/env python3
"""`flagged-rows.py` — one JSON row per ELIGIBLE flagged page, across every vault.

Eligibility is the consumer's own gate, never "every page carrying a flag":
`flag` (per kind, below) AND `status: in_progress` AND (`defer_date` absent or due).
Measured 2026-11-01 in `private-personal`: **776 flagged pages, 45 eligible** — a
resolver that emitted the finished ones would spawn work on closed rows.

⚠️ **The flag VALUE differs by kind, and the difference is live.**
A **task** binds to `commands/open.md` § Step 0.5's strict `t.get('flag') is True`,
which is what the consumer acts on. A **goal** or **topic** binds to
`scripts/topic-spawn.py`'s `FLAG_TRUTHY` (`true` / `yes` / `on`, quoted or not) —
**eight of `private-personal`'s nine flagged goals spell it `flag: "true"`**, and a
strict reader drops every one.

⚠️ **The flag's PROVENANCE does not differ by kind.** Since the operator's 2026-11-10
ruling (attention card `f8cd8b41…`) an agent-set flag opens nothing at any tier; the one
decision lives in `scripts/flag_provenance.py` and every open path calls it. Before that
ruling a task refused an agent-set flag while a goal or topic accepted any provenance.

⚠️ **Vault discovery reads the vault-cli config, never a sibling guess.** Four vaults
(`assistant-data`, `private-boss`, `private-family`, `private-starcitizen`) keep their
goals in `23 Goals/`; the others use `24 Goals/`. A hardcoded sibling emits zero goal
rows for four vaults — the silent tasks-only fallback this script exists to remove.
A fallback probe is REPORTED in `fallbacks`, never taken silently.

Every value is copied from its own authority rather than derived at spawn time; the
field → authority map lives in the task file
`One Resolver Emits Every Flagged Row's Spawn Facts as JSON`.

Usage:
  flagged-rows.py [--json] [--vault <name>] [--role-map <path>]
                  [--template-root <dir>] [--no-liveness] [--no-pane]
                  [--cache <file>] [--no-cache]

The page cache (`--cache`, default `~/.claude/state/flagged-rows-cache.json`) stores,
per page, its `(mtime_ns, size)` and the skip reason when that reason is a pure
function of the page's bytes (`not flagged`, `status is …`). A page whose stat key is
unchanged is not read; every other page — eligible, deferred, unreadable, or changed —
is. Only pages visited this run are written back, so a deleted or renamed page leaves
no key. `--json` reports the run's `cache` counters (`hits`, `parsed`, `entries`,
`pruned`).

`--no-liveness` skips the heartbeat probe, the pane lookup and every owner probe,
reporting `liveness: none` and `owner_live: null`. Rows then fall through to
`create` / `direct` because nothing can be proven live — useful offline, and it is
what the fixture tests use so they never touch the live fleet. It is NOT a
substitute for a live run: `open-manager` can never fire under it, since that
branch needs a subject proven to have no live manager. It also disables the
`parked` read, because the declared-wait log is live fleet state — see
`ctx["no_wait"]`. `--no-wait` disables that read on its own, with liveness left on.

Exit codes: 0 ok, 2 usage or config error.
"""

import argparse
import concurrent.futures
import importlib.util
import json
import os
import re
import subprocess
import sys
import threading
import urllib.error
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
ROLE_MAP = os.path.expanduser("~/.cache/wezterm-role-map.json")
TEMPLATE_ROOT = os.path.expanduser("~/Documents/workspaces/nuke/task/recurring-schedules/prod")

#: The one flag predicate — see `claude-wrapper flag-provenance`. Loaded by path because
#: this module is loaded by path too (the test suite does it), so
#: `scripts/` is not guaranteed on `sys.path`.
_LEAF_SPEC = importlib.util.spec_from_file_location(
    "leaf_port", os.path.join(HERE, "leaf-port.py"))
leaf_port = importlib.util.module_from_spec(_LEAF_SPEC)
_LEAF_SPEC.loader.exec_module(leaf_port)

# `FLAG_TRUTHY` and `OPENING_ACTORS` were re-exported here from `flag_provenance.py`. They
# are gone with it: nothing in `scripts/` read them off this module, and the Go rule
# (`leaf_port.flag_truthy()` / `.opening_actors()`) is the one place they now live.

#: The `⏰ Ends:` reader's one home is the Go subcommand that replaced
#: `declared-wait.py` on 2026-12-12 (arguments, stdout and exit codes unchanged).
#: ⚠️ An ABSOLUTE default, never a bare name: a launchd-run tick has
#: PATH=/usr/bin:/bin:/usr/sbin:/sbin and no CLAUDE_WRAPPER_BIN.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)


def declared_wait_set():
    """The live `⏰ Ends:` ids, read ONCE per run through the shipped reader.

    One call for the whole run, never one per row: `--json` is the reader's set form,
    and `manager-predispatch` memoises the same call. A failed read is an EMPTY set
    — the reader's own failed-read rule: an unanswerable probe must not suppress work.
    """
    try:
        out = subprocess.run(
            [CLAUDE_WRAPPER, "declared-wait", "--json"],
            capture_output=True, text=True, check=True, timeout=60,
        ).stdout
        ids = json.loads(out or "[]")
        return {value for value in ids if isinstance(value, str)}
    except Exception:
        return set()

#: The tokens `refused` may carry. Two producers: `refusals()` adds
#: `agent-set-flag` from the per-kind provenance rule, `resolve_branch()` adds
#: `manager-row` from the branch partition.
REFUSAL_REASONS = ("agent-set-flag", "manager-row")

#: Every unquoted scalar a YAML 1.1 loader resolves to boolean True — the set
#: `commands/open.md` § Step 0.5's `t.get('flag') is True` actually sees. Matching only
#: lowercase `true` omits an eligible task whose page says `flag: True`.
YAML_TRUE = ("true", "True", "TRUE", "yes", "Yes", "YES",
             "on", "On", "ON")

#: `commands/open.md` § 3.0's role → window table. The role map's fourth key `Hold`
#: is not a role target and its `chip` is null, so the map is never the enum source.
#: role → role-map key. An `agent` row has NO entry: it never opens a tab (matrix
#: Rule 2), so there is no window to resolve and no `Agents` key exists in the map
#: (removed from ~/.config/wezterm 2026-11-12).
ROLE_MAP_KEY = {"manager": "Managers", "human": "Direct"}
#: Role defaults; a manager's chip is kind-dependent (see `chip_for`: topic pink,
#: goal/fleet orange), so `manager` here is the non-topic default only.
ROLE_CHIP = {"agent": "pink", "manager": "orange", "human": "cyan"}
MISSING_MAP_CHIP = "pink"

#: `kind` is the sort key: topics first, so the consumer opens managers before tasks.
KIND_ORDER = {"topic": 0, "goal": 1, "task": 2}
KIND_DIRS = (
    ("task", "tasks_dir", ("25 Tasks", "24 Tasks", "tasks")),
    ("goal", "goals_dir", ("24 Goals", "23 Goals", "Goals")),
    ("topic", "topics_dir", ("23 Topics", "Topics")),
)

#: The verdicts `liveness_of` can emit; `none` is the no-session-id case, added by
#: callers. AMBIGUOUS and MALFORMED retired 2026-11-19 with the subprocess they
#: decoded — the endpoint's answer is binary, so there is no third state to report.
LIVENESS_VERDICTS = ("LIVE", "ABSENT", "UNKNOWN")

FLEET = {"kind": "fleet", "name": "Fleet Manager"}

#: `server/spawn-mode.mjs`'s `SPAWN_MODES` — the only two values a spawn accepts.
#: A page carrying anything else (`non_interactive` is live on eight pages today) is
#: normalised to the fleet default and REPORTED, never copied through.
SPAWN_MODES = ("interactive", "headless")
DEFAULT_MODE = "interactive"
FLEET_CONFIG = os.path.expanduser("~/.config/claude-supervisor/config.json")

#: The three roles. Only manager and human have a window; an on-disk value outside
#: this set is normalised to `agent` and reported.
ROLES = ("agent", "manager", "human")

#: `launcher_source` — the union of the worker arm (`docs/fleet-surface.md` § Spawn a
#: worker item 8) and the manager arm (§ Which launcher a manager opens on), which is
#: exactly what `manager-launcher.py` prints. Bound here so the schema and the code
#: cannot drift apart.
LAUNCHER_SOURCES = ("task", "worker-default", "vault", "override",
                    "subject", "manager-default", "claude-sibling")


FRONTMATTER = re.compile(r"\A---\n(.*?)\n---\n", re.DOTALL)


def _frontmatter(text):
    """The leading frontmatter block, or "" when the page has none.

    These two scalar readers lived in `open-queue.py` until it moved to Go
    (`pkg/openqueue`). This module is still Python, so it carries its own copy
    rather than loading a deleted sibling.
    """
    match = FRONTMATTER.match(text)
    return match.group(1) if match else ""


def _field(block, key):
    r"""First value of a scalar frontmatter key, or None.

    `[ \t]*`, never `\s*`: an empty `key:` must not swallow the newline and
    read the next line as its value.
    """
    match = re.search(rf"^{re.escape(key)}:[ \t]*(.*)$", block, re.MULTILINE)
    if not match:
        return None
    return match.group(1).strip().strip('"').strip("'")


# ---------------------------------------------------------------- eligibility


#: The one predicate, re-exported — `eligible()` below and the test suite import this
#: name. ⚠️ A plain alias, never a `def`: a wrapper here would be a second decision site
#: that agrees with `claude-wrapper flag-provenance` until the day it does not, and the
#: one-definition probe could not tell the difference.
flag_admits = leaf_port.flag_admits


def eligible(block, kind, today):
    """The consumer's gate — a reason string when ineligible, None when eligible.

    ⚠️ **A SET flag is never "not flagged" here.** Whether a set flag ADMITS is
    `refusals()`'s token to emit, not this gate's reason to swallow: asking
    `flag_admits()` and returning "not flagged" relabelled an agent-set flag as an
    unflagged row and made `refusals()`'s `agent-set-flag` branch unreachable — the
    exact mislabel `flag_provenance.flag_refusal()` exists to prevent, and the token
    the `REFUSED | … | flag_set_by=<who>` line and SC2's evidence are read from. So
    this gate asks only whether the flag is SET; the consumer skips the row on the
    token.
    """
    if block is None:
        return "unreadable page"
    if not leaf_port.flag_set(block, kind):
        return "not flagged"
    status = (_field(block, "status") or "").strip()
    if status != "in_progress":
        return "status is %s" % (status or "<none>")
    state, detail = leaf_port.defer_state(
        _field(block, "defer_date"), today
    )
    if state == "invalid":
        # Not a deferral this script can vouch for, so not "due now" either: the row is
        # withheld, and the reason reaches stderr rather than being swallowed.
        print("flagged-rows: %s — treating as deferred" % detail, file=sys.stderr)
    if state in ("deferred", "invalid"):
        return "deferred"
    return None


# ---------------------------------------------------------------- discovery


def vault_configs():
    """Every configured vault that declares a `tasks_dir`, name → config dict."""
    out = subprocess.run(["vault-cli", "config", "list", "--output", "json"],
                         capture_output=True, text=True, check=False)
    if out.returncode != 0:
        print("flagged-rows: `vault-cli config list` failed: %s"
              % (out.stderr.strip() or out.returncode), file=sys.stderr)
        raise SystemExit(2)
    try:
        payload = json.loads(out.stdout)
    except ValueError as exc:
        print("flagged-rows: `vault-cli config list` is not JSON: %s" % exc,
              file=sys.stderr)
        raise SystemExit(2)
    vaults = payload.get("vaults", payload) if isinstance(payload, dict) else payload
    items = (vaults.items() if isinstance(vaults, dict)
             else [(v.get("name"), v) for v in vaults])
    return {name: cfg for name, cfg in items if (cfg.get("tasks_dir") or "").strip()}


def kind_dir(vault_path, cfg, key, fallbacks):
    """(absolute dir, probe name or None) for one kind.

    The config key wins. Only when it is absent does the probe run, and the probe is
    REPORTED — a silently wrong directory is the defect this replaces.
    """
    declared = (cfg.get(key) or "").strip()
    if declared:
        return os.path.join(vault_path, declared), None
    for candidate in fallbacks:
        path = os.path.join(vault_path, candidate)
        if os.path.isdir(path):
            return path, candidate
    return None, None


def read_text(path):
    try:
        with open(path, encoding="utf-8") as handle:
            return handle.read()
    except OSError:
        return ""


def read_block(path):
    return _frontmatter(read_text(path)) or None


def page_type(block, kind):
    declared = (_field(block, "page_type") or "").strip()
    return declared if declared in KIND_ORDER else kind


def topic_index(topics_dir):
    """goal name → the topic whose `## Goals` lists it.

    ⚠️ The relation is declared on the TOPIC page, never the goal page. The goal's own
    `topics:` field is not a substitute: measured 2026-10-31, 64 of 82 declarations
    appear in that topic's `## Goals` and 18 do not, and only the `## Goals` index
    predicts a live topic manager.
    """
    index = {}
    if not topics_dir or not os.path.isdir(topics_dir):
        return index
    for filename in sorted(os.listdir(topics_dir)):
        if not filename.endswith(".md"):
            continue
        text = read_text(os.path.join(topics_dir, filename))
        match = re.search(r"^## Goals[ \t]*\n(.*?)(?=^#{1,2} |\Z)",
                          text, re.MULTILINE | re.DOTALL)
        if not match:
            continue
        for goal in re.findall(r"\[\[([^\]|#]+)", match.group(1)):
            index.setdefault(goal.strip(), filename[:-3])
    return index


# ---------------------------------------------------------------- authorities


def resolve_role(block, text, template_root):
    """(role, source). `template` wins whenever a template exists — including over a
    DISAGREEING on-disk `role:`, which is the Start Day case where a writer flipped it
    to `agent` while the template still said `human`.

    ⚠️ `text` is the WHOLE page, not the frontmatter block: the `# Source` footer it
    keys on lives in the body, so a search over `block` alone can never match.
    """
    template, _ = template_role(text, template_root)
    if template:
        return template, "template"
    on_disk = (_field(block, "role") or "").strip()
    if on_disk:
        return on_disk, "on-disk"
    return "agent", "body"


def template_slug(text):
    """The schedule YAML's filename from a page's `# Source` footer, or None.

    `<slug>` is the footer's filename — `start-day` for the instance titled
    `Start Day - 2026-10-31` — never the instance title, which carries the period.
    """
    match = re.search(
        r"`bborbe/nuke/task/recurring-schedules/prod/([A-Za-z0-9._-]+)\.yaml`", text)
    return match.group(1) if match else None


def template_role(text, template_root):
    """(role or None, missing) from the `# Source` schedule YAML's `frontmatter:`.

    Read from source control (`bborbe/nuke`), never the deployed CR, which lags.
    `missing` is True only when the page NAMES a template the resolver cannot
    read — no root configured, or no such file. ⚠️ A readable template that
    declares no `role:` is NOT missing: `topic-backup-saturday.yaml` and
    `shutdown-k3s.yaml` both omit the key deliberately, and reporting them would
    cry wolf on every template that has no opinion about role.
    """
    slug = template_slug(text)
    if not slug:
        return None, False
    if not template_root:
        return None, True
    text = read_text(os.path.join(template_root, slug + ".yaml"))
    if not text:
        return None, True
    # ⚠️ `frontmatter:` is INDENTED — it sits under `spec.template` in the real
    # schedule YAML (`start-day.yaml` line 58 is `    frontmatter:`), so a
    # column-0 anchor never matches and `role_source: template` silently never
    # fires. Measured 2026-10-31: the real template resolves `role: human` only
    # with the indented form. The block ends at the first line indented no deeper
    # than the key itself.
    key = re.search(r"^([ \t]*)frontmatter:[ \t]*$", text, re.MULTILINE)
    if not key:
        return None, False
    indent = len(key.group(1))
    lines = []
    for line in text[key.end():].splitlines():
        if line.strip() and len(line) - len(line.lstrip()) <= indent:
            break
        lines.append(line)
    role = re.search(r"^[ \t]+role:[ \t]*[\"']?([A-Za-z]+)", "\n".join(lines), re.MULTILINE)
    return (role.group(1) if role else None), False


#: The wrapper's authoritative per-session liveness route.
#:
#: This replaced `liveness-oracle.py --list`/`--check`: the wrapper owns the
#: registry, its own child table and the heartbeat store, so it is the single
#: derivation. Overridable so a test can point the consumer at a stub — the
#: follow-the-endpoint test is what proves this consumer reads it.
WRAPPER_LIVENESS_URL = os.environ.get(
    "WRAPPER_LIVENESS_URL", "http://127.0.0.1:18090/api/1.0/liveness")

#: Bound on one endpoint read. The wrapper answers from its child table and the
#: registry, both in-process, so a slow answer means the daemon is wedged.
LIVENESS_TIMEOUT = 10

#: One read per run, shared by every row and every probe thread.
#:
#: The endpoint returns EVERY session the daemon has ever seen (measured
#: 2026-11-19: 1454 rows), so re-fetching per row would be a 1454-row payload per
#: row. `read` distinguishes "not read yet" from "read, and it was None" — the
#: latter must stay cached so a dead endpoint is not retried once per row.
_liveness_cache = {"read": False, "rows": None}
_liveness_lock = threading.Lock()


def read_liveness():
    """Every verdict the wrapper serves, or `None` when the read could not run.

    ⚠️ `None` is "could not read it" and is never folded into `[]`: an empty list
    is the positive claim "nothing is live", while an unreachable endpoint or a
    non-200 is the probe failing to run. Collapsing the two turns an outage into a
    confident "nothing is live", which is the direction that hides live workers.
    """
    with _liveness_lock:
        if _liveness_cache["read"]:
            return _liveness_cache["rows"]
        rows = None
        try:
            with urllib.request.urlopen(WRAPPER_LIVENESS_URL, timeout=LIVENESS_TIMEOUT) as resp:
                if resp.status == 200:
                    body = json.loads(resp.read().decode("utf-8"))
                    if isinstance(body, list):
                        rows = [row for row in body if isinstance(row, dict)]
        except (urllib.error.URLError, OSError, ValueError, json.JSONDecodeError):
            rows = None
        _liveness_cache["read"] = True
        _liveness_cache["rows"] = rows
        return rows


def live_sessions():
    """`{sid: name}` for every session the wrapper reports LIVE — or `None` on a failed read.

    ⚠️ **`None` is not `{}`.** The wrapper's endpoint is the authority now; an
    unreachable endpoint or a non-200 is the probe failing to run, and folding that
    into "this fleet has no live sessions" empties `managers`, so `subject_live`
    returns False for every subject and every goal/topic row emits `open-manager` —
    a duplicate-spawn hazard. The old subprocess had the same distinction (exit 2 =
    UNKNOWN); only the transport changed.

    ⚠️ **The name comes from the verdict itself.** `/api/1.0/liveness` carries `name`
    (from the registry's tab title) since `bborbe/claude-wrapper#131`, so this no
    longer needs `liveness-oracle.py --list` for the identity map. A child-table
    verdict carries no name (the registry is the only source), so it contributes no
    entry to the name set — which is correct: `live_session_names` skips empties, and
    a name is an identity match, so inventing one would be a false match.
    """
    verdicts = read_liveness()
    if verdicts is None:
        return None
    # A daemon predating `bborbe/claude-wrapper#131` serves verdicts with no `name`
    # at all. Building the identity map from those yields a live session with an
    # empty name for EVERY row, `live_session_names` skips empties, so `managers`
    # becomes an empty set — and `subject_live` then answers False for every
    # subject, emitting `open-manager` against live managers. That is the
    # duplicate-spawn hazard this file exists to prevent, reached through a field
    # the old daemon does not carry. An answer missing the field entirely is an
    # unreadable answer: return None, never an empty map.
    if verdicts and not any("name" in verdict for verdict in verdicts):
        print("flagged-rows: liveness endpoint carries no names (daemon predates "
              "claude-wrapper#131) — identity map unavailable", file=sys.stderr)
        return None
    sessions = {}
    for verdict in verdicts:
        if verdict.get("liveness") != "live":
            continue
        sid = verdict.get("session_id")
        if sid:
            sessions[sid] = (verdict.get("name") or "").strip()
    return sessions


def strip_status_glyph(text):
    """A session name without Claude Code's leading status marker.

    Mirrors `who-needs-me.py`'s helper of the same name, which strips the `⚙ ` marker
    on *both* sides of its ownership comparison. A registry label carries that marker
    and a page's subject name does not, so a raw equality test never matches — the
    manager reads absent and the row emits `open-manager` against a live manager.
    """
    text = (text or "").strip()
    while text and not (text[0].isalnum() or text[0] in "/~._-"):
        text = text[1:].lstrip()
    return text


_MANAGER_SUFFIX = re.compile(r"\s+manager$", re.IGNORECASE)
_TIER_MANAGER_SUFFIX = re.compile(r"\s+(goal|topic)\s+manager$", re.IGNORECASE)


def manager_name_forms(name):
    """The name plus every subject title it may reduce to.

    `X Goal Manager` and `X Topic Manager` reduce to `X`, and the legacy
    `X Manager` reduces to `X`. Both the bare strip and the tier strip are
    returned, because a subject's own title may end in `Goal` or `Topic`
    (`Some Topic Manager` must also yield `Some Topic`). Mirrors
    `fleet-board.py`'s `manager_name_candidates`.
    """
    name = name or ""
    out = [name]
    for form in (_MANAGER_SUFFIX.sub("", name), _TIER_MANAGER_SUFFIX.sub("", name)):
        if form != name and form not in out:
            out.append(form)
    return out


def live_session_names(sessions):
    """Subjects with a live session, manager names included both raw and stripped.

    A manager is named `<Subject> Goal Manager` or `<Subject> Topic Manager` (and
    `<Subject> Manager` on a session opened before the rename), so
    the subject is what `resolve_owner` matches on — carrying only the raw name would
    never match a goal, and `owner_live` would read `None` on every row. Both forms are
    also carried glyph-stripped, so a `⚙ `-prefixed registry label still matches the
    page that names it.
    """
    names = set()
    for name in sessions.values():
        if not name:
            continue
        for form in (name, strip_status_glyph(name)):
            if not form:
                continue
            names.update(manager_name_forms(form))
    return names


def liveness_of(sid):
    """The wrapper's verdict for one session id — `LIVE` / `ABSENT` / `UNKNOWN`.

    ⚠️ **A session the endpoint does not list reads UNKNOWN, never ABSENT.** The
    endpoint returns every session the daemon has ever spawned (exited records are
    kept), so a wrapper-spawned manager that died is still listed `not-live` and
    reaches ABSENT. A session absent from the list is one this daemon never spawned —
    a tab or a cluster manager — and the wrapper cannot prove it dead. ABSENT
    licenses spawning a second session, so the answer for "not listed" is the one
    that does not: UNKNOWN, which every caller treats as "keep the owner".

    A failed read is also UNKNOWN — the same fold the old subprocess made when its
    probe could not run.
    """
    if not sid:
        return "none"
    verdicts = read_liveness()
    if verdicts is None:
        return "UNKNOWN"
    for verdict in verdicts:
        if verdict.get("session_id") != sid:
            continue
        # ⚠️ Only the two documented values decide. The endpoint's answer is binary
        # (`live` / `not-live`), but a value that is neither is a malformed answer,
        # and malformed must not become ABSENT: ABSENT licenses spawning a second
        # session, so folding an unrecognised value into it re-opens the
        # duplicate-spawn hazard this file exists to close.
        state = verdict.get("liveness")
        if state == "live":
            return "LIVE"
        if state == "not-live":
            return "ABSENT"
        return "UNKNOWN"
    return "UNKNOWN"


#: Probes of one run execute at most this many at a time. Each probe is a Python
#: interpreter start, so the sequential run was bound by spawn latency, not by work.
PROBE_WORKERS = 8

#: Total wall-clock budget for every probe of one run. A sid not answered inside it
#: reads `UNKNOWN` — the verdict a probe that timed out already gets — never `ABSENT`,
#: because `ABSENT` licenses spawning a second session.
PROBE_DEADLINE = 60


def probe_all(sids, workers=PROBE_WORKERS, deadline=PROBE_DEADLINE):
    """{sid: verdict} for every distinct sid, probed concurrently, each exactly once.

    Same verdict `liveness_of` returns sequentially; only the schedule changes.
    """
    wanted = sorted({sid for sid in sids if sid})
    if not wanted:
        return {}
    pool = concurrent.futures.ThreadPoolExecutor(max_workers=workers)
    futures = {pool.submit(liveness_of, sid): sid for sid in wanted}
    done, pending = concurrent.futures.wait(futures, timeout=deadline)
    results = {}
    for future in done:
        try:
            results[futures[future]] = future.result()
        except Exception:  # a probe that cannot answer is UNKNOWN, never absent
            results[futures[future]] = "UNKNOWN"
    for future in pending:
        future.cancel()
        results[futures[future]] = "UNKNOWN"
    if pending:
        print("flagged-rows: %d liveness probe(s) not answered within %ds — UNKNOWN"
              % (len(pending), deadline), file=sys.stderr)
    pool.shutdown(wait=False, cancel_futures=True)
    return results


def probed(ctx, sid):
    """The verdict for one sid: the run's shared result when prefetched, else a live probe."""
    results = ctx.get("sid_verdicts")
    if results is not None and sid in results:
        return results[sid]
    return liveness_of(sid)


def row_liveness(ctx, sid):
    """`liveness_of` with a per-run cache — several rows share a session id."""
    key = ("row", sid)
    if key not in ctx["liveness_cache"]:
        ctx["liveness_cache"][key] = probed(ctx, sid)
    return ctx["liveness_cache"][key]


_WHO_NEEDS_ME = None


def _who_needs_me():
    """`who-needs-me.py` loaded ONCE per run, by path.

    Loaded in-process rather than per row: the old path spawned a fresh interpreter
    for every session id purely to import this module, at 2.4 s a row — 17 rows,
    40.7 s of a 51 s run. Re-measured 2026-11-17: the import itself is ~0.09 s, so
    that 2.4 s was the per-spawn I/O — each child re-read the session registry and
    ran its own `wezterm cli list`. `sys.path` is not usable (this module is itself
    loaded by path, by the tests), so the import is explicit,
    exactly as `flag_provenance` above is.
    """
    global _WHO_NEEDS_ME
    if _WHO_NEEDS_ME is None:
        spec = importlib.util.spec_from_file_location(
            "who_needs_me", os.path.join(HERE, "who-needs-me.py"))
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        _WHO_NEEDS_ME = module
    return _WHO_NEEDS_ME


def _pane_maps(ctx):
    """`(registry, pane map, records)` — read ONCE per run, then shared by every row.

    One `wezterm cli list`, one registry read and one store read for the whole run.
    `pane_for` re-reads all three per call because its callers are one-shot; doing
    that here would be the same 17 spawns in a different costume.
    """
    if "pane_maps" not in ctx:
        wnm = _who_needs_me()
        ctx["pane_maps"] = (wnm.read_registry(), wnm.wezterm_panes(), wnm.load("needs"))
    return ctx["pane_maps"]


def pane_of(ctx, sid):
    """`who-needs-me.py`'s `pane_for()` rules, resolved in-process and cached per sid.

    ⚠️ Delegates to `pane_for_maps`, which `pane_for` itself is a thin wrapper over,
    so every refusal — unknown id, ambiguous prefix, unreadable registry or pane
    list, nameless session, two panes sharing a title — is the CLI's own. The batch
    path cannot drift from it.

    ⚠️ Cached per sid: rows share session ids exactly as they do for `row_liveness`.
    """
    if not sid:
        return None
    key = ("pane", sid)
    if key in ctx["liveness_cache"]:
        return ctx["liveness_cache"][key]
    registry, pmap, records = _pane_maps(ctx)
    pane, _reason = _who_needs_me().pane_for_maps(sid, registry, pmap, records)
    ctx["liveness_cache"][key] = pane
    return pane


def fleet_mode():
    """The fleet's `spawn.mode`, the default a page with no `mode:` opens on.

    `server/spawn-mode.mjs` line 133 answers `interactive` when the config is silent.
    """
    try:
        with open(FLEET_CONFIG, encoding="utf-8") as handle:
            value = ((json.load(handle) or {}).get("spawn") or {}).get("mode")
    except (OSError, ValueError, AttributeError):
        return DEFAULT_MODE
    return value if value in SPAWN_MODES else DEFAULT_MODE


def resolve_mode(block, default):
    """(mode, raw-unrecognised-value-or-None).

    `commands/open.md` line 259: a row with no `mode:` opens per fleet config, so an
    ABSENT value is not an anomaly. A value outside `SPAWN_MODES` is.
    """
    raw = (_field(block, "mode") or "").strip()
    if not raw or raw in SPAWN_MODES:
        return (raw or default), None
    return default, raw


def normalise_role(role):
    """(role, raw-or-None) — `ROLE_MAP_KEY` is the only role → role-map-key table there is."""
    return (role, None) if role in ROLES else ("agent", role)


def _beside(value, base, source):
    """Resolve a page-supplied launcher: a bare name sits beside the vault's launcher.

    ⚠️ `base` is the launcher of the ARM doing the resolving, passed in — never a
    single `worker_launcher or manager_launcher` fallback. On a vault where the two
    differ, that fallback resolves a manager's `manager_launcher:` beside the WORKER
    script, which is a different directory and a different binary.
    """
    if "/" in value:
        return os.path.expanduser(value), source
    base = (base or "").strip()
    if not base:
        return value, source
    return os.path.join(os.path.dirname(os.path.expanduser(base)), value), source


def _sibling(path, strip, add):
    """`manager-launcher.py`'s `sibling()` — the compatibility rung."""
    head, base = os.path.split(path)
    base = re.sub(strip + r"$", "", base)
    return path if base.endswith(add) else os.path.join(head, base + add)


def resolve_launcher(kind, role, block, cfg):
    """(launcher, source) — the rule `/supervisor:open` would apply, never a guess.

    Worker arm (`commands/open.md` § Spawn a worker): the task's `launcher:` →
    `worker-default` → `vault`. Manager arm (`manager-launcher.py`): the page's
    `manager_launcher:` → `manager-default` → the `-claude` sibling → `vault`.

    ⚠️ The two arms report DIFFERENT sources on purpose — "the config decided this" and
    "a naming convention decided this" must not look alike in a spawn response.
    """
    if role == "manager" or kind in ("goal", "topic"):
        override = (_field(block, "manager_launcher") or "").strip()
        if override:
            return _beside(override, cfg.get("manager_launcher")
                           or cfg.get("claude_script"), "subject")
        configured = (cfg.get("manager_launcher") or "").strip()
        if configured:
            return os.path.expanduser(configured), "manager-default"
        base = (cfg.get("claude_script") or "").strip()
        if base:
            sib = _sibling(os.path.expanduser(base), "-deepseek", "-claude")
            return (sib, "claude-sibling") if os.path.isfile(sib) else (base, "vault")
        return None, "unresolved"
    own = (_field(block, "launcher") or "").strip()
    if own:
        return _beside(own, cfg.get("worker_launcher") or cfg.get("claude_script"), "task")
    configured = (cfg.get("worker_launcher") or "").strip()
    if configured:
        return os.path.expanduser(configured), "worker-default"
    base = (cfg.get("claude_script") or "").strip()
    return (os.path.expanduser(base), "vault") if base else (None, "unresolved")


def refusals(kind, block):
    """The provenance refusal — identical at every tier, owned by `flag_provenance.py`.

    Before the 2026-11-10 ruling this returned `[]` for a goal or topic, so an agent-set
    flag on a goal opened a manager while the byte-identical write on a task was
    refused. That split is gone (operator ruling, attention card `f8cd8b41…`): the
    reason is the same for all three subjects.

    An **unflagged** row still returns `[]` here — "not flagged" is `eligible()`'s
    reason, not a provenance refusal, and emitting it twice would put a spurious token
    on every unflagged row.
    """
    if not leaf_port.flag_set(block, kind):
        return []
    return [] if leaf_port.flag_admits(block, kind) else ["agent-set-flag"]


def blocked_by_of(block, tasks_dir=None):
    """The row's unresolved blockers, in either frontmatter shape, as a list.

    With `tasks_dir`, a blocker whose task file there reads `status: completed` is
    RESOLVED and dropped — the same rule `vault-cli`'s `blocked_by` uses (same-kind
    lookup, exact name, `[[ ]]` stripped, case-insensitive). A blocker whose file is
    missing or unreadable stays: "cannot verify it is done" is still blocked.
    ⚠️ Without this every listed blocker counted forever, so a flagged task whose
    prerequisites had all completed was skipped on every tick (2026-11-15: Rebuild
    Nuke Cluster / Turn off fire, all four blockers completed hours earlier).
    """
    names = _listed_blockers(block)
    if tasks_dir is None:
        return names
    return [n for n in names if not _blocker_completed(n, tasks_dir)]


def _blocker_completed(name, tasks_dir):
    """Does the blocker's task file read `status: completed`? False on any doubt."""
    title = name.strip().strip("'\"")
    if title.startswith("[[") and title.endswith("]]"):
        title = title[2:-2]
    title = title.split("|", 1)[0].strip().lower()
    try:
        entries = os.listdir(tasks_dir)
    except OSError:
        return False
    for entry in entries:
        if entry.endswith(".md") and entry[:-3].lower() == title:
            text = read_text(os.path.join(tasks_dir, entry))
            fm = _frontmatter(text) if text else None
            m = re.search(r"^status:[ \t]*(.*)$", fm or "", re.MULTILINE)
            return bool(m) and m.group(1).strip().strip("'\"") == "completed"
    return False


def _listed_blockers(block):
    """Every name under `blocked_by`, resolved or not."""
    match = re.search(r"^blocked_by:[ \t]*(.*)$", block, re.MULTILINE)
    if not match:
        return []
    inline = match.group(1).strip()
    if inline:
        if inline in ("[]", "[ ]"):
            return []
        # ⚠️ Strip the quotes here too — the list form below does, and an inline
        # `blocked_by: '[[X]]'` that kept them emitted a different name than the
        # same blocker written as a list.
        return [inline.strip("'\"")]
    out = []
    for line in block[match.end():].splitlines():
        if not line.strip():
            continue
        if line.startswith((" ", "\t")):
            item = line.strip()
            if item.startswith("-"):
                out.append(item[1:].strip().strip("'\""))
            continue
        break
    return out


def goals_of(block):
    match = re.search(r"^goals:[ \t]*(.*?)(?=^\w|\Z)", block, re.MULTILINE | re.DOTALL)
    return [g.strip() for g in re.findall(r"\[\[([^\]|#]+)\]\]", match.group(1))] if match else []


def subject_page(ctx, vault, kind, name):
    """The page for one subject, or None — `kind` is `goal` or `topic`."""
    return ctx["subjects"].get((vault, kind, name))


def subject_live(ctx, vault, kind, name):
    """Is a manager for this subject LIVE? Registry by name — `manager_on_chain`'s own
    signal, which is what SELECTS an owner. Never the subject page's
    `claude_session_id`; that is a lead for the `--check` probe below, and the two
    are different questions (`docs/fleet-surface.md` § Which manager owns a subject)."""
    if ctx["no_liveness"] or ctx["managers"] is None:
        # `None` = the registry probe failed, so "no live manager" is NOT proven. Every
        # caller treats `None` as "keep the subject as owner", and `resolve_branch`
        # keys `open-manager` on `chain_live is False` — so an unanswerable registry
        # cannot spawn a duplicate manager.
        return None
    return name in ctx["managers"]


def subject_sid(ctx, vault, kind, name):
    """The `claude_session_id` a subject page records its manager in, or None."""
    path = subject_page(ctx, vault, kind, name)
    block = read_block(path) if path else None
    if block is None:
        return None
    # `claude_session_id` is the only field a subject page records its manager in;
    # the retired-key fallback was removed once both vaults were migrated.
    return (_field(block, "claude_session_id") or "").strip() or None


def subject_liveness(ctx, vault, kind, name):
    """`true` / `false` / `null` for one subject's recorded manager session.

    `liveness-oracle.py --check` on the owner page's `claude_session_id` — the
    section's own "treat it as a lead only, never as a verdict" table: `true` or
    `false` when it answers, `null` when it answers UNKNOWN / AMBIGUOUS / MALFORMED.
    A subject with NO recorded manager session is `false` — absence is a fact, an
    unanswerable probe is not, and collapsing the second into `false` is the fold
    `branch: unknown` exists to reject. Cached: the same subject owns many rows.
    """
    key = (vault, kind, name)
    if key in ctx["liveness_cache"]:
        return ctx["liveness_cache"][key]
    if ctx["no_liveness"]:
        return None
    sid = subject_sid(ctx, vault, kind, name)
    if not sid:
        verdict = False
    else:
        live = probed(ctx, sid)
        verdict = True if live == "LIVE" else (False if live == "ABSENT" else None)
    ctx["liveness_cache"][key] = verdict
    return verdict


#: The fleet sentinel has no page to read a `claude_session_id` off, so its session
#: id comes from the registry and is still checked through `--check`. The cache key
#: is a plain subject triple so fixtures can seed it like any other.
FLEET_KEY = ("fleet", "fleet", "Fleet Manager")


def fleet_liveness(ctx):
    if FLEET_KEY in ctx["liveness_cache"]:
        return ctx["liveness_cache"][FLEET_KEY]
    if ctx["no_liveness"]:
        return None
    verdict = probed(ctx, ctx["fleet_sid"])
    live = True if verdict == "LIVE" else (False if verdict == "ABSENT" else None)
    ctx["liveness_cache"][FLEET_KEY] = live
    return live


def resolve_owner(kind, name, block, ctx, vault):
    """`docs/fleet-surface.md` § Which manager owns a subject — the rungs, in order.

    `owner` is never null: `{kind, name}` or the fleet sentinel. Selection is by
    REGISTRY liveness, never by `--check`, so `owner_live` can still answer `false`
    for an owner whose recorded session id has rotated — the two probes are
    deliberately independent.

    ⚠️ A goal's topic is NOT a rung for a worker — tier 4 makes the topic manager
    the owner of an unmanaged GOAL so it can start that goal's manager; it never
    parents the worker to a topic manager. The task's OWN topic is a rung (a task
    named directly in a topic's `## Goals` with no `goals:` of its own), which is
    what stops a goal-less task falling to the root.
    """
    if kind == "topic":
        return ({"kind": "topic", "name": name}
                if subject_live(ctx, vault, "topic", name) is not False else FLEET)
    if kind == "goal":
        if subject_live(ctx, vault, "goal", name) is not False:
            return {"kind": "goal", "name": name}
        topic = ctx["topic_map"].get(name)
        if topic and subject_live(ctx, vault, "topic", topic) is not False:
            return {"kind": "topic", "name": topic}
        return FLEET
    managed_by = (_field(block, "managed_by") or "").strip().strip("[]'\"")
    for subject in ([managed_by] if managed_by else []) + goals_of(block):
        if subject_live(ctx, vault, "goal", subject) is not False:
            return {"kind": "goal", "name": subject}
    topic = ctx["topic_map"].get(name)
    if topic and subject_live(ctx, vault, "topic", topic) is not False:
        return {"kind": "topic", "name": topic}
    return FLEET


def owner_liveness(owner, kind, name, ctx, vault):
    """(`owner_live`, `chain_live`) for the resolved owner.

    `owner_live` is SC9's field: `--check` on the OWNER's recorded manager session —
    `true` / `false` / `null`. The fleet sentinel has no page, so it reads the live
    session literally named `Fleet Manager`.

    `chain_live` is what `open-manager` keys on: does ANY live manager cover the
    row's subject, the goal's own manager or its declaring topic's? A subject with
    no live manager anywhere is `false`, which is the only value that opens one.
    """
    if owner is FLEET:
        # The sentinel has no page, so its session id comes from the registry and is
        # still checked through `--check` — the same probe every other owner gets,
        # which is what lets a degraded fleet manager read `false` rather than `true`.
        fleet = fleet_liveness(ctx)
        if kind == "topic":
            chain = subject_live(ctx, vault, "topic", name)
        elif kind == "goal":
            chain = subject_live(ctx, vault, "goal", name)
            if chain is False:
                topic = ctx["topic_map"].get(name)
                chain = subject_live(ctx, vault, "topic", topic) if topic else False
        else:
            chain = None
        return fleet, chain
    return subject_liveness(ctx, vault, owner["kind"], owner["name"]), True


def resolve_branch(kind, role, sid, live, pane, chain_live, block,
                   owner=None, owner_live=None, registry_ok=False, parked=False):
    """The ordered predicate list — first match wins, so the set is a partition.

    `unknown` outranks everything: an unanswerable probe must never be folded into
    "not live", which is the double-writer `liveness-oracle.py` forbids.

    `degraded` is the one exception to that ranking, and it does not weaken it. When
    the registry read SUCCEEDED (`registry_ok`), the owner is known even though the
    row-level probe could not answer: the registry proved the process alive while the
    heartbeat says the session is not working — two different questions, not two
    answers to one. Folding that into `unknown` throws the owner away and is the dead
    end this branch removes. `degraded` never spawns, so it cannot duplicate the
    manager that already exists, and it never resumes, so it cannot put a second
    writer on a live process. An unreadable registry keeps `unknown`: there the owner
    is not known, and `unknown` is the honest answer.

    `open-manager` keys on `chain_live is False` — the row's subject has NO live
    manager, proven rather than assumed. `None` (an unanswerable probe) does not
    fire it, for the same reason `unknown` outranks `create`.

    `held-owner-live` is the TASK-tier gate: a task that would otherwise CREATE a
    worker is held when its owning subject already has a live manager, because two
    sessions on one subject is the collision this branch exists to prevent. It sits
    after every row-own branch, so a task whose own session is live still jumps or
    resumes — only a new worker is suppressed. Two guards keep it narrow:

    * **`owner is not FLEET`.** The fleet sentinel owns every task whose goal and
      topic have no live manager; holding on it would suppress the whole batch.
    * **`owner_live is True`, never `None`.** `owner_live` is `--check` on the owner
      page's recorded session, which can answer `false` even when the registry
      selected that owner — the two probes are deliberately independent. An
      unanswerable probe (`None`) falls through to `create`: a probe that cannot
      answer must not suppress work, the same reason `unknown` outranks `create`.

    `parked` is the one branch that is NOT a liveness verdict. It is the row's own
    last closer declaring an external observable — the `⏰ Ends:` marker, which the
    global CLAUDE.md § Async State Closer scopes to the 🟡 WAITING panel alone. Its
    input is `declared-wait.py`'s `declared_wait()`, the single reader, never a second
    parser: a row parked on a card, a PR, a `defer_date` or a host probe reads
    `parked` and never `absent`. See `parked_for` for the per-run cache.
    """
    refused = []
    if live in ("UNKNOWN", "AMBIGUOUS", "MALFORMED"):
        if registry_ok and owner is not None:
            return "degraded", refused
        return "unknown", refused
    if role == "human":
        return "direct", refused
    if kind == "task" and (_field(block, "role") or "").strip() == "manager":
        return "skip", ["manager-row"]
    if kind in ("goal", "topic") and chain_live is False:
        return "open-manager", refused
    if live == "LIVE" and pane:
        return "jump", refused
    if live == "LIVE":
        return "skip", refused
    # ⚠️ `parked` sits AFTER every LIVE branch and BEFORE `resume`/`create`, and that
    # position IS the rule. A LIVE row is open — it jumps or skips — and folding it
    # into `parked` would drop a session that exists out of coverage's numerator. An
    # ABSENT row whose last closer declared an external wait is exactly the row
    # `resume` would otherwise reopen on every tick, so this is what stops a 100 %
    # target from driving the fleet back into resuming idle workers.
    # Moving the LIVE `skip` above `resume` is behaviour-preserving: `live` carries one
    # value, so the two predicates are disjoint.
    if parked:
        return "parked", refused
    if live == "ABSENT" and sid:
        return "resume", refused
    if kind == "task" and owner is not FLEET and owner_live is True:
        return "held-owner-live", refused
    return "create", refused


# ---------------------------------------------------------------- rows


# ---------------------------------------------------------------- page cache


#: The default cache file. Outside every repo and vault on purpose: a vault autocommits.
CACHE_PATH = os.path.expanduser(os.environ.get("FLAGGED_ROWS_CACHE") or os.path.join(
    os.environ.get("XDG_STATE_HOME") or "~/.local/state",
    "claude-supervisor",
    "flagged-rows-cache.json",
))
#: Bump when the cached verdict's meaning changes, so an old file is discarded whole.
CACHE_VERSION = 1


def cacheable(reason):
    """True when a skip reason is a pure function of the page's own bytes.

    ⚠️ **Only these two are.** `deferred` depends on the clock (a defer that comes due
    must surface without the file changing), `unreadable page` can be a transient
    OSError, and an eligible row depends on liveness — so all three re-read every run.
    `not flagged` alone is ~46k of the ~46.3k pages a run walks (2026-11-16).
    """
    return reason == "not flagged" or reason.startswith("status is ")


def load_cache(path):
    """The cache's entries, `{}` when absent, unreadable or of another version."""
    if not path:
        return {}
    try:
        with open(path, encoding="utf-8") as handle:
            payload = json.load(handle)
    except (OSError, ValueError):
        return {}
    if not isinstance(payload, dict) or payload.get("version") != CACHE_VERSION:
        return {}
    entries = payload.get("entries")
    return entries if isinstance(entries, dict) else {}


def save_cache(path, entries):
    """Write atomically; a failed write is reported and never fails the run."""
    tmp = "%s.%d.tmp" % (path, os.getpid())
    try:
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(tmp, "w", encoding="utf-8") as handle:
            json.dump({"version": CACHE_VERSION, "entries": entries}, handle)
        os.replace(tmp, path)
    except OSError as exc:
        print("flagged-rows: cache not written (%s)" % exc, file=sys.stderr)
        try:
            os.unlink(tmp)
        except OSError:
            pass


def cached_skip(ctx, vault, kind, path):
    """(reason or None, stat key or None). A hit returns the stored reason unparsed.

    The key is `(mtime_ns, size)` read BEFORE the page is: a write landing between the
    stat and the read stores the new verdict under the old key, which the next run sees
    as changed and re-parses — never the reverse.
    """
    cache = ctx.get("cache")
    if cache is None:
        return None, None
    try:
        st = os.stat(path)
    except OSError:
        return None, None
    key = [st.st_mtime_ns, st.st_size]
    hit = cache["old"].get(path)
    if (isinstance(hit, dict) and hit.get("k") == kind and hit.get("m") == key[0]
            and hit.get("s") == key[1] and isinstance(hit.get("r"), str)):
        cache["new"][path] = hit
        cache["stats"]["hits"] += 1
        return hit["r"], key
    return None, key


def parked_for(ctx, sid):
    """Is `sid`'s newest `Stop` record declaring a live `⏰ Ends:`? Cached per run.

    The set is read ONCE per run and cached in `ctx["parked_ids"]` — the whole-store
    cost the old per-row note measured is paid once, the shape `manager-predispatch`
    already uses for the same call. A missing sid, an unreadable store and
    `--no-wait`/`--no-liveness` all answer `False`, which is the reader's own failed-read
    rule: an unanswerable probe must not suppress work.
    """
    if ctx.get("no_wait") or not sid:
        return False
    cache = ctx.get("parked_ids")
    if cache is None:
        cache = declared_wait_set()
        ctx["parked_ids"] = cache
    return sid in cache


def row_for(vault, cfg, kind, path, ctx):
    pending, reason = row_prepare(vault, cfg, kind, path, ctx)
    if pending is None:
        return None, reason
    return pending.finish(), None


class Pending:
    """A row built up to its liveness reads: `sids()` names the probes it will make,
    `finish()` makes them (from the shared result when prefetched) and returns the row."""

    def __init__(self, sids, finish):
        self.sids = sids
        self.finish = finish


def row_prepare(vault, cfg, kind, path, ctx):
    hit, key = cached_skip(ctx, vault, kind, path)
    if hit is not None:
        return None, hit
    text = read_text(path)
    block = _frontmatter(text) or None
    reason = eligible(block, kind, ctx["today"])
    cache = ctx.get("cache")
    if cache is not None:
        cache["stats"]["parsed"] += 1
        if key is not None and reason is not None and cacheable(reason):
            cache["new"][path] = {"m": key[0], "s": key[1], "k": kind,
                                  "v": vault, "r": reason}
    if reason is not None:
        return None, reason

    name = os.path.basename(path)[:-3]
    page_kind = page_type(block, kind)
    role, role_source = resolve_role(block, text, ctx["template_root"])
    # ⚠️ A page naming a template the resolver cannot read must SAY so. Without
    # this the template rung degrades to `on-disk` and reads exactly like a page
    # that carries no template at all — the silent-unreachable-rung shape that hid
    # the `# Source` bug this release fixes.
    slug = template_slug(text)
    if slug and template_role(text, ctx["template_root"])[1]:
        ctx["normalised"].append({"vault": vault, "name": name,
                                  "field": "role_template", "raw": slug,
                                  "used": "unreadable"})
    role, role_raw = normalise_role(role)
    mode, mode_raw = resolve_mode(block, ctx["mode_default"])
    for field_name, raw, used in (("role", role_raw, role), ("mode", mode_raw, mode)):
        if raw is not None:
            ctx["normalised"].append({"vault": vault, "name": name,
                                      "field": field_name, "raw": raw, "used": used})
    launcher, launcher_source = resolve_launcher(page_kind, role, block, cfg)
    if not launcher:
        return None, "no launcher resolved"
    sid = ((_field(block, "claude_session_id") or "").strip()
           or None)

    def sids():
        if ctx["no_liveness"]:
            return []
        owner = resolve_owner(page_kind, name, block, ctx, vault)
        owner_sid = (ctx["fleet_sid"] if owner is FLEET
                     else subject_sid(ctx, vault, owner["kind"], owner["name"]))
        return [sid, owner_sid]

    return Pending(sids, lambda: _finish_row(vault, kind, path, ctx, block, name,
                                             page_kind, role, role_source, mode,
                                             launcher, launcher_source, sid)), None


def _finish_row(vault, kind, path, ctx, block, name, page_kind, role, role_source,
                mode, launcher, launcher_source, sid):
    live = "none" if ctx["no_liveness"] else row_liveness(ctx, sid)
    # ⚠️ **A stale declared id is not a dead row.** The row's `claude_session_id` can lag
    # behind the session actually running it — measured 2026-11-19 on `Start Day`: the row
    # declared `a88b5438` (no live process) while four live tabs held its panes, so every
    # open path re-opened a row that was already running. `ctx["managers"]` is built from
    # `live_session_names(sessions)` (`:1239`), i.e. EVERY live session's name, raw and
    # glyph-stripped — not a manager subset — so a name hit means "some live session carries
    # this name". ⚠️ **`None` is not `False`:** `managers is None` means the registry probe
    # failed, and reading that as "not live" would authorise a duplicate spawn. ⚠️ **Names
    # are not ids:** two sessions can share a name, so this proves *a* live session of that
    # name, never *this* one — which is why the guard is scoped to the ABSENT and `none`
    # verdicts and leaves a genuinely dead row with no live namesake reading ABSENT. `none`
    # is the sessionless row (`liveness_of(None)`): a page with no `claude_session_id` whose
    # name a live session carries is live, and without this arm it scores `create`.
    if live in ("ABSENT", "none") and ctx["managers"] is not None and name in ctx["managers"]:
        live = "LIVE"
    # A pane is only meaningful for a LIVE session, and `pane_of` re-imports a
    # 2000-line module per call — probing ABSENT rows too tripled the run time for
    # an answer that is `null` by construction.
    # `--no-pane`: the daemon's tick never reads a pane — it skips every non-ABSENT
    # row before it looks at `jump` — so probing one per LIVE row spawned ~27
    # interpreters per tick for a discarded field, and one of them hung 11m49s
    # (2026-11-16). A LIVE row with no pane resolves to `skip`, which the tick
    # treats exactly as `jump`.
    pane = (pane_of(ctx, sid)
            if live == "LIVE" and not ctx.get("no_pane") else None)
    window = ROLE_MAP_KEY.get(role, "")
    entry = (ctx["role_map"] or {}).get(window) or {}
    owner = resolve_owner(page_kind, name, block, ctx, vault)
    owner_live, chain_live = owner_liveness(owner, page_kind, name, ctx, vault)
    branch, refused = resolve_branch(page_kind, role, sid, live, pane, chain_live, block,
                                     owner=owner, owner_live=owner_live,
                                     registry_ok=ctx["managers"] is not None,
                                     parked=parked_for(ctx, sid))
    # Provenance first: `refusals()` is the per-kind rule SC4 names, and it is
    # independent of the branch partition, so a row can carry both tokens.
    refused = refusals(page_kind, block) + refused
    return {
        "kind": page_kind,
        "vault": vault,
        "owner": owner,
        "owner_live": owner_live,
        "name": name,
        "role": role,
        "role_source": role_source,
        "mode": mode,
        "launcher": launcher,
        "launcher_source": launcher_source,
        "window": window,
        "window_id": entry.get("window_id"),
        "chip": chip_for(role, page_kind, entry),
        "session_id": sid,
        "liveness": live,
        "branch": branch,
        "pane": pane,
        "blocked_by": blocked_by_of(block, os.path.dirname(path) if kind == "task" else None),
        "refused": refused,
    }


def chip_for(role, page_kind, entry):
    """The accent chip a row opens with.

    A manager's chip follows its tier: a topic manager is pink, a goal or fleet
    manager stays orange. The role map's Managers chip is not read for a
    manager. Every other role reads its window's chip from the role map, falling
    back to MISSING_MAP_CHIP.
    """
    if role == "manager":
        return "pink" if page_kind == "topic" else "orange"
    return entry.get("chip") or MISSING_MAP_CHIP


def role_map(path):
    try:
        with open(path, encoding="utf-8") as handle:
            return json.load(handle)
    except (OSError, ValueError):
        return None


def collect(args):
    """(rows, skipped-reason counts, fallbacks taken, normalised values)."""
    sessions = {} if args.no_liveness else live_sessions()
    registry_failed = sessions is None
    if registry_failed:
        # Reported, never silent: the rows still resolve, but `open-manager` cannot
        # fire and `owner_live` reads `null` — the operator must see why.
        sessions = {}
    ctx = {
        # The CURRENT INSTANT, not today's date: a date reads as local midnight, which
        # would park a defer that already came due today for another full day.
        "today": leaf_port.as_now(),
        "role_map": role_map(args.role_map),
        "template_root": args.template_root,
        "no_liveness": args.no_liveness,
        "no_pane": args.no_pane,
        #: `None` means "the registry could not be read" — a different fact from an
        #: empty set, and the difference is what keeps `open-manager` from firing.
        "managers": (None if registry_failed
                     else set() if args.no_liveness
                     else live_session_names(sessions)),
        "fleet_sid": next((sid for sid, name in sessions.items()
                           if strip_status_glyph(name) == "Fleet Manager"), None),
        "mode_default": fleet_mode(),
        "normalised": [],
        #: (vault, kind, name) → page, for the goal/topic subjects an owner resolves
        #: through. Filled as the directories are walked, before any row is built.
        "subjects": {},
        "liveness_cache": {},
        #: sid → is-parked, filled on demand by `parked_for`. A whole-store read
        #: (`declared_wait_ids()`) is the WRONG shape here: it is O(total log bytes)
        #: over every session on the machine — measured 2026-11-17 at 159 MB across
        #: 6,978 files — and this script runs on the tick and in the census. The
        #: per-session form reads one file, and a fleet's eligible rows number tens.
        "parked_ids": {},
        #: Read no live fleet state at all: `--no-wait` names it, and `--no-liveness`
        #: already promises the fixture tests never touch the live fleet — the events
        #: log is exactly that. Without this limb the fixture suite blocked 6+ minutes
        #: on the operator's real log (measured 2026-11-17).
        "no_wait": getattr(args, "no_wait", False) or args.no_liveness,
        #: The mtime page cache — `None` under `--no-cache`. `new` holds only pages
        #: visited THIS run, so a deleted or renamed page leaves no key behind.
        "cache": (None if args.no_cache else
                  {"old": load_cache(args.cache), "new": {},
                   "stats": {"hits": 0, "parsed": 0}}),
    }
    rows, skipped, fallbacks = [], {}, []
    if registry_failed:
        # Named as a fallback because it is one: the registry rung answered nothing,
        # so every owner falls to the subject itself and `open-manager` is withheld.
        fallbacks.append({"registry": "unreadable",
                          "effect": "owner_live null; open-manager withheld"})
    for vault, cfg in sorted(vault_configs().items()):
        if args.vault and vault != args.vault:
            continue
        vault_path = cfg.get("path") or ""
        topics_dir, _ = kind_dir(vault_path, cfg, "topics_dir", ("23 Topics", "Topics"))
        ctx["topic_map"] = topic_index(topics_dir)
        scanned = []
        # Pass 1 — index every goal and topic page FIRST. `KIND_DIRS` walks tasks
        # before goals, and a task's owner resolves through a goal or topic page, so
        # building rows in walk order would look up a subject the index has not
        # reached yet and fall to the fleet sentinel on every task.
        for kind, key, probe_names in KIND_DIRS:
            directory, probe = kind_dir(vault_path, cfg, key, probe_names)
            if probe:
                fallbacks.append({"vault": vault, "kind": kind, "dir": probe})
            if not directory or not os.path.isdir(directory):
                continue
            scanned.append((kind, directory))
            if kind not in ("goal", "topic"):
                continue
            for filename in sorted(os.listdir(directory)):
                if filename.endswith(".md"):
                    ctx["subjects"][(vault, kind, filename[:-3])] = os.path.join(
                        directory, filename)
        # Pass 2 — prepare the rows, probe every distinct session id they need
        # concurrently, then finish them in walk order.
        pendings = []
        for kind, directory in scanned:
            for filename in sorted(os.listdir(directory)):
                if not filename.endswith(".md"):
                    continue
                pending, reason = row_prepare(vault, cfg, kind,
                                              os.path.join(directory, filename), ctx)
                if pending is None:
                    skipped[reason] = skipped.get(reason, 0) + 1
                    continue
                pendings.append(pending)
        ctx["sid_verdicts"] = probe_all(
            [sid for pending in pendings for sid in pending.sids()])
        rows.extend(pending.finish() for pending in pendings)
    rows.sort(key=lambda r: (KIND_ORDER.get(r["kind"], 9), r["vault"], r["name"]))
    cache = ctx["cache"]
    if cache is not None:
        entries = dict(cache["new"])
        if args.vault:
            # A narrowed run visited one vault only; every other vault's entries are
            # still valid and must survive it, or a `--vault` call empties the cache.
            for path, entry in cache["old"].items():
                if isinstance(entry, dict) and entry.get("v") != args.vault:
                    entries.setdefault(path, entry)
        save_cache(args.cache, entries)
        cache["stats"]["entries"] = len(entries)
        cache["stats"]["pruned"] = len(set(cache["old"]) - set(entries))
    return rows, skipped, fallbacks, ctx["normalised"], (cache or {}).get("stats")


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--json", action="store_true", help="emit rows as JSON")
    parser.add_argument("--vault", help="narrow the scan to one vault")
    parser.add_argument("--role-map", default=ROLE_MAP)
    parser.add_argument("--template-root", default=TEMPLATE_ROOT,
                        help="the bborbe/nuke recurring-schedules/prod directory")
    parser.add_argument("--no-liveness", action="store_true",
                        help="skip the heartbeat probe and pane lookup (offline/fixtures)")
    parser.add_argument("--no-pane", action="store_true",
                        help="probe liveness but skip the pane lookup (the daemon's tick, "
                             "which never reads a pane)")
    parser.add_argument("--cache", default=CACHE_PATH,
                        help="mtime page cache file (default: %(default)s)")
    parser.add_argument("--no-cache", action="store_true",
                        help="parse every page; neither read nor write the page cache")
    parser.add_argument("--no-wait", action="store_true",
                        help="treat no session as parked; skip the declared-wait read "
                             "(fixtures, so a test never touches the live log)")
    args = parser.parse_args(argv)

    rows, skipped, fallbacks, normalised, cache_stats = collect(args)
    if args.json:
        payload = {"rows": rows, "skipped": skipped, "fallbacks": fallbacks,
                   "normalised": normalised}
        if cache_stats is not None:
            # `parsed` is the population the run actually read; a quiet warm run reads
            # only the clock- and liveness-dependent pages, never the ~46k unflagged ones.
            payload["cache"] = cache_stats
        json.dump(payload, sys.stdout, indent=2)
        sys.stdout.write("\n")
        return 0
    for row in rows:
        print("%-6s %-22s %-12s %s" % (row["kind"], row["vault"], row["branch"], row["name"]))
    for item in fallbacks:
        if "registry" in item:
            print("fallback: registry unreadable — %s" % item["effect"])
        else:
            print("fallback: %s/%s -> %s" % (item["vault"], item["kind"], item["dir"]))
    for item in normalised:
        print("normalised: %s/%s %s %r -> %s"
              % (item["vault"], item["name"], item["field"], item["raw"], item["used"]))
    print("%d rows, %d skipped" % (len(rows), sum(skipped.values())))
    if cache_stats is not None:
        print("cache: %(hits)d hits, %(parsed)d parsed, %(entries)d entries, "
              "%(pruned)d pruned" % cache_stats)
    return 0


if __name__ == "__main__":
    sys.exit(main())
