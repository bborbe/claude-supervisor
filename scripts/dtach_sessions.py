#!/usr/bin/env python3
"""dtach session resolution shared by the supervisor scripts.

Since 2026-12-19 every interactive cc-* launcher runs inside dtach (the
`cc-env.sh` `CC_DETACH` gate): the dtach server holds the session's pty and the
`claude` process is its child, while the WezTerm pane (when a tab is attached)
runs the `dtach -A <socket>` attach client on the pane's tty. So claude's own
tty is the pty the dtach server allocated — NOT the pane tty — and a
pid -> tty -> pane join misses a dtach-wrapped session.

The socket is the value both sides carry:

  * claude pid -> its parent (the dtach server) argv -> socket;
  * pane tty -> the `dtach -A <socket>` client process on that tty -> socket.

`snapshot()` reads `ps` once; a failed read returns `None`, never an empty
snapshot (docs/pane-reads.md: a failed transport read must never be
representable as an empty result).
"""

import os
import subprocess


def parse_dtach_socket(args):
    """Return the socket path from a `dtach` argv, or None.

    Both the attach client and the dtach server carry the same argv shape
    (`dtach -A <socket> ...`), so one parser covers both.
    """
    fields = (args or "").split()
    if len(fields) < 3:
        return None
    if os.path.basename(fields[0]) != "dtach":
        return None
    for i in range(1, len(fields) - 1):
        if fields[i] in ("-A", "-a", "-c", "-n", "-N"):
            return fields[i + 1]
    return None


class Snapshot:
    """One `ps` read, indexed for the dtach join."""

    def __init__(self, procs):
        # procs: list of (pid, ppid, tty, args)
        self.procs = procs
        self.by_pid = {pid: (ppid, tty, args) for pid, ppid, tty, args in procs}

    def tty_by_pid(self):
        """{pid: bare tty} for every process with a controlling terminal."""
        return {pid: tty for pid, (_ppid, tty, _args) in self.by_pid.items()
                if tty and tty != "??"}

    def socket_by_pid(self):
        """{pid: socket} for every process whose argv is a dtach invocation."""
        out = {}
        for pid, (_ppid, _tty, args) in self.by_pid.items():
            socket = parse_dtach_socket(args)
            if socket:
                out[pid] = socket
        return out

    def socket_for_pid(self, pid):
        """The dtach socket hosting `pid`: walk its ancestors for a dtach argv.

        Returns None when the process is not dtach-wrapped.
        """
        cur = int(pid)
        for _hop in range(3):
            entry = self.by_pid.get(cur)
            if entry is None:
                return None
            ppid = entry[0]
            if ppid <= 1:
                return None
            parent = self.by_pid.get(ppid)
            if parent is None:
                return None
            socket = parse_dtach_socket(parent[2])
            if socket:
                return socket
            cur = ppid
        return None

    def socket_for_tty(self, tty):
        """The dtach socket of the attach client on `tty` (bare or /dev/)."""
        bare = (tty or "").replace("/dev/", "")
        if not bare or bare == "??":
            return None
        for _pid, (_ppid, proc_tty, args) in self.by_pid.items():
            if proc_tty != bare:
                continue
            socket = parse_dtach_socket(args)
            if socket:
                return socket
        return None

    def client_tty_for_socket(self, socket):
        """The pane tty (with /dev/) holding the socket's attach client, or None."""
        if not socket:
            return None
        for _pid, (_ppid, proc_tty, args) in self.by_pid.items():
            if not proc_tty or proc_tty == "??":
                continue
            if parse_dtach_socket(args) == socket:
                return "/dev/" + proc_tty
        return None


def parse_snapshot(output):
    """Parse `ps -axww -o pid=,ppid=,tty=,args=` output into a Snapshot."""
    procs = []
    for line in (output or "").splitlines():
        parts = line.split(None, 3)
        if len(parts) < 4:
            continue
        try:
            pid, ppid = int(parts[0]), int(parts[1])
        except ValueError:
            continue
        procs.append((pid, ppid, parts[2], parts[3]))
    return Snapshot(procs)


def snapshot(run=None):
    """Run one `ps` and return a Snapshot, or None when the read failed.

    `run` is the caller's subprocess.run seam (jump.py passes its own, so the
    transport-read check's stub reaches this read through it).
    """
    runner = run or subprocess.run
    try:
        out = runner(
            ["ps", "-axww", "-o", "pid=,ppid=,tty=,args="],
            capture_output=True, text=True, timeout=5,
        ).stdout
    except Exception:
        return None
    return parse_snapshot(out)
