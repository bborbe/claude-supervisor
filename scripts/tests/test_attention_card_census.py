#!/usr/bin/env python3
"""Tests for scripts/attention-card-census.py.

Pins the three claims the task's SCs rest on:
  * SC1 — one command produces the class table for a window (classify + aggregate).
  * SC3 — no card body reaches disk (a marker string in a fixture body is absent
    from every output file).
  * SC4 — an unresolvable producer is `unknown`, never defaulted to a tier.

Plus the completeness assertion: a duplicate page and a max-pages hit both refuse.
And the narrowed class: an operator-word payload (merge / deploy / release / secret /
token / prod) is operator-only, a routine approve stays `manager-answerable`, and the
word set is the one shared module the placement probe also resolves.
"""

import importlib.util
import json
import os
import tempfile
import unittest
from datetime import datetime, timezone

HERE = os.path.dirname(os.path.abspath(__file__))
SPEC = importlib.util.spec_from_file_location(
    "attention_card_census", os.path.join(HERE, "..", "attention-card-census.py")
)
CENSUS = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(CENSUS)


def card(**kw):
    base = {
        "item_id": "id-000",
        "asked_at": "2026-11-27T10:00:00+00:00",
        "created_at": "2026-11-27T10:00:00+00:00",
        "answered_at": "2026-11-27T10:01:00+00:00",
        "answered_by": "attention-board",
        "options": [{"value": "done"}],
        "interrupt_class": "approve",
        "provenance_class": "explicit",
        "payload": "continue?",
        "producer_id": "",
    }
    base.update(kw)
    return base


class Classify(unittest.TestCase):
    def test_each_class(self):
        cases = {
            "noise": card(options=[]),
            "operator-only": card(payload="please deploy to prod"),
            "routine-permission": card(payload="Bash: ls -l"),
            "scope": card(interrupt_class="pick", payload="which approach should we take"),
            "manager-answerable": card(interrupt_class="approve", payload="continue?"),
            "unclear": card(interrupt_class="weird", options=[], payload="pick — x"),
        }
        for expected, item in cases.items():
            self.assertEqual(CENSUS.classify(item), expected, expected)

    def test_tool_prompt_outranks_irreversible_verb(self):
        # A permission prompt describes a command; it is a routine permission even
        # when the command is destructive. The decision's owner is not the verb's.
        self.assertEqual(CENSUS.classify(card(payload="Bash: rm -rf /tmp/x")), "routine-permission")

    def test_run_it_option_is_a_permission(self):
        item = card(interrupt_class="approve", payload="git commit", options=[{"value": "run it"}])
        self.assertEqual(CENSUS.classify(item), "routine-permission")

    def test_you_run_is_operator_only(self):
        self.assertEqual(CENSUS.classify(card(payload="you run: /goal clear")), "operator-only")

    def test_decision_class_is_operator_only(self):
        self.assertEqual(CENSUS.classify(card(interrupt_class="decision", payload="x")), "operator-only")

    def test_answered_by_is_not_an_input(self):
        # Same content, different answerer → same class.
        a = card(answered_by="manager")
        b = card(answered_by="attention-board")
        self.assertEqual(CENSUS.classify(a), CENSUS.classify(b))


class OperatorOnlyPayload(unittest.TestCase):
    """SC1 — an operator-only payload is not counted `manager-answerable`."""

    def test_operator_word_payloads_are_operator_only(self):
        for payload in (
            "Merge PR #418 to master",
            "deploy the fix to staging",
            "cut a release for v0.400.1",
            "rotate the token and update the secret",
            "make buca frontend develop",
        ):
            self.assertEqual(CENSUS.classify(card(payload=payload)), "operator-only", payload)

    def test_operator_word_in_an_option_label_is_operator_only(self):
        item = card(payload="next step", options=[{"label": "merge it", "value": "yes"}])
        self.assertEqual(CENSUS.classify(item), "operator-only")

    def test_permission_prompt_is_not_pulled_to_operator_only(self):
        # A `run it` card describes a command; the decision's owner is not the verb's.
        item = card(
            interrupt_class="approve",
            payload="gh pr merge 418 --merge",
            options=[{"value": "run it"}],
        )
        self.assertEqual(CENSUS.classify(item), "routine-permission")

    def test_status_card_mentioning_an_operator_word_stays_noise(self):
        # The exclusion narrows `manager-answerable`, not the informational class.
        self.assertEqual(CENSUS.classify(card(options=[], payload="the merge is done")), "noise")

    def test_routine_approve_still_manager_answerable(self):
        self.assertEqual(
            CENSUS.classify(card(interrupt_class="approve", payload="continue?")),
            "manager-answerable",
        )

    def test_known_positive_control_stays_manager_answerable(self):
        # The exclusion must not pass by classifying everything operator-only.
        item = card(interrupt_class="approve", payload="Open the kafka consumer PR (draft)")
        self.assertEqual(CENSUS.classify(item), "manager-answerable")


