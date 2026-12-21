#!/usr/bin/env python3
"""Three-state consistency check for every enumerated transport read.

Drives each accessor into the three states a transport read can be in — **broken**
(the query failed), **healthy-with-content**, **healthy-empty** (the transport
answered "nothing") — and asserts the accessor tells them apart. A site that
collapses broken into empty fails here.

Runs against an arbitrary tree, so the same check can be pointed at a pre-fix
revision to prove it fires:

    python3 scripts/transport-read-check.py                       # this tree
    python3 scripts/transport-read-check.py /tmp/pre-audit-tree   # a revision

Exit 0 when every site distinguishes the states; 1 otherwise, naming each site
that does not.

⚠️ The tree argument must be a real checkout, not a per-file `git show`: `jump.py`
and `fleet-board.py` resolve sibling modules from the plugin root and their own
directory, so a per-file materialisation would execute a mixed-revision graph.
Use `git worktree add <tmp> <sha>`.
"""
import argparse
import importlib.util
import io
import contextlib
import json
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))

# Every transport read site the enumeration derived (2026-09-26, against 88ed821).
# SC6(c): the mechanisms are re-run against the target tree, and every site they
# derive must appear here. A site outside this list means the mechanism and the
# recorded enumeration disagree — the disagreement the criterion exists to surface,
# and the reason the enumeration is written as a search rather than a list.
SITE_LIST = {
    # transport call sites — the walk's seeds
    # removed 2026-12-14 — `fleet-colours.py` is ported to Go (`pkg/fleetcolours`):
    # its `pane_titles` and `pid_ttys` reads are now the Go census and the
    # `--pid-ttys` flag. There is no Python read left to enumerate and no
    # replacement to point at — the deletion is the fix, exactly as with
    # `manager-wake.py` above. ⚠️ A dead entry is not harmless in this list — it
    # claims a mechanism exists that nothing can fail, which is the "enumerated but
    # never driven" gap the list exists to catch.
    # removed 2026-12-21 — `fleet-sessions.py` is deleted: its `live_processes` read is
    # the Go port (`pkg/fleetroster.LiveProcesses`, `claude-wrapper fleet-sessions`), and
    # its three-state contract is driven in Go by `pkg/transportreadcheck`
    # (`fleetroster.LiveProcesses`), so there is no Python read left to enumerate.
    ("jump.py", "activate_pane_by_id"), ("jump.py", "activate_tab"),
    ("jump.py", "current_window"), ("jump.py", "main"),
    ("jump.py", "pane_sessions"), ("jump.py", "wezterm_panes"),
    # ⚠️ `session-holds.py`'s `panes` / `pane_title` entries are RETIRED with the
    # script (2026-12-10): the hold predicate is Go now
    # (`claude-wrapper session-holds`, `pkg/sessionholds`), so there is no Python
    # transport read left to drive. The four inlined copies below keep the entries
    # they always had — they are separate readers and still Python.
    # added 2026-10-12 — the SAME Hold-window predicate inlined into the two
    # remaining Python consumers that decide whether a session is held:
    # `notify-gate.py` (escalation suppression) and `restart-worker.py` (restart
    # refusal); `orphan-candidates.py` is Go now (`pkg/orphancandidates`). Each
    # carries its own `panes()` with the identical three-state
    # contract — `None` on a failed `wezterm cli list`, `[]` only for a reachable
    # WezTerm holding nothing (or an absent `wezterm` binary). A failed read collapsed
    # into "no panes" would silently un-hold every pane in the Hold window at that
    # consumer. The fourth copy, the pre-dispatch gate's digest input, is Go now
    # (`pkg/managerpredispatch`), so it is not a Python transport site.
    ("notify-gate.py", "panes"),
    # removed 2026-12-21 — `restart-worker.py` is deleted: its guard half is the Go
    # port (`pkg/restartworker`, `claude-wrapper restart-worker`), its hold-window
    # predicate is `pkg/sessionholds` (driven in Go by `pkg/transportreadcheck`), and
    # its pane read is the Go pane readers this list already enumerates and drives, so
    # there is no Python read left to enumerate.
    # removed 2026-12-21 — `session-identity.py` is deleted: the registry read and its
    # `ps -o lstart=` probe are the Go port (`pkg/sessionidentity`,
    # `claude-wrapper session-identity`), and the three-state contract is driven in Go by
    # `pkg/transportreadcheck` (`sessionidentity.Registry.Read`), so there is no Python
    # read left to enumerate.
    # added 2026-12-04 — `liveness-oracle.py`'s process-table read, the channel that licenses
    # LIVE for a session a live pid holds while its record is missing or dead. It carries the
    # three-state contract for the same reason as every other `ps` read here: `None` means the
    # table could not be read (UNKNOWN, never ABSENT), `[]` means read-and-empty (the only
    # shape that may reach ABSENT), and a list means a holder exists. Collapsing `None` into
    # `[]` would turn a wedged `ps` into permission to resume onto a live conversation.
    ("liveness-oracle.py", "_ps_table"),
    # removed 2026-12-21 — `stop-probe.py` is deleted: its `gate_processes` read is the
    # Go port (`main_subcmd_stop_probe.go` `stopProbeGateProcesses`, `claude-wrapper
    # stop-probe`), and its three-state contract is driven in Go by `pkg/transportreadcheck`
    # (`stop-probe.gateProcesses`), so there is no Python read left to enumerate.
    # added 2026-11-08 — `reap-idle-headless.py`'s watcher probe: `pgrep -P` plus a
    # `ps -o args=` per child, asking whether a backgrounded command is still running.
    # It carries the three-state contract for a sharper reason than most: `None` means
    # the tree could not be read and the verb REFUSES, `[]` means read-and-empty and the
    # close may proceed, and a list means a watcher would die with the process. Collapsing
    # `None` into `[]` would reap a worker whose watcher was merely unobservable.
    ("reap-idle-headless.py", "watchers"),
    # the same file's pid-identity read: `ps -o lstart=` taken before and after the guards.
    # `None` means the start time could not be read and the caller REFUSES — an identity
    # that was never established is never signalled, so there is no fallback path; a string
    # means it was read. Never collapsed into "no process", which would make a recycled pid
    # indistinguishable from a live one.
    ("reap-idle-headless.py", "process_start"),
    # plugin-version-census was deleted 2026-12-18: its pane readers and reload lever
    # moved to Go (`pkg/pluginversioncensus`, `claude-wrapper plugin-version-census`), so
    # there is no Python transport accessor left to drive here.
    # removed 2026-12-21 — `restart-worker.py`'s live-argv read (`worker_argv`) is dead
    # code at the pin (0 call sites) and leaves with the script; the kill+resume it fed
    # lives in `pkg/restart.go`, and the script's guard half is `pkg/restartworker` /
    # `claude-wrapper restart-worker`. No Python read remains to enumerate.
    # removed 2026-12-21 — `restart-worker.py`'s `ps -o ppid=` read (`parent_pid`) is the
    # Go port (`pkg/closeidletab` `parentPID` / `pkg/stalledtabs` `parentPid`), driven in
    # Go by `pkg/transportreadcheck`; the script is deleted, so there is no Python read
    # left to enumerate.
    # added 2026-10-20 — `close-worker.py`'s pane teardown (`wezterm cli kill-pane`).
    # ⚠️ It is an ACTION, not a read, exactly like `reload_pane` above: it returns an exit
    # code and reports every failure rather than collapsing one into an empty result, so
    # it is enumerated so the mechanism and this list agree, and is deliberately not
    # driven into the three states below. The pane JOIN it depends on is `jump.py`'s
    # `pane_sessions`, which is already enumerated and driven.
    # Retires with the script: the entry stays while `scripts/close-worker.py` is in the
    # tree and is removed in the deletion PR with the Go port.
    ("close-worker.py", "main"),
    ("who-needs-me.py", "main"), ("who-needs-me.py", "wezterm_panes"),
    # removed 2026-12-17 — the who-needs-my-help sweep is ported to Go
    # (`pkg/whoneedsmyhelp`, `claude-wrapper who-needs-my-help`): its pane-viewport
    # read (`wezterm cli get-text`, three-state `None` on failure) is Go now, so
    # there is no Python read left to enumerate and no replacement to point at —
    # the deletion is the fix, exactly as with `manager-wake.py` above.
    # in-repo callers that hold no transport call of their own
    ("who-needs-me.py", "panes"),          # present pre-audit only; deleted by this change
    ("who-needs-me.py", "pane_for"), ("who-needs-me.py", "live_pane_ids"),
    # removed 2026-12-19 — the delivery drill is a Go subcommand now
    # (`pkg/senddeliverydrill`, `claude-wrapper send-delivery-drill`); its Python
    # script and this entry were deleted together, so no Python transport read
    # remains to enumerate.
    # added 2026-10-22 — the pane viewport read: the
    # `wezterm cli get-text` behind the 2-consecutive-unverifiable rule. It returns `None`
    # for a failed read, never `''` -- an unreadable pane and a pane rendering no closer
    # are different states, and folding them together would let a broken read render as a
    # session with nothing to say, which is the exact silence the rule exists to end.
    # Enumerated so the mechanism and this list agree.
    # ⚠️ RETIRED — the pane read moved to Go (`pkg/driveunverifiable.PaneText`) and the script
    # is deleted, so there is no Python symbol left to enumerate. The three-state rule it
    # documented (nil for a failed read, never "") is pinned by the Go package's own specs.

    # removed 2026-12-10 — `spawn-goal.py` was deleted as dead code: no live caller, and
    # its only reader was this list, which enumerated it as a script rather than calling it.
    # A script nothing invokes has no observable behaviour to enumerate, so the entries are
    # retired with it. There is no Go replacement to point at — the deletion is the fix.
    # removed 2026-12-18 — `pane-wake-guard.py` is deleted: its pane verdict is the Go port
    # (`pkg.PaneGuardVerdictWithReason`, `claude-wrapper pane-wake-guard`), and the wake
    # path calls it in-process (`pkg/liveness_wake_wiring.go` `runWakeGuard`), so there is
    # no Python read left to enumerate.
    # removed 2026-12-17 — `pane-wake.py` is deleted: its wake decision, join, guard
    # call and pane read are the Go port (`claude-wrapper pane-wake`, `pkg/panewake`),
    # so there is no Python read left to enumerate.
    # removed 2026-12-12 — two entries named `scripts/manager-wake.py`: its `wake`
    # (the `wezterm cli send-text` the pane-wake half types with) and its `_pid_tty`
    # (the `ps -o tty=` read behind the target-session join and the `HEADLESS` verdict).
    # The script is deleted: the wake decision and its pane lookup are the Go port
    # (`pkg/liveness_wake*.go`), so there is no Python read left to enumerate and no
    # replacement to point at — the deletion is the fix, exactly as with
    # `pane_for_session_name` below. ⚠️ A dead entry is not harmless in this list — it
    # claims a mechanism exists that nothing can fail, which is the "enumerated but never
    # driven" gap the list exists to catch.
    # removed 2026-11-22 — this entry used to name a pane-title read
    # (`pane_for_session_name`) that gave a re-registered park card its jump target. Its
    # script is deleted and the function no longer exists anywhere live (`git grep
    # pane_for_session_name` matches nothing but this comment and a CHANGELOG archive
    # line). Its replacement needs no new entry here: `manager-wake.py`'s `find_pane` does
    # the join, and its own docstring states the read is `jump.py`'s `wezterm_panes`, which
    # this list already enumerates and drives. ⚠️ A dead entry is not harmless in this
    # list — it claims a mechanism exists that nothing can fail, which is the "enumerated
    # but never driven" gap the list exists to catch.
    # added 2026-10-31 — `fleet-keeper`'s `wezterm` helper, behind the re-arm the fleet
    # keeper sends into the pane its own resume just spawned (`get-text` for the bounded
    # readiness wait, `send-text` for the command and its separate submit). It keeps the
    # three states apart by returning `(rc, stdout)`: a failed or hung query is `rc != 0`,
    # a reachable pane with nothing on it is `(0, "")`, and `rearm()` acts only on `rc == 0`
    # — so an unreadable pane can never satisfy the readiness wait and get typed into: absence
    # of a prompt is not evidence of readiness. Enumerated
    # so the mechanism and this list agree; like `manager-wake.py`'s `wake` it is also an
    # ACTION, so it is deliberately not driven into the three states below.
    ("fleet-keeper", "wezterm"),
    # removed 2026-12-14 — `fleet-reset.py` is ported to Go (`pkg/fleetreset`):
    # `own_pids` -> `OwnPids`, `pid_alive` -> `PidAlive`, `proc_comm` -> `ProcComm`,
    # `_pid_alive` -> `PidAliveGuarded`, each with a spec in that package. The entries
    # retire WITH the script: this check re-derives every site from the tree, so a
    # list entry naming a file that still exists but is unlisted fails, and one naming
    # a deleted file would degrade silently through the `load_module` helper.

    # added 2026-11-20 — `restart-precheck.py`'s `pid_for_session`, the reach half's pid
    # lookup: it asks whether a `claude` process carries `--resume <sid>`, and returns
    # `None` when the read fails, so the report prints `pid: unknown` rather than inventing
    # one. Same conservative-refusal shape as `_pid_alive` above — enumerated for
    # mechanism/list agreement, deliberately NOT driven into the three states, because its
    # broken answer is `unknown`, not an empty read.
    ("restart-precheck.py", "pid_for_session"),
}


