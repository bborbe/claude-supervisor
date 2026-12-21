#!/usr/bin/env python3
"""Tests for scripts/adopt-orphans.py.

Each case guards a way the adoption can silently do the wrong thing:

  * a worker whose manager is GONE is adopted; one whose manager is still live is not --
    the negative control for the whole script, since adopting a live manager's workers
    would take their gates away from the manager that exists to route them.
  * a spawner that is itself a worker is not a manager. `is_manager` is imported from the
    filter rather than reimplemented, and this pins the import: a spawner with a ledger
    record and no `role` reads as a worker, so its workers are not stranded.
  * a DEAD worker is not adopted. It holds no gate, and counting it would inflate the
    tick's adoption line with sessions nothing routes to.
  * the successor branch is resolved by SUBJECT, and every ambiguous shape falls back
    rather than picking: exactly one match adopts, two matches fall back to the tick's own
    session. Ambiguity is the case a "pick the first" implementation gets wrong, and it
    gets it wrong silently by silencing one of the two managers.
  * an unreadable registry is UNKNOWN, not empty. Reading it as empty makes every manager
    look exited and hands the whole fleet's workers to the fallback on no evidence.
  * a claim HELD by a live manager is the single-owner guarantee, not a failure -- it is
    reported apart from the adoption count and never taken over.
  * `--dry-run` writes nothing.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import contextlib
import importlib.util
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest

import endpoint_fixture  # noqa: E402
from endpoint_fixture import FixtureEndpoint, ledger_row  # noqa: E402

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "adopt-orphans.py")

_spec = importlib.util.spec_from_file_location("adopt_orphans", _SCRIPT)
ao = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ao)

# The tick's own session -- the fallback adopter.
ME = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
# An exited manager: in the ledger as a manager (no record of its own), absent from the registry.
EXITED = "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"
# A live same-subject successor.
SUCCESSOR = "cccccccc-3333-4333-8333-cccccccccccc"
# A second live session recording the SAME subject -- makes the successor ambiguous.
RIVAL = "dddddddd-4444-4444-8444-dddddddddddd"
# A live manager serving a different subject.
PEER = "eeeeeeee-5555-4555-8555-eeeeeeeeeeee"
# A live worker spawned by EXITED.
WORKER = "ffffffff-6666-4666-8666-ffffffffffff"
# A live worker spawned by PEER.
PEER_WORKER = "99999999-7777-4777-8777-999999999999"

SUBJECT = "Manager Layer"


class Base(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp(prefix="adopt-orphans-test-")
        # ⚠️ **The ledger is a fixture ENDPOINT now, not a directory.** `spawn-ledger.py`
        # reads `GET /api/1.0/session-ledger`, so a case that still planted `<sid>.json` in a
        # temp dir would assert against a ledger the script never opens — and would pass on a
        # round that found nothing. The other three stores (registry, heartbeat, subjects)
        # stay files, because none of them moved.
        self.endpoint = FixtureEndpoint()
        self.addCleanup(self.endpoint.__exit__, None, None, None)
        self.registry_dir = os.path.join(self.tmp, "registry")
        self.heartbeat_dir = os.path.join(self.tmp, "heartbeat")
        self.subjects_dir = os.path.join(self.tmp, "worker-manager")
        # ⚠️ **The stand-down store must never be the operator's real one.** A
        # `<branch>--<slug>.stopped` marker there would skip a case for the wrong reason,
        # and a case that planted one would stand a live manager down.
        self.state_dir = os.path.join(self.tmp, "sweep-gate")
        self.vault = os.path.join(self.tmp, "vault")
        for path in (self.registry_dir, self.heartbeat_dir, self.subjects_dir, self.state_dir,
                     os.path.join(self.vault, "24 Goals")):
            os.makedirs(path)
        # ⚠️ **Both halves of the store redirection.** `run_script()` passes the env var to
        # the subprocess, and the in-process `ao.main()` cases read the module attribute —
        # which is captured at import, so the env var alone cannot move it. Without this a
        # real `goal--manager-layer.stopped` in the operator's store would skip a case for
        # a reason the case never set up.
        self._saved_state = os.environ.get("MANAGER_LIVENESS_STATE_DIR")
        os.environ["MANAGER_LIVENESS_STATE_DIR"] = self.state_dir
        self.addCleanup(self._restore_state)
        self.claims_file = os.path.join(self.tmp, "ownership-claims.json")
        self._pids = 0

    def _restore_state(self):
        if self._saved_state is None:
            os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)
        else:
            os.environ["MANAGER_LIVENESS_STATE_DIR"] = self._saved_state

    def spawn(self, session_id, parent=None, role=None):
        """A spawn ledger row. `role` is written only when given.

        ⚠️ **A WIRE row on the fixture, not a file record.** The spawn edge is
        `spawner_session_id` on the wire and was `parent_session` in the file, and the row is
        written with the wire name because that is what the store serves — a case that planted
        the old spelling would exercise the reader's back-compat arm instead of the path the
        fleet actually takes.
        """
        record = ledger_row(session_id, label=session_id[:8], spawner_session_id=parent or "")
        if role:
            record["role"] = role
        else:
            # ⚠️ ABSENT, not `agent`. The filter's `is_manager` excludes only an explicit
            # `manager`, so both read the same there — but the cases below say what they mean,
            # and `ledger_row`'s `agent` default would quietly replace "no role field at all"
            # with a declared one, which is the shape the pre-field records have.
            record.pop("role", None)
        self.endpoint.add_ledger_row(record)

    def live(self, session_id, status="running", entrypoint="sdk-cli"):
        """A registry entry -- the liveness channel that answers for an interactive session.

        `status` is the registry's own field: `waiting` is what makes a worker PARKED, and
        the parked cases below set it to pin E13's population.
        """
        self._pids += 1
        with open(
            os.path.join(self.registry_dir, "%d.json" % self._pids), "w", encoding="utf-8"
        ) as fh:
            json.dump(
                {
                    "sessionId": session_id,
                    "pid": self._pids,
                    "status": status,
                    "entrypoint": entrypoint,
                },
                fh,
            )

    def subject(self, session_id, text):
        """A subject-resolution record, as `docs/subject-resolution.md` § Recording writes it."""
        with open(
            os.path.join(self.subjects_dir, session_id + ".json"), "w", encoding="utf-8"
        ) as fh:
            json.dump(
                {"subject": text, "vault": self.vault, "branch": "topic", "resolved_at": "x"}, fh
            )

    def run_script(self, *extra):
        return subprocess.run(
            [
                sys.executable,
                _SCRIPT,
                "--self",
                ME,
                "--endpoint",
                self.endpoint.url,
                "--registry-dir",
                self.registry_dir,
                "--heartbeat-dir",
                self.heartbeat_dir,
                "--subjects-dir",
                self.subjects_dir,
                "--claims-file",
                self.claims_file,
            ]
            + list(extra),
            capture_output=True,
            text=True,
            env=dict(os.environ, MANAGER_LIVENESS_STATE_DIR=self.state_dir),
        )

    def holders(self):
        try:
            with open(self.claims_file, encoding="utf-8") as fh:
                data = json.load(fh)
        except (OSError, ValueError):
            return {}
        return {sid: entry.get("manager") for sid, entry in data.get("claims", {}).items()}

    def note(self, session_id):
        with open(self.claims_file, encoding="utf-8") as fh:
            data = json.load(fh)
        return data["claims"][session_id].get("note")


class Stranding(Base):
    """Who counts as stranded. Adopt a live worker whose manager is gone -- nobody else."""

    def test_live_worker_under_exited_manager_is_adopted(self):
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER)
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("manager %s exited" % EXITED[:8], proc.stdout)
        self.assertIn("1 workers adopted from exited manager %s" % EXITED[:8], proc.stdout)
        self.assertEqual(self.holders().get(WORKER), ME)
        self.assertEqual(self.note(WORKER), "adopted from exited manager %s" % EXITED[:8])
        self.assertIn("adopted by %s (fallback)" % ME[:8], proc.stdout)

    def test_worker_under_live_manager_is_untouched(self):
        """The negative control: a live manager keeps its own workers' gates."""
        self.spawn(PEER, role="manager")
        self.spawn(PEER_WORKER, parent=PEER)
        self.live(PEER)
        self.live(PEER_WORKER)
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertNotIn("exited", proc.stdout)
        self.assertEqual(self.holders(), {})

    def test_worker_whose_spawner_is_a_worker_is_untouched(self):
        """A record with no `role` reads as a worker, so its children are not stranded."""
        self.spawn(PEER)  # has its own record, no role -> worker
        self.spawn(PEER_WORKER, parent=PEER)
        self.live(PEER)
        self.live(PEER_WORKER)
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(self.holders(), {})

    def test_dead_worker_is_not_adopted(self):
        """A worker that also exited holds no gate; adopting it would inflate the count."""
        self.spawn(WORKER, parent=EXITED)
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(self.holders(), {})

    def test_worker_with_no_spawner_is_not_adopted(self):
        self.spawn(WORKER)
        self.live(WORKER)
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(self.holders(), {})


