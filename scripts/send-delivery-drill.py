#!/usr/bin/env python3
"""Reproduce the swallowed-submit drop, and prove it is the pane's state, not the text.

The defect: `send_agent_message` returns `{sent: true}` whenever `send-text` reaches the
pty, whether or not the Enter submitted. A pane that is mid-turn still shows an EMPTY
composer, so `waitUntilReady` calls it ready, the keystrokes land, and the TUI discards
the Enter while it is still processing.

This drill produces the two transcripts the task requires:
  BUSY  — text typed while the pane is mid-turn: expected to strand in the composer
  IDLE  — the same text typed once the pane is idle: expected to submit

Both runs read the pane back with `get-text`, so the verdict is the pane's own state
rather than the send's exit code — the exact confusion this defect is made of.

Usage:
    send-delivery-drill.py --pane-id 940 --i-spawned-this-pane
    send-delivery-drill.py --pane-id 940 --i-spawned-this-pane --busy-wait 2.0

⚠️ IT TYPES INTO THE PANE, so the pane must be one YOU spawned for this drill and will
close afterwards. `--i-spawned-this-pane` is required precisely because that is not
something this script can check: it cannot tell a throwaway fixture from the operator's
own working session, and the first version of this file said "a pane the caller already
owns" — which is how a drill once typed nine messages into a live operator session.
Never point it at a pane you did not create.
"""
import argparse, importlib.util, json, os, subprocess, sys, time
import urllib.error, urllib.parse, urllib.request

