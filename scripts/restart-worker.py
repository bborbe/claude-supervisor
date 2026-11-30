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

# The exit-record writer, which sits beside this script. Passed to the spawned pane as an
# absolute path through `env`, because the pane cannot resolve `$CLAUDE_PLUGIN_ROOT` for a
# script this file already knows the location of.
RECORD_SCRIPT = os.path.join(HERE, "session-exit-record.py")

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
    return load_sibling("session-identity.py").read_registry_entries(d)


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
    # costs the colour half of the rule and leaves the page half standing.
    if (colours.get(sid) or "").strip().lower() == fb.MANAGER_COLOUR:
        return "manager"
    return "worker"


def _version_key(name):
    """Sort key for a version dir name, numeric so `0.52.0` sorts above `0.51.2`.

    A non-numeric segment sorts below any numeric one, so a stray directory cannot
    win the comparison by accident. Segments of the same kind always compare as the
    same type, so no comparison can raise.
    """
    return [(1, int(p)) if p.isdigit() else (0, p) for p in name.split(".")]


def newest_load_path():
    """`(path, mtime)` for the newest load-path version dir, or `(None, None)`.

    Selected by VERSION, never by directory mtime. Two versions installed in one
    operation get near-identical mtimes and the tie falls either way — measured
    2026-09-24: `0.51.2` and `0.52.0` differed by 3ms with the **older** one later,
    so an mtime-max picked `0.51.2` and precondition 4 then compared the session
    against the wrong copy, refusing a restart that should have been allowed. That
    is the check failing in the direction that hides a real fix.

    The version is the authority for *which copy is newest*; that directory's own
    mtime is still what answers *was it installed after this session started*.
    """
    candidates = []
    for path in glob.glob(os.path.join(LOAD_PATH_ROOT, "*")):
        if not os.path.isdir(path):
            continue
        try:
            candidates.append(
                (_version_key(os.path.basename(path)), path, os.path.getmtime(path))
            )
        except OSError:
            continue
    if not candidates:
        return None, None
    _, best, mtime = max(candidates, key=lambda candidate: candidate[0])
    return best, mtime


def plugin_version(root):
    """The `version` in `<root>/.claude-plugin/plugin.json`, or `None` when unreadable.

    A plain file read — deliberately not `git describe` or any `git -C`: the question is
    what the tree on disk says it is, and a checkout mid-pull has no useful git answer.
    """
    try:
        with open(
            os.path.join(root, ".claude-plugin", "plugin.json"), encoding="utf-8"
        ) as fh:
            data = json.load(fh)
    except (OSError, ValueError):
        return None
    version = data.get("version") if isinstance(data, dict) else None
    return str(version).strip() or None if version else None


def mcp_source(argv):
    """`(source_root, source_version, installed_version)` for the supervisor MCP server.

    ⚠️ **`source_root` is always `None` as of 2026-11-26, and that is now the true answer.**
    This function used to find the supervisor's entry in the session's `--mcp-config` by
    matching the basename `scripts/mcp-start.py`, then derive the checkout it launched
    from — because a restart onto a stale checkout reloaded the same node server code and
    read as a no-op (measured 2026-10-17: `spawn_agent` still lacked `mounts`/`secrets`
    after a fresh process).

    That launcher no longer exists. The supervisor is served by the Go `claude-wrapper`
    daemon over HTTP — `~/.claude/mcp-<vault>.json` carries `"type": "http"` and no
    `command`/`args` — so no config launches the supervisor from a tree at all, and there
    is no checkout whose freshness a restart could reload. The scan was deleted with the
    launcher rather than left to match nothing.

    The signature and the `installed_version` half are kept: callers still report the load
    path they would resume from, and `describe_source` already renders a `None` root as
    "MCP source: unknown", which is exactly right — an unknown source must never be
    reported as a matching one.
    """
    load_path, _ = newest_load_path()
    installed = os.path.basename(load_path.rstrip(os.sep)) if load_path else None
    return None, None, installed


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


