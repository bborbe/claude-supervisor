#!/usr/bin/env python3
"""`restart-worker.py` — the session GUARD library the fleet's scripts share.

The kill+resume this file used to perform now lives in `claude-wrapper`'s
`restart_session` verb (`claude-wrapper --restart-session`), which writes the ledger
row and answers to the caps. What remains here is the guard half that three live
scripts import: `registry_entries`, `resolve_owned_target`, `refuse`, `held_reason`,
`resolve_launcher`, `resume_role` and `SAFE_LAUNCHER` (used by `close-idle-tab.py`,
`close-worker.py` and `resolve-launcher.py`).

The refusal tokens the verb serves — `unknown-session-id`, `ambiguous-pid`,
`busy-target`, `held-session`, `role-undetermined`, `stale-load-path` — were defined
here first; `claude-wrapper/pkg/restart.go` is their home now, and the guards below
are the shared implementation the close paths still call.
"""
import datetime
import glob
import importlib.util
import json
import os
import re
import shutil
import subprocess
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))

#: The `claude-wrapper` binary — the Go `session-identity` and `manager-launcher` subcommands
#: own the registry read and the manager launcher resolution. `CLAUDE_WRAPPER_BIN` is the
#: test/host override.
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


def _wrapper_json(args, timeout=None):
    """`claude-wrapper <args…>` as a parsed JSON object, or None on failure."""
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, *args], capture_output=True, text=True,
            timeout=_go_timeout() if timeout is None else timeout)
        payload = json.loads(proc.stdout or "")
    except (OSError, ValueError, subprocess.SubprocessError):
        return None
    return payload if isinstance(payload, dict) else None


def manager_launcher_resolve(launcher, page, default_source):
    """`(name, source)` via `claude-wrapper manager-launcher`, or `(None, reason)`.

    The Go subcommand is the home of `manager-launcher.py`'s resolve; this keeps the
    `(value, source)` tuple shape the callers below return.
    """
    args = ["manager-launcher", "--default-source", default_source, launcher]
    if page:
        args.append(page)
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, *args], capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.SubprocessError) as exc:
        return None, f"manager-launcher could not run: {exc}"
    if proc.returncode != 0:
        return None, (proc.stderr or proc.stdout or "").strip() or "manager-launcher refused"
    parts = (proc.stdout or "").rstrip("\n").split("\t")
    if len(parts) < 2:
        return None, "manager-launcher printed no verdict"
    return parts[0], parts[1]

# The registry. `SUPERVISOR_SESSIONS_DIR` first so a drill can point at a fixture tree;
# never a hardcoded home path in committed content.
SESSIONS_DIR = os.path.expanduser(
    os.environ.get("SUPERVISOR_SESSIONS_DIR") or "~/.claude/sessions"
)

# The plugin's load path — the copy that is actually executed. Deliberately NOT the
# marketplace clone, which updates independently of what a running session loaded.
# `SUPERVISOR_LOAD_PATH` first, for the same reason as the registry above: a drill or a
# test must be able to point the precondition-4 check at a tree it controls.
LOAD_PATH_ROOT = os.path.expanduser(
    os.environ.get("SUPERVISOR_LOAD_PATH")
    or "~/.claude/plugins/cache/claude-supervisor/supervisor"
)

PLUGIN = "supervisor@claude-supervisor"


def load_sibling(filename):
    """Import a sibling script by path — the repo's own convention for sharing code."""
    name = os.path.basename(filename).replace(".py", "").replace("-", "_")
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def _session_id_set(path):
    """A page's whole session-id set, via `claude-wrapper session-ids --frontmatter`.

    `sessionids.ReadIDs` is the one reader: `claude_session_id` plus every
    `metrics_sessions[].session_id`, and it refuses a `task_identifier` a shape match
    would sweep in. A page with no frontmatter (or an unreadable one) exits non-zero
    and reads as the empty set, as the Python helper's empty frontmatter did.
    """
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "session-ids", "--frontmatter", path],
            capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.SubprocessError):
        return []
    if proc.returncode != 0:
        return []
    return [line.strip() for line in (proc.stdout or "").splitlines() if line.strip()]


def registry_entries(directory=None):
    """Every registry record as `(path, rec)`. `None` when the directory is unreadable.

    `None` is a distinct answer from `[]`: an unreadable registry cannot prove the id
    is absent, and reporting an empty list would turn a failed probe into a confident
    "no such session".
    """
    d = directory or SESSIONS_DIR
    # Read through the plugin's single reader rather than globbing the directory here. This used
    # to open it directly; a second raw read of one directory is precisely the class of defect
    # `session-identity.py`'s own header records.
    #
    # ⚠️ **The RAW record, not the reader's normalised one.** This path's consumers read
    # `sessionId`, `startedAt`/`procStart`, `kind` and `name`, and the normalised shape carries
    # none of those — the `kind` check is what refuses a headless worker. Taking the normalised
    # record here would drop that check silently, in the one path whose entire job is not to
    # resume onto a live session. The reader therefore carries the record it read, verbatim.
    # ⚠️ The **list** accessor, not `read_registry()`. The dict is keyed by session id, so two
    # files claiming one id collapse into a single entry — and the collision is what this path
    # refuses on. Resuming onto the wrong claimant of two is the double-writer the guard exists
    # to prevent, so taking the dict here would silently delete the guard.
    payload = _wrapper_json(["session-identity", "--json", "--entries", "--dir", str(d)])
    if payload is None or not payload.get("ok"):
        return None
    return [(entry.get("path", ""), entry.get("record") or {})
            for entry in (payload.get("entries") or [])]


