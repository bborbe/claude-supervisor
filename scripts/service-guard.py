#!/usr/bin/env python3
"""Standing resource guard for long-running local services.

Each fleet round reads every guarded service's memory footprint and CPU,
compares them to the service's bar, and on a breach reopens the task row that
owns the service — so the next drift is caught by the system instead of by
the operator reading Activity Monitor.

Measure: `footprint -p <pid>` → `phys_footprint`, never `ps -o rss`. On macOS
the two diverge by more than an order of magnitude (measured 2026-11-02: one
process read 18 MB RSS against 5,522 MB footprint), and every earlier reading
that used RSS was wrong. CPU is `ps -o pcpu=`, the kernel's decaying recent
average, sampled `CPU_SAMPLES` times `CPU_SAMPLE_INTERVAL_S` apart and compared
as a MEDIAN — the same statistic the owning tasks' bars are written against. A
single `pcpu=` read tracks the last burst, not the steady state: measured
2026-12-12, one daemon swung 0.7 % → 361.7 % inside a 20-minute window with a
57.8 % median, so a point reading reopened a healthy row on every burst.

Config (JSON, default ~/.claude/state/service-guard.json):

    [{"label": "com.bborbe.attention-controller",
      "max_footprint_mb": 150, "max_cpu_pct": 5,
      "task": "<owning task title>", "vault": "private-personal"}]

An entry names its processes with `label`, with `match`, or with both. `label`
guards one launchd job, resolved by `launchctl list <label>`. `match` guards a
set of processes that has no launchd job — `session-exit-record.py` runs once
per live session — resolved by `pgrep -f <pattern>`; it needs a display `name`
unless a `label` is also present:

    [{"name": "session-exit-record.py",
      "match": {"pgrep": "session-exit-record.py"},
      "max_footprint_mb": 150, "max_cpu_pct": 5,
      "task": "<owning task title>", "vault": "private-personal"}]

An entry may carry BOTH keys: `match` resolves the pids and `label` is the
display name. That dual shape is what keeps a mixed fleet readable — a
supervisor predating `match` reads the label, `launchctl list` finds no such
job, and reports that one entry `UNKNOWN` instead of refusing the whole list:

    [{"label": "session-exit-record.py",
      "match": {"pgrep": "session-exit-record.py"},
      "max_footprint_mb": 150, "max_cpu_pct": 5,
      "task": "<owning task title>", "vault": "private-personal"}]

A `match` entry's bars apply to the AGGREGATE: the SUM of every instance's CPU
and the MAX of their footprints, with one line per instance printed under the
aggregate line. A pattern that matches nothing is `UNKNOWN`, never `OK` — a
vanished process and a healthy one must not render the same.

⚠️ `pgrep -f` matches the whole command line as an extended regex, so keep the
pattern specific: a bare `session-exit-record` also catches an editor or a
`grep` holding that filename, and `.` matches any character.

`max_cpu_pct` is optional. A missing config prints `service-guard: no config`
and exits 0 — an unguarded machine is a statement, not an error.

Output: one line per service, then exit 0 when every reading succeeded (with
or without a breach) and 1 when any reading failed. `unknown` is a third
answer, never rounded to `ok`: a service whose pid or footprint cannot be read
prints `UNKNOWN`, because "within bounds" and "I could not measure" must not
render the same.

With `--apply`, a breach reopens the owning task: a terminal row
(`completed`) is set back to `phase: execution`, its `completed_date`
cleared, and `status: in_progress` written last. An `aborted` row is the
operator's rejection and is reported, never reopened. An entry with
`"enabled": false` reads OFF and exits 0 — a service stopped on purpose. An open row is left
untouched — it is already open.

Exit codes: 0 — every service measured (OK or BREACH) and every reopen
succeeded; 1 — any UNKNOWN reading, any REOPEN FAILED, or a REFUSED
(unreadable or malformed) config.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import statistics
import subprocess
import sys
import time
from dataclasses import asdict, dataclass, field
from typing import Callable, Optional

DEFAULT_CONFIG = os.path.expanduser("~/.claude/state/service-guard.json")

# ⚠️ The CPU bar is written against a MEDIAN of `ps -o pcpu=` readings, never a
# point reading. `pcpu` is the kernel's decaying recent average, so one read
# tracks the last burst: measured 2026-12-12, a daemon that swung 0.7 % →
# 361.7 % over a 20-minute window (median 57.8 %) crossed a 75 % bar on every
# burst, and the guard reopened a healthy row each time. These two constants
# ARE the statistic's definition and are quoted in the output line — an
# unstated sample count would let a one-sample "median" satisfy the wording
# while leaving the flap exactly as it was.
CPU_SAMPLES = 5
CPU_SAMPLE_INTERVAL_S = 2.0

# Only `completed` is reopened. ⚠️ `aborted` is the operator's REJECTION — the
# inbox documents it as irreversible — and an aborted row that was never
# approved carries no `approved_at`, which the opener requires, so a reopened
# aborted row would sit `in_progress` with no session forever. A breach on an
# aborted row is reported and left alone.
REOPENABLE_STATUSES = ("completed",)

Runner = Callable[[list], str]


def run(cmd: list) -> str:
    """Run cmd and return stdout; raise on a non-zero exit."""
    return subprocess.run(cmd, check=True, capture_output=True, text=True, timeout=30).stdout


_UNITS = {"B": 1 / (1024 * 1024), "KB": 1 / 1024, "MB": 1.0, "GB": 1024.0}


def parse_footprint_mb(text: str) -> Optional[float]:
    """Return phys_footprint in MB from `footprint -p` output, or None."""
    m = re.search(r"phys_footprint:\s*([\d,.]+)\s*(B|KB|MB|GB)\b", text)
    if not m:
        return None
    # A grouped value (`5,522 MB`) must parse, not read UNKNOWN forever.
    return float(m.group(1).replace(",", "")) * _UNITS[m.group(2)]


def parse_launchctl_pid(text: str) -> Optional[int]:
    """Return the PID from `launchctl list <label>` output, or None if not running."""
    m = re.search(r'"PID"\s*=\s*(\d+);', text)
    return int(m.group(1)) if m else None


def display_name(service: dict) -> str:
    """The name an entry is reported under: `label`, or `name` for a pattern entry."""
    return service.get("label") or service.get("name", "?")


def resolve_pids(service: dict, runner: Runner) -> list:
    """Return every pid this entry guards, or [] when none is running.

    ⚠️ `pgrep` exits 1 when nothing matches, and `run()` raises on any non-zero
    exit. That status is read off the exception so a pattern matching nothing
    reads as the zero-match case it is, rather than as a broken config — the
    caller turns an empty list into `UNKNOWN`, never `OK`.
    """
    match = service.get("match")
    if match is not None:
        try:
            out = runner(["pgrep", "-f", match["pgrep"]])
        except subprocess.CalledProcessError as exc:
            if exc.returncode == 1:
                return []
            raise
        return [int(tok) for tok in out.split() if tok.strip().isdigit()]
    pid = parse_launchctl_pid(runner(["launchctl", "list", service["label"]]))
    return [pid] if pid is not None else []


@dataclass
class Instance:
    """One process of a `match` entry, as measured."""
    pid: int
    footprint_mb: float
    cpu_pct: Optional[float] = None


@dataclass
class Reading:
    label: str
    state: str  # OK | BREACH | UNKNOWN | OFF
    pid: Optional[int] = None
    footprint_mb: Optional[float] = None
    cpu_pct: Optional[float] = None
    reason: str = ""
    # How `cpu_pct` was obtained — `median of 5 samples @ 2s`. Empty when the
    # entry carries no CPU bar. Printed in the reading's line so a reader can
    # tell a median from a point reading.
    cpu_stat: str = ""
    # A `match` entry guards a set of processes, so it reports an aggregate:
    # `footprint_mb` is the largest single footprint, `cpu_pct` the median of
    # the per-round sums. The per-instance detail lives here and prints one
    # line under the aggregate.
    instances: list = field(default_factory=list)
    max_footprint_pid: Optional[int] = None

    def line(self) -> str:
        if self.state == "OFF":
            return f"service-guard: {self.label} OFF — {self.reason}"
        if self.state == "UNKNOWN":
            return f"service-guard: {self.label} UNKNOWN — {self.reason}"
        cpu = ""
        if self.cpu_pct is not None:
            stat = f" ({self.cpu_stat})" if self.cpu_stat else ""
            cpu = f" · cpu {self.cpu_pct:.1f}%{stat}"
        tail = f" — {self.reason}" if self.reason else ""
        if self.instances:
            n = len(self.instances)
            word = "instance" if n == 1 else "instances"
            return (f"service-guard: {self.label} {self.state}"
                    f" · {n} {word}"
                    f" · max footprint {self.footprint_mb:.0f} MB"
                    f" (pid {self.max_footprint_pid}){cpu}{tail}")
        return (f"service-guard: {self.label} {self.state} · pid {self.pid}"
                f" · footprint {self.footprint_mb:.0f} MB{cpu}{tail}")

    def detail_lines(self) -> list:
        """One line per instance, for a `match` entry's diagnosis."""
        out = []
        for inst in self.instances:
            cpu = f" · cpu {inst.cpu_pct:.1f}%" if inst.cpu_pct is not None else ""
            out.append(f"service-guard: {self.label} · pid {inst.pid}"
                       f" · footprint {inst.footprint_mb:.0f} MB{cpu}")
        return out


