#!/usr/bin/env python3
"""pending-wake-drain — `Stop`: deliver a wake the controller queued while this
session's composer was busy.

WHY THIS EXISTS. `attention-controller`'s manager-wake job types a wake into a
manager's pane. When the composer is busy it cannot type, and the batch is kept
only in memory (`wakePass.pending`) for a later pass — so a manager continuously
busy past every pass never frees, and the operator answers first. The controller
now persists the deferral (`attention-pending-wakes`) and this hook drains it at
the turn boundary, the moment the composer frees, so the wake lands before the
operator's answer.

WHY A `Stop` HOOK AND NOT `UserPromptSubmit`. `Stop` fires the instant the turn
ends, before any operator input. A `UserPromptSubmit` drain would be too late
whenever the operator's own message starts the next turn — exactly the race this
fixes.

WHY IT NEEDS NO MANAGER CHECK. The record is keyed by session id, so a session
the controller never queued a wake for drains nothing. The scope is the key, not
a rule this script re-derives; a non-manager session costs one empty POST.

⚠️ FAIL-OPEN, ALWAYS. This runs on every session's Stop. An error here must
never block or delay a turn, so every failure path returns 0 silently.

⚠️ EXIT 2 IS THE DELIVERY. Claude Code feeds a Stop hook's stderr back to the
model and continues the turn, so the wake text on stderr IS the delivery. The
controller deleted the record in the same transaction that returned it
(drain-and-mark), so a replayed hook drains nothing — the delivery is exactly
once even though `Stop` can fire more than once for one turn boundary.

⚠️ `stop_hook_active` IS THE LOOP GUARD. When this hook has already continued
the turn, Claude Code sets it, and a second drain would re-deliver into a turn
this hook itself started.
"""

import json
import os
import sys
import urllib.parse
import urllib.request

STORE = os.environ.get("ATTENTION_STORE_URL", "http://localhost:18080").rstrip("/")
TIMEOUT = float(os.environ.get("ATTENTION_STORE_TIMEOUT", "5"))


def read_payload() -> dict:
    """The hook payload, or an empty dict when stdin is not JSON."""
    try:
        data = json.load(sys.stdin)
    except Exception:
        return {}
    return data if isinstance(data, dict) else {}


def drain(session: str) -> list:
    """POST the drain for one session and return the items it owed.

    The drain is a POST because it deletes what it returns; a GET would let a
    retry or a prefetch consume a wake this session never saw.
    """
    url = (
        f"{STORE}/api/1.0/pending-wakes/drain"
        f"?session={urllib.parse.quote(session)}"
    )
    request = urllib.request.Request(url, method="POST")
    with urllib.request.urlopen(request, timeout=TIMEOUT) as response:
        body = json.load(response)
    items = body.get("items") if isinstance(body, dict) else None
    return items if isinstance(items, list) else []


def render(items: list) -> str:
    lines = [
        f"wake: {len(items)} gate(s) were queued while this session's composer "
        "was busy — handle them now, before the operator answers:",
    ]
    for item in items:
        if not isinstance(item, dict):
            continue
        lines.append(
            "- {item_id} from {producer}: {payload}".format(
                item_id=item.get("item_id", "?"),
                producer=item.get("producer_id", "?"),
                payload=(item.get("payload") or "").strip(),
            )
        )
    return "\n".join(lines)


def main(argv=None) -> int:
    data = read_payload()
    if data.get("stop_hook_active") is True:
        return 0
    session = (data.get("session_id") or "").strip()
    if not session:
        return 0
    try:
        items = drain(session)
    except Exception:
        # Fail-open: a controller that is down or a malformed reply must not
        # cost the session its turn. The record survives and the next Stop
        # drains it.
        return 0
    if not items:
        return 0
    print(render(items), file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main())