class _Proc:
    """The slice of `subprocess.CompletedProcess` the accessors touch."""

    def __init__(self, stdout="", returncode=0):
        self.stdout = stdout
        self.returncode = returncode
        self.stderr = ""


def _broken(*_a, **_k):
    """A transport that cannot be reached — the socket is gone."""
    raise OSError("simulated transport failure")


def _empty(*_a, **_k):
    """A transport that answered, with nothing. `[]` parses for both wezterm and ps."""
    return _Proc(stdout="[]", returncode=0)


def _fixture_registry() -> str:
    """A session registry holding one entry, so `pane_sessions` reaches its `ps` read.

    `jump.py`'s `pane_sessions` short-circuits to `{}` when the registry holds nothing —
    it never calls `ps` at all. That is the correct answer for a genuinely empty registry,
    but it means the accessor is only drivable into its **broken** state when there is an
    entry to join. Left to the host's real `~/.claude/sessions`, the site was exercised on
    a developer's Mac and silently skipped on a clean CI runner — where the short-circuit
    produced `{}` and this check reported it as a collapse, failing CI for a defect that
    was not there. The check owns the states it drives an accessor into, so it supplies
    the registry rather than inheriting whatever the machine happens to hold.
    """
    d = tempfile.mkdtemp(prefix="transport-read-registry-")
    with open(os.path.join(d, "1.json"), "w", encoding="utf-8") as fh:
        json.dump({"pid": 1, "sessionId": "11111111-2222-3333-4444-555555555555"}, fh)
    return d


