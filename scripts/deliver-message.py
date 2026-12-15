#!/usr/bin/env python3
"""Deliver one message or one gate answer to a live session, addressed by SESSION ID.

The defect this exists for: a live session with no row in `~/.claude/sessions/*.json`
cannot be reached. `SendMessage` addresses sessions by that registry, so it answers
`No agent named … is reachable` — and a manager holding only the session id then has no
channel at all to release the gate the worker is parked on. Measured 2026-11-15/16 on
three sessions (`694afb06`, `914849f9`, `33646d27`), each confirmed alive by its own
transcript while `SendMessage` refused it.

⚠️ **The registry is never read to GRANT a verdict.** Liveness comes from
`liveness-oracle.py --check` (heartbeat first); the message control comes from
`GET /api/1.0/sessions`. That sibling may consult `~/.claude/sessions/*.json` on its own
ABSENT-licensing path, so the accurate claim is: nothing here reads the registry to decide
a session is live, and a session missing from it is still deliverable.

⚠️ **A delivery is reported only when the wrapper accepted it, and acceptance is not
effect.** `POST …/message` answers 202 `{"status":"sent"}`, which means the turn was
queued, not that the worker acted on it. The caller reads the transcript for the effect.
A transport failure is reported as **delivery unknown**, never as "nothing delivered" —
a request that was written and then timed out may well have landed.

⚠️ **`--answer` and `--text` are mutually exclusive, and that split is the park.** A worker
parked on a permission gate or an `AskUserQuestion` is released through the answer route
with a `request_id`; a worker that is running and simply needs to be told something takes
the message route. Sending text at a parked worker leaves it parked, and answering a
worker that is not parked answers 409 — both are reported, neither is smoothed over.

Usage:
    deliver-message.py --session-id <uuid> --text "the gate is released; park and exit"
    deliver-message.py --session-id <uuid> --answer <request-id> --behavior deny \\
        --message "Manager answer, via supervisor: <option>"
    deliver-message.py --session-id <uuid> --text "…" --dry-run

Exit codes:
    0  delivered — the wrapper accepted it, or `--dry-run` resolved the channel
    1  refused — the session is not live, or the wrapper would not take it
    2  an instrument could not be read, or a transport failed; delivery is unknown
"""
import argparse
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

# The wrapper daemon's base, the same one every other supervisor script talks to.
WRAPPER_DEFAULT = "http://127.0.0.1:18090"

# The liveness reader, resolved from this file's own location rather than a hardcoded home
# path — a checkout anywhere works, and a missing sibling fails loudly instead of silently
# reading a different machine's copy.
HERE = os.path.dirname(os.path.abspath(__file__))
LIVENESS = os.path.join(HERE, "liveness-oracle.py")

# Every verdict `session-liveness.py --check` can print. AMBIGUOUS and MALFORMED are
# refusals about the ID, not about the instrument, and reading only the first three turned
# them into "instrument could not be read" — the wrong direction, since it sends the reader
# to look at the heartbeat store instead of at the id they typed.
VERDICTS = frozenset({"LIVE", "ABSENT", "UNKNOWN", "AMBIGUOUS", "MALFORMED"})


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    """Refuse a redirect instead of following it.

    `urlopen` follows a 3xx by default, so a proxy or a misrouted port could turn this
    POST into a request to somewhere else and still report success. A redirect here means
    the address is not what the caller thinks it is, which is a refusal.
    """

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


_OPENER = urllib.request.build_opener(_NoRedirect)


def _base_url():
    return os.environ.get("SUPERVISOR_WRAPPER_URL", WRAPPER_DEFAULT).rstrip("/")