def refuse(reason, detail):
    """Print the reason token, then the sentence. Returns exit code 1."""
    print(reason)
    print(f"❌ {reason}: {detail}")
    return 1


def find_target(entries, sid):
    """`(path, rec)`, or `('ambiguous', matches)`, or `(None, None)` when absent."""
    matches = [(p, r) for p, r in entries if r.get("sessionId") == sid]
    if not matches:
        return None, None
    if len(matches) > 1:
        return "ambiguous", matches
    return matches[0][0], matches[0][1]


def pid_alive(pid):
    """Whether `pid` names a running process.

    EPERM is a live process this user does not own — folding it into "dead" would make a
    sibling user's session look gone.
    """
    if not isinstance(pid, int) or isinstance(pid, bool) or pid <= 0:
        return False
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    except OSError:
        return False
    return True


def parent_pid(pid):
    """`pid`'s parent: `None` when the query could not be run, `0` when it was read and
    reported no parent, otherwise the parent's pid.

    ⚠️ The three states are not decoration. `None` means unreadable, and `is_ancestor`
    answers False for it — so an unreadable tree leaves the id ambiguous and the close is
    REFUSED. Folding "read, no parent" into `None` would make the top of the process tree
    indistinguishable from an unreadable `ps`, which is the collapse the repo's
    transport-read check exists to catch.
    """
    try:
        out = subprocess.run(
            ["ps", "-o", "ppid=", "-p", str(pid)],
            capture_output=True,
            text=True,
            timeout=5,
        ).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        return None
    if not out:
        return 0
    try:
        return int(out)
    except ValueError:
        # `ps` ran and answered without a pid: the transport is reachable and this
        # process has no usable parent, which is "top of the tree", not a failure.
        return 0


def is_ancestor(ancestor_pid, descendant_pid):
    """Whether `ancestor_pid` sits anywhere above `descendant_pid` in the process tree."""
    seen = set()
    pid = parent_pid(descendant_pid)
    while pid and pid > 1 and pid not in seen:
        if pid == ancestor_pid:
            return True
        seen.add(pid)
        pid = parent_pid(pid)
    return False


def resolve_owned_target(entries, sid):
    """The entry that owns `sid`: `(path, rec, note)`, `('ambiguous', matches, None)`, or
    `(None, None, None)` when no entry claims it.

    ⚠️ Several entries for one id are not automatically a refusal. A shell wrapper and the
    child it launched are ONE logical process — the wrapper exists to start and supervise
    the child, and the child is the work — so refusing there would blind every close verb
    to the ordinary shape of a supervised session. That is the shape that actually
    collides: on 2026-11-13 `dd5d9944` was refused `ambiguous-pid` on every tick by a
    wrapper and its own child, and stayed idle until the wrapper closed it by id instead.

    Resolution order, each step refusing rather than guessing:
      1. exactly one entry claims the id -> it.
      2. several claim it, exactly one pid is alive -> the live one; the rest are records a
         crashed or resumed process left behind.
      3. several are alive and exactly one is a descendant of every other -> it.
      4. anything else -> 'ambiguous': picking between unrelated live processes is a guess
         that closes the wrong session.

    `note` names the pid chosen when the id had more than one claimant. It is RETURNED, not
    printed, because every caller's first stdout line is a machine-parsed token — a note
    on stdout would corrupt that contract. Callers print it to stderr.
    """
    matches = [(p, r) for p, r in entries if r.get("sessionId") == sid]
    if not matches:
        return None, None, None
    if len(matches) == 1:
        return matches[0][0], matches[0][1], None

    live = [(p, r) for p, r in matches if pid_alive(r.get("pid"))]
    if len(live) == 1:
        return (
            live[0][0],
            live[0][1],
            f"{len(matches)} registry entries claim {sid}; resolved to the only live pid "
            f"{live[0][1].get('pid')} ({os.path.basename(live[0][0])})",
        )
    if len(live) < 2:
        return "ambiguous", matches, None

    ancestors = set()
    for path, rec in live:
        for other_path, other in live:
            if other_path == path:
                continue
            if is_ancestor(rec.get("pid"), other.get("pid")):
                ancestors.add(path)
    descendants = [(p, r) for p, r in live if p not in ancestors]
    if len(descendants) == 1:
        return (
            descendants[0][0],
            descendants[0][1],
            f"{len(matches)} registry entries claim {sid}; resolved to the descendant pid "
            f"{descendants[0][1].get('pid')} ({os.path.basename(descendants[0][0])})",
        )
    return "ambiguous", matches, None


