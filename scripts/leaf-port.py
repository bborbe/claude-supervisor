"""One client for the Go verbs that replaced `defer-date`, `flag_provenance` and
`standdown-order`.

Every reader reaches the Go port through `claude-wrapper <verb>`. `--batch` keeps a
whole run to one process per verb: these predicates are evaluated once per page, and
a process start per page would cost more than the interpreter start the port removes.

`CLAUDE_WRAPPER_BIN` is set by the Makefile to a binary built from this tree, so the
suite never resolves a stale installed wrapper.
"""

import datetime
import json
import os
import subprocess

LEAF_BIN = os.environ.get("CLAUDE_WRAPPER_BIN", "claude-wrapper")

_FLAG = {}
_STOP = {}
_DEFER = {}
_CONSTANTS = None


def _batch(verb, requests):
    """One subprocess for N evaluations; results aligned with `requests`."""
    if not requests:
        return []
    payload = "".join(json.dumps(request) + "\n" for request in requests)
    proc = subprocess.run(
        [LEAF_BIN, verb, "--batch"], input=payload, capture_output=True, text=True)
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout or "").strip().splitlines()
        raise RuntimeError("%s --batch: %s" % (
            verb, detail[-1] if detail else "exit %d" % proc.returncode))
    return [json.loads(line) for line in proc.stdout.splitlines() if line.strip()]


def _now(today):
    """The batch's reference instant — the same `today` every row is judged against.

    `None` means "now": a caller with no injected clock reads the wall clock here
    rather than sending the literal `"None"`, which the verb would reject as a date.
    """
    if today is None:
        return datetime.datetime.now().astimezone().isoformat()
    # A `(y, m, d)` tuple is the suite's clock injection; `str()` of it is not a date.
    if isinstance(today, (tuple, list)):
        parts = [int(part) for part in today] + [1, 1, 0, 0, 0][len(today) - 1:]
        return datetime.datetime(*parts[:6]).isoformat()
    return today.isoformat() if hasattr(today, "isoformat") else str(today)


def _text(value):
    """A batch-safe form of a caller's value: a date/datetime is sent as its ISO text."""
    if value is None or isinstance(value, str):
        return value or ""
    return _now(value)


def constants():
    """`FLAG_TRUTHY` and `OPENING_ACTORS`, read once from the Go rule."""
    global _CONSTANTS
    if _CONSTANTS is None:
        proc = subprocess.run(
            [LEAF_BIN, "flag-provenance", "--constants"],
            capture_output=True, text=True)
        if proc.returncode != 0:
            detail = (proc.stderr or proc.stdout or "").strip().splitlines()
            raise RuntimeError("flag-provenance --constants: %s" % (
                detail[-1] if detail else "exit %d" % proc.returncode))
        _CONSTANTS = json.loads(proc.stdout)
    return _CONSTANTS


def flag_truthy():
    return tuple(constants()["flag_truthy"])


def opening_actors():
    return tuple(constants()["opening_actors"])


def prefetch(blocks, today):
    """Evaluate the per-row predicates for every block, one call per verb."""
    unique = [block for block in dict.fromkeys(blocks) if block is not None]
    _FLAG.clear()
    _STOP.clear()
    _DEFER.clear()
    for block, result in zip(unique, _batch(
            "flag-provenance", [{"block": block, "kind": "task"} for block in unique])):
        _FLAG[block] = result
    for block, result in zip(unique, _batch(
            "standdown-order", [{"block": block} for block in unique])):
        _STOP[block] = result
    now = _now(today)
    values = [defer_value(block) for block in unique]
    for value, result in zip(values, _batch(
            "defer-date", [{"value": value, "now": now} for value in values])):
        _DEFER[(value, now)] = result


def defer_value(block):
    """The block's own `defer_date` scalar, or "" — the key the defer cache uses."""
    if not block:
        return ""
    for line in block.splitlines():
        if line.startswith("defer_date:"):
            return line.split(":", 1)[1].strip().strip("\"'")
    return ""


def flag_set(block, kind="task"):
    """`flag_provenance.flag_set(block, kind)` — is the flag SET, whoever set it."""
    result = _batch("flag-provenance", [{"block": block, "kind": kind}])[0]
    return result.get("flag_set", False)


def flag_admits(block, kind="task"):
    """`flag_provenance.flag_admits(block, kind)`."""
    if kind == "task":
        cached = _FLAG.get(block)
        if cached is not None:
            return cached.get("admits", False)
    result = _batch("flag-provenance", [{"block": block, "kind": kind}])[0]
    if kind == "task":
        _FLAG[block] = result
    return result.get("admits", False)