MARKER = "SEND-DELIVERY-DRILL"
_HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(_HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


store_tls = _load("store_tls", "store-tls.py")

WRAPPER_BASE_ENV = "SUPERVISOR_WRAPPER_URL"
WRAPPER_DEFAULT_BASE = "http://localhost:18090"
WRAPPER_TIMEOUT = 20


def _wrapper_base():
    raw = (os.environ.get(WRAPPER_BASE_ENV) or WRAPPER_DEFAULT_BASE).strip()
    parsed = urllib.parse.urlparse(raw)
    host = (parsed.hostname or "").lower()
    if (
        parsed.scheme not in ("http", "https")
        or not parsed.netloc
        or host not in ("localhost", "127.0.0.1", "::1")
        or parsed.username is not None
        or parsed.password is not None
    ):
        return WRAPPER_DEFAULT_BASE
    return f"{parsed.scheme}://{parsed.netloc}"


def _wrapper_get(path, timeout=WRAPPER_TIMEOUT):
    """GET one claude-wrapper pane route, returning (status, text)."""
    req = urllib.request.Request(_wrapper_base() + path, method="GET")
    try:
        with urllib.request.urlopen(req, timeout=timeout, context=store_tls._ssl_context()) as resp:
            return resp.status, resp.read().decode("utf-8")
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read().decode("utf-8", "replace")


def _wrapper_post(path, body=None, timeout=WRAPPER_TIMEOUT):
    """POST one claude-wrapper pane route, returning (status, text)."""
    data = None
    headers = {}
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["content-type"] = "application/json"
    req = urllib.request.Request(_wrapper_base() + path, data=data, headers=headers, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=timeout, context=store_tls._ssl_context()) as resp:
            return resp.status, resp.read().decode("utf-8")
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read().decode("utf-8", "replace")


def pane_text(pane_id, scrollback=200):
    """The pane's text including `scrollback` lines above the screen, or None on failure."""
    try:
        status, body = _wrapper_get(f"/api/1.0/panes/{pane_id}/text?scrollback={int(scrollback)}")
    except Exception:
        return None
    if status != 200:
        return None
    try:
        return json.loads(body)["text"]
    except (ValueError, KeyError, TypeError):
        return None


def composer(pane_id):
    """The last line drawn with the prompt glyph — the same rule as server/tab.mjs."""
    text = pane_text(pane_id)
    if text is None:
        return None
    for line in reversed(text.splitlines()):
        if line.startswith("❯"):
            return line[1:].strip()
    return None


def pane_exists(pane_id):
    try:
        status, body = _wrapper_get("/api/1.0/panes")
        if status != 200:
            return False
        return any(str(p.get("pane_id")) == str(pane_id) for p in json.loads(body)["panes"])
    except Exception:
        return False


def type_and_enter(pane_id, text):
    """What sendToPane does: frame the message with \\r and push it in one write.

    No activation — the send reaches a background tab, and activating would steal the
    operator's focus mid-keystroke (measured 2026-11-09).
    """
    try:
        status, body = _wrapper_post(f"/api/1.0/panes/{pane_id}/text", {"text": f"{text}\r"})
    except Exception as exc:
        return subprocess.CompletedProcess(args=[], returncode=1, stdout="", stderr=str(exc))
    return subprocess.CompletedProcess(
        args=[], returncode=0 if 200 <= status < 300 else 1, stdout=body, stderr=""
    )


def observe(pane_id, seconds):
    """Watch for the submit: the composer clears and the text leaves the input box."""
    deadline = time.time() + seconds
    while time.time() < deadline:
        c = composer(pane_id)
        if c is None:
            return {"composer": None, "cleared": None}
        if c == "":
            return {"composer": c, "cleared": True}
        time.sleep(0.25)
    return {"composer": composer(pane_id), "cleared": False}


def run(pane_id, label, settle, prime=None):
    if prime:
        # The condition is a pane that is MID-TURN. Sleeping before typing cannot create
        # one, so the busy run starts a turn of its own and races the Enter against it.
        print(f"   priming a turn: {prime!r}")
        type_and_enter(pane_id, prime)
        if settle:
            print(f"   waiting {settle}s so the turn is in flight...")
            time.sleep(settle)
    before = pane_text(pane_id)
    text = f"{MARKER} {label}"
    res = type_and_enter(pane_id, text)
    print(f"   send-text exit: {res.returncode} (0 = keystrokes reached the pty)")
    seen = observe(pane_id, 6)
    after = pane_text(pane_id)
    stranded = bool(seen["composer"]) and MARKER in (seen["composer"] or "")
    return {
        "label": label,
        "exit_code": res.returncode,
        "composer_after": seen["composer"],
        "cleared": seen["cleared"],
        "stranded": stranded,
        "text_visible": bool(after) and text in after,
        "before_tail": (before or "").splitlines()[-3:],
        "after_tail": (after or "").splitlines()[-3:],
    }


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--pane-id", required=True)
    ap.add_argument("--i-spawned-this-pane", action="store_true",
                    help="required: affirm the pane was spawned for this drill, not a live session")
    ap.add_argument("--busy-wait", type=float, default=1.5,
                    help="seconds to wait after priming, so the turn is still in flight")
    ap.add_argument("--prime", default="Count slowly from 1 to 40, one number per line.",
                    help="prompt used to put the pane mid-turn for the busy run")
    ap.add_argument("--out", default=None, help="write both transcripts here as JSON")
    args = ap.parse_args()

    if not args.i_spawned_this_pane:
        print("REFUSED: pass --i-spawned-this-pane to affirm you spawned this pane for the "
              "drill. It types into the pane, so it must never target a live working session.")
        return 2

    if not pane_exists(args.pane_id):
        print(f"FAIL: pane {args.pane_id} does not exist — an unreadable pane is not a clean one")
        return 2

    results = []
    print(f"pane {args.pane_id}: BUSY run (Enter raced against an in-flight turn)")
    results.append(run(args.pane_id, "busy", args.busy_wait, prime=args.prime))

    print(f"pane {args.pane_id}: IDLE run (same text, pane settled)")
    results.append(run(args.pane_id, "idle", 0))

    print()
    for r in results:
        print(f"[{r['label']}] exit={r['exit_code']} cleared={r['cleared']} "
              f"stranded={r['stranded']} text_visible={r['text_visible']}")
        print(f"   composer after: {r['composer_after']!r}")

    busy, idle = results
    reproduced = busy["exit_code"] == 0 and busy["stranded"]
    control_ok = idle["exit_code"] == 0 and idle["cleared"] and not idle["stranded"]
    print()
    if reproduced and control_ok:
        print("RESULT: REPRODUCED — busy run returned exit 0 with the text still in the "
              "composer; idle run submitted. The condition is the pane's turn state.")
    elif reproduced:
        print("RESULT: PARTIAL — busy run stranded, but the idle control did not submit; "
              "the run is not yet evidence (a probe that cannot pass proves nothing).")
    else:
        print("RESULT: NOT REPRODUCED — the busy run did not strand. Do not record this "
              "as evidence; raise --busy-wait and retry.")

    if args.out:
        with open(args.out, "w", encoding="utf-8") as fh:
            json.dump(results, fh, indent=2)
        print(f"transcripts: {args.out}")

    return 0 if (reproduced and control_ok) else 1


if __name__ == "__main__":
    sys.exit(main())