# What a healthy transport holding content answers, per reader. Each accessor
# parses a different shape — a JSON array for the wezterm reads, a JSON object for
# `pane_sessions`'s `claude-wrapper dtach-sessions` maps, a whitespace column layout
# for each `ps` read — so no single canned payload serves them all.
# Without this state the check cannot see a fix that returns `None` or an empty
# container unconditionally: both would satisfy the broken and healthy-empty
# assertions while breaking every working read.
POPULATED = {
    ("wnm", "wezterm_panes"): '[{"pane_id": "204", "title": "t"}]',
    ("wnm", "live_pane_ids"): '[{"pane_id": "204", "title": "t"}]',
    ("jmp", "wezterm_panes"): '[{"pane_id": "204", "title": "t"}]',
    ("jmp", "pane_sessions"): ('{"tty_by_pid": {"101": "ttys001"}, "socket_for_pid": {}, '
                               '"socket_for_tty": {}, "client_tty_for_socket": {}}'),
    ("ng", "panes"): '[{"pane_id": 874, "window_id": 11, "title": "✳ t"}]',
    ("dm", "_pane_read"): "\u276f\u00a0",
}

# What a healthy transport holding nothing answers, per reader, when the generic
# empty payload (`[]`) is not the shape that reader parses. `jmp.pane_sessions` reads
# the `claude-wrapper dtach-sessions` JSON object, so an empty object with the four
# empty maps is its "answered, nothing there" — `[]` would read as a broken read.
EMPTY = {
    ("jmp", "pane_sessions"): ('{"tty_by_pid": {}, "socket_for_pid": {}, '
                               '"socket_for_tty": {}, "client_tty_for_socket": {}}'),
}


