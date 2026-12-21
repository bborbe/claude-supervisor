#!/usr/bin/env python3
"""May THIS manager answer this gate card — and if so, what is it asking?

The mechanical half of `agents/gate-answerer.md`. The manager's gate feed prints
`hst:<store item id>  session=<id>` for a wrapper-backed worker's park; the manager
dispatches the answerer on that line, and the answerer runs this first. It decides
everything that needs no judgment, so the only thing left to the model is the
`manager`-tier rubric of `docs/permission-allowlist.md` § How a manager applies it —
(a) confined, (b) in the brief, (c) not scope-changing.

Three card kinds, one verdict line each — `kind` says which:

  permission  a wrapper-backed worker's parked tool call (`answer_mechanism: permission`)
  pick        a worker's closer `pick —` card (`answer_mechanism: message`,
              `interrupt_class: pick`, `producer_kind: session`). Answered with the recommended
              label as `--answerer manager`; the store records `answer.answerer: manager`
              and every carrier (attention-controller `pkg/pane-carrier.go`,
              `pkg/headless-answer.go` `AnswerTurnText`; claude-wrapper `pkg/board.go`
              `messageAnswer`) delivers it as `Manager answer, via supervisor: …`, never in
              the operator's voice. `PICK_ANSWERING_ENABLED` is the kill switch.
  approve     a headless worker's routine `command-approval:` card (`answer_mechanism:
              message`, `interrupt_class: approve`, `dedup_key` starting `command-approval:`).
              This is the ONE widening that lets a manager release an approve-class card;
              the four clauses below are the whole of it, and each fails closed.

**Approve checks, in order** (a `command-approval:` message card):

  1. the key — `dedup_key` starts `command-approval:` (the class alone is self-report)
  2. the target — the stored `target` is `goal:<a goal this manager serves>` or
     `topic:<a topic this manager serves>` (`manager_subjects()`), derived from `--self`; a
     card targeted at another subject is not this manager's. `fleet` is a subject only for
     the registered Fleet Manager (`Scope.is_fleet_manager`) — the escalation ladder put the
     card there, so it is that manager's to answer and no other manager's.
  3. the command tier — the fenced command re-classifies `manager` or `allowlist` through
     the same `permission-tier.py` `tier_for("Bash", …)` the park path uses, and runs no
     script file; an operator verdict, a failed call or a timeout all fail closed to the
     operator
  4. exactly one recommended option — the answer is that option, never another

Clause 1 runs at the routing site, before ownership; clauses 2–4 run after it. Ownership
(steps 3–5 of the permission list) still gates every clause, so a manager only answers a
card raised by a worker in its own subject.

One JSON line per `--item`, carrying `verdict`:

  answerable  every mechanical gate passed; `tier` is `allowlist` (answer allow) or
              `manager` (apply the rubric to `command` against `task_file`); `expect` is
              the hash `--answer --expect` must be handed back
  escalate    leave the card for the operator; `why` names the gate that refused
  skip        nothing to answer (card not open, already handled by this manager, no park
              in the wrapper, a store or wrapper read failed, picks disabled)

⚠️ **Fail closed, every branch.** Each check refuses on an unreadable input rather than
passing it: an answer this session cannot justify is the act the answerer exists never to
take, and a refusal costs one card the operator was going to see anyway.

⚠️ **Identity is not an argument.** `--self` must equal `CLAUDE_CODE_SESSION_ID`, and the
environment's value is the one ownership is checked against — a model that passed another
manager's id would otherwise answer that manager's workers. A missing variable refuses.

Permission checks, in order:

  0. this manager has not already checked this item (the dedup ledger, below)
  1. the store card is readable and `open`
  2. it is a `permission` card
  3. it names a producing session, which is not `role: human` (the operator's own workspace)
  4. that session carries no operator hold (`session-holds.json`)
  5. this session owns it: `own-park-check.py`'s spawn-edge verdict, or an ownership claim
     this session holds
  6. the wrapper holds a parked `permission` question for that session
  7. the tool is one of `UNATTENDED_TOOLS` — every `mcp__*`, `WebFetch`, `Agent`, … is the
     operator's, because the tier classifier cannot read what an MCP call reaches
  8. the card is not older than the park it would settle, and both carry a timestamp
  9. the tier is `allowlist` or `manager` — read from BOTH the wrapper's full input and the
     card payload, the stricter winning; any other tier reads as `operator`
 10. a `Bash` command is shown in full, and runs no script file (`bash x.sh`, `python3 f.py`,
     `./x`) — a file's body is code no check here has read
 11. exactly one vault page stamps the session as its `claude_session_id` — the brief

**A `--item` token may be a SESSION, not a card.** `attention-controller`'s aged-gate wake
types `attention gate: <sid8> (<label>): <detail>` — a session prefix in the slot
`commands/steps/attention-watcher.md` tells the manager to hand over as an item id — and
`ManagerGateRecord` (`pkg/manager-gate.go`) carries no ItemID, so the wake cannot name one.
Such a token is resolved to that session's OPEN items and emits one verdict line per item;
`--answer` refuses it, because answering takes a real item id. A pane id matches no producer
and still reads `skip | not a store item`, so the tab-gate rule is unchanged. Measured
2026-11-29: 231 of 239 `rule=tier-manager` gates in a 15 h window were never checked by any
answerer, every one of them skipped as `not a store item`.

**The dedup ledger** (`$XDG_STATE_HOME/claude-supervisor/gate-answer/<self-sid>.json`): a feed re-arm re-emits
every still-open gate, so without it each re-arm dispatches the answerer again for a card it
already judged — or already left for the operator. Every item that reached `answerable` or
`escalate` is recorded on first check and is `skip` for its lifetime after that; a `skip`
(a transient read failure) is not recorded, so the next emission retries it.

**`--answer`** re-checks ONE item and answers it only when (a) this manager checked it first,
(b) the re-check still reads `answerable`, and (c) the question hashes to the `--expect` the
check printed — `sha256(request_id + tool + input)`. Then it runs the Go arm's verb
(`claude-wrapper attention-answer answer <id> …`, argv built by `answer_argv`), and records
the ledger state its exit code implies: `answered` on 0, `answered` (delivery unconfirmed) on
3, and `failed` — still answerable — on any other non-zero, because those are the exits where
the store never took the write.

⚠️ **(c) binds the JUDGMENT to the re-check, not the answer to the park.** The store answer carries
no `request_id` that its carrier honours: claude-wrapper's `BoardDelivery.answerFor`
(`pkg/board.go`) settles the producer's CURRENT park, refusing only a card created more than 5 s
before that park. A worker that drops the judged call and parks a new one in the moment between
this re-check and the daemon's poll can receive the allow. Closing that needs the request id
carried end to end — the store's answer route already accepts `request_id`; `board.go` must
compare it with the park's before it settles.

Usage:
  gate-answer-check.py --self <this session id> --item <store-item-id> [--item …] [--dry]
  gate-answer-check.py --self <this session id> --item <store-item-id> --answer --expect <hash> [--by <provenance>]

`--dry` classifies without recording a ledger entry. A pre-answer `Monitor` needs exactly that:
`--item` books every `answerable`/`escalate` card as `checked`, and a booked card is `skip` for
this manager's lifetime — so a Monitor that probed every open card would starve the `manager`-tier
cards the dispatched gate-answerer must answer. Probe with `--dry`, then check-then-answer only
the rows it read `answerable` + `tier: allowlist`.

`--by` names the answering path the store records, and must stay under `supervisor:` — a manager
never answers in the operator's name.

Exit: 0 when every item got a verdict line · 2 on a usage error or an identity refusal · with
`--answer`: `attention-answer.py`'s own exit, or 4 when nothing was answered (the re-check, the
ledger or the hash refused).
"""

import argparse
import datetime
import fcntl
import hashlib
import importlib.util
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.request

_HERE = os.path.dirname(os.path.abspath(__file__))

STORE = os.environ.get("ATTENTION_STORE_URL", "http://localhost:18080").rstrip("/")
WRAPPER = os.environ.get("CLAUDE_WRAPPER_URL", "http://localhost:18090").rstrip("/")
#: The `claude-wrapper` binary — the Go `fleet-sessions` subcommand owns the vault stamp walk.
#: `CLAUDE_WRAPPER_BIN` is the test/host override.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)
STATE_ROOT = os.path.realpath(os.path.expanduser("~/.claude/state"))
#: This service's own state root. The records that moved there stay confined to one of the
#: two roots, so an override can never point a write at `~/.claude/settings.json`.
SERVICE_STATE_ROOT = os.path.realpath(os.path.expanduser(os.path.join(
    os.environ.get("XDG_STATE_HOME") or "~/.local/state", "claude-supervisor",
)))


