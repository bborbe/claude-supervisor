#!/usr/bin/env python3
"""worker-question-router — `PreToolUse` on `AskUserQuestion`: a tab worker's question reaches its manager.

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
global rules already read (`Supervisor Deny Is Operator Answer`,
`Supervisor Manager Answer Prefix`). So this hook blocks the call, posts the
question as an attention card for the covering manager, waits for the answer, and
returns it as `Manager answer, via supervisor: <option>`.

⚠️ **WHO IS A WORKER IS DECIDED BY THE SPAWN LEDGER, NOT BY "NOT A MANAGER".**
`session-ownership.py` is the one definition: a session the supervisor spawned
has a ledger record, and only a record declaring `role: manager` (or
`role: human`) excludes it. Absence from the ledger is a manager — a session
started by hand (`/supervisor:open` in a plain wezterm tab) or the operator's own
Direct window writes no record. Reading "not a manager" as "worker" routed the
operator's own `AskUserQuestion` to the board and held its modal for the whole
budget; the ledger test is what keeps that modal untouched. The residue is
documented in `is_manager`: a pre-field `role: manager` record reads as a worker.

⚠️ **TAB ONLY.** A headless worker (`entrypoint: sdk-cli`) already has a decided
path — its question parks for the manager through `claude-wrapper`. This hook
exists for the population SC8 measures, the tab worker whose question would
otherwise render a modal in its pane, so anything but `entrypoint: cli` falls
through.

⚠️ **Every failure is fail-open, and the modal is the fallback.** A store that is
down, an unreadable ledger, a session with no covering manager, a wizard (more
than one question), a kill switch, a parse error — each exits 0 and lets the
operator's own modal render exactly as it does today. A hook that failed closed
on any of these would block every `AskUserQuestion` in every session that loads
this plugin, which is the one outcome worse than the defect.

⚠️ **The deny text must name the question's own option labels**, or the worker
cannot adopt it as an answer (the global rule requires that). A multi-select
question's answer names every selected label, so the deny carries all of them.
An answer that matches none is treated as no answer and the modal is allowed.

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
import re
import subprocess
import sys
import time

HERE = os.path.dirname(os.path.abspath(__file__))
ASK = os.path.join(HERE, "attention-ask.py")
GUARD = os.path.join(HERE, "manager-menu-guard.py")
OWNERSHIP = os.path.join(HERE, "session-ownership.py")

KILL_SWITCH_ENV = "SUPERVISOR_WORKER_QUESTION_ROUTING"
STATE_ENV = "SUPERVISOR_WORKER_QUESTION_ROUTER_STATE_DIR"
ENTRYPOINT_ENV = "CLAUDE_CODE_ENTRYPOINT"

#: The marker directory is the one `~/.claude/hooks/attention-log.py` READS, and
#: the one `attention-answer.py` / `server/answer-marker.mjs` WRITE. Its override
#: is `ATTENTION_STATE_DIR` — a different name would point this writer at a
#: directory no reader consults, a silent no-op in both directions.
ATTENTION_DIR_ENV = "ATTENTION_STATE_DIR"
DEFAULT_ATTENTION_DIR = "~/.claude/state/attention"
ANSWERER_KINDS = ("manager", "operator", "other")
#: The arms that speak for the operator, mirrored from `attention-answer.py`'s
#: `OPERATOR_ARM_*` so the marker and the metric agree on who the operator is.
OPERATOR_ARM_EXACT = ("operator",)
OPERATOR_ARM_SUBSTR = ("attention-board",)
OPERATOR_ARM_PREFIX = ("supervisor:attention-next",)
#: The one non-operator arm whose answer is a MANAGER's, by its own contract.
GATE_ANSWERER_ARM = "supervisor:gate-answerer"

#: A marker older than this belongs to a question already closed; the reader
#: (`attention-log.py`'s `ANSWER_TTL`) uses the same bound.
ANSWER_TTL_S = 900.0
#: The card outlives the poll by this much, so the store cannot reap it while the
#: hook is still reading the answer. Without a bound a card nobody answers lives
#: forever on the board.
CARD_TTL_GRACE_S = 60.0

#: `hooks/hooks.json` declares 1100 s for this hook, and the hook must finish
#: INSIDE it — a call the harness kills at its timeout returns no verdict at all,
#: which is worse than an allowed modal. Everything before the poll loop is
#: bounded: the ledger read (2 × 15 s), the card post (2 × 15 s) and the loop's
#: own last subprocess call (15 s) come to 75 s of overhead, rounded to 80 s, so
#: the poll budget is capped at 1020 s.
#:
#: ⚠️ 1020 s is not a local choice: it is `worker_question_seconds` in
#: `attention-controller`'s `pkg/windows/windows.json`, the single definition of
#: every escalation delay and channel window. Rule R17 requires a question's
#: channel to outlast the card's route to the operator (goal → topic → fleet →
#: operator = 120 + 300 + 600 s), and the card this hook posts is a `pick` card
#: that climbs that route. A budget below it abandons the worker's question
#: before the operator can ever see it. Change it in the definition, not here.
MANIFEST_TIMEOUT_S = 1100.0
OVERHEAD_S = 80.0
MAX_BUDGET_S = MANIFEST_TIMEOUT_S - OVERHEAD_S
DEFAULT_TIMEOUT_S = 1020.0
POLL_INTERVAL_S = 2.0
POLL_CALL_TIMEOUT_S = 15.0

#: The relay prefix the worker's own rules read as a manager's answer.
RELAY_PREFIX = "Manager answer, via supervisor: "

#: A session id names a file under the state dir and the attention marker dir, so
#: it is validated before either path is built. A UUID is the shape Claude Code
#: writes; the class is wide enough for a test fixture and narrow enough that no
#: value can escape the directory (`../`, `/`, an absolute path).
SESSION_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")

_OWNERSHIP = None


def state_dir():
    return os.environ.get(STATE_ENV) or os.path.join(
        os.environ.get("XDG_STATE_HOME") or os.path.expanduser("~/.local/state"),
        "claude-supervisor",
        "worker-question-router",
    )


def attention_dir():
    """The marker directory — the reader's own resolution, never a second name."""
    return os.path.expanduser(
        os.environ.get(ATTENTION_DIR_ENV) or DEFAULT_ATTENTION_DIR
    )