def liveness(session_id):
    """(verdict, sibling's own line) or (None, reason) when the instrument could not be read.

    Delegated to `liveness-oracle.py` rather than reimplemented: that file owns the
    definition of liveness, and a second copy here would drift the moment either source
    changed.

    ⚠️ **The token and the exit code must agree.** The sibling's contract is exit 0 iff
    LIVE. Scanning text alone would let a stray `LIVE` line in a diagnostic decide "may I
    send", so a token is accepted only when the code corroborates it.
    """
    try:
        out = subprocess.run(
            [sys.executable, LIVENESS, "--check", session_id],
            capture_output=True,
            text=True,
            timeout=30,
        )
    except (OSError, subprocess.TimeoutExpired) as exc:
        return None, f"liveness check failed: {exc}"

    # ⚠️ The sibling writes `LIVE — …` to STDOUT but its non-LIVE verdicts to STDERR, and
    # exits non-zero for them. Reading stdout alone turns a genuine ABSENT into "instrument
    # unreadable" — measured 2026-11-16 on this script's first run. Both streams are read.
    for stream in (out.stdout or "", out.stderr or ""):
        for line in stream.splitlines():
            tokens = line.strip().split()
            if tokens and tokens[0] in VERDICTS:
                verdict = tokens[0]
                agrees = (out.returncode == 0) == (verdict == "LIVE")
                if not agrees:
                    return None, (
                        f"liveness verdict {verdict} disagrees with exit {out.returncode}; "
                        f"refusing to act on either"
                    )
                return verdict, line.strip()
    return None, "the liveness reader printed no recognisable verdict"


def roster_row(session_id):
    """(row, None) for the wrapper's row, (None, None) when it holds none, (None, why) on
    a read failure.

    The three outcomes are distinct on purpose: a wrapper that cannot be read is an
    instrument failure (exit 2), while a wrapper that answers and does not hold the session
    is a refusal (exit 1). Collapsing them makes a dead wrapper look like a missing session.
    """
    url = f"{_base_url()}/api/1.0/sessions"
    try:
        with urllib.request.urlopen(url, timeout=10) as resp:
            rows = json.load(resp)
    except (urllib.error.URLError, OSError, ValueError) as exc:
        return None, f"roster read failed: {exc}"
    if not isinstance(rows, list):
        return None, f"roster answered {type(rows).__name__}, not a list of sessions"
    for row in rows:
        if isinstance(row, dict) and row.get("id") == session_id:
            return row, None
    return None, None


def post(path, payload):
    """POST one body and return (status, decoded-body-or-raw-text, transport-failed).

    A non-2xx is returned rather than raised — the caller needs the status and the
    wrapper's own message to report why nothing was delivered. A transport failure is
    flagged separately because the request may already have been written.
    """
    data = json.dumps(payload).encode()
    req = urllib.request.Request(
        _base_url() + path, data=data, headers={"Content-Type": "application/json"}
    )
    try:
        with _OPENER.open(req, timeout=30) as resp:
            return resp.status, _decode(resp.read()), False
    except urllib.error.HTTPError as exc:
        return exc.code, _decode(exc.read()), False
    except (urllib.error.URLError, OSError) as exc:
        return 0, str(exc), True


def mcp_call(name, arguments):
    """Call one MCP tool on the wrapper and return (result, None) or (None, why).

    The wrapper serves MCP at `/supervisor/mcp` over plain JSON-RPC and needs no
    handshake for a single call — measured 2026-11-17, `tools/list` answered a bare POST.
    Kept deliberately tiny: this file needs one tool, not a client library.
    """
    body = {"jsonrpc": "2.0", "id": 1, "method": "tools/call",
            "params": {"name": name, "arguments": arguments}}
    req = urllib.request.Request(
        _base_url() + "/supervisor/mcp",
        data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json",
                 "Accept": "application/json, text/event-stream"},
    )
    # ⚠️ **Three outcomes, and the third is the dangerous one.** A transport failure or an
    # unparseable reply means the request may already have been executed — reporting it as
    # "nothing sent" invites the caller to retry and deliver twice. So it is flagged
    # separately and mapped to exit 2 / "delivery unknown", the same shape the REST path
    # uses. An HTTP error is a different thing: the server answered, so it did not act.
    try:
        with _OPENER.open(req, timeout=120) as resp:
            reply = json.loads(resp.read())
    except urllib.error.HTTPError as exc:
        return None, f"HTTP {exc.code}: {_decode(exc.read())}", False
    except (urllib.error.URLError, OSError, ValueError) as exc:
        return None, str(exc), True
    if "error" in reply:
        return None, reply["error"], False
    result = reply.get("result")
    if isinstance(result, dict) and result.get("isError"):
        return None, result, False
    return result, None, False


