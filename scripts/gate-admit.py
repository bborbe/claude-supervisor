#!/usr/bin/env python3
"""gate-admit.py — pre-dispatch admission for a wake line: `admit`, or `skip | <reason>`.

Why this exists
---------------
`commands/steps/attention-watcher.md` tells a manager to dispatch the gate answerer
on every `attention gate: <token>` line. That token is frequently a SESSION (producer)
id rather than an item id — `attention-controller`'s `ManagerGateRecord` carries no
ItemID (`pkg/manager-gate.go`), so the wake cannot name a card. Dispatching on such a
line buys a wasted agent turn and a 404: measured 2026-12-10, of 22 gate lines 14
named item ids the store never held.

The knowledge already exists inside `gate-answer-check.py`, but that script runs
*inside* the dispatched agent — the cost is paid before the check can refuse. This is
the executable the dispatch rule calls FIRST, model-free and cheap.

Verdicts
--------
    admit                              at least one open item behind the token
    skip | not a store item            no open item, and not a session
    skip | session has no open items   a real session with nothing open
    skip | registry unreadable         cannot tell a session from junk
    skip | store unreadable            the store could not be read

Exit status is 0 for `admit` and 1 for every `skip`, so the rule is a plain `&&`
rather than a parse of stdout.

⚠️ A session token that DOES resolve to open items must be admitted. Filtering those
lines out as "not a store item" is the regression that left 231 of 239 woken
manager-tier gates unevaluated (measured 2026-11-29); `expand_session_token` in
`gate-answer-check.py` exists to undo exactly that, and this script keeps the same
expansion rather than narrowing it to an item-id membership test.

⚠️ Session-ness is decided by `SESSION_TOKEN_RE` shape AND presence in the session
registry. Shape alone would let any 8-hex junk id take the `session has no open items`
branch. A registry that cannot be read refuses (`skip | registry unreadable`) rather
than falling back to shape — a silent fallback would let a registry-blind build pass
every case.

⚠️ Checked before building, 2026-12-12: `claude-wrapper manager-predispatch` is the other
pre-dispatch gate, and it is a different thing — it asks whether a *sweep* has moved
since the last snapshot, not whether a *wake line's token* names anything. It was read
and is not reused: the two gates answer different questions over different inputs.

Usage
-----
    gate-admit.py <token>                      # live store + live registry
    gate-admit.py <token> --items fixture.json # injectable item set (the flip test)
    gate-admit.py <token> --registry <dir>     # injectable session registry
"""

import argparse
import importlib.util
import json
import os
import re
import ssl
import subprocess
import sys
import urllib.error
import urllib.request

_HERE = os.path.dirname(os.path.abspath(__file__))

#: Where the open items live. Same default and override as `gate-answer-check.py`.
STORE = os.environ.get("ATTENTION_STORE_URL", "http://localhost:18080").rstrip("/")
TIMEOUT = float(os.environ.get("ATTENTION_STORE_TIMEOUT", "3"))

#: A SESSION token: a full session id, or the 8-hex prefix a wake line carries.
#: Kept identical to `gate-answer-check.py` — the two must agree on what a
#: session-shaped token is, or admission and the checker disagree about the same line.
SESSION_TOKEN_RE = re.compile(r"^(?:[0-9a-fA-F]{8}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-"
                              r"[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$")


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, os.path.join(_HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)


def _ssl_context():
    """A verified TLS context from the CA bundle `claude-wrapper ca-bundle` names.

    The resolver lives in Go (`pkg/cabundle`): it prints the first of `$SSL_CERT_FILE`
    and the platform bundle paths that parses to at least one certificate, or nothing
    when none does — then the interpreter's default context is kept.
    """
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "ca-bundle"], capture_output=True, text=True, timeout=5)
        cafile = (proc.stdout or "").strip()
    except (OSError, subprocess.SubprocessError):
        cafile = ""
    if not cafile:
        return None
    try:
        return ssl.create_default_context(cafile=cafile)
    except (OSError, ssl.SSLError):
        return None