def _load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def _ownership():
    global _OWNERSHIP
    if _OWNERSHIP is None:
        _OWNERSHIP = _load("session_ownership", OWNERSHIP)
    return _OWNERSHIP


def valid_session_id(session_id):
    """True for an id safe to use as a file name. Never raises."""
    return isinstance(session_id, str) and bool(SESSION_ID_RE.match(session_id))


def classify(session_id, environ=None):
    """`(verdict, reason)` — `("worker", "")` only for a spawned, non-manager, non-human, non-headless tab session.

    The ledger is the authority (`session-ownership.py`): an unreadable ledger is
    UNKNOWN and allows the modal, a session with no record is a manager (the
    operator's own or one started by hand), `role: manager` and `role: human` are
    excluded explicitly, a ledger `mode: headless` session is excluded (its
    question already parks for its manager), and only `entrypoint: cli` is a tab.
    Every branch that is not a worker returns the reason it is not, so a record
    can never leave the routing question ambiguous.

    ⚠️ **The ledger `mode` is consulted BEFORE the live entrypoint, and it wins.**
    The live `CLAUDE_CODE_ENTRYPOINT` is not proof of a tab: a headless-spawned
    session resumed under another launcher carries both entrypoints and reports
    `cli` at question time. Measured 2026-12-07/08: two ledger `mode: headless`
    sessions reported `cli`, were routed, had no covering manager, and timed out
    as `no_covering_manager` — the two coverage gaps in the 2026-12-10 reading.
    """
    env = environ if environ is not None else os.environ
    try:
        ownership = _ownership()
        ledger = ownership.load_ledger_checked()
    except Exception as err:  # noqa: BLE001 — an unreadable ledger must not block a modal
        return "allow", f"ledger-unreadable:{err}"[:200]
    if ledger is None:
        return "allow", "ledger-unreadable"
    if ownership.is_manager(session_id, ledger):
        return "allow", "not-a-worker"
    if ownership.is_human(session_id, ledger):
        return "allow", "operator-session"
    if ownership.is_headless(session_id, ledger):
        return "allow", "headless-session"
    if (env.get(ENTRYPOINT_ENV) or "").strip() != "cli":
        return "allow", "not-a-tab-session"
    return "worker", ""


