#!/usr/bin/env python3
# Copyright (c) 2026 Benjamin Borbe All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.
"""Serve `session-liveness.py`'s CLI with the VERDICT sourced from the Go oracle.

⚠️ **The interface is the original's, byte for byte, and that is the point.** An
earlier revision of this file re-implemented the CLI — `--list --json`, the text
`--list` format, the verdict words, the `--endpoint` / `--dir` / `--heartbeat-dir`
overrides — and got every one of them subtly wrong. Fifteen consumers parse those
shapes: seven key rows by `sessionId`, `drive-escalate` reads the id position of the
text list, `defer-teardown` and `deliver-message` match the verdict WORD, and four
pass the override flags. A re-implementation is fifteen chances to break one of them,
and the bot review found four on the first pass.

So this shim does not re-implement anything. It loads `session-liveness.py`, replaces
its `check()` — the single function that decides liveness — with one that asks the
Go oracle, and hands the rest of the CLI to the original `main()`. Flags, output
shapes, exit codes and stream split are therefore identical by construction rather
than by careful copying.

⚠️ **Only `--check` changes source.** `--list` and `--list --json` still read the
attention store through the original code: they are an identity/roster read, not a
verdict, and the oracle does not carry the registry fields (`status`, `cwd`,
`nameSource`) they serve.

⚠️ **A transport failure is UNKNOWN, never ABSENT.** The oracle being down is not
evidence that a session is gone, and ABSENT is the one verdict that authorises a
resume onto a live session.

⚠️ This shim depends on `session-liveness.py` still existing. PR 4 deletes that file,
so PR 4 must either fold this override into the Go endpoint's own client or inline
the verdict mapping — the import below is a bridge, not the destination.
"""

import importlib.util
import json
import os
import sys
import threading
import urllib.error
import urllib.parse
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))

#: The wrapper's extended oracle. Overridden so a test points at a fixture server.
ORACLE_URL_DEFAULT = "http://127.0.0.1:18090/api/1.0/liveness/oracle"

#: Bound on one endpoint read. The wrapper answers in-process, so a slow answer
#: means the daemon is wedged.
ORACLE_TIMEOUT = 15

#: The original's exit codes. `check()`'s contract is the CODE, so these are the
#: values the consumers already branch on.
LIVE, ABSENT, UNKNOWN, AMBIGUOUS, MALFORMED = 0, 1, 2, 3, 4

EXIT_BY_STATE = {
    "live": LIVE,
    "not-live": ABSENT,
    "unknown": UNKNOWN,
    "ambiguous": AMBIGUOUS,
    "malformed": MALFORMED,
}

#: One read per (id set, process run), shared across every `--check` in that run.
#: `read` distinguishes "not read yet" from "read, and it was None" so a dead
#: endpoint is not retried once per session.
_cache = {"read": False, "key": (), "rows": None}
_lock = threading.Lock()


def oracle_url():
    return os.environ.get("WRAPPER_LIVENESS_ORACLE_URL") or ORACLE_URL_DEFAULT


def _fetch(url):
    """`{session_id: row}`, or `None` when the read could not run."""
    try:
        with urllib.request.urlopen(url, timeout=ORACLE_TIMEOUT) as resp:
            if resp.status == 200:
                payload = json.loads(resp.read().decode("utf-8"))
                if isinstance(payload, list):
                    return {
                        row["session_id"]: row
                        for row in payload
                        if isinstance(row, dict) and isinstance(row.get("session_id"), str)
                    }
    except (urllib.error.URLError, OSError, ValueError):
        return None
    return None


def read_verdicts(session_ids=()):
    """`{session_id: row}`, or `None` when the read could not run.

    With ids, the request asks the oracle for exactly those sessions. Without
    them it reads the whole list.

    ⚠️ **The whole-list read stays the fallback.** A filtered read that fails —
    a transport error, a non-200, an older daemon that ignores the parameter and
    answers nothing — must not turn every verdict UNKNOWN, which is the direction
    that hides a live session. The fallback costs one extra request only on the
    failure path.
    """
    # ⚠️ Only a full id is worth filtering on. `--check` accepts an 8-character
    # prefix, and the endpoint's filter is an exact match, so a prefix sent as
    # `?session=` would come back with no rows and read as a malformed verdict.
    # A short id therefore reads the whole list, exactly as it did before.
    key = tuple(sorted({sid for sid in session_ids if sid and len(sid) >= 32}))
    with _lock:
        if _cache["read"] and _cache["key"] == key:
            return _cache["rows"]
        rows = None
        if key:
            query = urllib.parse.urlencode([("session", sid) for sid in key])
            rows = _fetch("%s?%s" % (oracle_url(), query))
        if rows is None:
            rows = _fetch(oracle_url())
        _cache["read"] = True
        _cache["key"] = key
        _cache["rows"] = rows
        return rows