def _decode(raw):
    try:
        return json.loads(raw)
    except ValueError:
        return raw.decode(errors="replace") if isinstance(raw, bytes) else raw


def _accepted(status, body, is_answer):
    """Whether the wrapper took it — status and body, not status alone.

    The message route documents 202 `{"status":"sent"}`. A bare 200 from something that is
    not the wrapper would otherwise read as a delivery, which is the "success without
    evidence" shape this file exists to avoid. The answer route's success status is not
    documented, so a 2xx is accepted there but the body is still reported.
    """
    if is_answer:
        return 200 <= status < 300
    if status != 202:
        return False
    return isinstance(body, dict) and body.get("status") == "sent"


def _mcp_text(result):
    """The text of an MCP result's first content block, or None."""
    if not isinstance(result, dict):
        return None
    blocks = result.get("content")
    if not isinstance(blocks, list) or not blocks:
        return None
    first = blocks[0]
    return first.get("text") if isinstance(first, dict) else None


# Fragments a daemon pane-send error carries when the keystrokes may already have reached
# the pane (`pkg.ComposerBusyError` in `pkg/tab.go`: "never showed the message as
# submitted … the keystrokes reached the pty"). An `isError` MCP result carrying one of
# these is delivery UNKNOWN — the message may have run — so it must never be retried
# through the WezTerm pane, which would type and submit it a second time.
_UNCERTAIN_DELIVERY_MARKERS = (
    "never showed the message as submitted",
    "keystrokes reached the pty",
)


def _mcp_error_uncertain(error):
    """True when a send_agent_message error may already have delivered the message."""
    if isinstance(error, dict):
        text = _mcp_text(error) or json.dumps(error)
    else:
        text = str(error or "")
    low = text.lower()
    return any(marker in low for marker in _UNCERTAIN_DELIVERY_MARKERS)


def _mcp_delivery_verdict(result):
    """`delivered` / `refused` / `unknown` from the tool's own hand-back.

    ⚠️ **A non-error result is not a delivery.** `send_agent_message` answers a headless
    worker with a *successful* hand-back carrying `sent: false` and the registry name it would
    be reached by — measured 2026-11-17, and the reason its own docstring records that the
    call produces no turn. Reading `result is not None` as delivered therefore reports a
    message that reached nobody: the success-without-evidence shape this file exists to
    remove, pointing the wrong way.

    An explicit `sent: true` (or `delivered: true`) is the only positive signal, and
    `sent: false` is a refusal. A hand-back carrying neither is `unknown` — the shape is not
    documented, and guessing in either direction is what this function replaces.
    """
    raw = _mcp_text(result)
    try:
        payload = json.loads(raw) if raw else None
    except ValueError:
        payload = None
    if isinstance(payload, dict):
        # ⚠️ **`delivered` is read before `sent`, because it is the more specific field.**
        # A pane hand-back carries `sent: true` *beside* `delivered: false` when the turn
        # stranded, so a `sent`-first read turns that into exactly the false success this
        # function exists to remove. Where `delivered` is present it decides; `sent` is the
        # fallback for the hand-back shapes that carry only one of the two.
        for key in ("delivered", "sent"):
            if key not in payload:
                continue
            value = payload[key]
            if value is True:
                return "delivered"
            if value is False:
                return "refused"
            # ⚠️ **`delivered` is a tri-state STRING on the wrapper's pane hand-back**
            # (`delivered: 'unverified'`), not only a boolean. A present but unrecognized
            # value is a verdict in its own right and must NOT fall through to `sent`:
            # `delivered: 'unverified'` beside `sent: true` is the unconfirmed-submit
            # shape, and reading it as delivered re-introduces the false success this
            # function exists to remove.
            if isinstance(value, str):
                normalized = value.strip().lower()
                if normalized in ("true", "delivered"):
                    return "delivered"
                if normalized in ("false", "refused"):
                    return "refused"
            return "unknown"
    return "unknown"


