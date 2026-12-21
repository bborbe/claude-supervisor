#!/usr/bin/env python3
"""Tests for scripts/liveness-oracle.py — the endpoint-only liveness instrument.

Liveness is answered by the attention store's `session-heartbeat` endpoint alone (since
2026-10-08; the registry read moved to `session-identity.py`, whose own suite is
`test_session_identity.py`). So the whole suite runs against a **fixture endpoint** rather than
the live store — a real session on this machine must not be able to turn an ABSENT assertion
into LIVE.

The load-bearing properties, in the order the 2026-09-26 near-miss ranks them:

  * a prefix and the full id it abbreviates return the SAME verdict — a probe that answers
    differently for the two is the defect;
  * an unreachable endpoint, or a response that is not the store's 404, is UNKNOWN, never
    ABSENT — a caller that folds an I/O error into "not live" resumes onto a live conversation;
  * a readable endpoint that positively reports an id as not live IS ABSENT — a 404, or a row
    whose `live` is false;
  * an ambiguous prefix refuses rather than guessing, and names candidates a caller can tell
    apart;
  * `--list --json` carries the identity fields `/supervisor:open` joins on.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import io
import json
import os
import socket
import tempfile
import time
import unittest
from contextlib import redirect_stderr, redirect_stdout
from unittest import mock

from endpoint_fixture import FixtureEndpoint, dead_url, ledger_row, row

_HERE = os.path.dirname(os.path.abspath(__file__))

LIVE, ABSENT, UNKNOWN, AMBIGUOUS = 0, 1, 2, 3

# The refusal code for a `--check` argument that could not name a session at all. Pinned here
# rather than imported so the suite fails loudly if the module renumbers it.
MALFORMED = 4

# A pid beyond this OS's range, so `session-identity.read_registry` computes `alive: False` from
# a fixture record without a real process. Used by every case that needs the genuinely-dead
# shape now that a missing registry entry reads UNKNOWN.
DEAD_PID = 4194303


def load():
    spec = importlib.util.spec_from_file_location(
        "session_liveness", os.path.join(os.path.dirname(_HERE), "liveness-oracle.py")
    )
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def load_from(directory):
    """Load a COPY of `liveness-oracle.py` placed alone in `directory`.

    The sibling imports (`live-workers.py`, `session-identity.py`) resolve against the script's
    OWN directory, so a copy in an otherwise empty directory is how a case makes one of them
    unimportable without touching the real tree — the same isolation rule the fixture, registry
    and heartbeat store follow.
    """
    with open(os.path.join(os.path.dirname(_HERE), "liveness-oracle.py"), encoding="utf-8") as src:
        text = src.read()
    dst = os.path.join(directory, "liveness-oracle.py")
    with open(dst, "w", encoding="utf-8") as out:
        out.write(text)
    spec = importlib.util.spec_from_file_location("session_liveness_isolated", dst)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class SessionLiveness(unittest.TestCase):
    def setUp(self):
        self.m = load()
        self.tmp = tempfile.TemporaryDirectory()
        # An identity registry the `--list` join reads names from. It is isolated so the
        # machine's real registry cannot supply a name a fixture did not plant.
        self.registry = os.path.join(self.tmp.name, "registry")
        os.makedirs(self.registry)
        # The start-time cache is keyed by PID, so the same isolation rule applies: a suite
        # reading the real one would answer for whatever process last held that number.
        self._prior_cache_env = os.environ.get("SUPERVISOR_START_CACHE")
        os.environ["SUPERVISOR_START_CACHE"] = os.path.join(self.tmp.name, "starts.json")
        # The cluster reachability marker lives in the heartbeat store, and it decides a
        # not-live cluster row's verdict — so it is isolated too: a suite reading the real store
        # would answer for whatever the machine's mirror last wrote. `live-workers.py` resolves
        # this variable, which is exactly the store the marker is read from.
        self.heartbeat = os.path.join(self.tmp.name, "heartbeat")
        os.makedirs(self.heartbeat)
        self._prior_heartbeat_env = os.environ.get("SUPERVISOR_HEARTBEAT_DIR")
        os.environ["SUPERVISOR_HEARTBEAT_DIR"] = self.heartbeat
        # The spawn ledger decides WHICH sessions the `--list` guard covers (SC11), so it is
        # isolated for the same reason as the other three stores — but since 2026-10-14 it is
        # isolated as ROWS rather than as a directory: `spawn-ledger.py` asks the session-ledger
        # endpoint now, so each case's rows travel into its own `FixtureEndpoint` through
        # `self.ledger_rows` (see `fixture()`). A suite reading the machine's real ledger would
        # let 1900 real spawn records decide a fixture's verdict — the isolation rule unchanged,
        # only its shape.
        self.ledger_rows = []
        # Transcripts are found under `$CLAUDE_CONFIG_DIR/projects`; isolated like the stores above
        # so the machine's real transcripts cannot turn a fixture's UNKNOWN into ABSENT.
        self.config = os.path.join(self.tmp.name, "config")
        os.makedirs(os.path.join(self.config, "projects", "-some-project"))
        self._prior_config_env = os.environ.get("CLAUDE_CONFIG_DIR")
        os.environ["CLAUDE_CONFIG_DIR"] = self.config
        # The wrapper oracle is the verdict source in production; isolated to a dead port so
        # this suite exercises the store read (`_check`) the fixture stubs, not the local
        # daemon's live fleet — a real session id would otherwise decide the fixture's verdict.
        self._prior_oracle_env = os.environ.get("WRAPPER_LIVENESS_ORACLE_URL")
        os.environ["WRAPPER_LIVENESS_ORACLE_URL"] = dead_url()

    def transcript(self, session_id, idle_seconds, project="-some-project"):
        """A transcript for `session_id`, last written `idle_seconds` ago."""
        directory = os.path.join(self.config, "projects", project)
        os.makedirs(directory, exist_ok=True)
        path = os.path.join(directory, "%s.jsonl" % session_id)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write("{}\n")
        then = time.time() - idle_seconds
        os.utime(path, (then, then))
        return path

    def tearDown(self):
        if self._prior_config_env is None:
            os.environ.pop("CLAUDE_CONFIG_DIR", None)
        else:
            os.environ["CLAUDE_CONFIG_DIR"] = self._prior_config_env
        if self._prior_cache_env is None:
            os.environ.pop("SUPERVISOR_START_CACHE", None)
        else:
            os.environ["SUPERVISOR_START_CACHE"] = self._prior_cache_env
        if self._prior_heartbeat_env is None:
            os.environ.pop("SUPERVISOR_HEARTBEAT_DIR", None)
        else:
            os.environ["SUPERVISOR_HEARTBEAT_DIR"] = self._prior_heartbeat_env
        if self._prior_oracle_env is None:
            os.environ.pop("WRAPPER_LIVENESS_ORACLE_URL", None)
        else:
            os.environ["WRAPPER_LIVENESS_ORACLE_URL"] = self._prior_oracle_env
        self.tmp.cleanup()

    def plant(self, session_id, pid=None, name="synth", **extra):
        """A registry record — the identity half of `--list`. Any live pid works for names.

        ⚠️ **Named by session id, not pid.** Two planted sessions in one case would otherwise
        collide on the same `<pid>.json` and the second would overwrite the first; the reader
        globs `*.json` and keys on the record's own `sessionId`, so the filename is free.
        """
        rec = {"sessionId": session_id, "pid": pid or os.getpid(), "name": name, "status": "busy"}
        rec.update(extra)
        with open(os.path.join(self.registry, "%s.json" % session_id), "w", encoding="utf-8") as fh:
            json.dump(rec, fh)

    def ledger_entry(self, session_id, label="synth worker", **extra):
        """A spawn-ledger row — what makes a session one the `--list` guard covers.

        ⚠️ **A registry record alone is NOT enough since SC11 (2026-10-09).** The guard's
        population is `registry_live ∩ spawn ledger`, so a case that wants the guard to fire
        must plant BOTH halves; planting only the registry half is now the case that must
        NOT fire, which is its own test below.

        ⚠️ **A row on this case's own list, not a file.** The ledger was a directory until
        2026-10-14 and this method wrote `<sid>.json` into it; the reader asks the endpoint
        now, so the row is appended to `self.ledger_rows` and `fixture()` serves it. A case
        that still wrote a file would assert against a ledger the reader never opens — and
        would pass on a guard that saw nothing.
        """
        self.ledger_rows.append(ledger_row(session_id, label, **extra))

    def fixture(self, rows=None, **kwargs):
        """This case's endpoint: the heartbeat rows given, plus the ledger rows planted.

        ⚠️ **One constructor for both stores, deliberately.** The two now share a base URL,
        so a case that built its own `FixtureEndpoint` without `ledger_rows` would point the
        ledger reader at an empty store and read the result as "nobody was ever spawned" —
        the confident-empty-fleet answer this whole guard exists to refuse.
        """
        return FixtureEndpoint(rows, ledger_rows=list(self.ledger_rows), **kwargs)

    def check(self, session_id, endpoint, directory=None):
        # ⚠️ **`--dir` is not optional here since the ABSENT-licence guard (2026-10-12).** The
        # verdict path now reads the identity registry on the one path that would otherwise
        # license ABSENT, so a case omitting `--dir` would read the MACHINE's real registry —
        # the same isolation rule `setUp` states for the other three stores, and the way a real
        # session on this host could flip a fixture's verdict. Defaults to the planted registry,
        # exactly as `listing` / `json_listing` / `coverage` already do.
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            rc = self.m.main(
                ["--check", session_id, "--endpoint", endpoint, "--dir", directory or self.registry]
            )
        return rc, out.getvalue() + err.getvalue()

    def check_streams(self, session_id, endpoint):
        """`check`, but with stdout and stderr kept apart.

        ⚠️ **The split is load-bearing for the malformed cases.** The refusal prints to stderr
        while the `--list` fall-through it replaced printed to **stdout**, so a case that merged
        the two could not tell a roster from a verdict — and `assertNotIn("ABSENT", combined)`
        would pass on a build whose stderr carried exactly the ABSENT it is meant to catch.
        """
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            # `--dir` for the same reason `check` passes it: without it the licence path reads
            # this machine's real registry — present on a workstation, absent on a CI runner,
            # where it reads as unreadable and the verdict becomes UNKNOWN (measured: PR #280's
            # `test` job failed on exactly that while every local run passed).
            rc = self.m.main(["--check", session_id, "--endpoint", endpoint, "--dir", self.registry])
        return rc, out.getvalue(), err.getvalue()

    def listing(self, endpoint, directory=None):
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            rc = self.m.main(
                ["--list", "--endpoint", endpoint, "--dir", directory or self.registry]
            )
        return rc, out.getvalue() + err.getvalue()

    def json_listing(self, endpoint, directory=None):
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            rc = self.m.main(
                ["--list", "--json", "--endpoint", endpoint, "--dir", directory or self.registry]
            )
        return rc, json.loads(out.getvalue())

    def coverage(self, endpoint, directory=None):
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            rc = self.m.main(
                ["--coverage", "--endpoint", endpoint, "--dir", directory or self.registry]
            )
        return rc, out.getvalue() + err.getvalue()

    # ---- the falsifier: prefix and full id agree -------------------------------------

    def test_prefix_and_full_id_return_the_same_verdict(self):
        # The 2026-09-26 near-miss: a prefix read as ABSENT while its session was live. The
        # per-id route 404s on a prefix (it is an exact lookup), so a unique prefix must
        # resolve through the list route to the same verdict the full id gets.
        sid = "3fd529af-1111-2222-3333-444455556666"
        with self.fixture([row(sid)]) as fx:
            full = self.check(sid, fx.url)
            pref = self.check("3fd529af", fx.url)
        self.assertEqual(full[0], LIVE)
        self.assertEqual(pref[0], LIVE)
        self.assertEqual(full[0], pref[0], "prefix verdict must equal full-id verdict")

    def test_absent_id_differs_from_a_resolving_prefix(self):
        # (b) and (c) must NOT agree, or the probe is a constant-return stub.
        # ⚠️ **The non-matching id reads UNKNOWN since 2026-11-17**, not ABSENT: with no registry
        # entry the licence path cannot measure coverage. The case still discriminates — LIVE vs
        # not-LIVE is the property under test, not which non-LIVE verdict it is.
        sid = "3fd529af-1111-2222-3333-444455556666"
        with self.fixture([row(sid)]) as fx:
            self.assertEqual(self.check("3fd529af", fx.url)[0], LIVE)
            self.assertEqual(self.check("deadbeef", fx.url)[0], UNKNOWN)

    def test_prefix_match_is_case_insensitive(self):
        with self.fixture([row("ABCDEF12-1111-2222-3333-444455556666")]) as fx:
            self.assertEqual(self.check("abcdef12", fx.url)[0], LIVE)

    # ---- UNKNOWN vs ABSENT: the dangerous direction -----------------------------------

    def test_a_404_is_absent_not_unknown(self):
        # The store positively reporting it holds no such session — a READABLE endpoint that
        # licenses ABSENT.
        # ⚠️ The probe must be a WELL-FORMED id (lowercase alphanumerics). A non-id string is now
        # refused as malformed before any verdict, so it can no longer stand in for "an id that
        # matches nothing" — keeping those two apart is the point of the shape guard.
        #
        # ⚠️ **Updated 2026-11-17: a 404 alone no longer licenses ABSENT.** The identity
        # registry must also hold the session and compute it as dead (`alive: False`), because a
        # 404 for a session the registry has not written yet is the startup shape that read
        # ABSENT for four live workers — see
        # `test_a_404_with_no_registry_entry_is_unknown_not_absent` below. This case now plants
        # that dead entry, which is SC4's guard: the fix must not swallow the genuinely-dead case
        # into UNKNOWN, or a reaper loses the one verdict that lets it reclaim a dead session.
        sid = "doesnotexist"
        self.plant(sid, pid=DEAD_PID)
        with self.fixture([]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, ABSENT)
        self.assertIn("ABSENT", out)

    def test_a_404_with_no_registry_entry_is_unknown_not_absent(self):
        """The startup shape: a fresh spawn the identity registry has not written yet.

        ⚠️ **Measured 2026-11-17, and it is the cheapest reproduction of this defect.** A
        headless worker spawned at 11:13:24 (`99659e2d-cea3-4375-906c-73403f8fe2bc`, pid 39507)
        probed ABSENT while `pgrep` showed the process running and `~/.claude/sessions/` held no
        file for it yet. `_absent_licensed` read an empty match set, so `non_dead` was empty, the
        `if non_dead:` guard was skipped, and the function fell through to `return ABSENT`.

        ⚠️ **The assertion must not mention a pid.** `--check` has no process probe at all — its
        only liveness source is the identity registry — so a clause about "whose pid is alive"
        asserts identically whether the process exists or not. The pid is the harness's
        corroboration in the live probe, never this test's input.

        ⚠️ **This is the opposite population from `test_a_404_is_absent_not_unknown`.** A
        registry-live session reaches the `non_dead` guard and already answers UNKNOWN with
        `cause: expired`; a test over that shape passes on the unfixed build and proves nothing.
        The failing shape is *no entry at all*.
        """
        sid = "99659e2d-cea3-4375-906c-73403f8fe2bc"
        with self.fixture([]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out)

    def test_no_registry_entry_and_a_stale_not_live_heartbeat_is_absent(self):
        """The exited shape: Claude Code deleted the registry entry on exit.

        ⚠️ **Measured 2026-11-17 after #952:** every exited worker has no registry entry and
        read UNKNOWN forever, so 21 of 21 flagged rows with a recorded session read
        `degraded`, none `resume`. The endpoint still holds the record, `live: false` with an
        age past its window — the one thing a just-spawned session cannot have.
        """
        sid = "4b8275b0-1111-2222-3333-444455556666"
        with self.fixture([row(sid, live=False, age_seconds=24646)]) as fx:
            rc, out = self.check(sid, fx.url)
            rc_prefix, _ = self.check("4b8275b0", fx.url)
        self.assertEqual(rc, ABSENT)
        self.assertIn("ABSENT", out)
        self.assertEqual(rc_prefix, ABSENT)

    def test_no_registry_entry_and_no_heartbeat_record_is_unknown(self):
        # A session spawned moments ago may have written neither yet: the 404 stays UNKNOWN.
        sid = "99659e2d-cea3-4375-906c-73403f8fe2bc"
        with self.fixture([]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out)

    def test_no_registry_entry_no_heartbeat_row_and_an_idle_transcript_is_absent(self):
        # The expired-row shape: the endpoint dropped the row after its retention window, so the
        # stale-row rule cannot fire. A transcript idle past the threshold disproves "spawned
        # moments ago". Both the 404 shape and the all-null 200 shape are the same fact.
        sid = "fe0f08d3-bef2-464d-b179-44df6ca7e7ea"
        self.transcript(sid, 7 * 24 * 3600)
        with self.fixture([]) as fx:
            rc, out = self.check(sid, fx.url)
            rc_prefix, _ = self.check("fe0f08d3", fx.url)
        self.assertEqual(rc, ABSENT)
        self.assertIn("transcript idle for 10080 minutes", out)
        self.assertIn("no heartbeat row", out)
        self.assertEqual(rc_prefix, ABSENT)
        with self.fixture([row(sid, live=None, age_seconds=None)]) as fx:
            rc_null, out_null = self.check(sid, fx.url)
        self.assertEqual(rc_null, ABSENT)
        self.assertIn("transcript idle", out_null)

    def test_the_newest_of_several_transcripts_decides(self):
        sid = "fe0f08d3-bef2-464d-b179-44df6ca7e7ea"
        self.transcript(sid, 7 * 24 * 3600, project="-old")
        self.transcript(sid, 30, project="-new")
        with self.fixture([]) as fx:
            rc, _ = self.check(sid, fx.url)
        self.assertEqual(rc, UNKNOWN)

    def test_a_fresh_transcript_keeps_unknown(self):
        sid = "fe0f08d3-bef2-464d-b179-44df6ca7e7ea"
        self.transcript(sid, 60)
        with self.fixture([]) as fx:
            rc, _ = self.check(sid, fx.url)
        self.assertEqual(rc, UNKNOWN)

    def test_no_transcript_keeps_unknown(self):
        sid = "fe0f08d3-bef2-464d-b179-44df6ca7e7ea"
        with self.fixture([]) as fx:
            rc, _ = self.check(sid, fx.url)
        self.assertEqual(rc, UNKNOWN)

    def test_an_unreachable_or_erroring_endpoint_keeps_unknown_despite_an_idle_transcript(self):
        sid = "fe0f08d3-bef2-464d-b179-44df6ca7e7ea"
        self.transcript(sid, 7 * 24 * 3600)
        rc_dead, _ = self.check(sid, dead_url())
        self.assertEqual(rc_dead, UNKNOWN)
        with self.fixture([], list_status=500) as fx:
            rc_err, _ = self.check(sid, fx.url)
        self.assertEqual(rc_err, UNKNOWN)

    def test_a_registry_entry_keeps_unknown_despite_an_idle_transcript(self):
        # Unchanged behaviour: a non-dead registry entry means the session may be live.
        sid = "fe0f08d3-bef2-464d-b179-44df6ca7e7ea"
        self.plant(sid)
        self.transcript(sid, 7 * 24 * 3600)
        with self.fixture([]) as fx:
            rc, _ = self.check(sid, fx.url)
        self.assertEqual(rc, UNKNOWN)

    def test_no_registry_entry_and_a_fresh_heartbeat_is_not_absent(self):
        # A fresh record is `live: true` — the session is stamping, so it is LIVE, never ABSENT.
        sid = "f4e5b1e0-1111-2222-3333-444455556666"
        with self.fixture([row(sid, live=True, age_seconds=3)]) as fx:
            rc, _ = self.check(sid, fx.url)
        self.assertNotEqual(rc, ABSENT)
        self.assertEqual(rc, LIVE)

    def test_a_live_heartbeat_with_no_registry_entry_is_marked_unregistered(self):
        # The unaddressable shape: alive and stamping, but no identity-registry entry — so every
        # registry-keyed verb (`restart-precheck`, `close-worker`, `send_agent_message`) refuses
        # it with `unknown-session-id` while this reader answers LIVE. The marker is what lets a
        # caller see the split instead of having to join the two sources itself.
        sid = "b7c8d9e0-1111-2222-3333-444455556666"
        with self.fixture([row(sid, live=True, age_seconds=3)]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, LIVE)
        self.assertIn("UNREGISTERED", out)

    def test_a_live_heartbeat_with_a_registry_entry_is_not_marked_unregistered(self):
        # The positive control: a registered live session must not carry the marker, or the
        # marker would fire on the whole fleet and stop distinguishing anything.
        sid = "c8d9e0f1-1111-2222-3333-444455556666"
        self.plant(sid)
        with self.fixture([row(sid, live=True, age_seconds=3)]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, LIVE)
        self.assertNotIn("UNREGISTERED", out)

    def test_a_not_live_row_without_a_measurable_age_stays_unknown(self):
        # `live: false` with no usable `age_seconds` does not prove how long it has been quiet.
        sid = "a9e0a9e0-1111-2222-3333-444455556666"
        for age in (None, "soon", True, 0):
            with self.fixture([row(sid, live=False, age_seconds=age)]) as fx:
                rc, _ = self.check(sid, fx.url)
            self.assertEqual(rc, UNKNOWN, repr(age))

    def test_unreachable_endpoint_is_unknown_not_absent(self):
        # The SC4 direction. A dead socket means the probe could not run, and folding that into
        # "not live" is permission to resume onto a live conversation.
        rc, out = self.check("3fd529af", dead_url())
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out)

    def test_an_unreachable_endpoint_names_the_cause_and_elapsed_ms(self):
        # ⚠️ UNKNOWN was the whole answer until 2026-10-19, so a refused socket, a timeout and an
        # unparseable body were indistinguishable. The refusal now names the cause — the operator
        # reads this line, and the next occurrence has to be diagnosable from it.
        rc, out = self.check("3fd529af", dead_url())
        self.assertEqual(rc, UNKNOWN)
        self.assertRegex(out, r"session-heartbeat endpoint unreachable at .* after \d+ ms \(ECONNREFUSED")

    def test_a_slow_endpoint_is_logged_as_a_timeout_with_elapsed_ms(self):
        # ⚠️ The timeout is raised through a patched `urlopen`, NOT a real slow stub. A real
        # 0.2 s socket timeout against a 1 s stub was observed returning the body on a loaded
        # host — the case then passes or fails by machine load, which is the same class of
        # flakiness the fixture isolation exists to remove. The real socket timeout is exercised
        # by the manual forced-failure run against an 8 s stub (`# Progress`, 5019 ms).
        messages = []
        err = io.StringIO()
        with mock.patch.object(
            self.m.urllib.request, "urlopen", side_effect=socket.timeout("timed out")
        ):
            with redirect_stderr(err):
                rows = self.m.read_endpoint("http://fixture.invalid", on_failure=messages.append)
        self.assertIsNone(rows)
        self.assertRegex(err.getvalue(), r"session-heartbeat read failed after \d+ ms: timeout")
        # ⚠️ TWO lines now: the first attempt is retried, so it carries the "retrying" marker, and
        # the second is the outcome. Both reach the observer, so a caller collecting the cause sees
        # the recovery attempt and the final failure rather than only one of them.
        self.assertEqual(len(messages), 2, "the observer must receive every logged line")
        self.assertIn("retrying", messages[0])
        self.assertNotIn("retrying", messages[1])

    def test_an_unparseable_body_is_logged_as_unparseable(self):
        with self.fixture([], list_raw="<html>not json</html>") as fx:
            err = io.StringIO()
            with redirect_stderr(err):
                rows = self.m.read_endpoint(fx.url)
        self.assertIsNone(rows)
        self.assertRegex(err.getvalue(), r"unparseable body")

    def test_a_non_200_is_logged_with_its_status(self):
        with self.fixture([], list_status=500) as fx:
            err = io.StringIO()
            with redirect_stderr(err):
                rows = self.m.read_endpoint(fx.url)
        self.assertIsNone(rows)
        self.assertRegex(err.getvalue(), r"HTTP 500")

    def test_a_read_that_fails_once_succeeds_on_the_retry(self):
        # The failure this covers is intermittent — the same `--count` returned UNKNOWN at 21:49
        # and succeeded 20/20 at 22:07. A recovered read must return rows, and the first attempt
        # must leave a "retrying" line so a reader can tell a recovery from a clean read.
        rows = [row("aaaaaaaa-0000-0000-0000-000000000001")]
        calls = []

        def flaky(url, timeout=None):
            calls.append(url)
            if len(calls) == 1:
                raise socket.timeout("timed out")
            return 200, rows

        err = io.StringIO()
        with mock.patch.object(self.m, "_get_json", side_effect=flaky):
            with redirect_stderr(err):
                payload = self.m.read_endpoint("http://fixture.invalid")
        self.assertEqual(payload, rows)
        self.assertEqual(len(calls), 2)
        self.assertRegex(err.getvalue(), r"timeout .*\(attempt 1 of 2, retrying\)")

    def test_two_failed_attempts_still_answer_none(self):
        # ⚠️ The retry must not weaken the refusal: a genuinely unreadable store still answers
        # None, and the last line is the failure — never a "retrying" line with no outcome.
        err = io.StringIO()
        with mock.patch.object(self.m, "_get_json", side_effect=socket.timeout("timed out")):
            with redirect_stderr(err):
                payload = self.m.read_endpoint("http://fixture.invalid")
        self.assertIsNone(payload)
        lines = [line for line in err.getvalue().splitlines() if line.strip()]
        self.assertEqual(len(lines), 2)
        self.assertIn("retrying", lines[0])
        # The LAST line is the outcome: a failure, never a "retrying" with nothing after it.
        self.assertIn("session-heartbeat read failed after", lines[-1])
        self.assertNotIn("retrying", lines[-1])

    def test_the_timeout_is_fifteen_seconds(self):
        self.assertEqual(self.m._HTTP_TIMEOUT, 15)

    def test_a_non_200_non_404_status_is_unknown_not_absent(self):
        # A 500 from the list route (reached when the per-id route answered 404) is not the
        # store saying "gone" — it is the store failing, which is UNKNOWN.
        with self.fixture([], list_status=500) as fx:
            rc, out = self.check("3fd529af", fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out)

    def test_a_stale_row_is_absent_not_live(self):
        # A row the store holds but marks not live — positively reported, so ABSENT is licensed.
        # ⚠️ **Since 2026-11-17 the registry must also hold the session and compute it dead.**
        # The row alone is not the licence; see `_absent_licensed` and the startup-shape case.
        sid = "57a1e111-1111-2222-3333-444455556666"
        self.plant(sid, pid=DEAD_PID)
        with self.fixture([row(sid, live=False)]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, ABSENT)
        self.assertIn("ABSENT", out)

    # ---- the malformed argument: a value that could not name a session is never a verdict ---

    def test_a_multi_id_blob_is_malformed_not_absent(self):
        # The incident this guard exists for. A shell loop expanded a newline-separated id string
        # unquoted; under zsh that is not word-split, so the whole blob arrived as ONE argument
        # and the probe answered ABSENT — the one verdict that authorises a resume onto a session
        # that is already running. No endpoint is needed: the refusal precedes every HTTP read.
        rc, out, err = self.check_streams("abc12345\nabc12345", dead_url())
        self.assertEqual(rc, MALFORMED)
        self.assertIn("malformed", err)
        self.assertNotIn("ABSENT", out)
        self.assertNotIn("ABSENT", err)

    def test_a_non_id_string_is_malformed(self):
        # ⚠️ The clause a whitespace-only guard would miss: this value carries no whitespace at
        # all, so only the hyphen-position rule rejects it. Without this case, a guard that
        # tested `" " in arg or "\n" in arg` would tick every other malformed probe while this
        # one still read ABSENT/exit 1.
        rc, out, err = self.check_streams("not-an-id-at-all", dead_url())
        self.assertEqual(rc, MALFORMED)
        self.assertNotIn("ABSENT", out + err)

    def test_a_whitespace_only_argument_is_malformed_not_empty(self):
        # ⚠️ Deliberately NOT the empty case below. `_check` strips before its own emptiness
        # test, so an implementation that stripped first would fold the two together and answer
        # UNKNOWN — which is exactly why the guard runs on the RAW argument.
        rc, out, err = self.check_streams("   ", dead_url())
        self.assertEqual(rc, MALFORMED)
        self.assertNotIn("ABSENT", out + err)

    def test_an_argument_with_internal_whitespace_is_malformed(self):
        rc, _, err = self.check_streams("abc 12345", dead_url())
        self.assertEqual(rc, MALFORMED)
        self.assertNotIn("ABSENT", err)

    def test_an_overlong_argument_is_malformed(self):
        # The ≤36 cap is part of the rule; without this case a guard that drops it still passes.
        rc, _, err = self.check_streams("a" * 37, dead_url())
        self.assertEqual(rc, MALFORMED)
        self.assertNotIn("ABSENT", err)

    def test_an_empty_argument_is_unknown_and_prints_no_roster(self):
        # ⚠️ The falsy-guard half of the fix. `if args.check:` sent `""` past the branch and into
        # the `--list` fall-through, so an empty argument silently changed the command's MODE and
        # a caller reading the roster as a verdict saw a non-empty result.
        with self.fixture([row("3fd529af-1111-2222-3333-444455556666")]) as fx:
            rc, out, err = self.check_streams("", fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("no session id given", err)
        self.assertEqual(out, "", "an empty id must not fall through to the listing")

    def test_a_well_formed_non_matching_id_is_not_malformed(self):
        # The unchanged control, restated for the 2026-11-17 rule: the shape guard rejects
        # non-ids, never ids that simply match nothing — a well-formed id reaches the verdict
        # path. ⚠️ **The verdict there is now UNKNOWN**, not ABSENT: with no registry entry the
        # coverage precondition cannot be measured. The property this case still pins is the
        # LAYER — `MALFORMED` (exit 4) would mean the argument was rejected before any verdict.
        with self.fixture([]) as fx:
            rc, out, err = self.check_streams("zzzzzzzz", fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("holds no entry for zzzzzzzz", err)
        self.assertEqual(out, "")

    def test_the_ambiguous_recovery_prefix_is_not_malformed(self):
        # ⚠️ **The regression guard for the tightening direction.** `_check` answers a collision
        # with `AMBIGUOUS — … pass a longer id: <m[:12]>`, so a 12-char prefix of a HYPHENATED id
        # — which carries a hyphen at offset 8 — is the instrument's own recovery input. A rule
        # demanding exactly 8 characters would refuse the instruction it had just printed, and
        # would narrow `prefix matching` that the verdict machinery is documented to leave alone.
        sid = "3fd529af-1111-2222-3333-444455556666"
        with self.fixture([row(sid)]) as fx:
            rc, _, _ = self.check_streams("3fd529af-111", fx.url)
        self.assertNotEqual(rc, MALFORMED)
        self.assertEqual(rc, LIVE)

    def test_a_longer_prefix_of_a_real_id_is_not_malformed(self):
        # Any prefix length resolves, not only 8 and not only the UUID's own separators.
        sid = "3fd529af-1111-2222-3333-444455556666"
        with self.fixture([row(sid)]) as fx:
            rc, _, _ = self.check_streams("3fd529af-1111-2222", fx.url)
        self.assertEqual(rc, LIVE)

    def test_an_uppercase_id_is_not_malformed(self):
        # `_check` folds case, so the guard must fold too — a literal-lowercase rule would turn
        # an id that resolves today into an input error.
        sid = "abcdef12-1111-2222-3333-444455556666"
        with self.fixture([row(sid)]) as fx:
            rc, _, _ = self.check_streams("ABCDEF12", fx.url)
        self.assertEqual(rc, LIVE)

    def test_a_list_is_unaffected_by_the_guard(self):
        # The branch the empty case used to fall through to still works when it is ASKED for.
        sid = "3fd529af-1111-2222-3333-444455556666"
        with self.fixture([row(sid)]) as fx:
            rc, out = self.listing(fx.url)
        self.assertEqual(rc, LIVE)
        self.assertIn("3fd529af", out)

    def test_a_row_without_a_live_flag_is_unknown(self):
        # The store always sends `live`; a row that carries something else is a store this
        # reader does not understand, and "I do not understand this row" is never ABSENT.
        sid = "n0f1a600-1111-2222-3333-444455556666"
        bad = row(sid)
        bad["live"] = None
        with self.fixture([bad]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("no usable `live` flag", out)

    def test_a_row_with_a_non_string_session_id_is_unknown(self):
        # `by_id` keys on `r["session_id"]` and then calls `.lower()` on it; a non-string id
        # raises `AttributeError`, which without a guard escapes `check()` as exit 1 = ABSENT.
        # The row cannot be compared against the (string) argument, so the answer is UNKNOWN —
        # the same "a store this reader does not understand" rule the non-boolean `live` gets.
        bad = row("12345678-1111-2222-3333-444455556666")
        bad["session_id"] = 12345678
        with self.fixture([bad]) as fx:
            rc, out = self.check("12345678", fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out)

    def test_an_unexpected_exception_is_unknown_not_a_crash(self):
        # The blanket guard on `check()`: an exception `_check` does not itself anticipate (a
        # RuntimeError from the HTTP layer, say — not the `OSError`/`ValueError` it catches) must
        # become UNKNOWN. An uncaught traceback would exit 1, this file's ABSENT code, i.e.
        # permission to resume onto a live conversation.
        def boom(*_a, **_k):
            raise RuntimeError("boom")

        real = self.m._get_json
        self.m._get_json = boom
        try:
            rc, out = self.check("3fd529af", "http://127.0.0.1:1")
        finally:
            self.m._get_json = real
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out)

    # ---- ambiguity ---------------------------------------------------------------------

    def colliding_pair(self):
        """Two sessions sharing an 8-char prefix."""
        return [
            row("abc12345-1111-2222-3333-444455556666"),
            row("abc12345-9999-8888-7777-666655554444"),
        ]

    def test_ambiguous_prefix_refuses_rather_than_guesses(self):
        with self.fixture(self.colliding_pair()) as fx:
            rc, out = self.check("abc12345", fx.url)
        self.assertEqual(rc, AMBIGUOUS)
        self.assertIn("pass a longer id", out)

    def test_ambiguous_candidates_are_distinguishable(self):
        # Echoing 8 chars back hands the caller two identical strings and no way to choose.
        with self.fixture(self.colliding_pair()) as fx:
            _, out = self.check("abc12345", fx.url)
        self.assertIn("abc12345-111", out)
        self.assertIn("abc12345-999", out)

    def test_a_longer_prefix_disambiguates(self):
        with self.fixture(self.colliding_pair()) as fx:
            self.assertEqual(self.check("abc12345-1111", fx.url)[0], LIVE)
            self.assertEqual(self.check("abc12345-9999", fx.url)[0], LIVE)

    # ---- the cluster reachability marker (the dropped safety signal) --------------------

    def test_a_not_live_cluster_row_with_a_stale_marker_is_unknown(self):
        # The regression this guards: the row's `state` is the session's ACTIVITY, never whether
        # the cluster was reachable, so the cluster-unreachable fact survives only in the LOCAL
        # marker. A missing marker is stale, and a stale marker means the mirror could not read
        # the cluster — so this row may be a worker alive behind a network fault, and ABSENT
        # would authorise a resume onto it.
        sid = "c1u57e00-1111-2222-3333-444455556666"
        with self.fixture([row(sid, live=False, source="cluster")]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out)

    def test_a_not_live_cluster_row_with_a_fresh_marker_is_absent(self):
        # A fresh marker means the mirror DID read the cluster, so the staleness is the ordinary
        # death case and ABSENT is licensed — once the registry also holds the session dead.
        open(os.path.join(self.heartbeat, "_cluster-reachability.json"), "w").close()
        sid = "c1u57e00-1111-2222-3333-444455556666"
        self.plant(sid, pid=DEAD_PID)
        with self.fixture([row(sid, live=False, source="cluster")]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, ABSENT)
        self.assertIn("ABSENT", out)

    def test_a_not_live_non_cluster_row_is_absent_even_with_a_stale_marker(self):
        # The marker is consulted ONLY for a cluster row: a local stale row keeps its ABSENT,
        # once the registry also holds the session dead.
        sid = "10ca1500-1111-2222-3333-444455556666"
        self.plant(sid, pid=DEAD_PID)
        with self.fixture([row(sid, live=False, source="mcp-timer")]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, ABSENT)
        self.assertIn("ABSENT", out)

    def test_a_live_cluster_row_is_live(self):
        # The marker governs only the not-live arm — a live cluster row is LIVE regardless.
        sid = "11vec1u5-1111-2222-3333-444455556666"
        with self.fixture([row(sid, source="cluster")]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, LIVE)

    def test_an_unimportable_live_workers_is_unknown_not_absent(self):
        # `_live_workers()` exec_module's the sibling with no guard, and this runs ON the
        # ABSENT-licensing path (a not-live `source: cluster` row). A missing or unparseable
        # `live-workers.py` must therefore answer UNKNOWN: an escape here is exit 1 = ABSENT,
        # i.e. permission to resume onto a cluster worker that may be alive behind a fault.
        mod = load_from(self.tmp.name)  # the copy sits alone: no sibling live-workers.py
        sid = "c1u57e00-1111-2222-3333-444455556666"
        with self.fixture([row(sid, live=False, source="cluster")]) as fx:
            out, err = io.StringIO(), io.StringIO()
            with redirect_stdout(out), redirect_stderr(err):
                rc = mod.main(["--check", sid, "--endpoint", fx.url])
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out.getvalue() + err.getvalue())

    # ---- the id is an argument, and the per-id URL is where it is interpolated -----------

    def test_a_hostile_id_never_reaches_the_wire_raw(self):
        # `quote(sid, safe="")` is the only thing between a hostile argument and a path traversal
        # or a query injection on the per-id route. Pin it: none of `../`, `?`, `%2f` may survive
        # unescaped into a URL the probe builds.
        #
        # ⚠️ **Two layers, and the case asserts both.** `main()`'s shape guard refuses these at
        # the argument boundary, so they can no longer reach the wire *through `main()`* — but
        # the encoding guarantee belongs to `_check` and must still hold for any other caller,
        # so it is pinned where it lives rather than inferred from the guard. Asserting only the
        # refusal would retire this coverage silently; asserting only `_check` would miss that
        # the boundary now rejects them.
        seen = []
        real = self.m._get_json

        def spy(url, timeout=None):
            seen.append(url)
            return real(url, timeout)

        self.m._get_json = spy
        try:
            with self.fixture([]) as fx:
                for hostile in ("../etc/passwd", "abc?live=true", "abc%2fdef"):
                    # Layer 1 — the argument boundary refuses it, and never as a verdict.
                    rc_main, _, err = self.check_streams(hostile, fx.url)
                    self.assertEqual(rc_main, MALFORMED, hostile)
                    self.assertNotIn("ABSENT", err)
                    # Layer 2 — reached directly, `_check` still encodes it.
                    # ⚠️ **UNKNOWN, not ABSENT, since 2026-11-17** — the encoding guarantee is
                    # the property here, and a hostile id matches no registry entry.
                    rc, _, _ = self.m._check(hostile, fx.url, registry_dir=self.registry)
                    self.assertEqual(rc, UNKNOWN, hostile)
        finally:
            self.m._get_json = real
        self.assertTrue(seen)
        for url in seen:
            self.assertNotIn("../", url)
            self.assertNotIn("?", url)
            self.assertNotIn("%2f", url)

    # ---- --list ------------------------------------------------------------------------

    def test_list_carries_every_registry_live_session_and_marks_the_unstamped(self):
        # ⚠️ **Both registry-live sessions are listed; the one the endpoint holds no `live: true`
        # row for is DEGRADED rather than dropped.** Dropping it is the 2026-09-18 duplicate-spawn
        # shape (`commands/open.md` Step 2C matches a roster row against exactly this output), and
        # refusing the whole list is the 2026-10-18 outage this change removes.
        self.plant("aaaa1111-1111-2222-3333-444455556666", name="Alive")
        self.plant("bbbb2222-1111-2222-3333-444455556666", name="Dead")
        rows = [
            row("aaaa1111-1111-2222-3333-444455556666"),
            row("bbbb2222-1111-2222-3333-444455556666", live=False),
        ]
        with self.fixture(rows) as fx:
            rc, out = self.listing(fx.url)
        self.assertEqual(rc, LIVE)
        self.assertIn("Alive", out)
        self.assertIn("Dead", out)
        self.assertIn("DEGRADED", out)

    def test_list_prints_the_counts_summary(self):
        """The `rows=<n> registry_live=<n> degraded=<n>` line the acceptance criterion reads.

        It is what makes the criterion mechanical: `rows` must equal `registry_live` (a smaller
        `rows` means a session was DROPPED rather than marked), and `degraded` must be non-zero
        exactly when a registry-live session holds no `live: true` row — so a fix that emits
        plain rows with no marker reads `degraded=0` and fails.
        """
        self.plant("aaaa1111-1111-2222-3333-444455556666")
        self.plant("bbbb2222-1111-2222-3333-444455556666")
        with self.fixture([row("aaaa1111-1111-2222-3333-444455556666")]) as fx:
            rc, out = self.listing(fx.url)
        self.assertEqual(rc, LIVE)
        self.assertIn("rows=2 registry_live=2 degraded=1", out)

    def test_list_includes_a_row_with_no_identity_entry(self):
        # A headless or cluster worker holds a heartbeat row and no registry entry; it must
        # still appear, with an empty name rather than being dropped.
        sid = "11571e57-1111-2222-3333-444455556666"
        with self.fixture([row(sid)]) as fx:
            rc, out = self.listing(fx.url)
        self.assertEqual(rc, LIVE)
        self.assertIn(sid, out)

    def test_list_on_an_unreachable_endpoint_degrades_instead_of_refusing(self):
        # ⚠️ **The union's list half, and the 2026-11-18 outage it removes.** An unreadable
        # endpoint used to make this exit 2, so a single local process restarting blanked every
        # caller: measured that day, `--list --json` exited 2 with `ECONNREFUSED` for ~70 minutes
        # and 15 of 25 flagged rows could not be opened — while the identity registry sat
        # readable on disk the whole time.
        #
        # ⚠️ **Every row is `degraded: true`, and that is the price of exiting 0.** A
        # registry-built list structurally omits cluster and a2a sessions, so
        # `commands/open.md` Step 2C must stop on a degraded row rather than fall through to its
        # spawn branch. A fix that exits 0 with plain rows re-opens the duplicate-spawn hazard
        # and fails this case.
        sid = "aaaa1111-1111-2222-3333-444455556666"
        self.plant(sid)
        rc, rows = self.json_listing(dead_url())
        self.assertEqual(rc, LIVE)
        by_id = {r["sessionId"]: r for r in rows}
        self.assertIn(sid, by_id)
        self.assertTrue(by_id[sid]["degraded"])

    def test_list_on_an_unreachable_endpoint_with_no_sessions_is_unknown(self):
        """An EMPTY degraded list must not read as an empty fleet.

        `[]` with exit 0 is the one shape carrying no `degraded` row for `commands/open.md`
        Step 2B/2C to key on, so it would be read as "none is running now" and fall through to
        a spawn — the duplicate-spawn hazard, on exactly the restarted machine where the
        registry has not been written yet. "I could not measure" is UNKNOWN, never a zero.
        """
        prior = self.m._headless_live_ids
        self.m._headless_live_ids = lambda: set()
        try:
            rc, out = self.listing(dead_url())
        finally:
            self.m._headless_live_ids = prior
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out)

    def test_a_dead_registry_row_is_not_absent_when_a_headless_stamp_is_live(self):
        """The two fallback channels are unioned BEFORE a verdict, not consulted in order.

        A live headless stamp is the endpoint-down substitute for a heartbeat row, so a dead
        registry row must not answer ABSENT while that stamp sits unread — ABSENT is the one
        verdict that authorises a resume.
        """
        sid = "9c0ffee4-1111-2222-3333-444455556666"

        class _RegistryHoldsItDead:
            @staticmethod
            def read_registry(directory=None):
                return {sid: {"alive": False, "pid": 1234}}

        prior_id, prior_headless = self.m._IDENTITY, self.m._headless_live_ids
        self.m._IDENTITY = _RegistryHoldsItDead()
        self.m._headless_live_ids = lambda: {sid}
        try:
            rc, out = self.check(sid, dead_url())
        finally:
            self.m._IDENTITY, self.m._headless_live_ids = prior_id, prior_headless
        self.assertEqual(rc, LIVE)
        self.assertIn("headless", out)

    def test_check_on_an_unreachable_endpoint_reads_live_from_the_registry(self):
        # ⚠️ **SC1(b).** With the endpoint stopped, a session whose registry pid is running must
        # still answer LIVE — that is the whole population the fleet lost during the outage.
        sid = "9c0ffee1-1111-2222-3333-444455556666"

        class _RegistryHoldsItLive:
            @staticmethod
            def read_registry(directory=None):
                return {sid: {"alive": True, "pid": 1234}}

        prior = self.m._IDENTITY
        self.m._IDENTITY = _RegistryHoldsItLive()
        try:
            rc, out = self.check(sid, dead_url())
        finally:
            self.m._IDENTITY = prior
        self.assertEqual(rc, LIVE)
        self.assertIn("identity registry", out)

    def test_check_on_an_unreachable_endpoint_reads_absent_only_from_a_dead_entry(self):
        # ⚠️ **The one cell that may license ABSENT with the endpoint down.** The registry HOLDS
        # an entry and computes death — the same predicate that licenses ABSENT at the end of
        # `_absent_licensed`. A missing entry may NOT license it (the case below).
        sid = "9c0ffee2-1111-2222-3333-444455556666"

        class _RegistryHoldsItDead:
            @staticmethod
            def read_registry(directory=None):
                return {sid: {"alive": False, "pid": 1234}}

        prior = self.m._IDENTITY
        self.m._IDENTITY = _RegistryHoldsItDead()
        try:
            rc, out = self.check(sid, dead_url())
        finally:
            self.m._IDENTITY = prior
        self.assertEqual(rc, ABSENT)
        self.assertIn("pid gone", out)

    def test_check_on_an_unreachable_endpoint_is_unknown_for_an_unprovable_pid(self):
        # ⚠️ **`alive is None` is "cannot tell", never death.** With the endpoint down there is no
        # second channel to break the tie, so the answer stays UNKNOWN — the direction that
        # withholds a resume. This is the `plant()` shape: a record with no usable `procStart`.
        sid = "9c0ffee3-1111-2222-3333-444455556666"
        self.plant(sid)
        rc, out = self.check(sid, dead_url())
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("cannot prove", out)

    def test_list_on_an_unreadable_registry_is_unknown(self):
        # The names half is load-bearing: a names-less list makes `/supervisor:open`'s
        # topic->manager join match nothing and spawn a SECOND manager onto a live topic.
        with self.fixture([row("aaaa1111-1111-2222-3333-444455556666")]) as fx:
            rc, out = self.listing(fx.url, directory=os.path.join(self.tmp.name, "does-not-exist"))
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out)

    def test_empty_endpoint_still_lists_a_registry_live_session_as_degraded(self):
        # A partial rollout: the endpoint holds no live row while the registry still lists a live
        # session. The list must not read as a confident empty fleet — `commands/open.md` Step 2C
        # reads this call to decide whether to open a session — but it must not refuse either:
        # the session is carried with `degraded: true`, so Step 2C still sees it.
        self.plant("aaaa1111-1111-2222-3333-444455556666")
        self.ledger_entry("aaaa1111-1111-2222-3333-444455556666")
        with self.fixture([]) as fx:
            rc, rows = self.json_listing(fx.url)
        self.assertEqual(rc, LIVE)
        self.assertEqual([r["sessionId"] for r in rows],
                         ["aaaa1111-1111-2222-3333-444455556666"])
        self.assertTrue(rows[0]["degraded"])

    def test_empty_list_is_live_when_the_fleet_is_genuinely_idle(self):
        # Endpoint empty AND registry empty: coverage is complete, so the empty list is honest.
        with self.fixture([]) as fx:
            rc, rows = self.json_listing(fx.url)
        self.assertEqual(rc, LIVE)
        self.assertEqual(rows, [])

    def test_non_empty_list_degrades_the_unstamped_session(self):
        # The dangerous half of the same case, and the one that used to slip through: the
        # endpoint holds a live row, so the list is NON-empty and was handed back as complete
        # while a registry-live session with no live row was silently dropped. `commands/open.md`
        # Step 2C matches `<topic> Manager` against `name`/`formerNames` from exactly this
        # output and spawns on no match, so the omission is a SECOND manager onto a live topic.
        # A non-empty list is a positive claim about the whole fleet, so it pays the same
        # coverage precondition the empty one pays.
        self.plant("aaaa1111-1111-2222-3333-444455556666")
        self.plant("bbbb2222-1111-2222-3333-444455556666")
        self.ledger_entry("aaaa1111-1111-2222-3333-444455556666")
        self.ledger_entry("bbbb2222-1111-2222-3333-444455556666")
        with self.fixture([row("aaaa1111-1111-2222-3333-444455556666")]) as fx:
            rc, rows = self.json_listing(fx.url)
        self.assertEqual(rc, LIVE)
        by_id = {r["sessionId"]: r for r in rows}
        self.assertFalse(by_id["aaaa1111-1111-2222-3333-444455556666"]["degraded"])
        self.assertTrue(by_id["bbbb2222-1111-2222-3333-444455556666"]["degraded"])

    def test_a_registry_live_session_outside_the_ledger_is_listed_and_degraded(self):
        """SC11's narrowing — the reason the guard was realigned on 2026-10-09.

        A manager, a bot and the operator's own sessions are registry-live and hold **no
        ledger record**, because they were not opened by the supervisor and never load the
        plugin that stamps. Measured live before the narrowing: `unstamped=11 registry_live=27`,
        with 9 of the 11 in exactly this class — so the guard refused on sessions that cannot
        stamp by construction, and `approved-not-started.py` rendered `unknown` behind it.
        Here the registry-live session with no row and no ledger record must NOT withhold the
        list; the live one is served.
        """
        sid = "aaaa1111-1111-2222-3333-444455556666"
        other = "bbbb2222-1111-2222-3333-444455556666"
        self.plant(other, name="Fleet Manager")
        with self.fixture([row(sid)]) as fx:
            rc, rows = self.json_listing(fx.url)
        self.assertEqual(rc, LIVE)
        by_id = {r["sessionId"]: r for r in rows}
        self.assertEqual(sorted(by_id), sorted([sid, other]))
        self.assertFalse(by_id[sid]["degraded"])
        self.assertTrue(by_id[other]["degraded"])

    def test_a_ledger_worker_with_no_row_is_degraded_not_withheld(self):
        """The guard's finding rides ON the row instead of refusing the whole list.

        A ledger record plus a live registry entry plus no endpoint row is precisely the rollout
        gap the guard exists for — so it must still be visible. It is visible as `degraded: true`
        rather than by withholding every other session: measured live 2026-10-18, refusing the
        list on twelve stale-plugin sessions left the fleet unlistable AND blocked
        `plugin-version-census`, the one tool that names them.
        """
        sid = "aaaa1111-1111-2222-3333-444455556666"
        self.plant(sid, name="Stamping Worker")
        self.ledger_entry(sid)
        with self.fixture([]) as fx:
            rc, rows = self.json_listing(fx.url)
        self.assertEqual(rc, LIVE)
        self.assertEqual([r["sessionId"] for r in rows], [sid])
        self.assertTrue(rows[0]["degraded"])

    def test_an_unreadable_ledger_is_unknown_not_a_pass(self):
        """`{}` and None are different answers, and only one of them may satisfy the guard.

        A ledger that cannot be read must not narrow the population to nothing and hand back
        a passing precondition — that is the resume-authorising direction, and it is the same
        collapse the endpoint and registry reads already refuse.
        """
        self.plant("aaaa1111-1111-2222-3333-444455556666")
        # ⚠️ **A non-200 on the ledger route, not a chmodded path.** The old spelling made a
        # directory unreadable and relied on `os.listdir` raising; the store's equivalent is a
        # route answering something other than 200, which `spawn-ledger.py` turns into `None`.
        # The distinction from an empty store is the whole contract: a 500 REFUSES, `200 []`
        # permits.
        with self.fixture(
            [row("bbbb2222-1111-2222-3333-444455556666")], ledger_status=500
        ) as fx:
            rc, out = self.listing(fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out)

    def test_an_unimportable_spawn_ledger_is_unknown_not_a_crash(self):
        """`_spawn_ledger()` exec_module's its sibling with no guard, and the guard it feeds
        is the one that LICENSES the list. An escape here would surface as exit 1 — this
        file's ABSENT code, which every caller reads as "not live, resume is authorised" —
        so a missing `spawn-ledger.py` must answer UNKNOWN, the same rule `live-workers.py`
        already carries on the cluster path.
        """
        alone = os.path.join(self.tmp.name, "no-ledger-module")
        os.makedirs(alone)
        # `store-tls.py` is the second sibling every store read now needs; copy it too so
        # the failure under test is specifically the ledger sibling. The registry and
        # heartbeat-store reads are Go subcommands (`claude-wrapper session-identity` /
        # `live-workers`), so no sibling copy of them is needed.
        with open(os.path.join(os.path.dirname(_HERE), "store-tls.py"), encoding="utf-8") as src:
            text = src.read()
        with open(os.path.join(alone, "store-tls.py"), "w", encoding="utf-8") as out:
            out.write(text)
        mod = load_from(alone)
        self.plant("aaaa1111-1111-2222-3333-444455556666")
        with self.fixture([row("aaaa1111-1111-2222-3333-444455556666")]) as fx:
            out_s, err = io.StringIO(), io.StringIO()
            with redirect_stdout(out_s), redirect_stderr(err):
                rc = mod.main(["--list", "--endpoint", fx.url, "--dir", self.registry])
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", out_s.getvalue() + err.getvalue())

    def test_non_empty_list_is_live_when_every_registry_session_is_stamped(self):
        # Coverage complete — every registry-live session has a live row — so the list IS the
        # whole live fleet and is served. Without this the refusal above could be a blanket
        # "never list anything" and still pass.
        sid = "aaaa1111-1111-2222-3333-444455556666"
        self.plant(sid)
        with self.fixture([row(sid)]) as fx:
            rc, rows = self.json_listing(fx.url)
        self.assertEqual(rc, LIVE)
        self.assertEqual(len(rows), 1)

    # ---- --list --json: the shape `/supervisor:open` reads -------------------------------

    def test_json_listing_carries_former_names_and_cwd(self):
        # `/supervisor:open` resolves a topic's manager by matching the topic against the
        # current name AND every name the session has held, then spawns into `cwd`.
        sid = "f0rmer00-1111-2222-3333-444455556666"
        self.plant(
            sid,
            name="Renamed Topic Manager",
            formerNames=[{"name": "Topic Manager", "at": "2026-09-18"}],
            cwd="/Users/bborbe/Documents/workspaces/thing",
            nameSource="user",
        )
        with self.fixture([row(sid)]) as fx:
            rc, rows = self.json_listing(fx.url)
        self.assertEqual(rc, LIVE)
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["name"], "Renamed Topic Manager")
        self.assertEqual(rows[0]["formerNames"], ["Topic Manager"])
        self.assertEqual(rows[0]["cwd"], "/Users/bborbe/Documents/workspaces/thing")
        self.assertEqual(rows[0]["nameSource"], "user")

    def test_json_listing_marks_the_source(self):
        sid = "bea70001-1111-2222-3333-444455556666"
        with self.fixture([row(sid, source="cluster")]) as fx:
            _, rows = self.json_listing(fx.url)
        self.assertEqual([r["source"] for r in rows], ["cluster"])

    def test_json_listing_omits_a_stale_row(self):
        with self.fixture([row("deadp1d0-1111-2222-3333-444455556666", live=False)]) as fx:
            _, rows = self.json_listing(fx.url)
        self.assertEqual(rows, [])

    # ---- --coverage: the ABSENT precondition, measured not assumed ----------------------

    def test_coverage_is_complete_when_every_registry_live_session_is_stamped(self):
        # A planted record with this process's pid is not dead by the registry's own rule
        # (`alive` is `None`, not `False`), so it must be stamped at the endpoint.
        sid = "c0ve2a6e-1111-2222-3333-444455556666"
        self.plant(sid)
        with self.fixture([row(sid)]) as fx:
            rc, line = self.coverage(fx.url)
        self.assertEqual(rc, LIVE)
        self.assertIn("endpoint_live=1 registry_live=1 missing=0", line)

    def test_coverage_is_incomplete_when_a_registry_live_session_is_unstamped(self):
        # The state in which ABSENT is unsafe: a session the registry holds live with no live
        # endpoint row. Non-zero exit is the whole point.
        self.plant("aaaa1111-1111-2222-3333-444455556666")
        with self.fixture([row("bbbb2222-1111-2222-3333-444455556666")]) as fx:
            rc, line = self.coverage(fx.url)
        self.assertEqual(rc, ABSENT)
        self.assertIn("missing=1", line)

    def test_coverage_on_an_unreachable_endpoint_is_unknown(self):
        # "Could not measure" is not "measured complete" — never a fabricated 0.
        rc, line = self.coverage(dead_url())
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", line)

    def test_coverage_on_an_unreadable_registry_is_unknown(self):
        with self.fixture([row("aaaa1111-1111-2222-3333-444455556666")]) as fx:
            rc, line = self.coverage(fx.url, directory=os.path.join(self.tmp.name, "nope"))
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("UNKNOWN", line)

    # ---- the ABSENT licence: the registry's coverage precondition (2026-10-12) -------------
    #
    # The 2026-10-10 incident: `--check` returned a decisive ABSENT (exit 1) for a session that
    # was demonstrably live on three independent signals. The verdict path licensed ABSENT from
    # a readable endpoint alone, while the `--list` path already paid the coverage precondition
    # (`unstamped()`). These cases pin the licence and — as importantly — the two things it must
    # NOT swallow: the genuinely-dead id, and the endpoint's own positive `live: false`.

    def test_a_registry_live_id_with_no_endpoint_row_is_unknown_not_absent(self):
        # SC1. The exact shape: the registry holds the id as non-dead while the endpoint holds NO
        # row for it. "The endpoint has never heard of it" is a fact about the endpoint's
        # COVERAGE, not about the session, and ABSENT is the one verdict that authorises a resume.
        # Pre-fix this answered ABSENT — the message the incident recorded verbatim.
        sid = "bf00c554-b829-44eb-813b-437fe2f45322"
        self.plant(sid)
        with self.fixture([]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("coverage of live sessions is", out)

    def test_an_unmatched_id_reads_unknown_when_the_registry_is_populated(self):
        # The control, restated for the 2026-11-17 rule. This case used to pin "a POPULATED
        # registry with no match for the argument is still the genuine ABSENT". That rule is the
        # defect: a freshly spawned session IS an unmatched id against a populated registry, so
        # answering ABSENT there is how four live workers were called dead in one night. The
        # death verdict is not lost — an entry the registry DOES hold and computes dead is still
        # ABSENT, pinned by
        # `test_an_endpoint_row_reporting_not_live_is_absent_when_the_registry_holds_it_dead`.
        self.plant("aaaa1111-1111-2222-3333-444455556666")
        with self.fixture([]) as fx:
            # ⚠️ **A WELL-FORMED id that matches nothing — never a prose string.** Since #277
            # (`is_session_id`), a value with no session-id shape is refused as `MALFORMED`
            # (exit 4) at the argument boundary and never reaches the licence path at all, so
            # `does-not-exist-xyz` would assert the wrong layer. Master's own 404 case made the
            # same correction; this is that rule applied to a case added in the same PR.
            rc, out = self.check("deadbeef-1111-2222-3333-444455556666", fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("holds no entry for", out)

    def test_an_endpoint_row_reporting_not_live_is_absent_when_the_registry_holds_it_dead(self):
        # SC2's second half, and the half a careless fix loses: a not-live row for a session the
        # registry ALSO holds as dead is the genuine death verdict the whole instrument exists to
        # give. The gate narrows ABSENT, it does not erase it — a fix that answered UNKNOWN for
        # every not-live row would destroy the verdict in the opposite direction from the defect.
        #
        # ⚠️ **The pid is beyond this OS's range on purpose.** `alive` is `False` only when the pid
        # is gone or held by another process; planting a live pid here would make the registry read
        # non-dead and this case would assert the opposite of its own name.
        sid = "57a1e111-1111-2222-3333-444455556666"
        self.plant(sid, pid=4194303)
        with self.fixture([row(sid, live=False)]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, ABSENT)

    def test_a_not_live_row_for_a_registry_live_session_is_unknown_not_absent(self):
        # SC3's regression, and the defect itself: `4295ddac` read ABSENT for hours while its
        # process ran, because a stale `live: false` heartbeat row reached the verdict without the
        # identity registry ever being read. The endpoint POSITIVELY reporting not-live is not
        # evidence of death — the mcp-timer heartbeat lapses while the process lives.
        #
        # ⚠️ **Fails on the pre-fix code**, where `_verdict_for` returned ABSENT for this row
        # without consulting the registry: that is the whole point of the case.
        sid = "57a1e111-1111-2222-3333-444455556666"

        class _RegistryHoldsItLive:
            @staticmethod
            def read_registry(directory=None):
                return {sid: {"alive": True}}

        prior = self.m._IDENTITY
        self.m._IDENTITY = _RegistryHoldsItLive()
        try:
            with self.fixture([row(sid, live=False)]) as fx:
                rc, out = self.check(sid, fx.url)
        finally:
            self.m._IDENTITY = prior
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("non-dead", out)

    def test_an_unreadable_registry_is_unknown_not_absent(self):
        # "Could not measure the precondition" is not "the precondition holds". `read_registry`
        # returns `None` for a missing directory — distinct from `{}` — and folding it into
        # ABSENT re-opens the hole on a host where the registry is unreadable rather than merely
        # incomplete. Same rule `coverage()` carries at exit 2.
        with self.fixture([]) as fx:
            # ⚠️ Well-formed id, for the reason stated on the unmatched-id control above: a prose
            # string exits 4 at the argument boundary and never reaches the registry read this
            # case is about.
            rc, out = self.check(
                "deadbeef-1111-2222-3333-444455556666", fx.url,
                directory=os.path.join(self.tmp.name, "nope"),
            )
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("identity registry could not be read", out)

    def test_a_prefix_of_a_registry_live_id_is_unknown_not_absent(self):
        # The argument is a prefix as often as a full id (`[ref]` is 6 chars, `sid8` is 8), and
        # `read_registry` is keyed by the FULL id only — so the guard resolves a prefix the same
        # way `_check` resolves one against the endpoint. Without that, a prefixed probe keeps
        # the false ABSENT the guard exists to remove.
        sid = "bf00c554-b829-44eb-813b-437fe2f45322"
        self.plant(sid)
        with self.fixture([]) as fx:
            rc, out = self.check("bf00c554", fx.url)
        self.assertEqual(rc, UNKNOWN)

    def test_coverage_and_check_agree_on_the_incomplete_coverage_fixture(self):
        # SC3. One predicate, two readers: `--coverage` reports `missing >= 1` in exactly the
        # state `--check` refuses to call ABSENT, so the measurement and the verdict rest on one
        # rule and cannot disagree about the same fixture.
        sid = "bf00c554-b829-44eb-813b-437fe2f45322"
        self.plant(sid)
        with self.fixture([]) as fx:
            cov_rc, line = self.coverage(fx.url)
            chk_rc, _ = self.check(sid, fx.url)
        self.assertEqual(cov_rc, ABSENT)
        self.assertIn("missing=1", line)
        self.assertEqual(chk_rc, UNKNOWN)


    # ---- cause classification: one number, three unlike facts (2026-11-15) --------------
    #
    # `missing` folded three different states into one number, so a fleet reading `missing=12`
    # could not tell a registration outage from twelve idle sessions whose stamp lapsed. These
    # pin the closed set AND the evidence each member carries — a blanket label would satisfy
    # the counts while proving nothing.

    def test_coverage_classifies_a_stale_row_as_expired(self):
        # The live shape measured 2026-11-15: the store HAS the row and answers `live: false`,
        # so registration is fine and the session's own stamp lapsed.
        sid = "e0a1e5ed-1111-2222-3333-444455556666"
        self.plant(sid)
        with self.fixture([row(sid, live=False, age_seconds=14937)]) as fx:
            rc, line = self.coverage(fx.url)
        self.assertEqual(rc, ABSENT)
        self.assertIn("expired=1", line)
        self.assertIn("not-registered=0", line)

    def test_coverage_classifies_a_missing_row_as_not_registered(self):
        # The genuine coverage gap, and the only member that means the endpoint cannot see
        # a session at all.
        sid = "b0a2e5ed-1111-2222-3333-444455556666"
        self.plant(sid)
        with self.fixture([]) as fx:
            rc, line = self.coverage(fx.url)
        self.assertEqual(rc, ABSENT)
        self.assertIn("not-registered=1", line)
        self.assertIn("expired=0", line)

    def test_coverage_classifies_a_case_variant_key_as_key_mismatch(self):
        # The session announced itself under a key this reader cannot match by id.
        sid = "d0a4e5ed-1111-2222-3333-444455556666"
        self.plant(sid)
        with self.fixture([row(sid.upper(), live=False)]) as fx:
            rc, line = self.coverage(fx.url)
        self.assertEqual(rc, ABSENT)
        self.assertIn("key-mismatch=1", line)

    def test_coverage_json_carries_the_cause_and_its_evidence(self):
        # `expired` must carry the row's age: a blanket label with no measurement reads the
        # same as a classified one, and only the evidence tells them apart.
        sid = "c0a3e5ed-1111-2222-3333-444455556666"
        self.plant(sid)
        with self.fixture([row(sid, live=False, age_seconds=14937)]) as fx:
            out = io.StringIO()
            with redirect_stdout(out):
                self.m.main(
                    ["--coverage", "--json", "--endpoint", fx.url, "--dir", self.registry]
                )
        payload = json.loads(out.getvalue())
        self.assertEqual(payload["verdict"], "incomplete")
        self.assertEqual(payload["misses"][0]["cause"], "expired")
        self.assertEqual(payload["misses"][0]["age_seconds"], 14937)

    def test_check_names_the_not_registered_cause(self):
        # SC2: a distinct cause on the verdict path, without moving the verdict. It must stay
        # UNKNOWN — a new exit code would change what every caller maps to "resume authorised".
        sid = "bf00c554-b829-44eb-813b-437fe2f45322"
        self.plant(sid)
        with self.fixture([]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("cause: not-registered", out)

    def test_check_names_the_expired_cause(self):
        # The same shape for a stale row: the store answered, so this is not a registration gap.
        sid = "57a1e111-1111-2222-3333-444455556666"
        self.plant(sid)
        with self.fixture([row(sid, live=False)]) as fx:
            rc, out = self.check(sid, fx.url)
        self.assertEqual(rc, UNKNOWN)
        self.assertIn("cause: expired", out)

    def test_cluster_reachability_spawns_live_workers_once(self):
        """`heartbeat_dir()` then `cluster_reachable(dir)` is ONE `live-workers` read."""
        counter = os.path.join(self.tmp.name, "spawns.txt")
        fake = os.path.join(self.tmp.name, "claude-wrapper")
        with open(fake, "w", encoding="utf-8") as fh:
            fh.write("#!/bin/sh\n"
                     'echo "$@" >> "$FAKE_WRAPPER_LOG"\n'
                     "printf '{\"ok\":true,\"dir\":\"%s\",\"cluster_reachable\":true,"
                     "\"workers\":[]}\\n' \"$SUPERVISOR_HEARTBEAT_DIR\"\n")
        os.chmod(fake, 0o755)
        os.environ["FAKE_WRAPPER_LOG"] = counter
        self.addCleanup(os.environ.pop, "FAKE_WRAPPER_LOG", None)
        self.m.CLAUDE_WRAPPER = fake
        self.m._LIVE_WORKERS = None
        self.assertIs(True, self.m._cluster_reachable())
        with open(counter, encoding="utf-8") as fh:
            calls = [line for line in fh.read().splitlines() if line]
        self.assertEqual(1, len(calls), calls)

    def test_the_wrapper_timeout_sits_above_the_go_ps_budget(self):
        """The outer timeout must outlive the Go command's own ps budget, never equal it."""
        os.environ.pop("SUPERVISOR_PS_BUDGET", None)
        self.assertGreater(self.m._go_timeout(), 20.0)
        os.environ["SUPERVISOR_PS_BUDGET"] = "35"
        self.addCleanup(os.environ.pop, "SUPERVISOR_PS_BUDGET", None)
        self.assertGreater(self.m._go_timeout(), 35.0)


if __name__ == "__main__":
    unittest.main()
