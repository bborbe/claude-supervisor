#!/usr/bin/env python3
"""Decide whether an idle tab session's pane may be woken by typing into it.

`/supervisor:fleet-triage` wakes a live tab session that is idle at the prompt through
`send_agent_message` (`server/tab.mjs` `sendToPane`). That call waits for an EMPTY `❯`
composer, which refuses a selection modal's `❯ 1.` row — but a pane that is mid-turn also
shows an empty composer (`scripts/send-delivery-drill.py`), so the call alone would type
into a working session. This guard runs BEFORE the call and refuses every pane the wake
must not touch. It is code, not model judgement, so it can be pinned by fixtures.

Verdicts (one line on stdout):

  wake                     idle at an empty composer, nothing on screen forbids typing
  wake:suggestion          idle; the composer holds only Claude Code's dim next-prompt suggestion
  skip:spinner             the session is mid-turn
  skip:operator-ask        the last `👤 You:` closer on screen asks the operator for something
  skip:unclassified        the pane read back empty — never guess a target
  skip:modal-select        a selection modal (`Enter to select` begins a line)
  skip:modal-cancel        a permission / question modal (`Esc to cancel` begins a line)
  skip:option-list         a numbered option list (`❯ 1.` begins a line)
  skip:composer-not-empty  the input box holds typed (non-dim) text — possibly the operator's own
  skip:no-composer         no `❯` prompt on screen, so idleness is unproven
  skip:machine-wait        the last turn declared a machine wait (`🟡 WAITING` / `⏰ Ends:`)
  skip:sleeping            the subject is date-gated asleep (`manager-liveness --state`)
  skip:blocked             the subject's every open row is date-deferred, or it was stood down / self-closing
  skip:state-unreadable    a subject resolved but its state could not be read — fail closed
  error:<reason>           the pane could not be read

Exit status: 0 for `wake` / `wake:suggestion`, 1 for any `skip:*`, 2 for `error:*`.

Modal markers are matched ANCHORED TO THE LINE START (after leading whitespace and box
drawing), never anywhere in the line — the rule `agents/gate-relay-send.md` measured: a
bare containment test matches the marker quoted inside prose (a task page, a diff) and
refuses a pane that holds no modal. The spinner marker is matched by containment, because
a false `skip` costs one missed wake and a false `wake` types into a working session.

Usage:
    pane-wake-guard.py --pane-id 940          # reads the visible screen via wezterm
    pane-wake-guard.py --text-file pane.txt   # a captured screen (fixtures, replays)
"""
import argparse
import os
import re
import subprocess
import sys

PROMPT_GLYPH = "❯"  # ❯
LEAD = " \t │┃║|"  # whitespace, NBSP and box-drawing verticals

SPINNER_CONTAINS = ("esc to interrupt",)
# A Claude Code spinner line: a glyph, a gerund ending in an ellipsis, then `(<n>s`.
SPINNER_LINE = re.compile(r"^\S\s+\w[\w ]*…\s*\(\d+[smh]")
MODAL_SELECT = "Enter to select"
MODAL_CANCEL = "Esc to cancel"
OPTION_ROW = re.compile("^" + PROMPT_GLYPH + r"\s*1\.")
MACHINE_WAIT = ("\U0001f7e1 WAITING", "⏰ Ends:")
SLEEPING = "SLEEPING"
# A subject RESOLVED but its state could not be read. Distinct from `None`, which means
# no subject resolved at all — see `verdict`'s docstring for why only this one fails closed.
STATE_UNREADABLE = "UNREADABLE"
OPERATOR_ASK = "\U0001f464 You:"  # 👤 You:

# The escape stripper and the faint parser are ported verbatim from the former
# plugin-version-census script (also in Go `pkg/pane_text.go`): `_visible_is_dim`
# parses SGR positionally, so the `2` inside a truecolor `38;2;r;g;b` is not read as
# faint — a membership test would call the operator's colourised typed text a
# "suggestion" and type into it. Claude Code draws its next-prompt SUGGESTION dim
# (SGR 2); plain `get-text` cannot tell it from typed input — measured 2026-11-08:
# 27 of 39 live panes read as a non-empty composer, and every sampled one was
# `\x1b[0;2m<suggestion>`.
# SGR / charset escapes, so the glyph can be matched on the visible text of a line read with
# `get-text --escapes` — the placeholder hint is only distinguishable from typed text by its
# styling, and that styling is not in the plain read.
# Every escape shape a real `get-text --escapes` read carries, not just the SGR ones: CSI with
# private/intermediate bytes (`\x1b[?25h`, cursor visibility — ink emits it around the
# composer), OSC/DCS, charset selection (`\x1b(B`) and the remaining two-char escapes. A
# narrower pattern leaves those bytes in the visible text, where they read as non-faint
# characters and turn a genuinely empty composer into `not ready`.
_SGR = re.compile(
    r"\x1b\[[0-?]*[ -/]*[@-~]"                    # CSI, private + intermediate bytes included
    r"|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)"         # OSC … BEL / ST
    r"|\x1b[()][A-Za-z0-9]"                       # charset selection
    r"|\x1b[@-Z\\-_]"                             # other two-char escapes
)
_SGR_ATTRS = re.compile(r"\x1b\[([0-?]*)[ -/]*m")