class AdopterResolution(Base):
    """Successor when exactly one matches, fallback otherwise -- never a guess."""

    def _stranded(self):
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER)

    def test_unique_same_subject_successor_adopts(self):
        self._stranded()
        self.subject(EXITED, SUBJECT)
        self.subject(SUCCESSOR, SUBJECT)
        self.live(SUCCESSOR)
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(self.holders().get(WORKER), SUCCESSOR)

    def test_successor_branch_is_named_on_its_own_line(self):
        """The round must say WHICH branch resolved -- the rule's headline decision.

        Without this the count line is the same whether a successor took the workers or
        the tick session did, and the operator cannot recover it without a second command.
        """
        self._stranded()
        self.subject(EXITED, SUBJECT)
        self.subject(SUCCESSOR, SUBJECT)
        self.live(SUCCESSOR)
        proc = self.run_script()
        self.assertIn("adopted by %s (successor)" % SUCCESSOR[:8], proc.stdout)

    def test_subject_match_is_case_and_whitespace_folded(self):
        self._stranded()
        self.subject(EXITED, "  manager   layer ")
        self.subject(SUCCESSOR, "Manager Layer")
        self.live(SUCCESSOR)
        self.run_script()
        self.assertEqual(self.holders().get(WORKER), SUCCESSOR)

    def test_ambiguous_successor_falls_back(self):
        """Two same-subject managers are indistinguishable -- picking one silences the other."""
        self._stranded()
        self.subject(EXITED, SUBJECT)
        self.subject(SUCCESSOR, SUBJECT)
        self.subject(RIVAL, SUBJECT)
        self.live(SUCCESSOR)
        self.live(RIVAL)
        self.run_script()
        self.assertEqual(self.holders().get(WORKER), ME)

    def test_missing_subject_file_falls_back(self):
        """The common case: a manager that armed no loop writes no subject record."""
        self._stranded()
        self.subject(SUCCESSOR, SUBJECT)
        self.live(SUCCESSOR)
        self.run_script()
        self.assertEqual(self.holders().get(WORKER), ME)

    def test_different_subject_does_not_adopt(self):
        self._stranded()
        self.subject(EXITED, "Manager Layer")
        self.subject(SUCCESSOR, "Attention Routing")
        self.live(SUCCESSOR)
        self.run_script()
        self.assertEqual(self.holders().get(WORKER), ME)


