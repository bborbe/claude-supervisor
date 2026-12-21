#!/usr/bin/env python3
"""Python client for the Go `claude-wrapper manager-predispatch --api` verb.

The module API other scripts load (`blocked_by_verdict`, `resolve_tracked`,
`session_id_set`, `payload_path`, `content_key`, plus the frontmatter helpers and
the liveness readers) lives in Go now. This module keeps the Python call shape the
callers already use and forwards each call to one long-lived `--api` child, so a
per-row loop pays IPC rather than a process start.
"""
import atexit
import json
import os
import subprocess

CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)

TASKS_DIRNAME = "25 Tasks"

_child = None
_child_bin = None


def _paths():
    home = os.path.expanduser("~")
    heartbeat_dir = os.environ.get("SUPERVISOR_HEARTBEAT_DIR") or os.path.join(
        os.environ.get("XDG_STATE_HOME")
        or os.path.join(home, ".local", "state"),
        "claude-supervisor",
        "live",
    )
    return {
        "state_dir": os.path.expanduser(
            os.environ.get("MANAGER_PREDISPATCH_STATE_DIR")
            or os.path.join(os.environ.get("XDG_STATE_HOME") or "~/.local/state",
                            "claude-supervisor", "manager-predispatch")
        ),
        "registry_dir": os.path.expanduser("~/.claude/sessions"),
        "feed_dir": os.path.expanduser(
            os.environ.get("ATTENTION_STATE_DIR") or "~/.claude/state/attention"
        ),
        "heartbeat_dir": heartbeat_dir,
        "open_items_dir": os.path.expanduser(
            os.environ.get("SUPERVISOR_OPEN_ITEMS_DIR")
            or os.path.join(os.environ.get("XDG_STATE_HOME") or "~/.local/state",
                            "claude-supervisor", "open-items")
        ),
        "holds_path": os.path.expanduser(
            os.environ.get("SUPERVISOR_SESSION_HOLDS")
            or os.path.join(os.environ.get("XDG_STATE_HOME") or "~/.local/state",
                            "claude-supervisor", "session-holds.json")
        ),
        "role_map_path": os.environ.get("SUPERVISOR_ROLE_MAP")
        or os.path.expanduser("~/.cache/wezterm-role-map.json"),
        "loop_base_dir": os.path.expanduser(
            os.environ.get("SWEEP_GATE_BASE")
            or "~/Library/Application Support/attention-controller/sweep-gate-loop"
        ),
    }


def _close_child():
    global _child, _child_bin
    if _child is not None:
        try:
            _child.stdin.close()
        except Exception:
            pass
        try:
            _child.wait(timeout=1)
        except Exception:
            try:
                _child.kill()
            except Exception:
                pass
    _child = None
    _child_bin = None


atexit.register(_close_child)


def _ensure_child():
    global _child, _child_bin
    binary = os.environ.get("CLAUDE_WRAPPER_BIN") or CLAUDE_WRAPPER
    if _child is not None and _child.poll() is None and _child_bin == binary:
        return _child
    _close_child()
    _child = subprocess.Popen(
        [binary, "manager-predispatch", "--api"],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        bufsize=1,
    )
    _child_bin = binary
    return _child


def _call(op, **fields):
    child = _ensure_child()
    request = {"op": op}
    request.update(fields)
    request.update(_paths())
    try:
        child.stdin.write(json.dumps(request) + "\n")
        child.stdin.flush()
        line = child.stdout.readline()
    except (OSError, ValueError) as exc:
        _close_child()
        raise RuntimeError("manager-predispatch api: %s" % exc)
    if not line:
        detail = ""
        try:
            detail = (child.stderr.read() or "").strip()
        except Exception:
            pass
        _close_child()
        raise RuntimeError("manager-predispatch api: no response%s" % (
            ": " + detail if detail else ""))
    return json.loads(line)


def split_frontmatter(text):
    result = _call("split_frontmatter", text=text)
    return result.get("fm") if result.get("ok") else None


def fm_scalar(fm, key):
    return _call("fm_scalar", fm=fm or "", key=key).get("value", "")


def fm_list_body(fm, key):
    return _call("fm_list_body", fm=fm or "", key=key).get("body")


def session_id_set(fm):
    return _call("session_id_set", fm=fm or "").get("ids", [])


def frontmatter_terms(fms):
    """Batch form of `session_id_set` + the three scalars the readings gate hashes.

    One request answers every page's session-id set and its `status`,
    `claude_session_id` and `created_date` scalars. The gate used to send
    split_frontmatter(text) + session_id_set + three fm_scalar calls per page —
    50,659 requests and 249 MB of page text for one 16,786-file pass.
    """
    return _call("frontmatter_terms", fms=list(fms)).get("items", [])


def task_index(tasks_dir):
    return _call("task_index", tasks_dir=tasks_dir).get("index", {})


def blocked_by_verdict(fm, tasks_dir, index=None):
    fields = {"fm": fm or "", "tasks_dir": tasks_dir}
    if index is not None:
        fields["index"] = index
    result = _call("blocked_by_verdict", **fields)
    return {
        "entries": result.get("entries", []),
        "unmet": result.get("unmet", []),
        "blocked": bool(result.get("blocked", False)),
    }


def resolve_tracked(vault, members):
    result = _call("resolve_tracked", vault=vault, members=list(members))
    if result.get("error"):
        raise OSError(result["error"])
    return result.get("tasks", [])


def resolve_subject(vault, subject):
    result = _call("resolve_subject", vault=vault, subject=subject)
    if result.get("error"):
        raise ValueError(result["error"])
    return result.get("branch"), result.get("members", [])


def vault_root_error(vault):
    return _call("vault_root_error", vault=vault).get("error")


def payload_path(subject):
    return _call("payload_path", subject=subject)["path"]


def tracked_path(subject):
    return _call("tracked_path", subject=subject)["path"]


def content_key(row_path):
    result = _call("content_key", path=row_path)
    if result.get("error"):
        raise OSError(result["error"])
    return result["key"]


def content_key_constants():
    result = _call("content_key_constants")
    return tuple(result.get("excluded", [])), result.get("hex")


def read_registry():
    return _call("read_registry").get("registry", {})


def read_feed():
    return _call("read_feed").get("feed", {})


def enrich_liveness(rows, registry, feed):
    result = _call(
        "enrich_liveness",
        rows=[
            {
                "session": row.get("session") or "",
                "sessions": list(row.get("sessions") or []),
                "name": row.get("name") or "",
            }
            for row in rows
        ],
        registry=registry,
        feed=feed,
    )
    for row, liveness in zip(rows, result.get("livenesses", [])):
        row["liveness"] = liveness
