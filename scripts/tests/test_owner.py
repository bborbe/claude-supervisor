#!/usr/bin/env python3
"""Tests for scripts/owner.py — the one ownership definition.

Two boundaries carry the task this file exists for, and both are asserted here rather than in a
consumer, because a consumer that gets it wrong is exactly the defect the resolver removes:

  * a `LIVE` session whose loop is `STOPPED` is **not** an owner (its worker falls to the fleet);
  * a `LIVE` session whose loop is `OK` (or `STALE`) **is** an owner (its worker is deferred).

The third is the fail direction: an unreadable probe is `cannot-tell`, never `not-owner` — the
resolver must never license a second writer on a read that failed.

⚠️ The probes are injected, never manufactured — a fabricated uuid answers `UNKNOWN`, so a test
that faked one and asserted a verdict would be asserting a state the instrument never produces.
"""

import importlib.util
import io
import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile
import types
import unittest
from contextlib import redirect_stderr, redirect_stdout
from unittest import mock

_HERE = pathlib.Path(__file__).resolve().parent

_STATE_TOKEN = re.compile(r"`([A-Z][A-Z-]*)`")


def loop_states_in(text, known):
    """The loop states a prose line names, filtered to `known` (session words like `LIVE` drop out)."""
    return {tok for tok in _STATE_TOKEN.findall(text) if tok in known}


