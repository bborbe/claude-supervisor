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
    ("fleet-colours.py", "pane_titles"), ("fleet-colours.py", "pid_ttys"),
    ("fleet-sessions.py", "live_processes"), ("jump-link.py", "pane_title"),
    ("jump.py", "activate_pane_by_id"), ("jump.py", "activate_tab"),
    ("jump.py", "current_window"), ("jump.py", "main"),
    ("jump.py", "pane_sessions"), ("jump.py", "wezterm_panes"),
    # ⚠️ As of 2026-10-12 `pane_title` is a CALLER here, not the transport call: the
    # `wezterm cli list` read moved into `panes()`, which the walk derives as the seed.
    # It keeps the three-state contract — `None` on a failed query, `[]` only for a
    # reachable WezTerm holding nothing — because the Hold-window predicate joins
    # through it, and a failed read collapsed into "no panes" would silently un-hold
    # every pane in the Hold window. `pane_title` stays listed for the closure, the
    # same way every other caller is.
    ("session-holds.py", "panes"), ("session-holds.py", "pane_title"),
    # added 2026-10-12 — the SAME Hold-window predicate inlined into the four
    # consumers that decide whether a session is held: `manager-predispatch.py`
    # (digest input), `notify-gate.py` (escalation suppression), `restart-worker.py`
    # (restart refusal) and `orphan-candidates.py` (candidate drop). Each carries its
    # own `panes()` with the identical three-state contract — `None` on a failed
    # `wezterm cli list`, `[]` only for a reachable WezTerm holding nothing (or an
    # absent `wezterm` binary). A failed read collapsed into "no panes" would silently
    # un-hold every pane in the Hold window at that consumer.
    ("manager-predispatch.py", "panes"), ("notify-gate.py", "panes"),
    ("restart-worker.py", "panes"), ("orphan-candidates.py", "panes"),
    # added 2026-10-05 — `open-items.py`'s pane-existence probe, the read half of the new
    # origin record. `classify` asks whether an entry's recorded raising pane still exists;
    # `live_panes` is that query, and it must keep the same three-state contract as every
    # other transport read: `None` when the query failed, `set()` for a reachable WezTerm
    # holding nothing.
    ("open-items.py", "live_panes"),
    # added 2026-10-01 — the pid-identity probe's `ps -o lstart=` read. It was the first
    # transport call `session-liveness.py` held: before the identity fix that file only globbed
    # the registry and called `os.kill`, neither of which shells out. ⚠️ **It moved with the
    # identity machinery** on 2026-10-08, when the registry read was extracted into
    # `session-identity.py` — the walk derives the site from that file now.
    ("session-identity.py", "_ps_starts"),
    # added 2026-12-04 — `session-liveness.py`'s process-table read, the channel that licenses
    # LIVE for a session a live pid holds while its record is missing or dead. It carries the
    # three-state contract for the same reason as every other `ps` read here: `None` means the
    # table could not be read (UNKNOWN, never ABSENT), `[]` means read-and-empty (the only
    # shape that may reach ABSENT), and a list means a holder exists. Collapsing `None` into
    # `[]` would turn a wedged `ps` into permission to resume onto a live conversation.
    ("session-liveness.py", "_ps_table"),
    ("stop-probe.py", "gate_processes"),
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
    # added 2026-10-07 — `plugin-version-census.py`, the fleet reading of which plugin
    # version each live session serves. Its two READS keep the three-state contract and are
    # driven below: `wezterm_panes` (the pane map the jump target is joined through) and
    # `_pid_ttys` (the `ps` half of that join). ⚠️ `_pid_ttys` shipped returning `{}` for a
    # failed query, which is the collapse this check exists to catch — caught here, on the
    # first run, in a script whose whole output is a count.
    # ⚠️ `reload_pane` is enumerated because it IS a transport call site (activate-pane /
    # get-text / send-text) and the mechanism derives it, but it is an ACTION, not a read:
    # it returns `{ok, why}` and names every failure, so it is deliberately not driven into
    # the three states below. It is listed here so the mechanism and this enumeration agree.
    ("plugin-version-census.py", "wezterm_panes"), ("plugin-version-census.py", "_pid_ttys"),
    ("plugin-version-census.py", "reload_pane"),
    # added 2026-10-10 — `restart-worker.py`'s live-argv read: the `--mcp-config` path the
    # worker was launched with, read before the kill because the registry carries no argv.
    # It returns `None` for a failed query, never an empty argv, and an unreadable argv can
    # only fall back to the load-path check, never turn a refusal into an accept.
    ("restart-worker.py", "worker_argv"),
    # added 2026-11-14 — `restart-worker.py`'s `ps -o ppid=` read, the half of the
    # owning-pid rule that walks the process tree to decide whether two entries claiming
    # one session id are a wrapper and its child. `None` means the parent could not be
    # read, and `is_ancestor` then answers False — which resolves nothing and leaves the
    # ambiguity a refusal, so the failure mode is a close that does not happen rather than
    # a close of the wrong process.
    ("restart-worker.py", "parent_pid"),
    # added 2026-10-20 — `close-worker.py`'s pane teardown (`wezterm cli kill-pane`).
    # ⚠️ It is an ACTION, not a read, exactly like `reload_pane` above: it returns an exit
    # code and reports every failure rather than collapsing one into an empty result, so
    # it is enumerated so the mechanism and this list agree, and is deliberately not
    # driven into the three states below. The pane JOIN it depends on is `jump.py`'s
    # `pane_sessions`, which is already enumerated and driven.
    ("close-worker.py", "main"),
    ("who-needs-me.py", "main"), ("who-needs-me.py", "wezterm_panes"),
    # added 2026-10-14 — `who-needs-my-help.py`'s pane-viewport read: the
    # `wezterm cli get-text` the two-channel gate detector needs, and the only
    # transport read in this repo that takes a pane's VISIBLE SCREEN rather than
    # its metadata. It returns `None` for a failed read, never `[]` — an unreadable
    # viewport cannot prove a pane holds no modal, so no caller may read it as "not
    # gated", which is why it is driven into the three states below rather than
    # merely listed.
    ("who-needs-my-help.py", "pane_lines"),
    # added 2026-10-16 — `manager-menu-footer.py`'s two reads: the pane map
    # (`wezterm_panes`, which joins a manager session's registry name to its pane) and the
    # pane viewport (`pane_lines`, the same `wezterm cli get-text` read the sibling takes,
    # kept as its own function because this file must not import a whole report). ⚠️ Both
    # return `None` for a failed read, never `{}` / `[]`: this instrument's entire output
    # is a COUNT of manager panes carrying a modal footer, so a collapsed read would print
    # `0 footers` from a mux socket that never answered — precisely the false green it
    # exists to prevent. Both are driven into the three states below rather than listed.
    ("manager-menu-footer.py", "wezterm_panes"), ("manager-menu-footer.py", "pane_lines"),
    # added 2026-11-06 — `session-exit-record.py`'s process-tree read, behind the observer's
    # session-id stamp. One `ps -Ao pid=,ppid=,comm=` snapshot per heartbeat, walked to the
    # pane's own `claude`. It returns `None` for a failed query, never `{}`: a `ps` that did
    # not answer cannot prove the pane holds no `claude`, and the caller then keeps the id it
    # already carries rather than reading the tree as empty. Driven into the three states
    # below.
    ("session-exit-record.py", "_process_table"),
    # in-repo callers that hold no transport call of their own
    ("who-needs-me.py", "panes"),          # present pre-audit only; deleted by this change
    ("who-needs-me.py", "pane_for"), ("who-needs-me.py", "live_pane_ids"),
    ("fleet-board.py", "collect_signals"),
    # added 2026-10-20 — `send-delivery-drill.py`, the reproduction harness for the
    # swallowed-submit defect. Its `wezterm` helper is the only transport call. The READS
    # built on it (`pane_text`, `composer`) return `None` for a failed read, never `''`:
    # an unreadable pane must never read as a clean composer, because a clean composer is
    # exactly the state the defect misreads as delivery. Enumerated so the mechanism and
    # this list agree.
    ("send-delivery-drill.py", "wezterm"),
    # added 2026-10-22 — `drive-unverifiable.py`'s pane viewport read: the
    # `wezterm cli get-text` behind the 2-consecutive-unverifiable rule. It returns `None`
    # for a failed read, never `''` -- an unreadable pane and a pane rendering no closer
    # are different states, and folding them together would let a broken read render as a
    # session with nothing to say, which is the exact silence the rule exists to end.
    # Enumerated so the mechanism and this list agree.
    ("drive-unverifiable.py", "pane_text"),
    # added 2026-10-22 — `spawn-goal.py`, the arm sequence the `goal_loop` spawn path
    # runs. `pane_text` is the `wezterm cli get-text` read behind the bounded
    # `Goal set:` wait, and it returns `None` for a failed read, never `''`: a dead mux
    # socket and a pane that has not printed yet are different states, and the whole
    # point of the wait is that absence of evidence is not evidence of arming. `send`
    # is an ACTION — it types into the pane and reports its own failure rather than
    # collapsing one into an empty result — so it is enumerated for the mechanism/list
    # agreement and, like `close-worker.py`'s `main`, deliberately not driven.
    ("spawn-goal.py", "pane_text"), ("spawn-goal.py", "send"),
    # added 2026-11-08 — the fleet-triage pane wake's two viewport reads (#692). `None` on a
    # failed `get-text`: the guard maps it to `error:unreadable` and the wake skips the pane,
    # so a failed read can never read as an empty, wakeable composer.
    ("pane-wake-guard.py", "read_pane"), ("pane-wake.py", "read_pane"),
    # added 2026-11-11 — `manager-wake.py`'s `wake`, the `wezterm cli send-text` the
    # pane-wake half of "Wire the Sweep Gate Verdict Into the Manager Wake" types with.
    # ⚠️ It is an ACTION, not a read: it reports its own failure and types nothing when
    # the guard refuses, so it is enumerated for mechanism/list agreement and
    # deliberately not driven into the three states. The pane list its join reads is
    # `jump.py`'s `wezterm_panes`, already enumerated and driven; the join itself runs from
    # the target session (registry -> pid -> tty) and names its miss rather than folding a
    # failed read into "no pane".
    ("manager-wake.py", "wake"),
    # added 2026-11-15 — `manager-wake.py`'s `_pid_tty`, the `ps -o tty=` read behind the
    # target-session pane join and the `HEADLESS` verdict. It keeps the three states apart:
    # `None` when `ps` failed, `""` when the pid holds no terminal, the tty name otherwise.
    # The split is load-bearing: `""` is what licenses `HEADLESS` and `None` is retried as
    # `tty-unreadable`, so a failed read can never excuse a missed wake as headless.
    ("manager-wake.py", "_pid_tty"),
    # removed 2026-11-22 — this entry used to name a pane-title read
    # (`pane_for_session_name`) that gave a re-registered park card its jump target. Its
    # script is deleted and the function no longer exists anywhere live (`git grep
    # pane_for_session_name` matches nothing but this comment and a CHANGELOG archive
    # line). Its replacement needs no new entry here: `manager-wake.py`'s `find_pane` does
    # the join, and its own docstring states the read is `jump.py`'s `wezterm_panes`, which
    # this list already enumerates and drives. ⚠️ A dead entry is not harmless in this
    # list — it claims a mechanism exists that nothing can fail, which is the "enumerated
    # but never driven" gap the list exists to catch.
    # added 2026-10-31 — `fleet-keeper.py`'s `wezterm` helper, behind the re-arm the fleet
    # keeper sends into the pane its own resume just spawned (`get-text` for the bounded
    # readiness wait, `send-text` for the command and its separate submit). It keeps the
    # three states apart by returning `(rc, stdout)`: a failed or hung query is `rc != 0`,
    # a reachable pane with nothing on it is `(0, "")`, and `rearm()` acts only on `rc == 0`
    # — so an unreadable pane can never satisfy the readiness wait and get typed into, which
    # is the same reason `spawn-goal.py`'s wait refuses to read absence as arming. Enumerated
    # so the mechanism and this list agree; like `spawn-goal.py`'s `send` it is also an
    # ACTION, so it is deliberately not driven into the three states below.
    ("fleet-keeper.py", "wezterm"),
    # added 2026-11-10 — `fleet-reset.py`'s three `ps` reads behind the stop leg. They are
    # PREDICATES, not read-and-render sites, and each fails CLOSED rather than empty:
    # `own_pids` protects this process and its parent even when the walk fails (so a broken
    # read can never shrink the protected set to nothing), `pid_alive` answers True when the
    # state cannot be read (so an entry is kept, never cleared over a process that may be
    # alive), and `proc_comm` answers '' (so the process-shape guard refuses to signal).
    # Enumerated for mechanism/list agreement; deliberately NOT driven into the three states,
    # because their broken answer is a conservative refusal and not an empty read — driving
    # them would assert `broken -> None`, which is the wrong contract for a fail-closed
    # predicate. Same shape as `restart-worker.py`'s `worker_argv` above.
    ("fleet-reset.py", "own_pids"), ("fleet-reset.py", "pid_alive"),
    ("fleet-reset.py", "proc_comm"),
    # added 2026-11-10 — `fleet-reset.py`'s `_pid_alive`, the strip guard's corroboration:
    # it asks whether the identity registry's recorded pid is still running, and answers
    # True when the read fails, so a task link is KEPT rather than stripped over a process
    # that may still be alive. Same fail-closed predicate shape as the three above —
    # enumerated for mechanism/list agreement, deliberately NOT driven into the three
    # states, because its broken answer is a conservative refusal, not an empty read.
    ("fleet-reset.py", "_pid_alive"),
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
# parses a different shape — a JSON array for the wezterm reads, a whitespace
# column layout for each `ps` read — so no single canned payload serves them all.
# Without this state the check cannot see a fix that returns `None` or an empty
# container unconditionally: both would satisfy the broken and healthy-empty
# assertions while breaking every working read.
POPULATED = {
    ("wnm", "wezterm_panes"): '[{"pane_id": "204", "title": "t"}]',
    ("wnm", "live_pane_ids"): '[{"pane_id": "204", "title": "t"}]',
    ("fc", "pane_titles"): '[{"pane_id": "204", "tty_name": "/dev/ttys001", "title": "t"}]',
    ("fc", "pid_ttys"): "101 /dev/ttys001 claude",
    ("jmp", "wezterm_panes"): '[{"pane_id": "204", "title": "t"}]',
    ("jmp", "pane_sessions"): "101 ttys001",
    ("fs", "live_processes"): "claude --settings {} --model m",
    ("sp", "gate_processes"): "101 00:01 sweep-gate",
    ("oi", "live_panes"): '[{"pane_id": "204", "title": "t"}]',
    ("pvc", "wezterm_panes"): '[{"pane_id": "204", "tty_name": "/dev/ttys001"}]',
    ("pvc", "_pid_ttys"): "101 ttys001",
    ("sh", "panes"): '[{"pane_id": 874, "window_id": 11, "title": "✳ t"}]',
    ("mp", "panes"): '[{"pane_id": 874, "window_id": 11, "title": "✳ t"}]',
    ("ng", "panes"): '[{"pane_id": 874, "window_id": 11, "title": "✳ t"}]',
    ("rw", "panes"): '[{"pane_id": 874, "window_id": 11, "title": "✳ t"}]',
    ("oc", "panes"): '[{"pane_id": 874, "window_id": 11, "title": "✳ t"}]',
    ("mmf", "wezterm_panes"): '[{"pane_id": "204", "title": "t"}]',
    ("mmf", "pane_lines"): "context\nEnter to select",
    ("sg", "pane_text"): "  ⎿  Goal set: Task \"t\" is finished.",
    ("ser", "_process_table"): "101 1 claude",
    ("pwg", "read_pane"): "\u276f\u00a0",
    ("pw", "read_pane"): "\u276f\u00a0",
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
    try:
        return True, getattr(mod, fn_name)(*args)
    except Exception as exc:  # a raise is itself a failure to distinguish
        return True, f"raised {type(exc).__name__}: {exc}"
    finally:
        mod.subprocess = original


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
            ("fc", "fleet-colours.py"),
            ("jmp", "jump.py"),
            ("fs", "fleet-sessions.py"),
            ("sp", "stop-probe.py"),
            ("oi", "open-items.py"),
            ("pvc", "plugin-version-census.py"),
            ("sh", "session-holds.py"),
            ("mp", "manager-predispatch.py"),
            ("ng", "notify-gate.py"),
            ("rw", "restart-worker.py"),
            ("oc", "orphan-candidates.py"),
            ("wnmh", "who-needs-my-help.py"),
            ("mmf", "manager-menu-footer.py"),
            ("sg", "spawn-goal.py"),
            ("ser", "session-exit-record.py"),
            ("rih", "reap-idle-headless.py"),
            ("pwg", "pane-wake-guard.py"),
            ("pw", "pane-wake.py"),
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
        ("fc", "pane_titles", ()), ("fc", "pid_ttys", ()),
        ("jmp", "wezterm_panes", ()), ("jmp", "pane_sessions", ({},)),
        ("fs", "live_processes", ()), ("sp", "gate_processes", ()),
        ("oi", "live_panes", ()),
        ("pvc", "wezterm_panes", ()), ("pvc", "_pid_ttys", ([1],)),
        ("sh", "panes", ()),
        ("mp", "panes", ()), ("ng", "panes", ()),
        ("rw", "panes", ()), ("oc", "panes", ()),
        # The viewport read takes a pane id; any id reaches the subprocess, and the
        # three states are what matter — broken must be `None`, and a reachable
        # transport answering with nothing must not become a failure.
        ("wnmh", "pane_lines", (1,)),
        # added 2026-10-16 — the two reads SITE_LIST promises to drive. ⚠️ They were
        # listed and NOT driven, so this check reported 41/41 while never exercising
        # the sites the change added: an enumeration entry nothing reaches is a false
        # green for exactly the read it claims to protect. Found by review.
        ("mmf", "wezterm_panes", ()), ("mmf", "pane_lines", (1,)),
        # added 2026-10-22 — the `goal_loop` arm sequence's viewport read. Driven for the
        # same reason as the pair above: an entry this loop never reaches is a false green
        # for exactly the read it claims to protect.
        ("sg", "pane_text", (1,)),
        # added 2026-11-06 — the observer's process-tree read, driven like `pvc._pid_ttys`.
        ("ser", "_process_table", ()),
        # added 2026-11-08 — the reap verb's two transport reads, DRIVEN and not merely
        # listed. An enumeration entry nothing reaches is a false green for exactly the
        # read it claims to protect (the `mmf` pair above was found that way), and here
        # the property is load-bearing: `watchers` returning `[]` for an unreadable tree
        # would reap a worker whose background watcher was merely unobservable.
        ("rih", "watchers", (1,)), ("rih", "process_start", (1,)),
        # added 2026-11-14 — the owning-pid rule's process-tree read, DRIVEN and not
        # merely listed, for the reason the pair above states: an enumeration entry
        # nothing reaches is a false green for exactly the read it claims to protect.
        ("rw", "parent_pid", (1,)),
        # added 2026-11-08 — the pane wake's viewport reads, driven like `sg.pane_text`.
        ("pwg", "read_pane", (1,)), ("pw", "read_pane", (1,)),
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
        ok, value = probe(mods[key], fn, broken=False, args=fn_args)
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

    # --- SC6(c): re-run the mechanism and check it derives nothing new ----------
    walk = os.path.join(scripts, "transport-read-walk.py")
    if os.path.isfile(walk):
        out = subprocess.run(
            [sys.executable, walk, "--json"], capture_output=True, text=True, cwd=os.path.dirname(scripts)
        ).stdout
        try:
            report = json.loads(out)
        except Exception:
            report = {}
        edges = report.get("edges", [])
        seeds = report.get("seeds", [])
        reached = report.get("reached", [])

        # The walk must name the caller shape, or a shallow or empty walk satisfies
        # the criterion vacuously.
        expect(
            "walk names the caller edge",
            any(e["from_file"] == "fleet-board.py" and e["to_function"] in ("panes", "wezterm_panes")
                for e in edges),
            "no fleet-board caller edge — a shallow or empty walk satisfies the criterion vacuously",
        )

        # Enumeration completeness: every transport call site the mechanism derives
        # is one the enumeration recorded. The seeds *are* the derivation — the
        # closure beyond them is callers, which are found by inspection and listed
        # separately in SITE_LIST.
        derived = {(s["file"], s["function"]) for s in seeds}
        outside = sorted(derived - SITE_LIST)
        expect(
            "mechanism derives no site outside the list",
            not outside,
            f"derived {outside!r} — the mechanism and the enumeration disagree",
        )

        # ⚠️ One-directional BY DESIGN, and the gap it leaves is real: the assertion
        # above reads `derived ⊆ SITE_LIST`, never `SITE_LIST ⊆ driven`. An entry
        # listed here but absent from `accessors` is never exercised and this check
        # stays green — which is exactly how `manager-menu-footer.py`'s two reads
        # passed 41/41 while being driven by nothing (found by review 2026-10-16,
        # driven now). Closing it needs an explicit not-driven set carrying a reason
        # per entry, because most of SITE_LIST is deliberately not driven: transport
        # ACTIONS (`reload_pane`), callers holding no read of their own, and wrappers
        # this audit deleted.

        # And the caller shape specifically: a consumer holding no transport call of
        # its own, which a call-site-only search cannot reach at any depth.
        expect(
            "walk reaches the caller shape",
            any(r["file"] == "fleet-board.py" and r["function"] == "collect_signals" for r in reached),
            "the walk never reached fleet-board.py:collect_signals",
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