def record(entry, directory=None):
    """Append one JSON line. Never raises, never changes the verdict."""
    try:
        d = directory or state_dir()
        os.makedirs(d, exist_ok=True)
        sid = entry.get("session_id") or "unknown-session"
        if not valid_session_id(sid):
            sid = "unknown-session"
        path = os.path.join(d, f"{sid}.jsonl")
        with open(path, "a", encoding="utf-8") as fh:
            fh.write(json.dumps(entry, sort_keys=True, ensure_ascii=False) + "\n")
        return path
    except Exception:
        return None


def questions_of(tool_input):
    """`[{"question": str, "options": [label, …], "multi": bool}]`, or `[]` when unreadable."""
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
        out.append(
            {
                "question": str(q.get("question") or ""),
                "options": options,
                "multi": bool(q.get("multiSelect")),
            }
        )
    return out


def dedup_key(session_id, question, tool_use_id=""):
    """A key unique to ONE tool call, never to a repeated question.

    Keying on `(session, question)` alone made the second occurrence of the same
    question replay the first one's stored answer: the store returns the answered
    item for an existing dedup key, and the hook would deny with a stale option.
    `tool_use_id` is unique per call; when the payload carries none, a 5-minute
    bucket keeps two separate calls from colliding while a retry of the same call
    stays deduped.
    """
    nonce = tool_use_id.strip() if isinstance(tool_use_id, str) and tool_use_id.strip() else ""
    if not nonce:
        nonce = f"bucket:{int(time.time() // 300)}"
    digest = hashlib.sha256(f"{session_id}\n{nonce}\n{question}".encode()).hexdigest()[:32]
    return f"worker-question:{digest}"


def card_expiry(ttl_s):
    """The card's deadline: the poll budget plus a grace, as an RFC3339 UTC stamp."""
    return (
        datetime.datetime.now(datetime.timezone.utc)
        + datetime.timedelta(seconds=ttl_s + CARD_TTL_GRACE_S)
    ).isoformat()


def post_card(session_id, question, options, tool_use_id="", ttl_s=DEFAULT_TIMEOUT_S):
    """Post the question as an attention card. Returns `(item_id, why)`.

    ⚠️ **`post_question` directly, never `attention-ask.py post`.** The CLI's
    manager-first gate refuses a worker's post and *delivers the question as a
    message to the manager* (`attention-ask.py:1762-1775`) — which creates no
    card for this hook to poll, so the worker's modal would never be answered.
    The gate exists to keep worker questions off the OPERATOR's board; a card
    posted here is answered by the covering manager's gate feed, which is the
    same routing the gate performs, with a pollable record. It is a routing
    target, not an operator ask.

    ⚠️ **No option is recommended.** Marking the first label as recommended is a
    nudge the question never carried; the manager picks on the merits.

    ⚠️ **The card is bounded.** `expires_at` is the poll budget plus a grace, so
    a question nobody answers leaves the board instead of living forever.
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
            dedup_key=dedup_key(session_id, question, tool_use_id),
            interrupt_class="pick",
            risk="",
            payload=question,
            context="",
            options=attn.build_options(options, ""),
            expires_at=card_expiry(ttl_s),
        )
    except Exception as err:  # noqa: BLE001 — an unreachable store must not block
        return None, f"post-failed:{err}"[:200]
    item_id = ""
    if isinstance(item, dict):
        item_id = item.get("item_id") or item.get("id") or ""
    return (item_id, "") if item_id else (None, "no item id")


def poll(item_id, deadline):
    """`(answer_text, answerer, terminal)` — an empty answer while unanswered.

    The per-call subprocess timeout is the remaining budget, so the loop cannot
    overshoot `deadline` by one full call and push the hook past its manifest
    timeout. A subprocess timeout is the budget's own terminal, not a failure.
    """
    while True:
        remaining = deadline - time.time()
        if remaining <= 0:
            return "", "", "timeout"
        try:
            proc = subprocess.run(
                [sys.executable, ASK, "poll", item_id],
                capture_output=True,
                text=True,
                timeout=min(POLL_CALL_TIMEOUT_S, max(1.0, remaining)),
            )
        except subprocess.TimeoutExpired:
            return "", "", "timeout"
        except (OSError, subprocess.SubprocessError):
            return "", "", "poll-failed"
        text = (proc.stdout or "").strip()
        first = text.splitlines()[0] if text else ""
        if first == "OPEN":
            time.sleep(min(POLL_INTERVAL_S, max(0.0, deadline - time.time())))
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


#: A negation cue governs a label only when no comma sits between the two — a
#: comma closes the cue's scope, so `not sure, feat/b` still names `feat/b` while
#: `do not use feat/b` and `feat/a, not feat/b` do not.
NEGATION_RE = re.compile(
    r"\b(?:not|no|never|avoid|except|without|don't|do not|cannot|can't|instead of|rather than)\b",
    re.IGNORECASE,
)


def _answer_text(answer):
    """The answer with the poll render's `<kind>: ` prefix stripped."""
    text = (answer or "").strip()
    for prefix in ("option:", "text:", "values:", "skip"):
        if text.lower().startswith(prefix):
            text = text[len(prefix):].strip()
            break
    return text