PLACEMENT = os.environ.get("ATTENTION_PLACEMENT_SCRIPT", "")


class SharedWordSource(unittest.TestCase):
    """SC1 — one word set, not a re-typed copy.

    The placement probe lives in the Personal vault, not this repo, so its path is
    taken from `ATTENTION_PLACEMENT_SCRIPT` rather than hard-coded: a machine-local
    path would resolve for exactly one reader. Without the variable the probe check
    skips; the census half always runs.
    """

    def test_census_uses_the_shared_module(self):
        self.assertEqual(CENSUS.OPERATOR_WORDS.pattern, CENSUS.OPERATOR_WORD_PATTERN)

    def test_placement_probe_resolves_the_same_word_set(self):
        if not PLACEMENT:
            self.skipTest("set ATTENTION_PLACEMENT_SCRIPT to the placement probe to run this")
        if not os.path.exists(PLACEMENT):
            self.fail(f"ATTENTION_PLACEMENT_SCRIPT does not exist: {PLACEMENT}")
        spec = importlib.util.spec_from_file_location("attention_placement_probe", PLACEMENT)
        probe = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(probe)
        self.assertEqual(probe.OPERATOR_WORDS.pattern, CENSUS.OPERATOR_WORDS.pattern)


class Aggregate(unittest.TestCase):
    def test_counts_sum_to_total(self):
        items = [
            card(item_id="1", options=[]),
            card(item_id="2", payload="deploy to prod"),
            card(item_id="3", payload="Bash: ls"),
            card(item_id="4", interrupt_class="pick", payload="which option"),
            card(item_id="5"),
            card(item_id="6", interrupt_class="weird", options=[], payload="pick — x"),
        ]
        rows = CENSUS.aggregate(items, ledger_dir=tempfile.mkdtemp())
        by_class = {row["class"]: row["count"] for row in rows}
        self.assertEqual(sum(by_class.values()), len(items))
        self.assertEqual(by_class["noise"], 1)
        self.assertEqual(by_class["operator-only"], 1)
        self.assertEqual(by_class["routine-permission"], 1)
        self.assertEqual(by_class["scope"], 1)
        self.assertEqual(by_class["manager-answerable"], 1)
        self.assertEqual(by_class["unclear"], 1)

    def test_wait_and_percent(self):
        rows = CENSUS.aggregate([card(item_id="1"), card(item_id="2", options=[])], ledger_dir=tempfile.mkdtemp())
        by_class = {row["class"]: row for row in rows}
        self.assertEqual(by_class["manager-answerable"]["median_wait_s"], 60.0)
        self.assertEqual(by_class["manager-answerable"]["percent"], 50.0)


class NoBodyOnDisk(unittest.TestCase):
    def test_marker_absent_from_every_output(self):
        marker = "SECRETMARKER123-do-not-write"
        items = [card(item_id="1", payload=f"body carries {marker}")]
        out = tempfile.mkdtemp()
        CENSUS.write_csv(os.path.join(out, "census.csv"), items, ledger_dir=tempfile.mkdtemp())
        rows = CENSUS.aggregate(items, ledger_dir=tempfile.mkdtemp())
        with open(os.path.join(out, "census.md"), "w", encoding="utf-8") as handle:
            handle.write(
                CENSUS.render_markdown(
                    rows, {"since": "s", "until": "u", "total": 1, "pages": 1}
                )
            )
        for name in os.listdir(out):
            with open(os.path.join(out, name), encoding="utf-8") as handle:
                self.assertNotIn(marker, handle.read(), name)