def _get_json(url):
    """Parsed body, `{}` on a 404, `None` on any other failure."""
    try:
        with urllib.request.urlopen(
            url, timeout=TIMEOUT, context=_ssl_context()
        ) as resp:
            return json.load(resp)
    except urllib.error.HTTPError as err:
        return {} if err.code == 404 else None
    except (urllib.error.URLError, OSError, ValueError):
        return None


def read_open_items(path=None):
    """The OPEN item list, or `None` when it cannot be read.

    `path` reads a fixture of the same shape as `GET /api/1.0/attention` (a bare
    list, or `{"items": [...]}`) — the injectable item set the flip test moves an
    id into and out of, without touching the live store.
    """
    if path:
        try:
            with open(path, encoding="utf-8") as handle:
                data = json.load(handle)
        except (OSError, ValueError):
            return None
    else:
        data = _get_json("%s/api/1.0/attention" % STORE)
    if isinstance(data, dict):
        data = data.get("items")
    if not isinstance(data, list):
        return None
    return [it for it in data if isinstance(it, dict) and it.get("state") == "open"]


def expand_session_token(token, items):
    """The open items a SESSION token names — a full session id, or its 8-hex prefix.

    Same behaviour as `gate-answer-check.py`; see the long note there for why this
    expansion must not be narrowed to an item-id test.
    """
    if not isinstance(token, str) or not token:
        return []
    want = token.lower()
    prefix = len(want) == 8
    out = []
    for it in items or []:
        producer = str(it.get("producer_id") or "").lower()
        if not producer:
            continue
        if producer == want or (prefix and producer.startswith(want)):
            out.append(it)
    return out


def read_session_ids(registry=None):
    """Session ids the Claude Code registry lists, or `None` when unreadable."""
    mod = _load("session_ownership", "session-ownership.py")
    return mod.live_ids(registry)


def admit(token, items, sessions):
    """The admission verdict for one wake-line token.

    ⚠️ **An `hst:<item-id>` token carries its prefix, and the prefix is stripped here.** The
    dispatch rule names both shapes — `hst:<item-id>` from an older feed line and a bare
    `attention gate: <item-id>` from the wake job — so a token arriving with `hst:` still in it
    is a real item id wearing a prefix. Admitting only the bare form would drop every legacy
    gate, which is the same class of loss this program exists to prevent.
    """
    if not isinstance(token, str) or not token.strip():
        return "skip | not a store item"
    want = token.strip().lower()
    if want.startswith("hst:"):
        want = want[len("hst:"):].strip()
    if not want:
        return "skip | not a store item"

    # Filtered here as well as in `read_open_items`, deliberately: a closed card is not a
    # gate, and a caller that hands this function a raw store response must not get an
    # `admit` for one. A missing `state` is not open either.
    open_items = [it for it in items if it.get("state") == "open"]

    if want in {str(it.get("item_id") or "").lower() for it in open_items}:
        return "admit"
    if expand_session_token(want, open_items):
        return "admit"

    if not SESSION_TOKEN_RE.match(want):
        return "skip | not a store item"
    if sessions is None:
        return "skip | registry unreadable"
    if not any(str(sid).lower().startswith(want) for sid in sessions):
        return "skip | not a store item"
    return "skip | session has no open items"


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("token", nargs="?", default="",
                        help="the wake line's token: an item id, a session id, or its 8-hex prefix")
    parser.add_argument("--items", default="",
                        help="fixture JSON of store items, instead of the live store")
    parser.add_argument("--registry", default="",
                        help="session registry directory, instead of ~/.claude/sessions")
    args = parser.parse_args(argv)

    items = read_open_items(args.items or None)
    if items is None:
        print("skip | store unreadable")
        return 1
    verdict = admit(args.token, items, read_session_ids(args.registry or None))
    print(verdict)
    return 0 if verdict == "admit" else 1


if __name__ == "__main__":
    sys.exit(main())