def sample_cpu(pids: list, runner: Runner, sleep) -> tuple:
    """Return (per-pid medians, median of the per-round sums).

    ⚠️ A single `ps -o pcpu=` read is the kernel's decaying recent average and
    tracks the last burst, while every owning task's bar is written against a
    MEDIAN of the same instrument — so a point reading breaches on ordinary
    bursts and reopens a healthy row. Sampling `CPU_SAMPLES` rounds and taking
    the median is what makes the guard judge the quantity the bars describe.

    The bar is written against the AGGREGATE for a pattern entry, so each
    round's sample is the SUM across pids and the compared value is the median
    of those sums; a per-pid median is kept only for the detail lines.
    """
    per_pid = {pid: [] for pid in pids}
    sums = []
    for i in range(CPU_SAMPLES):
        if i:
            sleep(CPU_SAMPLE_INTERVAL_S)
        round_sum = 0.0
        for pid in pids:
            value = float(runner(["ps", "-o", "pcpu=", "-p", str(pid)]).strip())
            per_pid[pid].append(value)
            round_sum += value
        sums.append(round_sum)
    medians = {pid: statistics.median(values) for pid, values in per_pid.items()}
    return medians, statistics.median(sums)


def measure(service: dict, runner: Runner, sleep=time.sleep) -> Reading:
    label = display_name(service)
    # ⚠️ OFF is a deliberate state, not a failure: a service stopped on purpose
    # must not read UNKNOWN (exit 1) every round — an always-red guard trains
    # the operator to ignore it. UNKNOWN stays reserved for "could not measure"
    # on a service that should be running.
    if service.get("enabled") is False:
        return Reading(label, "OFF", reason="disabled in config")
    try:
        pids = resolve_pids(service, runner)
    except Exception as exc:  # noqa: BLE001 — every failure is an UNKNOWN reading
        return Reading(label, "UNKNOWN", reason=f"pid lookup failed: {exc}")
    if not pids:
        # ⚠️ A pattern that matches nothing must never read OK: a vanished
        # session and a healthy one would render the same line, and the round
        # would report green on a daemon nobody measured.
        if service.get("match") is not None:
            return Reading(label, "UNKNOWN",
                           reason=f"no process matched {service['match']['pgrep']!r}")
        return Reading(label, "UNKNOWN", reason="not running (no PID)")
    instances = []
    for pid in pids:
        try:
            fp = parse_footprint_mb(runner(["footprint", "-p", str(pid)]))
        except Exception as exc:  # noqa: BLE001
            return Reading(label, "UNKNOWN", pid=pid, reason=f"footprint failed: {exc}")
        if fp is None:
            return Reading(label, "UNKNOWN", pid=pid, reason="no phys_footprint line")
        instances.append(Instance(pid, fp))
    # ⚠️ The footprint limb stays a SINGLE `footprint -p` reading per pid — it
    # is the expensive instrument — so CPU sampling is its own pass afterwards,
    # never N iterations of the loop above.
    cpu_median = None
    cpu_stat = ""
    if service.get("max_cpu_pct") is not None:
        try:
            per_pid, cpu_median = sample_cpu(pids, runner, sleep)
        except Exception as exc:  # noqa: BLE001
            return Reading(label, "UNKNOWN", pid=pids[0],
                           footprint_mb=instances[0].footprint_mb,
                           reason=f"ps failed: {exc}")
        for inst in instances:
            inst.cpu_pct = per_pid[inst.pid]
        cpu_stat = f"median of {CPU_SAMPLES} samples @ {CPU_SAMPLE_INTERVAL_S:g}s"
    # The bar is written against the AGGREGATE for a pattern entry: the largest
    # single footprint and the median of the per-round CPU sums. Comparing each
    # pid to the bar separately would let N modest instances pass a limit none
    # of them individually meets — the exact drift a per-session daemon produces.
    worst = max(instances, key=lambda i: i.footprint_mb)
    over = []
    if worst.footprint_mb > service["max_footprint_mb"]:
        over.append(f"footprint {worst.footprint_mb:.0f} MB > {service['max_footprint_mb']} MB")
    if cpu_median is not None and cpu_median > service["max_cpu_pct"]:
        over.append(f"cpu {cpu_median:.1f}% > {service['max_cpu_pct']}%")
    state = "BREACH" if over else "OK"
    if service.get("match") is not None:
        return Reading(label, state, footprint_mb=worst.footprint_mb, cpu_pct=cpu_median,
                       cpu_stat=cpu_stat, reason="; ".join(over), instances=instances,
                       max_footprint_pid=worst.pid)
    inst = instances[0]
    return Reading(label, state, pid=inst.pid, footprint_mb=inst.footprint_mb,
                   cpu_pct=inst.cpu_pct, cpu_stat=cpu_stat, reason="; ".join(over))