class Answerer(unittest.TestCase):
    def test_bounded_surface(self):
        self.assertEqual(CENSUS.answerer_surface(card(answered_by="attention-board")), "attention-board")
        self.assertEqual(
            CENSUS.answerer_surface(card(answered_by="manager answer, via supervisor: x")),
            "manager",
        )
        self.assertEqual(CENSUS.answerer_surface(card(answered_by="")), "<unanswered>")
        self.assertEqual(CENSUS.answerer_surface(card(answered_by="da114b4b manager: x")), "other")

    def test_answer_text_not_written_to_csv(self):
        raw = "manager answer, via supervisor: a long free-text verdict SECRETVERDICT"
        out = tempfile.mkdtemp()
        CENSUS.write_csv(
            os.path.join(out, "c.csv"), [card(answered_by=raw)], ledger_dir=tempfile.mkdtemp()
        )
        with open(os.path.join(out, "c.csv"), encoding="utf-8") as handle:
            body = handle.read()
        self.assertNotIn("SECRETVERDICT", body)
        self.assertIn("manager", body)


class ProducerTier(unittest.TestCase):
    SID = "cfd87fe5-9c6e-483e-82a4-a7f3ce6d7c06"

    def test_agent_role_is_worker(self):
        ledger = tempfile.mkdtemp()
        with open(os.path.join(ledger, f"{self.SID}.json"), "w", encoding="utf-8") as handle:
            json.dump({"role": "agent"}, handle)
        self.assertEqual(CENSUS.resolve_tier(card(producer_id=self.SID), ledger), "worker")

    def test_unresolvable_is_unknown(self):
        ledger = tempfile.mkdtemp()
        self.assertEqual(CENSUS.resolve_tier(card(producer_id=self.SID), ledger), "unknown")

    def test_manager_role_is_not_defaulted_to_a_tier(self):
        ledger = tempfile.mkdtemp()
        with open(os.path.join(ledger, f"{self.SID}.json"), "w", encoding="utf-8") as handle:
            json.dump({"role": "manager"}, handle)
        self.assertEqual(CENSUS.resolve_tier(card(producer_id=self.SID), ledger), "unknown")

    def test_non_uuid_producer_is_unknown(self):
        self.assertEqual(CENSUS.resolve_tier(card(producer_id="agent_1"), tempfile.mkdtemp()), "unknown")


class ProducerAndProvenance(unittest.TestCase):
    """SC1/SC2 — manager-, cron- and hook-produced cards leave `manager-answerable`.

    The registry is the only signal for a manager session filed as
    `producer_kind: session`, and its absence must leave a worker a worker.
    """

    SID = "cfd87fe5-9c6e-483e-82a4-a7f3ce6d7c06"

    def _registry(self, branch="goal"):
        registry = tempfile.mkdtemp()
        with open(os.path.join(registry, f"{self.SID}.json"), "w", encoding="utf-8") as handle:
            json.dump({"branch": branch, "subject": "X Goal Manager"}, handle)
        return registry

    def test_manager_kind_is_manager_produced(self):
        self.assertEqual(CENSUS.classify(card(producer_kind="manager")), "manager-produced")

    def test_cron_kind_is_cron_produced(self):
        self.assertEqual(CENSUS.classify(card(producer_kind="cron")), "cron-produced")

    def test_registry_resolved_manager_session_is_manager_produced(self):
        item = card(producer_kind="session", producer_id=self.SID)
        self.assertEqual(CENSUS.classify(item, self._registry()), "manager-produced")

    def test_fleet_manager_session_is_manager_produced(self):
        item = card(producer_kind="session", producer_id=self.SID)
        self.assertEqual(CENSUS.classify(item, self._registry("fleet")), "manager-produced")

    def test_session_without_registry_file_stays_a_worker(self):
        item = card(producer_kind="session", producer_id=self.SID)
        self.assertEqual(CENSUS.classify(item, tempfile.mkdtemp()), "manager-answerable")

    def test_non_uuid_producer_is_never_promoted(self):
        item = card(producer_kind="session", producer_id="agent_1")
        self.assertEqual(CENSUS.classify(item, self._registry()), "manager-answerable")

    def test_hook_mirror_is_its_own_class(self):
        self.assertEqual(CENSUS.classify(card(provenance_class="hook")), "hook-mirror")

    def test_producer_outranks_the_hook_mirror(self):
        item = card(producer_kind="manager", provenance_class="hook")
        self.assertEqual(CENSUS.classify(item), "manager-produced")

    def test_totals_still_sum_with_the_new_classes(self):
        items = [
            card(item_id="1", producer_kind="manager"),
            card(item_id="2", producer_kind="cron"),
            card(item_id="3", producer_kind="session", producer_id=self.SID),
            card(item_id="4", provenance_class="hook"),
            card(item_id="5"),
        ]
        rows = CENSUS.aggregate(items, ledger_dir=tempfile.mkdtemp(), manager_dir=self._registry("fleet"))
        by_class = {row["class"]: row["count"] for row in rows}
        self.assertEqual(sum(by_class.values()), len(items))
        self.assertEqual(by_class["manager-produced"], 2)
        self.assertEqual(by_class["cron-produced"], 1)
        self.assertEqual(by_class["hook-mirror"], 1)
        self.assertEqual(by_class["manager-answerable"], 1)


