#!/usr/bin/env python3
"""Does this session OWN this subject? The one definition, and the one read behind it.

`docs/session-tiers.md` § Keep-alive states the definition in prose:

> **Owner:** a manager owns a subject only when its session reads `LIVE` **and** its loop reads
> `OK`, `WORKING`, `LAPSED`, `IDLE` or `STALE`. A loop reading `STOPPED` is **not** an owner; a loop
> reading `SLEEPING`, `UNARMED`, `INVALID` or `WRONG-BRANCH`, or a probe that cannot answer, is
> **cannot-tell** — never `not-owner`. `EXITED` adds no verdict of its own: an `ABSENT` session is
> `not-owner` first.

This module is that sentence as code, and the only place in the tree that decides it. Before it,
four scripts each answered "who owns this" from their own combination of a page's
`claude_session_id` and a liveness probe, and they disagreed:

| Site | What it called an owner (read 2026-11-08) |
|---|---|
| the worker keep-alive's `goal_manager_live()` (then Python, now `pkg/worker_keepalive_decider.go`) | a goal page whose `claude_session_id` reads `LIVE` — session only, loop never read |
| `topic-keepalive.py` | session liveness **and** `manager-liveness --state` cadence, combined inline |
| `gate-owner-filter.py` § GOAL SCOPE | the goal page's `claude_session_id` plus task-page stamps, from the vault |
| `session-scope.py` | a page's `claude_session_id` stamp taken as ownership, loop liveness never read |

The disagreement was a live hole, not a tidiness complaint: a goal manager that ran
`/supervisor:stop` keeps its session with its loop `STOPPED`. The worker keep-alive deferred to
it — *"the goal tier resumes it"* — but the goal round is exactly what stopped, so the worker had
no keeper and nothing said so. Zero instances on 2026-11-08, and the code allowed it.

## Three answers, and the third is not a synonym for the second

  owner         the session is `LIVE` and its loop is `OK`, `WORKING`, `LAPSED`, `IDLE` or `STALE` — it runs the round
  not-owner     a definite answer: nothing owns this subject right now
  cannot-tell   the probe could not decide, **or** the loop says the manager is deliberately not
                running or unreadable (`SLEEPING`, `UNARMED`, `INVALID`, `WRONG-BRANCH`); `EXITED`
                adds no verdict of its own — an `ABSENT` session is `not-owner` first

⚠️ **`cannot-tell` never collapses into `not-owner`.** `not-owner` is what licenses a caller to
hand the subject to another keeper — the fleet leg resuming a worker, a manager being resumed or
started. Answering `not-owner` on a failed read therefore licenses a **second writer** on a
subject whose first is merely unmeasurable, which is the failure every probe in this repo is
written to avoid (`topic-keepalive.py`'s `UNKNOWN` is never death; `fleet-keeper` reports a
failed probe and never treats it as fine).

## The table, in priority order

```
  loop STOPPED                   not-owner    loop-stopped         a stand-down, whoever the session is
  loop SLEEPING                  cannot-tell  loop-sleeping        date-gated: nothing due before its instant
  session NONE                   not-owner    no-session           nothing recorded to own the subject
  session UNKNOWN/AMBIG/MALFORM  cannot-tell  session-undecidable  the instrument could not answer
  session ABSENT                 not-owner    session-absent       the conversation is gone
  loop INVALID                   cannot-tell  loop-invalid         a record exists and cannot be read
  loop UNREADABLE                cannot-tell  loop-unreadable      the loop probe itself failed
  loop UNARMED                   cannot-tell  loop-unarmed          nothing has ever armed it
  loop WRONG-BRANCH              cannot-tell  loop-wrong-branch     the record lives on another tier
  session LIVE, loop OK/WORKING/LAPSED/IDLE/STALE  owner  live-armed  the definition
  session LIVE, loop not read    cannot-tell  loop-unread          a caller that named no subject
```

⚠️ **`STOPPED` outranks the session, and `no-session` outranks the remaining loop states.** A
deliberate stand-down owns nothing whatever its session reads — that is the hole this module
closes. And a subject that records no session at all is owned by nobody, so a stale or unreadable
cadence file beside it is not a reason to withhold the answer a caller acts on: the manager was
never recorded, so there is no first writer for a second to collide with. `ABSENT` outranks the
unreadable loop states for the same reason, and `SLEEPING` outranks `ABSENT` because a date-gated
subject whose session died is still not due until its instant.

## Reading a session's loop when the caller only has an id

The loop is per SUBJECT, and its record is keyed by `<branch>--<slug>`. A caller holding only a
session id (the gate filter's spawner, its claim holder) gets the subject from the manager's own
registration file in `MANAGER_DIR` (`<session-id>.json`, below), which carries `subject`,
`branch` and `vault` — written by the tier resolution that already decided which manager a
session is, so this module and that decision cannot disagree. No registration means no subject to
read, which is `loop-unread`: `cannot-tell`, never `not-owner`.

## Cost

One `liveness-oracle.py --check` (an HTTP probe, 30 s timeout) and one `claude-wrapper
manager-liveness --state` (files only) per resolution. That is why `gate-owner-filter.py` asks once
per arm about its own `--self` and never per poll — a caller on a hot path must cache, not
re-resolve.

## Usage

    owner.py --session <id> [--subject <name> --branch goal|topic|fleet|task]
    owner.py --subject <name> --branch goal [--vault <path>] [--dir <dir>] [--topics-dir <dir>]
    owner.py --keeper --vault <path> [--goal <name>]... [--task-topic <name>]...

Prints `<verdict>\\t<reason>\\t<session>\\t<loop>\\t<detail>` and exits 0 for every verdict it
can answer — the verdict IS the answer, and a non-zero exit would make `not-owner` read as a
failure to every `if` that wraps it. Exit 2 means the arguments did not resolve to anything
readable.

`--keeper` prints the tier that keeps the row on line 1 — `goal`, `topic`, `fleet`, or
`cannot-tell` when the rung that stopped the walk could not be measured — and, for every answer
but `fleet`, `<rung>\\t<verdict>\\t<reason>\\t<session id>\\t<loop>` on line 2. A caller acts on
line 1 alone; line 2 is what it reports.
"""
import argparse
import json
import os
import re
import subprocess
import sys
from dataclasses import dataclass

SCRIPTS = os.path.dirname(os.path.abspath(__file__))
#: The `claude-wrapper` binary — the Go `manager-liveness` subcommand replaces the
#: former Python script. `CLAUDE_WRAPPER_BIN` is the seam a test or a host with a
#: non-standard install overrides.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)