def _plain(line):
    """The line's visible text, with escape sequences removed."""
    return _SGR.sub("", line)


def _sgr_attrs(escape):
    """The parameter list of an SGR (`…m`) escape, as ints. `[]` for anything else.

    ⚠️ **An omitted parameter is `0`, not a dropped one.** `\\x1b[m` is the reset form and
    `\\x1b[1;;2m` carries an empty middle parameter; filtering empties out leaves `[]` — no
    state change at all — so a bare reset would **fail to clear faint** and a composer that
    was dimmed and then reset would keep reading as empty. That is the same hazard as the
    positional-parse defect, reached by a different route.
    """
    match = _SGR_ATTRS.fullmatch(escape)
    if not match:
        return []
    body = match.group(1)
    if body == "":
        return [0]
    return [int(p) if p.isdigit() else 0 for p in body.split(";")]


def _visible_is_dim(segment):
    """True when every visible character in `segment` is drawn faint (SGR 2), and some is.

    ⚠️ **Parsed positionally, never by membership.** A bare `2` is a *parameter* in
    `38;2;r;g;b` (truecolor) and in `38;5;2` (256-colour index 2) as well as the faint
    attribute, so a `2 in params` test reads **every truecolor escape as faint** — and a
    composer holding the operator's colourised text would then read as empty, which is the
    one thing this gate exists to refuse. `38`/`48` introduce a colour whose sub-parameters
    are skipped; `2` sets faint and `22` cancels it.

    ⚠️ **Scoped to the visible text, not the whole segment.** `❯ \\x1b[0;2mghost\\x1b[0mdraft ok`
    carries a dim span *and* real typed text; an any-dim-span test calls that empty. Dim must
    hold for every visible character, so a reset followed by typed text fails it.
    """
    dim = False
    saw_visible = False
    pos = 0
    for match in _SGR.finditer(segment):
        for ch in segment[pos:match.start()]:
            if not ch.isspace():
                saw_visible = True
                if not dim:
                    return False
        params = _sgr_attrs(match.group(0))
        index = 0
        while index < len(params):
            param = params[index]
            if param in (38, 48):          # colour: skip its sub-parameters
                index += 1
                if index < len(params) and params[index] == 5:
                    index += 2             # 38;5;n
                elif index < len(params) and params[index] == 2:
                    index += 4             # 38;2;r;g;b
                continue
            if param == 0:              # reset: clears faint along with every other attribute
                dim = False
            elif param == 2:
                dim = True
            elif param == 22:
                dim = False
            index += 1
        pos = match.end()
    for ch in segment[pos:]:
        if not ch.isspace():
            saw_visible = True
            if not dim:
                return False
    return saw_visible


def strip_ansi(text):
    return _plain(text)


def is_dim_only(segment):
    """True when every visible character of `segment` is drawn faint, and some is."""
    return _visible_is_dim(segment)


def _lines(text):
    return [ln.rstrip() for ln in strip_ansi(text).splitlines()]


def _lead_stripped(line):
    return line.lstrip(LEAD)