def role_of(sid, name, fb, index, slugs, colours):
    """`'manager'`, `'worker'`, or `None` when no signal could be read.

    Mirrors `build_grouping()` Rule 1 exactly. `None` is the fail-closed answer and is
    deliberately distinct from `'worker'`: an unreadable index proves nothing.
    """
    if not name:
        return None
    # Signal 1 — the root. There is no `Fleet Manager` page, so no other signal catches
    # it, and missing it would restart the root manager.
    if name == fb.ROOT_NAME:
        return "manager"
    # Signals 2 + 3 — manager_subject()'s two sources. An unreadable index is not the
    # same answer as "not a manager".
    if index is None:
        return None
    if fb.manager_subject(name, index, slugs):
        return "manager"
    # Signal 4 — colour. An empty census is "not recorded", never "no managers"; it
    # costs the colour half of the rule and leaves the page half standing. A manager
    # is orange (goal/fleet) or pink (topic).
    manager_colours = {str(getattr(fb, "MANAGER_COLOUR", "orange")).strip().lower(), "pink"}
    if (colours.get(sid) or "").strip().lower() in manager_colours:
        return "manager"
    return "worker"










def describe_source(source_root, source_version, installed_version):
    """`[(line, is_warning)]` for the MCP-source report — one line, plus a warning when stale.

    The warning is emitted only when BOTH versions are known and differ. A source whose
    version cannot be read is reported as unreadable, never as current: the failure this
    report exists to catch is a restart that reloads stale server code while reading as a
    success, so an unreadable version must not be silent.
    """
    if source_root is None:
        return [("   MCP source: unknown (no supervisor entry in the session's --mcp-config)", False)]
    shown = source_version or "unreadable"
    line = f"   MCP source: {source_root} ({shown}) · installed {installed_version or 'unknown'}"
    if source_version and installed_version and source_version != installed_version:
        return [
            (line, False),
            (
                f"   ⚠️ MCP source version {source_version} ≠ installed {installed_version} — "
                f"a restart reloads {source_root}; pull it or the server code stays stale",
                True,
            ),
        ]
    return [(line, False)]


def worker_argv(pid):
    """The live worker's argv as one string, or `None` when it cannot be read.

    The registry carries no argv, so the `--mcp-config` path the session was launched
    with is only recoverable from the running process itself — read here, before the
    kill, because afterwards there is nothing left to read. `SUPERVISOR_WORKER_ARGV`
    overrides the read, for the same reason `SUPERVISOR_LOAD_PATH` does: a drill or a
    test must not depend on a real process.
    """
    override = os.environ.get("SUPERVISOR_WORKER_ARGV")
    if override is not None:
        return override
    try:
        out = subprocess.run(
            ["ps", "-o", "args=", "-p", str(pid)],
            capture_output=True, text=True, timeout=5,
        )
    except Exception:
        return None
    if out.returncode != 0:
        return None
    return out.stdout.strip() or None


SAFE_LAUNCHER = re.compile(r"^[A-Za-z0-9._/-]+$")


# Where `vault-cli` is installed when the caller's `PATH` does not carry it. launchd gives a
# job no login shell, so a bare-name lookup is only as good as the plist's `PATH`; resolve
# the lookup here instead of depending on it (`go install` → GOPATH/bin, Homebrew).
VAULT_CLI_LOCATIONS = (
    "~/Documents/workspaces/go/bin/vault-cli",
    "~/go/bin/vault-cli",
    "/opt/homebrew/bin/vault-cli",
    "/usr/local/bin/vault-cli",
)

ENV_FAULT = "environment-fault"


def find_vault_cli():
    """Absolute path of an executable `vault-cli`, or `None` when none exists.

    `SUPERVISOR_VAULT_CLI` overrides the search (tests, drills). Otherwise `PATH`, then
    `$GOPATH/bin`, then `VAULT_CLI_LOCATIONS`.
    """
    override = os.environ.get("SUPERVISOR_VAULT_CLI")
    if override is not None:
        path = os.path.expanduser(override)
        return path if os.path.isfile(path) and os.access(path, os.X_OK) else None
    found = shutil.which("vault-cli")
    if found:
        return os.path.abspath(found)
    candidates = []
    gopath = os.environ.get("GOPATH")
    if gopath:
        candidates.append(os.path.join(gopath, "bin", "vault-cli"))
    candidates.extend(VAULT_CLI_LOCATIONS)
    for cand in candidates:
        path = os.path.expanduser(cand)
        if os.path.isfile(path) and os.access(path, os.X_OK):
            return path
    return None