OWNER = "owner"
NOT_OWNER = "not-owner"
CANNOT_TELL = "cannot-tell"

#: No value at all — distinct from every probe word, so a caller can tell "not read" from
#: "read and unknown".
NONE = "NONE"

#: `scripts/liveness-oracle.py`'s documented contract is the EXIT CODE, not the text:
#: `LIVE` (0) / `ABSENT` (1) / `UNKNOWN` (2) / `AMBIGUOUS` (3) / `MALFORMED` (4).
VERDICT_BY_EXIT = {0: "LIVE", 1: "ABSENT", 2: "UNKNOWN", 3: "AMBIGUOUS", 4: "MALFORMED"}
UNDECIDABLE_SESSION = ("UNKNOWN", "AMBIGUOUS", "MALFORMED")

#: `ABSENT` is believed only when the instrument also says so in words. ⚠️ Exit 1 is `ABSENT`'s
#: code and every Python traceback's code, and `ABSENT` is the one verdict that authorises a
#: resume — so a crashed instrument would read as a dead manager and a second writer would be
#: started over a live one. `liveness-oracle.py --check` prints `ABSENT — <message>` to stderr
#: on every genuine `ABSENT`; matched per LINE and on a word boundary, so `ABSENTEE` and a prose
#: mention do not count.
_ABSENT_WORD = re.compile(r"ABSENT\b")

#: `manager-liveness --state`'s vocabulary, plus this module's own word for "the probe could
#: not answer at all". ⚠️ `UNREADABLE` is NOT one of the five: it is a fact about the instrument,
#: not about the subject, and folding it into `INVALID` (a record that exists and cannot be
#: read) would report a crashed probe as a broken record.
#: `WRONG-BRANCH` is the record-on-another-tier answer `--state` gained 2026-11-09: a probe
#: that named the wrong tier is not a lapse, so it must never be restarted on.
#: ⚠️ `IDLE` and `WORKING` must be here: a word missing from this list reads as
#: `UNREADABLE`, so a live `IDLE` manager read as "cannot tell" instead of an owner — the
#: opening for a second writer that step 9 below exists to close.
#: `EXITED` is the answer `--state` gained 2026-11-18: the arm record is FRESH but the session
#: it names is gone. It belongs here for the same reason `IDLE` and `WORKING` do — a word
#: missing from this list reads as `UNREADABLE`, so a manager the instrument positively
#: identified as exited would be reported as "the probe could not answer", which is a
#: different fact and the wrong one to hand a reader deciding whether to open a session.
#: It is not a restart: an exited session cannot be restarted, only resumed.
LOOP_STATES = ("OK", "WORKING", "LAPSED", "IDLE", "STALE", "STOPPED", "SLEEPING", "UNARMED",
               "INVALID", "WRONG-BRANCH", "EXITED")
PROBE_FAILED = "UNREADABLE"

#: `manager-liveness`'s tiers. A loop record carries its branch in the slug
#: (`goal--<base>`), because a topic and a goal may share a name.
BRANCHES = ("goal", "topic", "fleet", "task")

PROBE_TIMEOUT = 30  # seconds, on both probes: a hung liveness probe must not wedge a tick

MANAGER_DIR = os.path.expanduser(
    os.environ.get("SUPERVISOR_WORKER_MANAGER_DIR")
    or os.environ.get("WORKER_MANAGER_STATE_DIR")
    or "~/.claude/state/worker-manager"
)

#: Vault folder names that hold subject pages. Both generations are listed so a vault left on the
#: pre-2026-09-13 names (`23 Goals` / `23 Topics`) still resolves, exactly as `session-scope.py`'s
#: `PROBE_GOALS` does.
SUBJECT_DIRS = {
    "goal": ("24 Goals", "23 Goals", "goals"),
    "topic": ("23 Topics", "topics"),
    "task": ("25 Tasks", "24 Tasks", "tasks"),
}


@dataclass(frozen=True)
class Ownership:
    """One answer: the verdict, why, and the two facts it was built from.

    `session` and `loop` are the raw probe words (`NONE` when not read), never a second opinion
    about ownership — a caller that must act differently on `SLEEPING` than on `INVALID` reads
    them and does not re-derive the verdict from them.
    """

    verdict: str
    reason: str
    session: str = NONE
    loop: str = NONE
    session_id: str = ""
    detail: str = ""

    @property
    def is_owner(self) -> bool:
        return self.verdict == OWNER

    @property
    def is_cannot_tell(self) -> bool:
        return self.verdict == CANNOT_TELL

    def describe(self) -> str:
        """`session LIVE, loop OK` — the two facts in one phrase.

        ⚠️ **Callers embed this verbatim in the line they print, and a round log is grepped for
        it.** A caller's report of an owner has to carry the evidence the verdict rests on, so a
        reader — or a later audit of a round log — can tell an owner-by-definition from a jump
        taken for some other reason. The worker keep-alive prints `goal manager <id> is an owner
        (session LIVE, loop OK)` for exactly that reason.
        """
        return f"session {self.session}, loop {self.loop}"

    def __str__(self) -> str:
        return f"{self.verdict} ({self.reason}: {self.describe()})"