REQUIRED_KEYS = ("max_footprint_mb", "task", "vault")


class ReopenFailed(Exception):
    """The owning row could not be read or reopened."""


def validate(services) -> Optional[str]:
    """Return a refusal for a malformed config, or None when every entry is usable."""
    if not isinstance(services, list):
        return "config must be a JSON list of service entries"
    for i, entry in enumerate(services):
        if not isinstance(entry, dict):
            return f"entry {i} is not an object"
        missing = [k for k in REQUIRED_KEYS if k not in entry]
        if missing:
            return f"entry {i} missing {', '.join(missing)}"
        has_label, has_match = "label" in entry, "match" in entry
        if not has_label and not has_match:
            return f"entry {i} needs a label or a match"
        if has_match:
            match = entry["match"]
            if not isinstance(match, dict):
                return f"entry {i} match must be an object"
            pattern = match.get("pgrep")
            if not isinstance(pattern, str) or not pattern.strip():
                return f"entry {i} match.pgrep must be a non-empty string"
            # ⚠️ Reaches `pgrep` argv: a leading dash would be read as a flag.
            if pattern.startswith("-"):
                return f"entry {i} match.pgrep must not start with '-'"
            # ⚠️ A `match` entry needs a display name, and `label` serves that
            # when present — which is the dual shape, and the reason it exists:
            # a supervisor that predates `match` reads the label, fails
            # `launchctl list`, and reports THIS entry UNKNOWN instead of
            # refusing the whole list. `match` still resolves the pids here.
            if not has_label and "name" not in entry:
                return f"entry {i} needs a name (or label) alongside match"
        for k in ("label" if has_label else "name", "task", "vault"):
            value = entry[k]
            if not isinstance(value, str) or not value.strip():
                return f"entry {i} {k} must be a non-empty string"
            # ⚠️ These reach `launchctl` / `vault-cli` argv. A leading dash would
            # be parsed as a flag rather than as data.
            if value.startswith("-"):
                return f"entry {i} {k} must not start with '-'"
        if "enabled" in entry and not isinstance(entry["enabled"], bool):
            return f"entry {i} enabled must be true or false"
        for k in ("max_footprint_mb", "max_cpu_pct"):
            if k not in entry:
                continue
            value = entry[k]
            # ⚠️ `bool` is a subclass of `int`: `true` would pass as a 1 MB bar.
            if isinstance(value, bool) or not isinstance(value, (int, float)):
                return f"entry {i} {k} is not a number"
            # A bar of zero or below makes every healthy reading a BREACH and
            # reopens the owning row on a service that is fine.
            if value <= 0:
                return f"entry {i} {k} must be greater than 0"
    return None