STOP = datetime(2026, 11, 21, tzinfo=timezone.utc)


class Completeness(unittest.TestCase):
    def test_short_page_is_complete(self):
        def fetch(store, timeout, limit, offset):
            return [card(item_id="1")] if offset == 0 else []

        items, meta = CENSUS.fetch_until("s", 1, STOP, page_size=5, max_pages=5, fetch=fetch)
        self.assertTrue(meta.get("complete"))
        self.assertEqual(len(items), 1)

    def test_duplicate_is_counted_not_refused(self):
        def fetch(store, timeout, limit, offset):
            if offset == 0:
                return [card(item_id=str(i)) for i in range(5)]
            return [card(item_id="4")]  # a live-store shift: repeat, then short page

        items, meta = CENSUS.fetch_until("s", 1, STOP, page_size=5, max_pages=5, fetch=fetch)
        self.assertNotIn("refused", meta)
        self.assertEqual(meta["shifted"], 1)
        self.assertEqual(len(items), 5)

    def test_max_pages_refuses(self):
        def fetch(store, timeout, limit, offset):
            return [card(item_id=f"{offset}-{i}") for i in range(5)]

        items, meta = CENSUS.fetch_until("s", 1, STOP, page_size=5, max_pages=2, fetch=fetch)
        self.assertIn("truncated", meta.get("refused", ""))

    def test_stops_when_oldest_predates_window(self):
        def fetch(store, timeout, limit, offset):
            if offset > 0:
                raise AssertionError("should have stopped before the second page")
            return [
                card(item_id="a", asked_at="2026-11-28T10:00:00+00:00"),
                card(item_id="b", asked_at="2026-11-27T10:00:00+00:00"),
                card(item_id="c", asked_at="2026-11-26T10:00:00+00:00"),
                card(item_id="d", asked_at="2026-11-25T10:00:00+00:00"),
                card(item_id="e", asked_at="2026-11-20T10:00:00+00:00"),
            ]

        items, meta = CENSUS.fetch_until("s", 1, STOP, page_size=5, max_pages=5, fetch=fetch)
        self.assertEqual(meta["pages"], 1)
        self.assertTrue(meta.get("complete"))
        self.assertEqual(len(items), 5)


class Window(unittest.TestCase):
    def test_parse_ts_and_wait(self):
        self.assertEqual(CENSUS.parse_ts("2026-11-27T10:00:00Z").tzinfo is not None, True)
        self.assertIsNone(CENSUS.parse_ts(""))
        self.assertEqual(CENSUS.wait_seconds(card()), 60.0)
        self.assertIsNone(CENSUS.wait_seconds(card(answered_at="")))


if __name__ == "__main__":
    unittest.main()