def resolve_agent_handle(session_id):
    """The roster's `agent_id` for this session — the handle `send_agent_message` takes.

    ⚠️ **`agent_id` is not always the session uuid, so it is read from the roster, never
    assumed.** Measured 2026-11-18 over the live roster's 74 rows: 58 carried
    `agent_id == session_id`, and 16 carried `<uuid>~<sid8>` — the foreign/rehydrated form.
    Passing the bare uuid therefore works for a worker this daemon spawned and answers
    `agent "<uuid>" is not one this daemon created` for the rest, which is a delivery that
    silently reaches nobody.

    Returns `(handle, None)` on success and `(None, why)` otherwise.
    """
    result, error, unknown = mcp_call("list_agents", {})
    if unknown:
        return None, "no response from the wrapper while resolving the agent handle"
    if error is not None:
        return None, "list_agents failed: %s" % (error,)
    raw = _mcp_text(result)
    try:
        rows = json.loads(raw) if raw else None
    except ValueError:
        rows = None
    if not isinstance(rows, list):
        return None, "list_agents returned an unreadable roster"
    for row in rows:
        if not isinstance(row, dict):
            continue
        if session_id in (row.get("session_id"), row.get("agent_id")):
            handle = row.get("agent_id")
            if handle:
                return handle, None
    return None, "the roster holds no row for %s" % session_id


# The Claude Code session registry — `<pid>.json` per live session — read only to locate a
# session's terminal (pid -> tty -> WezTerm pane), never to decide liveness.
SESSIONS_DIR = os.path.expanduser("~/.claude/sessions")

# Pane-lookup retries: a transient wezterm/ps read failure must not end a delivery the
# same read answers seconds later (the rule `pkg.ResolvePane` carries).
PANE_ATTEMPTS = 4
PANE_RETRY_DELAY = 2.0
PANE_TRANSIENT_MISSES = frozenset({"wezterm-unreadable", "tty-unreadable"})

# Pane send bounds, mirroring the daemon's long-idle send (`pkg.SendWhenReadyWith`):
# composer-readiness wait, confirmation wait, submit attempts, and the pause the daemon
# puts between typing the text and pressing Enter.
PANE_READY_TIMEOUT = 8.0
PANE_CONFIRM_TIMEOUT = 8.0
PANE_POLL_INTERVAL = 0.25
PANE_SEND_ATTEMPTS = 2
PANE_SUBMIT_DELAY = 1.0

_CENSUS = None


def _census():
    """`plugin-version-census.py`, loaded by path — it owns the pane readers this fallback
    uses (`wezterm_panes`, `_pid_ttys`, `pane_is_ready`, `_plain`), so the composer
    readiness rule cannot drift from the reload lever's."""
    global _CENSUS
    if _CENSUS is None:
        import importlib.util
        path = os.path.join(HERE, "plugin-version-census.py")
        spec = importlib.util.spec_from_file_location("plugin_version_census", path)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        _CENSUS = mod
    return _CENSUS


def session_pids(session_id, sessions_dir=None):
    """The pids of the session's own registry records (`~/.claude/sessions/*.json`)."""
    directory = sessions_dir or SESSIONS_DIR
    target = str(session_id or "").strip().lower()
    if not target:
        return []
    try:
        names = os.listdir(directory)
    except OSError:
        return []
    pids = []
    for name in names:
        if not name.endswith(".json"):
            continue
        try:
            with open(os.path.join(directory, name), encoding="utf-8") as fh:
                rec = json.load(fh)
        except (OSError, ValueError):
            continue
        if not isinstance(rec, dict):
            continue
        if str(rec.get("sessionId") or "").strip().lower() != target:
            continue
        pid = rec.get("pid")
        if isinstance(pid, int) and not isinstance(pid, bool):
            pids.append(pid)
    return pids


def find_pane(session_id, census=None, sessions_dir=None):
    """(pane_id, "") for the pane whose tty the session's pid holds, else ("", reason).

    The join runs FROM the session — registry record -> pid -> tty -> the pane with that
    `tty_name` — the same rule `pkg.FindPane` and `jump.py` use. A session with no
    registry entry, no tty, or no matching pane resolves none, never a guess.
    """
    census = census or _census()
    panes = census.wezterm_panes()
    if panes is None:
        return "", "wezterm-unreadable"
    pids = session_pids(session_id, sessions_dir=sessions_dir)
    if not pids:
        return "", "no-registry-entry"
    ttys = census._pid_ttys(pids)
    if ttys is None:
        return "", "tty-unreadable"
    wanted = {(tty or "").replace("/dev/", "") for tty in ttys.values() if tty}
    if not wanted:
        return "", "no-tty"
    for pane_id, info in panes.items():
        tty = (info.get("tty") or "").replace("/dev/", "")
        if tty and tty in wanted:
            return str(pane_id), ""
    return "", "tty-not-a-pane"