class Refusal(Base):
    """Unknown is not empty. Never move ownership on evidence nobody has."""

    def test_unreadable_ledger_store_refuses(self):
        """The third exit-1 arm, and the one whose mechanism is least obvious.

        The reader answers `None` for a store it could not read and `{}` for one it read that
        holds nothing, and this script must not collapse them: adopting on spawn edges it
        never read would move ownership on no evidence, while an empty store is a real answer
        that exits 0. The rendering contract says only the registry/heartbeat arm is a
        liveness-unknown reading; without this case that distinction is enforced by prose
        alone, and a regression swapping the two arms would pass a green suite.

        ⚠️ **Driven through the store's own failure mode — a 500 on the ledger route — not a
        chmodded directory.** The ledger is an endpoint now, so a path-shaped fixture would
        exercise nothing the script reads and this case would pass on a script that never
        consulted the store at all.
        """
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER)
        self.endpoint.ledger_status = 500
        proc = self.run_script()
        self.assertEqual(proc.returncode, 1)
        self.assertIn("spawn ledger endpoint unreadable", proc.stderr)
        self.assertEqual(self.holders(), {})

    def test_empty_ledger_is_a_clean_round_not_a_refusal(self):
        """The control for the arm above: present-and-empty exits 0, and says so."""
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("exited managers with live workers: 0", proc.stderr)

    def test_unreadable_registry_refuses(self):
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER)
        proc = self.run_script("--registry-dir", os.path.join(self.tmp, "does-not-exist"))
        self.assertEqual(proc.returncode, 1)
        self.assertIn("liveness is unknown", proc.stderr)
        self.assertEqual(self.holders(), {})

    def test_missing_self_id_refuses(self):
        env = dict(os.environ)
        env.pop("CLAUDE_CODE_SESSION_ID", None)
        env.pop("CLAUDE_SESSION_ID", None)
        proc = subprocess.run(
            [
                sys.executable,
                _SCRIPT,
                "--endpoint",
                self.endpoint.url,
                "--registry-dir",
                self.registry_dir,
                "--heartbeat-dir",
                self.heartbeat_dir,
            ],
            capture_output=True,
            text=True,
            env=env,
        )
        self.assertEqual(proc.returncode, 1)
        self.assertIn("no tick session id", proc.stderr)