def vault_configs():
    """`[{name, path, claude_script}]` from vault-cli config, or `None` when unreadable.

    `SUPERVISOR_VAULT_CONFIG` names a JSON file holding the same list, for the same
    reason `SUPERVISOR_LOAD_PATH` exists: a drill or a test must not read the real config.
    """
    override = os.environ.get("SUPERVISOR_VAULT_CONFIG")
    try:
        if override:
            with open(os.path.expanduser(override), encoding="utf-8") as fh:
                data = json.load(fh)
        else:
            vault_cli = find_vault_cli()
            if vault_cli is None:
                return None
            out = subprocess.run(
                [vault_cli, "config", "list", "--output", "json"],
                capture_output=True, text=True, timeout=15,
            )
            if out.returncode != 0:
                return None
            data = json.loads(out.stdout)
    except Exception:
        return None
    return data if isinstance(data, list) else None


def _page_field(path, key):
    """One frontmatter scalar from a vault page, or `''` when absent or unreadable."""
    # Read whole: a long-lived task's `metrics_sessions` can push the closing `---` past
    # any fixed head, and a truncated read would drop `launcher:` without a word.
    try:
        with open(path, encoding="utf-8", errors="replace") as fh:
            head = fh.read()
    except OSError:
        return ""
    if not head.startswith("---"):
        return ""
    end = head.find("\n---", 3)
    fm = head[3:end] if end != -1 else ""
    match = re.search(rf"^{re.escape(key)}:[ \t]*['\"]?([^'\"\n]*?)['\"]?[ \t]*$", fm, re.M)
    return match.group(1).strip() if match else ""


def _launcher_field(path):
    """The `launcher:` frontmatter value of one page, or `''`."""
    return _page_field(path, "launcher")


def _role_field(path):
    """The `role:` frontmatter value of one page, or `''` when it carries none.

    `''` is not `agent`: the matrix's Rule 1 default belongs to the caller, and this
    helper reporting `agent` for a page that says nothing would make "absent" and
    "declared agent" indistinguishable one layer up.
    """
    return _page_field(path, "role")


def vault_for_cwd(cwd, configs):
    """`(root, vault_entry)` for the configured vault whose path holds `cwd`, else None.

    Longest root wins: a vault nested inside another must not be shadowed by its parent.
    """
    real_cwd = os.path.realpath(cwd) if cwd else ""
    best = None
    for vault in configs:
        # Guard each element, inside the loop: a payload that parses to a list holding a
        # non-dict must refuse cleanly, never raise — `resolve-task-file.py` learned this.
        if not isinstance(vault, dict):
            continue
        # Guard the RAW path: `realpath("")` is the process cwd, never `""`, so an entry
        # with no path would otherwise claim this script's own cwd as a vault root.
        raw = str(vault.get("path") or "").strip()
        if not raw:
            continue
        root = os.path.realpath(os.path.expanduser(raw))
        if root and (real_cwd == root or real_cwd.startswith(root + os.sep)):
            if best is None or len(root) > len(best[0]):
                best = (root, vault)
    return best


def session_claimant(sid, root, fb):
    """`(claimant, error)` — the task page claiming `sid`, or `(None, None)` for none.

    `claimant` is `(path, frontmatter)`. Matched on the row's WHOLE id set —
    `claude_session_id` plus every `metrics_sessions[].session_id`, read through
    `claude-wrapper manager-predispatch`'s `session_id_set`, never re-derived. Many tasks carry the
    id only in `metrics_sessions`, and a single-field match would drop their `launcher:`.

    Two claimants is an error, not a first-match: picking one would resume the session
    under a launcher chosen by page ordering.
    """
    claimants = []
    for path in fb._pages(root, fb.TASK_SUBDIRS):
        text = fb._read(path)
        if sid not in text:
            continue
        fm = fb.frontmatter(text)
        if sid in _session_id_set(path):
            claimants.append((path, fm))
    if len(claimants) > 1:
        names = ", ".join(os.path.basename(p)[:-3] for p, _ in claimants)
        return None, f"{len(claimants)} task pages claim session {sid} ({names})"
    return (claimants[0] if claimants else None), None


def session_subject(sid, root, fb):
    """`(subject, error)` — the goal or topic page claiming `sid`, or `(None, None)`.

    Scanned from the PAGES, never from the live session registry, and that is the whole
    point: the registry is deleted when a session exits, and a manager only reaches the
    resume path once it has exited — so a registry-based lookup answers "not a manager"
    exactly where the resume happens. Caught in review on the first cut of `resume_role`,
    which read the registry and therefore left the bug it claimed to fix in place.
    `commands/open.md` reads the same page field to decide the resume, so the two agree.

    ⚠️ **The id is matched on the page's WHOLE id set**, exactly as `session_claimant`
    does — `claude_session_id` plus every `metrics_sessions[].session_id`. Matching only
    the scalar field drops a page whose manager id was recorded the other way, and the
    asymmetry was caught in review on this function while its sibling already had it right.

    Two pages claiming one id is an error, not a first-match, for the same reason: picking
    one would resume the session under a subject chosen by page ordering.
    """
    claims = []
    for kind, subdirs in (("topic", fb.TOPIC_SUBDIRS), ("goal", fb.GOAL_SUBDIRS)):
        for path in fb._pages(root, subdirs):
            text = fb._read(path)
            if sid not in text:
                continue
            if sid in _session_id_set(path):
                claims.append((kind, os.path.basename(path)[:-3]))
    if len(claims) > 1:
        names = ", ".join(f"{k} {t}" for k, t in claims)
        return None, f"{len(claims)} pages claim session {sid} ({names})"
    return (claims[0] if claims else None), None