def confined(env_name, default):
    """An env override, honoured only when it resolves under `~/.claude/state` — else the default.

    ⚠️ Both paths this script reads or writes come from the environment of the process the
    model runs, so an unconfined override is a write anywhere the user can write: a ledger
    pointed at `~/.claude` overwrites `settings.json`. Tests patch the module constants instead.
    """
    value = os.environ.get(env_name)
    if not value:
        return default
    real = os.path.realpath(os.path.expanduser(value))
    for root in (STATE_ROOT, SERVICE_STATE_ROOT):
        if real == root or real.startswith(root + os.sep):
            return real
    return default


HOLDS = confined("SUPERVISOR_SESSION_HOLDS", os.path.expanduser("~/.claude/state/session-holds.json"))
TIMEOUT = float(os.environ.get("ATTENTION_STORE_TIMEOUT", "3"))
LEDGER_DIR = confined("SUPERVISOR_GATE_ANSWER_DIR", os.path.expanduser(os.path.join(
    os.environ.get("XDG_STATE_HOME") or "~/.local/state", "claude-supervisor", "gate-answer",
)))
#: Where the ledger lived before the move off `~/.claude/state`. Read as a fallback so an
#: item judged before the move stays a `skip`; writes always go to `LEDGER_DIR`.
LEGACY_LEDGER_DIR = os.path.expanduser("~/.claude/state/gate-answer")

#: A Claude session id. `--self` names a file under `LEDGER_DIR`, so anything else is refused
#: before it reaches a path — `../../settings` would otherwise name `~/.claude/settings.json`.
UUID_RE = re.compile(r"^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")

#: A SESSION token: a full session id, or the 8-hex prefix a wake line carries.
#: ⚠️ `attention-controller`'s aged-gate wake types `attention gate: <sid8> (...)` — a
#: session prefix in the slot `commands/steps/attention-watcher.md` tells the manager to
#: hand over as an item id — and `ManagerGateRecord` (`pkg/manager-gate.go`) carries no
#: ItemID, so the wake cannot name a card. Such a token is resolved to that session's open
#: items below; without that the gate is never evaluated. Measured 2026-11-29: 231 of 239
#: tier-manager gates in a 15 h window were never checked by any answerer.
SESSION_TOKEN_RE = re.compile(r"^(?:[0-9a-fA-F]{8}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-"
                              r"[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$")

#: Write-class tools, whose target path is what rubric clause (a) is about.
WRITE_TOOLS = ("Write", "Edit", "MultiEdit")

#: Launchers that run a program named in their arguments — the named program is unseen code.
#: `make`, `npm`/`bun`/`yarn` scripts, `go run`/`go test` and `cargo` stay `manager` tier ON
#: PURPOSE: they build or test the worker's own worktree, which is what most briefs name, and
#: rubric clause (a) still confines what they may write. Treating them as script files would
#: escalate nearly every build a worker runs.
RUNNER_WORDS = ("uv", "uvx", "npx", "pnpx", "bunx", "pipx", "poetry", "pdm", "hatch", "rye")

#: The kill switch for pick answering. On since every carrier renders an `answerer: manager`
#: answer in the manager's voice (attention-controller v0.104+, claude-wrapper v0.45+); an
#: older carrier would voice it as the operator, so turn this off if either is rolled back.
PICK_ANSWERING_ENABLED = True
PICK_DISABLED_WHY = "pick answering disabled by the PICK_ANSWERING_ENABLED kill switch"

#: The only tools an unattended manager answer may release. The tier classifier understands
#: these; an `mcp__*` call, `WebFetch` or `Agent` reaches something it cannot read.
UNATTENDED_TOOLS = ("Bash", "Write", "Edit", "MultiEdit", "Read", "NotebookRead")

#: How far a card may predate the park it would settle — claude-wrapper's own `FreshnessSkew`.
FRESHNESS_SKEW_SECONDS = 5.0

#: How long a ledger entry is kept. Store item ids are unique per card, so this bounds the file,
#: not the dedup: a card still open after a week is the operator's by then anyway.
LEDGER_TTL_SECONDS = 7 * 24 * 3600

#: Interpreters whose file operand is a program no check here has read.
INTERPRETERS = ("sh", "bash", "zsh", "dash", "ksh", "fish", "python", "python3", "node",
                "deno", "bun", "perl", "ruby", "php", "tsx", "ts-node")
#: Words that run the command after them, skipped to reach the real command word.
WRAPPER_WORDS = ("env", "time", "nohup", "exec", "nice", "command", "builtin")
SCRIPT_EXT = re.compile(r"\.(sh|bash|zsh|py|js|mjs|cjs|ts|rb|pl|php)$")

ANSWERABLE = "answerable"
ESCALATE = "escalate"
SKIP = "skip"

#: How much of the parked call's input the verdict line carries. The tier is classified on
#: the WHOLE input; this bounds only what the model reads, and a cut is flagged so a `Bash`
#: command the answerer cannot see in full is escalated rather than judged on a prefix.
COMMAND_CAP = 2000

#: The permission hook's cap on a card payload (`<Tool>: <detail>`), in runes —
#: `maxExpectRunes` in attention-controller's `cmd/permission-answer-hook`. A payload at
#: this length shows a TRUNCATED detail, so it cannot be compared exactly with the park's
#: input; the comparison refuses it rather than prefix-matching (see `command_mismatch`).
CARD_PAYLOAD_CAP = 200

#: The input field the permission hook renders into a card's `<Tool>: <detail>` for each
#: tool (`toolDetail` in the same hook: `command`, then `description`, then `file_path`).
#: Only the tools whose detail is a single comparable string appear here; a tool absent
#: from the map is not compared on this axis.
CARD_DETAIL_FIELD = {"Bash": "command", "Write": "file_path", "Edit": "file_path",
                     "MultiEdit": "file_path", "Read": "file_path"}

#: The manager's own voice. A manager answering as the operator is a forged provenance claim
#: (`docs/fleet-surface.md` § The two prefixes are not interchangeable).
MANAGER_PREFIX = "Manager answer, via supervisor:"

#: Who the store records as the answerer. A pre-answer `Monitor` is NOT the gate-answerer
#: sub-agent, and the provenance must say which path settled the card — the pre-answer
#: criterion reads `answered_by` back out of the store, so a hardcoded value would make every
#: row look like the sub-agent answered it. Every value stays under the `supervisor:` namespace:
#: a manager never answers in the operator's name.
DEFAULT_ANSWERED_BY = "supervisor:gate-answerer"

#: A pick touching any of these is the operator's, whatever its recommendation. Matched
#: case-insensitively over the payload, the context and every option label — fail closed:
#: a false hit costs one card the operator was going to see anyway.
PICK_DENY = (
    ("prod/deploy", r"\bprod(uction)?\b|-prod\b|\bdeploy|make (apply|buca)|nuke-deploy|\brollout\b"),
    ("merge/release", r"\bmerg(e|es|ed|ing)\b|\brelease"),
    ("delete", r"\bdelet|\brm -|\bdrop\b|\bpurge|\bwipe|\bdestroy"),
    ("force-push", r"force[- ]?push|--force|reset --hard"),
    ("secrets", r"secret|credential|password|\btokens?\b|api[- ]?key|teamvault|keychain|\.env\b"),
    ("live-trade", r"\btrad(e|es|ing)\b|live account|\bbroker"),
    ("tdr", r"\bTDR\b|40 Decisions"),
    ("approve", r"\bapprov"),
    ("runtime", r"kubectl|launchctl|\brestart|\bkill"),
)

#: Classes that are the operator's only when an OPTION LABEL offers the action. A payload
#: that merely mentions one of these words is answerable — the 96 % pick-rate evidence
#: (972 of 1,014 picks where the operator took the recommendation) is why. Before this
#: split, `push`, `post`, `send`, `complete`, `tag` and `comment` anywhere in a payload sent
#: a harmless pick to the operator. A label that OFFERS the action ("push to origin",
#: "complete the task") still escalates: the operator is being asked to do it, not read it.
PICK_DENY_OPTION = (
    ("outbound", r"\bcomment|\be-?mail|\bpost(s|ed|ing)?\b|\brepl(y|ies|ied)\b|\bsend|\bpush"),
    ("disposition", r"\babort|\bcomplet(e|es|ed|ing)\b|\bhold\b|\bdefer"),
    ("release", r"\btag\b|\bpublish"),
)