def pane_for_session(session_id, census=None, sessions_dir=None, sleep=None):
    """`find_pane`, retried on a transient read failure (wezterm or ps)."""
    sleep = sleep or time.sleep
    pane, reason = find_pane(session_id, census=census, sessions_dir=sessions_dir)
    attempt = 1
    while pane == "" and reason in PANE_TRANSIENT_MISSES and attempt < PANE_ATTEMPTS:
        sleep(PANE_RETRY_DELAY)
        pane, reason = find_pane(session_id, census=census, sessions_dir=sessions_dir)
        attempt += 1
    return pane, reason


def _pane_read(pane_id):
    """The pane's recent visible screen (escape-laden), or None when the read failed."""
    try:
        proc = subprocess.run(
            ["wezterm", "cli", "get-text", "--escapes", "--pane-id", str(pane_id)],
            capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.SubprocessError):
        return None
    return proc.stdout if proc.returncode == 0 else None


def _pane_send_text(pane_id, payload):
    """Type `payload` into the pane without activating it. `(ok, why)`."""
    try:
        proc = subprocess.run(
            ["wezterm", "cli", "send-text", "--pane-id", str(pane_id), "--no-paste", payload],
            capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.SubprocessError) as exc:
        return False, f"send-text failed: {exc}"
    if proc.returncode != 0:
        return False, f"send-text exited {proc.returncode}: {proc.stderr.strip()}"
    return True, ""


def _submission_head(message):
    """The first non-empty line of `message`, trimmed, capped at 40 chars — the echo anchor."""
    for line in str(message or "").splitlines():
        stripped = line.strip()
        if stripped:
            return stripped[:40]
    return ""


def _submission_confirmed(screen, message, census):
    """True when the pane shows the echoed message with a prompt glyph on a later line.

    Mirrors `pkg.SubmissionConfirmedVisible`: the empty composer is NOT the signal (it is
    also what a pane shows before anything was typed), and the screen is read with
    `--escapes`, so escapes are stripped before matching.
    """
    head = _submission_head(message)
    if not head or screen is None:
        return False
    seen = False
    for line in census._plain(screen).splitlines():
        if not seen:
            if head in line:
                seen = True
            continue
        if line.strip().startswith("❯"):
            return True
    return False


def pane_deliver(pane_id, text, census=None, read=None, send=None, sleep=None, now=None):
    """Type `text` into an idle WezTerm pane and confirm it submitted.

    Returns `(verdict, detail)` with verdict `delivered` / `refused` / `unknown`.
    `delivered` requires the pane's own confirmation — the echoed message followed by a
    prompt glyph — never `send-text`'s exit code, which reports only that keystrokes
    reached the pty. A composer holding typed text is refused, never concatenated with ours.
    """
    census = census or _census()
    read = read or _pane_read
    send = send or _pane_send_text
    sleep = sleep or time.sleep
    now = now or time.time

    deadline = now() + PANE_READY_TIMEOUT
    while True:
        screen = read(pane_id)
        if screen is not None and census.pane_is_ready(screen):
            break
        if now() >= deadline:
            return "refused", "composer not empty — pane not idle at a prompt"
        sleep(PANE_POLL_INTERVAL)

    ok, why = send(pane_id, text)
    if not ok:
        return "refused", why
    sleep(PANE_SUBMIT_DELAY)
    ok, why = send(pane_id, "\r")
    if not ok:
        return "unknown", why
    sends = 1
    while True:
        deadline = now() + PANE_CONFIRM_TIMEOUT
        while now() < deadline:
            if _submission_confirmed(read(pane_id), text, census):
                return "delivered", ""
            sleep(PANE_POLL_INTERVAL)
        if sends >= PANE_SEND_ATTEMPTS:
            break
        ok, why = send(pane_id, "\r")
        if not ok:
            return "unknown", why
        sends += 1
    return "unknown", (
        f"pane {pane_id} never showed the message as submitted after {sends} send attempts"
    )