def resume_role(sid, cwd, fb):
    """`(role, subject, error)` a resume must launch and colour by.

    `role` is `manager`, `human` or `agent`. A MANAGER is checked first: a manager session
    usually carries no task page, so the claimant lookup alone would read it as a worker
    and resume it on the worker default — the same defect the prose rule had, one layer
    down. `subject` is passed straight to `resolve_launcher`.

    ⚠️ **The manager arm is page-keyed, so a manager with no goal or topic page reads as
    `agent` here** — the root manager is the live case. Its LAUNCHER still matches (the
    worker chain resolves the same script), but its chip comes out `pink` rather than
    `orange`. The page is the only source that survives an exited session, which is the
    case this function exists for; the registry could cover the page-less root but only
    while it is live, when no resume is happening.

    An unreadable vault config is not a refusal here: there is no kill to authorise and
    the row still has to open, so it answers `agent` and the chip follows.
    """
    configs = vault_configs()
    best = vault_for_cwd(cwd, configs) if configs is not None else None
    if best is None:
        return "agent", None, None
    root = best[0]
    subject, error = session_subject(sid, root, fb)
    if error:
        return "agent", None, error
    if subject is not None:
        return "manager", subject, None
    claimant, claimant_error = session_claimant(sid, root, fb)
    if claimant_error:
        return "agent", None, claimant_error
    return (_role_field(claimant[0]) if claimant else "") or "agent", None, None


def resolve_launcher(sid, cwd, fb, subject=None):
    """`(launcher_path, source)` the session must resume through, or `(None, reason)`.

    The resume must run the worker's OWN launcher, not the caller's. A launcher script
    exports what the session needs before it execs `claude` — the router base URL, the
    model, the `--mcp-config` file — so resuming through bare `claude` brings the session
    back on a reduced MCP surface and the wrong backend. Measured 2026-10-10: a manager
    with no `CLAUDE_SCRIPT` restarted a worker through bare `claude`, and the resumed
    process came back without `--mcp-config` and without its `a2a` server.

    Precedence mirrors the spawn path (`server/spawn-cwd.mjs` `resolveTaskLauncher`): the
    task bound to this session (`claude_session_id`) names a `launcher:`, else the vault's
    configured WORKER default (`worker_launcher`, reported as `worker-default`), else the
    vault's `claude_script`. The vault is the one whose path holds the session's cwd. A bare
    name resolves beside the vault launcher. Anything that cannot be resolved to an existing
    file answers `None` — the caller refuses before the kill.
    `SUPERVISOR_LAUNCHER` overrides the whole resolution, for drills and tests.

    ⚠️ A GOAL's `launcher:` is NOT consulted, and dropping it is the fix this carries. A goal
    states how its MANAGER runs; inheriting it here resumed every worker under such a goal on
    its manager's Opus launcher (measured 2026-10-22: 12 private-personal goals). Goal
    frontmatter is now inert for workers on both the spawn and the resume path.

    A MANAGER (`subject` = `(kind, title)` from `manager_subject()`) takes the manager rule
    instead, mirroring `resolveManagerLauncher` in `server/spawn-cwd.mjs`: the subject page's
    `manager_launcher:`, else the vault's configured `manager_launcher` (`manager-default`),
    else the `-claude` sibling for a vault-cli too old to emit that key, else `claude_script`.

    A `role: human` task is NOT special-cased (operator ruling 2026-11-20): it resolves
    exactly like a worker, so only an explicit `launcher:` overrides the worker default.
    """
    override = os.environ.get("SUPERVISOR_LAUNCHER")
    if override:
        return override, "override"
    # A missing `vault-cli` is the caller's environment, not this session's state: report
    # it under its own token so `main` exits 3, never as a launcher refusal.
    if not os.environ.get("SUPERVISOR_VAULT_CONFIG") and find_vault_cli() is None:
        return None, (
            f"{ENV_FAULT}: vault-cli not found on PATH ({os.environ.get('PATH', '')}) "
            f"nor at {', '.join(VAULT_CLI_LOCATIONS)}"
        )
    configs = vault_configs()
    if configs is None:
        return None, "vault-cli config could not be read"
    best = vault_for_cwd(cwd, configs)
    if best is None:
        return None, f"cwd {cwd or '(none)'} is under no configured vault"
    root, vault = best
    vault_launcher = str(vault.get("claude_script") or "").strip()
    if not vault_launcher:
        return None, f"vault {vault.get('name')!r} has no claude_script"

    if subject is not None:
        kind, title = subject
        subdirs = fb.TOPIC_SUBDIRS if kind == "topic" else fb.GOAL_SUBDIRS
        page = next((p for p in fb._pages(root, subdirs)
                     if os.path.basename(p)[:-3].lower() == str(title).strip().lower()), None)
        # A bare configured name resolves beside the vault's own launcher, exactly as a bare
        # `launcher:` does below — `manager-launcher.py` receives one path and has no directory
        # to resolve against, so the join happens here or the file check fails on a valid value.
        # Provenance travels with it: `manager-default` when the value came from the config key,
        # `vault` when it is `claude_script` and the sibling rule is the one deciding.
        manager_default = str(vault.get("manager_launcher") or "").strip()
        if not manager_default:
            return manager_launcher_resolve(vault_launcher, page, "vault")
        if "/" not in manager_default:
            manager_default = os.path.join(os.path.dirname(vault_launcher), manager_default)
        return manager_launcher_resolve(manager_default, page, "manager-default")

    claimant, claimant_error = session_claimant(sid, root, fb)
    if claimant_error:
        return None, claimant_error

    # Only the task's OWN `launcher:` is read. Its goals are deliberately not consulted: a
    # goal's `launcher:` describes its manager, and inheriting it resumed every worker under
    # such a goal on the manager's Opus launcher (measured 2026-10-22, 12 private-personal
    # goals). The worker default comes from the vault config instead.
    own = _launcher_field(claimant[0]) if claimant else ""

    worker_default = str(vault.get("worker_launcher") or "").strip()
    for value in [own, worker_default]:
        if value and (not SAFE_LAUNCHER.match(value) or ".." in value.split("/")):
            return None, f"launcher {value!r} is not a plain script name or path"
    if own:
        name, source = own, "task"
    elif worker_default:
        name, source = worker_default, "worker-default"
    else:
        name, source = vault_launcher, "vault"
    if "/" not in name:
        name = os.path.join(os.path.dirname(vault_launcher), name)
    name = os.path.expanduser(name)

    if not os.path.isfile(name):
        return None, f"launcher {name} ({source}) does not exist"
    return name, source