def _negated(text, start):
    """True when a negation cue governs the match beginning at `start`."""
    prefix = text[:start]
    cut = max((prefix.rfind(c) for c in ".!?;\n"), default=-1)
    clause = prefix[cut + 1:] if cut >= 0 else prefix
    last = None
    for last in NEGATION_RE.finditer(clause):
        pass
    if last is None:
        return False
    return "," not in clause[last.end():]


def _labels_in_text(text, options):
    """Every label named as a whole word and not governed by a negation, in option order."""
    found = set()
    for label in options:
        core = label.strip()
        if len(core) < 3:
            continue
        match = re.search(r"(?<![\w-])" + re.escape(core) + r"(?![\w-])", text, re.IGNORECASE)
        if match and not _negated(text, match.start()):
            found.add(label)
    return [label for label in options if label in found]


def pick_options(answer, options, multi=False):
    """The option labels `answer` names — all of them for a multi-select question.

    `attention-ask.py poll` renders an answer as `<kind>: <value>` (`describe_one`),
    so the prefix is stripped first — otherwise a short label like `a` would match
    the word `text` itself. A multi-select answer renders its values joined by
    `, `, so the split is the answer's own shape rather than a guess.
    """
    text = _answer_text(answer)
    if not text:
        return []
    for label in options:
        if label.strip() == text:
            return [label]
    for label in options:
        if label.strip().lower() == text.lower():
            return [label]
    if multi:
        parts = [part.strip().lower() for part in text.split(",") if part.strip()]
        picked = [label for label in options if label.strip().lower() in parts]
        if picked:
            return picked
    # Last resort: a label named inside free text. Whole-word only (a substring hit
    # is how `do not use feat/b` read as `feat/b`), and never across a negation.
    picked = _labels_in_text(text, options)
    return picked if multi else picked[:1]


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
    if not valid_session_id(session_id):
        # The id names a file under the state dir and the marker dir; a value that
        # is not an id-shaped token is never used to build one.
        record({**base, "decision": "allow", "reason": "invalid-session-id"})
        return 0

    verdict, reason = classify(session_id, env)
    if verdict != "worker":
        record({**base, "decision": "allow", "reason": reason})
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
    item_id, why = post_card(
        session_id, q["question"], q["options"], payload.get("tool_use_id") or "", timeout
    )
    if not item_id:
        record({**base, "decision": "allow", "reason": f"post-failed:{why}"})
        return 0

    answer, answerer, terminal = poll(item_id, time.time() + timeout)
    picked = pick_options(answer, q["options"], q["multi"])
    if not picked:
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

    option = ", ".join(picked)
    write_marker(session_id, answerer)
    record(
        {
            **base,
            "decision": "deny",
            "reason": "manager-answered",
            "item_id": item_id,
            "answer": answer,
            "option": option,
            "options": picked,
            "multi": q["multi"],
            "answerer": answerer,
        }
    )
    sys.stderr.write(RELAY_PREFIX + option)
    return 2


def _marker_path(session_id):
    return os.path.join(attention_dir(), f"{session_id}.answer.json")