#: How much of a pick's payload and context the verdict line carries.
PICK_TEXT_CAP = 1500

#: The dedup-key prefix a routine approve-run card carries — `attention-controller`
#: `cmd/approve-run` builds `command-approval:<key>`. It is the discriminator the store does
#: NOT give us as a field: `interrupt_class: approve` is self-report, so the key is what
#: proves the card came from the approve-run helper and not from another approve-class card.
APPROVE_KEY_PREFIX = "command-approval:"

#: The fenced command and the `cwd: `...`` line of an approve card's payload.
#: ⚠️ The SAME rule `attention-controller` `pkg/approve-command.go:ParseApprovePayload` uses
#: (first fenced block, `cwd:` excluded) — a private copy is exactly the drift that lets a
#: card be tiered on one command and run another.
APPROVE_FENCE_RE = re.compile(r"(?s)```[a-zA-Z0-9_-]*\n(.*?)\n```")
APPROVE_CWD_RE = re.compile(r"(?m)^cwd: `([^`]+)`$")

#: Severity order, so the stricter of two readings wins.
_RANK = {"allowlist": 0, "manager": 1, "operator": 2}


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, os.path.join(_HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


store_tls = _load("store_tls", "store-tls.py")


def stricter(a, b):
    """The more restrictive of two `{tier, form, reason}` readings; an unknown tier ranks top."""
    return a if _RANK.get(a.get("tier"), 3) >= _RANK.get(b.get("tier"), 3) else b


def resolve_self(arg_self, environ=None):
    """`(session_id, refusal)` — the env's session id when `--self` matches it, else a refusal."""
    env = (os.environ if environ is None else environ).get("CLAUDE_CODE_SESSION_ID", "")
    if not env:
        return None, "CLAUDE_CODE_SESSION_ID is unset, so this session cannot prove who it is"
    if not UUID_RE.match(env):
        return None, "CLAUDE_CODE_SESSION_ID is not a session id"
    if arg_self != env:
        return None, "--self does not match CLAUDE_CODE_SESSION_ID; ownership is never taken from an argument"
    return env, None


def question_hash(question):
    """What `--expect` must match: the parked call's request id, tool and full input."""
    body = json.dumps({"request_id": question.get("request_id"), "tool": question.get("tool_name"),
                       "input": question.get("input")}, sort_keys=True)
    return hashlib.sha256(body.encode("utf-8")).hexdigest()


def pick_hash(item):
    body = json.dumps({"item_id": item.get("item_id"), "payload": item.get("payload"),
                       "options": item.get("options")}, sort_keys=True)
    return hashlib.sha256(body.encode("utf-8")).hexdigest()


def parse_ts(value):
    """A timezone-aware datetime, or None for a missing or unparsable stamp."""
    if not isinstance(value, str) or not value.strip():
        return None
    try:
        stamp = datetime.datetime.fromisoformat(value.strip().replace("Z", "+00:00"))
    except ValueError:
        return None
    return stamp if stamp.tzinfo else None


def freshness_refusal(item, question):
    """Why the card cannot be tied to THIS park, or "" when it can."""
    created, requested = parse_ts(item.get("created_at")), parse_ts(question.get("requested_at"))
    if created is None or requested is None:
        return "freshness unverifiable: card created_at or park requested_at missing"
    if (requested - created).total_seconds() > FRESHNESS_SKEW_SECONDS:
        return "card predates the park it would settle — an answer for an earlier gate"
    return ""


SHELLS = ("sh", "bash", "zsh", "dash", "ksh", "fish")


def _inline_body_safe(body, tier_mod, depth):
    """An inline `-c` body is safe only when it is itself allowlist-tier and runs no script."""
    try:
        reading = tier_mod.tier_for("Bash", {"command": body}, tier_mod.load_allowlist())
    except Exception:
        return False
    return reading.get("tier") == "allowlist" and not runs_script_file(body, tier_mod, depth + 1)


def _argv_runs_script(argv, tier_mod, depth):
    """True when this one simple command hands unseen code to something that runs it."""
    while argv and os.path.basename(re.split(r"[<>]", argv[0])[0]) in WRAPPER_WORDS:
        head = os.path.basename(argv[0])
        rest = argv[1:]
        if head == "env" and any(a == "-S" or a.startswith(("-S", "--split-string")) for a in rest):
            return True  # `env -S 'interp file'` re-splits a string into a command
        argv = rest
        while argv and (re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*=.*", argv[0]) or argv[0].startswith("-")):
            argv = argv[1:]
    if not argv:
        return False
    word = argv[0]
    if "<" in word:
        return True  # `bash<x.sh`: an unspaced redirect feeds a file to the command word
    base = os.path.basename(word)
    if re.fullmatch(r"python3(\.\d+)?", base):
        base = "python3"
    if base == "xargs":
        # Option values (`-n 1`, `-I {}`) make the command's position unknowable, so ANY
        # argument that names an interpreter, a runner or a path script counts.
        for a in argv[1:]:
            b = os.path.basename(a)
            if re.fullmatch(r"python3(\.\d+)?", b) or b in INTERPRETERS or b in RUNNER_WORDS \
                    or a.startswith(("./", "../", "~/")) or SCRIPT_EXT.search(a):
                return True
        return False
    if base == "find":
        return any(a in ("-exec", "-execdir", "-ok", "-okdir") for a in argv[1:])
    if base in RUNNER_WORDS:
        return True
    if base == "git":
        args = argv[1:]
        for i, a in enumerate(args):
            value = args[i + 1] if a == "-c" and i + 1 < len(args) else (a[2:] if a.startswith("-c") and len(a) > 2 else None)
            if value is not None and ("!" in value or value.lower().startswith("alias.")):
                return True
        return False
    if base in INTERPRETERS:
        letters = "e" if base in ("node", "deno", "bun", "perl", "ruby", "php") else "c"
        index = tier_mod._inline_program_index(argv, letters)
        if index is not None:
            # An inline program: a shell body is judged like any command, and must be
            # allowlist-tier to pass; any other language's body is code no check here reads.
            if base in SHELLS and index < len(argv):
                return not _inline_body_safe(argv[index], tier_mod, depth)
            return True
        rest = argv[1:]
        if "-m" in rest or "-" in rest or any(not a.startswith("-") for a in rest) or not rest:
            return True
        return False
    return word.startswith(("./", "../", "~/")) or ("/" in word and bool(SCRIPT_EXT.search(word)))


def runs_script_file(cmd, tier_mod, depth=0):
    """True when any segment runs code no check here has read.

    That is: an interpreter handed a FILE, a module (`-m`) or stdin; an inline `-c`/`-e`
    program, unless it is a shell body that is itself allowlist-tier; a path script (`./x`,
    `dir/x.sh`); an unspaced redirect into the command word (`bash<x.sh`); and the launchers
    `xargs <cmd>`, `find -exec/-execdir`, `env -S`, `uv run`/`npx`/… and `git -c alias.*` /
    `git -c …=!…`. `make`, package-manager scripts and `go run` deliberately do not count —
    see `RUNNER_WORDS`.

    Raises nothing: a command the lexer cannot take apart reads as True, the conservative
    direction.
    """
    if depth > 8:
        return True
    try:
        segments, nested, _ = tier_mod.lex(cmd)
    except Exception:
        return True
    for inner in nested:
        if runs_script_file(inner, tier_mod, depth + 1):
            return True
    for segment in segments:
        # ⚠️ Read on the RAW segment: the tier lexer unwraps `env` itself, so `env -S 'x y'`
        # arrives as the single word `x y` and the flag that re-splits it is gone.
        if re.search(r"(^|\s)env\s(.*\s)?(-S|--split-string)", segment):
            return True
        try:
            _, argv = tier_mod.words(segment)
        except Exception:
            return True
        if any(re.search(r"\s", a) for a in argv[:1]):
            return True  # a command word holding whitespace is a string some launcher re-splits
        if _argv_runs_script(list(argv), tier_mod, depth):
            return True
    return False


def write_target_refusal(tool, inp, cwd):
    """Why a write-class call's target is outside the worker's own space, or ""."""
    if tool not in WRITE_TOOLS:
        return ""
    path = inp.get("file_path") if isinstance(inp, dict) else None
    if not isinstance(path, str) or not path.strip():
        return "write target unreadable"
    if not cwd:
        return "worker cwd unknown — the write target cannot be confined"
    home = os.path.expanduser("~")
    target = os.path.expanduser(path.strip())
    if not os.path.isabs(target):
        target = os.path.join(cwd, target)
    target = os.path.realpath(target)
    claude = os.path.realpath(os.path.join(home, ".claude"))
    if target == claude or target.startswith(claude + os.sep):
        return "write into ~/.claude is operator-only"
    roots = [os.path.realpath(cwd), os.path.realpath("/tmp")]
    if not any(target == r or target.startswith(r + os.sep) for r in roots if r != os.sep):
        return "write target %s is outside the worker's cwd and /tmp" % path
    return ""


def command_text(question):
    """The parked call's input as one string — the command for Bash, else the JSON."""
    inp = question.get("input")
    if question.get("tool_name") == "Bash" and isinstance(inp, dict):
        return str(inp.get("command") or "")
    return json.dumps(inp, sort_keys=True) if inp is not None else ""


def command_mismatch(tool, card_inp, park_inp, payload=""):
    """Why the card's displayed command is not the park's, or "" when it is.

    The card payload is `<Tool>: <detail>`, built by the permission hook from the SAME
    input the park carries, so an exact compare is the join a card without a `request_id`
    otherwise lacks. One producer runs many parks over its life, so without this an answer
    for an EARLIER park's command releases THIS one.

    ⚠️ Exact, never prefix. Two parks of one session can share a leading stanza, and a
    prefix match would accept the earlier card for the later park — the defect this
    closes. A payload at the hook's cap (`CARD_PAYLOAD_CAP`) shows a truncated detail that
    cannot be compared exactly, so it is refused rather than guessed at. A tool with no
    mapped detail field, or a side missing the field, is not comparable here and returns
    "" (the caller keeps its other gates).
    """
    field = CARD_DETAIL_FIELD.get(tool)
    if not field:
        return ""
    if not isinstance(card_inp, dict) or not isinstance(park_inp, dict):
        return ""
    displayed, parked = card_inp.get(field), park_inp.get(field)
    if displayed is None or parked is None:
        return ""
    if str(displayed) == str(parked):
        return ""
    if len(payload) >= CARD_PAYLOAD_CAP:
        return ("card payload truncated at %d runes — cannot verify it names this park's %s"
                % (CARD_PAYLOAD_CAP, field))
    return ("card shows %r but the park asks %r — refusing an answer for a different call"
            % (displayed, parked))


def _role_human(session_id, ledger):
    """`gate-owner-filter.py`'s `is_human` rule: only an explicit `role: human` counts."""
    return bool(session_id) and ((ledger or {}).get(session_id) or {}).get("role") == "human"


def decide(item_id, item, self_id, ledger, claims, holds, sessions, task_files,
           tier_mod, allowlist, own_mod, scope=None, seen=None, answering=False, expect=None,
           is_human=None, live=None, max_tier="operator"):
    """One verdict dict. Every input that could not be read arrives as `None`.

    `item` is the store record, `None` when unreadable, or `{}` when absent (404).
    `sessions` is the wrapper's session list; `task_files` the vault pages stamping
    the producer; `seen` this manager's dedup ledger (`{item_id: entry}`). `answering`
    is the `--answer` re-check, which REQUIRES a prior check entry and an `expect` match.
    """
    out = {"item_id": item_id, "kind": None, "verdict": SKIP, "why": "", "tier": None,
           "form": None, "tool": None, "command": None, "command_truncated": False,
           "file_path": None, "session_id": None, "task_file": None, "cwd": None,
           "expect": None, "recommended": None, "options": None, "payload": None,
           "context": None, "target": None}
    seen = seen or {}
    is_human = is_human or _role_human

    def done(verdict, why):
        out["verdict"], out["why"] = verdict, why
        return out

    entry = seen.get(item_id)
    if answering:
        # `failed` is answerable again: the arm ran and the STORE refused (or the arm could not
        # reach it), so the card is still open and this manager still owes it an answer.
        # Recording it as `answered` (as this did before 2026-12-13) made a refused write read
        # as a settled gate on the very next run — the ledger/store disagreement this exists to
        # stop.
        if not entry or entry.get("state") not in ("checked", "failed") \
                or entry.get("verdict") != ANSWERABLE:
            return done(SKIP, "not checked answerable by this manager first (ledger: %s)"
                        % ((entry or {}).get("state") or "no entry"))
    elif entry:
        return done(SKIP, "already handled by this manager (%s %s)"
                    % (entry.get("state"), entry.get("verdict")))

    if item is None:
        return done(SKIP, "store unreadable")
    if not item:
        return done(SKIP, "not a store item")
    if item.get("state") != "open":
        return done(SKIP, "card not open (%s)" % (item.get("state") or "no state"))
    mech = item.get("answer_mechanism")
    if mech == "message":
        if item.get("interrupt_class") == "approve":
            # Ride the SAME kill switch as picks: an operator who has disabled automated
            # message-card answering must not still get approve cards answered.
            if not PICK_ANSWERING_ENABLED:
                return done(SKIP, PICK_DISABLED_WHY)
            # Clause 1 — the key. An approve-class message card is this path's ONLY when it
            # carries the approve-run key; a card claiming `approve` without it keeps the
            # pre-existing refusal, so nothing else widens.
            if not is_approve_card(item):
                return done(ESCALATE, "approve card without a %s key — not this path's"
                            % APPROVE_KEY_PREFIX)
            out["kind"] = "approve"
        else:
            out["kind"] = "pick"
            if not PICK_ANSWERING_ENABLED:
                return done(SKIP, PICK_DISABLED_WHY)
            refusal = pick_shape_refusal(item)
            if refusal:
                return done(ESCALATE, refusal)
    elif mech == "permission":
        out["kind"] = "permission"
    else:
        return done(ESCALATE, "not a permission or pick card (%s)" % (mech or "no mechanism"))
    producer = item.get("producer_id") or ""
    out["session_id"] = producer or None
    if not producer:
        return done(ESCALATE, "card names no producing session")
    if is_human(producer, ledger):
        return done(ESCALATE, "role: human — the operator's own workspace, never a manager's")
    if holds is None:
        return done(ESCALATE, "hold store unreadable")
    if producer in holds:
        return done(ESCALATE, "session carries an operator hold")

    own, why = own_mod.verdict(self_id, producer, ledger, scope=scope,
                               target=item.get("target"))
    if not own:
        if (claims or {}).get(producer) == self_id and self_id:
            why = "adopted by this session (ownership claim)"
        else:
            # Auto-adopt a dead-spawner gate — operator-approved 2026-11-19, card
            # 0a5572c2fcb2edae48e00277b277cb55: "auto-adopt for dead-spawner gates only,
            # rubric-limited". A gate whose spawner is not live would otherwise wait for a
            # manager turn (or time out) because no live spawner owns it. Adoption does NOT
            # bypass the rubric: every later check (UNATTENDED_TOOLS, tier allowlist/manager,
            # no script file, readable brief) still runs, so a production-touching or
            # operator-tier prompt is refused below. FAIL CLOSED: `live is None` (registry
            # unreadable) or an unnameable spawner escalates, never adopts.
            #
            # ⚠️ **A producer with NO ledger row is the same case one step earlier.** It was
            # spawned outside the ledger path entirely, so no row will ever name a spawner and
            # no manager can ever be asked for it — escalating there is a wait with no
            # responder. Adopted under the same rubric.
            #
            # ⚠️ **`producer != self_id` guards BOTH arms, and it is the load-bearing one.**
            # A session's own ledger row names ITS spawner, so for its own card the spawn-edge
            # check fails ("spawned by X, not this session") and `Scope.admission()` refuses
            # explicitly as self-approval. If either adopt arm could still fire there, a
            # manager whose own row names a DEAD spawner would adopt and answer its own card —
            # the exact self-approval the scope layer refuses. The guard therefore sits above
            # both branches rather than inside the newer one, and the two fail-closed inputs
            # are unchanged: an unreadable ledger (`ledger is None`) and an unreadable registry
            # (`live is None`) escalate, never adopt.
            row = (ledger or {}).get(producer)
            spawner = own_mod.spawner_of(row)
            adopted = ""
            if producer != self_id and self_id and live is not None and ledger is not None:
                if row is None:
                    adopted = "adopted: no ledger row for producer %s" % producer[:8]
                elif spawner and spawner not in live:
                    adopted = "adopted: spawner %s not live" % spawner[:8]
            if not adopted:
                return done(ESCALATE, "not this session's worker: %s" % why)
            why = adopted

    if out["kind"] == "approve":
        out["expect"] = approve_hash(item)
        if answering and expect != out["expect"]:
            return done(SKIP, "expect mismatch: the card changed since it was judged")
        return decide_approve(item, out, done, why, task_files, producer, scope,
                              tier_mod, allowlist, max_tier=max_tier)

    if out["kind"] == "pick":
        out["expect"] = pick_hash(item)
        if answering and expect != out["expect"]:
            return done(SKIP, "expect mismatch: the card changed since it was judged")
        return decide_pick(item, out, done, why, task_files, producer)

    if sessions is None:
        return done(SKIP, "wrapper session list unreadable")
    row = next((s for s in sessions if isinstance(s, dict) and s.get("id") == producer), None)
    if row is None:
        return done(SKIP, "wrapper holds no session %s" % producer[:8])
    question = row.get("question")
    if not isinstance(question, dict) or not question.get("request_id"):
        return done(SKIP, "wrapper holds no parked question for %s" % producer[:8])
    if question.get("kind") == "question":
        # An AskUserQuestion park. Until 2026-11-29 this fell into the escalate branch below,
        # so only the fleet round could answer it and its 15-minute cycle lost to the worker's
        # ~11-minute question timeout. It is now judged under the pick rules: one question,
        # one recommended option, no operator-only class. `answer_argv` emits `deny` + the
        # label, which is the shape `commands/goal-answer.md` states for a question.
        out["kind"] = "question"
        if not PICK_ANSWERING_ENABLED:
            return done(SKIP, PICK_DISABLED_WHY)
        out["expect"] = question_hash(question)
        if answering and expect != out["expect"]:
            return done(SKIP, "expect mismatch: the parked call changed since it was judged")
        return decide_question(question, item, out, done, why, task_files, producer)
    if question.get("kind") != "permission":
        return done(ESCALATE, "wrapper park is a %s, not a permission" % (question.get("kind") or "typeless"))
    out["tool"] = question.get("tool_name")
    if out["tool"] not in UNATTENDED_TOOLS:
        return done(ESCALATE, "tool not unattended-answerable: %s" % (out["tool"] or "unnamed"))
    card_tool, card_inp = tier_mod.parse_payload(item.get("payload"))
    if card_tool != out["tool"]:
        return done(ESCALATE, "card names tool %s but the park is %s" % (card_tool, out["tool"]))
    stale = freshness_refusal(item, question)
    if stale:
        return done(ESCALATE, stale)
    text = command_text(question)
    out["command"], out["command_truncated"] = text[:COMMAND_CAP], len(text) > COMMAND_CAP
    inp = question.get("input")
    if isinstance(inp, dict) and inp.get("file_path"):
        out["file_path"] = str(inp["file_path"])
    out["cwd"] = row.get("cwd") or None

    full = tier_mod.tier_for(question.get("tool_name"), question.get("input") or {}, allowlist)
    card = tier_mod.tier_for_payload(item.get("payload"), allowlist)
    reading = stricter(full, card)
    out["tier"], out["form"] = reading.get("tier"), reading.get("form")
    if reading.get("tier") == "operator":
        return done(ESCALATE, "operator tier: %s" % reading.get("reason"))
    if reading.get("tier") not in ("allowlist", "manager"):
        return done(ESCALATE, "unknown tier %r reads as operator" % reading.get("tier"))
    # A caller that may only settle the mechanical tier states that ceiling here, so the
    # invariant is enforced at EVERY acting step rather than only at its own probe. The tier
    # is read from the parked call AND the card payload, and the `expect` hash covers only the
    # call — so a payload edit between probe and answer can raise the tier while the hash still
    # matches. SKIP is the right verdict: it books nothing, so the card stays available to the
    # gate-answerer that is allowed to apply the rubric.
    if _RANK.get(reading.get("tier"), 3) > _RANK.get(max_tier, 3):
        return done(SKIP, "tier %r is above this path's ceiling %r — left for the gate-answerer"
                    % (reading.get("tier"), max_tier))
    if out["command_truncated"]:
        return done(ESCALATE, "%s input truncated at %d chars — not judgeable in full" % (out["tool"], COMMAND_CAP))
    outside = write_target_refusal(out["tool"], inp, out["cwd"])
    if outside:
        return done(ESCALATE, outside)
    if out["tool"] == "Bash" and runs_script_file(text, tier_mod):
        return done(ESCALATE, "Bash runs a script file — unseen code")

    if task_files is None:
        return done(ESCALATE, "brief unreadable: vault pages could not be walked")
    if len(task_files) != 1:
        return done(ESCALATE, "brief unreadable: %d vault pages stamp %s" % (len(task_files), producer[:8]))
    out["task_file"] = str(task_files[0])
    out["expect"] = question_hash(question)
    if answering and expect != out["expect"]:
        return done(SKIP, "expect mismatch: the parked call changed since it was judged")
    # ⚠️ LAST gate, deliberately. Everything above joins on the producer and the tool NAME;
    # one producer runs many parks over its life, and a card carrying no `request_id` —
    # every permission card the child's hook produces — has nothing else to join on. Without
    # the two checks below an answer for an EARLIER park releases THIS one: measured
    # 2026-12-08, card d123d850… showed a `git … ls-remote` probe while its release resolved
    # to `go … test`, and neither card carried a request_id. Placed after the reason-bearing
    # gates so a card that is also operator-tier / truncated / a script still reports THAT
    # reason; either way it is refused.
    bound = item.get("request_id") or ""
    if bound and bound != question.get("request_id"):
        return done(ESCALATE, "card names gate %s but the park is %s — refusing an answer for a different call"
                    % (bound, question.get("request_id")))
    mismatch = command_mismatch(card_tool, card_inp, question.get("input"), item.get("payload") or "")
    if mismatch:
        return done(ESCALATE, mismatch)
    return done(ANSWERABLE, "%s; %s" % (why, reading.get("reason")))


def pick_shape_refusal(item):
    """Why a `message` card is not a pick this answerer may take, or "" when it is."""
    if item.get("interrupt_class") != "pick":
        return "message card is %s, not a pick" % (item.get("interrupt_class") or "unclassed")
    if item.get("producer_kind") != "session":
        return "pick raised by %s, not a worker session" % (item.get("producer_kind") or "no producer kind")
    if item.get("provenance_class") == "hook" or item.get("questions"):
        return "a hook menu (modal) card — answered by keystroke, not by this path"
    return ""


def is_approve_card(item):
    """True for a routine approve-run card: a `message` card carrying the approve-run key.

    `interrupt_class: approve` alone is NOT enough — the class is self-report on the card, so
    the `command-approval:` dedup key is what proves the card came from `cmd/approve-run`.
    """
    return (item.get("answer_mechanism") == "message"
            and item.get("interrupt_class") == "approve"
            and str(item.get("dedup_key") or "").startswith(APPROVE_KEY_PREFIX))


def approve_hash(item):
    """The `--expect` hash for an approve card: id, key, target, payload and options."""
    body = json.dumps({"item_id": item.get("item_id"), "dedup_key": item.get("dedup_key"),
                       "target": item.get("target"), "payload": item.get("payload"),
                       "options": item.get("options")}, sort_keys=True)
    return hashlib.sha256(body.encode("utf-8")).hexdigest()


def approve_command(payload):
    """`(command, cwd, ok)` from an approve card's payload — the ONE extraction rule.

    Mirrors `attention-controller` `pkg/approve-command.go:ParseApprovePayload`: the first
    fenced block is the command, and a `cwd: `...`` line is excluded from it. `ok` is False
    when the payload carries no fenced block, which is a refusal (no command to tier).
    """
    body = str(payload or "")
    match = APPROVE_FENCE_RE.search(body)
    if not match:
        return "", "", False
    command = match.group(1).strip()
    if not command:
        return "", "", False
    found = APPROVE_CWD_RE.search(body)
    return command, (found.group(1).strip() if found else ""), True


def manager_subjects(scope):
    """The kinded subjects this manager answers for, derived from `--self`.

    A goal manager's scope carries its goal titles; a TOPIC manager's carries its topic titles
    as well (`Scope.self_topics`), because `attention-controller` `resolveTarget` falls through
    to `topic:<title>` when no goal manager owns the producer. An unresolved scope carries
    neither, and an empty set refuses (fail closed) rather than matching every card.

    ⚠️ **Both kinds, one set.** Until 2026-12-13 this returned `goal:` subjects only and a
    `topic:<title>` card escalated at the target clause, so the topic tier answered no approve
    card at all. Widening it is by SUBJECT, never blanket: a topic manager's titles come from
    the `## Goals` list on the page that stamps it, so a card for a goal its topic does not
    declare is still `target … is not this manager's subject`.
    """
    # ⚠️ **The fleet tier's subject IS the routing decision, and ONLY that.** Its
    # `self_goals` is every goal the vault walk saw — the scope branch needs a non-empty
    # `own_titles` to resolve at all — so deriving subjects from it would hand a
    # fleet-spawned worker's goal-targeted approve card to the fleet manager, the blanket
    # widening `admission()` refuses. Return `{"fleet"}` and nothing else.
    if getattr(scope, "is_fleet_manager", False):
        return {"fleet"}
    subjects = {"goal:%s" % g for g in getattr(scope, "self_goals", None) or []}
    subjects |= {"topic:%s" % t for t in getattr(scope, "self_topics", None) or []}
    return subjects


def option_labels(item):
    labels = []
    for opt in item.get("options") or []:
        label = opt.get("label") if isinstance(opt, dict) else opt
        if isinstance(label, str) and label.strip():
            labels.append(label.strip())
    return labels


def recommended_option(item):
    """The ONE recommended label, or None when none or several are marked."""
    flagged = [str(o.get("label")).strip() for o in item.get("options") or []
               if isinstance(o, dict) and o.get("recommended") is True and o.get("label")]
    if not flagged:
        flagged = [label for label in option_labels(item) if "(recommended" in label.lower()]
    return flagged[0] if len(flagged) == 1 else None


def pick_deny_class(texts, patterns=PICK_DENY):
    """The first class in `patterns` any text names, or None."""
    joined = "\n".join(t for t in texts if isinstance(t, str))
    for name, pattern in patterns:
        if re.search(pattern, joined, re.IGNORECASE):
            return name
    return None


def pick_deny_refusal(texts, labels):
    """Why a pick/question is operator-only, or "" when it is answerable.

    Two passes, because the classes differ in WHERE they bind. `PICK_DENY` binds over the
    payload and the context as well as the labels — an action named in the brief is the
    operator's wherever it appears. `PICK_DENY_OPTION` binds over the LABELS only: a payload
    that mentions `push` is prose, while an option offering `push` is the operator being
    asked to do it.
    """
    hit = pick_deny_class(list(texts) + list(labels))
    if hit:
        return "touches an operator-only class: %s" % hit
    hit = pick_deny_class(labels, PICK_DENY_OPTION)
    if hit:
        return "offers an operator-only action: %s" % hit
    return ""


def decide_pick(item, out, done, own_why, task_files, producer):
    labels = option_labels(item)
    out["options"] = labels
    out["payload"] = str(item.get("payload") or "")[:PICK_TEXT_CAP]
    out["context"] = str(item.get("context") or "")[:PICK_TEXT_CAP]
    choice = recommended_option(item)
    if choice is None:
        return done(ESCALATE, "no single recommended option")
    out["recommended"] = choice
    hit = pick_deny_refusal([item.get("payload"), item.get("context")], labels)
    if hit:
        return done(ESCALATE, "pick %s" % hit)
    if task_files is None:
        return done(ESCALATE, "brief unreadable: vault pages could not be walked")
    if len(task_files) != 1:
        return done(ESCALATE, "brief unreadable: %d vault pages stamp %s" % (len(task_files), producer[:8]))
    out["task_file"] = str(task_files[0])
    return done(ANSWERABLE, "%s; one recommended option, no operator-only class" % own_why)


def question_options(question):
    """`[(label, recommended)]` from an AskUserQuestion park's first question.

    The park carries the tool's own input shape — `{questions: [{question, header,
    multiSelect, options: [{label, description}]}]}` — not a store card's `options` list,
    so the pick rules' `option_labels` cannot read it.
    """
    inp = question.get("input")
    qs = inp.get("questions") if isinstance(inp, dict) else None
    first = qs[0] if isinstance(qs, list) and qs and isinstance(qs[0], dict) else {}
    opts = first.get("options") if isinstance(first.get("options"), list) else []
    pairs = []
    for opt in opts:
        if not isinstance(opt, dict):
            continue
        label = str(opt.get("label") or "").strip()
        if label:
            pairs.append((label, opt.get("recommended") is True))
    return pairs


def decide_question(question, item, out, done, own_why, task_files, producer):
    """An AskUserQuestion park, judged under the pick rules.

    The answer shape is `deny` + the chosen label, never `allow`: `allow` would let the tool
    run in a tty-less session and wait ~11 minutes (`commands/goal-answer.md`). Anything
    that is not one question with one recommended option is the operator's, and so is any
    question whose text or options name an operator-only class.
    """
    inp = question.get("input")
    qs = inp.get("questions") if isinstance(inp, dict) else None
    if not isinstance(qs, list) or len(qs) != 1 or not isinstance(qs[0], dict):
        return done(ESCALATE, "question park holds %s questions — exactly one is answerable"
                    % (len(qs) if isinstance(qs, list) else 0))
    if qs[0].get("multiSelect"):
        return done(ESCALATE, "multi-select question — no single answer")
    pairs = question_options(question)
    labels = [label for label, _ in pairs]
    out["options"] = labels
    out["payload"] = str(qs[0].get("question") or "")[:PICK_TEXT_CAP]
    out["context"] = str(item.get("payload") or "")[:PICK_TEXT_CAP]
    flagged = [label for label, rec in pairs if rec] or \
              [label for label in labels if "(recommended" in label.lower()]
    if len(flagged) != 1:
        return done(ESCALATE, "question carries %d recommended options" % len(flagged))
    out["recommended"] = flagged[0]
    hit = pick_deny_refusal([out["payload"], out["context"]], labels)
    if hit:
        return done(ESCALATE, "question %s" % hit)
    if task_files is None:
        return done(ESCALATE, "brief unreadable: vault pages could not be walked")
    if len(task_files) != 1:
        return done(ESCALATE, "brief unreadable: %d vault pages stamp %s" % (len(task_files), producer[:8]))
    out["task_file"] = str(task_files[0])
    return done(ANSWERABLE, "%s; one recommended option, no operator-only class" % own_why)


def decide_approve(item, out, done, own_why, task_files, producer, scope, tier_mod, allowlist,
                   max_tier="operator"):
    """A routine approve-run card, gated by the four clauses. Every failure names its clause.

    The widening this arm is: a manager may now release a `command-approval:` card, a class
    only the operator could answer before. The four clauses are the WHOLE of that widening,
    and each fails closed — a card that misses any one is the operator's, as it was.

    Clause 1 (the key) is enforced at the routing site, BEFORE ownership; clauses 2–4 run here,
    after it. Ownership still gates every clause, so a manager only answers a card raised by a
    worker in its own subject.
    """
    # Clause 2 — the target names this manager's OWN kinded subject, derived from `--self`.
    target = item.get("target")
    subjects = manager_subjects(scope)
    if not subjects or target not in subjects:
        return done(ESCALATE, "target %r is not this manager's subject" % (target or "unset"))
    out["target"] = target

    # Clause 3 — the fenced command classifies manager or allowlist, fail closed. An exec
    # error, a timeout or any other classifier failure is the operator's, never an allow.
    command, cwd, ok = approve_command(item.get("payload"))
    if not ok:
        return done(ESCALATE, "approve card carries no fenced command")
    out["command"] = command[:COMMAND_CAP]
    out["command_truncated"] = len(command) > COMMAND_CAP
    out["cwd"] = cwd or None
    if out["command_truncated"]:
        return done(ESCALATE, "command truncated at %d chars — not judgeable in full" % COMMAND_CAP)
    try:
        reading = tier_mod.tier_for("Bash", {"command": command}, allowlist)
    except Exception as err:  # a failed or timed-out classifier fails CLOSED
        return done(ESCALATE, "command tier unresolved (%s) — fail closed" % type(err).__name__)
    reading = reading if isinstance(reading, dict) else {}
    tier = reading.get("tier")
    if tier not in ("allowlist", "manager"):
        return done(ESCALATE, "operator tier: %s" % (reading.get("reason") or "unclassified"))
    if _RANK.get(tier, 3) > _RANK.get(max_tier, 3):
        return done(SKIP, "tier %r is above this path's ceiling %r — left for the gate-answerer"
                    % (tier, max_tier))
    if runs_script_file(command, tier_mod):
        # The permission arm refuses this at its own step; the same command must not ride an
        # approve card instead, where its body is code no check here has read.
        return done(ESCALATE, "Bash runs a script file — unseen code")
    out["tier"], out["form"] = tier, reading.get("form")

    # Clause 4 — exactly one recommended option, and it is the one the answer will carry.
    choice = recommended_option(item)
    if choice is None:
        return done(ESCALATE, "no single recommended option")
    out["recommended"] = choice
    out["options"] = option_labels(item)
    out["payload"] = str(item.get("payload") or "")[:PICK_TEXT_CAP]
    out["context"] = str(item.get("context") or "")[:PICK_TEXT_CAP]

    if task_files is None:
        return done(ESCALATE, "brief unreadable: vault pages could not be walked")
    if len(task_files) != 1:
        return done(ESCALATE, "brief unreadable: %d vault pages stamp %s" % (len(task_files), producer[:8]))
    out["task_file"] = str(task_files[0])
    return done(ANSWERABLE, "%s; approve card, target matches, %s tier, one recommended option"
                % (own_why, tier))


def ledger_state_for_exit(rc):
    """The ledger state one arm exit code implies, as `(state, delivery)`.

    ⚠️ Zero-or-not is the wrong test, and using it was a review finding on this change
    (2026-12-13). The arm's three outcomes are distinct:

      0  ANSWERED — the store took the write and a carrier reported delivery
      3  RECORDED — `ExitNotDelivered`: the store TOOK THE WRITE, only delivery is
         unconfirmed. Recording `failed` reported a settled card as still open and left
         it re-answerable, which the store then refuses `ALREADY_ANSWERED`.
      1/2/4 FAILED — the store refused the write, the arm refused, or nothing was
         answered: the card is still open and this manager still owes it an answer.
    """
    if rc == 0:
        return "answered", "delivered"
    if rc == 3:
        return "answered", "unconfirmed"
    return "failed", ""


def answer_argv(verdict, by=DEFAULT_ANSWERED_BY):
    """`claude-wrapper attention-answer` argv for an `answerable` verdict, or None otherwise."""
    if verdict.get("verdict") != ANSWERABLE:
        return None
    base = ["claude-wrapper", "attention-answer", "answer",
            verdict["item_id"], "--by", by]
    if verdict.get("kind") == "permission":
        return base + ["--decision", "allow"]
    if verdict.get("kind") == "question" and verdict.get("recommended") and PICK_ANSWERING_ENABLED:
        # `deny` + the label, never `allow`: `allow` lets the tool run in a tty-less session
        # and wait ~11 minutes before the worker exits unanswered (`commands/goal-answer.md`).
        return base + ["--decision", "deny",
                       "--answer-text", "%s %s" % (MANAGER_PREFIX, verdict["recommended"]),
                       "--answerer", "manager"]
    if verdict.get("kind") == "approve" and verdict.get("recommended") and PICK_ANSWERING_ENABLED:
        # ⚠️ BARE label, never MANAGER_PREFIX: `attention-controller` `cmd/approve-run`
        # `verdict()` releases only when `answer.value` starts with `run it`; the prefixed
        # form reads `unanswered`, the helper polls to PENDING, and the command never runs.
        # The manager voice rides `--answerer manager` (answer.answerer), not the text.
        return base + ["--answer-text", verdict["recommended"], "--answerer", "manager"]
    if verdict.get("kind") == "pick" and verdict.get("recommended") and PICK_ANSWERING_ENABLED:
        return base + ["--answer-text", "%s %s" % (MANAGER_PREFIX, verdict["recommended"]),
                       "--answerer", "manager"]
    return None


def _get_json(url):
    """Parsed body, `{}` on a 404, `None` on any other failure."""
    try:
        with urllib.request.urlopen(
            url, timeout=TIMEOUT, context=store_tls._ssl_context()
        ) as resp:
            return json.load(resp)
    except urllib.error.HTTPError as err:
        return {} if err.code == 404 else None
    except (urllib.error.URLError, OSError, ValueError):
        return None


def read_holds(path=None):
    try:
        with open(path or HOLDS, encoding="utf-8") as fh:
            data = json.load(fh)
    except FileNotFoundError:
        return {}
    except (OSError, ValueError):
        return None
    holds = data.get("holds") if isinstance(data, dict) else None
    return holds if isinstance(holds, dict) else None


def read_sessions():
    data = _get_json(WRAPPER + "/api/1.0/sessions")
    if isinstance(data, dict) and isinstance(data.get("sessions"), list):
        return data["sessions"]
    return data if isinstance(data, list) else None


def read_open_items():
    """Every OPEN store item, or `None` when the store cannot be read.

    `GET /api/1.0/attention` returns open items only, so this is the same set the board
    renders. Read once per run: one wake line may name a session carrying several gates,
    and the expansion must not cost a fetch per item.
    """
    items = _get_json("%s/api/1.0/attention" % STORE)
    if not isinstance(items, list):
        return None
    return [it for it in items if isinstance(it, dict) and it.get("state") == "open"]


def expand_session_token(token, items):
    """The open items a SESSION token names — a full session id, or its 8-hex prefix.

    ⚠️ This is the reason the gate-answerer's evaluated set was empty for the woken
    manager-tier gates. `attention-controller`'s aged-gate wake types
    `attention gate: <sid8> (<label>): <detail>` (`pkg/manager-wake-job.go`,
    `managerGateRecordLine`) — a session prefix in the slot
    `commands/steps/attention-watcher.md` tells the manager to hand over as an item id.
    `ManagerGateRecord` carries no ItemID (`pkg/manager-gate.go`), so the wake cannot name
    a card, and the check returned `skip | not a store item` for every one of them.
    Measured 2026-11-29: 231 of 239 `rule=tier-manager` gates in a 15 h window were never
    checked by any answerer.

    A pane id never matches a producer id, so the tab-gate skip is unchanged: this returns
    `[]` for one and the caller falls through to the existing verdict.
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


def stamp_index():
    """`{session_id: [page paths]}` over every vault page's `claude_session_id`, or None.

    One walk for the whole run — it reads every vault, so walking once per item made a
    four-item run cost four full walks (measured 2026-11-18: 16 s for six items). The walk
    is `claude-wrapper fleet-sessions --stamps-json`, the Go home of `fleet-sessions.py`'s
    `_walk_task_stamps()`.
    """
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "fleet-sessions", "--stamps-json"],
            capture_output=True, text=True, timeout=60)
        if proc.returncode != 0:
            return None
        stamps = json.loads(proc.stdout or "[]")
        index = {}
        for stamp in stamps:
            sid, path = stamp.get("session_id"), stamp.get("path")
            if sid and path:
                index.setdefault(sid, []).append(path)
        return index
    except Exception:
        return None


def ledger_path(self_id, root=None):
    if not isinstance(self_id, str) or not UUID_RE.match(self_id):
        raise ValueError("ledger key is not a session id: %r" % (self_id,))
    return os.path.join(root or LEDGER_DIR, "%s.json" % self_id)


class Ledger:
    """This manager's dedup ledger, held under an exclusive lock for one run.

    The lock spans read → decide → write, so two answerers dispatched for the same item (a
    `--digest` line and a re-arm) cannot both find it unseen.
    """

    def __init__(self, path):
        self.path, self.items, self._lock = path, {}, None

    def __enter__(self):
        os.makedirs(os.path.dirname(self.path), exist_ok=True)
        self._lock = open(self.path + ".lock", "a")
        fcntl.flock(self._lock, fcntl.LOCK_EX)
        try:
            with open(self.path, encoding="utf-8") as fh:
                data = json.load(fh)
            items = data.get("items") if isinstance(data, dict) else None
            self.items = items if isinstance(items, dict) else {}
        except FileNotFoundError:
            self.items = self._read_legacy()
        except (OSError, ValueError):
            # ⚠️ An unreadable ledger is not an empty one: every item reads as already
            # handled, so nothing is judged twice — the run answers nothing instead.
            self.items = None
        return self

    def _read_legacy(self):
        """The pre-move ledger under `~/.claude/state`, or an empty item map.

        A manager that judged items before the move keeps them a `skip`; without this
        fallback a re-emitted gate would be judged (and answered) a second time. Only
        the default location falls back — an explicit `SUPERVISOR_GATE_ANSWER_DIR` is
        the caller's own store. An unreadable legacy file is `None`, the same
        fail-closed answer as an unreadable current one.
        """
        if os.environ.get("SUPERVISOR_GATE_ANSWER_DIR"):
            return {}
        legacy = os.path.join(LEGACY_LEDGER_DIR, os.path.basename(self.path))
        if not os.path.isfile(legacy):
            return {}
        try:
            with open(legacy, encoding="utf-8") as fh:
                data = json.load(fh)
        except (OSError, ValueError):
            return None
        items = data.get("items") if isinstance(data, dict) else None
        return items if isinstance(items, dict) else {}

    def record(self, item_id, **fields):
        if self.items is None:
            return
        fields["at"] = time.time()
        self.items[item_id] = fields

    def forget(self, item_id):
        """Drop one entry, returning the card to every other answerer.

        A booked card is `skip` for this manager's lifetime, so a path that books a card and
        then fails to answer it would strand that gate permanently — the dispatched
        gate-answerer would read `skip` and never look again. Releasing is the only repair.
        """
        if self.items is None:
            return
        self.items.pop(item_id, None)

    def save(self):
        if self.items is None:
            return
        cutoff = time.time() - LEDGER_TTL_SECONDS
        kept = {k: v for k, v in self.items.items() if isinstance(v, dict) and v.get("at", 0) >= cutoff}
        tmp = "%s.%d.tmp" % (self.path, os.getpid())
        with open(tmp, "w", encoding="utf-8") as fh:
            json.dump({"items": kept}, fh)
        os.replace(tmp, self.path)

    def __exit__(self, *exc):
        try:
            self.save()
        finally:
            fcntl.flock(self._lock, fcntl.LOCK_UN)
            self._lock.close()
        return False


class _AllSeen(dict):
    """The `seen` view of an unreadable ledger: every item is already handled."""

    def get(self, key, default=None):
        return {"state": "ledger-unreadable", "verdict": "unknown"}


def load_inputs(self_id=""):
    """Every store and file the decision reads — one seam, so tests can replace it whole.

    `scope` is the durable half of the ownership predicate: the vault's answer to "whose work
    is this", which is what lets a manager answer a card raised by a PEER's worker. It is
    loaded once per invocation — the answer cannot change within a run — and an empty
    `self_id` yields an unresolved Scope that admits nothing.

    ⚠️ **This is a SECOND full vault walk, on top of `stamp_index`'s.** Measured 2026-11-18,
    one walk costs ~3 s over both vaults, so a check now pays roughly twice the walk it did
    before. Acceptable for a background agent, but it is the obvious thing to fix if the
    answerer's latency ever matters: `stamp_index` and `session-scope.load()` want the same
    pages, and sharing one walk is a contained follow-up.
    """
    tier_mod = _load("permission_tier", "permission-tier.py")
    own_mod = _load("own_park_check", "own-park-check.py")
    filt = _load("session_ownership", "session-ownership.py")
    scope_mod = _load("session_scope", "session-scope.py")
    return {
        "tier_mod": tier_mod, "own_mod": own_mod, "is_human": filt.is_human,
        "ledger": own_mod._spawn_ledger().read_ledger(), "claims": filt.load_claims(),
        "holds": read_holds(), "sessions": read_sessions(),
        "allowlist": tier_mod.load_allowlist(), "index": stamp_index(),
        "scope": scope_mod.load(self_id),
        # Live session ids from the Claude Code registry, or None when unreadable. Used only
        # to decide whether a gate's spawner is dead (auto-adoption, below); None means
        # unknown, and adoption refuses rather than guessing.
        "live": filt.live_ids(),
    }


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--self", dest="self_id", default="")
    parser.add_argument("--item", action="append", default=[])
    parser.add_argument("--answer", action="store_true",
                        help="re-check ONE item and, only when answerable, answer it")
    parser.add_argument("--expect", default="",
                        help="with --answer: the `expect` hash the check printed")
    parser.add_argument("--dry", action="store_true",
                        help="classify WITHOUT recording a ledger entry — the pre-answer probe")
    parser.add_argument("--by", default=DEFAULT_ANSWERED_BY,
                        help="with --answer: the provenance the store records (must be supervisor:*)")
    parser.add_argument("--max-tier", dest="max_tier", default="operator",
                        choices=("allowlist", "manager", "operator"),
                        help="refuse (without booking) any card above this tier — a caller that "
                             "may only settle the mechanical tier passes `allowlist`")
    parser.add_argument("--release", action="store_true",
                        help="drop this item's ledger entry, returning the card to other answerers")
    args = parser.parse_args(argv)
    if not args.by.startswith("supervisor:"):
        parser.error("--by must start with 'supervisor:' — a manager never answers in the operator's name")
    if args.release and len(args.item) != 1:
        parser.error("--release takes exactly one --item")
    if not args.self_id or not args.item:
        parser.error("pass --self <this session id> and at least one --item")
    if args.answer and (len(args.item) != 1 or not args.expect):
        parser.error("--answer takes exactly one --item and its --expect hash")
    self_id, refusal = resolve_self(args.self_id)
    if refusal:
        print("REFUSED: %s" % refusal)
        return 2

    if args.release:
        item_id = args.item[0].strip()
        if item_id.startswith("hst:"):
            item_id = item_id[len("hst:"):]
        with Ledger(ledger_path(self_id)) as book:
            book.forget(item_id)
        print(json.dumps({"item_id": item_id, "released": True}))
        return 0

    inputs = load_inputs(self_id)
    index = inputs["index"]
    with Ledger(ledger_path(self_id)) as book:
        seen = _AllSeen() if book.items is None else book.items
        def judge(real_id, record, answering, expect):
            """One verdict line for `real_id`, printed as it is produced."""
            producer = (record or {}).get("producer_id") or ""
            pages = None if index is None else index.get(producer, [])
            verdict = decide(real_id, record, self_id, inputs["ledger"], inputs["claims"],
                             inputs["holds"], inputs["sessions"], pages, inputs["tier_mod"],
                             inputs["allowlist"], inputs["own_mod"],
                             scope=inputs.get("scope"), seen=seen,
                             answering=answering, expect=expect,
                             is_human=inputs["is_human"], live=inputs.get("live"),
                             max_tier=args.max_tier)
            print(json.dumps(verdict))
            return verdict

        for item_id in args.item:
            item_id = item_id.strip()
            if item_id.startswith("hst:"):
                item_id = item_id[len("hst:"):]
            item = _get_json("%s/api/1.0/attention/%s" % (STORE, item_id))
            # ⚠️ A wake line's token is a SESSION, not a card (see expand_session_token).
            # Resolve it to that session's open items so the gates it names are actually
            # evaluated instead of skipped as `not a store item`. A pane id resolves to
            # nothing and falls through to the existing verdict, so the tab-gate skip holds.
            if item == {} and SESSION_TOKEN_RE.match(item_id):
                if args.answer:
                    print("NOT_ANSWERED: %s is a session token, not an item id — "
                          "re-run the check to list its open items" % item_id)
                    return 4
                resolved = expand_session_token(item_id, read_open_items())
                if resolved:
                    for sub in resolved:
                        sub_id = str(sub.get("item_id") or "")
                        if not sub_id:
                            continue
                        verdict = judge(sub_id, sub, False, None)
                        if verdict["verdict"] in (ANSWERABLE, ESCALATE) and not args.dry:
                            book.record(sub_id, state="checked", verdict=verdict["verdict"],
                                        expect=verdict["expect"], why=verdict["why"])
                    continue
            verdict = judge(item_id, item, args.answer, args.expect or None)
            if not args.answer:
                if verdict["verdict"] in (ANSWERABLE, ESCALATE) and not args.dry:
                    book.record(item_id, state="checked", verdict=verdict["verdict"],
                                expect=verdict["expect"], why=verdict["why"])
                continue
            argv_ = answer_argv(verdict, by=args.by)
            if argv_ is None:
                print("NOT_ANSWERED: re-check reads %s — %s" % (verdict["verdict"], verdict["why"]))
                return 4
            # Recorded BEFORE the answer runs: a second `--answer` for this item, from any
            # answerer, now finds `answering` and refuses, even if this process dies mid-call.
            book.record(item_id, state="answering", verdict=ANSWERABLE, expect=verdict["expect"])
            book.save()
            sys.stdout.flush()
            rc = subprocess.run(argv_).returncode
            state, delivery = ledger_state_for_exit(rc)
            book.record(item_id, state=state, verdict=ANSWERABLE, expect=verdict["expect"],
                        rc=rc, delivery=delivery)
            if state == "failed":
                print("ARM_FAILED: exit %d — the card is still open; the ledger records "
                      "`failed` so this item stays answerable" % rc)
            elif delivery == "unconfirmed":
                print("ARM_RECORDED: exit 3 — the store accepted the answer; delivery is "
                      "unconfirmed, so the ledger records `answered` (delivery unconfirmed)")
            return rc
    return 0


if __name__ == "__main__":
    sys.exit(main())
