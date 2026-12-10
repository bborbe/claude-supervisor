#!/usr/bin/env python3
"""Capture parity fixtures for the three `gate-owner-filter.py` readers (batch 9).

    python3 -I testdata/cmdhelpers/capture_batch9.py <repo-root> <out-dir>

These four functions are the only part of `scripts/gate-owner-filter.py` that
`round-readings.py` loads as a module, and they move into the `round-readings`
port with that file's deletion:

  * `log_items(state_dir)`            — fold every `*.events.jsonl` into items
  * `newest_item_for_pane(pane, ...)` — the newest record for one pane
  * `session_for_pane(pane, ...)`     — the session that raised that pane's gate
  * `headless_items_checked(keys, ...)` — store-backed records, error named

Each is a library call with no CLI, so the fixture records inputs and outputs
directly rather than an argv/stdout/exit triple.

⚠️ The oracle is the Python, captured BEFORE any deletion. The Go tests are
asserted against this file and never regenerate it — regenerating from the Go
would make the comparison self-referential.

The store cases run against a local HTTP server, so no case depends on a real
attention store; `endpoint` is recorded as `<ENDPOINT>` for the Go test to
substitute.
"""
import importlib.util
import json
import os
import sys
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer


def load(scripts, filename, name):
    spec = importlib.util.spec_from_file_location(name, os.path.join(scripts, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


#: Distinctive pane ids so a case can assert which row resolved.
PANE_A = "1908"
PANE_B = "2044"
PANE_NONE = "9999"
SID_A = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
SID_B = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"


class StoreHandler(BaseHTTPRequestHandler):
    """Serves one fixed attention-store body at one fixed status."""

    body = b"[]"
    status = 200

    def do_GET(self):  # noqa: N802 — the stdlib's spelling
        self.send_response(StoreHandler.status)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(StoreHandler.body)

    def log_message(self, *args):  # keep the capture output clean
        pass


def serve(body, status=200):
    StoreHandler.body = json.dumps(body).encode("utf-8")
    StoreHandler.status = status
    server = HTTPServer(("127.0.0.1", 0), StoreHandler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    return server, "http://127.0.0.1:%d" % server.server_port


def write_log(directory, name, records, extra=""):
    """One `*.events.jsonl`, each element a JSON line (None writes a blank line).

    Returns the EXACT text written, which is what the fixture records: a list of
    parsed records cannot reproduce the malformed-lines case, whose whole point
    is that the file holds lines no record list can express.
    """
    path = os.path.join(directory, name)
    lines = []
    for record in records:
        lines.append("" if record is None else json.dumps(record))
    text = "".join(line + "\n" for line in lines) + extra
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(text)
    return text


def open_line(item_id, pane, session_id, ts, detail="gate text"):
    return {
        "type": "open",
        "item_id": item_id,
        "pane": pane,
        "session_id": session_id,
        "ts": ts,
        "detail": detail,
    }


def main():
    root, out = sys.argv[1], sys.argv[2]
    scripts = os.path.join(root, "scripts")
    filt = load(scripts, "gate-owner-filter.py", "gate_owner_filter")
    round_readings = load(scripts, "round-readings.py", "round_readings")

    cases = []

    # -- log_items -------------------------------------------------------
    with tempfile.TemporaryDirectory() as empty:
        cases.append({"name": "log_items_empty_dir", "call": "log_items",
                      "files": {}, "expect": filt.log_items(empty)})

    with tempfile.TemporaryDirectory() as d:
        files = {
            "s1.events.jsonl": [
                open_line("i1", PANE_A, SID_A, 100),
                open_line("i2", PANE_B, SID_B, 200),
            ]
        }
        text = write_log(d, "s1.events.jsonl", files["s1.events.jsonl"])
        cases.append({"name": "log_items_two_open", "call": "log_items",
                      "files": {"s1.events.jsonl": text}, "expect": filt.log_items(d)})

    with tempfile.TemporaryDirectory() as d:
        files = {
            "s1.events.jsonl": [
                open_line("i1", PANE_A, SID_A, 100),
                {"type": "close", "item_id": "i1"},
            ]
        }
        text = write_log(d, "s1.events.jsonl", files["s1.events.jsonl"])
        cases.append({"name": "log_items_open_then_close", "call": "log_items",
                      "files": {"s1.events.jsonl": text}, "expect": filt.log_items(d)})

    # A closed item is still RETURNED — the pane hop is not an openness test.
    # This is the branch that fails if a port filters on `state == "open"`.
    with tempfile.TemporaryDirectory() as d:
        files = {
            "s1.events.jsonl": [
                open_line("i1", PANE_A, SID_A, 100),
                open_line("i2", PANE_B, SID_B, 200),
                {"type": "close", "item_id": "i1"},
            ]
        }
        text = write_log(d, "s1.events.jsonl", files["s1.events.jsonl"])
        cases.append({"name": "log_items_closed_item_still_returned", "call": "log_items",
                      "files": {"s1.events.jsonl": text}, "expect": filt.log_items(d)})

    # Non-object JSON, blank lines and a missing item_id are all skipped rather
    # than taking the hop down for every gate.
    with tempfile.TemporaryDirectory() as d:
        files = {
            "s1.events.jsonl": [
                None,
                {"type": "open"},
                open_line("i1", PANE_A, SID_A, 100),
            ]
        }
        text = write_log(d, "s1.events.jsonl", files["s1.events.jsonl"],
                         extra="null\n42\n[]\n")
        cases.append({"name": "log_items_skips_malformed_lines", "call": "log_items",
                      "files": {"s1.events.jsonl": text}, "expect": filt.log_items(d)})

    # -- newest_item_for_pane / session_for_pane --------------------------
    items = [
        {"item_id": "i1", "pane": PANE_A, "session_id": SID_A, "ts": 100},
        {"item_id": "i2", "pane": PANE_A, "session_id": SID_B, "ts": 200},
        {"item_id": "i3", "pane": PANE_B, "session_id": SID_A, "ts": 150},
    ]
    for name, pane in (("pane_two_items", PANE_A), ("pane_absent", PANE_NONE),
                       ("pane_other", PANE_B)):
        cases.append({"name": "newest_" + name, "call": "newest_item_for_pane",
                      "pane": pane, "items": items,
                      "expect": filt.newest_item_for_pane(pane, items)})
        cases.append({"name": "session_" + name, "call": "session_for_pane",
                      "pane": pane, "items": items,
                      "expect": filt.session_for_pane(pane, items)})

    # A record with no ts sorts as 0 — the newest rule must not crash on it.
    untimed = [
        {"item_id": "i1", "pane": PANE_A, "session_id": SID_A},
        {"item_id": "i2", "pane": PANE_A, "session_id": SID_B, "ts": 5},
    ]
    cases.append({"name": "newest_missing_ts_sorts_first", "call": "newest_item_for_pane",
                  "pane": PANE_A, "items": untimed,
                  "expect": filt.newest_item_for_pane(PANE_A, untimed)})

    # An empty session_id resolves to None, not "" — absent stays absent.
    blank = [{"item_id": "i1", "pane": PANE_A, "session_id": "", "ts": 1}]
    cases.append({"name": "session_blank_is_none", "call": "session_for_pane",
                  "pane": PANE_A, "items": blank,
                  "expect": filt.session_for_pane(PANE_A, blank)})

    # -- headless_items_checked ------------------------------------------
    cases.append({"name": "headless_no_keys", "call": "headless_items_checked",
                  "keys": [], "store": None,
                  "expect": [list(filt.headless_items_checked([])[0]),
                             filt.headless_items_checked([])[1]]})

    store_items = [
        {"item_id": "abc", "producer_id": SID_A, "payload": "answer me"},
        {"item_id": "zzz", "producer_id": SID_B, "payload": "not wanted"},
        "not-an-object",
    ]

    def stamped(records):
        """The records with `ts` masked.

        `headless_items_checked` stamps each record with the wall clock, which is
        not reproducible; the Go side must set its own `ts` too, and what the
        fixture can pin is every OTHER field plus the record count.
        """
        return [dict(record, ts="<NOW>") if isinstance(record, dict) else record
                for record in records]

    for name, keys, body, status in (
        ("headless_match", ["hst:abc"], store_items, 200),
        ("headless_no_match", ["hst:nope"], store_items, 200),
        ("headless_non_list_body", ["hst:abc"], {"not": "a list"}, 200),
    ):
        server, endpoint = serve(body, status)
        try:
            records, error = filt.headless_items_checked(keys, endpoint=endpoint)
        finally:
            server.shutdown()
        cases.append({"name": name, "call": "headless_items_checked",
                      "keys": keys, "store": body,
                      "expect": [stamped(records), error]})

    # An unreachable store must NAME the failure rather than return an empty read.
    # The message carries the exception's own text, which is platform-specific, so
    # the fixture records only that an error WAS reported — the Go side asserts the
    # same boolean, and its own wording is covered by its own spec.
    dead = "http://127.0.0.1:1"
    records, error = filt.headless_items_checked(["hst:abc"], endpoint=dead)
    cases.append({"name": "headless_unreachable", "call": "headless_items_checked",
                  "keys": ["hst:abc"], "store": None, "endpoint": dead,
                  "expect": [list(records), bool(error)]})

    # -- feed_from_payload -----------------------------------------------
    # `panes` is a Python set, so its iteration order is undefined; the fixture
    # records it SORTED, which is what the Go side returns and what the test
    # compares. Everything else is order-stable already.
    def feed_case(name, payload):
        result = round_readings.feed_from_payload(payload)
        return {
            "name": name,
            "payload": payload,
            "expect": {
                "panes": sorted(result["panes"]),
                "owners": result["owners"],
                "orphan_owners": result["orphan_owners"],
                "state": result["state"],
                "error": result["error"],
            },
        }

    SID_F = "ffffffff-ffff-4fff-8fff-ffffffffffff"
    store_source = {"source": "store", "sources": {"store": "ok"}}
    fallback_source = {"source": "events", "sources": {"store": "unreachable"}}

    feed_cases = [
        feed_case("feed_empty", dict(store_source, items=[])),
        feed_case("feed_pane_row", dict(store_source, items=[
            {"kind": "permission", "state": "open", "pane": PANE_A, "session_id": SID_A},
        ])),
        feed_case("feed_headless_row", dict(store_source, items=[
            {"kind": "question", "state": "open", "item_id": "abc", "session_id": SID_F},
        ])),
        feed_case("feed_ignores_other_kind", dict(store_source, items=[
            {"kind": "info", "state": "open", "pane": PANE_A, "session_id": SID_A},
        ])),
        feed_case("feed_ignores_closed", dict(store_source, items=[
            {"kind": "permission", "state": "answered", "pane": PANE_A, "session_id": SID_A},
        ])),
        feed_case("feed_unattributable_sets_partial", dict(store_source, items=[
            {"kind": "permission", "state": "open"},
        ])),
        feed_case("feed_orphan_owner", dict(store_source, items=[
            {"kind": "permission", "state": "open", "session_id": SID_F},
        ])),
        feed_case("feed_fallback_sets_partial", dict(fallback_source, items=[
            {"kind": "permission", "state": "open", "pane": PANE_A, "session_id": SID_A},
        ])),
        feed_case("feed_skips_non_object", dict(store_source, items=["nope", 42])),
    ]

    # -- external_wait / _ends_slot --------------------------------------
    # The log is append-only, so the tie-break is the rule under test: a session
    # that waited on a machine once keeps that record forever, and a read that
    # took ANY `⏰ Ends:` record rather than the NEWEST would file the row
    # `external` permanently.
    SID_W = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"

    def stop(ts, detail, event="Stop"):
        return {"event": event, "ts": ts, "detail": detail}

    def wait_case(name, session_ids, logs):
        with tempfile.TemporaryDirectory() as d:
            for sid, records in logs.items():
                write_log(d, "%s.events.jsonl" % sid, records)
            return {"name": name, "session_ids": session_ids,
                    "logs": {sid: [r for r in recs] for sid, recs in logs.items()},
                    "expect": round_readings.external_wait(session_ids, d)}

    wait_cases = [
        wait_case("wait_no_ids", [], {}),
        wait_case("wait_log_absent", [SID_W], {}),
        wait_case("wait_declares_ends", [SID_W], {
            SID_W: [stop(100, "🟡 WAITING\n⏰ Ends: the deploy finishes")]}),
        wait_case("wait_newest_has_no_ends", [SID_W], {
            SID_W: [stop(100, "⏰ Ends: old wait"),
                    stop(200, "🔴 BLOCKED, no slot")]}),
        wait_case("wait_newest_has_ends", [SID_W], {
            SID_W: [stop(100, "no slot"), stop(200, "⏰ Ends: new wait")]}),
        wait_case("wait_non_numeric_ts_ignored", [SID_W], {
            SID_W: [{"event": "Stop", "ts": "later", "detail": "⏰ Ends: bogus"}]}),
        wait_case("wait_detail_is_a_list", [SID_W], {
            SID_W: [stop(100, ["🟡 WAITING", "⏰ Ends: list form"])]}),
        wait_case("wait_no_stop_records", [SID_W], {
            SID_W: [{"event": "PostToolUse", "ts": 100, "detail": "⏰ Ends: nope"}]}),
        wait_case("wait_empty_log", [SID_W], {SID_W: []}),
    ]

    # -- in_flight -------------------------------------------------------
    # `now` and `transcript_age` are injected, so every case is deterministic.
    SID_F1 = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
    NOW = 1_000_000.0

    def flight_case(name, session_ids, registry, markers, ages, ends=None):
        with tempfile.TemporaryDirectory() as d:
            for sid, record in (markers or {}).items():
                with open(os.path.join(d, "%s.tool.json" % sid), "w", encoding="utf-8") as fh:
                    json.dump(record, fh)
            for sid, records in (ends or {}).items():
                write_log(d, "%s.events.jsonl" % sid, records)
            verdict, limb = round_readings.in_flight(
                session_ids, registry, d, NOW, lambda sid: ages.get(sid, float("inf")))
            # `float("inf")` is not valid JSON — Python writes the bare token
            # `Infinity`, which every strict decoder rejects. An unreadable age is
            # recorded as a sentinel the Go test turns back into +Inf.
            recorded = {k: ("<UNREADABLE>" if v == float("inf") else v)
                        for k, v in ages.items()}
            return {"name": name, "session_ids": session_ids, "registry": registry,
                    "markers": markers or {}, "ages": recorded,
                    "ends": ends or {}, "expect": [verdict, limb]}

    flight_cases = [
        flight_case("flight_no_ids", [], {}, {}, {}),
        flight_case("flight_registry_shell", [SID_F1], {SID_F1: {"status": "shell"}}, {}, {}),
        flight_case("flight_registry_waiting", [SID_F1], {SID_F1: {"status": "waiting"}}, {}, {}),
        flight_case("flight_registry_idle_falls_through", [SID_F1],
                    {SID_F1: {"status": "idle"}}, {}, {SID_F1: 30}),
        flight_case("flight_shell_with_ends_falls_through", [SID_F1],
                    {SID_F1: {"status": "shell"}}, {}, {SID_F1: 30},
                    ends={SID_F1: [{"event": "Stop", "ts": 100,
                                    "detail": "⏰ Ends: watcher outlives the turn"}]}),
        flight_case("flight_tool_marker_recent", [SID_F1], {},
                    {SID_F1: {"state": "open", "ts": NOW - 120, "tool": "Bash"}}, {}),
        flight_case("flight_tool_marker_closed_skipped", [SID_F1], {},
                    {SID_F1: {"state": "closed", "ts": NOW - 120, "tool": "Bash"}},
                    {SID_F1: 30}),
        flight_case("flight_tool_marker_stale_falls_through", [SID_F1], {},
                    {SID_F1: {"state": "open", "ts": NOW - 5000, "tool": "Bash"}},
                    {SID_F1: 30}),
        flight_case("flight_transcript_recent", [SID_F1], {}, {}, {SID_F1: 42}),
        flight_case("flight_transcript_old_is_quiet", [SID_F1], {}, {}, {SID_F1: 900}),
        flight_case("flight_transcript_unreadable_is_unread", [SID_F1], {}, {},
                    {SID_F1: float("inf")}),
    ]

    # -- liveness --------------------------------------------------------
    # The probe is stubbed through the module cache, so the fixture pins the
    # EXIT-CODE mapping and the aggregation rule, not the probe's own behaviour.
    # ⚠️ That mapping is the thing that broke once already: a version compared the
    # probe's return against "LIVE"/"ABSENT" instead of its exit code, and every
    # row silently read UNKNOWN against a store answering ABSENT correctly.
    class FakeProbe:
        def __init__(self, codes):
            self.codes = codes

        def check(self, session_id, endpoint=None, registry_dir=None):
            code = self.codes.get(session_id, 2)
            if code == "raise":
                raise RuntimeError("probe exploded")
            return code, "", None

    def liveness_case(name, session_ids, codes):
        round_readings._MODS["session-liveness"] = FakeProbe(codes)
        try:
            verdict = round_readings.liveness(session_ids, None, None)
        finally:
            round_readings._MODS.pop("session-liveness", None)
        return {"name": name, "session_ids": session_ids, "codes": codes,
                "expect": verdict}

    L1 = "11111111-1111-4111-8111-1111111111aa"
    L2 = "22222222-2222-4222-8222-2222222222bb"
    liveness_cases = [
        liveness_case("live_no_ids", [], {}),
        liveness_case("live_one_live", [L1], {L1: 0}),
        liveness_case("live_one_absent", [L1], {L1: 1}),
        liveness_case("live_all_absent", [L1, L2], {L1: 1, L2: 1}),
        liveness_case("live_absent_and_unknown", [L1, L2], {L1: 1, L2: 2}),
        liveness_case("live_live_and_absent", [L1, L2], {L1: 0, L2: 1}),
        liveness_case("live_unknown_code_two", [L1], {L1: 2}),
        liveness_case("live_ambiguous_code_three", [L1], {L1: 3}),
        liveness_case("live_malformed_code_four", [L1], {L1: 4}),
        liveness_case("live_unmapped_code", [L1], {L1: 99}),
        liveness_case("live_probe_raises", [L1], {L1: "raise"}),
    ]

    # -- denial_markers / marker_ts --------------------------------------
    SID_D1 = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    SID_D2 = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"

    def denial_case(name, session_ids, markers):
        with tempfile.TemporaryDirectory() as d:
            for sid, payload in markers.items():
                with open(os.path.join(d, "%s.denial.json" % sid), "w",
                          encoding="utf-8") as fh:
                    fh.write(payload if isinstance(payload, str) else json.dumps(payload))
            found = round_readings.denial_markers(session_ids, d)
            return {"name": name, "session_ids": session_ids, "markers": markers,
                    "expect": [[sid, rec] for sid, rec in found]}

    denial_cases = [
        denial_case("denial_no_ids", [], {}),
        denial_case("denial_one_marker", [SID_D1],
                    {SID_D1: {"ts": 100, "reason": "denied"}}),
        denial_case("denial_two_ids_in_order", [SID_D1, SID_D2],
                    {SID_D1: {"ts": 100}, SID_D2: {"ts": 200}}),
        denial_case("denial_non_object_skipped", [SID_D1], {SID_D1: ["not", "a", "dict"]}),
        denial_case("denial_unparseable_skipped", [SID_D1], {SID_D1: "{not json"}),
        denial_case("denial_absent_file_skipped", [SID_D1], {}),
    ]

    # marker_ts falls back to the file's mtime, which is a wall-clock value no
    # fixture can pin, so the fallback records `<MTIME>` and the Go test compares
    # against the file it just wrote.
    def marker_ts_case(name, ts_value):
        with tempfile.TemporaryDirectory() as d:
            payload = {} if ts_value is _ABSENT else {"ts": ts_value}
            with open(os.path.join(d, "%s.denial.json" % SID_D1), "w",
                      encoding="utf-8") as fh:
                json.dump(payload, fh)
            got = round_readings.marker_ts(payload, d, SID_D1)
            # Detect the fallback by comparing against the file's own mtime rather
            # than by the value's type: `True` IS an int in Python, so a type test
            # reports "no fallback" for the bool case that fell back.
            mtime = os.path.getmtime(os.path.join(d, "%s.denial.json" % SID_D1))
            fallback = got == mtime
            return {"name": name, "record": payload,
                    "expect_ts": "<MTIME>" if fallback else got,
                    "expect_ok": got is not None}

    class _Absent:
        pass

    _ABSENT = _Absent()
    marker_cases = [
        marker_ts_case("marker_ts_numeric", 100),
        marker_ts_case("marker_ts_string_falls_back", "100"),
        marker_ts_case("marker_ts_bool_falls_back", True),
        marker_ts_case("marker_ts_absent_falls_back", _ABSENT),
    ]

    # -- slug / readings_path / read_tracked / worst_state / _under --------
    slug_cases = [{"name": "slug_" + str(i), "input": value,
                   "expect": round_readings.slug(value)}
                  for i, value in enumerate([
                      "Goal A", "a  b", "a--b", "-lead-", "Plain",
                      "Über Thing", "", "123", "MiXeD CaSe"])]

    path_cases = [{"name": "path_" + str(i), "subject": value,
                   "expect": round_readings.readings_path(value).replace(
                       round_readings.STATE_DIR, "<STATE>")}
                  for i, value in enumerate(["Goal A", "", "Über Thing"])]

    def tracked_case(name, text, write=True):
        with tempfile.TemporaryDirectory() as d:
            target = os.path.join(d, "tracked.txt")
            if write:
                with open(target, "w", encoding="utf-8") as fh:
                    fh.write(text)
            return {"name": name, "text": text, "write": write,
                    "expect": round_readings.read_tracked(target)}

    tracked_cases = [
        tracked_case("tracked_missing_file_is_empty", "", write=False),
        tracked_case("tracked_skips_blanks", "a\n\n  b  \n\t\n"),
        tracked_case("tracked_preserves_order", "z\ny\nx\n"),
        tracked_case("tracked_empty_file", ""),
    ]

    state_cases = [{"name": "worst_" + "-".join(states), "states": list(states),
                    "expect": round_readings.worst_state(*states)}
                   for states in [
                       ("read",), ("read", "read"), ("read", "partial"),
                       ("partial", "unread"), ("read", "unread"),
                       ("unread", "read"), ("bogus", "read"), ("read", "bogus"),
                   ]]

    under_cases = [{"name": "under_" + str(i), "path": path, "root": root,
                    "expect": round_readings._under(path, root)}
                   for i, (path, root) in enumerate([
                       ("/a/b", "/a/b"),
                       ("/a/b/c", "/a/b"),
                       ("/a/bc", "/a/b"),
                       ("/a/b/c", "/a/b/"),
                       ("/a/bc", "/a/b/"),
                       ("/a", "/a/b"),
                       ("/a/b/", "/a/b"),
                   ])]

    # -- feed_panes (the retry loop) --------------------------------------
    # The read is stubbed, which is why the Python split it out: the retry policy
    # is testable without an HTTP server, and a failed read can never be mistaken
    # for an empty one.
    GOOD = dict(store_source, items=[
        {"kind": "permission", "state": "open", "pane": PANE_A, "session_id": SID_A}])
    FALLBACK = dict(fallback_source, items=[
        {"kind": "permission", "state": "open", "pane": PANE_B, "session_id": SID_B}])

    def feedpanes_case(name, responses):
        queue = list(responses)

        def read(endpoint=None, timeout=60):
            return queue.pop(0) if queue else (None, "exhausted")

        # `feed_panes` takes the ENDPOINT, not a read function, so the stub is
        # patched in where the retry loop actually calls it.
        original = round_readings._feed_payload
        round_readings._feed_payload = read
        try:
            result = round_readings.feed_panes()
        finally:
            round_readings._feed_payload = original
        return {"name": name,
                "responses": [{"payload": r[0], "error": r[1]} for r in responses],
                "expect": {"panes": sorted(result["panes"]),
                           "owners": result["owners"],
                           "orphan_owners": result["orphan_owners"],
                           "state": result["state"],
                           "error": result["error"]}}

    feedpanes_cases = [
        feedpanes_case("panes_first_read_good", [(GOOD, None), (FALLBACK, None)]),
        feedpanes_case("panes_first_errors_then_good", [(None, "boom"), (GOOD, None)]),
        feedpanes_case("panes_fallback_then_good", [(FALLBACK, None), (GOOD, None)]),
        feedpanes_case("panes_fallback_then_error", [(FALLBACK, None), (None, "boom")]),
        feedpanes_case("panes_both_error", [(None, "boom"), (None, "boom2")]),
        feedpanes_case("panes_fallback_twice", [(FALLBACK, None), (FALLBACK, None)]),
    ]

    # -- _feed_payload ---------------------------------------------------
    def payload_case(name, body, status, endpoint=None):
        server = None
        if endpoint is None:
            server, endpoint = serve(body, status)
        try:
            got, error = round_readings._feed_payload(endpoint=endpoint, timeout=5)
        finally:
            if server is not None:
                server.shutdown()
        if error is None:
            expect = {"ok": True, "items": len(got.get("items") or [])}
        else:
            # The transport's own wording is platform-specific; what the fixture
            # pins is that a failure was NAMED and no payload came back.
            expect = {"ok": False, "error": bool(error)}
        return {"name": name, "body": body, "status": status, "expect": expect}

    payload_cases = [
        payload_case("payload_good", dict(store_source, items=[{"a": 1}]), 200),
        payload_case("payload_not_an_object", ["not", "a", "dict"], 200),
        payload_case("payload_items_not_a_list", {"items": "nope"}, 200),
        # A port nothing listens on — a genuinely unreachable endpoint, not a
        # broken server, which is a different failure.
        payload_case("payload_unreachable", None, None, endpoint="http://127.0.0.1:1"),
    ]

    # -- feed_verdict / gated_sessions_from_panes -------------------------
    G1 = "11111111-1111-4111-8111-1111111111aa"
    G2 = "22222222-2222-4222-8222-2222222222bb"

    verdict_cases = [{"name": name, "session_ids": ids, "gated": gated,
                      "state": state,
                      "expect": round_readings.feed_verdict(ids, set(gated), state)}
                     for name, ids, gated, state in [
                         ("verdict_gated_wins_over_unread", [G1], [G1], "unread"),
                         ("verdict_read_not_gated_is_clear", [G1], [], "read"),
                         ("verdict_partial_is_unread", [G1], [], "partial"),
                         ("verdict_unread_is_unread", [G1], [], "unread"),
                         ("verdict_no_ids_read_is_clear", [], [], "read"),
                         ("verdict_gated_other_id", [G1], [G2], "read"),
                     ]]

    def gated_case(name, feed, logs=None, store=None):
        with tempfile.TemporaryDirectory() as d:
            for sid, records in (logs or {}).items():
                write_log(d, "%s.events.jsonl" % sid, records)
            endpoint = None
            server = None
            if store is not None:
                server, endpoint = serve(store, 200)
            try:
                got, state, error = round_readings.gated_sessions_from_panes(
                    feed, d, store_endpoint=endpoint)
            finally:
                if server is not None:
                    server.shutdown()
            return {"name": name,
                    "feed": {**feed, "panes": sorted(feed.get("panes") or [])},
                    "logs": {k: v for k, v in (logs or {}).items()},
                    "store": store,
                    "expect": {"sessions": sorted(got), "state": state,
                               "error": error}}

    gated_cases = [
        gated_case("gated_no_panes", {"panes": [], "owners": {},
                                      "orphan_owners": [G1], "state": "read"}),
        gated_case("gated_digit_pane_resolves",
                   {"panes": [PANE_A], "owners": {}, "orphan_owners": [], "state": "read"},
                   logs={SID_A: [open_line("i1", PANE_A, SID_A, 100)]}),
        gated_case("gated_digit_pane_unresolved",
                   {"panes": [PANE_A], "owners": {}, "orphan_owners": [], "state": "read"}),
        gated_case("gated_hst_with_owner",
                   {"panes": ["hst:abc"], "owners": {"hst:abc": G2},
                    "orphan_owners": [], "state": "read"}),
        gated_case("gated_hst_store_resolves",
                   {"panes": ["hst:abc"], "owners": {}, "orphan_owners": [], "state": "read"},
                   store=[{"item_id": "abc", "producer_id": G1, "payload": "x"}]),
        gated_case("gated_hst_store_no_match",
                   {"panes": ["hst:abc"], "owners": {}, "orphan_owners": [], "state": "read"},
                   store=[{"item_id": "zzz", "producer_id": G1, "payload": "x"}]),
        gated_case("gated_partial_state_propagates",
                   {"panes": ["hst:abc"], "owners": {"hst:abc": G2},
                    "orphan_owners": [], "state": "partial"}),
    ]

    # -- later_success / _iso_epoch / denial_still_blocks / freshest age ----
    T1 = "aaaa1111-1111-4111-8111-111111111111"

    def transcript(blocks, timestamp="2026-12-10T10:00:00Z"):
        return {"type": "assistant", "timestamp": timestamp,
                "message": {"content": blocks}}

    def tool_use(use_id, name):
        return {"type": "tool_use", "id": use_id, "name": name}

    def tool_result(use_id, is_error=False):
        block = {"type": "tool_result", "tool_use_id": use_id}
        if is_error:
            block["is_error"] = True
        return block

    def success_case(name, sid, tool, since_ts, records, write=True):
        with tempfile.TemporaryDirectory() as d:
            if write:
                project = os.path.join(d, "proj")
                os.makedirs(project)
                with open(os.path.join(project, "%s.jsonl" % sid), "w",
                          encoding="utf-8") as fh:
                    for record in records:
                        fh.write(json.dumps(record) + "\n")
            return {"name": name, "sid": sid, "tool": tool, "since_ts": since_ts,
                    "records": records, "write": write,
                    "expect": round_readings.later_success(sid, tool, since_ts, d)}

    SINCE = 1000.0
    success_cases = [
        success_case("success_after_since", T1, "Bash", SINCE,
                     [transcript([tool_use("u1", "Bash")]),
                      transcript([tool_result("u1")])]),
        success_case("success_before_since", T1, "Bash", SINCE,
                     [transcript([tool_use("u1", "Bash")]),
                      transcript([tool_result("u1")],
                                 timestamp="1970-01-01T00:00:01Z")]),
        success_case("success_is_error_skipped", T1, "Bash", SINCE,
                     [transcript([tool_use("u1", "Bash")]),
                      transcript([tool_result("u1", is_error=True)])]),
        success_case("success_other_tool_skipped", T1, "Bash", SINCE,
                     [transcript([tool_use("u1", "Read")]),
                      transcript([tool_result("u1")])]),
        success_case("success_unknown_tool_skipped", T1, "Bash", SINCE,
                     [transcript([tool_result("u1")])]),
        success_case("success_no_transcript", T1, "Bash", SINCE, [], write=False),
        # No transcript is written: the separator is refused BEFORE any glob, which
        # is the property under test.
        success_case("success_sid_has_separator", "../etc/passwd", "Bash", SINCE, [],
                     write=False),
        success_case("success_empty_sid", "", "Bash", SINCE, []),
    ]

    epoch_cases = [{"name": "epoch_" + str(i), "value": value,
                    "expect": round_readings._iso_epoch(value)}
                   for i, value in enumerate([
                       "2026-12-10T10:00:00Z", "2026-12-10T10:00:00+01:00",
                       "", None, 42, "not-a-date"])]

    def still_case(name, sid, rec, now, records):
        with tempfile.TemporaryDirectory() as d:
            project = os.path.join(d, "proj")
            os.makedirs(project)
            with open(os.path.join(project, "%s.jsonl" % sid), "w", encoding="utf-8") as fh:
                for record in records:
                    fh.write(json.dumps(record) + "\n")
            # The marker file carries the ts so `marker_ts` reads it, not the mtime.
            with open(os.path.join(d, "%s.denial.json" % sid), "w", encoding="utf-8") as fh:
                json.dump(rec, fh)
            return {"name": name, "sid": sid, "rec": rec, "now": now,
                    "records": records,
                    "expect": round_readings.denial_still_blocks(sid, rec, d, now, d)}

    NOW = 10_000.0
    still_cases = [
        still_case("still_no_tool_keeps", T1, {"ts": NOW - 10}, NOW, []),
        still_case("still_past_ttl_clears", T1,
                   {"ts": NOW - round_readings.DENIAL_TTL - 1, "tool": "Bash"}, NOW, []),
        still_case("still_no_success_keeps", T1, {"ts": NOW - 10, "tool": "Bash"}, NOW, []),
        still_case("still_success_clears", T1, {"ts": NOW - 10, "tool": "Bash"}, NOW,
                   [transcript([tool_use("u1", "Bash")], timestamp="2026-12-10T12:00:00Z"),
                    transcript([tool_result("u1")], timestamp="2026-12-10T12:00:00Z")]),
    ]

    def fresh_case(name, ids, ages):
        got = round_readings._freshest_transcript_age(
            ids, (None if ages is None else
                  (lambda sid: ages.get(sid, float("inf")))))
        recorded = {k: ("<UNREADABLE>" if v == float("inf") else v)
                    for k, v in (ages or {}).items()}
        return {"name": name, "ids": ids, "ages": recorded,
                "no_callback": ages is None,
                "expect": None if got is None else got}

    fresh_cases = [
        fresh_case("fresh_no_callback", [T1], None),
        fresh_case("fresh_all_unreadable", [T1], {T1: float("inf")}),
        fresh_case("fresh_one_value", [T1], {T1: 42}),
        fresh_case("fresh_min_wins", [T1, "b"], {T1: 90, "b": 30}),
    ]

    # -- permission channel ----------------------------------------------
    channel = load(scripts, "permission-channel.py", "permission_channel")
    WINDOW = channel.PERM_CHANNEL_WINDOW_S

    def abort_line(ts, tool_use_id="u1", text="permission request failed: Stream closed"):
        return json.dumps({"type": "assistant", "timestamp": ts,
                           "message": {"content": [
                               {"type": "tool_result", "tool_use_id": tool_use_id,
                                "is_error": True, "content": text}]}})

    def ok_line(ts, tool_use_id="u1"):
        return json.dumps({"type": "assistant", "timestamp": ts,
                           "message": {"content": [
                               {"type": "tool_result", "tool_use_id": tool_use_id}]}})

    def abort_case(name, lines):
        tail = "\n".join(lines)
        return {"name": name, "tail": tail,
                "expect": channel.channel_aborts(tail)}

    T = "2026-12-10T12:00:00Z"
    abort_cases = [
        abort_case("aborts_empty_tail", []),
        abort_case("aborts_none", [ok_line(T)]),
        abort_case("aborts_three_in_window",
                   [abort_line(T), abort_line(T), abort_line(T)]),
        abort_case("aborts_two_not_enough", [abort_line(T), abort_line(T)]),
        abort_case("aborts_other_text_ignored",
                   [abort_line(T, text="permission request failed: other")]),
        abort_case("aborts_not_an_error",
                   [json.dumps({"type": "assistant", "timestamp": T,
                                "message": {"content": [
                                    {"type": "tool_result", "tool_use_id": "u1",
                                     "content": "permission request failed: Stream closed"}]}})]),
        # The anchor is the tail's LAST record, never its last abort: three old
        # aborts plus a newer success must read ZERO, or the cause never clears.
        abort_case("aborts_aged_out",
                   [abort_line("2026-12-10T10:00:00Z"),
                    abort_line("2026-12-10T10:00:00Z"),
                    abort_line("2026-12-10T10:00:00Z"),
                    ok_line("2026-12-10T12:00:00Z")]),
    ]

    def channel_sid_case(name, sid, records, now_offset):
        with tempfile.TemporaryDirectory() as d:
            project = os.path.join(d, "proj")
            os.makedirs(project)
            path = os.path.join(project, "%s.jsonl" % sid)
            with open(path, "w", encoding="utf-8") as fh:
                for record in records:
                    fh.write(record + "\n")
            mtime = os.path.getmtime(path)
            got = round_readings.permission_channel_sid(
                [sid], d, now=mtime + now_offset)
            return {"name": name, "sid": sid, "records": records,
                    "now_offset": now_offset,
                    "expect": got is not None}

    C1 = "cccc1111-1111-4111-8111-111111111111"
    channel_cases = [
        channel_sid_case("channel_three_aborts_fires", C1,
                         [abort_line(T), abort_line(T), abort_line(T)], 10),
        channel_sid_case("channel_two_aborts_quiet", C1,
                         [abort_line(T), abort_line(T)], 10),
        # A stale transcript is skipped entirely: without the bound the carrier is a
        # permanent false positive on a row that died with aborts in its last 15 min.
        channel_sid_case("channel_stale_skipped", C1,
                         [abort_line(T), abort_line(T), abort_line(T)],
                         channel.PERM_CHANNEL_STALE_S + 10),
    ]

    # -- stuck_verdict ---------------------------------------------------
    # The assembly: every carrier composed, so the fixture pins the ORDER as much
    # as the verdicts. `permission-channel` is read BEFORE the `gated`
    # short-circuit, and a stale denial falls through to `frozen` rather than
    # short-circuiting to `none`.
    S1 = "55555555-5555-4555-8555-555555555555"
    NOW2 = 100_000.0
    INTERVAL = 15 * 60

    def stuck_case(name, live="LIVE", feed="read", in_flight=None, mtime=None,
                   denials=None, channel=None, ages=None, ids=None):
        with tempfile.TemporaryDirectory() as d:
            for sid, rec in (denials or {}).items():
                with open(os.path.join(d, "%s.denial.json" % sid), "w",
                          encoding="utf-8") as fh:
                    json.dump(rec, fh)
            project = os.path.join(d, "proj")
            os.makedirs(project)
            for sid, records in (channel or {}).items():
                with open(os.path.join(project, "%s.jsonl" % sid), "w",
                          encoding="utf-8") as fh:
                    for record in records:
                        fh.write(record + "\n")
            age_map = ages or {}

            def transcript_age(sid):
                return age_map.get(sid, float("inf"))

            row = {} if mtime is None else {"mtime": mtime}
            verdict, reason = round_readings.stuck_verdict(
                row, ids if ids is not None else [S1], live, feed, INTERVAL, NOW2,
                attention_dir=d, projects_dir=d, in_flight_verdict=in_flight,
                transcript_age=transcript_age)
            return {"name": name, "live": live, "feed": feed, "in_flight": in_flight,
                    "mtime": mtime, "denials": denials or {}, "channel": channel or {},
                    "ages": {k: ("<UNREADABLE>" if v == float("inf") else v)
                             for k, v in age_map.items()},
                    "ids": ids if ids is not None else [S1],
                    "interval": INTERVAL, "now": NOW2,
                    "expect": [verdict, reason]}

    FRESH_MTIME = NOW2 - 60
    OLD_MTIME = NOW2 - INTERVAL - 60
    stuck_cases = [
        stuck_case("stuck_not_live", live="ABSENT", mtime=OLD_MTIME),
        stuck_case("stuck_denied", mtime=FRESH_MTIME,
                   denials={S1: {"ts": NOW2 - 10, "tool": "Bash", "reason": "gate"}}),
        # A stale denial falls THROUGH to the frozen carrier: a live worker with a
        # frozen task file is still frozen.
        stuck_case("stuck_denial_aged_out_falls_to_frozen", mtime=OLD_MTIME,
                   denials={S1: {"ts": NOW2 - round_readings.DENIAL_TTL - 1,
                                 "tool": "Bash"}}),
        stuck_case("stuck_channel_before_gated", feed="gated", mtime=FRESH_MTIME,
                   channel={S1: [abort_line(T), abort_line(T), abort_line(T)]}),
        stuck_case("stuck_gated", feed="gated", mtime=FRESH_MTIME),
        stuck_case("stuck_parked_veto", in_flight="parked", mtime=OLD_MTIME),
        stuck_case("stuck_no_mtime"),
        stuck_case("stuck_task_file_frozen", mtime=OLD_MTIME),
        # The transcript is the newer file: a session writing there is working,
        # however still its task file is.
        stuck_case("stuck_transcript_newer_not_frozen", mtime=OLD_MTIME, ages={S1: 30}),
        stuck_case("stuck_transcript_older_still_frozen", mtime=OLD_MTIME,
                   ages={S1: INTERVAL + 120}),
        # The transcript IS the newer file but has still not moved for a whole
        # interval — the only case that produces the two-file basis.
        stuck_case("stuck_both_files_frozen", mtime=OLD_MTIME, ages={S1: INTERVAL}),
        stuck_case("stuck_fresh_task_file", mtime=FRESH_MTIME),
    ]

    # -- compute ---------------------------------------------------------
    # The three seams are stubbed through the module cache, so the fixture pins the
    # ASSEMBLY rather than the vault/registry readers that belong to sibling scripts.
    import types as _types

    def stub_modules(registry, ages, tracked_rows, matched):
        wnm = _types.SimpleNamespace(
            PROJECTS_DIR="/nonexistent",
            LIVE_WINDOW=300,
            registry_records=lambda sessions_dir=None: registry,
            session_transcript_age=lambda sid: ages.get(sid, float("inf")),
        )
        predispatch = _types.SimpleNamespace(
            resolve_tracked_by_member=lambda vault, members: (tracked_rows, matched),
        )
        round_readings._MODS["who-needs-me"] = wnm
        round_readings._MODS["manager-predispatch"] = predispatch
        return wnm, predispatch

    def compute_case(name, members, tracked_rows, matched, feed, registry=None,
                     ages=None, mcp=None, vault="/vault"):
        saved = {k: round_readings._MODS.get(k) for k in
                 ("who-needs-me", "manager-predispatch", "permission-channel")}
        stub_modules(registry or {}, ages or {}, tracked_rows, matched)
        round_readings._MODS["permission-channel"] = _types.SimpleNamespace(
            PERM_CHANNEL_WINDOW_S=900, PERM_CHANNEL_MIN=3, PERM_CHANNEL_STALE_S=1800,
            read_recent_tail=lambda path, window_s: None,
            channel_aborts=lambda tail, window=900: 0,
        )
        try:
            with tempfile.TemporaryDirectory() as d:
                tracked_file = os.path.join(d, "tracked.txt")
                with open(tracked_file, "w", encoding="utf-8") as fh:
                    for member in members:
                        fh.write(member + "\n")
                doc = round_readings.compute(
                    "subject", tracked_file, vault, 900, now=NOW2,
                    endpoint=None, attention_dir=d, projects_dir=d,
                    feed=feed, mcp_probe=mcp)
        finally:
            for key, value in saved.items():
                if value is None:
                    round_readings._MODS.pop(key, None)
                else:
                    round_readings._MODS[key] = value
        return {"name": name,
                "members": members, "matched": matched,
                "tracked_rows": [{"name": r["name"], "sessions": r["sessions"],
                                  "mtime": r.get("mtime")} for r in tracked_rows],
                "feed": {**feed, "panes": sorted(feed.get("panes") or [])},
                "registry": registry or {}, "ages": ages or {},
                "vault": vault, "mcp": mcp,
                "expect": {"feed_state": doc["feed_state"],
                           "feed_counts": doc["feed_counts"],
                           "resolution": doc["resolution"],
                           "probes": doc["probes"],
                           "mcp_server": doc["mcp_server"],
                           "rows": {k: {kk: vv for kk, vv in v.items()}
                                    for k, v in doc["rows"].items()}}}

    # `compute` takes the ALREADY-REDUCED feed, not the raw payload — a raw dict
    # carrying no `state` would fall back to "unread" and every case would pin the
    # same degenerate state.
    GOOD_FEED = round_readings.feed_from_payload(dict(store_source, items=[]))
    compute_cases = [
        compute_case("compute_empty", [], [], [], GOOD_FEED),
        compute_case("compute_unresolved_members", ["Ghost A"], [], [], GOOD_FEED),
        compute_case("compute_one_row", ["Member A"],
                     [{"name": "Task A", "sessions": [SID_A], "mtime": NOW2 - 10}],
                     ["Member A"], GOOD_FEED),
        compute_case("compute_feed_error", [], [], [],
                     {"panes": [], "owners": {}, "orphan_owners": [],
                      "state": "unread", "error": "boom"}),
        compute_case("compute_unrecorded", ["Member A"],
                     [{"name": "Task A", "sessions": [SID_A], "mtime": NOW2 - 10}],
                     ["Member A"], GOOD_FEED,
                     registry={"other-session": {"cwd": "/vault/sub", "alive": True}},
                     vault="/vault"),
    ]

    # -- verify / _round_started_at ---------------------------------------
    VERIFY_NOW = 100_000.0
    VERIFY_INTERVAL = 900

    def verify_case(name, doc, receipt=None, write_doc=True, raw=None):
        saved = round_readings.STATE_DIR
        with tempfile.TemporaryDirectory() as d:
            round_readings.STATE_DIR = d
            try:
                target = os.path.join(d, "sub.readings")
                if raw is not None:
                    with open(target, "w", encoding="utf-8") as fh:
                        fh.write(raw)
                elif write_doc:
                    with open(target, "w", encoding="utf-8") as fh:
                        json.dump(doc, fh)
                if receipt is not None:
                    with open(os.path.join(d, "sub.json"), "w", encoding="utf-8") as fh:
                        json.dump(receipt, fh)
                code, message = round_readings.verify(
                    "sub", target, VERIFY_INTERVAL, now=VERIFY_NOW)
                # The decoder's own wording is platform-specific ("Expecting property
                # name" in Python, "invalid character" in Go); the fixture pins that a
                # refusal was NAMED, not the parser's phrasing.
                if " are unreadable — " in message:
                    message = message.split(" are unreadable — ")[0] + " are unreadable — <DETAIL>"
                started = round_readings._round_started_at("sub")
            finally:
                round_readings.STATE_DIR = saved
            return {"name": name, "doc": doc, "receipt": receipt,
                    "write_doc": write_doc, "raw": raw,
                    "now": VERIFY_NOW, "interval": VERIFY_INTERVAL,
                    "expect": {"code": code, "message": message,
                               "round_started_at": started}}

    verify_cases = [
        verify_case("verify_missing_file", None, write_doc=False),
        verify_case("verify_unreadable", None, raw="{not json"),
        verify_case("verify_no_recorded_at", {"recorded_at_iso": "x"}),
        verify_case("verify_predates_round",
                    {"recorded_at": VERIFY_NOW - 100},
                    receipt={"round_started_at": VERIFY_NOW - 50}),
        verify_case("verify_too_old", {"recorded_at": VERIFY_NOW - VERIFY_INTERVAL - 1}),
        verify_case("verify_ok", {"recorded_at": VERIFY_NOW - 10,
                                  "recorded_at_iso": "2026-12-10T12:00:00+01:00"}),
        verify_case("verify_ok_no_iso", {"recorded_at": VERIFY_NOW - 10}),
    ]

    # -- read_task / resolve_tracked_by_member ----------------------------
    # `goals-declaration.py` is stubbed through the module cache: it is a sibling
    # script with its own port owner, and the Go side takes `goalNames` injected.
    predispatch = load(scripts, "manager-predispatch.py", "manager_predispatch")
    saved_goals = round_readings._MODS.get("goals-declaration")
    round_readings._MODS["goals-declaration"] = _types.SimpleNamespace(
        goal_names=lambda frontmatter: [
            line.split("[[", 1)[1].split("]]", 1)[0]
            for line in frontmatter.splitlines()
            if "[[" in line and line.strip().startswith("-")],
    )
    try:
        TASK_A = """---
status: in_progress
phase: execution
claude_session_id: 11111111-1111-4111-8111-111111111111
goals:
    - '[[Goal A]]'
metrics_sessions:
    - session_id: 22222222-2222-4222-8222-222222222222
      started_at: "2026-12-10T10:00:00+01:00"
blocked_by:
    - '[[Blocker One]]'
---
Tags: [[Task]]

---
# Success Criteria

- [x] one
- [ ] two
- [ ] ~~[[Struck]]~~ — reason
- [x] ~~[[Struck done]]~~ — reason

# Progress

- did a thing

# Out of Scope

- nothing
"""
        TASK_B = """---
status: next
goals:
    - '[[Goal A]]'
---
# Progress

- other
"""
        TASK_NO_FM = "no frontmatter here\n"
        TASK_NO_PROGRESS = """---
status: next
---
# Success Criteria

- [ ] only
"""

        def task_case(name, text, filename="Task A.md", goal_names=None):
            with tempfile.TemporaryDirectory() as d:
                path = os.path.join(d, filename)
                with open(path, "w", encoding="utf-8") as fh:
                    fh.write(text)
                got = predispatch.read_task(path)
            return {"name": name, "text": text, "filename": filename,
                    "goal_names": goal_names,
                    "expect": None if got is None else {
                        "name": got["name"], "status": got["status"],
                        "phase": got["phase"], "session": got["session"],
                        "sessions": got["sessions"], "goals": got["goals"],
                        "progress_hash": got["progress_hash"],
                        "blocked_by": got["blocked_by"], "met": got["met"]}}

        task_cases = [
            task_case("task_full", TASK_A),
            task_case("task_minimal", TASK_B, filename="Task B.md"),
            task_case("task_no_frontmatter", TASK_NO_FM, filename="Bad.md"),
            task_case("task_no_progress", TASK_NO_PROGRESS, filename="NoProg.md"),
        ]

        def resolve_case(name, files, members):
            with tempfile.TemporaryDirectory() as d:
                tasks_dir = os.path.join(d, "25 Tasks")
                os.makedirs(tasks_dir)
                for filename, text in files.items():
                    with open(os.path.join(tasks_dir, filename), "w", encoding="utf-8") as fh:
                        fh.write(text)
                tracked, matched = predispatch.resolve_tracked_by_member(d, members)
            return {"name": name, "files": files, "members": members,
                    "expect": {"tracked": [t["name"] for t in tracked],
                               "matched": matched}}

        resolve_cases = [
            resolve_case("resolve_by_goal",
                         {"Task A.md": TASK_A, "Task B.md": TASK_B}, ["Goal A"]),
            resolve_case("resolve_by_name", {"Task A.md": TASK_A}, ["Task A"]),
            resolve_case("resolve_none", {"Task A.md": TASK_A}, ["Ghost"]),
            resolve_case("resolve_no_tasks_dir", {}, ["Goal A"]),
        ]
    finally:
        if saved_goals is None:
            round_readings._MODS.pop("goals-declaration", None)
        else:
            round_readings._MODS["goals-declaration"] = saved_goals

    path = os.path.join(out, "round_readings_readers.json")
    with open(path, "w", encoding="utf-8") as handle:
        json.dump(cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %d cases to %s" % (len(cases), path))

    feed_path = os.path.join(out, "round_readings_feed.json")
    with open(feed_path, "w", encoding="utf-8") as handle:
        json.dump(feed_cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %d feed cases to %s" % (len(feed_cases), feed_path))

    wait_path = os.path.join(out, "round_readings_wait.json")
    with open(wait_path, "w", encoding="utf-8") as handle:
        json.dump(wait_cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %d wait cases to %s" % (len(wait_cases), wait_path))

    flight_path = os.path.join(out, "round_readings_inflight.json")
    with open(flight_path, "w", encoding="utf-8") as handle:
        json.dump(flight_cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %d in-flight cases to %s" % (len(flight_cases), flight_path))

    liveness_path = os.path.join(out, "round_readings_liveness.json")
    with open(liveness_path, "w", encoding="utf-8") as handle:
        json.dump(liveness_cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %d liveness cases to %s" % (len(liveness_cases), liveness_path))

    denial_path = os.path.join(out, "round_readings_denial.json")
    with open(denial_path, "w", encoding="utf-8") as handle:
        json.dump({"markers": denial_cases, "timestamps": marker_cases}, handle,
                  separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    tracked_path = os.path.join(out, "round_readings_tracked.json")
    with open(tracked_path, "w", encoding="utf-8") as handle:
        json.dump({"slug": slug_cases, "path": path_cases, "tracked": tracked_cases,
                   "state": state_cases, "under": under_cases}, handle,
                  separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    panes_path = os.path.join(out, "round_readings_feedpanes.json")
    with open(panes_path, "w", encoding="utf-8") as handle:
        json.dump(feedpanes_cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %d feed-panes cases to %s" % (len(feedpanes_cases), panes_path))

    payload_path = os.path.join(out, "round_readings_feedpayload.json")
    with open(payload_path, "w", encoding="utf-8") as handle:
        json.dump(payload_cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %d feed-payload cases to %s" % (len(payload_cases), payload_path))

    gated_path = os.path.join(out, "round_readings_gated.json")
    with open(gated_path, "w", encoding="utf-8") as handle:
        json.dump({"verdict": verdict_cases, "gated": gated_cases}, handle,
                  separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    transcript_path = os.path.join(out, "round_readings_transcript.json")
    with open(transcript_path, "w", encoding="utf-8") as handle:
        json.dump({"success": success_cases, "epoch": epoch_cases,
                   "still": still_cases, "fresh": fresh_cases}, handle,
                  separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    channel_path = os.path.join(out, "round_readings_channel.json")
    with open(channel_path, "w", encoding="utf-8") as handle:
        json.dump({"aborts": abort_cases, "channel": channel_cases}, handle,
                  separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    stuck_path = os.path.join(out, "round_readings_stuck.json")
    with open(stuck_path, "w", encoding="utf-8") as handle:
        json.dump(stuck_cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %d stuck cases to %s" % (len(stuck_cases), stuck_path))

    compute_path = os.path.join(out, "round_readings_compute.json")
    with open(compute_path, "w", encoding="utf-8") as handle:
        json.dump(compute_cases, handle, separators=(",", ":"), sort_keys=True,
                  default=str)
        handle.write("\n")
    print("wrote %d compute cases to %s" % (len(compute_cases), compute_path))

    verify_path = os.path.join(out, "round_readings_verify.json")
    with open(verify_path, "w", encoding="utf-8") as handle:
        json.dump(verify_cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %d verify cases to %s" % (len(verify_cases), verify_path))

    task_path = os.path.join(out, "round_readings_task.json")
    with open(task_path, "w", encoding="utf-8") as handle:
        json.dump({"tasks": task_cases, "resolve": resolve_cases}, handle,
                  separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %d task + %d resolve cases to %s"
          % (len(task_cases), len(resolve_cases), task_path))

    print("wrote %d abort + %d channel cases to %s"
          % (len(abort_cases), len(channel_cases), channel_path))

    print("wrote %d success + %d epoch + %d still + %d fresh cases to %s"
          % (len(success_cases), len(epoch_cases), len(still_cases),
             len(fresh_cases), transcript_path))

    print("wrote %d verdict + %d gated cases to %s"
          % (len(verdict_cases), len(gated_cases), gated_path))

    print("wrote %d slug + %d path + %d tracked + %d state + %d under cases to %s"
          % (len(slug_cases), len(path_cases), len(tracked_cases), len(state_cases),
             len(under_cases), tracked_path))

    print("wrote %d denial + %d timestamp cases to %s"
          % (len(denial_cases), len(marker_cases), denial_path))


if __name__ == "__main__":
    main()