def _deliver_via_pane(session_id, text, verdict, controls):
    """The local-pane fallback: `(pane_verdict, pane_id, detail)`.

    A live local tab the daemon holds no spawn-ledger row for — the operator-kept Fleet
    Manager is the case — is reachable through its WezTerm pane (session registry pid ->
    tty -> pane), the same channel the manager wake uses. Prints the delivery JSON and
    returns `("delivered", pane_id, "")` only when the pane confirms the submit. `unknown`
    means the keystrokes may have landed and the submit could not be confirmed — the caller
    maps it to exit 2 (delivery unknown), never exit 1, because a retry could deliver twice.
    """
    pane_id, _pane_why = pane_for_session(session_id)
    if not pane_id:
        return "", "", ""
    pane_verdict, pane_detail = pane_deliver(pane_id, text)
    if pane_verdict != "delivered":
        return pane_verdict, pane_id, pane_detail
    print(json.dumps({"session_id": session_id, "liveness": verdict,
                      "controls": controls, "channel": "pane",
                      "pane_id": pane_id, "delivered": True, "delivery": "delivered"}))
    return "delivered", pane_id, ""


REACH = """\
Reach — which sessions this script delivers to:
  1. wrapper roster — a session in GET /api/1.0/sessions takes the wrapper's own route,
     and --text needs that row to carry the `message` control;
  2. list_agents only — a session the wrapper roster does not hold but the daemon's MCP
     list_agents does (a live tab manager is this case) takes the send_agent_message
     fallback, and is delivered only when the hand-back says sent/delivered;
  3. local pane — when the daemon's send_agent_message refuses a live local tab it holds
     no spawn-ledger row for (the operator-kept Fleet Manager is the case), the message is
     typed into the session's WezTerm pane (registry pid -> tty -> pane), delivered only
     when the pane shows the echoed message with a prompt glyph below it;
  4. neither roster and no pane — a session in none of these is refused, exit 1, with a
     REFUSED: line.
--answer and --nudge have no fallback: they still refuse a session absent from the
wrapper roster.
"""


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0],
                                     epilog=REACH)
    parser.add_argument("--session-id", required=True, help="the session uuid to deliver to")
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--text", help="a message to hand the running worker as one turn")
    mode.add_argument("--answer", metavar="REQUEST_ID", help="release the gate on this request id")
    parser.add_argument("--behavior", choices=("allow", "deny"), help="required with --answer")
    parser.add_argument("--message", help="the text carried with an answer")
    parser.add_argument(
        "--nudge",
        action="store_true",
        help="use the fire-and-forget REST route instead of a real turn (see the docstring)",
    )
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="resolve the channel and print the verdict, delivering nothing",
    )
    args = parser.parse_args()

    # `is not None`, never truthiness: `--text ""` is falsy, and a truthiness test would
    # fall through to the answer branch and POST a payload with `request_id: null`.
    is_answer = args.answer is not None
    if not is_answer and not args.text:
        print("REFUSED: --text must not be empty", file=sys.stderr)
        return 1
    if is_answer and not args.answer:
        print("REFUSED: --answer must not be empty", file=sys.stderr)
        return 1
    if is_answer and not args.behavior:
        print("REFUSED: --answer requires --behavior allow|deny", file=sys.stderr)
        return 1
    if not is_answer and (args.behavior or args.message):
        # Silently dropping these is how a caller believes a message was carried when it
        # was not — the flags only mean anything on the answer route.
        print("REFUSED: --behavior and --message only apply with --answer", file=sys.stderr)
        return 1

    verdict, detail = liveness(args.session_id)
    if verdict is None:
        print(f"REFUSED: {detail}; nothing sent", file=sys.stderr)
        return 2
    if verdict != "LIVE":
        # ABSENT, UNKNOWN, AMBIGUOUS and MALFORMED are different facts and all refuse here.
        # The sibling's own line is echoed so the caller gets its hint (a longer id, a
        # malformed id) rather than a verdict with the reason stripped off.
        print(f"REFUSED: {detail}", file=sys.stderr)
        return 1

    row, why = roster_row(args.session_id)
    if why is not None:
        print(f"REFUSED: {why}; nothing sent", file=sys.stderr)
        return 2
    # ⚠️ **A session the wrapper roster does not hold is not a dead end.** The wrapper's
    # `GET /api/1.0/sessions` and the supervisor daemon's MCP `list_agents` are two
    # different rosters, and a live tab manager (started by hand, no wrapper ledger row)
    # appears only in the second — measured 2026-12-04: the goal manager `d8f4586e` was
    # absent from the 37-row wrapper roster and present in the 52-row daemon roster, this
    # branch refused it, and `send_agent_message` reached it (`sent: true`, `pane_id: 559`).
    # The fallback below is a second lookup, not a reconciliation: the wrapper roster stays
    # first and authoritative, and the daemon registry is consulted only when it holds no
    # row. `--answer` and `--nudge` have no MCP arm, so they still refuse here.
    if row is None and (is_answer or args.nudge):
        print(f"REFUSED: the wrapper holds no row for {args.session_id}; nothing sent",
              file=sys.stderr)
        return 1

    controls = row.get("controls") if row is not None else []
    controls = controls if isinstance(controls, list) else []
    if not is_answer and row is not None and "message" not in controls:
        print(
            f"REFUSED: {args.session_id} is live but offers no message control "
            f"(controls={controls}); nothing sent",
            file=sys.stderr,
        )
        return 1

    # The id is caller-supplied and goes into a URL path. Quoting it stops a `/`, `?` or
    # `#` from changing which route is called.
    quoted = urllib.parse.quote(args.session_id, safe="")
    if not is_answer:
        path, payload = f"/api/1.0/sessions/{quoted}/message", {"text": args.text}
    else:
        path = f"/api/1.0/sessions/{quoted}/answer"
        payload = {"request_id": args.answer, "behavior": args.behavior}
        if args.message:
            payload["message"] = args.message

    # ⚠️ **Two routes, and only one of them delivers a turn.** The REST `…/message` route
    # answers 202 and is fire-and-forget by design — the wrapper's own `pkg/mcptools.go`
    # says it "cannot delegate to the REST message route: POST …/message answers 202
    # {"status":"sent"} and carries no answer". Measured 2026-11-17: a 202 was accepted
    # while the worker was mid-turn, and the text never became a turn in its transcript.
    # So a real turn goes over MCP `send_agent_message`; `--nudge` keeps REST for a bare poke.
    #
    # ⚠️ **The exposed tool is `send_agent_message`, not `send_message`.** `tools/list` on the
    # live daemon returns `spawn_agent, send_agent_message, list_agents, agent_status,
    # stop_agent, answer_permission, …` — a call to `send_message` fails `unknown tool`, and
    # it did so on every invocation of the 0.332.0–0.337.3 builds (measured 2026-11-17).
    #
    # ⚠️ **The arguments are `agent_id` and `text`, read from the live `tools/list`
    # inputSchema rather than from prose.** That schema marks exactly those two required and
    # describes `text` as "the user turn to send"; `text` is therefore the MCP tool's key, not
    # only the REST route's. The handle itself is resolved by `resolve_agent_handle` — see its
    # docstring for why the session uuid cannot be passed through unchecked.
    #
    # ⚠️ **A successful call is still not proof of a delivered turn.** Measured the same day
    # on a headless worker: `send_agent_message` returned no result and the worker's
    # transcript kept exactly one user turn — its spawn prompt. Report the call's own
    # outcome, never a delivery this route cannot evidence.
    use_mcp = not is_answer and not args.nudge
    channel = "send_agent_message" if use_mcp else "rest"

    if args.dry_run:
        payload = {"session_id": args.session_id, "liveness": verdict,
                   "controls": controls, "path": path, "channel": channel,
                   "delivered": False, "dry_run": True}
        # ⚠️ **The dry-run resolves the CHANNEL, and for a roster-less session the channel is
        # only real if the daemon registry holds a row.** Printing `send_agent_message` for a
        # session in NEITHER roster is the false success this file exists to remove: the real
        # send refuses it at `resolve_agent_handle`, so a dry-run that reported a channel would
        # promise a delivery that cannot happen. A session in neither roster therefore refuses
        # here too, with the exit code the send would use.
        if use_mcp and row is None:
            handle, why = resolve_agent_handle(args.session_id)
            if handle is None:
                print(json.dumps({**payload, "error": why}))
                print(f"REFUSED: {why}", file=sys.stderr)
                return 1
            payload["agent_id"] = handle
        print(json.dumps(payload))
        return 0

    if use_mcp:
        handle, why = resolve_agent_handle(args.session_id)
        if handle is None:
            pane_verdict, pane_id, pane_detail = _deliver_via_pane(
                args.session_id, args.text, verdict, controls)
            if pane_verdict == "delivered":
                return 0
            if pane_verdict == "unknown":
                print(json.dumps({"session_id": args.session_id, "liveness": verdict,
                                  "controls": controls, "channel": "pane",
                                  "pane_id": pane_id, "delivered": None,
                                  "delivery": "unknown"}))
                print(f"REFUSED: pane {pane_id} fallback delivery unknown: {pane_detail}",
                      file=sys.stderr)
                return 2
            print(json.dumps({"session_id": args.session_id, "channel": channel,
                              "delivered": False, "error": why}))
            if pane_id:
                print(f"REFUSED: pane {pane_id} fallback did not deliver: {pane_detail}",
                      file=sys.stderr)
            print(f"REFUSED: {why}", file=sys.stderr)
            return 1
        result, error, unknown = mcp_call("send_agent_message",
                                          {"agent_id": handle, "text": args.text})
        if unknown:
            # The request may have been executed. Saying "nothing sent" here would invite a
            # retry and a second delivery, so the outcome is reported as unknown (exit 2).
            print(json.dumps({"session_id": args.session_id, "channel": channel,
                              "delivered": None, "delivery": "unknown", "error": error}))
            print("REFUSED: no response from the wrapper; delivery unknown", file=sys.stderr)
            return 2
        delivery = _mcp_delivery_verdict(result) if error is None else (
            "unknown" if _mcp_error_uncertain(error) else "refused")
        print(json.dumps({"session_id": args.session_id, "liveness": verdict,
                          "controls": controls, "channel": channel,
                          "delivered": {"delivered": True, "refused": False}.get(delivery),
                          "delivery": delivery,
                          "result": result if error is None else error}))
        if delivery == "delivered":
            return 0
        if delivery == "unknown":
            print("REFUSED: the wrapper answered without a delivery signal; delivery unknown",
                  file=sys.stderr)
            return 2
        # The MCP arm definitively did not deliver (a refusal or an error, never a
        # transport-unknown — a retry there could deliver twice). A live local tab the
        # daemon holds no ledger row for is still reachable through its WezTerm pane.
        pane_verdict, pane_id, pane_detail = _deliver_via_pane(
            args.session_id, args.text, verdict, controls)
        if pane_verdict == "delivered":
            return 0
        if pane_verdict == "unknown":
            print(json.dumps({"session_id": args.session_id, "liveness": verdict,
                              "controls": controls, "channel": "pane",
                              "pane_id": pane_id, "delivered": None,
                              "delivery": "unknown"}))
            print(f"REFUSED: pane {pane_id} fallback delivery unknown: {pane_detail}",
                  file=sys.stderr)
            return 2
        if pane_id:
            print(f"REFUSED: pane {pane_id} fallback did not deliver: {pane_detail}",
                  file=sys.stderr)
        print(f"REFUSED: send_agent_message did not deliver: {error or _mcp_text(result)}",
              file=sys.stderr)
        return 1

    status, body, transport_failed = post(path, payload)
    if transport_failed:
        # The request may have been written before the failure. Saying "nothing delivered"
        # here would assert an absence this side cannot observe.
        print(json.dumps({"session_id": args.session_id, "path": path,
                          "delivered": None, "delivery": "unknown", "error": body}))
        print("REFUSED: no response from the wrapper; delivery unknown", file=sys.stderr)
        return 2

    delivered = _accepted(status, body, is_answer)
    print(json.dumps({"session_id": args.session_id, "liveness": verdict,
                      "controls": controls, "path": path, "http_status": status,
                      "delivered": delivered, "body": body}))
    if not delivered:
        print(f"REFUSED: the wrapper answered {status}; nothing delivered", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
