#!/usr/bin/env python3
"""worker-question-router — `PreToolUse` on `AskUserQuestion`: a worker's question reaches its manager.

THE DEFECT. `recurring-gates.py --by-answerer` reads, for the window
`2026-11-10→11-17`, **160 of 290** worker question opens answered `in-pane` — the
operator's own keystroke in the worker's tab. The headless answer path is proven
(`Manager answer, via supervisor:`), but a tab worker's `AskUserQuestion` renders
a modal in its pane and nothing offers a manager a way to answer it. So SC8's
target of 0 direct worker→operator question gates is unreachable while tabs ask.

WHY A `PreToolUse` DENY AND NOT A STORE CARD ALONE. A card the manager answers
does not reach the worker: the worker is sitting on a rendered modal. `PreToolUse`
is the only hook event that fires **before** the modal draws and whose deny text
is handed to the model as the tool result — which is exactly the channel the
global rules already read (`Supervisor Deny Is Operator Answer`, `Supervisor
Manager Answer Prefix`). So this hook blocks the call, posts the question as an
attention card for the covering manager, waits for the answer, and returns it as
`Manager answer, via supervisor: <option>`.

⚠️ **Every failure is fail-open, and the modal is the fallback.** A store that is
down, a session with no covering manager, a wizard (more than one question), a
kill switch, a parse error — each exits 0 and lets the operator's own modal
render exactly as it does today. A hook that failed closed on any of these would
block every `AskUserQuestion` in every session that loads this plugin, which is
the one outcome worse than the defect.

⚠️ **The deny text must name one of the question's own options**, or the worker
cannot adopt it as an answer (the global rule requires that). The answer is
matched against the posted labels; an answer that matches none is treated as no
answer and the modal is allowed.

⚠️ **A manager session is not routed.** A manager's own `AskUserQuestion` is its
business (`manager-menu-guard.py` polices it); routing it back to itself would
loop.

Kill switch: `SUPERVISOR_WORKER_QUESTION_ROUTING=off` — allows every call and
records its own line, so a switched-off hook is distinguishable from a dead one.
"""

import datetime
import hashlib
import importlib.util
import json
import os
import subprocess
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
ASK = os.path.join(HERE, "attention-ask.py")
GUARD = os.path.join(HERE, "manager-menu-guard.py")

KILL_SWITCH_ENV = "SUPERVISOR_WORKER_QUESTION_ROUTING"
STATE_ENV = "SUPERVISOR_WORKER_QUESTION_ROUTER_STATE_DIR"

#: How long the hook holds the modal open for the manager. Below the
#: `PermissionRequest` carrier's 590 s and above the manager's expected answer
#: latency (the goal page's ≤60 s target), so a working manager answers well
#: inside it and a missing one costs a bounded wait rather than a dead pane.
DEFAULT_TIMEOUT_S = 300.0
POLL_INTERVAL_S = 2.0

#: The relay prefix the worker's own rules read as a manager's answer.
RELAY_PREFIX = "Manager answer, via supervisor: "


def state_dir():
    return os.environ.get(STATE_ENV) or os.path.expanduser(
        "~/.claude/state/worker-question-router"
    )


def _load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def record(entry, directory=None):
    """Append one JSON line. Never raises, never changes the verdict."""
    try:
        d = directory or state_dir()
        os.makedirs(d, exist_ok=True)
        sid = entry.get("session_id") or "unknown-session"
        path = os.path.join(d, f"{sid}.jsonl")
        with open(path, "a", encoding="utf-8") as fh:
            fh.write(json.dumps(entry, sort_keys=True, ensure_ascii=False) + "\n")
        return path
    except Exception:
        return None


def questions_of(tool_input):
    """`[{"question": str, "options": [label, …]}]`, or `[]` when unreadable."""
    raw = (tool_input or {}).get("questions")
    if not isinstance(raw, list):
        return []
    out = []
    for q in raw:
        if not isinstance(q, dict):
            return []
        options = []
        for o in q.get("options") or []:
            if isinstance(o, dict) and isinstance(o.get("label"), str):
                options.append(o["label"])
        out.append({"question": str(q.get("question") or ""), "options": options})
    return out