def task_status(base: list, task: str, runner: Runner) -> str:
    """Read the owning row's status. `--output json` exits 0 on an unknown task
    and carries the error in the payload, so a missing `value` is a failure —
    never an "already open" row."""
    try:
        payload = json.loads(runner(base + ["get", task, "status", "--output", "json"]))
    except (ValueError, TypeError) as exc:
        raise ReopenFailed(f"unparseable status read: {exc}") from exc
    value = payload.get("value") if isinstance(payload, dict) else None
    if not isinstance(value, str) or not value:
        error = payload.get("error") if isinstance(payload, dict) else payload
        raise ReopenFailed(f"status read failed: {error}")
    return value


def reopen(service: dict, runner: Runner) -> str:
    """Reopen the owning task when it is terminal. Returns a one-line outcome.

    Uses the canonical reopen — phase, clear `completed_date`, then status.
    ⚠️ **The status write goes LAST**, because it is the one that ends the
    retry: a row is reopened only while it reads terminal. With status last, any
    earlier failure leaves the row terminal and the next round repeats the whole
    reopen; with it anywhere earlier, a later failure would leave a non-terminal
    row the next round skips as "already open", never repaired.
    """
    base = ["vault-cli", "--vault", service["vault"], "task"]
    task = service["task"]
    name = display_name(service)
    status = task_status(base, task, runner)
    if status == "aborted":
        return (f"service-guard: {name} owning row is aborted — "
                f"not reopened (an operator rejection stands)")
    if status not in REOPENABLE_STATUSES:
        return f"service-guard: {name} owning row already open (status: {status})"
    try:
        runner(base + ["set", task, "phase", "execution"])
        runner(base + ["clear", task, "completed_date"])
        runner(base + ["set", task, "status", "in_progress"])
    except Exception as exc:  # noqa: BLE001 — surfaced as REOPEN FAILED
        raise ReopenFailed(f"reopen write failed: {exc}") from exc
    return f"service-guard: {name} REOPENED \"{task}\" (was {status})"


