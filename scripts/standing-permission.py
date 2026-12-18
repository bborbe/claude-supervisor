#!/usr/bin/env python3
"""Ask the operator once for a permission a session will keep hitting, and keep it.

A session that hits the same gate repeatedly costs one operator answer per hit.
This is the asking half of the standing-grant pair: `request` posts ONE card for
a permission key, and after `ANSWERED: yes, standing` writes the grant to
`$XDG_STATE_HOME/claude-supervisor/standing-permissions/<key>.json`. `check` is the consuming
half — the rule that would refuse, or the caller that would park, reads it and
proceeds without a second card.

    request --key <key> --tool <tool> --input <value> [--action <label>] [--wait N]
    check   --key <key> --tool <tool> --input <value>
    revoke  --key <key>
    show    [--key <key>]

**The guard is the existing classifier, never a second one.** The target action
is classified through `claude-wrapper permission-tier`, whose verdict is the same
`{tier, form}` the manager and operator tiers are built on. Two things follow:

  - A request whose action classifies `operator` is REFUSED and nothing is
    written. A standing grant never covers the operator-only class — a secret
    read, an irreversible delete, a production-touching deploy or a live trade —
    and `check` re-runs the classifier on the LIVE call, so a hand-written store
    file cannot release one either.
  - Anything the classifier cannot fully take apart is `operator` too, and is
    refused the same way. Failing closed here is the whole point: an over-eager
    grant is worse than a park.

**The store is outside the vault, deliberately.** A grant in task frontmatter
would be auto-committed and pushed by the vault's sync with no review; a grant
under the service state root is a session-surviving local fact and carries no
redaction risk. It is also NOT a `~/.claude/settings*.json` write, which the
`permission-grant` form makes operator-only by itself.

**A `no`, an unanswered card, a decline, a hidden card or an unattributable
answer all leave today's gate exactly as it was** — nothing is written, and the
caller falls through to its existing path. Only `ANSWERED:` with the standing
option releases anything.

Exit codes: 0 granted, 1 not granted, 2 refused (bad argument or an
operator-only request), 3 pending (the card is still unanswered — never a
release).
"""

from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
#: The classifier is the installed binary, not a script file. `CLAUDE_WRAPPER_BIN` is what the
#: Makefile sets for the suite; production resolves `claude-wrapper` from PATH.
TIER_COMMAND = os.environ.get("CLAUDE_WRAPPER_BIN", "claude-wrapper")
#: The asking half. Overridable so a test can stand in a stub; production resolves
#: the installed attention-ask binary ($ATTENTION_ASK_BIN, PATH, then ~/.local/bin).
ASK_SCRIPT = Path(
    os.environ.get(
        "STANDING_PERMISSION_ASK",
        os.environ.get("ATTENTION_ASK_BIN", "").strip()
        or shutil.which("attention-ask")
        or os.path.expanduser("~/.local/bin/attention-ask"),
    )
)

STATE_DIR = Path(
    os.environ.get(
        "STANDING_PERMISSION_DIR",
        os.path.expanduser(os.path.join(
            os.environ.get("XDG_STATE_HOME") or "~/.local/state",
            "claude-supervisor",
            "standing-permissions",
        )),
    )
)

#: Where the store lived before the move off `~/.claude/state`. Read as a
#: fallback so a grant written before the move keeps releasing its call; nothing
#: is written here any more.
LEGACY_STATE_DIR = Path.home() / ".claude" / "state" / "standing-permissions"


def store_dirs() -> list[Path]:
    """The directories a grant is read from: the current store, then the legacy one.

    An explicit `STANDING_PERMISSION_DIR` is the caller's own choice and gets no
    fallback — a test or a relocated store must never read the operator's real
    grants.
    """
    if os.environ.get("STANDING_PERMISSION_DIR"):
        return [STATE_DIR]
    return [STATE_DIR, LEGACY_STATE_DIR]

#: The option the operator picks to grant. Compared verbatim against the polled
#: answer, so a reworded option is a change to both halves or to neither.
STANDING_OPTION = "yes, standing"
DECLINE_OPTION = "no"

#: A key is a filename and a dedup key at once, so it is constrained here rather
#: than trusted: one path segment, lowercase, no traversal.
KEY_RE = re.compile(r"^[a-z0-9][a-z0-9._-]{0,127}$")