def dedup_key(session_id, question):
    digest = hashlib.sha256(f"{session_id}\n{question}".encode()).hexdigest()[:32]
    return f"worker-question:{digest}"


def post_card(session_id, question, options):
    """Post the question as an attention card. Returns `(item_id, why)`.

    ⚠️ **`post_question` directly, never `attention-ask.py post`.** The CLI's
    manager-first gate refuses a worker's post and *delivers the question as a
    message to the manager* (`attention-ask.py:1762-1775`) — which creates no
    card for this hook to poll, so the worker's modal would never be answered.
    The gate exists to keep worker questions off the OPERATOR's board; a card
    posted here is answered by the covering manager's gate feed, which is the
    same routing the gate performs, with a pollable record. It is a routing
    target, not an operator ask.
    """
    try:
        attn = _load("attention_ask", ASK)
    except Exception as err:  # noqa: BLE001 — fail-open by contract
        return None, f"ask-module-unreadable:{err}"
    try:
        item = attn.post_question(
            producer_id=session_id,
            producer_kind=attn.producer_kind_for(session_id, None),
            liveness_ref=f"owner:{session_id}",
            dedup_key=dedup_key(session_id, question),
            interrupt_class="pick",
            risk="",
            payload=question,
            context="",
            options=attn.build_options(options, options[0]),
            expires_at=None,
        )
    except Exception as err:  # noqa: BLE001 — an unreachable store must not block
        return None, f"post-failed:{err}"[:200]
    item_id = ""
    if isinstance(item, dict):
        item_id = item.get("item_id") or item.get("id") or ""
    return (item_id, "") if item_id else (None, "no item id")


def poll(item_id, deadline):
    """`(answer_text, answerer, terminal)` — an empty answer while unanswered."""
    while time.time() < deadline:
        try:
            proc = subprocess.run(
                [sys.executable, ASK, "poll", item_id],
                capture_output=True,
                text=True,
                timeout=15,
            )
        except (OSError, subprocess.SubprocessError):
            return "", "", "poll-failed"
        text = (proc.stdout or "").strip()
        first = text.splitlines()[0] if text else ""
        if first == "OPEN":
            time.sleep(POLL_INTERVAL_S)
            continue
        if first.startswith("ANSWERED:"):
            answer = first.split(":", 1)[1].strip()
            answerer = ""
            for line in text.splitlines():
                if line.startswith("ANSWERED_BY:"):
                    answerer = line.split(":", 1)[1].strip()
            return answer, answerer, "answered"
        # DECLINED / HIDDEN / NOT_OPERATOR_ANSWERED / FAILED — none is an answer.
        return "", "", first.split(":", 1)[0] or "not-answered"
    return "", "", "timeout"


def pick_option(answer, options):
    """The option label `answer` names, or `""` when it names none.

    `attention-ask.py poll` renders an answer as `<kind>: <value>` (`describe_one`),
    so a leading `option: ` / `text: ` / `skip` prefix is stripped before matching —
    otherwise a short label like `a` would match the word `text` itself.
    """
    if not answer:
        return ""
    text = answer.strip()
    for prefix in ("option:", "text:", "values:", "skip"):
        if text.lower().startswith(prefix):
            text = text[len(prefix):].strip()
            break
    for label in options:
        if label.strip() == text:
            return label
    for label in options:
        if label.strip().lower() == text.lower():
            return label
    # Last resort: a label quoted inside free text. Longest first, and only for
    # labels long enough that a substring hit is evidence — a one-character option
    # would otherwise match almost any sentence.
    for label in sorted(options, key=len, reverse=True):
        if len(label.strip()) >= 3 and label.strip().lower() in text.lower():
            return label
    return ""


