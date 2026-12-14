#!/usr/bin/env python3
"""Reconstruct the attention store's OPEN item set as of a timestamp.

    snapshot-at.py --at <ISO8601> [--state-dir <dir>] [--out <file>]

The live store only answers "what is open now", and a replay of a recorded transcript
needs what was open *then* — the cards a December transcript names were closed days ago,
so a live read would answer `card not open` for every one of them and fail a replay's
positive control for a reason unrelated to the guard.

Input is the per-session records `attention-controller` writes under
`~/.claude/state/attention/`:

    <session-id>.open.json     one record per item: `item_id`, `session_id`, `ts`
    <session-id>.events.jsonl  one JSON object per line; close records carry `closed_by`

An item is open at `--at` when its open record's `ts` is at or before the cutoff and no
close record for that `item_id` is. The output is the shape `GET /api/1.0/attention`
returns, filtered to `state: open` — exactly what `gate-admit.py --items` reads.

⚠️ Close events begin 2026-11-07; an earlier cutoff reconstructs October-closed items as
still open, which can flip a phantom token into a false open item. The script prints the
earliest close it saw so that limit is visible rather than assumed.
"""

import argparse
import glob
import json
import os
import sys

DEFAULT_STATE = os.path.expanduser("~/.claude/state/attention")


def parse_ts(value):
    """Epoch seconds from an ISO8601 string or a numeric epoch, or None.

    ⚠️ The per-item records carry `ts` as a **float epoch** (`1793310729.911741`), not the
    ISO8601 string the rest of the attention surface uses. Treating it as a string returns
    None for every record and the reconstruction silently yields an empty snapshot — which
    reads as "nothing was open" rather than "the parser missed".
    """
    from datetime import datetime
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        return float(value)
    if not isinstance(value, str) or not value:
        return None
    try:
        return float(value)
    except ValueError:
        pass
    try:
        return datetime.fromisoformat(value.replace("Z", "+00:00")).timestamp()
    except ValueError:
        return None


def opens(state_dir):
    """`item_id -> (open_epoch, session_id)` from every `*.open.json`."""
    out = {}
    for path in glob.glob(os.path.join(state_dir, "*.open.json")):
        try:
            with open(path, encoding="utf-8") as handle:
                rec = json.load(handle)
        except (OSError, ValueError):
            continue
        if not isinstance(rec, dict):
            continue
        item_id = rec.get("item_id")
        opened = parse_ts(rec.get("ts"))
        if not item_id or opened is None:
            continue
        out[item_id] = (opened, rec.get("session_id") or "")
    return out


def closes(state_dir):
    """`item_id -> earliest close epoch`, and the earliest close seen overall."""
    out = {}
    earliest = None
    for path in glob.glob(os.path.join(state_dir, "*.events.jsonl")):
        try:
            with open(path, encoding="utf-8") as handle:
                for line in handle:
                    line = line.strip()
                    if not line:
                        continue
                    try:
                        rec = json.loads(line)
                    except ValueError:
                        continue
                    if not isinstance(rec, dict) or not rec.get("closed_by"):
                        continue
                    item_id = rec.get("item_id")
                    when = parse_ts(rec.get("ts"))
                    if not item_id or when is None:
                        continue
                    if earliest is None or when < earliest:
                        earliest = when
                    if item_id not in out or when < out[item_id]:
                        out[item_id] = when
        except OSError:
            continue
    return out, earliest


def snapshot(state_dir, at_epoch):
    """The items open at `at_epoch`, in the store's own item shape."""
    opened = opens(state_dir)
    closed, _ = closes(state_dir)
    out = []
    for item_id, (when, session) in sorted(opened.items()):
        if when > at_epoch:
            continue
        shut = closed.get(item_id)
        if shut is not None and shut <= at_epoch:
            continue
        out.append({"item_id": item_id, "producer_id": session, "state": "open"})
    return out


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--at", required=True, help="ISO8601 cutoff, e.g. 2026-12-01T18:30:58Z")
    parser.add_argument("--state-dir", default=DEFAULT_STATE)
    parser.add_argument("--out", default="", help="write the JSON here; stdout otherwise")
    args = parser.parse_args(argv)

    at_epoch = parse_ts(args.at)
    if at_epoch is None:
        print("bad --at: %s" % args.at, file=sys.stderr)
        return 2
    _, earliest = closes(args.state_dir)
    items = snapshot(args.state_dir, at_epoch)
    payload = json.dumps(items)
    if args.out:
        with open(args.out, "w", encoding="utf-8") as handle:
            handle.write(payload)
    else:
        print(payload)
    from datetime import datetime
    floor = datetime.fromtimestamp(earliest).isoformat() if earliest else "none"
    print("snapshot: %d open item(s) at %s; earliest close event %s"
          % (len(items), args.at, floor), file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