#: A store item id is 32 lowercase hex characters (attention-ask's own rule).
ITEM_ID_RE = re.compile(r"ITEM_ID:\s*([0-9a-f]{32})")

EXIT_GRANTED = 0
EXIT_NOT_GRANTED = 1
EXIT_REFUSED = 2
#: A posted card that is still unanswered. Distinct from 0 on purpose: a caller
#: that gates on `if request; then run; fi` must NOT release the gate on a
#: timeout, and PENDING is exactly the timeout case.
EXIT_PENDING = 3


def fail(message: str, code: int = EXIT_REFUSED) -> int:
    print(message)
    return code


def classify(tool: str, value: str) -> dict:
    """The target call's `{tier, form, reason}`, or `operator` on any failure.

    Any failure — a missing binary, a timeout, unparseable output — reads as
    `operator`, the class a standing grant never covers. A classifier that
    could not run must not grant anything.
    """
    try:
        out = subprocess.run(
            [TIER_COMMAND, "permission-tier", "--tool", tool, "--input", value],
            capture_output=True,
            text=True,
            timeout=20,
        )
    except (OSError, subprocess.TimeoutExpired) as err:
        return {"tier": "operator", "form": "unverifiable", "reason": f"classifier did not run: {err}"}
    if out.returncode != 0:
        return {"tier": "operator", "form": "unverifiable", "reason": f"classifier exited {out.returncode}"}
    try:
        verdict = json.loads(out.stdout)
    except ValueError:
        return {"tier": "operator", "form": "unverifiable", "reason": "classifier output was not JSON"}
    if not isinstance(verdict, dict) or "tier" not in verdict:
        return {"tier": "operator", "form": "unverifiable", "reason": "classifier returned no tier"}
    return verdict


def grant_path(key: str) -> Path:
    return STATE_DIR / f"{key}.json"


def _load_grant_from(directory: Path, key: str) -> dict | None:
    """One directory's grant for `key`, or None when it is absent or unusable."""
    path = directory / f"{key}.json"
    try:
        raw = path.read_text(encoding="utf-8")
    except OSError:
        return None
    try:
        grant = json.loads(raw)
    except ValueError:
        return None
    if not isinstance(grant, dict):
        return None
    if grant.get("key") != key:
        return None
    if not grant.get("card_id"):
        return None
    return grant


def load_grant(key: str) -> dict | None:
    """The stored grant for `key`, or None when it is absent or unusable.

    Unreadable JSON, a non-object, a `key` that disagrees with the filename, or
    a missing `card_id` all read as NO GRANT. A store file is a local fact that
    anything can write, so the reader trusts nothing about its shape.

    The current store is checked first, then the legacy `~/.claude/state` one, so
    a grant written before the move still releases its call.
    """
    for directory in store_dirs():
        grant = _load_grant_from(directory, key)
        if grant is not None:
            return grant
    return None


def write_grant(key: str, grant: dict) -> None:
    """Write the grant atomically and owner-only.

    A half-written store file would be a grant whose shape the reader refuses,
    so the write goes to a sibling temp file and is renamed into place.
    """
    STATE_DIR.mkdir(parents=True, exist_ok=True)
    # Owner-only: the directory lists card ids, which are the provenance keys.
    os.chmod(STATE_DIR, 0o700)
    path = grant_path(key)
    # A unique temp name, not `<key>.tmp`: two keys differing only after a dot
    # (`a` and `a.b`) would otherwise share one temp path, and a concurrent
    # writer would publish the other's grant.
    fd, tmp_name = tempfile.mkstemp(prefix=f".{key}.", suffix=".tmp", dir=STATE_DIR)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            handle.write(json.dumps(grant, indent=2) + "\n")
        os.chmod(tmp_name, 0o600)
        os.replace(tmp_name, path)
    except BaseException:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise


def poll_once(item_id: str) -> tuple[str, str]:
    """`(terminal, line)` from one `attention-ask poll`.

    The terminal is the first word of the line, so the caller keys on the same
    vocabulary every other consumer of this store uses.
    """
    try:
        out = subprocess.run(
            [str(ASK_SCRIPT), "poll", item_id],
            capture_output=True,
            text=True,
            timeout=20,
        )
    except (OSError, subprocess.TimeoutExpired) as err:
        return "FAILED", f"FAILED: poll did not run: {err}"
    lines = (out.stdout or out.stderr or "").strip().splitlines()
    text = lines[0] if lines else "FAILED: poll returned nothing"
    return text.split(":", 1)[0].strip(), text