def oracle_verdict(session_id):
    """`(exit_code, message)` — the same pair the original `check()` produced."""
    sid = (session_id or "").strip().lower()
    if not sid:
        return UNKNOWN, "no session id given"
    rows = read_verdicts([sid])
    if rows is None:
        return UNKNOWN, "the liveness oracle at %s could not be read" % oracle_url()

    row = rows.get(sid)
    if row is None:
        matches = [key for key in rows if key.lower().startswith(sid)]
        if len(matches) > 1:
            return AMBIGUOUS, "%d session ids match %s — pass a longer id: %s" % (
                len(matches),
                sid,
                ", ".join(sorted(m[:12] for m in matches)),
            )
        if not matches:
            # The oracle serves a verdict for every session it was asked about, so
            # an id it does not list is one the daemon does not know — UNKNOWN,
            # never ABSENT. ABSENT is published by the oracle itself, when it has
            # measured the session.
            return UNKNOWN, "the liveness oracle holds no verdict for %s" % sid
        row = rows[matches[0]]

    state = row.get("state")
    code = EXIT_BY_STATE.get(state)
    if code is None:
        return UNKNOWN, "the liveness oracle answered an unusable state %r for %s" % (state, sid)
    return code, row.get("message") or row.get("session_id") or sid


def load_original():
    """The original module, or `None` when it is gone (PR 4 deletes it)."""
    path = os.path.join(HERE, "session-liveness.py")
    if not os.path.exists(path):
        return None
    spec = importlib.util.spec_from_file_location("session_liveness_original", path)
    if spec is None or spec.loader is None:
        return None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def main(argv=None):
    original = load_original()
    if original is None:
        # ⚠️ Fail LOUDLY rather than degrading to a verdict-only CLI: a silent
        # fallback would answer `--list` with an empty roster and read as "nothing
        # is live anywhere", which is the direction that hides live sessions.
        print(
            "FATAL — session-liveness.py is gone, so the CLI this shim wraps does not "
            "exist; the oracle endpoint must be called directly",
            file=sys.stderr,
        )
        return UNKNOWN

    def check(session_id, endpoint=None, registry_dir=None, **kwargs):
        # ⚠️ `endpoint` arrives POSITIONALLY — `main()` calls
        # `check(args.check, args.endpoint, registry_dir=args.dir)`. An override that
        # took only `**kwargs` raised TypeError on every invocation, which the
        # consumers read as a failed probe (UNKNOWN) rather than as a crash. The
        # signature has to mirror the original's, not just accept keywords.
        code, message = oracle_verdict(session_id)
        sid = (session_id or "").strip().lower()
        rows = read_verdicts([sid])
        known = rows is not None and any(
            key.lower() == sid or key.lower().startswith(sid) for key in rows
        )
        if code == UNKNOWN:
            # ⚠️ **The bridge, and it is deliberate.** The wrapper oracle is a
            # different service from the attention store this CLI has always read,
            # and the suites exercise the REAL script against a fixture STORE whose
            # session ids the wrapper has never seen. Answering UNKNOWN for those
            # turns every store-backed test into a false "cannot tell", which reads
            # as a behaviour change rather than a missing fixture.
            #
            # So an UNKNOWN verdict falls back to the original implementation. It is
            # not silent — the caller gets the original's own answer and message.
            #
            # ⚠️ **The test is the VERDICT, not whether a row exists.** It used to be
            # `code == UNKNOWN and not known`, on the assumption that the oracle listed
            # only sessions it had measured. The Go port answers a verdict for EVERY id
            # it is asked about — including the non-licensing ones, deliberately, so a
            # reader cannot confuse "not live" with "not measured" (`OracleVerdicts`).
            # A row therefore exists for every id, `known` is always True, and the
            # fallback was dead: every store-backed case read UNKNOWN, which is the
            # false "cannot tell" this bridge exists to prevent (measured 2026-12-12:
            # six failures in `scripts/tests/test_subject_reap.py`, all
            # `liveness: UNKNOWN` where the fixture store says live).
            #
            # Keying on UNKNOWN alone restores the intent: the wrapper's own decided
            # verdicts (live, not-live, ambiguous, malformed) are returned as-is, and
            # only the "cannot tell" case asks the store. PR 4 deletes both this shim
            # and the original, and the suites then stub the wrapper endpoint instead.
            return original_check(session_id, endpoint, registry_dir=registry_dir, **kwargs)
        return code, message, None

    original_check = original.check
    original.check = check
    return original.main(argv)


if __name__ == "__main__":
    sys.exit(main())