def verdict(text, allow_machine_wait=False, subject_state=None, blocked_reason=None):
    """Return the verdict string for one captured screen. Pure — no I/O.

    `allow_machine_wait` carves out the one caller a declared machine wait is
    waiting for: a sweep-gate wake. A goal manager's resting state IS a machine wait
    (the loop cadence is the machine), so refusing it would make the gate unable to
    wake the sessions it exists to wake. An operator ask still blocks — that check
    runs after this one, so a pane that is both stays refused.

    `subject_state` is `manager-liveness --state`'s first field, read by the
    caller and passed in (this function stays pure). A `SLEEPING` subject is idle by
    definition — the sleep exists to produce exactly that state — so it is refused
    before the screen is even considered. A sleeping pane shows an empty composer and
    no `👤 You:` ask, which is why the screen checks cannot tell it from a lapse.

    ⚠️ **The record now carries a WORK SIGNAL beside the round cadence, and `IDLE` is the
    state it produces.** `--state`'s detail carries `work=<seconds>s` (the age of the
    manager's own transcript, resolved from the session id `--arm` records), so `OK` means a
    round OR work inside the limit. `IDLE` means armed and gate-watched but no round and no
    work — the manager has produced nothing, but it is NOT asleep and it is NOT stopped, so
    a wake is exactly what it is waiting for. `IDLE` therefore falls through to the screen
    verdict, like `OK`: only `SLEEPING` and an unreadable state suppress the wake.

    `blocked_reason` is the subject's own answer to "why is nothing moving", read from its
    ROWS by the caller (`pane-wake.py` `read_blocked_reason`) — `future-date:<instant>`,
    `stood-down`, `operator-card:<id>`, or `None` when there is runnable work. A subject
    whose every open row is date-deferred is idle BY DESIGN: its screen is an empty
    composer and `--state` reads `OK`/`IDLE`, so no screen check can tell it from a lapse.
    Only a reason that names its own reopen — an instant, or an explicit stand-down —
    suppresses the wake; an operator card must still wake the manager that is waiting on
    it, which is why that reason falls through rather than refusing.

    `STATE_UNREADABLE` means a subject RESOLVED but its state could not be read — a
    non-zero exit, an unparsable line, a timeout. That is refused too, and it is the
    one place this guard fails closed: a missed wake costs a manager nothing (its gate
    re-arms it) while a spurious wake types into a pane whose session then closes it
    for good. Measured 2026-11-13: three `DEFAULT_MESSAGE` wakes landed inside a
    `SLEEPING` window because the failed read fell through to the screen verdict.

    `None` means NO subject resolved — a hand-opened tab, or a session dispatched
    before the record existed. That is not a state either way, so the screen verdict
    decides, exactly as before this parameter existed.
    """
    if subject_state == SLEEPING:
        return "skip:sleeping"
    if subject_state == STATE_UNREADABLE:
        return "skip:state-unreadable"
    if blocked_reason == STATE_UNREADABLE:
        # Same direction as the state read above, and for the same reason: an unreadable
        # reason could be hiding a date-deferred subject, and a spurious wake types into a
        # pane whose session then closes it for good.
        return "skip:state-unreadable"
    if blocked_reason and blocked_reason.startswith(("future-date:", "stood-down", "self-close")):
        return "skip:blocked"
    if text is None:
        return "error:unreadable"
    if not text.strip():
        return "skip:unclassified"
    lines = _lines(text)

    for ln in lines:
        low = ln.lower()
        if any(m in low for m in SPINNER_CONTAINS) or SPINNER_LINE.match(_lead_stripped(ln)):
            return "skip:spinner"

    for ln in lines:
        s = _lead_stripped(ln)
        if s.startswith(MODAL_SELECT):
            return "skip:modal-select"
        if s.startswith(MODAL_CANCEL):
            return "skip:modal-cancel"
        if OPTION_ROW.match(s):
            return "skip:option-list"

    raw_lines = [ln.rstrip() for ln in text.splitlines()]
    prompts = [ln for ln in raw_lines if _lead_stripped(strip_ansi(ln)).startswith(PROMPT_GLYPH)]
    if not prompts:
        return "skip:no-composer"
    raw = prompts[-1]
    composer = _lead_stripped(strip_ansi(raw))[len(PROMPT_GLYPH):]
    if composer.strip(" \t "):
        after_glyph = raw[raw.index(PROMPT_GLYPH) + len(PROMPT_GLYPH):]
        if not is_dim_only(after_glyph):
            return "skip:composer-not-empty"
        suggestion = True
    else:
        suggestion = False

    if any(m in ln for ln in lines for m in MACHINE_WAIT) and not allow_machine_wait:
        return "skip:machine-wait"

    # The last closer on screen asks the operator for something: the pane is waiting on a
    # human, and a wake would either answer that question or bury it.
    asks = [ln for ln in lines if OPERATOR_ASK in ln]
    if asks:
        verb = asks[-1].split(OPERATOR_ASK, 1)[1].strip().lower()
        if not verb.startswith("nothing"):
            return "skip:operator-ask"

    # A dim suggestion is not text anyone typed. The reload lever measured that a send into
    # such a composer on a long-idle pane lands (`plugin-version-census` `pane_is_ready`,
    # 2026-10-07), so it is wakeable — reported apart so a run shows which box it typed over.
    return "wake:suggestion" if suggestion else "wake"


def read_pane(pane_id):
    """The visible screen — `get-text`'s default scope, never a fixed tail."""
    try:
        res = subprocess.run(
            ["wezterm", "cli", "get-text", "--escapes", "--pane-id", str(pane_id)],
            capture_output=True, text=True, timeout=10,
        )
    except (OSError, subprocess.TimeoutExpired):
        return None
    return res.stdout if res.returncode == 0 else None


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    src = ap.add_mutually_exclusive_group(required=True)
    src.add_argument("--pane-id")
    src.add_argument("--text-file")
    ap.add_argument("--allow-machine-wait", action="store_true",
                    help="a sweep-gate wake may pass a declared machine wait "
                         "(an operator ask still blocks)")
    ap.add_argument("--subject-state", default=None,
                    help="`manager-liveness --state`'s first field for the subject; "
                         "`SLEEPING` refuses the wake")
    ap.add_argument("--blocked-reason", default=None,
                    help="the subject's own blocked reason (`future-date:<instant>`, "
                         "`stood-down`, `operator-card:<id>`); a reason carrying a reopen "
                         "instant refuses the wake")
    args = ap.parse_args(argv)

    if args.pane_id is not None:
        text = read_pane(args.pane_id)
    else:
        try:
            with open(args.text_file, encoding="utf-8") as fh:
                text = fh.read()
        except OSError:
            text = None

    v = verdict(text, allow_machine_wait=args.allow_machine_wait,
                subject_state=args.subject_state,
                blocked_reason=args.blocked_reason)
    print(v)
    if v.startswith("wake"):
        return 0
    return 1 if v.startswith("skip:") else 2


if __name__ == "__main__":
    sys.exit(main())