def cmd_request(args: argparse.Namespace) -> int:
    key = args.key
    if not KEY_RE.match(key):
        return fail(
            f"REFUSED: {key!r} is not a valid permission key — one lowercase "
            "path segment, [a-z0-9._-]."
        )

    verdict = classify(args.tool, args.input)
    if verdict.get("tier") == "operator":
        form = verdict.get("form") or "operator-only"
        return fail(
            f"REFUSED: operator-only form: {form} — a standing grant never "
            f"covers {form}, and nothing was written. "
            f"({verdict.get('reason', '')})"
        )

    # Ask-once ACROSS sessions: a live grant for this exact call means no new
    # card. Without this, a fresh session re-posts and the operator answers the
    # same permission again — the N-per-action cost this exists to remove.
    existing = load_grant(key)
    if (
        existing is not None
        and existing.get("tool") == args.tool
        and existing.get("input") == args.input
        and verify_provenance(existing) is None
    ):
        print(f"GRANTED: {key} card={existing.get('card_id')} (existing)")
        return EXIT_GRANTED

    action = args.action or f"{args.tool}: {args.input}"
    if args.resume:
        # Polling an existing card instead of posting a new one: the operator
        # may have answered after this process exited, and re-posting would
        # raise a second card for a key whose row already moved.
        item_id = args.resume
        print(f"RESUMED: {key} card={item_id}")
    else:
        payload = (
            f"Standing permission for `{key}`: {action}. "
            f"Answer `{STANDING_OPTION}` to let this session act on it without "
            f"re-asking; `{DECLINE_OPTION}` keeps today's gate."
        )
        post = subprocess.run(
            [
                str(ASK_SCRIPT),
                "post",
                "--dedup-key",
                f"standing-{key}",
                *(["--producer-id", args.producer_id] if args.producer_id else []),
                *(["--expires-at", args.expires_at] if args.expires_at else []),
                "--payload",
                payload,
                "--option",
                STANDING_OPTION,
                "--option",
                DECLINE_OPTION,
                "--recommend",
                STANDING_OPTION,
            ],
            capture_output=True,
            text=True,
        )
        if post.returncode != 0:
            return fail(
                (post.stdout or post.stderr or "REFUSED: post failed").strip(),
                post.returncode,
            )
        match = ITEM_ID_RE.search(post.stdout or "")
        if not match:
            return fail(f"FAILED: post printed no item id — {(post.stdout or '').strip()}")
        item_id = match.group(1)
        print(f"POSTED: {key} card={item_id}")

    deadline = time.monotonic() + max(args.wait, 0)
    while True:
        terminal, line = poll_once(item_id)
        if terminal == "ANSWERED":
            answer = answer_value(line)
            if answer == STANDING_OPTION:
                write_grant(
                    key,
                    {
                        "key": key,
                        "tool": args.tool,
                        "input": args.input,
                        "action": action,
                        "form": verdict.get("form"),
                        "card_id": item_id,
                        "granted_at": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
                        "granted_by": "operator",
                    },
                )
                print(f"GRANTED: {key} card={item_id}")
                return EXIT_GRANTED
            print(f"DECLINED: {line}")
            return EXIT_NOT_GRANTED
        if terminal == "OPEN":
            if time.monotonic() >= deadline:
                print(f"PENDING: {item_id}")
                return EXIT_PENDING
            time.sleep(2)
            continue
        # DECLINED / HIDDEN / NOT_OPERATOR_ANSWERED / FAILED — the gate is not
        # released, and saying so is not the same as saying the request failed.
        print(f"NOT-GRANTED: {line}")
        return EXIT_NOT_GRANTED


def answer_value(line: str) -> str:
    """The option text out of an `ANSWERED:` line.

    `attention-ask` renders a stored answer as `<kind>: <value>` — an option
    answer reads `ANSWERED: option: yes, standing` — so the value is after the
    kind prefix, not after the terminal. Comparing the whole remainder against
    the option never matches, which is a silent functional no-op: the card is
    answered and no grant is ever written.
    """
    rest = line.split(":", 1)[1].strip() if ":" in line else ""
    for kind in ("option", "text", "skip"):
        prefix = f"{kind}: "
        if rest.startswith(prefix):
            return rest[len(prefix):].strip()
        if rest == kind:
            return ""
    return rest