def flag_refusal(block, kind="task"):
    """`flag_provenance.flag_refusal(block, kind)` — None when the flag admits."""
    result = _batch("flag-provenance", [{"block": block, "kind": kind}])[0]
    return result.get("refusal")


def is_approved(block, kind="task"):
    """`flag_provenance.is_approved(block, kind)`."""
    result = _batch("flag-provenance", [{"block": block, "kind": kind}])[0]
    return result.get("approved", False)


def approval_instant(block, kind="task"):
    """`flag_provenance.approval_instant(block, kind)` — None when not approved."""
    result = _batch("flag-provenance", [{"block": block, "kind": kind}])[0]
    return result.get("approval_instant")


def is_stopped(block):
    """`standdown_order.is_stopped(block)` — the marker's ORDERING rule."""
    cached = _STOP.get(block)
    if cached is not None:
        return cached.get("skip", False)
    result = _batch("standdown-order", [{"block": block}])[0]
    _STOP[block] = result
    return result.get("skip", False)


def defer_state(value, today):
    """`defer_date.defer_state(value, today)` → (state, detail)."""
    now = _now(today)
    key = (_text(value), now)
    cached = _DEFER.get(key)
    if cached is None:
        cached = _batch("defer-date", [{"value": key[0], "now": now}])[0]
        _DEFER[key] = cached
    state = cached.get("state", "none")
    # The Python returns the parsed INSTANT for `deferred`/`due`, the reason for
    # `invalid`, and None for `none` — not the error in every non-deferred case.
    if state in ("deferred", "due") and cached.get("instant"):
        return state, datetime.datetime.fromisoformat(cached["instant"])
    if state == "invalid":
        return state, cached.get("error")
    return state, None


def parse_defer_date(value):
    """`defer_date.parse_defer_date(value)` → (datetime|None, reason|None).

    The raw parse, not the defer-state vocabulary — `close-worker.py` compares the
    instant itself against its own clock.
    """
    result = _batch("defer-date", [{"value": _text(value), "parse": True}])[0]
    if result.get("ok"):
        return datetime.datetime.fromisoformat(result["instant"]), None
    return None, result.get("error")


_STANDDOWN_TRUTHY = None


def standdown_truthy():
    """`standdown_order.TRUTHY` — the set the ordering rule treats as true."""
    global _STANDDOWN_TRUTHY
    if _STANDDOWN_TRUTHY is None:
        proc = subprocess.run(
            [LEAF_BIN, "standdown-order", "--constants"],
            capture_output=True, text=True)
        if proc.returncode != 0:
            detail = (proc.stderr or proc.stdout or "").strip().splitlines()
            raise RuntimeError("standdown-order --constants: %s" % (
                detail[-1] if detail else "exit %d" % proc.returncode))
        _STANDDOWN_TRUTHY = set(json.loads(proc.stdout)["truthy"])
    return _STANDDOWN_TRUTHY


def parse_instant(value):
    """`standdown_order.parse_instant(value)` → datetime|None."""
    result = _batch("standdown-order", [{"value": _text(value), "parse_instant": True}])[0]
    if result.get("ok"):
        return datetime.datetime.fromisoformat(result["instant"])
    return None


def display(value):
    """`defer_date.display(value)` — the reader-facing form, "" when unreadable."""
    result = _batch("defer-date", [{
        "value": _text(value), "now": _now(datetime.datetime.now())}])[0]
    return result.get("display", "")


def as_now(value=None):
    """`defer_date.as_now(value)` → a datetime. `None` means the current time.

    A `datetime` or `date` is accepted as well as the string the Python took: the
    caller often already holds one, and handing it to the batch uncoerced is what
    `json.dumps` refuses.
    """
    # No argument means "now", and that needs no rule — reading the clock here keeps
    # a script's startup free of the wrapper binary, so a broken install still gets
    # as far as reporting what it cannot read instead of dying on import.
    if value is None or value == "":
        return datetime.datetime.now().astimezone()
    try:
        result = _batch("defer-date", [{"value": _text(value), "as_now": True}])[0]
    except FileNotFoundError:
        # Degraded install: no wrapper on PATH. Parse with the stdlib rather than dying,
        # so a script still reports what it cannot read instead of crashing at startup.
        # This is a broken-install fallback, NOT a second rule — every healthy caller
        # reaches the Go parser above.
        return datetime.datetime.fromisoformat(_text(value))
    except RuntimeError as exc:
        # The verb exits 2 for a value it cannot parse; callers already catch
        # `ValueError` for that and refuse, so keep the contract.
        raise ValueError(str(exc))
    return datetime.datetime.fromisoformat(result["instant"])
