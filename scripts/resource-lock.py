#!/usr/bin/env python3
"""The topic-page resource lock — declare a shared resource on a topic page, and let goal
managers take it exclusively before starting or nudging a worker.

`docs/resource-locks.md` is the prose home of the declaration format and the check behaviour.
This module is the one implementation of both: the parser that reads a topic page's
`# Resource Locks` section, and the `show` / `check` / `acquire` / `release` verbs that decide
whether a goal may start or nudge a worker that uses the resource.

## Why this exists

Under the strict manager tree a topic manager does not drive the workers of a goal whose goal
manager is an owner, so a resource shared across goals (the single GPU on `sun`) has no arbiter
and the goals can start jobs at once. A topic page declares the resource and its order; the goal
manager asks this module before it starts or nudges a worker, and a goal that is not next renders
`WAITING` naming the holder.

## The format (one topic page section)

```markdown
# Resource Locks

## gpu

- **Resource:** sun GPU, 16 GB
- **Exclusive:** yes
- **Order:**
  1. [[Elin Carries a VYRMA-Style Music Video]]
  2. [[Create AI-Generated Videos with Consistent Character]]
  3. [[Poppy Presents Her First Educational Video]]
```

`## <name>` opens a resource block. `Exclusive: yes` makes it a mutex (the default for a declared
resource); `Exclusive: no` documents an order without taking a lock. The `Order:` list is the
priority. A goal is identified by its wikilink basename.

## The holder store

`~/.claude/state/resource-locks/<vault-slug>/<topic-slug>/<resource-slug>.json`, overridable with
`RESOURCE_LOCK_DIR`. It records `holder_goal`, `holder_session` and `acquired_at`.

## Verdicts

  go            the caller may start/nudge — the lock is free, stale, or already its own
  wait          another goal holds a live lock; the holder is named
  not-declared  the topic page does not declare this resource
  cannot-tell   the topic page could not be read (never read as `go`)

⚠️ **A holder whose session is not `LIVE` is stale and reclaimable.** The read is
`owner.session_verdict`, the same instrument the ownership resolver uses, so the lock and the
manager tree cannot disagree about whether a session is alive. A liveness read that fails is
**not** a stale lock — it is `cannot-tell` for the holder and the lock is treated as held, never
stolen on a read that did not answer.
"""

import argparse
import importlib.util
import json
import os
import re
import sys
from datetime import datetime, timezone

CANNOT_TELL = "cannot-tell"
GO = "go"
WAIT = "wait"
NOT_DECLARED = "not-declared"


def _slug(value: str) -> str:
    return re.sub(r"[^a-z0-9]+", "-", (value or "").lower()).strip("-")


def state_dir() -> str:
    override = os.environ.get("RESOURCE_LOCK_DIR")
    if override:
        return os.path.expanduser(override)
    return os.path.expanduser("~/.claude/state/resource-locks")


def lock_path(vault: str, topic: str, resource: str) -> str:
    return os.path.join(state_dir(), _slug(os.path.basename(os.path.realpath(vault))),
                        _slug(topic), _slug(resource) + ".json")


_OWNER = None


def _owner():
    """`scripts/owner.py` loaded lazily — its `session_verdict` is the one liveness instrument.

    Loaded lazily and by path so this module works both as a script (`sys.path[0]` is `scripts/`)
    and when a test imports it through `importlib`.
    """
    global _OWNER
    if _OWNER is None:
        path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "owner.py")
        spec = importlib.util.spec_from_file_location("owner_for_resource_lock", path)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        _OWNER = mod
    return _OWNER


def default_liveness(session_id: str) -> bool:
    """True when `LIVE`, False when `ABSENT`, and RAISES when the probe cannot decide.

    ⚠️ **`UNKNOWN` / `AMBIGUOUS` / `MALFORMED` raise, never `False`.** A probe that cannot
    answer is not a dead holder: mapping it to "not live" would treat a live holder as stale
    and steal the lock exactly when the instrument is down — the collision this module exists
    to prevent. `_held_verdict` turns the raise into `cannot-tell`.
    """
    if not session_id:
        return False
    try:
        verdict = _owner().session_verdict(session_id)
    except Exception as err:
        raise RuntimeError(f"liveness probe failed: {err}") from err
    if verdict == "LIVE":
        return True
    if verdict == "ABSENT":
        return False
    raise RuntimeError(f"liveness undecidable: {verdict}")


def topic_page_path(vault: str, topic: str) -> str:
    """The topic page by exact basename under the vault's topics folders, or `""`."""
    for root in ("23 Topics", "22 Topics", "Topics", "topics"):
        base = os.path.join(vault, root)
        try:
            entries = os.listdir(base)
        except OSError:
            continue
        for entry in entries:
            if entry.lower() == (topic.lower() + ".md"):
                return os.path.join(base, entry)
    return ""