def verify_provenance(grant: dict) -> str | None:
    """Why the stored card does not prove an operator answer, or None when it does.

    A store file is a local fact anything can write, so the file alone is not
    evidence that the operator ever answered. The card is: only `ANSWERED:` with
    the standing option releases a gate, and `attention-ask poll` is the
    authority on that. An unreachable store is a refusal, never a pass.
    """
    card_id = grant.get("card_id")
    if not card_id:
        return "no card id"
    terminal, line = poll_once(card_id)
    if terminal != "ANSWERED":
        return f"card {card_id} reads {terminal}"
    answer = answer_value(line)
    if answer != STANDING_OPTION:
        return f"card {card_id} answered {answer!r}, not {STANDING_OPTION!r}"
    return None


# --- The Bash scope rule ---------------------------------------------------
#
# `check` must accept the SAME live commands the wrapper releases, or the two
# halves disagree and the CLI refuses a call the daemon would allow. The
# functions below are a faithful port of `bashScopeMatches` and its helpers in
# `pkg/standing_grant.go`; keep them in lockstep with the Go source.

_READ_ONLY_FILTERS = frozenset({"grep", "head", "tail", "sed"})
_SED_PRINT_SCRIPT = re.compile(r"[0-9,$;]*p")


def _balanced_quotes(s: str) -> bool:
    quote = ""
    i = 0
    n = len(s)
    while i < n:
        c = s[i]
        if quote:
            if quote == '"' and c == "\\" and i + 1 < n:
                i += 2
                continue
            if c == quote:
                quote = ""
            i += 1
            continue
        if c == "\\":
            i += 2
            continue
        if c in ("'", '"'):
            quote = c
        i += 1
    return quote == ""


def _split_unquoted(s: str, sep: str) -> list[str]:
    segments: list[str] = []
    current: list[str] = []
    quote = ""
    i = 0
    n = len(s)
    while i < n:
        c = s[i]
        if quote:
            current.append(c)
            if quote == '"' and c == "\\" and i + 1 < n:
                i += 1
                current.append(s[i])
                i += 1
                continue
            if c == quote:
                quote = ""
            i += 1
            continue
        if c in ("'", '"'):
            quote = c
            current.append(c)
        elif c == "\\":
            current.append(c)
            if i + 1 < n:
                i += 1
                current.append(s[i])
        elif c == sep:
            segments.append("".join(current))
            current = []
        else:
            current.append(c)
        i += 1
    segments.append("".join(current))
    return segments


def _shell_fields(s: str) -> list[str]:
    fields = []
    for field in _split_unquoted(s.strip(), " "):
        trimmed = field.strip()
        if trimmed:
            fields.append(trimmed)
    return fields


def _shell_boundary(c: str) -> bool:
    return c in (" ", "\t", ";", "&", "|", ">", "<", ")")


def _digits_only(s: str) -> bool:
    return bool(s) and all("0" <= c <= "9" for c in s)


def _pattern_token(tok: str) -> bool:
    if not tok:
        return False
    quote = ""
    inner: list[str] = []
    i = 0
    n = len(tok)
    while i < n:
        c = tok[i]
        if quote:
            if quote == '"' and c == "\\" and i + 1 < n:
                i += 1
                inner.append(tok[i])
                i += 1
                continue
            if quote == '"' and c == "$":
                return False
            if c == quote:
                quote = ""
                i += 1
                continue
            inner.append(c)
            i += 1
            continue
        if c == "\\":
            if i + 1 < n:
                i += 1
                inner.append(tok[i])
            i += 1
            continue
        if c in ("'", '"'):
            quote = c
            i += 1
            continue
        if c in "*?[]{}~$`":
            return False
        inner.append(c)
        i += 1
    if quote:
        return False
    return not "".join(inner).startswith("-")


def _filter_args_allowed(name: str, args: list[str]) -> bool:
    if name in ("head", "tail"):
        return len(args) == 0 or (len(args) == 2 and args[0] == "-n" and _digits_only(args[1]))
    if name == "grep":
        if len(args) == 2 and args[0] == "-E":
            return _pattern_token(args[1])
        return len(args) == 1 and _pattern_token(args[0])
    if name == "sed":
        if len(args) != 2 or args[0] != "-n":
            return False
        return _SED_PRINT_SCRIPT.fullmatch(args[1].strip("'\"")) is not None
    return False