def verdict_of(session: str, loop: str) -> tuple:
    """`(verdict, reason)` for one `(session, loop)` pair — `docs/session-tiers.md` § Keep-alive.

    The whole point of this module is that this function is the ONLY place the two signals are
    combined. A caller that branches on `session` and `loop` itself to decide ownership is the
    defect the module exists to remove; a caller that branches on them to choose an ACTION
    (`leave` a stopped manager alone, `restart` a live one whose loop is `INVALID`) is fine —
    the facts are public, the verdict is not.
    """
    session = session or NONE
    loop = loop or NONE
    # 1. A deliberate stand-down owns nothing, whatever its session reads. This is the case the
    #    module exists for: the session lingers, the round is stopped, and a worker deferred to
    #    it is kept by nobody.
    if loop == "STOPPED":
        return NOT_OWNER, "loop-stopped"
    # 2. A date-gated subject is not re-arming until its instant BY DESIGN. It owns nothing now
    #    and will own again by itself, so a caller must not hand its workers to another keeper.
    if loop == "SLEEPING":
        return CANNOT_TELL, "loop-sleeping"
    # 3. Nothing is recorded to own the subject at all. Outranking the remaining loop states is
    #    deliberate: a never-started subject beside a stale cadence file is still unowned, and
    #    the action a caller takes on it (open it, resume its worker) creates the FIRST writer
    #    rather than a second.
    if session == NONE:
        return NOT_OWNER, "no-session"
    # 4. The instrument could not answer. Never death, never ownership.
    if session in UNDECIDABLE_SESSION:
        return CANNOT_TELL, "session-undecidable"
    # 5. The conversation is gone. Nothing owns the subject, and there is no first writer left
    #    for a second to collide with — so this is a definite answer even beside a loop record
    #    that cannot be read. (SLEEPING is checked above it deliberately: a date-gated subject
    #    whose session died is still not due, so its caller must not hand the work on yet.)
    if session == "ABSENT":
        return NOT_OWNER, "session-absent"
    # 6-8. The loop could not be read, for three different reasons, all of which are cannot-tell:
    #      a record that exists and cannot be parsed, a probe that crashed, and a subject nothing
    #      has ever armed.
    if loop == "INVALID":
        return CANNOT_TELL, "loop-invalid"
    if loop == PROBE_FAILED:
        return CANNOT_TELL, "loop-unreadable"
    if loop == "UNARMED":
        return CANNOT_TELL, "loop-unarmed"
    #    A record on ANOTHER tier is the same shape: the probe named the wrong branch, so this
    #    subject's own loop is unknown. Its own reason, because a reader acting on "unreadable"
    #    would go looking for a broken probe instead of a wrong `--branch`.
    if loop == "WRONG-BRANCH":
        return CANNOT_TELL, "loop-wrong-branch"
    # 9. THE DEFINITION.
    # ⚠️ `IDLE` is an OWNER. The record carries a WORK SIGNAL beside the round cadence
    # (`work=<seconds>s` in `--state`'s detail: the age of the manager's own transcript),
    # and `IDLE` means a round and that work are both old while a live gate still watches
    # the subject — armed and woken, producing nothing. It holds the subject exactly as an
    # `OK` manager does, so a caller must not open a second writer for it; the action it
    # needs is the operator's attention (the topic tier renders it), never a fresh spawn.
    # `WORKING` — no round inside the limit, but the transcript moved — is an owner too:
    # the session is mid-turn on the subject. `LAPSED` — the arm file is past the hard cap
    # while the transcript still moves — is an owner as well, and for the stronger reason:
    # the session is demonstrably alive, so a second writer must not be opened onto it.
    if session == "LIVE" and loop in ("OK", "WORKING", "LAPSED", "IDLE", "STALE"):
        return OWNER, "live-armed"
    # 10. A caller that named a session but no subject has no loop to read. That is not an owner
    #     on the evidence, and it is not "no owner" either.
    return CANNOT_TELL, "loop-unread"


# ---------------------------------------------------------------------------------------------
# The probes.
# ---------------------------------------------------------------------------------------------


def session_verdict(sid: str) -> str:
    """`LIVE` / `ABSENT` / `UNKNOWN` / `AMBIGUOUS` / `MALFORMED`, from the instrument.

    ⚠️ **Read the exit code, never the text.** `liveness-oracle.py` prints `LIVE` to stdout and
    every other verdict to stderr, so a stdout scan collapses them all to `UNKNOWN` — which is
    what made `ABSENT` unreachable in `topic-keepalive.py` until 2026-10-30, and `ABSENT` is the
    only verdict that licenses a resume.

    ⚠️ **An unrunnable or hung probe is `UNKNOWN` too**, and `ABSENT` additionally needs the
    instrument's own word on stderr — see `_ABSENT_WORD`. Both are cannot-tell, never death.
    """
    try:
        probe = subprocess.run(
            [sys.executable, os.path.join(SCRIPTS, "liveness-oracle.py"), "--check", sid],
            capture_output=True, text=True, timeout=PROBE_TIMEOUT,
        )
    except (OSError, subprocess.SubprocessError):
        return "UNKNOWN"
    verdict = VERDICT_BY_EXIT.get(probe.returncode, "UNKNOWN")
    if verdict == "ABSENT" and not any(
        _ABSENT_WORD.match(line) for line in (probe.stderr or "").splitlines()
    ):
        return "UNKNOWN"
    return verdict