def mcp_config_paths(argv):
    """Every `--mcp-config` value in `argv`, in both the `=` and the spaced form.

    `ps` prints argv unquoted, so a path containing a space splits apart here. That
    fails closed: the fragment stats as missing and contributes nothing, leaving the
    other inputs to decide.
    """
    if not argv:
        return []
    tokens = argv.split()
    paths = []
    for i, tok in enumerate(tokens):
        if tok.startswith("--mcp-config="):
            paths.append(tok.split("=", 1)[1])
        elif tok == "--mcp-config" and i + 1 < len(tokens) and not tokens[i + 1].startswith("-"):
            paths.append(tokens[i + 1])
    return [os.path.expanduser(p) for p in paths if p]


# A launcher value comes from task/goal frontmatter, which supervised workers can write,
# and it is exec'd inside `bash -lc` — so anything but a plain path is refused, never
# quoted. Same shape `server/spawn-cwd.mjs` `SAFE_LAUNCHER` enforces on the spawn path.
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
    `manager-predispatch.py`'s `session_id_set`, never re-derived. Many tasks carry the
    id only in `metrics_sessions`, and a single-field match would drop their `launcher:`.

    Two claimants is an error, not a first-match: picking one would resume the session
    under a launcher chosen by page ordering.
    """
    session_id_set = load_sibling("manager-predispatch.py").session_id_set
    claimants = []
    for path in fb._pages(root, fb.TASK_SUBDIRS):
        text = fb._read(path)
        if sid not in text:
            continue
        fm = fb.frontmatter(text)
        if sid in session_id_set(fm):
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
    session_id_set = load_sibling("manager-predispatch.py").session_id_set
    claims = []
    for kind, subdirs in (("topic", fb.TOPIC_SUBDIRS), ("goal", fb.GOAL_SUBDIRS)):
        for path in fb._pages(root, subdirs):
            text = fb._read(path)
            if sid not in text:
                continue
            if sid in session_id_set(fb.frontmatter(text)):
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
            return load_sibling("manager-launcher.py").resolve(vault_launcher, page, "vault")
        if "/" not in manager_default:
            manager_default = os.path.join(os.path.dirname(vault_launcher), manager_default)
        return load_sibling("manager-launcher.py").resolve(manager_default, page, "manager-default")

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


def changed_inputs(load_path, load_mtime, argv, launcher, started):
    """`[(label, path)]` for every input newer than `started`.

    Three inputs decide whether a restart would load anything differently: the plugin
    load path, the MCP config file(s) the worker was launched with, and the launcher
    script. An input that cannot be read contributes nothing — it can never turn a
    refusal into an accept, so an unreadable argv falls back to the load-path check.
    """
    changed = []
    if load_path is not None and load_mtime > started:
        changed.append(("plugin version", os.path.basename(load_path)))
    for path in mcp_config_paths(argv):
        try:
            if os.path.getmtime(path) > started:
                changed.append(("MCP config", path))
        except OSError:
            continue
    if launcher:
        try:
            if os.path.getmtime(launcher) > started:
                changed.append(("launcher", launcher))
        except OSError:
            pass
    return changed


def describe_changed(changed):
    """`plugin version (0.1.0); MCP config (/p)` — one line naming every changed input.

    Empty means a `--reason lapse` restart: the loop stopped, no input changed. Said out loud
    rather than left blank, so the caller cannot read an empty string as a missing report.
    """
    if not changed:
        return "nothing — the loop stopped, no input changed (`--reason lapse`)"
    return "; ".join(f"{label} ({what})" for label, what in changed)


def parse_started(rec):
    """The session's start time as an epoch float, or `None` when unparseable.

    `startedAt` is **milliseconds** since the epoch in the live registry — measured
    2026-09-24: `1790269714645` — while an ISO string is seconds. A bare `float(raw)`
    therefore reads a millisecond value as a date some 57,000 years out, and every
    comparison against a filesystem mtime then fails: precondition 4 refuses *every*
    restart unconditionally, which is the check failing in the direction that hides
    real fixes. The unit is detected by magnitude — anything past `1e11` is
    milliseconds, a figure seconds-since-epoch does not reach this century.
    """
    raw = rec.get("startedAt") or rec.get("procStart")
    if not raw:
        return None
    try:
        if isinstance(raw, (int, float)):
            value = float(raw)
            return value / 1000.0 if value > 1e11 else value
        return datetime.datetime.fromisoformat(str(raw).replace("Z", "+00:00")).timestamp()
    except Exception:
        return None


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


def print_resume_prompt(sid, cwd, sessions_dir=None):
    """Print the prompt a session's resume must carry, then exit 0. Read-only.

    A manager's loop is armed by the resume prompt; a worker's is `/color`. This is the
    ONE implementation, exposed as `--resume-prompt` so `commands/open.md` § 3.1's shell
    recipe calls it instead of hand-building (and hand-quoting) the prompt.

    A worker, or a manager whose subject cannot be resolved, prints nothing — the caller
    falls back to `/color`. The root Fleet Manager is recognised by its registry name,
    because `resume_role` classifies it as `agent` (it has no topic or goal page).
    """
    fb = load_sibling("fleet-board.py")
    name = None
    entries = registry_entries(sessions_dir)
    if entries is not None:
        path, rec = find_target(entries, sid)
        if path and path != "ambiguous":
            name = rec.get("name")
    if name == fb.ROOT_NAME:
        print(manager_loop_prompt("fleet", ""))
        return 0
    role, subject, _error = resume_role(sid, cwd, fb)
    if role == "manager" and subject:
        print(manager_loop_prompt(subject[0], subject[1]))
    return 0




#: The only prompts `--fresh-prompt` accepts. The value lands inside `bash -lc '…'`, so it is
#: an allowlist, never free text.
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


def bash_dq_escape(value):
    """Escape `value` for a double-quoted `bash -lc` string.

    `resume_command` embeds the prompt as `"{prompt}"` inside the script text handed to
    `bash -lc`, so a `"` closes the quote and a `$` or backtick expands. Those four
    characters are the whole dangerous set inside double quotes; each becomes a literal.

    This is the validation that lets a task name — a filename, not a constant — travel
    through the one place the module documents as allowlist-only. Escaping here rather than
    at composition keeps the printed prompt readable: only the embedded copy is escaped.
    """
    return re.sub(r'([\\"$`])', r"\\\1", value)


def fresh_prompt_for_task(sid, cwd):
    """`(prompt, None)` binding a restarted worker to its own task, or `(None, refusal)`.

    A fresh session starts with no conversation, so its first turn is the only thing that
    can re-anchor it. The task is resolved through the SAME `close-worker.py::find_task`
    join `task_terminal_refusal` uses — never a second definition of "which task owns this
    session", which could drift from the guard that ran moments earlier.

    Refusals, each a first-line token + exit 1, both fired before anything is signalled:
      `no-task-anchor`   no task resolves for this session, so a fresh one could not be
                         bound to any work. Refusing is the safe direction: an unanchored
                         restart spends a spawn slot to produce a session that drives
                         nothing, which is the failure this whole path exists to prevent.
      `task-handed-off`  the task moved to a successor; restarting this session would put a
                         second worker on a row it no longer owns.
    """
    # ⚠️ `find_task` returns `None` for a grep that TIMED OUT or errored as well as for a
    # genuine absence, so this token covers "unreadable" too — which is why the detail says
    # "could not be resolved" rather than "does not exist". It fails safe either way: nothing
    # is signalled, and an unreadable lookup can only ever withhold a restart.
    #
    # ⚠️ This is a SECOND `find_task` call — `task_terminal_refusal` made the first moments
    # earlier. That is a deliberate cost, not an oversight: the two answer different
    # questions (is the work finished? / which task does this fresh session bind to?), and
    # sharing one read would put the terminality verdict behind a cache the caller could
    # forget to refresh. The window between them is covered by the terminal guard's own
    # call-time read, which is the one that must not be stale.
    cw = load_sibling("close-worker.py")
    task = cw.find_task(sid, cwd)
    if task is None:
        return None, (
            "no-task-anchor",
            f"session {sid}'s task anchor could not be resolved (absent or unreadable), so a "
            "fresh session could not be bound to its own work; refusing rather than starting "
            "an unanchored worker",
        )
    path, _fm, handed_off = task
    if handed_off:
        return None, (
            "task-handed-off",
            f"session {sid}'s task {os.path.basename(path)} has been handed off; a fresh "
            "session would be a second worker on a row it no longer owns",
        )
    name = os.path.splitext(os.path.basename(path))[0]
    # A newline survives double-quoting, so it would reach the launcher as a multi-line first
    # turn. Refusing is the only safe direction: the prompt is a command line, not prose.
    if "\n" in name or "\r" in name:
        return None, (
            "no-task-anchor",
            f"session {sid}'s task name carries a newline ({name!r}); a fresh prompt is one "
            "command line, so refusing rather than sending a malformed first turn",
        )
    return f"{TASK_FRESH_PROMPT_COMMAND} {name}", None


HOLDS_PATH = os.path.expanduser(
    os.environ.get("SUPERVISOR_SESSION_HOLDS", "~/.claude/state/session-holds.json")
)


def read_holds():
    """The operator's session holds, keyed on session id. `{}` on any read failure.

    Inlined rather than shelling out to session-holds.py: the plugin's scripts do not
    import each other, and a subprocess dependency on a plugin path is a fail-open.
    Reads are lock-free because the writer lands every change through `os.replace`.

    A missing or corrupt store reads as *nothing held*. That direction is the safe one
    here: inventing a hold would refuse a restart the operator asked for, while reading
    a real store as empty merely fails to honour a hold -- and this module's whole design
    is that every refusal is named rather than silent.
    """
    try:
        with open(HOLDS_PATH, encoding="utf-8") as handle:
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
# `session-holds.py` reads.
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


def hold_refusal(session_id):
    """The refusal a hold warrants for `session_id`, or `(None, None)` when free.

    Returns `(token, detail)`. A hold -- store entry OR a pane in the WezTerm Hold
    window -- returns `held-session`. ⚠️ A FAILED pane read returns a distinct
    `hold-unreadable` refusal rather than `(None, None)`, and that is the decision
    for THIS caller: a restart KILLS a process, so a broken transport must never be
    read as "not held" -- that is the direction that restarts a session the operator
    parked. `docs/pane-reads.md` prescribes *refuse non-zero, naming the transport*
    for a caller that already exits non-zero, which this one does on every refusal.
    """
    reason = held_reason(session_id)
    if reason is not None:
        return "held-session", (
            f"session {session_id} carries an operator hold ({reason}); only the "
            "operator releases it -- see the /supervisor:hold skill"
        )
    verdict = in_hold_window(session_id)
    if verdict is None:
        return "hold-unreadable", (
            f"the WezTerm pane list could not be read, so whether session "
            f"{session_id} sits in the operator's Hold window is unknown; refusing "
            "rather than restarting a session the operator may have parked"
        )
    if verdict:
        return "held-session", (
            f"session {session_id} sits in the operator's WezTerm Hold window; only "
            "the operator releases it -- see the /supervisor:hold skill"
        )
    return None, None
#: The manager registration `fleet-register.py` writes — `{subject, branch, vault}` keyed on
#: the session id. It is the one record that outlives the process: the registry entry
#: (`~/.claude/sessions/<pid>.json`) is deleted on death, this is not. Same override chain
#: `fleet-keeper.py` reads it through.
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
    os.environ.get("SUPERVISOR_SESSION_EXIT_DIR") or "~/.claude/state/session-exit"
)

#: How recent a pane line naming the session must be to count as "that session is running
#: or starting somewhere". Comfortably above the observer's 30 s heartbeat interval.
IN_FLIGHT_WINDOW = 600


def find_wezterm():
    """Absolute path of an executable `wezterm`, or `None`. `SUPERVISOR_WEZTERM` overrides."""
    override = os.environ.get("SUPERVISOR_WEZTERM")
    if override is not None:
        path = os.path.expanduser(override)
        return path if os.path.isfile(path) and os.access(path, os.X_OK) else None
    found = shutil.which("wezterm")
    if found:
        return os.path.abspath(found)
    for cand in WEZTERM_LOCATIONS:
        path = os.path.expanduser(cand)
        if os.path.isfile(path) and os.access(path, os.X_OK):
            return path
    return None


def unparseable_registry_entries(directory):
    """Names of `*.json` registry files that cannot be parsed, or `None` when unreadable.

    On the normal path a skipped file fails safe. On `--absent`, absence IS the licence, so a
    half-written file — possibly the very session, mid-rewrite — must never count as absence.
    """
    try:
        names = os.listdir(directory)
    except OSError:
        return None
    bad = []
    for name in names:
        if not name.endswith(".json"):
            continue
        try:
            with open(os.path.join(directory, name), encoding="utf-8") as fh:
                rec = json.load(fh)
        except (OSError, ValueError, RecursionError):
            bad.append(name)
            continue
        if not isinstance(rec, dict):
            bad.append(name)
    return bad


def recent_pane_for(sid, now=None, window=IN_FLIGHT_WINDOW):
    """`(pane file, line)` of a recent pane record naming `sid` with no end after it, or `None`.

    A resume through any OTHER path (`/supervisor:open`, `/supervisor:restart`, by hand) writes
    a `spawn` line before `claude` boots and registers itself, so for that window the registry
    check alone would pass and two copies would run. This closes it.
    """
    now = time.time() if now is None else now
    try:
        names = [n for n in os.listdir(SESSION_EXIT_DIR) if n.startswith("pane-") and n.endswith(".log")]
    except OSError:
        return None
    for name in names:
        last = None
        try:
            with open(os.path.join(SESSION_EXIT_DIR, name), encoding="utf-8", errors="replace") as fh:
                for line in fh:
                    if f"\tsession={sid}\t" in line:
                        last = line
        except OSError:
            continue
        if last is None:
            continue
        kind = next((f[5:] for f in last.split("\t") if f.startswith("kind=")), "")
        if kind not in ("spawn", "heartbeat"):
            continue
        try:
            stamp = datetime.datetime.strptime(last.split("\t", 1)[0], "%Y-%m-%dT%H:%M:%SZ")
        except ValueError:
            continue
        age = now - stamp.replace(tzinfo=datetime.timezone.utc).timestamp()
        if age <= window:
            return name, last.rstrip("\n")
    return None


def read_registration(sid):
    """The manager registration for `sid`, or `None` when absent or unreadable."""
    if not sid or any(ch in sid for ch in ("/", "\\", "\x00")) or sid in (".", ".."):
        return None
    try:
        with open(os.path.join(WORKER_MANAGER_DIR, f"{sid}.json"), encoding="utf-8") as fh:
            rec = json.load(fh)
    except (OSError, ValueError):
        return None
    return rec if isinstance(rec, dict) else None


def task_terminal_refusal(sid, cwd):
    """`(token, detail)` when this session's anchored task is already finished, else `None`.

    Every resume leg starts from "the process is gone", never from "the work is done", so a
    reaped worker whose task reads `completed` is handed a spawn slot again and the close is
    undone — measured 2026-11-11: session 2e540d65 was closed at 07:18:34Z and its id was live
    again at 07:33:55Z. The status is read from disk **here, at resume time**, not from a
    census or digest taken earlier in the round: a task that flips between the candidate
    enumeration and this call must be refused, and a snapshot read would start it.

    The terminal set and the task lookup are `close-worker.py`'s, not a second copy — the
    close side and the resume side have to agree on what "finished" means, or the two drift
    and a task the close refuses to reap is a task the resume happily restarts.

    `(None, None)` is returned in three cases, and only the middle one is an oversight risk:
      * no task anchor — a manager, or a worker that never entered its task. Refusing here
        would stop every manager resume.
      * handed off — the session no longer owns the task; terminality is the successor's.
      * `task-not-terminal` — the ordinary case, the resume may proceed.
    """
    cw = load_sibling("close-worker.py")
    task = cw.find_task(sid, cwd)
    if task is None:
        return None, None
    path, fm, handed_off = task
    if handed_off:
        return None, None
    if cw.task_verdict(task, cw.defer_date.as_now()) is not None:
        return None, None
    status = (fm.get("status") or "").strip()
    defer = fm.get("defer_date")
    return (
        "task-terminal",
        f"session {sid} · {os.path.basename(path)} is status {status or '(none)'!r} with "
        f"defer_date {defer or '(unset)'!r}; its work is finished, so resuming would "
        "restart a session for a closed task and undo the close",
    )


# Registrations are written by three sites that do not validate against the configured vault
# names — `fleet-register.py` defaults `--vault` to the cwd's basename, `docs/subject-resolution.md`
# § Recording lowercases whatever it is handed, and state files written before 2026-09-23 may
# carry a display-case name. Measured 2026-11-18: 42 of 198 live registrations carried a value
# that was not a configured name, and an exact-name lookup refused every one of them.
LEGACY_VAULT_ALIASES = {
    "personal": "private-personal",
    "brogrammers": "seibert-brogrammers",
}


def resolve_registered_vault(vault_name, configs):
    """Resolve a registration's `vault` value to a configured vault dict, or `None`.

    First match wins: exact configured name; a path-shaped value whose directory is a
    configured vault's path; a case-insensitive name match; the legacy alias table. A value
    matching none of these returns `None` rather than guessing — resuming a manager into the
    wrong vault is worse than refusing it.
    """
    if not vault_name or not isinstance(configs, list):
        return None
    named = {str(v.get("name") or "").strip(): v for v in configs if isinstance(v, dict)}
    if vault_name in named:
        return named[vault_name]
    if vault_name.startswith(("/", "~")):
        wanted = os.path.realpath(os.path.expanduser(vault_name))
        for vault in named.values():
            path = str(vault.get("path") or "").strip()
            if not path:
                continue
            candidate = os.path.expanduser(path)
            try:
                if os.path.samefile(candidate, wanted):
                    return vault
            except OSError:
                if os.path.realpath(candidate) == wanted:
                    return vault
        return None
    folded = vault_name.casefold()
    insensitive = [v for name, v in named.items() if name.casefold() == folded]
    if len(insensitive) == 1:
        return insensitive[0]
    if insensitive:
        return None  # two configured names differ only by case: ambiguous, never guess
    alias = LEGACY_VAULT_ALIASES.get(folded)
    return named.get(alias) if alias else None




def print_manager_arming(resume_prompt, changed):
    """Report how a resumed manager's loop will be armed — or that it will not.

    An unresolved subject resumes on the `/color` fallback, so the report must say the
    loop is NOT armed. Claiming it was contradicts the stderr warning that precedes the
    spawn and talks the operator out of the hand re-arm the session actually needs
    (measured 2026-11-19, review round 3 on claude-supervisor#1011).
    """
    if resume_prompt:
        print(
            "   ↪ manager: its loop was ARMED by the resume prompt "
            f"(`{resume_prompt}`) — do NOT type a second re-arm. Tell it what changed: "
            f"{describe_changed(changed)}"
        )
        return
    print(
        "   ↪ manager: its loop was NOT armed (subject unresolved) — re-arm it by "
        "hand (`/supervisor:goal-loop <subject>` or "
        "`/supervisor:topic-loop <subject>`). Tell it what changed: "
        f"{describe_changed(changed)}"
    )