def _read_only_filter(segment: str) -> bool:
    if any(c in segment for c in "`;<>&") or "$(" in segment or "$'" in segment:
        return False
    if len(_split_unquoted(segment, "|")) != 1:
        return False
    fields = _shell_fields(segment)
    if not fields:
        return False
    if "/" in fields[0] or fields[0] not in _READ_ONLY_FILTERS:
        return False
    return _filter_args_allowed(fields[0], fields[1:])


def _scope_head_safe(head: str) -> bool:
    if "&&" in head or "||" in head:
        return False
    if "$'" in head or '$"' in head:
        return False
    if len(_split_unquoted(head, "|")) != 1:
        return False
    i = 0
    n = len(head)
    while i < n:
        c = head[i]
        if c in (";", "&", "<"):
            return False
        if c == ">":
            if head.startswith(">&1", i) or head.startswith(">&2", i) or head.startswith(">&-", i):
                i += 2
                if i + 1 < n and not _shell_boundary(head[i + 1]):
                    return False
            elif head.startswith(">/dev/null", i):
                i += len(">/dev/null") - 1
                if i + 1 < n and not _shell_boundary(head[i + 1]):
                    return False
            else:
                return False
        i += 1
    return True


def _scope_tail_allowed(rest: str) -> bool:
    if "`" in rest or "$(" in rest:
        return False
    parts = _split_unquoted(rest, "|")
    if not _scope_head_safe(parts[0]):
        return False
    for segment in parts[1:]:
        if not _read_only_filter(segment):
            return False
    return True


def bash_scope_matches(stored: str, live: str) -> bool:
    """True when `live` is inside the command scope `stored` approved.

    Port of `bashScopeMatches` in `pkg/standing_grant.go`: an exact match, or the
    stored text as a word-boundary prefix whose remainder is the command's own
    arguments plus a pipe into read-only filters.
    """
    stored = stored.strip()
    live = live.strip()
    if not stored or not live:
        return False
    # Validate the stored text BEFORE the exact-match shortcut: a grant whose own
    # text ends in a separator, spans lines or ends inside a quote is not a safe
    # scope, however exactly the live command copies it.
    if stored.endswith(("&&", "||", "|", ";", "&")):
        return False
    if not _balanced_quotes(stored) or stored.endswith("\\"):
        return False
    if any(c in stored for c in "\n\r") or "$'" in stored:
        return False
    if stored.endswith((">", "<", "$(", "`", "$")):
        return False
    if stored == live:
        return True
    if not live.startswith(stored):
        return False
    rest = live[len(stored):]
    if rest == "":
        return True
    # A newline ends the command, so `stored + "\n" + anything` is a second
    # command wearing the grant.
    if any(c in rest for c in "\n\r"):
        return False
    if not _shell_boundary(rest[0]):
        return False
    return _scope_tail_allowed(rest)


def grant_input_matches(stored: str, tool: str, live: str) -> bool:
    """Mirror `standingGrantInputMatches`: Bash by scope, every other tool exact.

    The non-Bash JSON-canonicalisation path is deliberately left as exact
    equality: it is out of scope for this change and the bug this fixes is the
    Bash scope only.
    """
    if tool == "Bash":
        return bash_scope_matches(stored, live)
    return stored == live