def _existing_record(path):
    """The file's dict, `{}` when absent, or None when it exists but cannot be read.

    ⚠️ `None` means DO NOT WRITE: a file this hook cannot parse may be the
    manager-first carrier `attention-ask.py` keeps under the same name
    (`{"answers": {…}}`), and clobbering it would destroy state another gate
    reads.
    """
    try:
        with open(path, encoding="utf-8") as fh:
            record = json.load(fh)
    except FileNotFoundError:
        return {}
    except Exception:
        return None
    return record if isinstance(record, dict) else None


def _marker_fresh(record):
    """True when `record` carries a kind the reader accepts and a live `ts`.

    The reader (`attention-log.py`) applies the same window and the same
    future-date rejection; a marker outside it is ignored there, so it is safe to
    replace rather than preserve.
    """
    if record.get("answerer_kind") not in ANSWERER_KINDS:
        return False
    try:
        ts = float(record.get("ts") or 0)
    except (TypeError, ValueError):
        return False
    now = time.time()
    return not (ts > now + 60 or now - ts > ANSWER_TTL_S)


def is_operator_arm(arm):
    """True when `arm` names the operator's own answer surface.

    Mirrors `attention-answer.py`'s `OPERATOR_ARM_*`, so the marker and the
    metric agree on who the operator is: the board, the operator's own
    `--by operator`, and the `attention-next` relay are the operator's; every
    other arm is a lower tier.
    """
    by = str(arm or "")
    return (
        by in OPERATOR_ARM_EXACT
        or any(s in by for s in OPERATOR_ARM_SUBSTR)
        or by.startswith(OPERATOR_ARM_PREFIX)
    )


def answerer_kind_of(arm):
    """The kind to record for an answer that arrived through `arm`.

    `manager` ONLY for the gate answerer, whose own contract says it answers as a
    manager; `operator` for the operator's arms; `other` for anything this hook
    cannot prove. The conservative default is deliberate — an unknown arm is
    never counted as a manager, because that is the direction that would make
    the `--by-answerer` reading look better than it is.
    """
    if is_operator_arm(arm):
        return "operator"
    if str(arm or "").strip() == GATE_ANSWERER_ARM:
        return "manager"
    return "other"


def write_marker(session_id, answerer):
    """Record WHO answered, where the worker's own attention hook reads it.

    Same file and shape as `server/answer-marker.mjs` writes: one single-slot
    marker per session, `ts` in epoch SECONDS, `answerer_kind` one of the values
    the reader accepts. Best-effort — a missing attribution must never stop the
    answer from being delivered.

    ⚠️ **A FRESH marker is never overwritten.** The answering path
    (`attention-answer.py`, `server/answer-marker.mjs`) writes the same file with
    the party it actually served, and that attribution is authoritative. Stamping
    `manager` over it would turn an operator's board answer into a manager answer
    and corrupt `recurring-gates.py --by-answerer`.

    ⚠️ **The same path also holds the manager-first carrier** (`{"answers": …}`,
    written by `attention-ask.py`'s `decline`), so the write MERGES into the
    existing dict rather than replacing it — a clobber would break the gate that
    reads those answers.
    """
    if not valid_session_id(session_id):
        return False
    path = _marker_path(session_id)
    record = _existing_record(path)
    if record is None:
        return False
    if _marker_fresh(record):
        return True
    kind = answerer_kind_of(answerer)
    # `answerer` here is the ARM, not a session id; only a value that is itself a
    # session id can name an answering session.
    record["answerer_session"] = (
        "" if kind == "operator" else (answerer if valid_session_id(answerer) else "")
    )
    record["answerer_kind"] = kind
    record["ts"] = time.time()
    try:
        os.makedirs(attention_dir(), exist_ok=True)
        tmp = f"{path}.{os.getpid()}.tmp"
        with open(tmp, "w", encoding="utf-8") as fh:
            json.dump(record, fh)
        os.replace(tmp, path)
        return True
    except Exception:
        return False


def _timeout_s():
    """The poll budget, clamped so the hook finishes inside its manifest timeout."""
    try:
        value = float(os.environ.get("SUPERVISOR_WORKER_QUESTION_TIMEOUT_S") or DEFAULT_TIMEOUT_S)
    except (TypeError, ValueError):
        return DEFAULT_TIMEOUT_S
    if value <= 0:
        return DEFAULT_TIMEOUT_S
    return min(value, MAX_BUDGET_S)


def _now():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()


if __name__ == "__main__":
    sys.exit(main())