def manager_loop_prompt(branch, subject):
    """The loop command a manager resume carries as its first turn.

    A manager's loop is one-shot per re-arm, so a resume that relies on the pane
    wake to type `/supervisor:<branch>-loop` arms nothing when the guard refuses
    or the pane is slow — measured 2026-11-19: 2 of 5 resumed panes never passed
    `pane-wake-guard.py` within 90 s and their loop was never armed. Carrying the
    command as the resume prompt arms it on the first turn with no keystroke.

    `branch` is `fleet`, `goal` or `topic`; a fleet manager's loop takes no
    subject. The result is a RAW prompt — `resume_command` escapes it for the
    double-quoted `bash -lc` string.
    """
    if branch == "fleet":
        return "/supervisor:fleet-loop"
    return f'/supervisor:{branch}-loop "{subject}"'


FRESH_PROMPTS = ("/supervisor:fleet-loop",)

#: The one command `--fresh-prompt-task` composes a prompt from. ⚠️ **The command stays a
#: literal and only the task name varies**, which is what preserves the allowlist property
#: stated above: no caller can reach this path with a command of its own choosing, and the
#: task name is escaped for the double-quoted bash context before it is embedded.
#:
#: `/vault-cli:work-on-task` and NOT `/supervisor:worker-drive`, because a fresh session
#: carries no conversation to anchor from: worker-drive's anchor ladder would fall through to
#: `vault-cli task list --status in_progress` (`commands/worker-drive.md` § Step 0) and drive
#: whichever in-progress task it happened to find. A restarted worker must come back on ITS
#: OWN task, and this is the command that binds it.
TASK_FRESH_PROMPT_COMMAND = "/vault-cli:work-on-task"






HOLDS_PATH = os.path.expanduser(
    os.environ.get("SUPERVISOR_SESSION_HOLDS") or os.path.join(
        os.environ.get("XDG_STATE_HOME") or "~/.local/state",
        "claude-supervisor",
        "session-holds.json",
    )
)
#: The hold store's default path (without an env override), compared against
#: HOLDS_PATH so the legacy fallback only fires on the real default.
_DEFAULT_HOLDS_PATH = os.path.expanduser(os.path.join(
    os.environ.get("XDG_STATE_HOME") or "~/.local/state",
    "claude-supervisor",
    "session-holds.json",
))
#: Where the hold store lived before the move off `~/.claude/state`. Read as a
#: fallback when the moved store does not exist yet, so a pre-move operator hold
#: is not read as "not held". Writes never target this path.
LEGACY_HOLDS_PATH = os.path.expanduser("~/.claude/state/session-holds.json")


