#!/usr/bin/env python3
"""The three park-event facts `park-nudge.py` reads, served by the Go binary.

`park-nudge.py` used to load `park-event.py` as a module and reach into it for
`PARK_THRESHOLD_SECONDS`, `all_watches()` and `is_future()`. The script is now a
Go binary, so those three are answered here by calling it rather than by a second
copy of the store's path and record shape.

    park-event-api: threshold_seconds() · all_watches() · is_future(recheck)

⚠️ **`is_future` is the one thing re-implemented rather than delegated.** The
binary has no verb that answers it for an arbitrary instant — `due` answers it
for every watch at once, which is not the question here — so this compares the
parsed instant against the clock with the same rule the Go `IsFuture` uses: a
past instant is not a park. It parses with `datetime.fromisoformat`, the same
parser `park-event.py` used, so the accepted input shape is unchanged.

⚠️ **A missing or unreadable binary is an ERROR, never an empty store.** An empty
answer here would tell the caller no row is parked and make every candidate
eligible; the callers treat a raised error as "skip the row", which is the safe
direction.
"""
import json
import os
import subprocess
import sys
from datetime import datetime, timezone

TIMEOUT_SECONDS = 10

#: The Go binary. A bare name, resolved from `PATH` (`~/.local/bin/park-event`),
#: with `PARK_EVENT_BIN` as the test/host override — the same shape the
#: `claude-wrapper` handover uses.
BIN = os.environ.get("PARK_EVENT_BIN") or "park-event"


def _run(args):
    return subprocess.run(
        [BIN, *args], capture_output=True, text=True, timeout=TIMEOUT_SECONDS
    )


def threshold_seconds():
    """The park threshold, read from its one home and never restated here."""
    done = _run(["threshold", "--seconds"])
    if done.returncode != 0:
        raise RuntimeError(
            "park-event threshold failed: %s"
            % ((done.stderr or done.stdout).strip() or "exit %d" % done.returncode)
        )
    return int(done.stdout.strip())


def all_watches():
    """Every readable watch, plus the names of the ones that would not parse.

    Same contract as the script's: a corrupt watch is RETURNED AS A DEFECT, never
    skipped, so the caller can tell "nothing is parked" from "the store would not
    read".
    """
    done = _run(["list", "--json"])
    if done.returncode != 0:
        raise RuntimeError(
            "park-event list failed: %s"
            % ((done.stderr or done.stdout).strip() or "exit %d" % done.returncode)
        )
    corrupt = [
        line.split()[1]
        for line in done.stdout.splitlines()
        if line.startswith("CORRUPT ") and len(line.split()) > 1
    ]
    payload = "\n".join(
        line for line in done.stdout.splitlines() if not line.startswith("CORRUPT ")
    )
    records = json.loads(payload) if payload.strip() else []
    return records, corrupt


def is_future(recheck):
    """Whether this re-check actually defers the row.

    A past instant is not a park — the row is due, and a `later (on …)` line
    naming it would tell the round the wait is still running when it is not.
    """
    try:
        parsed = datetime.fromisoformat(str(recheck).strip())
    except (TypeError, ValueError):
        return False
    if parsed.tzinfo is None:
        return False
    return parsed > datetime.now(timezone.utc)


if __name__ == "__main__":
    print(json.dumps({"threshold": threshold_seconds(), "watches": all_watches()}))
    sys.exit(0)