class Claiming(Base):
    """The claim store is the record, and the single-owner guarantee is never overridden."""

    def setUp(self):
        super().setUp()
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER)

    def test_held_claim_is_reported_apart_and_not_taken_over(self):
        """The exit-3 branch, driven in-process.

        It cannot be reached through the CLI against a fixture: `ownership-claim.py`
        resolves the holder's liveness against the REAL registry and offers no override,
        so a fixture holder always reads as gone and is taken over. Patching `claim` keeps
        the test on this script's handling of exit 3 -- which is what is under test -- and
        leaves the sibling's own decision to its own suite.
        """
        calls = []

        def held(session_id, manager, note, claims_file=None):
            calls.append((session_id, manager))
            return ao.HELD, "held by eeeeeeee"

        original = ao.claim
        ao.claim = held
        try:
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                code = ao.main(
                    [
                        "--self",
                        ME,
                        "--endpoint",
                        self.endpoint.url,
                        "--registry-dir",
                        self.registry_dir,
                        "--heartbeat-dir",
                        self.heartbeat_dir,
                        "--subjects-dir",
                        self.subjects_dir,
                        "--claims-file",
                        self.claims_file,
                    ]
                )
        finally:
            ao.claim = original
        self.assertEqual(code, 0)
        self.assertIn("1 workers already held by a live manager", out.getvalue())
        self.assertIn("0 workers adopted from exited manager", out.getvalue())
        self.assertEqual(calls, [(WORKER, ME)])
        self.assertEqual(self.holders(), {})

    def test_settled_worker_is_not_re_reported_on_a_later_tick(self):
        """The tick after the adoption must be QUIET.

        The stranded set comes from the spawn edge, which does not change when a worker is
        adopted -- the manager stays exited. Without the claims read, every later tick
        reprints the same exit line and a zero adoption count forever.
        """
        self.run_script()
        self.assertEqual(self.holders().get(WORKER), ME)
        self.live(ME)  # the adopting manager is live, as it is in production
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(proc.stdout, "")

    def test_claim_held_by_a_gone_manager_is_not_settled(self):
        """A dead holder is not ownership -- the filter fails open on one, and so does this.

        ⚠️ **Asserts that the row is REPORTED, never that the claim was taken over.** The
        takeover is `ownership-claim.py`'s decision, and it resolves the holder's liveness
        against the REAL registry, which it offers no override for. In an environment
        without one it correctly refuses (`registry unreadable -- liveness unknown, not
        taking over`) and answers HELD, so a takeover assertion passes on a laptop and
        fails in CI. Measured 2026-10-06: exactly that, one failure out of 1682.

        The pair with `test_settled_worker_is_not_re_reported_on_a_later_tick` is what
        discriminates: that one holds the claim with a LIVE holder and asserts silence,
        this one holds it with a dead holder and asserts the row still prints. An
        implementation that settled on any claim at all fails this one; one that settled
        on none fails that one.
        """
        with open(self.claims_file, "w", encoding="utf-8") as fh:
            json.dump(
                {
                    "version": 1,
                    "claims": {
                        WORKER: {
                            "session": WORKER,
                            "manager": "00000000-0000-4000-8000-000000000000",
                        }
                    },
                },
                fh,
            )
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("manager %s exited" % EXITED[:8], proc.stdout)

    def test_dry_run_claims_nothing(self):
        proc = self.run_script("--dry-run")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("1 workers adopted from exited manager %s" % EXITED[:8], proc.stdout)
        self.assertEqual(self.holders(), {})

    def test_spawn_edge_is_never_rewritten(self):
        """Adoption is a claim, not a re-parent -- the filter documents re-parenting as
        falsifying provenance, so the ledger row must survive the adoption intact.

        ⚠️ **The row is read back from the STORE, which is the same claim the file version
        made** — and a stronger one: the store is what every reader consults now, so a
        re-parent that edited only a local copy would be invisible here and visible to the
        fleet.
        """
        self.run_script()
        self.assertEqual(self.endpoint.ledger_by_id[WORKER]["spawner_session_id"], EXITED)