def read_holds():
    """The operator's session holds, keyed on session id. `{}` on any read failure.

    Inlined rather than shelling out to `claude-wrapper session-holds`: the plugin's
    scripts do not import each other, and a subprocess dependency on a plugin path is a
    fail-open. Reads are lock-free because the writer lands every change through an
    atomic rename.

    A missing or corrupt store reads as *nothing held*. That direction is the safe one
    here: inventing a hold would refuse a restart the operator asked for, while reading
    a real store as empty merely fails to honour a hold -- and this module's whole design
    is that every refusal is named rather than silent.
    """
    path = HOLDS_PATH
    if (
        path == _DEFAULT_HOLDS_PATH
        and not os.path.exists(path)
        and os.path.exists(LEGACY_HOLDS_PATH)
    ):
        path = LEGACY_HOLDS_PATH
    try:
        with open(path, encoding="utf-8") as handle:
            data = json.load(handle)
    except (OSError, ValueError):
        return {}
    holds = data.get("holds") if isinstance(data, dict) else None
    return holds if isinstance(holds, dict) else {}


def held_reason(session_id):
    """The hold's reason for this session, or None when it is not held."""
    if not session_id:
        return None
    entry = read_holds().get(session_id)
    if not isinstance(entry, dict):
        return None
    return entry.get("reason") or "held"


# --------------------------------------------------------------------------- #
# the Hold window -- the second source of heldness
# --------------------------------------------------------------------------- #
#
# A pane parked in the WezTerm role map's Hold window is held with no store entry
# at all: the operator's statement is the pane's POSITION, not a `hold` call. It is
# resolved at read time from the map's `Hold.window_id` plus `wezterm cli list`, and
# never persisted -- a stored entry would outlive the pane leaving the window.
# Inlined, like `read_holds` above: the plugin's scripts do not import each other.

# The WezTerm role map. Same variable the server reads (`server/config.mjs`) and
# the hold store's CLI (`claude-wrapper session-holds`) reads.
ROLE_MAP = os.environ.get("SUPERVISOR_ROLE_MAP") or os.path.expanduser(
    "~/.cache/wezterm-role-map.json"
)


def panes():
    """Every WezTerm pane, or `None` when the query FAILED.

    ⚠️ `None`, never `[]`: a failed `wezterm cli list` cannot prove a pane is gone
    any more than it can prove one is live. `[]` is reserved for a transport that
    answered with zero panes, and for a machine with no `wezterm` BINARY -- an
    absent transport has no panes, and the Hold window is a WezTerm concept. Only
    `FileNotFoundError` reads that way; any other `OSError` is a genuine failure and
    stays `None`. See `docs/pane-reads.md`.
    """
    try:
        result = subprocess.run(
            ["wezterm", "cli", "list", "--format", "json"],
            capture_output=True,
            text=True,
            timeout=10,
        )
    except FileNotFoundError:
        return []
    except (OSError, subprocess.SubprocessError):
        return None
    if result.returncode != 0:
        return None
    try:
        listing = json.loads(result.stdout)
    except ValueError:
        return None
    return listing if isinstance(listing, list) else None


# The activity glyph WezTerm puts in front of a pane title (`✳` active, `◑`/`◐`
# otherwise). Decoration on the title, never part of the name.
_GLYPH = re.compile(r"^[^\w\s]{1,2}\s+")


def registry_names():
    """name -> session id, for the pane join. Later entries win on a clash."""
    names = {}
    for path in glob.glob(os.path.join(SESSIONS_DIR, "*.json")):
        try:
            with open(path, encoding="utf-8") as handle:
                data = json.load(handle)
        except (OSError, ValueError):
            continue
        sid = data.get("sessionId") or data.get("session_id")
        name = data.get("name")
        if sid and name:
            names[name] = sid
    return names


def session_pane(session_id, listing):
    """The pane currently showing this session, or None when the listing has none.

    The registry carries no pane id, so a session id joins to its pane through the
    registry `name`, which is what the tab TITLE carries.
    """
    names = registry_names()
    for pane in listing:
        title = pane.get("title") or ""
        name = title if title in names else _GLYPH.sub("", title)
        if names.get(name) == session_id:
            return pane.get("pane_id")
    return None


def pane_window(pane_id, listing):
    """The WezTerm window id owning this pane, or None when the listing has none.

    Read straight off the pane record, with no name join, so it answers for a
    Hold-window pane whose title the registry does not know.
    """
    for pane in listing:
        if str(pane.get("pane_id")) == str(pane_id):
            window = pane.get("window_id")
            if isinstance(window, bool) or not isinstance(window, int):
                return None
            return window
    return None