def parse_locks(text: str) -> dict:
    """Read the `# Resource Locks` section into `{resource_slug: {...}}`.

    Returns `{}` when the section is absent. A page that has the section but no `## ` block
    returns `{}` too — the section alone declares nothing.
    """
    locks = {}
    in_section = False
    current = None
    in_order = False
    for raw in text.splitlines():
        line = raw.rstrip("\r")
        heading = re.match(r"^(#{1,6})\s+(.*)$", line)
        if heading:
            level = len(heading.group(1))
            title = heading.group(2).strip()
            if level == 1:
                in_section = title.lower() == "resource locks"
                current = None
                in_order = False
                continue
            if in_section and level == 2:
                current = {"resource": title, "exclusive": True, "order": []}
                locks[_slug(title)] = current
                in_order = False
                continue
            if in_section and level > 2:
                in_order = False
                continue
        if not in_section or current is None:
            continue
        m = re.match(r"^\s*[-*]\s+\*\*Resource:\*\*\s*(.*)$", line, re.I)
        if m:
            current["resource"] = m.group(1).strip() or current["resource"]
            in_order = False
            continue
        m = re.match(r"^\s*[-*]\s+\*\*Exclusive:\*\*\s*(\w+)", line, re.I)
        if m:
            current["exclusive"] = m.group(1).lower() in ("yes", "true", "1")
            in_order = False
            continue
        if re.match(r"^\s*[-*]\s+\*\*Order:\*\*", line, re.I):
            in_order = True
            continue
        if in_order:
            item = re.match(r"^\s*(?:\d+\.|[-*])\s+(.*)$", line)
            if item:
                link = re.search(r"\[\[([^\]|]+)", item.group(1))
                if link:
                    current["order"].append(link.group(1).strip())
                continue
            if line.strip() == "":
                continue
            in_order = False
    return locks


def read_locks(vault: str, topic: str) -> tuple:
    """`(locks, reason)` — the parsed section, or `None` with why it could not be read."""
    path = topic_page_path(vault, topic)
    if not path:
        return None, f"no topic page for {topic!r} under {vault}"
    try:
        with open(path, encoding="utf-8") as fh:
            return parse_locks(fh.read()), ""
    except OSError as err:
        return None, f"{path} is unreadable ({err})"


def read_holder(vault: str, topic: str, resource: str) -> dict:
    path = lock_path(vault, topic, resource)
    try:
        with open(path, encoding="utf-8") as fh:
            return json.load(fh)
    except (OSError, ValueError):
        return {}


def write_holder(vault: str, topic: str, resource: str, holder: dict) -> None:
    path = lock_path(vault, topic, resource)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    tmp = f"{path}.{os.getpid()}.tmp"
    with open(tmp, "w", encoding="utf-8") as fh:
        json.dump(holder, fh, indent=2, sort_keys=True)
    os.replace(tmp, path)


def clear_holder(vault: str, topic: str, resource: str) -> None:
    try:
        os.unlink(lock_path(vault, topic, resource))
    except FileNotFoundError:
        pass


def _held_verdict(holder: dict, liveness) -> str:
    """`wait` for a live holder, `go` for a stale one, `cannot-tell` when liveness is unreadable."""
    try:
        live = liveness(holder.get("holder_session", ""))
    except Exception:
        return CANNOT_TELL
    return WAIT if live else GO


def check(vault: str, topic: str, resource: str, goal: str, liveness=default_liveness) -> tuple:
    """`(verdict, holder)` for `goal` taking `resource` on `topic`."""
    locks, reason = read_locks(vault, topic)
    if locks is None:
        return CANNOT_TELL, {"reason": reason}
    if resource not in locks:
        return NOT_DECLARED, {"resource": resource}
    lock = locks[resource]
    if not lock.get("exclusive", True):
        return GO, {}
    holder = read_holder(vault, topic, resource)
    if not holder:
        return GO, {}
    if holder.get("holder_goal") == goal:
        return GO, holder
    verdict = _held_verdict(holder, liveness)
    if verdict == CANNOT_TELL:
        return CANNOT_TELL, holder
    return verdict, holder


