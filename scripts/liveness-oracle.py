#!/usr/bin/env python3
# Copyright (c) 2026 Benjamin Borbe All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.
"""Read the wrapper's extended liveness oracle — a drop-in for `session-liveness.py --check`.

⚠️ **Why this exists as a CLI rather than each consumer learning HTTP.** Fifteen
scripts currently exec `session-liveness.py --check <sid>` and parse its EXIT CODE
(0 LIVE · 1 ABSENT · 2 UNKNOWN · 3 AMBIGUOUS · 4 MALFORMED), each mapping those onto
its own vocabulary. The verdict already lives in Go — `GET /api/1.0/liveness/oracle`
serves `{session_id, state, source, message}` from `pkg.OracleVerdict`. Re-teaching
fifteen consumers an HTTP client and a state table would be fifteen chances to get
the error→ABSENT direction wrong, which is the direction that authorises a resume
onto a live session.

So this shim keeps the CONTRACT identical and moves only the SOURCE: same flags, same
exit codes, same stderr wording for the non-LIVE verdicts. A consumer repoint is then
a one-line path change, and its own mapping keeps working untouched.

⚠️ **A transport failure is UNKNOWN, never ABSENT.** The endpoint being down is not
evidence that a session is gone. This is the whole rule the oracle exists to protect,
and it is the one line in this file that must never be relaxed.

⚠️ **`not-live` from the oracle maps to exit 1 (ABSENT), and nothing else does.** The
oracle already refuses to answer `not-live` unless a measurement ran and the argument
could have named a session; this shim does not second-guess that, it only translates.
"""

import argparse
import json
import os
import sys
import threading
import urllib.error
import urllib.request

#: The wrapper's extended oracle. `WRAPPER_LIVENESS_ORACLE_URL` overrides it so a
#: test points at a fixture server rather than the live daemon.
ORACLE_URL_DEFAULT = "http://127.0.0.1:18090/api/1.0/liveness/oracle"

#: The wrapper's BINARY liveness route, which `--list` reads instead of the oracle.
#:
#: ⚠️ **`--list` cannot come from the oracle, and that is not a shortcut.** Consumers of
#: `--list --json` read `alive` and `name` off each row — `owner.py` resolves a subject's
#: manager by NAME and skips any row whose `alive` is falsy. The oracle payload carries
#: `{session_id, state, source, message}` and has neither field: `name` lives only on the
#: registry, which the binary route reports. Serving the oracle's shape here silently
#: emptied every name resolution, which the Go/Python parity fixture caught as
#: `the Go decider and topic-keepalive.py disagree`.
BINARY_URL_DEFAULT = "http://127.0.0.1:18090/api/1.0/liveness"

#: Bound on one endpoint read. The wrapper answers from its own child table, the
#: registry and one `ps` read, so a slow answer means the daemon is wedged.
ORACLE_TIMEOUT = 15

#: The exit codes every consumer already parses. Kept identical to
#: `session-liveness.py`'s, because the consumers read the CODE and not the text.
LIVE, ABSENT, UNKNOWN, AMBIGUOUS, MALFORMED = 0, 1, 2, 3, 4

#: Go state → the Python oracle's exit code. `not-live` is the Go name for ABSENT;
#: they are one verdict and the only one that authorises a resume.
EXIT_BY_STATE = {
    "live": LIVE,
    "not-live": ABSENT,
    "unknown": UNKNOWN,
    "ambiguous": AMBIGUOUS,
    "malformed": MALFORMED,
}

#: One read per process run, shared across every `--check` in that run.
#:
#: `read` distinguishes "not read yet" from "read, and it was None" — the latter must
#: stay cached so a dead endpoint is not retried once per session.
_cache = {"read": False, "rows": None}
_binary_cache = {"read": False, "rows": None}
_lock = threading.Lock()


def oracle_url():
    return os.environ.get("WRAPPER_LIVENESS_ORACLE_URL") or ORACLE_URL_DEFAULT


def read_verdicts():
    """Every verdict the oracle serves, or `None` when the read could not run.

    `None` and `{}` are different answers and must stay so: `{}` is "read it, nothing
    to report", `None` is "could not read it". Collapsing them turns a daemon outage
    into a confident "nothing is live".
    """
    with _lock:
        if _cache["read"]:
            return _cache["rows"]
        rows = None
        try:
            with urllib.request.urlopen(oracle_url(), timeout=ORACLE_TIMEOUT) as resp:
                if resp.status == 200:
                    payload = json.loads(resp.read().decode("utf-8"))
                    if isinstance(payload, list):
                        rows = {
                            row["session_id"]: row
                            for row in payload
                            if isinstance(row, dict) and isinstance(row.get("session_id"), str)
                        }
        except (urllib.error.URLError, OSError, ValueError):
            # ⚠️ UNKNOWN, never ABSENT: an unreadable endpoint is not a dead session.
            rows = None
        _cache["read"] = True
        _cache["rows"] = rows
        return rows