class Counting(Base):
    def test_two_workers_one_manager_counts_twice_on_one_exit_line(self):
        for worker in (WORKER, PEER_WORKER):
            self.spawn(worker, parent=EXITED)
            self.live(worker)
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertEqual(proc.stdout.count("manager %s exited" % EXITED[:8]), 1)
        self.assertIn("2 workers adopted from exited manager %s" % EXITED[:8], proc.stdout)


class Parked(Base):
    """E13 — a parked worker's prompt died with its spawner, so the recovery is a RESUME.

    Adoption gives the worker an owner for its next gate; it cannot answer the one the
    worker is sitting on, because that request lived in the spawner's own process. The
    line exists so a round cannot read `adopted: 1` as `recovered`.
    """

    def test_a_waiting_worker_is_reported_as_parked(self):
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER, status="waiting")
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn(
            "parked: %s -- its prompt died with the spawner; resume it" % WORKER[:8],
            proc.stdout,
        )

    def test_a_busy_worker_is_not_parked(self):
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER, status="busy")
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertNotIn("parked:", proc.stdout)

    def test_a_parked_TAB_worker_is_never_resumed(self):
        # Its transport is the pane, which outlived the spawner: nothing about its prompt
        # is orphaned, and a resume would put a second process on a live conversation.
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER, status="waiting", entrypoint="cli")
        proc = self.run_script()
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertNotIn("parked:", proc.stdout)

    def test_a_worker_with_no_registry_record_is_not_parked(self):
        self.assertEqual(ao.parked_workers(["nobody"], {}), [])