def acquire(vault: str, topic: str, resource: str, goal: str, session: str,
            liveness=default_liveness) -> tuple:
    """Take the lock for `goal`. `("acquired"|"held"|"not-declared"|"cannot-tell", holder)`.

    ⚠️ **The claim is atomic.** `check()` decides, then `O_CREAT|O_EXCL` claims the file, so
    two managers that both read a free lock cannot both win: the loser gets `FileExistsError`,
    re-reads, and sees the winner's holder. A stale holder is removed and retried once.
    """
    verdict, holder = check(vault, topic, resource, goal, liveness)
    if verdict in (NOT_DECLARED, CANNOT_TELL):
        return verdict, holder
    if verdict == WAIT:
        return "held", holder
    locks, _ = read_locks(vault, topic)
    if locks and resource in locks and not locks[resource].get("exclusive", True):
        return "acquired", {}  # a non-exclusive resource documents an order, it takes no lock
    path = lock_path(vault, topic, resource)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    new = {"holder_goal": goal, "holder_session": session,
           "resource": resource, "topic": topic,
           "acquired_at": datetime.now(timezone.utc).isoformat(timespec="seconds")}
    payload = json.dumps(new, indent=2, sort_keys=True)
    for _ in range(2):
        try:
            fd = os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o644)
        except FileExistsError:
            holder = read_holder(vault, topic, resource)
            if holder and holder.get("holder_goal") == goal:
                # same goal re-acquiring: refresh the session so a restarted goal manager is
                # the holder. Without this the old (dead) session id stays and a rival steals it.
                if holder.get("holder_session") != session:
                    holder = dict(holder, holder_session=session,
                                  acquired_at=datetime.now(timezone.utc).isoformat(timespec="seconds"))
                    write_holder(vault, topic, resource, holder)
                return "acquired", holder
            if not holder:
                continue  # vanished between open and read — retry the claim
            v = _held_verdict(holder, liveness)
            if v == WAIT:
                return "held", holder
            if v == CANNOT_TELL:
                return CANNOT_TELL, holder
            current = read_holder(vault, topic, resource)
            if current != holder:
                continue  # changed under us — re-evaluate the claim next loop
            try:
                os.unlink(path)
            except FileNotFoundError:
                pass
            continue
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            fh.write(payload)
        return "acquired", new
    return "held", read_holder(vault, topic, resource)


def release(vault: str, topic: str, resource: str, goal: str) -> tuple:
    """Release the lock if `goal` holds it. `("released"|"not-holder", holder)`."""
    holder = read_holder(vault, topic, resource)
    if not holder or holder.get("holder_goal") != goal:
        return "not-holder", holder
    # verify identity before unlink so a concurrent re-acquire is not removed
    current = read_holder(vault, topic, resource)
    if current != holder:
        return "not-holder", current
    clear_holder(vault, topic, resource)
    return "released", holder


def show(vault: str, topic: str) -> tuple:
    """`(lines, exit_code)` rendering every declared resource and its current holder."""
    locks, reason = read_locks(vault, topic)
    if locks is None:
        return [f"cannot-tell: {reason}"], 2
    if not locks:
        return [f"no resource locks declared on {topic!r}"], 0
    lines = []
    for slug in sorted(locks):
        lock = locks[slug]
        holder = read_holder(vault, topic, slug)
        lines.append(f"resource: {lock['resource']}")
        lines.append(f"exclusive: {'yes' if lock.get('exclusive', True) else 'no'}")
        if lock.get("order"):
            lines.append("order: " + " -> ".join(lock["order"]))
        else:
            lines.append("order: (none)")
        if holder and holder.get("holder_goal"):
            lines.append(f"holder: {holder['holder_goal']}/{holder.get('holder_session', '')}")
        else:
            lines.append("holder: none")
    return lines, 0


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--vault", required=True, help="the vault ROOT path")
    ap.add_argument("--topic", required=True, help="the topic page name")
    ap.add_argument("--resource", help="the resource slug from the topic page")
    ap.add_argument("--goal", help="the goal claiming the resource")
    ap.add_argument("--session", help="the claiming goal manager's session id")
    ap.add_argument("--show", action="store_true", help="render the declared resources and holders")
    ap.add_argument("--check", action="store_true", help="may --goal take --resource now?")
    ap.add_argument("--acquire", action="store_true", help="take --resource for --goal")
    ap.add_argument("--release", action="store_true", help="release --resource held by --goal")
    a = ap.parse_args(argv)

    if a.show or not (a.check or a.acquire or a.release):
        lines, code = show(a.vault, a.topic)
        print("\n".join(lines))
        return code

    if not a.resource or not a.goal:
        print("resource-lock.py needs --resource and --goal for check/acquire/release",
              file=sys.stderr)
        return 2

    if a.check:
        verdict, holder = check(a.vault, a.topic, a.resource, a.goal)
        if verdict == WAIT and holder.get("holder_goal"):
            print(f"{verdict}\t{holder['holder_goal']}\t{holder.get('holder_session', '')}")
        elif verdict == CANNOT_TELL:
            print(f"{verdict}\t{holder.get('reason', '')}")
            return 2
        else:
            print(verdict)
        return 0

    if a.acquire:
        if not a.session:
            print("resource-lock.py --acquire needs --session", file=sys.stderr)
            return 2
        verdict, holder = acquire(a.vault, a.topic, a.resource, a.goal, a.session)
        if verdict == "held" and holder.get("holder_goal"):
            print(f"held\t{holder['holder_goal']}\t{holder.get('holder_session', '')}")
        elif verdict == CANNOT_TELL:
            print(f"{verdict}\t{holder.get('reason', '')}")
            return 2
        else:
            print(verdict)
        return 0

    verdict, holder = release(a.vault, a.topic, a.resource, a.goal)
    if verdict == "not-holder" and holder.get("holder_goal"):
        print(f"not-holder\t{holder['holder_goal']}")
    else:
        print(verdict)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