def main(argv: Optional[list] = None, runner: Runner = run, sleep=time.sleep) -> int:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--config", default=DEFAULT_CONFIG)
    ap.add_argument("--apply", action="store_true", help="reopen the owning task on a breach")
    ap.add_argument("--json", action="store_true")
    args = ap.parse_args(argv)

    def early_exit(line: str, error: Optional[str], code: int) -> int:
        # ⚠️ `--json` must hold on EVERY exit, not only the measured one — a JSON
        # caller needs the structured answer exactly when the config is wrong.
        if args.json:
            print(json.dumps({"readings": [], "outcomes": [], "error": error}))
        else:
            print(line)
        return code

    if not os.path.exists(args.config):
        return early_exit("service-guard: no config", None, 0)
    try:
        with open(args.config, encoding="utf-8") as fh:
            services = json.load(fh)
    except (OSError, ValueError) as exc:
        reason = f"unreadable config {args.config}: {exc}"
        return early_exit(f"service-guard: REFUSED — {reason}", reason, 1)
    refusal = validate(services)
    if refusal:
        reason = f"{refusal} ({args.config})"
        return early_exit(f"service-guard: REFUSED — {reason}", reason, 1)

    readings = [measure(s, runner, sleep) for s in services]
    outcomes = []
    reopen_failed = False
    if args.apply:
        for service, reading in zip(services, readings):
            if reading.state == "BREACH":
                try:
                    outcomes.append(reopen(service, runner))
                except Exception as exc:  # noqa: BLE001 — any failure is a REOPEN FAILED line
                    reopen_failed = True
                    outcomes.append(f"service-guard: {display_name(service)} REOPEN FAILED — {exc}")

    if args.json:
        print(json.dumps({"readings": [asdict(r) for r in readings], "outcomes": outcomes}))
    else:
        for r in readings:
            print(r.line())
            for detail in r.detail_lines():
                print(detail)
        for o in outcomes:
            print(o)
    # A structured flag, never a substring scan: an outcome line echoes the
    # task title, and a title containing "FAILED" must not fail a clean reopen.
    failed = reopen_failed or any(r.state == "UNKNOWN" for r in readings)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