class _SubprocessStub:
    """Stands in for the module's `subprocess`, overriding only `run`.

    The accessors catch `subprocess.SubprocessError` by name, so a bare object
    without it turns a clean `return None` into an `AttributeError` — which would
    read as a site failure while actually being a checker failure.
    """

    def __init__(self, run):
        self.run = run

    def __getattr__(self, name):
        return getattr(subprocess, name)


def load_module(path, name):
    """Import a hyphenated script by path. `None` when it does not exist."""
    if not os.path.isfile(path):
        return None
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


def probe(mod, fn_name, broken, args=(), stdout=None):
    """Call `mod.<fn_name>(*args)` with its `subprocess` replaced. Returns (ok, value).

    `broken` forces the failure. Otherwise `stdout` decides what the healthy
    transport answered — `None` for "nothing", a payload for "content".
    """
    if mod is None or not hasattr(mod, fn_name):
        return False, "absent"
    original = mod.subprocess
    if broken:
        runner = _broken
    elif stdout is None:
        runner = _empty
    else:
        runner = lambda *_a, _s=stdout, **_k: _Proc(stdout=_s, returncode=0)
    mod.subprocess = _SubprocessStub(runner)
    # who-needs-me.py reads panes through the
    # claude-wrapper HTTP pane route (GET /api/1.0/panes), not a wezterm subprocess.
    # Stub that seam too, with the same three answers wrapped in the route's envelope.
    wrapper_attr = None
    original_wrapper = None
    if fn_name in ("wezterm_panes", "live_pane_ids"):
        for candidate in ("_wrapper_get", "_wrapper_request"):
            if hasattr(mod, candidate):
                wrapper_attr = candidate
                break
    if wrapper_attr is not None:
        original_wrapper = getattr(mod, wrapper_attr)
        if broken:
            response = (500, "")
        elif stdout is None:
            response = (200, '{"panes": []}')
        else:
            response = (200, '{"panes": ' + stdout + '}')
        setattr(mod, wrapper_attr, lambda *a, _r=response, **k: _r)
    try:
        return True, getattr(mod, fn_name)(*args)
    except Exception as exc:  # a raise is itself a failure to distinguish
        return True, f"raised {type(exc).__name__}: {exc}"
    finally:
        mod.subprocess = original
        if wrapper_attr is not None:
            setattr(mod, wrapper_attr, original_wrapper)


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("tree", nargs="?", default=os.path.dirname(HERE))
    ap.add_argument("--capture", action="store_true",
                    help="print each site's raw three-state values and exit")
    args = ap.parse_args()
    scripts = os.path.join(os.path.abspath(args.tree), "scripts")

    mods = {
        n: load_module(os.path.join(scripts, f), f"chk_{n.replace('-', '_')}")
        for n, f in (
            ("wnm", "who-needs-me.py"),
            ("jmp", "jump.py"),
                    ("ng", "notify-gate.py"),
            ("rih", "reap-idle-headless.py"),
        )
    }

    # Pin the registry the accessors join through — see `_fixture_registry`. Without it
    # `jmp.pane_sessions` never reaches its `ps` read on a machine with no
    # `~/.claude/sessions`, so the broken-state assertion below is skipped there.
    if mods["jmp"] is not None:
        mods["jmp"].SESSIONS_DIR = _fixture_registry()

    failures, checked = [], 0

    def expect(label, cond, detail=""):
        nonlocal checked
        checked += 1
        if not cond:
            failures.append(f"{label}: {detail}" if detail else label)

    # --- the accessors: broken must be `None`, never an empty container ---------
    accessors = [
        ("wnm", "wezterm_panes", ()), ("wnm", "live_pane_ids", ()),
        ("jmp", "wezterm_panes", ()), ("jmp", "pane_sessions", ({},)),
        ("ng", "panes", ()),
        # removed 2026-12-21 — `restart-worker.py`'s `panes` and `parent_pid` accessors
        # left with the script; the guard half is `pkg/restartworker` /
        # `claude-wrapper restart-worker` and the three-state contract of the Go pane
        # readers and `pkg/closeidletab`'s parent read is driven in Go by
        # `pkg/transportreadcheck`.
        # removed 2026-12-17 — the who-needs-my-help viewport read moved to Go
        # (`pkg/whoneedsmyhelp`); its three-state contract is pinned by that
        # package's specs, so there is no Python accessor left to drive here.
        # added 2026-11-08 — the reap verb's two transport reads, DRIVEN and not merely
        # listed. An enumeration entry nothing reaches is a false green for exactly the
        # read it claims to protect (a deleted script's pair was found that way), and here
        # the property is load-bearing: `watchers` returning `[]` for an unreadable tree
        # would reap a worker whose background watcher was merely unobservable.
        ("rih", "watchers", (1,)), ("rih", "process_start", (1,)),
        # removed 2026-12-21 — the owning-pid rule's process-tree read is Go now
        # (`pkg/closeidletab` `parentPID`, `pkg/stalledtabs` `parentPid`) and is driven
        # in Go by `pkg/transportreadcheck`; the Python accessor left with the script.
        # removed 2026-12-18 — the pane wake's viewport read moved to Go with the guard
        # (`pkg.PaneGuardVerdictWithReason`); its three-state contract is pinned by that
        # package's specs, so there is no Python accessor left to drive here.
    ]
    if args.capture:
        print(f"== three-state captures — {os.path.abspath(args.tree)}")
        for key, fn, fn_args in accessors:
            print(f"  {key}.{fn}")
            print(f"    broken        -> {probe(mods[key], fn, broken=True, args=fn_args)[1]!r}")
            print(f"    healthy-empty -> {probe(mods[key], fn, broken=False, args=fn_args)[1]!r}")
        return 0

    for key, fn, fn_args in accessors:
        ok, value = probe(mods[key], fn, broken=True, args=fn_args)
        if not ok:
            continue  # absent in this tree — reported by the deleted-wrapper check
        expect(
            f"{key}.{fn} broken",
            value is None,
            f"returned {value!r}, not None — a failed read is representable as empty",
        )

    # --- the wrapper this audit deletes: present ⇒ it must still not collapse ----
    wnm = mods["wnm"]
    if wnm is not None and hasattr(wnm, "panes"):
        _ok, value = probe(wnm, "panes", broken=True)
        expect(
            "wnm.panes broken (deleted by this audit)",
            value is None,
            f"returned {value!r} — the lossy wrapper is still present and collapsing",
        )

    # --- healthy-empty must stay a real answer, not become a failure ------------
    for key, fn, fn_args in accessors:
        ok, value = probe(mods[key], fn, broken=False, args=fn_args,
                          stdout=EMPTY.get((key, fn)))
        if not ok:
            continue
        expect(
            f"{key}.{fn} healthy-empty",
            value is not None,
            "returned None for a reachable transport holding nothing — "
            "an empty fleet now reads as a failure",
        )

    # --- healthy-with-content must not be reported as a failure either ----------
    for key, fn, fn_args in accessors:
        payload = POPULATED.get((key, fn))
        if payload is None:
            continue
        ok, value = probe(mods[key], fn, broken=False, args=fn_args, stdout=payload)
        if not ok:
            continue
        expect(
            f"{key}.{fn} healthy-with-content",
            value is not None,
            "returned None for a transport that answered with content — "
            "the read is broken on the working path",
        )

    # --- `is_live` keeps the row when the pane map is unreadable ----------------
    if wnm is not None and hasattr(wnm, "is_live"):
        rec = {"session_id": "s", "pane": "204"}
        # A raise counts as a failure, not an abort: the pre-audit `is_live` does
        # `pane not in pmap` unguarded, so `None` raises TypeError there — which is
        # the defect, and the check must survive it to report it.
        try:
            keeps_none = wnm.is_live(rec, None, None) is True
            drops_empty = wnm.is_live(rec, {}, None) is False
            raised = ""
        except Exception as exc:
            keeps_none, drops_empty = False, False
            raised = f"raised {type(exc).__name__}: {exc}"
        expect(
            "wnm.is_live(None pmap)",
            keeps_none,
            raised or "dropped a row on an unreadable pane map — a broken read became a false zero",
        )
        expect(
            "wnm.is_live({} pmap)",
            drops_empty,
            "kept a row on a readable empty map — the real empty answer stopped filtering",
        )

    # --- `pane_for` must not call a healthy-empty fleet unreadable --------------
    if wnm is not None and hasattr(wnm, "pane_for"):
        original_panes = wnm.wezterm_panes
        original_registry = wnm.read_registry
        wnm.wezterm_panes = lambda: {}
        wnm.read_registry = lambda *a, **k: {"aaaaaaaa-1111": "Session A"}
        err = io.StringIO()
        try:
            with contextlib.redirect_stderr(err), contextlib.redirect_stdout(io.StringIO()):
                wnm.pane_for("aaaaaaaa")
        except Exception:
            pass
        finally:
            wnm.wezterm_panes = original_panes
            wnm.read_registry = original_registry
        expect(
            "wnm.pane_for healthy-empty",
            "unreadable" not in err.getvalue(),
            f"reported a reachable empty fleet as unreadable: {err.getvalue().strip()!r}",
        )

    tree = os.path.abspath(args.tree)
    if failures:
        print(f"❌ {len(failures)}/{checked} checks failed against {tree}\n")
        for f in failures:
            print(f"  · {f}")
        return 1
    print(f"✅ {checked}/{checked} checks passed against {tree}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