def cmd_check(args: argparse.Namespace) -> int:
    key = args.key
    if not KEY_RE.match(key):
        return fail(f"REFUSED: {key!r} is not a valid permission key.")
    grant = load_grant(key)
    if grant is None:
        print(f"NOT-GRANTED: no usable store entry for {key}")
        return EXIT_NOT_GRANTED
    # Provenance before anything else: a store file is writable by anyone, so
    # the card is re-read. A hand-written entry cannot pass this.
    reason = verify_provenance(grant)
    if reason:
        print(f"NOT-GRANTED: {reason} — a store file alone is not an operator answer")
        return EXIT_NOT_GRANTED
    # The operator-only guard runs on the LIVE call, after the provenance read:
    # it is the safety control, and a store file must never be able to skip it.
    # `--tool`/`--input` are required by argparse, so there is no shape that
    # reaches a release without a classification.
    verdict = classify(args.tool, args.input)
    if verdict.get("tier") == "operator":
        form = verdict.get("form") or "operator-only"
        print(f"REFUSED: operator-only form: {form} — the stored grant does not cover it")
        return EXIT_NOT_GRANTED
    # Call scoping: a grant is for ONE tool+input pair, not for the key's name
    # alone. Bash is compared by SCOPE — the same rule the wrapper's
    # `bashScopeMatches` applies — so the two halves agree; every other tool is
    # compared by exact input. A mismatched call is ignored, and the entry is
    # left in place — it may still be the right grant for the call it was made for.
    stored_input = grant.get("input") or ""
    if grant.get("tool") != args.tool or not grant_input_matches(
        stored_input, args.tool, args.input
    ):
        print(
            f"NOT-GRANTED: the stored grant is for {grant.get('tool')!r} / "
            f"{grant.get('input')!r}, not this call"
        )
        return EXIT_NOT_GRANTED
    print(f"GRANTED: {key} card={grant.get('card_id')} granted={grant.get('granted_at')}")
    return EXIT_GRANTED


def cmd_revoke(args: argparse.Namespace) -> int:
    # The key is a path segment: `../../settings` would resolve outside the
    # store and delete an unrelated file. Validated here for the same reason
    # `request` and `check` validate it.
    if not KEY_RE.match(args.key):
        return fail(f"REFUSED: {args.key!r} is not a valid permission key.")
    removed = False
    for directory in store_dirs():
        try:
            (directory / f"{args.key}.json").unlink()
            removed = True
        except FileNotFoundError:
            continue
    if not removed:
        print(f"NOT-GRANTED: no store entry for {args.key}")
        return EXIT_NOT_GRANTED
    print(f"REVOKED: {args.key}")
    return EXIT_GRANTED


def cmd_show(args: argparse.Namespace) -> int:
    if args.key and not KEY_RE.match(args.key):
        return fail(f"REFUSED: {args.key!r} is not a valid permission key.")
    if args.key:
        keys = [args.key]
    else:
        keys = sorted({p.stem for directory in store_dirs() if directory.is_dir()
                       for p in directory.glob("*.json")})
    found = False
    for key in keys:
        grant = load_grant(key)
        if grant is None:
            continue
        found = True
        print(json.dumps(grant, sort_keys=True))
    if not found:
        print("NONE")
    return EXIT_GRANTED


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Ask once for a standing permission, then read the grant back.",
    )
    sub = parser.add_subparsers(dest="command", required=True)

    request = sub.add_parser("request", help="post one standing-permission card and store a yes")
    request.add_argument("--key", required=True, help="one permission key, e.g. execute-goal")
    request.add_argument("--tool", required=True, help="the tool the action runs through, e.g. Skill or Bash")
    request.add_argument("--input", required=True, help="the action's input (Bash text, or JSON for other tools)")
    request.add_argument("--action", default="", help="human label for the card; defaults to the tool and input")
    request.add_argument(
        "--producer-id",
        default="",
        help="the asking session id; defaults to attention-ask's own default",
    )
    request.add_argument(
        "--expires-at",
        default="",
        help="card expiry (RFC3339); defaults to attention-ask's 24h — pass a longer one for a standing grant",
    )
    request.add_argument("--wait", type=int, default=0, help="seconds to poll before printing PENDING (default 0)")
    request.add_argument(
        "--resume",
        default="",
        help="poll an existing card id instead of posting a new one",
    )
    request.set_defaults(func=cmd_request)

    check = sub.add_parser("check", help="exit 0 when a usable grant exists for the key")
    check.add_argument("--key", required=True)
    check.add_argument("--tool", required=True, help="the live call's tool — required, so no release skips classification")
    check.add_argument("--input", required=True, help="the live call's input")
    check.set_defaults(func=cmd_check)

    revoke = sub.add_parser("revoke", help="delete the stored grant")
    revoke.add_argument("--key", required=True)
    revoke.set_defaults(func=cmd_revoke)

    show = sub.add_parser("show", help="print stored grants")
    show.add_argument("--key", default="")
    show.set_defaults(func=cmd_show)

    args = parser.parse_args(argv)
    return args.func(args)


if __name__ == "__main__":
    sys.exit(main())