def check(session_id):
    """`(exit_code, message)` for one id — the contract `--check` has always had."""
    sid = (session_id or "").strip().lower()
    if not sid:
        return UNKNOWN, "no session id given"
    rows = read_verdicts()
    if rows is None:
        return UNKNOWN, "the liveness oracle at %s could not be read" % oracle_url()

    row = rows.get(sid)
    if row is None:
        # A prefix is legal input, exactly as `session-liveness.py` allowed it.
        matches = [key for key in rows if key.lower().startswith(sid)]
        if len(matches) > 1:
            return AMBIGUOUS, "%d session ids match %s — pass a longer id: %s" % (
                len(matches),
                sid,
                ", ".join(sorted(m[:12] for m in matches)),
            )
        if not matches:
            # ⚠️ The oracle serves every session it was asked about, so an id it does
            # not list is one the daemon does not know — UNKNOWN, not ABSENT. ABSENT
            # is published by the oracle itself when it has measured the session.
            return UNKNOWN, "the liveness oracle holds no verdict for %s" % sid
        row = rows[matches[0]]

    state = row.get("state")
    code = EXIT_BY_STATE.get(state)
    if code is None:
        # A state this reader does not understand is UNKNOWN, never ABSENT.
        return UNKNOWN, "the liveness oracle answered an unusable state %r for %s" % (state, sid)
    return code, row.get("message") or row.get("session_id") or sid


def binary_url():
    return os.environ.get("WRAPPER_LIVENESS_URL") or BINARY_URL_DEFAULT


def read_binary_rows():
    """The binary route's rows, reshaped into the legacy `--list` record, or `None`.

    ⚠️ The OUTPUT SHAPE is the old one — `{alive, name, formerNames}` — because that is
    what every `--list --json` consumer parses. `alive` is `liveness == "live"`, and
    `name` is the tab title the registry lists, empty when the registry does not know it.
    Returning the oracle's own shape here would be a silent behaviour change: no error,
    just an empty name resolution.
    """
    with _lock:
        if _binary_cache["read"]:
            return _binary_cache["rows"]
        rows = None
        try:
            with urllib.request.urlopen(binary_url(), timeout=ORACLE_TIMEOUT) as resp:
                if resp.status == 200:
                    payload = json.loads(resp.read().decode("utf-8"))
                    if isinstance(payload, list):
                        rows = [
                            {
                                "alive": row.get("liveness") == "live",
                                "name": row.get("name") or "",
                                "formerNames": [],
                            }
                            for row in payload
                            if isinstance(row, dict)
                        ]
        except (urllib.error.URLError, OSError, ValueError):
            rows = None
        _binary_cache["read"] = True
        _binary_cache["rows"] = rows
        return rows


def live_rows():
    """Every session the binary route calls `live`, in a stable order — `--list`'s answer.

    ⚠️ `--list` refuses on an unreadable route rather than printing an empty list: an
    empty list is a positive claim that nothing is live anywhere, and a daemon outage is
    not that claim.
    """
    return read_binary_rows()


def main(argv=None):
    parser = argparse.ArgumentParser(description="Is this session id live? (wrapper oracle)")
    parser.add_argument("--check", metavar="SESSION_ID", help="full id or an 8-char prefix")
    parser.add_argument("--list", action="store_true", help="print every live session")
    parser.add_argument(
        "--json",
        action="store_true",
        help="with --list, emit the records as JSON — the shape `/supervisor:open` reads",
    )
    args = parser.parse_args(argv)
    if args.list:
        rows = live_rows()
        if rows is None:
            # ⚠️ `--list` refuses on an unreadable oracle rather than printing an
            # empty list. An empty list is a positive claim that nothing is live
            # anywhere, and a daemon outage is not that claim.
            print("UNKNOWN — the wrapper liveness route at %s could not be read" % binary_url(),
                  file=sys.stderr)
            return UNKNOWN
        if args.json:
            json.dump(rows, sys.stdout)
            sys.stdout.write("\n")
            return LIVE
        for row in rows:
            if not row.get("alive"):
                continue
            print("%s  %s" % (row.get("name", ""), "live"))
        return LIVE
    if not args.check:
        parser.error("one of --check or --list is required")
    code, message = check(args.check)
    # ⚠️ LIVE to stdout and every other verdict to STDERR, byte-for-byte the shape the
    # consumers already parse. Changing which stream carries which word would break
    # every caller's `_ABSENT_WORD` match without changing a single exit code.
    if code == LIVE:
        print(message)
    else:
        print(message, file=sys.stderr)
    return code


if __name__ == "__main__":
    sys.exit(main())