def live_session_names() -> "set[str] | None":
    """Every name a LIVE session carries — or `None` when the roster could not be read.

    ⚠️ **`None` is not the empty set, and the difference decides whether a duplicate is
    spawned.** "No live session carries this name" is the answer that licenses an open, so a
    probe that failed must be undecidable rather than empty. Every caller treats `None` as
    `cannot-tell` and acts on nothing.

    ⚠️ **A name is not an id.** Two sessions can share one, so a hit proves *a* live session
    of that name, never that it is this subject's manager. That is exactly enough for the one
    question this answers: the page records no `claude_session_id`, so an exact name match is
    the only evidence left that somebody is already working the subject. It is the same join
    `agents/fleet-sweep-reader.md` § Step 2 already documents for resolving a session to its
    task file — "the stamp, else an exact `<name>.md`".
    """
    try:
        probe = subprocess.run(
            [sys.executable, os.path.join(SCRIPTS, "liveness-oracle.py"),
             "--list", "--json"],
            capture_output=True, text=True, timeout=PROBE_TIMEOUT,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    if probe.returncode != 0:
        return None
    try:
        rows = json.loads(probe.stdout)
    except ValueError:
        return None
    if not isinstance(rows, list):
        return None
    names = set()
    for row in rows:
        if not isinstance(row, dict) or not row.get("alive"):
            continue
        for key in ("name", "formerNames"):
            value = row.get(key)
            if isinstance(value, str):
                names.add(value.strip())
            elif isinstance(value, list):
                names.update(str(item).strip() for item in value)
    names.discard("")
    return names


def loop_state(subject: str, branch: str = "goal", vault: str = "") -> tuple:
    """`(state, detail)` for one subject's loop, or `(PROBE_FAILED, "")` when it could not answer.

    ⚠️ **Bounded and guarded, because a keep-alive tick runs this for every subject it holds.**
    Without the timeout a stuck `manager-liveness` blocks the tick forever — worse than the
    abort the guard prevents, because no verdict is ever printed at all.

    ⚠️ **The detail is returned, not dropped.** `--state` prints `<STATE>\\t<slug>\\t<detail>` and
    the detail is the only place a reader learns WHAT a state is waiting for — for a sleep it
    carries the instant.
    """
    if not subject or branch not in BRANCHES:
        return NONE, ""
    argv = [CLAUDE_WRAPPER, "manager-liveness",
            "--state", "--subject", subject, "--branch", branch]
    # ⚠️ `--vault` is passed when the caller has one: `--state` answers `UNARMED` only once the
    # subject's page resolves under it, so without the vault a never-armed goal whose page lives
    # in another vault reads as a refused, unresolvable name instead of an unarmed loop.
    if vault:
        argv += ["--vault", vault]
    try:
        probe = subprocess.run(
            argv,
            capture_output=True, text=True, timeout=PROBE_TIMEOUT,
        )
    except (OSError, subprocess.SubprocessError):
        return PROBE_FAILED, ""
    # `--state` exits 0 for every state it can answer, so a non-zero exit is the child dying.
    if probe.returncode != 0:
        return PROBE_FAILED, ""
    fields = ((probe.stdout.splitlines() or [""])[0]).split("\t")
    state = fields[0].strip()
    detail = fields[2].strip() if len(fields) > 2 else ""
    # ⚠️ An unrecognised word is the INSTRUMENT's answer, not the subject's, so it reads as
    # `PROBE_FAILED` — never `INVALID`, which the action ladder restarts a LIVE manager on.
    # Folding it into `INVALID` is how a state the probe later learns (`WRONG-BRANCH`, 2026-11-09)
    # would restart a healthy manager on a word this module had never seen.
    if state not in LOOP_STATES:
        return PROBE_FAILED, detail
    return state, detail


def registration(sid: str) -> tuple:
    """`(subject, branch, reason)` for a manager session — `(None, None, reason)` on a failed read.

    The file is written by the tier resolution at arm time (`docs/subject-resolution.md`
    § Recording, and `scripts/fleet-register.py` for the fleet tier), so it carries the same
    subject the manager itself resolved — not a guess from a session name. ⚠️ The id is joined
    into a path, so it must be a bare filename: a value carrying `/`, `\\` or `..` would read an
    arbitrary `*.json` outside the registration dir.
    """
    if not isinstance(sid, str) or not sid:
        return None, None, "no session id to resolve"
    if sid in (".", "..") or "/" in sid or "\\" in sid or "\x00" in sid:
        return None, None, f"session id {sid!r} is not a bare filename"
    path = os.path.join(MANAGER_DIR, f"{sid}.json")
    try:
        with open(path, encoding="utf-8") as handle:
            record = json.load(handle)
    except FileNotFoundError:
        return None, None, f"no manager registration at {path}"
    except (OSError, ValueError) as err:
        return None, None, f"{path} is unreadable ({err})"
    if not isinstance(record, dict):
        return None, None, f"{path} is not a registration object"
    subject = record.get("subject")
    branch = record.get("branch")
    # ⚠️ **`isinstance(subject, str)` is load-bearing, not defensive dressing.** A record whose
    # `subject` is a list or a number is truthy, so a bare `not subject` check lets it through
    # and it reaches `os.path.join` / `subprocess.run` as a non-string: an uncaught `TypeError`
    # out of the resolver, which is neither a verdict nor `cannot-tell`.
    if not isinstance(subject, str) or not subject or branch not in BRANCHES:
        return None, None, f"{path} carries no usable subject/branch"
    return subject, branch, ""


def registration_vault(sid: str) -> str:
    """The vault a manager's registration names, or "" — the vault the stop's page write reads.

    A stop is the page's `running: false` (no `.stopped` marker), so a resolver reading a
    session's loop needs the vault its page lives in. Same path guards as `registration()`.
    """
    if not isinstance(sid, str) or not sid:
        return ""
    if sid in (".", "..") or "/" in sid or "\\" in sid or "\x00" in sid:
        return ""
    path = os.path.join(MANAGER_DIR, f"{sid}.json")
    try:
        with open(path, encoding="utf-8") as handle:
            record = json.load(handle)
    except (OSError, ValueError):
        return ""
    if not isinstance(record, dict):
        return ""
    vault = record.get("vault")
    return vault if isinstance(vault, str) else ""


_VAULT_ROOTS = None


def _vault_roots() -> dict:
    """`{name: root path}` from `vault-cli config list --output json`, read once per process.

    `None`/`{}` when the config cannot be read — the caller then passes no `--vault`, which
    is the pre-existing behaviour rather than a guess at a path.
    """
    global _VAULT_ROOTS
    if _VAULT_ROOTS is not None:
        return _VAULT_ROOTS
    try:
        proc = subprocess.run(
            ["vault-cli", "config", "list", "--output", "json"],
            capture_output=True, text=True, timeout=30)
        payload = json.loads(proc.stdout) if proc.returncode == 0 else None
    except (OSError, subprocess.SubprocessError, ValueError):
        payload = None
    roots = {}
    for entry in payload or []:
        if isinstance(entry, dict):
            name = (entry.get("name") or "").strip()
            path = (entry.get("path") or "").strip()
            if name and path:
                roots[name] = path
    _VAULT_ROOTS = roots
    return roots


def vault_root(vault: str) -> str:
    """A vault ROOT path for `manager-liveness --state --vault` (which takes a path).

    A registration records the vault NAME (`private-personal`); a path passes through. An
    unknown name maps to `""` — the state read then runs without `--vault`, the pre-existing
    behaviour, never a wrong root.
    """
    if not vault:
        return ""
    if os.path.isabs(vault):
        return vault
    roots = _vault_roots()
    if vault in roots:
        return roots[vault]
    folded = vault.strip().lower()
    for name, path in roots.items():
        if name.strip().lower() == folded:
            return path
    return ""


def frontmatter(text: str) -> str:
    """The page's frontmatter block, or `""` when it has none."""
    if not text.startswith("---"):
        return ""
    end = text.find("\n---", 3)
    return text[3:end] if end != -1 else ""


def scalar(fm: str, key: str) -> str:
    """One frontmatter scalar, or `""`.

    ⚠️ `[ \\t]*`, never `\\s*`: `\\s` matches the newline, so an EMPTY value makes the regex
    swallow the line break and return the NEXT key's line as this key's value — a page carrying
    `claude_session_id:` with no id would read as having one.
    """
    m = re.search(rf"^{re.escape(key)}:[ \t]*(.*)$", fm, re.MULTILINE)
    return m.group(1).strip().strip("\"'") if m else ""


#: Every spelling of "no id recorded", compared case-insensitively — the same set
#: `goals-declaration.py` uses for "declares nothing".
_EMPTY_IDS = frozenset({"", "[]", "null", "~"})


def page_session_id(fm: str) -> str:
    """The manager a goal, topic or task page records, or `""`.

    `claude_session_id` is the only field a goal or topic page records its manager in; the
    retired `manager_session_id` fallback was removed once both vaults were migrated.

    ⚠️ **Every spelling of "no id" is `""` here, and this is the only place that decides it.**
    `scalar()` returns the literal text after the colon, so `claude_session_id: null` arrives
    as four non-empty characters — and `liveness-oracle.py`'s `is_session_id` admits any
    lowercase prefix *by design* (it must accept the 12-char recovery prefix its own
    `AMBIGUOUS` verdict hands back). The probe therefore answers `ABSENT`, and `ABSENT` is the
    one verdict that licenses a resume, so a page carrying `null` was resumed as if it named a
    dead session. Measured 2026-11-08: the worker keep-alive printed `resume` for a row whose
    id was the string `null`.

    ⚠️ **Folded here, never inside `scalar()`.** `scalar()` reads every key on the page —
    `status`, `phase`, `defer_date` — and `defer_date: null` must keep reaching
    `defer-date.py` as the unreadable value that parks a row, not as "no defer".
    """
    value = scalar(fm, "claude_session_id").strip()
    return "" if value.lower() in _EMPTY_IDS else value


# ---------------------------------------------------------------------------------------------
# The resolutions.
# ---------------------------------------------------------------------------------------------


def of_session(sid: str, subject: str = "", branch: str = "goal") -> Ownership:
    """Resolve a session id, reading its loop from its own registration when no subject is given."""
    if not sid:
        loop, detail = (loop_state(subject, branch) if subject else (NONE, ""))
        verdict, reason = verdict_of(NONE, loop)
        return Ownership(verdict, reason, NONE, loop, "", detail)
    if not subject:
        resolved, branch, why = registration(sid)
        if not resolved:
            session = session_verdict(sid)
            verdict, reason = verdict_of(session, NONE)
            # A live session with no registration is not an owner on evidence we do not have.
            # The registration's own reason rides in `detail`, so a reader can act on it.
            return Ownership(verdict, reason, session, NONE, sid, why)
        subject = resolved
    session = session_verdict(sid)
    loop, detail = loop_state(subject, branch, vault_root(registration_vault(sid)))
    verdict, reason = verdict_of(session, loop)
    return Ownership(verdict, reason, session, loop, sid, detail)


def of_page(fm: str, subject: str, branch: str = "goal", vault: str = "") -> Ownership:
    """Resolve the manager a goal or topic page records, reading that subject's loop."""
    sid = page_session_id(fm)
    loop, detail = loop_state(subject, branch, vault)
    session = session_verdict(sid) if sid else NONE
    verdict, reason = verdict_of(session, loop)
    return Ownership(verdict, reason, session, loop, sid, detail)


def of_caller(sid: str, vault: str, subject: str, branch: str = "goal", directory: str = "") -> Ownership:
    """Does THIS session own THIS subject? The caller-anchored answer.

    The page's `claude_session_id` is the anchor: a session owns a subject iff the page records
    that session. ⚠️ **This is deliberately the only identity comparison in this module.**
    `of_session()` answers *"is the caller live and is the subject's loop armed"* — a live
    foreign worker passes it — so it cannot gate a stand-down; that is the defect
    `session-scope.py`'s table row above records.

    Three outcomes, and the middle one is load-bearing: an unreadable page or a page recording
    no session is `cannot-tell`, never `not-owner`, because `not-owner` licenses a second
    writer. A caller gating a stand-down refuses on both.
    """
    page, reason = locate(vault, subject, branch, directory)
    if reason:
        return Ownership(CANNOT_TELL, reason, NONE, NONE, sid, reason)
    if not page:
        return Ownership(NOT_OWNER, "no page", NONE, NONE, sid, "")
    try:
        with open(page, encoding="utf-8") as fh:
            fm = frontmatter(fh.read())
    except (OSError, UnicodeDecodeError) as err:
        return Ownership(CANNOT_TELL, f"{page} is unreadable ({err})", NONE, NONE, sid, page)
    anchor = page_session_id(fm)
    if not anchor:
        return Ownership(CANNOT_TELL, "page records no session", NONE, NONE, sid, page)
    # A caller may pass a prefix (`sid8`, a roster `[ref]`), exactly as `liveness-oracle.py`
    # accepts one. A unique 6+ char prefix resolves; anything shorter is not an identity claim.
    if anchor == sid or (len(sid) >= 6 and anchor.startswith(sid)):
        return Ownership(OWNER, "caller-anchored", NONE, NONE, anchor, page)
    return Ownership(NOT_OWNER, "page records another session", NONE, NONE, anchor, page)


def locate(vault: str, subject: str, branch: str = "goal", directory: str = "") -> tuple:
    """`(path, reason)` — the subject page, or why it could not be shown that there is none.

    ⚠️ **An unreadable FOLDER is not an absent page, and the two must not collapse.** The
    caller answers `not-owner` when no page exists, and `not-owner` licenses a second keeper;
    a directory this process cannot list tells us nothing about whether the subject has a
    manager, so it is reported as a reason and the caller answers `cannot-tell`. A folder that
    genuinely is not there (`FileNotFoundError`) IS a known absence — the vault may keep its
    goals elsewhere — so it stays on the not-owner path.
    """
    if branch not in SUBJECT_DIRS:
        return "", ""
    roots = [directory] if directory else list(SUBJECT_DIRS[branch])
    for root in roots:
        base = os.path.join(vault, root)
        try:
            entries = os.listdir(base)
        except FileNotFoundError:
            continue
        except OSError as err:
            return "", f"{base} is unreadable ({err})"
        for entry in entries:
            if entry.lower() == subject.lower() + ".md":
                return os.path.join(base, entry), ""
    return "", ""


def page_path(vault: str, subject: str, branch: str = "goal", directory: str = "") -> str:
    """The subject page's path, matched by exact basename — never a fuzzy or prefix match.

    ⚠️ **Exact basename, as `docs/subject-resolution.md` requires:** two subjects may differ only
    in punctuation, and a prefix match would read one goal's manager as another's.

    ⚠️ **`fleet` has no subject page, and returns none.** The fleet manager manages no page
    (`scripts/fleet-register.py`), so falling back to the goal folders for that branch would
    resolve a GOAL page as if it were the fleet's subject.

    ⚠️ **A caller that decides an OWNERSHIP verdict must use `locate()` instead.** This returns
    `""` for both "no such page" and "the folder could not be read", and only the first of those
    is a known absence.
    """
    return locate(vault, subject, branch, directory)[0]


def goals_section(text: str) -> list[str]:
    """The lines under the page's `## Goals` heading, up to the next `## ` heading.

    ⚠️ **This is the only region a declaration counts in, and the narrowness is the point.**
    A whole-file substring match also matches a `# Progress` entry, a quoted comment or an
    unrelated section that merely *mentions* the goal — and every such match made a goal look
    covered by a topic manager whose keep-alive never touches it, which suppresses a real card.
    A page with no `## Goals` heading declares nothing. ⚠️ **Any heading ends the section,
    whatever its level** — a `# Progress` immediately after `## Goals` is a different section.
    """
    lines: list[str] = []
    inside = False
    for line in text.splitlines():
        stripped = line.strip()
        if stripped.startswith("#"):
            level = len(stripped) - len(stripped.lstrip("#"))
            if level <= 2:
                inside = stripped.lower() == "## goals"
            # ⚠️ **A `###` subsection stays inside `## Goals`.** A topic page groups its goals
            # under `### Lever …` sub-headings (measured 2026-11-25 on
            # `23 Topics/Development Pipeline Throughput.md`: 54 goals under four `###` levers,
            # and the old any-heading rule saw 6 intro lines and declared none of them). Only a
            # level-1/2 heading ends the section.
            continue
        if inside:
            lines.append(line)
    return lines


def declared_goals(text: str) -> list[str]:
    """Every goal this topic page's `## Goals` list declares, first link per bullet.

    The LIST twin of `declares()`. That predicate answers "does this page declare THIS goal";
    this one answers "which goals does it declare", which is what a topic manager's scope is
    built from (`session-scope.py`). ⚠️ **One parser, two questions** — `declares()` is
    implemented on top of this, so the two cannot disagree about which bullets count, and the
    narrowness below applies to both.

    ⚠️ **Only a list entry declares.** A `## Goals` section routinely carries prose recording a
    goal's REMOVAL, and a section-wide `[[…]]` scan reads that retraction as a declaration —
    `agents/topic-verify.md` § parse_widths names this defect and measured it four times on
    2026-09-20. Over-matching here makes a goal look covered and suppresses its real card, so
    only a `-`/`*` bullet whose FIRST wikilink is the goal counts.
    """
    out = []
    for line in goals_section(text):
        if not line.lstrip().startswith(("- ", "* ")):
            continue
        start = line.find("[[")
        if start == -1:
            continue
        ends = [i for i in (line.find("]]", start), line.find("|", start), line.find("#", start)) if i != -1]
        if not ends:
            continue
        target = line[start + 2 : min(ends)].strip()
        if target:
            out.append(target)
    return out


def declares(text: str, goal: str) -> bool:
    """Does this topic page list `[[<goal>]]` in its goals list?

    Obsidian resolves `[[link]]` case-insensitively, so `[[my goal]]` against `My Goal.md` DOES
    declare it; a case-sensitive test would card a covered manager. The bullet-and-first-link
    rules live in `declared_goals()` — this is that list, case-folded.
    """
    wanted = goal.casefold()
    return any(declared.casefold() == wanted for declared in declared_goals(text))


class Unreadable(Exception):
    """A topic folder or page could not be read while resolving a goal's declaring topic.

    ⚠️ **Never answered as `not-owner`.** `not-owner` licenses a caller to hand the subject to
    another keeper; answering it because a folder would not open is exactly the second writer
    over a possibly live manager that this module exists to withhold. A read that cannot be
    taken is never answered as `not-owner`, so the census and the ownership verdict agree.
    """


def declaring_topic(vault: str, goal: str, topics_dir: str = "") -> str:
    """The name of the topic whose `## Goals` lists `goal`, or `""` when none does.

    After the goal-manager tier is removed (docs/session-tiers.md), a goal's manager is the
    topic manager that declares it. This is the only place that resolves that edge, so the
    ownership verdict and the tier that drives the goal cannot disagree.

    ⚠️ **Sorted, so the answer is deterministic** — `os.listdir` order is filesystem-dependent,
    and a goal declared by two topics would otherwise resolve to a different one per machine.

    ⚠️ **Honours a `topics_dir` override** — the topics folder only. `directory` is the
    SUBJECT's folder (a caller resolving a goal passes the goals folder there), so the two are
    separate parameters: conflating them made a keeper resolve the goal page from the topics
    folder.

    ⚠️ **Raises `Unreadable` on an unreadable folder or page**, rather than answering "no topic
    declares it". A fail-open here would make `of_subject` resolve the goal against its own
    (possibly absent) page and answer `not-owner`, which licenses a second keeper.
    """
    roots = [topics_dir] if topics_dir else SUBJECT_DIRS["topic"]
    for root in roots:
        base = os.path.join(vault, root)
        try:
            entries = os.listdir(base)
        except (FileNotFoundError, NotADirectoryError):
            continue  # a genuinely absent topics folder declares nothing — a known absence
        except OSError as err:
            raise Unreadable(f"cannot list {base}: {err}") from err
        for entry in sorted(entries):
            if not entry.endswith(".md"):
                continue
            path = os.path.join(base, entry)
            try:
                with open(path, encoding="utf-8") as fh:
                    text = fh.read()
            except (OSError, UnicodeDecodeError) as err:
                raise Unreadable(f"cannot read {path}: {err}") from err
            if declares(text, goal):
                return entry[: -len(".md")]
    return ""


def _goal_fallback(vault: str, goal: str, own: Ownership, topics_dir: str) -> Ownership:
    """The goal's own answer, or the declaring topic's when the goal has no live manager.

    The walk is goal manager → declaring topic → fleet, and it stops at the first live tier.
    A goal manager that owns keeps the goal even when no topic manager is running at all —
    that is the partial tree the operator made first-class (2026-11-28), and it is why the
    goal page is read before the topic rather than after it.

    ⚠️ **`cannot-tell` falls through only when its cause proves no keeper is running** — see
    `HANDS_UP`. Every other `cannot-tell` is an unmeasurable or deliberately-not-running
    manager, and walking up would hand the subject to a second keeper over a manager that may
    be live, which is the double writer this module exists to withhold.
    """
    if own.is_owner:
        return own
    if own.is_cannot_tell and own.reason not in HANDS_UP:
        return own
    try:
        topic = declaring_topic(vault, goal, topics_dir)
    except Unreadable as err:
        return Ownership(CANNOT_TELL, "topic-unreadable", NONE, own.loop, "", str(err))
    if topic:
        return of_subject(vault, topic, "topic", directory=topics_dir)
    # No topic declares it: the goal page's own `not-owner` stands, and the fleet manager takes
    # the row as the last live tier above it.
    return own


KEEPER_GOAL = "goal"
KEEPER_TOPIC = "topic"
KEEPER_FLEET = "fleet"

#: `cannot-tell` reasons whose CAUSE proves no keeper is running, so the walk may continue to
#: the next rung instead of stopping. `loop-unarmed` — nothing has ever armed the loop — and
#: `loop-wrong-branch` — the record lives on another tier — are both definite facts, not failed
#: reads, so handing up cannot land a second writer on a live manager. (Operator ruling
#: 2026-11-29: an unarmed goal manager is a hole, not a keeper; the tier above takes its open
#: workers.)
#:
#: Everything else keeps the walk stopped. `loop-sleeping` is deliberately not running and will
#: re-arm at its instant, so handing its workers up risks a second writer when it wakes; the
#: failed reads (`loop-invalid`, `loop-unreadable`, `page-unreadable`, `topic-unreadable`,
#: `session-undecidable`, `loop-unread`, `page records no session`) are the case the
#: "never hand over on a failed read" rule exists for.
HANDS_UP = ("loop-unarmed", "loop-wrong-branch")


def _page_ownership(vault: str, subject: str, branch: str, directory: str) -> Ownership:
    """The subject's OWN page verdict — no fallback walk.

    `of_subject(branch="goal")` answers with the declaring topic when the goal's own manager
    does not own, so it cannot tell a caller WHICH rung answered. The keeper resolver needs
    that distinction, so it reads the page directly and walks the rungs itself.

    ⚠️ **A missing page is still an `Ownership`, never `None`.** `of_subject` answers a missing
    page with `verdict_of(NONE, loop)` — `not-owner` when the loop is readable — and a keeper
    walk must record that rung so the caller can NAME the dangling link it walked past. A
    `None` here would make a declared parent whose page is missing vanish from the report,
    which is the defect the worker keep-alive was fixed for when it dropped unopenable pages.
    """
    path, why = locate(vault, subject, branch, directory)
    if why or not path:
        loop, detail = loop_state(subject, branch, vault)
        verdict, reason = verdict_of(NONE, loop)
        return Ownership(verdict, reason, NONE, loop, "",
                         why or detail or f"no page for {subject} under {branch}")
    try:
        with open(path, encoding="utf-8") as fh:
            text = fh.read()
    except (OSError, UnicodeDecodeError):
        return Ownership(CANNOT_TELL, "page-unreadable", NONE, NONE, "", str(path))
    return of_page(frontmatter(text), subject, branch, vault)


def keeper_detail(vault: str, goals=(), task_topics=(), directory: str = "",
                  topics_dir: str = "") -> tuple:
    """`(tier, Ownership|None, fell_through)` — which tier keeps a row, and how it got there.

    The chain, in the order `docs/fleet-surface.md` § Which manager owns a subject states:
    a goal's own manager first, then the topic that declares it, then the task's own topic,
    then the fleet manager as the root. A tier that is missing is skipped, so a goal manager
    running with no topic manager at all keeps its own row.

    `own` is the rung that DECIDED the answer — the goal's own page, the declaring topic's
    page, or the task's topic's page — and `None` only when the fleet is the answer.
    `fell_through` is `[(goal, Ownership)]` for every goal whose own manager read `not-owner`
    or a `cannot-tell` that hands up (`HANDS_UP`), in declaration order, so a caller can name
    the dangling link, the stood-down manager or the never-armed one in its report without
    walking the chain a second time.

    ⚠️ **`cannot-tell` STOPS the walk at its rung — except for `HANDS_UP`.** An unmeasurable or
    deliberately-not-running manager is not an absent one, and answering the next tier would put
    a second keeper on a row that may already have one. Only a cause that proves no keeper is
    running (`loop-unarmed`, `loop-wrong-branch`) continues the walk.
    """
    fell = []
    for goal in goals:
        own = _page_ownership(vault, goal, "goal", directory)
        if own.is_owner or (own.is_cannot_tell and own.reason not in HANDS_UP):
            return KEEPER_GOAL, own, fell
        fell.append((goal, own))
    for goal in goals:
        try:
            topic = declaring_topic(vault, goal, topics_dir)
        except Unreadable as err:
            own = Ownership(CANNOT_TELL, "topic-unreadable", NONE, NONE, "", str(err))
            return KEEPER_TOPIC, own, fell
        if not topic:
            continue
        own = _page_ownership(vault, topic, "topic", topics_dir)
        if own.is_owner or own.is_cannot_tell:
            return KEEPER_TOPIC, own, fell
    for topic in task_topics:
        own = _page_ownership(vault, topic, "topic", topics_dir)
        if own.is_owner or own.is_cannot_tell:
            return KEEPER_TOPIC, own, fell
    return KEEPER_FLEET, None, fell


def keeper_for(vault: str, goals=(), task_topics=(), directory: str = "",
               topics_dir: str = "") -> str:
    """Which tier keeps this row — `goal`, `topic` or `fleet`. See `keeper_detail()`.

    ⚠️ **The tier alone cannot say whether its rung was measurable.** A `cannot-tell` rung
    answers its own tier here, which is the safe reading for every tier ABOVE it (they do not
    act) and the wrong one for a caller that would act AS that tier. Such a caller reads
    `keeper_detail()` and checks the rung's `is_cannot_tell`, as the `--keeper` verb does.
    """
    return keeper_detail(vault, goals, task_topics, directory, topics_dir)[0]


def keeper_above(vault: str, goal: str, topics_dir: str = "") -> tuple:
    """`(tier, Ownership|None)` for the manager ABOVE a goal — its topic, else the fleet.

    The goal's OWN manager is deliberately excluded: this answers *"who does a finished goal
    manager report to"*, and a report to itself is no report at all. So the walk starts one
    rung up — the topic that declares the goal when that manager is live, otherwise the fleet.

    ⚠️ A `cannot-tell` topic is returned as the answer rather than skipped: an undecidable read
    must not silently become "report to the fleet" when a live topic manager may exist.
    """
    try:
        topic = declaring_topic(vault, goal, topics_dir)
    except Unreadable as err:
        return KEEPER_TOPIC, Ownership(CANNOT_TELL, "topic-unreadable", NONE, NONE, "", str(err))
    if topic:
        own = _page_ownership(vault, topic, "topic", topics_dir)
        if own.is_owner or own.is_cannot_tell:
            return KEEPER_TOPIC, own
    return KEEPER_FLEET, None


def of_subject(vault: str, subject: str, branch: str = "goal", directory: str = "",
               topics_dir: str = "") -> Ownership:
    """Resolve a subject named by the caller, reading its page and its loop.

    ⚠️ **"Could not read it" is `cannot-tell`, never `not-owner`, at both hops.** `not-owner` is
    the answer that licenses a caller to hand the subject to another keeper, so answering it
    because a folder or a page would not open is precisely the second writer over a possibly
    live manager that this module exists to withhold. Only a page that was READ and records no
    session is `not-owner` (`no-session`), and only a folder that is genuinely absent is a known
    absence.
    """
    # ⚠️ **The goal page is resolved FIRST, and it IS an ownership source.** A goal manager
    # owns its goal's workers directly (operator, 2026-11-28, card 159d5d58) — that is what
    # lets a goal manager run with no topic manager above it at all, and it reverses the rule
    # the 2026-11-24 tier merge introduced, under which a goal page's session was a retired
    # stamp that never owned anything. Only a goal whose own manager answers `not-owner` walks
    # up to the declaring topic; see `_goal_fallback`.
    path, why = locate(vault, subject, branch, directory)
    if why:
        loop, detail = loop_state(subject, branch, vault)
        return Ownership(CANNOT_TELL, "page-unreadable", NONE, loop, "", why)
    if not path:
        loop, detail = loop_state(subject, branch, vault)
        verdict, reason = verdict_of(NONE, loop)
        own = Ownership(verdict, reason, NONE, loop, "",
                        detail or f"no page for {subject} under {branch}")
        if branch == "goal":
            return _goal_fallback(vault, subject, own, topics_dir)
        return own
    # ⚠️ **A page that exists but cannot be READ is a failed probe, not a crash and not an
    # absence.** `locate()` only proves a directory entry matched; the read that follows can
    # still fail on permissions, a symlink to nowhere, or a page that is not UTF-8. Letting
    # that raise would turn a caller's whole tick into a traceback, and answering `not-owner`
    # would license a second writer on a subject whose manager is merely unmeasurable.
    try:
        with open(path, encoding="utf-8") as fh:
            text = fh.read()
    except (OSError, UnicodeDecodeError) as err:
        loop, detail = loop_state(subject, branch, vault)
        return Ownership(CANNOT_TELL, "page-unreadable", NONE, loop, "",
                         f"{path} is unreadable ({err})")
    own = of_page(frontmatter(text), subject, branch, vault)
    if branch == "goal":
        return _goal_fallback(vault, subject, own, topics_dir)
    return own


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--session", help="a manager session id; its subject comes from its registration")
    ap.add_argument("--subject", help="a goal or topic name")
    ap.add_argument("--branch", choices=BRANCHES, default="goal")
    ap.add_argument("--vault", help="the vault ROOT path, to read the subject's page")
    ap.add_argument("--dir", help="override the subject directory")
    ap.add_argument("--topics-dir", help="override the topics directory (goal→declaring-topic resolution)")
    ap.add_argument("--keeper", action="store_true",
                    help="print the tier that KEEPS the row (goal|topic|fleet), not an Ownership")
    ap.add_argument("--goal", action="append", default=[],
                    help="a goal the row declares; repeatable, tried in order (--keeper)")
    ap.add_argument("--task-topic", action="append", default=[],
                    help="a topic the row sits under with no goal; repeatable (--keeper)")
    a = ap.parse_args(argv)

    # ⚠️ **`--keeper` is its own mode, before every Ownership branch.** It answers a different
    # question — WHICH TIER keeps the row — and its one caller is a round deciding whether it
    # may act. Folding it into the verdict flags would make `--subject` mean two things.
    if a.keeper:
        if not a.vault:
            print("owner.py --keeper needs --vault", file=sys.stderr)
            return 2
        tier, own, _ = keeper_detail(
            a.vault, a.goal, a.task_topic, a.dir or "", a.topics_dir or "")
        # ⚠️ **Line 1 is what a round acts on, so an unmeasurable rung never prints its tier.**
        # `goal` for an undecidable goal manager would render it as a live one, and `topic` for
        # an undecidable topic manager would license the topic round to take the workers over.
        print(CANNOT_TELL if own is not None and own.is_cannot_tell else tier)
        if own is not None:
            print("\t".join((tier, own.verdict, own.reason, own.session_id or NONE, own.loop)))
        return 0

    # ⚠️ **Dispatch on PRESENCE, never on truthiness.** `--session ""` is what a spawned child
    # gets when `CLAUDE_CODE_SESSION_ID` is unset, and truthiness sent it to `of_subject()` —
    # whose `owner` verdict for a live foreign manager with an armed loop is exactly the answer
    # the caller-anchored path exists to refuse. An empty required flag is a malformed call, not
    # a request for a different resolution.
    caller_call = a.session is not None and a.subject is not None and a.vault is not None
    if caller_call:
        if not (a.session.strip() and a.subject.strip() and a.vault.strip()):
            print("owner.py: --session, --subject and --vault must all be non-empty",
                  file=sys.stderr)
            return 2
        o = of_caller(a.session, a.vault, a.subject, a.branch, a.dir or "")
    elif a.subject and a.vault:
        o = of_subject(a.vault, a.subject, a.branch, a.dir or "", a.topics_dir or "")
    elif a.session:
        o = of_session(a.session, a.subject or "", a.branch)
    else:
        # ⚠️ **`--subject` without `--vault` is a REFUSAL, never a verdict.** The page is
        # where the subject's manager is recorded, so a run that cannot read it has not
        # established that nobody owns the subject — and answering `not-owner` from the loop
        # state alone is exactly the licence to start a second writer that this module exists
        # to withhold. Exit 2 is the cannot-tell direction, matching the flag-less call.
        print("owner.py needs --session, or --subject with --vault", file=sys.stderr)
        return 2
    print("\t".join((o.verdict, o.reason, o.session, o.loop, o.detail)))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