def load():
    spec = importlib.util.spec_from_file_location("owner", str(_HERE.parent / "owner.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class VerdictTableTest(unittest.TestCase):
    """`verdict_of` — the definition, with no probe in the way."""

    def setUp(self):
        self.o = load()

    def test_live_with_an_armed_loop_is_an_owner(self):
        # `IDLE` is the work-signal verdict — a round and the manager transcript's age both
        # old while a live gate watches — so the manager still HOLDS the subject (a second
        # writer must not be created for it); it is merely producing nothing.
        # `WORKING` — no round inside the limit, but the transcript moved — is mid-turn on
        # the subject, so it holds it too. `LAPSED` — the arm file is past the hard cap while
        # the transcript still moves — is an owner for the stronger reason: the session is
        # demonstrably alive, so a second writer onto it is the hazard.
        for loop in ("OK", "WORKING", "LAPSED", "IDLE", "STALE"):
            self.assertEqual(("owner", "live-armed"),
                             self.o.verdict_of("LIVE", loop), loop)

    def test_a_live_session_with_a_stopped_loop_is_not_an_owner(self):
        # THE BOUNDARY. A `/supervisor:stop`ped manager keeps its session; the round that would
        # keep its workers alive is exactly what stopped.
        self.assertEqual(("not-owner", "loop-stopped"), self.o.verdict_of("LIVE", "STOPPED"))

    def test_stopped_outranks_the_session(self):
        # Whatever the session reads, a deliberate stand-down owns nothing.
        for session in ("LIVE", "ABSENT", "UNKNOWN", "MALFORMED", "NONE", ""):
            self.assertEqual(("not-owner", "loop-stopped"),
                             self.o.verdict_of(session, "STOPPED"), session)

    def test_the_unmeasurable_loop_states_are_cannot_tell(self):
        for loop, reason in (("SLEEPING", "loop-sleeping"),
                             ("UNARMED", "loop-unarmed"),
                             ("INVALID", "loop-invalid"),
                             ("UNREADABLE", "loop-unreadable"),
                             ("WRONG-BRANCH", "loop-wrong-branch")):
            self.assertEqual(("cannot-tell", reason),
                             self.o.verdict_of("LIVE", loop), loop)

    def test_an_unreadable_session_probe_is_cannot_tell(self):
        for session in ("UNKNOWN", "AMBIGUOUS", "MALFORMED"):
            self.assertEqual(("cannot-tell", "session-undecidable"),
                             self.o.verdict_of(session, "OK"), session)

    def test_an_absent_session_is_not_an_owner(self):
        # The only session verdict that licenses a resume, so it must be a definite answer.
        for loop in ("OK", "STALE", "UNARMED", "INVALID"):
            self.assertEqual(("not-owner", "session-absent"),
                             self.o.verdict_of("ABSENT", loop), loop)

    def test_no_recorded_session_is_not_an_owner(self):
        # Nothing to protect from a second writer: the first was never recorded.
        for loop in ("OK", "UNARMED", "INVALID", "NONE"):
            self.assertEqual(("not-owner", "no-session"),
                             self.o.verdict_of("NONE", loop), loop)

    def test_a_live_session_with_no_loop_read_is_cannot_tell(self):
        self.assertEqual(("cannot-tell", "loop-unread"), self.o.verdict_of("LIVE", "NONE"))

    def test_no_state_other_than_live_and_armed_earns_owner(self):
        # The exhaustive statement of the definition: over every (session, loop) pair the two
        # probes can produce, `owner` appears exactly for LIVE x {OK, WORKING, LAPSED, IDLE,
        # STALE} and nowhere else. `IDLE` is in that set because the record's work signal makes
        # "armed and gate-watched but producing nothing" a manager that still holds its subject;
        # `LAPSED` is in it because a past-cap arm file beside a moving transcript is a live
        # session, not a dead one.
        sessions = ("LIVE", "ABSENT", "UNKNOWN", "AMBIGUOUS", "MALFORMED", "NONE")
        loops = ("OK", "WORKING", "LAPSED", "IDLE", "STALE", "STOPPED", "SLEEPING", "UNARMED",
                 "INVALID", "UNREADABLE", "WRONG-BRANCH", "EXITED", "NONE")
        owners = {(s, l) for s in sessions for l in loops
                  if self.o.verdict_of(s, l)[0] == "owner"}
        self.assertEqual({("LIVE", "OK"), ("LIVE", "WORKING"), ("LIVE", "LAPSED"),
                          ("LIVE", "IDLE"), ("LIVE", "STALE")},
                         owners)

    # The expected verdict for a LIVE session, one row per `LOOP_STATES` member. A state added
    # without a row here makes `_table` raise a KeyError, which is the drift guard: a new state
    # cannot slip in untested.
    LIVE_SET = {"OK", "WORKING", "LAPSED", "IDLE", "STALE"}
    EXPECTED = {
        "OK": "owner",
        "WORKING": "owner",
        "LAPSED": "owner",
        "IDLE": "owner",
        "STALE": "owner",
        "STOPPED": "not-owner",
        "SLEEPING": "cannot-tell",
        "UNARMED": "cannot-tell",
        "INVALID": "cannot-tell",
        "WRONG-BRANCH": "cannot-tell",
        "EXITED": "cannot-tell",
    }

    def _table(self):
        missing = set(self.o.LOOP_STATES) - set(self.EXPECTED)
        if missing:
            raise KeyError(sorted(missing))
        return {s: self.EXPECTED[s] for s in self.o.LOOP_STATES}

    def test_every_loop_state_has_a_verdict(self):
        # SC1: every `LOOP_STATES` member resolves, and the verdict is the named one.
        table = self._table()
        self.assertEqual(set(self.o.LOOP_STATES), set(table))
        for loop, verdict in table.items():
            self.assertEqual(verdict, self.o.verdict_of("LIVE", loop)[0], loop)

    def test_a_state_added_without_a_verdict_fails(self):
        # SC3: the table is built from the production constant, so a twelfth state with no row
        # fails here rather than passing untested.
        fake = tuple(self.o.LOOP_STATES) + ("BRAND-NEW",)
        with mock.patch.object(self.o, "LOOP_STATES", fake):
            with self.assertRaises(KeyError):
                self._table()

    def test_an_exited_loop_beside_a_gone_session_is_not_an_owner(self):
        # `EXITED` means the conversation is gone. The session verdict outranks it: `ABSENT` is a
        # definite `not-owner` (the only answer that licenses a resume), never the `cannot-tell`
        # a LIVE+EXITED pair falls through to.
        self.assertEqual(("not-owner", "session-absent"),
                         self.o.verdict_of("ABSENT", "EXITED"))

    def test_the_doc_owner_statements_match_the_resolver(self):
        # SC1: `docs/session-tiers.md` § Owner states the owner set twice; both must agree.
        doc = (_HERE.parent.parent / "docs" / "session-tiers.md").read_text(encoding="utf-8")
        lines = doc.splitlines()
        sentence = [ln for ln in lines if ln.startswith("**Owner:**")]
        self.assertEqual(1, len(sentence), "docs § Owner: expected one **Owner:** sentence")
        self.assertEqual(self.LIVE_SET, loop_states_in(sentence[0], self.o.LOOP_STATES))
        bullet = [ln for ln in lines if ln.startswith("- **`owner`**")]
        self.assertEqual(1, len(bullet), "docs § Owner: expected one `owner` bullet")
        self.assertEqual(self.LIVE_SET, loop_states_in(bullet[0], self.o.LOOP_STATES))

    def test_the_doc_cannot_tell_states_match_the_resolver(self):
        doc = (_HERE.parent.parent / "docs" / "session-tiers.md").read_text(encoding="utf-8")
        lines = doc.splitlines()
        start = [i for i, ln in enumerate(lines) if ln.startswith("- **`cannot-tell`**")]
        self.assertEqual(1, len(start), "docs § Owner: expected one `cannot-tell` bullet")
        bullet = " ".join(lines[start[0]:start[0] + 5])
        # `EXITED` is documented separately, because its verdict is the session's: an `ABSENT`
        # session is `not-owner` before the loop is consulted.
        want = {s for s, v in self.EXPECTED.items() if v == "cannot-tell"} - {"EXITED"}
        self.assertEqual(want, loop_states_in(bullet, self.o.LOOP_STATES))

    def test_the_docstring_owner_statements_match_the_resolver(self):
        # SC1: `owner.py`'s own docstring states the owner set twice (the blockquote and the
        # `## Three answers` table) and once in its priority table; all three must agree.
        lines = (self.o.__doc__ or "").splitlines()
        quote = " ".join(ln[2:] for ln in lines if ln.startswith("> "))
        head = quote.split("A loop reading")[0]
        self.assertEqual(self.LIVE_SET, loop_states_in(head, self.o.LOOP_STATES))
        three = [ln for ln in lines if ln.strip().startswith("owner ")]
        self.assertEqual(1, len(three), "owner.py docstring: expected one `owner` line")
        self.assertEqual(self.LIVE_SET, loop_states_in(three[0], self.o.LOOP_STATES))
        table = [ln for ln in lines if "live-armed" in ln and "the definition" in ln]
        self.assertEqual(1, len(table), "owner.py docstring: expected one priority-table owner row")
        tokens = set(table[0].replace("/", " ").replace(",", " ").split())
        self.assertEqual(self.LIVE_SET, tokens & set(self.o.LOOP_STATES))


class PageAndSessionTest(unittest.TestCase):
    """`of_page` / `of_session` with both probes injected."""

    def setUp(self):
        self.o = load()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.manager_dir = pathlib.Path(self.tmp.name) / "worker-manager"
        self.manager_dir.mkdir()
        self._orig = (self.o.session_verdict, self.o.loop_state, self.o.MANAGER_DIR)
        self.addCleanup(self._restore)
        self.o.MANAGER_DIR = str(self.manager_dir)
        self.sessions = {}
        self.loops = {}
        self.o.session_verdict = lambda sid: self.sessions.get(sid, "ABSENT")
        self.o.loop_state = lambda subject, branch="goal", vault="": self.loops.get(
            (subject, branch), ("UNARMED", ""))

    def _restore(self):
        self.o.session_verdict, self.o.loop_state, self.o.MANAGER_DIR = self._orig

    def register(self, sid, subject, branch="goal"):
        (self.manager_dir / f"{sid}.json").write_text(
            json.dumps({"subject": subject, "branch": branch, "vault": "/v"}), encoding="utf-8")

    def test_a_page_whose_manager_is_live_and_armed_is_owned(self):
        self.sessions["gm-1"] = "LIVE"
        self.loops[("A Goal", "goal")] = ("OK", "age=10s limit=1000s")
        o = self.o.of_page("claude_session_id: gm-1\n", "A Goal", "goal")
        self.assertEqual("owner", o.verdict)
        self.assertEqual("gm-1", o.session_id)
        self.assertEqual("session LIVE, loop OK", o.describe())

    def test_a_page_whose_manager_is_stopped_is_not_owned(self):
        self.sessions["gm-1"] = "LIVE"
        self.loops[("A Goal", "goal")] = ("STOPPED", "marker present")
        o = self.o.of_page("claude_session_id: gm-1\n", "A Goal", "goal")
        self.assertEqual("not-owner", o.verdict)
        self.assertEqual("loop-stopped", o.reason)

    def test_a_page_with_no_session_is_not_owned_and_its_loop_is_still_read(self):
        self.loops[("A Goal", "goal")] = ("UNARMED", "")
        o = self.o.of_page("status: in_progress\n", "A Goal", "goal")
        self.assertEqual("not-owner", o.verdict)
        self.assertEqual("no-session", o.reason)
        self.assertEqual("NONE", o.session)

    def test_a_failed_loop_probe_is_cannot_tell(self):
        self.sessions["gm-1"] = "LIVE"
        self.loops[("A Goal", "goal")] = ("UNREADABLE", "")
        o = self.o.of_page("claude_session_id: gm-1\n", "A Goal", "goal")
        self.assertEqual("cannot-tell", o.verdict)
        self.assertEqual("loop-unreadable", o.reason)

    def test_a_failed_session_probe_is_cannot_tell(self):
        self.sessions["gm-1"] = "UNKNOWN"
        self.loops[("A Goal", "goal")] = ("OK", "")
        o = self.o.of_page("claude_session_id: gm-1\n", "A Goal", "goal")
        self.assertEqual("cannot-tell", o.verdict)
        self.assertEqual("session-undecidable", o.reason)

    def test_a_session_resolves_its_loop_from_its_own_registration(self):
        self.register("gm-1", "A Goal")
        self.sessions["gm-1"] = "LIVE"
        self.loops[("A Goal", "goal")] = ("OK", "")
        o = self.o.of_session("gm-1")
        self.assertEqual("owner", o.verdict)

    def test_a_session_with_no_registration_is_cannot_tell_not_no_owner(self):
        # The registration is the only source of the subject, so an absent one is a read that
        # could not happen — never a licence to resume over a live manager.
        self.sessions["gm-9"] = "LIVE"
        o = self.o.of_session("gm-9")
        self.assertEqual("cannot-tell", o.verdict)
        self.assertEqual("loop-unread", o.reason)
        self.assertIn("no manager registration", o.detail)

    def test_a_session_id_that_is_not_a_bare_filename_is_refused(self):
        self.assertIsNone(self.o.registration("../../etc/passwd")[0])

    def test_a_registration_naming_an_unknown_branch_is_refused(self):
        (self.manager_dir / "gm-1.json").write_text(
            json.dumps({"subject": "A Goal", "branch": "nonsense"}), encoding="utf-8")
        self.assertIsNone(self.o.registration("gm-1")[0])

    def test_a_registration_with_a_non_string_subject_is_refused(self):
        """⚠️ A truthy non-string subject is the shape a bare `not subject` check lets through.

        It would then reach `os.path.join` / `subprocess.run` as a list or a number and raise
        `TypeError` out of the resolver — neither a verdict nor `cannot-tell`.
        """
        for bad in ([["A Goal"]], 7, {"name": "A Goal"}):
            with self.subTest(subject=bad):
                (self.manager_dir / "gm-1.json").write_text(
                    json.dumps({"subject": bad, "branch": "goal"}), encoding="utf-8")
                self.assertIsNone(self.o.registration("gm-1")[0])

    def test_a_registration_that_is_not_an_object_is_refused(self):
        (self.manager_dir / "gm-1.json").write_text("[1, 2]", encoding="utf-8")
        self.assertIsNone(self.o.registration("gm-1")[0])


class CliTest(unittest.TestCase):
    def test_the_cli_prints_the_verdict_line(self):
        o = load()
        o.session_verdict = lambda sid: "LIVE"
        o.loop_state = lambda subject, branch="goal", vault="": ("STOPPED", "marker present")
        out = io.StringIO()
        with redirect_stdout(out):
            rc = o.main(["--session", "gm-1", "--subject", "A Goal"])
        self.assertEqual(0, rc)
        self.assertEqual("not-owner\tloop-stopped\tLIVE\tSTOPPED\tmarker present",
                         out.getvalue().strip())

    def test_the_cli_refuses_when_it_has_nothing_to_resolve(self):
        o = load()
        self.assertEqual(2, o.main([]))

    def test_a_subject_without_a_vault_is_a_refusal_not_a_verdict(self):
        """THE DOUBLE-WRITER GUARD.

        The page is where the subject's manager is recorded, so a run that cannot read it has
        not established that nobody owns the subject. Answering `not-owner` from the loop state
        alone would licence a second writer — the exact failure this module withholds.
        """
        o = load()
        self.assertEqual(2, o.main(["--subject", "A Goal"]))

    def test_an_empty_session_flag_refuses_rather_than_falling_back(self):
        """THE FAIL-OPEN THIS DISPATCH EXISTS TO CLOSE.

        `$CLAUDE_CODE_SESSION_ID` is unset in some spawned children, so `--session ""` reaches
        the CLI in the field. A truthiness dispatch sent that call to `of_subject()`, whose
        verdict for a live foreign manager with an armed loop is `owner` — the guard silently
        became the resolution it replaces, and the marker was written.
        """
        o = load()
        self.assertEqual(2, o.main(["--session", "", "--subject", "A Goal", "--vault", "/tmp"]))

    def test_an_empty_vault_flag_refuses_rather_than_falling_back(self):
        o = load()
        self.assertEqual(2, o.main(["--session", "gm-1", "--subject", "A Goal", "--vault", "  "]))


class SessionVerdictTest(unittest.TestCase):
    """`session_verdict` must read the instrument's EXIT CODE, not its text.

    The instrument prints only `LIVE` to stdout; every other verdict goes to stderr. A
    stdout-scanning implementation therefore reports `UNKNOWN` for a dead session, which makes
    the resume branch unreachable — the whole keep-alive inert. These tests pin the contract
    the instrument actually documents.
    """

    def setUp(self):
        self.k = load()
        self._orig = self.k.subprocess
        self.calls = []
        self.kwargs = []

    def tearDown(self):
        self.k.subprocess = self._orig

    def _namespace(self, run):
        # ⚠️ Replace the module's `subprocess` REFERENCE, never `subprocess.run` on the stdlib
        # module itself: `import subprocess` binds one shared object, so patching its attribute
        # reaches every other test in the process. The exception types ride along because
        # `session_verdict`'s `except` clause names `subprocess.SubprocessError`, which Python
        # resolves on this very attribute at raise time.
        return types.SimpleNamespace(
            run=run,
            SubprocessError=subprocess.SubprocessError,
            TimeoutExpired=subprocess.TimeoutExpired,
        )

    def _stub(self, rc, stdout="", stderr=""):
        calls, kwargs = self.calls, self.kwargs

        class R:
            returncode = rc

        R.stdout, R.stderr = stdout, stderr

        def run(argv, *a, **kw):
            calls.append(argv)
            # ⚠️ The kwargs are recorded, not discarded. A stub that keeps only argv cannot
            # tell a bounded probe from an unbounded one, which is exactly how
            # `timeout=PROBE_TIMEOUT` was deleted with all eight tests still green.
            kwargs.append(kw)
            return R()

        self.k.subprocess = self._namespace(run)

    def _stub_raising(self, exc):
        def run(*a, **kw):
            raise exc

        self.k.subprocess = self._namespace(run)

    def test_absent_is_read_from_exit_1_even_though_nothing_reaches_stdout(self):
        # The measured shape: stdout empty, the verdict on stderr, exit 1.
        self._stub(1, stdout="", stderr="ABSENT — sid-1\n")
        self.assertEqual("ABSENT", self.k.session_verdict("sid-1"))

    def test_live_is_read_from_exit_0(self):
        self._stub(0, stdout="LIVE — sid-1\n")
        self.assertEqual("LIVE", self.k.session_verdict("sid-1"))

    def test_the_exit_code_wins_over_a_contradictory_stdout(self):
        # The regression this change removes, pinned directly: the old implementation read
        # stdout, so rc 1 with `LIVE` on stdout answered LIVE — a dead session read as alive,
        # the one direction that spawns a second manager on a live one.
        self._stub(1, stdout="LIVE — sid-1\n", stderr="ABSENT — no session id matches sid-1\n")
        self.assertEqual("ABSENT", self.k.session_verdict("sid-1"))

    def test_exit_1_without_the_absent_line_is_cannot_tell(self):
        """⚠️ **Exit 1 is ABSENT's code, and it is also every Python traceback's code.**

        The exit-code read is right, but on its own it turned a crashed instrument into a
        confident `ABSENT` — the one verdict that authorises a resume, so a broken install
        would resume a manager that is already running. `liveness-oracle.py`'s `--check`
        path prints `ABSENT — <message>` to stderr on every genuine ABSENT, so the exit code
        is corroborated by the word before it is believed. Same rule as `UNKNOWN` for an
        undocumented code: cannot-tell is never death.
        """
        self._stub(1, stdout="", stderr='Traceback (most recent call last):\n  ...\n'
                                       'KeyError: "session_id"\n')
        self.assertEqual("UNKNOWN", self.k.session_verdict("sid-1"))

    def test_exit_1_with_the_absent_line_is_absent_whatever_the_separator(self):
        # The corroboration is the VERDICT WORD, not the em dash: a message-format change
        # must not silently turn every dead session into a cannot-tell.
        for stderr in ("ABSENT — no session id matches sid-1\n",
                       "ABSENT: no session id matches sid-1\n",
                       "\nABSENT — no session id matches sid-1\n"):
            with self.subTest(stderr=stderr):
                self._stub(1, stdout="", stderr=stderr)
                self.assertEqual("ABSENT", self.k.session_verdict("sid-1"))

    def test_a_non_absent_word_on_stderr_does_not_license_absent(self):
        # The word must be the verdict, not a substring of some other line — `ABSENTEE` and
        # a prose mention are both not the instrument's ABSENT.
        for stderr in ("ABSENTEE — sid-1\n", "warning: ABSENT is licensed per id\n"):
            with self.subTest(stderr=stderr):
                self._stub(1, stdout="", stderr=stderr)
                self.assertEqual("UNKNOWN", self.k.session_verdict("sid-1"))

    def test_the_probe_is_bounded_by_probe_timeout(self):
        """⚠️ Deleting `timeout=PROBE_TIMEOUT` must turn this red.

        The hung-child guard is the one thing between a wedged `liveness-oracle.py` and a
        keep-alive tick that never returns. Before this test the kwargs were never asserted,
        so the bound could be dropped and every other test stayed green — the guard was
        covered by nothing. Asserted on the keyword, not on a `PROBE_TIMEOUT` import, so the
        value is free to change while its use stays pinned.
        """
        self._stub(0)
        self.k.session_verdict("sid-1")
        self.assertEqual(1, len(self.kwargs))
        self.assertIn("timeout", self.kwargs[0])
        self.assertEqual(self.k.PROBE_TIMEOUT, self.kwargs[0]["timeout"])

    def test_the_probe_is_invoked_with_check_and_the_id(self):
        # A stub that ignores argv cannot tell a correct invocation from a broken one.
        self._stub(0)
        self.k.session_verdict("sid-1")
        self.assertEqual(1, len(self.calls))
        self.assertEqual(self.k.CLAUDE_WRAPPER, self.calls[0][0])
        self.assertEqual(["liveness-oracle", "--check", "sid-1"], self.calls[0][1:])

    def test_an_unrunnable_probe_is_cannot_tell(self):
        # A missing interpreter or script raises OSError; it must not abort the tick.
        self._stub_raising(OSError("no interpreter"))
        self.assertEqual("UNKNOWN", self.k.session_verdict("sid-1"))

    def test_a_hung_probe_is_cannot_tell(self):
        self._stub_raising(subprocess.TimeoutExpired("probe", 30))
        self.assertEqual("UNKNOWN", self.k.session_verdict("sid-1"))

    def test_every_documented_code_maps(self):
        # ABSENT is the one code that also carries a corroborating stderr line; the other
        # four are believed on the exit code alone.
        for rc, want in ((0, "LIVE"), (1, "ABSENT"), (2, "UNKNOWN"),
                         (3, "AMBIGUOUS"), (4, "MALFORMED")):
            self._stub(rc, stderr="ABSENT — sid-1\n" if rc == 1 else "")
            self.assertEqual(want, self.k.session_verdict("sid-1"), rc)

    def test_an_undocumented_exit_is_cannot_tell(self):
        self._stub(7)
        self.assertEqual("UNKNOWN", self.k.session_verdict("sid-1"))


class SessionLivenessTableTest(unittest.TestCase):
    """`VERDICT_BY_EXIT` must equal the exit codes `claude-wrapper liveness-oracle` emits.

    ⚠️ **The class name is NOT `VerdictTableTest`.** This file already defines one — the
    ownership table above — and a second class of that name silently REBINDS the module
    attribute, so unittest discovery collects only the later one and the ownership table's
    tests never run. That happened once: the exhaustive `LIVE × {OK, STALE}` check and the
    `LIVE + STOPPED` boundary were both shadowed while the suite still reported green.

    The table is a duplicate of the instrument's contract, and it has to be: both scripts run
    standalone out of the plugin cache, so there is no shared module to import at run time.
    A duplicate with no drift check is how the two silently disagree — the instrument gains a
    sixth verdict or renumbers one, this file keeps mapping the old numbers, and a live
    session becomes a resume (or a dead one becomes a cannot-tell) with nothing red. The
    flag-predicate anti-drift test above is the same control for the same reason.

    The instrument is the Go subcommand (`pkg/livenessoracle`, `claude-wrapper
    liveness-oracle`), so the constants are read from the Go source rather than loaded as
    a Python module (`scripts/liveness-oracle.py` still exists until its last Python
    caller, `scripts/keeper-census.py`, is deleted).
    """

    def setUp(self):
        self.k = load()

    def _instrument(self):
        source = (_HERE.parent.parent / "pkg" / "livenessoracle" / "livenessoracle.go").read_text(
            encoding="utf-8"
        )
        codes = {
            name: int(value)
            for name, value in re.findall(
                r"^\s*Exit(Live|Absent|Unknown|Ambiguous|Malformed)\s*=\s*(\d+)",
                source,
                re.MULTILINE,
            )
        }
        self.assertEqual(5, len(codes), codes)
        return types.SimpleNamespace(
            LIVE=codes["Live"],
            ABSENT=codes["Absent"],
            UNKNOWN=codes["Unknown"],
            AMBIGUOUS=codes["Ambiguous"],
            MALFORMED=codes["Malformed"],
        )

    def test_the_table_matches_the_instrument_constants(self):
        instrument = self._instrument()
        self.assertEqual(
            {
                instrument.LIVE: "LIVE",
                instrument.ABSENT: "ABSENT",
                instrument.UNKNOWN: "UNKNOWN",
                instrument.AMBIGUOUS: "AMBIGUOUS",
                instrument.MALFORMED: "MALFORMED",
            },
            self.k.VERDICT_BY_EXIT,
        )

    def test_the_constants_are_distinct_codes(self):
        # A table can match a renumbered instrument only if the codes stay distinct; if two
        # constants ever collided, the dict comparison above would collapse them silently.
        instrument = self._instrument()
        codes = [instrument.LIVE, instrument.ABSENT, instrument.UNKNOWN,
                 instrument.AMBIGUOUS, instrument.MALFORMED]
        self.assertEqual(len(codes), len(set(codes)), codes)


class CadenceTest(unittest.TestCase):
    """`loop_state()` is the second probe, and it must be bounded and guarded like the first.

    `PROBE_TIMEOUT`'s comment claims a hung probe cannot wedge the tick, and the tick runs
    BOTH probes — so an unbounded `manager-liveness.py` made that comment false for half its
    own scope. A hung child here blocks the keep-alive forever, which is worse than the
    abort the guard prevents: no verdict is ever printed.
    """

    def setUp(self):
        self.k = load()
        self._orig = self.k.subprocess
        self.kwargs = []
        self.addCleanup(self._restore)

    def _restore(self):
        self.k.subprocess = self._orig

    def _namespace(self, run):
        return types.SimpleNamespace(
            run=run,
            SubprocessError=subprocess.SubprocessError,
            TimeoutExpired=subprocess.TimeoutExpired,
        )

    def _stub(self, rc=0, stdout="OK\tslug\tdetail\n", stderr=""):
        kwargs = self.kwargs

        class R:
            returncode = rc

        R.stdout, R.stderr = stdout, stderr

        def run(argv, *a, **kw):
            kwargs.append(kw)
            return R()

        self.k.subprocess = self._namespace(run)

    def _stub_raising(self, exc):
        def run(*a, **kw):
            raise exc

        self.k.subprocess = self._namespace(run)

    def test_the_cadence_probe_is_bounded_by_probe_timeout(self):
        self._stub()
        self.k.loop_state("A Goal")[0]
        self.assertEqual(1, len(self.kwargs))
        self.assertIn("timeout", self.kwargs[0])
        self.assertEqual(self.k.PROBE_TIMEOUT, self.kwargs[0]["timeout"])

    def test_the_vault_is_forwarded_to_the_probe(self):
        """⚠️ `--state` answers `UNARMED` only once the subject's page resolves under `--vault`.

        Without the flag the page test runs against THIS process's cwd, so a goal whose page
        lives in another vault is refused as an unresolvable name instead of read as a
        never-armed loop — the collapse this task exists to remove.
        """
        seen = self._capture_argv()
        self.k.loop_state("A Goal", "goal", "/tmp/some-vault")
        self.assertIn("--vault", seen[0])
        self.assertEqual("/tmp/some-vault", seen[0][seen[0].index("--vault") + 1])

    def test_no_vault_flag_when_the_caller_has_none(self):
        seen = self._capture_argv()
        self.k.loop_state("A Goal")
        self.assertNotIn("--vault", seen[0])

    def _capture_argv(self):
        seen = []

        class R:
            returncode = 0
            stdout, stderr = "UNARMED\tslug\tno cadence file under either name\n", ""

        def run(argv, *a, **kw):
            seen.append(list(argv))
            return R()

        self.k.subprocess = self._namespace(run)
        return seen

    def test_an_unrunnable_cadence_probe_does_not_raise(self):
        # Without the guard a missing interpreter aborts the whole tick with a traceback.
        self._stub_raising(OSError("no interpreter"))
        self.assertEqual(self.k.PROBE_FAILED, self.k.loop_state("A Goal")[0])

    def test_a_hung_cadence_probe_does_not_raise(self):
        self._stub_raising(subprocess.TimeoutExpired("probe", 30))
        self.assertEqual(self.k.PROBE_FAILED, self.k.loop_state("A Goal")[0])

    def test_a_crashed_cadence_probe_is_not_read_as_a_corrupt_record(self):
        """⚠️ A probe that could not answer is a fact about the PROBE, not the subject.

        `INVALID` is `manager-liveness.py`'s own verdict for a record that exists and cannot
        be read — and `main` treats `INVALID` on a LIVE session as `restart`. Folding a
        crashed probe into it would restart a live manager on no evidence at all.
        """
        self._stub(rc=1, stdout="", stderr="Traceback (most recent call last):\n")
        self.assertNotEqual("INVALID", self.k.loop_state("A Goal")[0])
        self.assertEqual(self.k.PROBE_FAILED, self.k.loop_state("A Goal")[0])

    def test_every_documented_state_still_maps(self):
        # `WORKING` and `IDLE` included: missing from `LOOP_STATES`, a live `IDLE` owner read
        # as a probe failure until 2026-11-15.
        for state in ("OK", "WORKING", "IDLE", "STALE", "STOPPED", "UNARMED", "INVALID",
                      "WRONG-BRANCH"):
            with self.subTest(state=state):
                self._stub(stdout=f"{state}\tslug\tdetail\n")
                self.assertEqual(state, self.k.loop_state("A Goal")[0])

    def test_an_unrecognised_state_is_a_probe_failure_not_invalid(self):
        # An unrecognised word is the INSTRUMENT's answer, not the subject's. Folding it into
        # INVALID restarts a LIVE manager on a word this module has never seen -- which is what
        # a new state (`WRONG-BRANCH`, 2026-11-09) would have done on every tier at once.
        self._stub(stdout="BANANA\tslug\tdetail\n")
        self.assertEqual("UNREADABLE", self.k.loop_state("A Goal")[0])

    def test_wrong_branch_is_a_known_state(self):
        self._stub(stdout="WRONG-BRANCH\tslug\trecord is on branch goal\n")
        self.assertEqual(
            ("WRONG-BRANCH", "record is on branch goal"), self.k.loop_state("A Goal")
        )

    def test_the_sleeping_detail_is_returned_with_its_state(self):
        """A sleep is only actionable if the line names the instant, not just the state."""
        self._stub(
            stdout="SLEEPING\tslug\tuntil 2026-11-09T08:00:00+01:00 (70856s remaining)\n"
        )
        self.assertEqual(
            ("SLEEPING", "until 2026-11-09T08:00:00+01:00 (70856s remaining)"),
            self.k.loop_state("A Goal"),
        )

    def test_the_state_alone_is_still_available(self):
        self._stub(stdout="SLEEPING\tslug\tuntil 2026-11-09T08:00:00+01:00\n")
        self.assertEqual("SLEEPING", self.k.loop_state("A Goal")[0])

    def test_a_state_line_with_no_detail_yields_an_empty_detail(self):
        self._stub(stdout="OK\n")
        self.assertEqual(("OK", ""), self.k.loop_state("A Goal"))


class PageResolutionTest(unittest.TestCase):
    """The page half: finding the subject page and reading its manager stamp.

    ⚠️ **This half had no tests at first, and that is exactly where a defect hid.** `of_subject`
    read the page with an unguarded `open()`, so a page that existed but could not be read
    raised out of the resolver instead of answering — the one outcome a keep-alive tick cannot
    survive, because a traceback is neither a verdict nor a `cannot-tell`.
    """

    def setUp(self):
        self.o = load()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.vault = pathlib.Path(self.tmp.name)
        (self.vault / "24 Goals").mkdir(parents=True)
        (self.vault / "23 Topics").mkdir(parents=True)
        self._orig = (self.o.session_verdict, self.o.loop_state)
        self.addCleanup(self._restore)
        self.o.session_verdict = lambda sid: "LIVE"
        self.o.loop_state = lambda subject, branch="goal", vault="": ("OK", "")

    def _restore(self):
        self.o.session_verdict, self.o.loop_state = self._orig

    def page(self, name, front, directory="24 Goals"):
        path = self.vault / directory / (name + ".md")
        path.write_text("---\n" + front + "---\n# Success Criteria\n", encoding="utf-8")
        return path

    def test_frontmatter_is_empty_without_a_leading_delimiter(self):
        self.assertEqual("", self.o.frontmatter("no frontmatter here"))
        self.assertEqual("", self.o.frontmatter("---\nnever closed"))

    def test_scalar_does_not_swallow_the_next_key_on_an_empty_value(self):
        # `\s*` would match the newline and return the NEXT key's line as this one's value —
        # a page carrying `claude_session_id:` with no id would read as having one.
        self.assertEqual("", self.o.scalar("claude_session_id:\nstatus: in_progress\n",
                                           "claude_session_id"))
        self.assertEqual("abc", self.o.scalar("claude_session_id: abc\n", "claude_session_id"))

    def test_page_session_id_strips_quotes(self):
        self.assertEqual("sid-1", self.o.page_session_id("claude_session_id: 'sid-1'\n"))
        self.assertEqual("", self.o.page_session_id("status: in_progress\n"))

    def test_page_session_id_treats_every_spelling_of_none_as_none(self):
        """Absent, empty and literal `null` are one fact — nothing recorded.

        ⚠️ This is the single fold every consumer reads through, so the `null` shape is
        pinned here rather than only at the scripts that call it. Measured 2026-11-08:
        `scalar()` returned the four characters `null`, `liveness-oracle.py` accepted it as
        a legal id (it admits any lowercase prefix by design), the probe answered `ABSENT`,
        and the worker keep-alive printed `resume` for a session that was never named.
        """
        for fm in (
            "status: in_progress\n",
            "claude_session_id:\n",
            "claude_session_id: null\n",
            "claude_session_id: NULL\n",
            "claude_session_id: ~\n",
            "claude_session_id: []\n",
            "claude_session_id: \"null\"\n",
            "claude_session_id: ''\n",
        ):
            with self.subTest(fm=fm):
                self.assertEqual("", self.o.page_session_id(fm))

    def test_page_session_id_keeps_a_real_id(self):
        """The negative control: the fold must not swallow an id that only looks odd."""
        for sid in ("3716bdff-a825-433a-bd73-c96d64970d29", "fa2dc5f3-8dd", "nullify"):
            with self.subTest(sid=sid):
                self.assertEqual(
                    sid, self.o.page_session_id(f"claude_session_id: {sid}\n"))

    def test_page_path_matches_the_exact_basename(self):
        self.page("A Goal", "claude_session_id: gm-1\n")
        self.page("A Goal Extra", "claude_session_id: gm-2\n")
        found = self.o.page_path(str(self.vault), "A Goal")
        self.assertEqual("A Goal.md", os.path.basename(found))

    def test_page_path_finds_a_topic_page_under_its_own_folder(self):
        self.page("A Topic", "claude_session_id: tm-1\n", directory="23 Topics")
        self.assertTrue(self.o.page_path(str(self.vault), "A Topic", "topic").endswith(
            os.path.join("23 Topics", "A Topic.md")))

    def test_page_path_returns_nothing_for_a_branch_with_no_subject_page(self):
        # `fleet` manages no page. Falling back to the goal folders would resolve a GOAL page
        # as if it were the fleet's subject.
        self.page("A Goal", "claude_session_id: gm-1\n")
        self.assertEqual("", self.o.page_path(str(self.vault), "A Goal", "fleet"))

    def test_of_subject_resolves_the_page_and_its_loop(self):
        self.page("A Topic", "claude_session_id: tm-1\n", directory="23 Topics")
        o = self.o.of_subject(str(self.vault), "A Topic", "topic")
        self.assertEqual("owner", o.verdict)
        self.assertEqual("tm-1", o.session_id)

    def _live_only(self, *sessions):
        """Only these session ids read LIVE; every other stamp is ABSENT."""
        self.o.session_verdict = lambda sid: "LIVE" if sid in sessions else "ABSENT"

    def test_a_goal_manager_owns_its_goal_directly(self):
        """The goal page's own manager is an ownership source again (2026-11-28).

        This reverses the retired-stamp rule the 2026-11-24 tier merge introduced: a live goal
        manager keeps its goal even though a topic also declares it. Without this the partial
        tree the operator made first-class — a goal manager with no topic above it — cannot
        exist, because nothing would ever be the goal's owner.
        """
        (self.vault / "23 Topics" / "A Topic.md").write_text(
            "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]] — x\n",
            encoding="utf-8")
        self.page("A Goal", "claude_session_id: gm-1\n")
        o = self.o.of_subject(str(self.vault), "A Goal")
        self.assertEqual("owner", o.verdict)
        self.assertEqual("gm-1", o.session_id)

    def test_a_goal_manager_owns_its_goal_with_no_topic_at_all(self):
        """The partial tree: a goal manager alone, no topic manager, keeps its own row."""
        self._live_only("gm-1")
        self.page("A Goal", "claude_session_id: gm-1\n")
        o = self.o.of_subject(str(self.vault), "A Goal")
        self.assertEqual("owner", o.verdict)
        self.assertEqual("gm-1", o.session_id)

    def test_a_goal_falls_to_its_declaring_topic_when_its_manager_is_gone(self):
        """Takeover: the goal manager is `not-owner`, so the topic that declares it answers."""
        self._live_only("tm-1")
        (self.vault / "23 Topics" / "A Topic.md").write_text(
            "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]] — x\n",
            encoding="utf-8")
        self.page("A Goal", "claude_session_id: gm-gone\n")
        o = self.o.of_subject(str(self.vault), "A Goal")
        self.assertEqual("owner", o.verdict)
        self.assertEqual("tm-1", o.session_id)

    def test_a_goal_with_no_topic_and_no_live_manager_falls_to_the_fleet(self):
        """No goal manager and no topic: the fleet manager is the last live tier above it."""
        self._live_only()
        self.page("A Goal", "claude_session_id: gm-gone\n")
        o = self.o.of_subject(str(self.vault), "A Goal")
        self.assertEqual("not-owner", o.verdict)

    def _stopped(self, *subjects):
        """These subjects' loops read STOPPED — a deliberate stand-down; every other is OK."""
        self.o.loop_state = lambda subject, branch="goal", vault="": (
            ("STOPPED", "marker present") if subject in subjects else ("OK", ""))

    def test_a_stood_down_goal_manager_with_no_topic_is_not_an_owner(self):
        """The flip's other half: the SAME goal, its manager's loop STOPPED → `not-owner`.

        The session is still LIVE — a stand-down leaves the conversation open — so this pins
        that the verdict comes from the loop and never from the stamp alone.
        """
        self._live_only("gm-1")
        self._stopped("A Goal")
        self.page("A Goal", "claude_session_id: gm-1\n")
        o = self.o.of_subject(str(self.vault), "A Goal")
        self.assertEqual("not-owner", o.verdict)
        self.assertEqual("loop-stopped", o.reason)

    def test_a_stood_down_goal_manager_hands_its_goal_to_the_live_topic(self):
        """Crash vs close: a deliberate stand-down is not restarted — the topic takes over."""
        self._live_only("gm-1", "tm-1")
        self._stopped("A Goal")
        (self.vault / "23 Topics" / "A Topic.md").write_text(
            "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]] — x\n",
            encoding="utf-8")
        self.page("A Goal", "claude_session_id: gm-1\n")
        o = self.o.of_subject(str(self.vault), "A Goal")
        self.assertEqual("owner", o.verdict)
        self.assertEqual("tm-1", o.session_id)

    def test_an_unmeasurable_goal_manager_is_never_answered_by_the_topic(self):
        """`cannot-tell` hands nothing over: the live topic above is not consulted."""
        self.o.session_verdict = lambda sid: "LIVE" if sid == "tm-1" else "UNKNOWN"
        (self.vault / "23 Topics" / "A Topic.md").write_text(
            "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]] — x\n",
            encoding="utf-8")
        self.page("A Goal", "claude_session_id: gm-1\n")
        o = self.o.of_subject(str(self.vault), "A Goal")
        self.assertEqual("cannot-tell", o.verdict)
        self.assertEqual("gm-1", o.session_id)

    def test_declaring_topic_honours_the_topics_dir_override(self):
        """A caller pointing at a non-default topics folder is resolved against that folder."""
        self._live_only("tm-1")
        (self.vault / "custom-topics").mkdir()
        (self.vault / "custom-topics" / "A Topic.md").write_text(
            "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]]\n", encoding="utf-8")
        self.assertEqual("A Topic",
                         self.o.declaring_topic(str(self.vault), "A Goal", "custom-topics"))
        self.page("A Goal", "claude_session_id: gm-gone\n")
        o = self.o.of_subject(str(self.vault), "A Goal", "goal", topics_dir="custom-topics")
        self.assertEqual("owner", o.verdict)
        self.assertEqual("tm-1", o.session_id)

    def test_a_goal_caller_passing_the_goals_folder_as_directory_still_resolves(self):
        """The worker keep-alive resolves a goal against its GOALS folder passed as `directory`.
        `directory` must keep meaning the subject's folder, and the declaring topic must still
        resolve from the default topics folder."""
        self._live_only("tm-1")
        self.page("A Goal", "claude_session_id: gm-gone\n")
        (self.vault / "23 Topics" / "A Topic.md").write_text(
            "---\nclaude_session_id: tm-1\n---\n## Goals\n\n- [[A Goal]]\n", encoding="utf-8")
        o = self.o.of_subject(str(self.vault), "A Goal", "goal",
                              str(self.vault / "24 Goals"))
        self.assertEqual("owner", o.verdict)
        self.assertEqual("tm-1", o.session_id)

    def test_an_unreadable_topic_page_is_cannot_tell_not_not_owner(self):
        """A goal whose declaring-topic page cannot be read is unmeasurable, never `not-owner`.

        The topic page may record a live manager; a read failure must not license a second
        keeper. A broken symlink is used because the failure is real under root too — the
        repo's documented test environment — where `chmod 000` does not deny root.
        """
        link = self.vault / "23 Topics" / "A Topic.md"
        os.symlink(str(self.vault / "23 Topics" / "missing.md"), str(link))
        o = self.o.of_subject(str(self.vault), "A Goal")
        self.assertEqual("cannot-tell", o.verdict)
        self.assertEqual("topic-unreadable", o.reason)

    def test_of_subject_on_a_missing_page_is_not_an_owner(self):
        self._live_only()
        o = self.o.of_subject(str(self.vault), "No Such Goal")
        self.assertEqual("not-owner", o.verdict)
        self.assertEqual("no-session", o.reason)

    def test_an_unreadable_page_is_cannot_tell_not_not_owner(self):
        """THE INVARIANT THIS MODULE EXISTS FOR, pinned on the live topic branch.

        The page exists and may record a live manager; we simply could not read it. Answering
        `not-owner` would license a second keeper over a possibly-live manager — the very
        double-writer the module is written to withhold.
        """
        path = self.page("A Topic", "claude_session_id: tm-1\n", directory="23 Topics")
        path.write_bytes(b"---\nclaude_session_id: tm-1\n\xff\xfe not utf-8\n---\n")
        o = self.o.of_subject(str(self.vault), "A Topic", "topic")
        self.assertEqual("cannot-tell", o.verdict)
        self.assertEqual("page-unreadable", o.reason)
        self.assertIn("unreadable", o.detail)

    def test_an_unreadable_page_keeps_the_loop_fact_it_could_read(self):
        # The loop probe still runs, so a reader can see which subject was unmeasurable.
        # ⚠️ The page is a DIRECTORY named `<subject>.md`, not a `chmod 000` file: a
        # mode-based fixture passes as root, and the review container runs as root, so
        # `make test` would fail there while passing here.
        (self.vault / "23 Topics" / "A Topic.md").mkdir()
        o = self.o.of_subject(str(self.vault), "A Topic", "topic")
        self.assertEqual("cannot-tell", o.verdict)
        self.assertEqual("page-unreadable", o.reason)

    def test_an_unlistable_subject_folder_is_cannot_tell(self):
        """An unlistable FOLDER is not an absent page — it is a failed read.

        ⚠️ The override is a FILE, so `os.listdir` raises `NotADirectoryError` for any uid.
        A `chmod 000` directory would be listable as root, and the review container runs as
        root, so that fixture would pass here and fail there.
        """
        not_a_dir = self.vault / "23 Topics" / "A Topic.md"
        not_a_dir.write_text("x", encoding="utf-8")
        o = self.o.of_subject(str(self.vault), "A Topic", "topic", str(not_a_dir))
        self.assertEqual("cannot-tell", o.verdict)
        self.assertEqual("page-unreadable", o.reason)

    def test_a_missing_override_folder_is_a_known_absence(self):
        # The complement: a folder that is genuinely not there proves no page exists.
        o = self.o.of_subject(str(self.vault), "A Goal", "goal",
                              str(self.vault / "no-such-folder"))
        self.assertEqual("not-owner", o.verdict)

    def test_a_genuinely_absent_page_is_not_owner(self):
        # The complement of the two above: absence that was ESTABLISHED stays not-owner.
        self._live_only()
        o = self.o.of_subject(str(self.vault), "No Such Goal")
        self.assertEqual("not-owner", o.verdict)
        self.assertEqual("no-session", o.reason)


class KeeperForTest(unittest.TestCase):
    """`keeper_for` — which TIER keeps a row, the chain in one function.

    `of_subject` cannot answer this: on the goal branch it falls back to the declaring topic, so
    a caller reading only its verdict cannot tell which rung answered. The keeper resolver reads
    each rung's own page and returns the tier that owns it, skipping a missing tier entirely.
    """

    def setUp(self):
        self.o = load()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.vault = pathlib.Path(self.tmp.name)
        (self.vault / "24 Goals").mkdir(parents=True)
        (self.vault / "23 Topics").mkdir(parents=True)
        self._orig = (self.o.session_verdict, self.o.loop_state)
        self.addCleanup(self._restore)
        self.o.loop_state = lambda subject, branch="goal", vault="": ("OK", "")
        self.o.session_verdict = lambda sid: "ABSENT"

    def _restore(self):
        self.o.session_verdict, self.o.loop_state = self._orig

    def _live(self, *sessions):
        self.o.session_verdict = lambda sid: "LIVE" if sid in sessions else "ABSENT"

    def _goal(self, name, session):
        (self.vault / "24 Goals" / (name + ".md")).write_text(
            "---\nclaude_session_id: %s\n---\n" % session, encoding="utf-8")

    def _topic(self, name, session, goals):
        body = "".join("- [[%s]]\n" % g for g in goals)
        (self.vault / "23 Topics" / (name + ".md")).write_text(
            "---\nclaude_session_id: %s\n---\n## Goals\n\n%s" % (session, body),
            encoding="utf-8")

    def keeper(self, **kw):
        return self.o.keeper_for(str(self.vault), **kw)

    def test_goal_manager_owner_keeps_the_goal(self):
        self._live("gm-1")
        self._goal("A Goal", "gm-1")
        self.assertEqual("goal", self.keeper(goals=["A Goal"]))

    def test_goal_manager_alone_with_no_topic_running_keeps_the_goal(self):
        """The partial tree: the topic declares the goal but its manager is not running."""
        self._live("gm-1")
        self._goal("A Goal", "gm-1")
        self._topic("A Topic", "tm-gone", ["A Goal"])
        self.assertEqual("goal", self.keeper(goals=["A Goal"]))

    def test_goal_manager_gone_hands_to_the_declaring_topic(self):
        self._live("tm-1")
        self._goal("A Goal", "gm-gone")
        self._topic("A Topic", "tm-1", ["A Goal"])
        self.assertEqual("topic", self.keeper(goals=["A Goal"]))

    def test_goal_manager_and_topic_both_gone_falls_to_fleet(self):
        self._goal("A Goal", "gm-gone")
        self._topic("A Topic", "tm-gone", ["A Goal"])
        self.assertEqual("fleet", self.keeper(goals=["A Goal"]))

    def test_goal_with_no_topic_and_no_manager_falls_to_fleet(self):
        self._goal("A Goal", "gm-gone")
        self.assertEqual("fleet", self.keeper(goals=["A Goal"]))

    def test_goal_manager_returning_takes_the_row_back(self):
        """Hand-back: once the goal manager reads owner again it beats a live topic."""
        self._live("gm-1", "tm-1")
        self._goal("A Goal", "gm-1")
        self._topic("A Topic", "tm-1", ["A Goal"])
        self.assertEqual("goal", self.keeper(goals=["A Goal"]))

    def test_goal_less_task_under_a_live_topic_keeps_the_topic(self):
        self._live("tm-1")
        self._topic("A Topic", "tm-1", [])
        self.assertEqual("topic", self.keeper(task_topics=["A Topic"]))

    def test_goal_less_task_under_a_dead_topic_falls_to_fleet(self):
        self._topic("A Topic", "tm-gone", [])
        self.assertEqual("fleet", self.keeper(task_topics=["A Topic"]))

    def test_an_undecidable_goal_manager_stops_the_walk(self):
        """SC9: `cannot-tell` hands nothing up — the topic is never asked, the fleet never acts."""
        self.o.session_verdict = lambda sid: "UNKNOWN"
        self._goal("A Goal", "gm-1")
        self._topic("A Topic", "tm-1", ["A Goal"])
        tier, own, _ = self.o.keeper_detail(str(self.vault), goals=["A Goal"])
        self.assertEqual("goal", tier)
        self.assertTrue(own.is_cannot_tell)

    def test_a_wrong_branch_goal_manager_hands_the_row_to_the_declaring_topic(self):
        """SC3: WRONG-BRANCH proves THIS tier is not the keeper, so the walk continues."""
        self.o.loop_state = lambda subject, branch="goal", vault="": (
            ("WRONG-BRANCH", "") if subject == "A Goal" else ("OK", ""))
        self._live("gm-1", "tm-1")
        self._goal("A Goal", "gm-1")
        self._topic("A Topic", "tm-1", ["A Goal"])
        tier, own, _ = self.o.keeper_detail(str(self.vault), goals=["A Goal"])
        self.assertEqual("topic", tier)
        self.assertFalse(own.is_cannot_tell)

    def test_an_unarmed_goal_manager_hands_the_row_to_the_declaring_topic(self):
        """SC3: UNARMED proves no keeper is running, so the walk continues (operator ruling)."""
        self.o.loop_state = lambda subject, branch="goal", vault="": (
            ("UNARMED", "") if subject == "A Goal" else ("OK", ""))
        self._live("gm-1", "tm-1")
        self._goal("A Goal", "gm-1")
        self._topic("A Topic", "tm-1", ["A Goal"])
        tier, own, _ = self.o.keeper_detail(str(self.vault), goals=["A Goal"])
        self.assertEqual("topic", tier)
        self.assertFalse(own.is_cannot_tell)

    def test_a_sleeping_goal_manager_still_stops_the_walk(self):
        """SC3: SLEEPING is deliberately not running — it re-arms itself, so no handover."""
        self.o.loop_state = lambda subject, branch="goal", vault="": ("SLEEPING", "")
        self._live("tm-1")
        self._goal("A Goal", "gm-1")
        self._topic("A Topic", "tm-1", ["A Goal"])
        tier, own, _ = self.o.keeper_detail(str(self.vault), goals=["A Goal"])
        self.assertEqual("goal", tier)
        self.assertEqual("loop-sleeping", own.reason)

    def test_every_cannot_tell_reason_is_assigned_to_a_bucket(self):
        """SC3: a new cannot-tell reason cannot land undecided.

        The literal vocabulary is read from the source, so a reason added there without a
        bucket fails here rather than shipping as a silently-unowned row.
        """
        import re
        src = (_HERE.parent / "owner.py").read_text(encoding="utf-8")
        reasons = set(re.findall(r'CANNOT_TELL, "([^"]+)"', src))
        self.assertTrue(reasons, "no CANNOT_TELL reasons found — the regex is blind")
        stops = {"loop-sleeping", "loop-invalid", "loop-unreadable",
                 "page-unreadable", "topic-unreadable", "session-undecidable", "loop-unread",
                 "page records no session"}
        for reason in reasons:
            self.assertTrue(reason in self.o.HANDS_UP or reason in stops,
                            f"{reason!r} is in no bucket")

    def test_an_undecidable_topic_manager_stops_the_walk(self):
        self.o.session_verdict = lambda sid: "UNKNOWN" if sid == "tm-1" else "ABSENT"
        self._goal("A Goal", "gm-gone")
        self._topic("A Topic", "tm-1", ["A Goal"])
        tier, own, _ = self.o.keeper_detail(str(self.vault), goals=["A Goal"])
        self.assertEqual("topic", tier)
        self.assertTrue(own.is_cannot_tell)

    def test_the_cli_keeper_verb_prints_the_tier(self):
        self._live("gm-1")
        self._goal("A Goal", "gm-1")
        out = io.StringIO()
        with redirect_stdout(out):
            rc = self.o.main(["--keeper", "--vault", str(self.vault), "--goal", "A Goal"])
        self.assertEqual(0, rc)
        lines = out.getvalue().splitlines()
        self.assertEqual("goal", lines[0])
        self.assertEqual(["goal", "owner", "live-armed", "gm-1"], lines[1].split("\t")[:4])

    def test_the_cli_keeper_verb_names_the_fleet_with_no_rung_detail(self):
        self._goal("A Goal", "gm-gone")
        out = io.StringIO()
        with redirect_stdout(out):
            rc = self.o.main(["--keeper", "--vault", str(self.vault), "--goal", "A Goal"])
        self.assertEqual(0, rc)
        self.assertEqual(["fleet"], out.getvalue().splitlines())

    def test_the_cli_keeper_verb_says_cannot_tell_instead_of_naming_a_tier(self):
        """An undecidable rung must not read as `goal` or `topic` on line 1.

        A round acts on line 1. Printing the rung's tier for a `cannot-tell` read would make an
        unmeasurable goal manager render as a live one, and an unmeasurable topic manager read
        as a licence for the topic round to take the goal's workers over.
        """
        self.o.session_verdict = lambda sid: "UNKNOWN" if sid == "tm-1" else "ABSENT"
        self._goal("A Goal", "gm-gone")
        self._topic("A Topic", "tm-1", ["A Goal"])
        out = io.StringIO()
        with redirect_stdout(out):
            rc = self.o.main(["--keeper", "--vault", str(self.vault), "--goal", "A Goal"])
        self.assertEqual(0, rc)
        lines = out.getvalue().splitlines()
        self.assertEqual("cannot-tell", lines[0])
        self.assertEqual(["topic", "cannot-tell"], lines[1].split("\t")[:2])

    def test_the_cli_keeper_verb_requires_a_vault(self):
        err = io.StringIO()
        with redirect_stderr(err):
            rc = self.o.main(["--keeper", "--goal", "A Goal"])
        self.assertEqual(2, rc)
        self.assertIn("--vault", err.getvalue())


class CallerAnchoredTest(unittest.TestCase):
    """`of_caller` — does THIS session own THIS subject?

    ⚠️ **`of_session()` cannot answer this and its verdict must never be reused for it.** It
    asks whether the CALLER is live and whether the NAMED SUBJECT's loop is armed, so a live
    foreign worker facing an armed topic reads `owner`. A stand-down guard built on that verdict
    is inert for exactly the population it exists to stop, which is why the identity comparison
    lives here instead.
    """

    def setUp(self):
        self.o = load()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.vault = pathlib.Path(self.tmp.name)
        (self.vault / "24 Goals").mkdir(parents=True)
        (self.vault / "25 Tasks").mkdir(parents=True)

    def page(self, name, front, directory="24 Goals"):
        path = self.vault / directory / (name + ".md")
        path.write_text("---\n" + front + "---\n# Success Criteria\n", encoding="utf-8")
        return path

    def test_the_page_recording_the_caller_is_an_owner(self):
        self.page("A Goal", "claude_session_id: caller-1\n")
        o = self.o.of_caller("caller-1", str(self.vault), "A Goal")
        self.assertEqual("owner", o.verdict)
        self.assertEqual("caller-anchored", o.reason)

    def test_a_page_recording_another_session_is_not_an_owner(self):
        # The case the whole guard exists for: the caller is live, the subject's loop is armed,
        # and `of_session` would still say `owner` — this must not.
        self.page("A Goal", "claude_session_id: someone-else\n")
        o = self.o.of_caller("caller-1", str(self.vault), "A Goal")
        self.assertEqual("not-owner", o.verdict)

    def test_a_short_prefix_of_the_anchor_resolves(self):
        # Callers pass `sid8` and roster `[ref]` prefixes; a 6+ char unique prefix is an
        # identity claim, exactly as `liveness-oracle.py --check` accepts one.
        self.page("A Goal", "claude_session_id: 30fae0ae-1111-2222-3333-444455556666\n")
        o = self.o.of_caller("30fae0ae", str(self.vault), "A Goal")
        self.assertEqual("owner", o.verdict)

    def test_a_page_recording_no_session_is_cannot_tell(self):
        self.page("A Goal", "status: in_progress\n")
        o = self.o.of_caller("caller-1", str(self.vault), "A Goal")
        self.assertEqual("cannot-tell", o.verdict)

    def test_a_missing_page_is_not_an_owner(self):
        o = self.o.of_caller("caller-1", str(self.vault), "No Such Goal")
        self.assertEqual("not-owner", o.verdict)

    def test_an_unreadable_page_is_cannot_tell(self):
        path = self.page("A Goal", "claude_session_id: caller-1\n")
        path.write_bytes(b"---\nclaude_session_id: caller-1\n\xff\xfe not utf-8\n---\n")
        o = self.o.of_caller("caller-1", str(self.vault), "A Goal")
        self.assertEqual("cannot-tell", o.verdict)

    def test_the_task_branch_resolves_a_task_page(self):
        self.page("A Task", "claude_session_id: caller-1\n", directory="25 Tasks")
        o = self.o.of_caller("caller-1", str(self.vault), "A Task", "task")
        self.assertEqual("owner", o.verdict)


class VaultRootTest(unittest.TestCase):
    """`vault_root` maps a registration's vault NAME to the root path `--state` needs."""

    def setUp(self):
        self.o = load()
        self._orig = self.o._VAULT_ROOTS
        self.addCleanup(self._restore)

    def _restore(self):
        self.o._VAULT_ROOTS = self._orig

    def test_an_absolute_path_passes_through(self):
        self.assertEqual("/tmp/v", self.o.vault_root("/tmp/v"))

    def test_a_name_maps_through_vault_cli_config(self):
        self.o._VAULT_ROOTS = None
        done = types.SimpleNamespace(
            returncode=0,
            stdout=json.dumps([{"name": "private-personal", "path": "/p"}]),
        )
        with mock.patch.object(self.o.subprocess, "run", return_value=done):
            self.assertEqual("/p", self.o.vault_root("private-personal"))

    def test_an_unknown_name_is_empty(self):
        self.o._VAULT_ROOTS = {}
        self.assertEqual("", self.o.vault_root("nope"))

    def test_a_name_matches_case_insensitively(self):
        self.o._VAULT_ROOTS = {"private-personal": "/p"}
        self.assertEqual("/p", self.o.vault_root("Private-Personal"))

    def test_an_empty_value_is_empty(self):
        self.assertEqual("", self.o.vault_root(""))

    def test_an_unreadable_config_maps_nothing(self):
        self.o._VAULT_ROOTS = None
        with mock.patch.object(self.o.subprocess, "run", side_effect=OSError("no vault-cli")):
            self.assertEqual("", self.o.vault_root("private-personal"))


if __name__ == "__main__":
    unittest.main()