def main():
    try:
        payload = json.load(sys.stdin)
    except Exception:
        return 0
    if not isinstance(payload, dict):
        return 0

    env = os.environ
    if (env.get(KILL_SWITCH_ENV) or "").strip().lower() == "off":
        record({"ts": _now(), "session_id": None, "decision": "allow", "reason": "kill-switch"})
        return 0

    if payload.get("tool_name") != "AskUserQuestion":
        return 0

    try:
        guard = _load("manager_menu_guard", GUARD)
        session_id = guard.session_id_from(payload, env)
    except Exception:
        record({"ts": _now(), "session_id": None, "decision": "allow", "reason": "guard-unreadable"})
        return 0

    base = {"ts": _now(), "session_id": session_id or None, "tool": "AskUserQuestion"}
    if not session_id:
        record({**base, "decision": "allow", "reason": "no-session"})
        return 0

    try:
        entry = guard.registry_entry(session_id)
        topics, goals = guard.vault_page_names()
        if entry and guard.is_manager(entry, topics, goals):
            record({**base, "decision": "allow", "reason": "manager-session"})
            return 0
    except Exception:
        record({**base, "decision": "allow", "reason": "manager-read-failed"})
        return 0

    questions = questions_of(payload.get("tool_input"))
    if len(questions) != 1:
        # A wizard (or an unreadable payload) is a handover, never a relay target —
        # the same rule `agents/gate-relay-send.md` applies to panes.
        record({**base, "decision": "allow", "reason": f"not-a-single-question:{len(questions)}"})
        return 0
    q = questions[0]
    if not q["options"] or not q["question"]:
        record({**base, "decision": "allow", "reason": "no-options"})
        return 0

    timeout = _timeout_s()
    item_id, why = post_card(session_id, q["question"], q["options"])
    if not item_id:
        record({**base, "decision": "allow", "reason": f"post-failed:{why}"})
        return 0

    answer, answerer, terminal = poll(item_id, time.time() + timeout)
    option = pick_option(answer, q["options"])
    if not option:
        # `no_covering_manager` is the coverage-gap signal SC1 counts: the card was
        # posted and nobody covered the worker. A timeout is the same gap later. An
        # answer that named no option is a different defect — a manager answered, but
        # unusably — and is named apart so it cannot hide inside the coverage count.
        if terminal == "answered":
            reason = "answer-named-no-option"
        elif terminal == "timeout":
            reason = "no_covering_manager"
        else:
            reason = terminal
        record(
            {
                **base,
                "decision": "allow",
                "reason": reason,
                "item_id": item_id,
                "terminal": terminal,
                "answer": answer,
                "answerer": answerer,
            }
        )
        return 0

    write_marker(session_id, answerer)
    record(
        {
            **base,
            "decision": "deny",
            "reason": "manager-answered",
            "item_id": item_id,
            "answer": answer,
            "option": option,
            "answerer": answerer,
        }
    )
    sys.stderr.write(RELAY_PREFIX + option)
    return 2


def write_marker(session_id, answerer):
    """Record WHO answered, where the worker's own attention hook reads it.

    Same file and shape as `server/answer-marker.mjs` writes: one single-slot
    marker per session, `ts` in epoch SECONDS, `answerer_kind` one of the values
    the reader accepts. Best-effort — a missing attribution must never stop the
    answer from being delivered.
    """
    try:
        state = os.environ.get("SUPERVISOR_ATTENTION_STATE_DIR") or os.path.expanduser(
            "~/.claude/state/attention"
        )
        os.makedirs(state, exist_ok=True)
        path = os.path.join(state, f"{session_id}.answer.json")
        tmp = f"{path}.{os.getpid()}.tmp"
        with open(tmp, "w", encoding="utf-8") as fh:
            json.dump(
                {
                    "answerer_session": answerer or "",
                    "answerer_kind": "manager",
                    "ts": time.time(),
                },
                fh,
            )
        os.replace(tmp, path)
        return True
    except Exception:
        return False


def _timeout_s():
    try:
        value = float(os.environ.get("SUPERVISOR_WORKER_QUESTION_TIMEOUT_S") or DEFAULT_TIMEOUT_S)
    except (TypeError, ValueError):
        return DEFAULT_TIMEOUT_S
    return value if value > 0 else DEFAULT_TIMEOUT_S


def _now():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()


if __name__ == "__main__":
    sys.exit(main())