class StoodDown(Base):
    """SC4 — a stood-down subject's stranded workers are not adopted, and the skip is named.

    `/supervisor:stop` says the subject's work is not to be picked up; adopting its
    workers would hand that work to a new owner and re-open it by another door. The skip
    must be REPORTED: a silent one is indistinguishable from a leg that found nothing.
    """

    def marker(self, name):
        with open(os.path.join(self.state_dir, name), "w", encoding="utf-8") as fh:
            fh.write("2026-11-12T20:45:58+0100\n")

    def stopped_page(self, subject=SUBJECT, running="false"):
        with open(os.path.join(self.vault, "24 Goals", subject + ".md"), "w",
                  encoding="utf-8") as fh:
            fh.write("---\nrunning: %s\n---\n" % running)

    def test_a_stood_down_subject_is_skipped_and_named(self):
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER)
        self.subject(EXITED, SUBJECT)
        self.stopped_page()

        proc = self.run_script("--json")

        self.assertEqual(proc.returncode, 0, proc.stderr)
        rows = json.loads(proc.stdout)
        self.assertEqual(rows[0]["adopted"], [])
        self.assertEqual(rows[0]["skipped"]["subject"], SUBJECT.lower())
        self.assertEqual(rows[0]["skipped"]["marker"], "running: false")
        self.assertEqual(self.holders(), {})

    def test_the_text_line_names_the_subject_and_the_marker(self):
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER)
        self.subject(EXITED, SUBJECT)
        self.stopped_page()

        proc = self.run_script()

        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn(
            'skipped: manager %s — subject "%s" stood down (running: false)'
            % (EXITED[:8], SUBJECT.lower()),
            proc.stdout,
        )
        self.assertNotIn("workers adopted", proc.stdout)

    def test_clearing_the_marker_adopts_again(self):
        """The other direction — a skip that fires on everything passes the first two."""
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER)
        self.subject(EXITED, SUBJECT)
        self.stopped_page(running="true")

        proc = self.run_script("--json")

        self.assertEqual(proc.returncode, 0, proc.stderr)
        rows = json.loads(proc.stdout)
        self.assertEqual(rows[0]["adopted"], [WORKER])
        self.assertNotIn("skipped", rows[0])

    def test_an_unresolvable_vault_fails_closed_and_skips(self):
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER)
        with open(os.path.join(self.subjects_dir, EXITED + ".json"), "w",
                  encoding="utf-8") as fh:
            json.dump({"subject": SUBJECT, "vault": "unknown-vault", "branch": "topic"}, fh)

        proc = self.run_script("--json")

        self.assertEqual(proc.returncode, 0, proc.stderr)
        rows = json.loads(proc.stdout)
        self.assertEqual(rows[0]["adopted"], [])
        self.assertEqual(rows[0]["skipped"]["marker"], "vault unresolved")
        self.assertEqual(self.holders(), {})

    def test_a_legacy_stopped_marker_no_longer_stands_the_subject_down(self):
        self.spawn(WORKER, parent=EXITED)
        self.live(WORKER)
        self.subject(EXITED, SUBJECT)
        self.marker("goal--manager-layer.stopped")

        proc = self.run_script("--json")

        self.assertEqual(proc.returncode, 0, proc.stderr)
        rows = json.loads(proc.stdout)
        self.assertEqual(rows[0]["adopted"], [WORKER])
        self.assertNotIn("skipped", rows[0])


class WrapperTimeout(unittest.TestCase):
    def test_the_wrapper_timeout_sits_above_the_go_ps_budget(self):
        """The outer timeout must outlive the Go session-identity ps budget, never equal it."""
        prior = os.environ.pop("SUPERVISOR_PS_BUDGET", None)
        try:
            self.assertGreater(ao._go_timeout(), 20.0)
            os.environ["SUPERVISOR_PS_BUDGET"] = "35"
            self.assertGreater(ao._go_timeout(), 35.0)
            os.environ["SUPERVISOR_PS_BUDGET"] = "nan"
            self.assertGreater(ao._go_timeout(), 20.0)
        finally:
            os.environ.pop("SUPERVISOR_PS_BUDGET", None)
            if prior is not None:
                os.environ["SUPERVISOR_PS_BUDGET"] = prior


if __name__ == "__main__":
    unittest.main()