def hold_window_id():
    """The role map's Hold window id, or None when it cannot be read.

    Read directly from the map's `Hold.window_id`, never through the server's role
    map: its `ROLES` deliberately excludes Hold, because the Hold window is a
    parking lot rather than a role and is never spawned into.
    """
    try:
        with open(ROLE_MAP, encoding="utf-8") as handle:
            data = json.load(handle)
    except (OSError, ValueError):
        return None
    entry = data.get("Hold") if isinstance(data, dict) else None
    window = entry.get("window_id") if isinstance(entry, dict) else None
    if isinstance(window, bool) or not isinstance(window, int):
        return None
    return window


def in_hold_window(target):
    """Whether session `target` sits in the role map's Hold window.

    Three states, per `docs/pane-reads.md`: `True` in the window, `False` not in
    it, `None` when the pane listing could NOT be read, so the question is
    unanswered. A missing role map, an unreadable one, or one carrying no `Hold`
    key is NOT that third state -- it is the documented fallback to explicit holds
    only, and it answers `False`.
    """
    window = hold_window_id()
    if window is None:
        return False
    listing = panes()
    if listing is None:
        return None
    pane = target if str(target).isdigit() else session_pane(target, listing)
    if pane is None:
        return False
    return pane_window(pane, listing) == window


WORKER_MANAGER_DIR = os.path.expanduser(
    os.environ.get("SUPERVISOR_WORKER_MANAGER_DIR")
    or os.environ.get("WORKER_MANAGER_STATE_DIR")
    or "~/.claude/state/worker-manager"
)


#: Where `wezterm` lives when no `PATH` reaches it. ⚠️ The fleet keeper is a launchd job whose
#: PATH is `/usr/bin:/bin:/usr/sbin:/sbin` by design (user-writable dirs would shadow system
#: tools), so a bare `wezterm` is FileNotFoundError there — the failure that left the
#: 2026-11-01 keeper unable to resume a manager it had killed. Resolved by absolute path, the
#: same way `find_vault_cli` resolves `vault-cli`, rather than by widening that PATH.
WEZTERM_LOCATIONS = (
    "/Applications/WezTerm.app/Contents/MacOS/wezterm",
    "~/Applications/WezTerm.app/Contents/MacOS/wezterm",
    "/opt/homebrew/bin/wezterm",
    "/usr/local/bin/wezterm",
)

#: The exit-record store. Since v0.243.0 every heartbeat carries the session id, so a pane
#: already running — or just spawned for — a session is visible here before the session
#: registers itself in `~/.claude/sessions/`.
SESSION_EXIT_DIR = os.path.expanduser(
    os.environ.get("SUPERVISOR_SESSION_EXIT_DIR") or os.path.join(
        os.environ.get("XDG_STATE_HOME") or "~/.local/state",
        "claude-supervisor",
        "session-exit",
    )
)

#: How recent a pane line naming the session must be to count as "that session is running
#: or starting somewhere". Comfortably above the observer's 30 s heartbeat interval.
IN_FLIGHT_WINDOW = 600










LEGACY_VAULT_ALIASES = {
    "personal": "private-personal",
    "brogrammers": "seibert-brogrammers",
}












# --------------------------------------------------------------------------- #
# the dry-run entry point
# --------------------------------------------------------------------------- #
#
# This script is a GUARD LIBRARY now: the restart itself belongs to
# `claude-wrapper --restart-session`, which owns the ledger write, the caps and the
# refusals. One entry point survives here because `stalled-tab-restart.py` needs a
# refusal token WITHOUT signalling anything, and the guards below are the same ones it
# reads in-process elsewhere.
#
# ⚠️ Running this script for a real restart must fail loudly. A silent `__main__` that
# exited 0 made every caller read a no-op as success — `stalled-tab-restart.py` reported
# `ok` and charged its cap without restarting anything (review round 2, 2026-12-01).


def _dry_run_refusal(session_id):
    """Print the refusal token for one restart, or `would-restart`. Signals nothing."""
    entries = registry_entries()
    if entries is None:
        return refuse("cannot-tell", "the registry is unreadable")
    target = resolve_owned_target(entries, session_id)
    if target and target[0] == "ambiguous":
        return refuse("ambiguous-pid", "two live records claim the id")
    if not target or target[0] is None:
        return refuse("unknown-session-id", "the registry does not list the id")
    record = target[1] or {}
    status = str(record.get("status") or "").strip()
    if status and status != "idle":
        return refuse("busy-target", f"the target is mid-turn (status {status})")
    reason = held_reason(session_id)
    if reason:
        return refuse("held-session", f"held: {reason}")
    print("would-restart")
    return 0


if __name__ == "__main__":
    _argv = sys.argv[1:]
    if "--dry-run" not in _argv:
        print("restart-not-here")
        print(
            "❌ restart-not-here: this script is the guard library — a restart goes through "
            "`claude-wrapper --restart-session`. Only `--dry-run` is served here."
        )
        sys.exit(1)
    _positional = [a for a in _argv if not a.startswith("--")]
    if not _positional:
        print("missing-session-id")
        print("❌ missing-session-id: a session id is required")
        sys.exit(1)
    sys.exit(_dry_run_refusal(_positional[0]))
