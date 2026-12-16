#!/usr/bin/env python3
"""Tests for scripts/closer-gate-lint.py — the Stop-time closer gate lint.

Load-bearing properties, from the 2026-10-19 measurement:

  * the two observed closers (pane 809 `/github-pr-watch`, pane 832 prose "local review")
    are BLOCKED — including the prose form, which names no verb;
  * every allow-listed verb blocks, so a matcher cannot ship narrower than the list;
  * `gh pr merge` and a prod `make buca` ALLOW — the merge is deliberately outside the
    list, and a production-touching step stays the operator's;
  * a non-gate closer (`pick —`) ALLOWS;
  * fail-open: `stop_hook_active`, the kill switch, a malformed stdin and a truncated
    transcript all exit 0;
  * a record is written on ALLOW and BLOCK alike.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
import urllib.error

_HERE = os.path.dirname(os.path.abspath(__file__))
_FIXTURES = os.path.join(_HERE, "fixtures", "closer-gate-lint")
_SCRIPT = os.path.join(os.path.dirname(_HERE), "closer-gate-lint.py")


def load():
    spec = importlib.util.spec_from_file_location(
        "closer_gate_lint", _SCRIPT
    )
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


# ⚠️ Every allow-listed verb has a fixture, so a matcher that omits one fails here.
EXPECTED = {
    "01-github-pr-watch.jsonl": 2,
    "02-local-review-prose.jsonl": 2,
    "03-coding-local-review.jsonl": 2,
    "04-coding-pr-review.jsonl": 2,
    "05-gh-pr-ready.jsonl": 2,
    "06-dark-factory-prompt-approve.jsonl": 2,
    "07-dark-factory-spec-approve.jsonl": 2,
    "08-prod-buca.jsonl": 0,
    "09-gh-pr-merge.jsonl": 2,
    "10-pick.jsonl": 0,
    "11-no-closer.jsonl": 0,
    "12-truncated.jsonl": 0,
    "13-vault-cli-session-close.jsonl": 2,
    "14-gh-pr-merge-admin.jsonl": 0,
    "15-session-close-with-admin-merge.jsonl": 0,
    "16-compact-stays-gated.jsonl": 0,
    "17-worktree-remove-stays-gated.jsonl": 0,
    # ⚠️ The partial-write pair: a well-formed fixture cannot reproduce the stale read
    # at any scan bound, so these carry an unparseable final line (see the test below).
    "18-partial-write-gh-pr-merge.jsonl": 2,
    "19-partial-write-session-close.jsonl": 2,
    # Both exit 0, so only their `reason` distinguishes them from a stale fallback —
    # pinned by the two tests below.
    "20-unreadable-assistant-no-closer.jsonl": 0,
    "21-partial-tool-result-quoting-a-closer.jsonl": 0,
    "22-partial-quoted-subject-before-admin.jsonl": 0,
    "23-partial-tool-use-quoting-a-closer.jsonl": 0,
    "24-partial-cut-inside-the-closer.jsonl": 0,
    "25-partial-literal-backslash-before-admin.jsonl": 0,
    # ⚠️ The `⏰ Ends:` check: one positive per session-bound class (26 is pane 619's
    # recorded line verbatim), then six negatives that each carry a session-bound watcher
    # in their `(mechanism, id)` slot — so only the durable observable keeps them clean.
    "26-ends-background-agents-pane-619.jsonl": 2,
    "27-ends-monitor.jsonl": 2,
    "28-ends-run-in-background-shell.jsonl": 2,
    "29-ends-schedule-wakeup.jsonl": 2,
    "30-ends-cron-create.jsonl": 2,
    "31-ends-file-path.jsonl": 0,
    "32-ends-card-id.jsonl": 0,
    "33-ends-defer-date.jsonl": 0,
    "34-ends-external-probe.jsonl": 0,
    "35-ends-monitor-in-path.jsonl": 0,
    "36-ends-pr-watch-compliant.jsonl": 0,
    # ⚠️ `gh -R <owner>/<repo> pr ready N` is the form CLAUDE.md mandates, and the entry
    # originally required `gh` and `pr ready` to be adjacent — so the mandated form fell
    # through as `not-allow-listed` while the bare form was released.
    "37-gh-pr-ready-with-repo-flag.jsonl": 2,
    # ⚠️ A full ISO datetime is a legal clock (CLAUDE.md § Async State Closer names
    # "a clock (`defer_date` / timestamp)"), and the trailing `\b` after `\d{2}` cannot
    # match between `9` and `T` — both word characters — so this closer was blocked.
    # The watcher stays in the slot, so only the datetime keeps it clean.
    "38-ends-iso-datetime.jsonl": 0,
    # ⚠️ The ownerless-blocked pair, and it is a PAIR on purpose: the same `🔴 BLOCKED`
    # state line with only the `👤 You:` body changed. A check that blocked both would be
    # refusing the state rather than the missing owner.
    "39-ownerless-blocked.jsonl": 2,
    "40-blocked-with-manager-owner.jsonl": 0,
    # ⚠️ The pane-only fixtures under a TAB environment (`environ={}`): every one passes,
    # because a tab has an operator at the keyboard. PANELESS_EXPECTED below is the
    # same set under `CLAUDE_CODE_ENTRYPOINT=sdk-cli`.
    "41-paneless-shift-tab-recorded.jsonl": 0,
    "42-paneless-reload-in-fleet-manager-tab.jsonl": 0,
    "43-paneless-pick-shift-tab.jsonl": 0,
    "44-paneless-prose-mention-only.jsonl": 0,
    "45-paneless-path-not-a-slash-command.jsonl": 0,
    # ⚠️ The unqualified-PR-reference check: a wait on a PR is only re-probeable when it
    # names its repository. Both bare shapes are recorded in the attention store —
    # `PR #516` and `PR 738` (no hash) — and `repo#N` without an owner is not resolvable
    # either. The two qualified shapes pass, so a lint that rejects every PR-bearing
    # closer fails here rather than shipping.
    "46-ends-pr-bare-hash.jsonl": 2,
    "47-ends-pr-bare-nohash.jsonl": 2,
    "48-ends-pr-repo-only.jsonl": 2,
    "49-ends-pr-qualified.jsonl": 0,
    "50-ends-pr-url.jsonl": 0,
    # ⚠️ A slot naming BOTH a bare and a qualified PR is still unprobeable: the probe is
    # called with no repo, so the bare reference stays its own `repo: None` observable.
    "51-ends-pr-mixed-slot.jsonl": 2,
    # ⚠️ The word-only shape: a slot that names a pull request but never gets as far as a
    # number, so the two number-shaped matchers above cannot see it. Recorded twice in the
    # store — a repo plus a branch, and a `PR` plus a commit sha. 54 is the boundary: a bare
    # `#973` with no `PR` word stays allowed, because `#` also introduces issue numbers and
    # widening to it is a different change (see the `Deliberately NOT covered` note in the
    # lint). A lint that fails 54 has over-reached; one that passes 52 or 53 has not shipped.
    "52-ends-pr-no-number.jsonl": 2,
    "53-ends-pr-word-sha-only.jsonl": 2,
    "54-ends-bare-hash-no-pr-word.jsonl": 0,
    # ⚠️ The watcher-slot pair. SC4 permits the in-session watcher in the `(mechanism, id)`
    # slot, so the awaited thing — not the slot — decides. 55 is the recorded 2026-11-25
    # line verbatim (session de5e925c); 56 and 57 are the parenthetical and `via` forms.
    # 58 and 59 are the boundary: a bare `(ScheduleWakeup …)` slot is the wake-up that
    # PRODUCES the awaited round (125 records measured 2026-11-25), and a slot holding
    # only filler waits on the Monitor itself — both stay red, so a future widening of the
    # strip cannot quietly clear the largest producer group.
    "55-ends-monitor-watcher-observed-by.jsonl": 0,
    "56-ends-monitor-watcher-slot.jsonl": 0,
    "57-ends-monitor-watcher-via.jsonl": 0,
    "58-ends-schedule-wakeup-producer.jsonl": 2,
    "59-ends-filler-only-slot.jsonl": 2,
}

PANELESS_ENV = {"CLAUDE_CODE_ENTRYPOINT": "sdk-cli"}

# The verdicts that CHANGE under a headless entrypoint. Every fixture not listed here must
# keep its EXPECTED verdict under PANELESS_ENV too — pinned by
# `test_paneless_env_changes_only_the_pane_only_fixtures`.
PANELESS_EXPECTED = {
    "41-paneless-shift-tab-recorded.jsonl": 2,
    "42-paneless-reload-in-fleet-manager-tab.jsonl": 2,
    "43-paneless-pick-shift-tab.jsonl": 2,
}

ENDS_POSITIVE = {
    "26-ends-background-agents-pane-619.jsonl": "background-sub-agent",
    "27-ends-monitor.jsonl": "monitor",
    "28-ends-run-in-background-shell.jsonl": "run-in-background-shell",
    "29-ends-schedule-wakeup.jsonl": "schedule-wakeup",
    "30-ends-cron-create.jsonl": "cron-create",
}


class CloserGateLintTest(unittest.TestCase):
    def setUp(self):
        self.mod = load()
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir, True)

    def payload(self, name, **over):
        body = {"transcript_path": os.path.join(_FIXTURES, name),
                "stop_hook_active": False, "session_id": "test-session"}
        body.update(over)
        return body

    def test_every_fixture_matches_its_expected_verdict(self):
        for name, expected in EXPECTED.items():
            with self.subTest(fixture=name):
                code, _text, _record = self.mod.evaluate(self.payload(name), environ={})
                self.assertEqual(expected, code)

    def test_paneless_env_changes_only_the_pane_only_fixtures(self):
        for name, expected in EXPECTED.items():
            with self.subTest(fixture=name):
                code, _text, record = self.mod.evaluate(self.payload(name),
                                                        environ=PANELESS_ENV)
                self.assertEqual(PANELESS_EXPECTED.get(name, expected), code)
                if name in PANELESS_EXPECTED:
                    self.assertEqual("paneless-pane-only-ask", record["reason"])

    def test_paneless_block_names_the_phrase_and_the_routes(self):
        code, text, record = self.mod.evaluate(
            self.payload("41-paneless-shift-tab-recorded.jsonl"), environ=PANELESS_ENV)
        self.assertEqual(2, code)
        self.assertEqual("Shift+Tab", record["phrase"])
        for needle in ("CLAUDE_CODE_ENTRYPOINT=sdk-cli", "approve-run.py",
                       "SendMessage", "manager", "shipping: true"):
            self.assertIn(needle, text)

    def test_a_path_that_merely_contains_a_slash_command_name_is_not_an_ask(self):
        # ⚠️ The `\b` terminator the first draft shipped matched `/exit` inside
        # `/exit-codes.md`, because `\b` holds between `t` and `-`. The fixture carries
        # every form the PR bot named, each with a leading slash or dot so a `\b`-based
        # pattern fails it.
        code, _t, record = self.mod.evaluate(
            self.payload("45-paneless-path-not-a-slash-command.jsonl"), environ=PANELESS_ENV)
        self.assertEqual(0, code)
        self.assertNotEqual("paneless-pane-only-ask", record["reason"])

    def test_paneless_reload_phrase_is_the_slash_command(self):
        _code, _text, record = self.mod.evaluate(
            self.payload("42-paneless-reload-in-fleet-manager-tab.jsonl"),
            environ=PANELESS_ENV)
        self.assertEqual("/reload-plugins", record["phrase"])

    def test_an_unknown_or_cli_entrypoint_is_a_tab(self):
        for env in ({}, {"CLAUDE_CODE_ENTRYPOINT": "cli"},
                    {"CLAUDE_CODE_ENTRYPOINT": ""}, {"CLAUDE_CODE_ENTRYPOINT": "SDK-CLI "}):
            with self.subTest(env=env):
                code, _text, _record = self.mod.evaluate(
                    self.payload("41-paneless-shift-tab-recorded.jsonl"), environ=env)
                self.assertEqual(0, code)

    def test_the_recorded_e4fd1919_closer_is_blocked_only_when_paneless(self):
        text = "you run: switch this tab to accept edits (Shift+Tab), then reply go"
        self.assertEqual(0, self._closer(text)[0])
        code, _t, record = self._closer(text, environ=PANELESS_ENV)
        self.assertEqual(2, code)
        self.assertEqual("paneless-pane-only-ask", record["reason"])

    def test_a_card_routed_ask_mentioning_shift_tab_passes_when_paneless(self):
        # The route `_paneless_message` prescribes must not be re-blocked by the check
        # that prescribed it: a full store card id is an ask the operator can answer.
        text = ("review: card 0123456789abcdef0123456789abcdef — the merge, posted via "
                "approve-run.py (Shift+Tab unavailable here)")
        code, _t, record = self._closer(text, card_probe=lambda _id, _env: True,
                                        environ=PANELESS_ENV)
        self.assertEqual(0, code)
        self.assertNotEqual("paneless-pane-only-ask", record["reason"])

    def test_paneless_block_is_bounded_by_the_loop_guard(self):
        state = {"SUPERVISOR_CLOSER_GATE_LINT_STATE_DIR": self.dir, **PANELESS_ENV}
        payload = self.payload("41-paneless-shift-tab-recorded.jsonl")
        first = self.mod.evaluate(payload, environ=state)
        self.assertEqual(2, first[0])
        self.mod.write_record(first[2], directory=self.dir)
        retry = self.mod.evaluate(dict(payload, stop_hook_active=True), environ=state)
        self.assertEqual(2, retry[0])
        self.assertEqual("blocked-retry", retry[2]["reason"])
        self.mod.write_record(retry[2], directory=self.dir)
        third = self.mod.evaluate(dict(payload, stop_hook_active=True), environ=state)
        self.assertEqual(0, third[0])

    def _closer(self, text, card_probe=None, prefix="done\n", environ=None):
        path = os.path.join(self.dir, "t.jsonl")
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(json.dumps({"type": "assistant", "timestamp": "2026-11-05T20:00:00Z",
                                 "message": {"role": "assistant", "content": [
                                     {"type": "text", "text": prefix + "👤 You: " + text}]}}) + "\n")
        return self.mod.evaluate({"transcript_path": path, "stop_hook_active": False,
                                  "session_id": "test-session"},
                                 environ={} if environ is None else environ,
                                 card_probe=card_probe)

    # --- the manager-owned `pick` check ---------------------------------------------
    # A `pick —` closer whose RECOMMENDED option names a manager-owned action is suppressed
    # by the mint guard (correctly) but SILENTLY; the lint refuses the turn so the session
    # learns in its own turn. The verb set is the guard's own predicate, not a local list.

    def test_manager_owned_pick_option_is_blocked_and_names_the_text(self):
        code, text, record = self._closer(
            'pick — 1. Flag "pr-review Claims Fail" so I can open it (recommended) · '
            '2. leave it')
        self.assertEqual(2, code)
        self.assertEqual("manager-owned-pick", record["reason"])
        self.assertIn('Flag "pr-review Claims Fail" so I can open it', text)
        self.assertEqual('Flag "pr-review Claims Fail" so I can open it', record["phrase"])

    def test_conformant_pick_is_not_blocked(self):
        # The negative control: both options operator-only, no manager-owned action — the
        # check must not fire on every `pick`.
        code, _text, record = self._closer(
            'pick — 1. keep the session open (recommended) · 2. leave it unchanged')
        self.assertEqual(0, code)
        self.assertNotEqual("manager-owned-pick", record["reason"])

    def test_only_the_first_recommended_marker_is_judged(self):
        # ⚠️ Mirrors `answer_options`: on a SINGLE-pick menu only the FIRST `(recommended)`
        # is kept, so the guard never sees the second marker — and neither must the lint.
        # Here option 1 is operator-only (recommended) and option 2 is manager-owned but
        # stripped, so the guard mints the card and the lint must allow the turn.
        code, _text, record = self._closer(
            'pick — 1. keep the session open (recommended) · 2. Open the row')
        self.assertEqual(0, code)
        self.assertNotEqual("manager-owned-pick", record["reason"])

    def test_pick_any_manager_owned_recommended_is_blocked(self):
        # A MULTIPLE (`pick any —`) menu keeps every marker, so a manager-owned recommended
        # option is judged — including the `(recommended — why)` suffix form.
        code, text, record = self._closer(
            'pick any — 1. Resume the row (recommended — it is approved) · '
            '2. nothing — close')
        self.assertEqual(2, code)
        self.assertEqual("manager-owned-pick", record["reason"])
        self.assertEqual("Resume the row", record["phrase"])
        self.assertIn("Resume the row", text)

    def test_pick_parsing_branches_fail_open(self):
        # Each of these is not a well-formed single `pick` menu, so the check skips — never
        # blocks. A regression here would refuse turns the guard would mint.
        for body in (
            'pick — 1. Open the row (recommended) · leave it',   # part not numbered
            'pick — 1. Open the row (recommended)',              # single option
            'approve: Open the row — reply go',                  # not a pick
        ):
            with self.subTest(body=body):
                code, _text, record = self._closer(body)
                self.assertEqual(0, code)
                self.assertNotEqual("manager-owned-pick", record["reason"])

    def test_manager_owned_pick_covers_every_verb_in_the_guard_predicate(self):
        # ⚠️ One case per verb the guard's OWN predicate names, read from the loaded module
        # — so a copy of the verb list that drifts from the guard cannot pass this.
        guard = self.mod._manager_guard()
        self.assertIsNotNone(guard, "manager-menu-guard.py must load beside the lint")
        self.assertTrue(guard.MANAGER_VERBS)
        for verb in guard.MANAGER_VERBS:
            with self.subTest(verb=verb):
                label = f"{verb.capitalize()} the row"
                self.assertTrue(
                    guard.names_manager_owned_action(label),
                    f"the guard predicate must classify {label!r} as manager-owned")
                code, text, record = self._closer(
                    f"pick — 1. {label} (recommended) · 2. leave it")
                self.assertEqual(2, code)
                self.assertEqual("manager-owned-pick", record["reason"])
                self.assertEqual(label, record["phrase"])
                self.assertIn(label, text)

    def test_manager_owned_pick_check_fails_open_without_the_guard_module(self):
        # Fail-open: a missing guard module must skip the check, never block a turn.
        self.mod._guard_module = None
        self.mod._guard_loaded = True
        code, _text, _record = self._closer(
            'pick — 1. Flag "x" so I can open it (recommended) · 2. leave it')
        self.assertEqual(0, code)

    def test_truncated_card_handle_is_refused_under_review(self):
        code, text, record = self._closer("review: dismiss card `7e55adaf` — reply `ok`")
        self.assertEqual(2, code)
        self.assertIn("7e55adaf", text)
        self.assertEqual("unpollable-handle", record["reason"])

    def test_truncated_card_handle_is_refused_under_you_run(self):
        code, text, _record = self._closer("you run: python3 attention-ask.py poll 7e55adaf")
        self.assertEqual(2, code)
        self.assertIn("7e55adaf", text)

    def test_full_store_id_passes(self):
        # ⚠️ The shape check passes; existence is a SEPARATE check (`absent-card`), so the
        # probe is injected here — otherwise this asserts a store round-trip, not a shape.
        code, text, _record = self._closer(
            "review: card " + "7e55adaf" * 4 + " — reply `seen`",
            card_probe=lambda _item, _env: True)
        self.assertEqual(0, code)
        self.assertEqual("", text)

    def test_a_full_store_id_the_store_does_not_hold_is_refused(self):
        code, text, record = self._closer(
            "review: card " + "7e55adaf" * 4 + " — reply `seen`",
            card_probe=lambda _item, _env: False)
        self.assertEqual(2, code)
        self.assertIn("7e55adaf", text)
        self.assertEqual("absent-card", record["reason"])

    def test_an_unaskable_store_never_blocks(self):
        # Fail-open: "cannot tell" is not "absent". A store outage must not refuse a turn.
        code, _text, _record = self._closer(
            "review: card " + "7e55adaf" * 4 + " — reply `seen`",
            card_probe=lambda _item, _env: None)
        self.assertEqual(0, code)

    def test_a_blocked_closer_naming_no_owner_is_refused(self):
        code, text, record = self._closer(
            "nothing",
            prefix="🔴 BLOCKED · nothing running · needs intervention\n")
        self.assertEqual(2, code)
        self.assertIn("names no owner", text)
        self.assertEqual("ownerless-blocked", record["reason"])

    def test_a_blocked_closer_naming_an_owner_passes(self):
        for body in ("approve: reply `go` — card " + "7e55adaf" * 4,
                     "you run: wait on the manager to re-arm the loop"):
            with self.subTest(body=body):
                code = self._closer(
                    body,
                    card_probe=lambda _item, _env: True,
                    prefix="🔴 BLOCKED · nothing running · needs intervention\n")[0]
                self.assertEqual(0, code)

    def test_a_blocked_closer_over_a_parked_later_on_closer_passes(self):
        # `later (on <trigger>):` is the `parked-wait` form (`docs/closer-classes.md`), which
        # the Async State Closer treats as a legal closer — the operator has deferred to a
        # named trigger, so it names an owner exactly as `pick` does. These are RECORDED
        # shapes from
        # `~/.claude/state/closer-gate-lint/`: every one carries a PROSE trigger, so none is a
        # 32-hex card id, a role, or an `⏰ Ends:` — and before this arm the lint refused a
        # `🔴 BLOCKED` line over one, which is a false positive on a legal closer.
        for body in ("later (on [[Add a BUILD_TARGET Arm to the Trading Makefile]] completing)",
                     "later (on #413 merging)",
                     "later (on the three account reads being supplied)"):
            with self.subTest(body=body):
                code = self._closer(
                    body,
                    card_probe=lambda _item, _env: True,
                    prefix="🔴 BLOCKED · nothing running · needs intervention\n")[0]
                self.assertEqual(0, code)

    def test_a_blocked_closer_saying_only_later_still_names_no_owner(self):
        # The negative controls for the arm above. ⚠️ The mid-sentence case is the load
        # bearing one: the arm keys on the closer VERB at body start, and dropping the `^`
        # anchor would accept "we can do it later (on Monday)" — which names no owner. A
        # bare `later` alone does NOT catch that, so both are pinned.
        for body in ("later",
                     "later on",
                     "later on the trigger",
                     "later(",
                     "later (once the PR lands)",
                     "nothing — we can do it later (on Monday)",
                     "approved later (on X)"):
            with self.subTest(body=body):
                code, text, record = self._closer(
                    body,
                    prefix="🔴 BLOCKED · nothing running · needs intervention\n")
                self.assertEqual(2, code, body)
                self.assertEqual("ownerless-blocked", record["reason"], body)

    def test_the_recorded_e4fd1919_blocked_closer_passes(self):
        # ⚠️ The exact shape that made the bot request changes on #778. `fixtures/
        # e4fd1919-transcript.jsonl` is a RECORDED real closer: an operator verb IS an
        # owner, because only the operator can take the step it names.
        code, _text, _record = self._closer(
            "you run: switch this tab to `accept edits` (Shift+Tab), then reply `go`",
            prefix="🔴 BLOCKED · nothing running · needs intervention\n")
        self.assertEqual(0, code)

    def test_a_blocked_closer_naming_a_separate_line_ends_observable_passes(self):
        # ⚠️ The conventional layout: the observable is its OWN line below the verb. A
        # body-scoped owner search refused exactly this shape (bot finding on #778).
        # ⚠️ The PR reference is QUALIFIED on purpose: this test is about the owner check,
        # and a bare `PR #480` would now be refused by the unqualified-reference check
        # first — masking the property under test rather than exercising it.
        code, _text, _record = self._closer(
            "nothing",
            prefix="🔴 BLOCKED · nothing running · needs intervention\n"
                   "⏰ Ends: bborbe/nuke#480 merged\n")
        self.assertEqual(0, code)

    def test_an_absent_card_probe_does_not_run_on_a_non_gate_closer(self):
        # ⚠️ A closer that merely CITES a 32-hex token in prose is not a gate nobody can
        # answer; probing it would refuse the session for the citation.
        code, _text, _record = self._closer(
            "nothing — see the uuid " + "7e55adaf" * 4 + " in the log",
            card_probe=lambda _item, _env: False)
        self.assertEqual(0, code)

    def test_card_in_store_404_is_absent(self):
        self.assertEqual(False, self._probe(urllib.error.HTTPError("u", 404, "no", {}, None)))

    def test_card_in_store_other_http_error_is_unknown(self):
        self.assertEqual(None, self._probe(urllib.error.HTTPError("u", 500, "boom", {}, None)))

    def test_card_in_store_connection_error_is_unknown(self):
        self.assertEqual(None, self._probe(urllib.error.URLError("down")))

    def test_card_in_store_200_is_present(self):
        self.assertEqual(True, self._probe(None, status=200))

    def test_card_in_store_off_switch_skips_the_probe(self):
        self.assertIsNone(self.mod.card_in_store(
            "7e55adaf" * 4, {self.mod.STORE_PROBE_ENV: "off"}))

    def _probe(self, raises, status=200):
        """`card_in_store` with `urlopen` replaced by a stub that raises or answers."""
        class _Resp:
            def __init__(self, status):
                self.status = status

            def __enter__(self):
                return self

            def __exit__(self, *_a):
                return False

        def fake(_request, timeout=None, **kwargs):
            if raises is not None:
                raise raises
            return _Resp(status)

        original = self.mod.urllib.request.urlopen
        self.mod.urllib.request.urlopen = fake
        try:
            return self.mod.card_in_store("7e55adaf" * 4, {})
        finally:
            self.mod.urllib.request.urlopen = original

    def test_a_bare_status_line_is_still_not_a_state_line(self):
        # ⚠️ The negative half of the pair above: without the `·` separator this is prose.
        code, _text, _record = self._closer(
            "you run: switch this tab to `accept edits`",
            prefix="🔴 BLOCKED\n")
        self.assertEqual(0, code)

    def test_prose_mentioning_a_blocked_row_is_not_a_state_line(self):
        code, _text, _record = self._closer(
            "nothing",
            prefix="The round rendered 3 rows: a 🔴 BLOCKED row for pane 809.\n")
        self.assertEqual(0, code)

    def test_handle_spelled_with_id_is_refused(self):
        for body in ("review: card id 7e55adaf — reply `ok`",
                     "review: ITEM_ID: 7e55adaf — reply `ok`",
                     "review: card `e5af` — reply `ok`"):
            with self.subTest(body=body):
                self.assertEqual(2, self._closer(body)[0])

    def test_an_all_digit_number_is_not_a_card_handle(self):
        self.assertEqual(0, self._closer("review: item 202611 in the queue — reply `ok`")[0])

    def test_a_commit_sha_is_not_a_card_handle(self):
        code, _text, _record = self._closer("review: commit 4af7bc13 on fix/x — reply `ok`")
        self.assertEqual(0, code)

    def test_observed_pane_809_closer_names_github_pr_watch(self):
        _code, text, record = self.mod.evaluate(
            self.payload("01-github-pr-watch.jsonl"), environ={})
        self.assertEqual("github-pr-watch", record["matched"])
        self.assertIn("github-pr-watch", text)
        self.assertEqual("approve", record["verb"])

    def test_observed_pane_832_closer_matches_the_prose_alias(self):
        # The line says "I run the local review", never the verb — a verb-only matcher
        # would miss the exact line the hook exists for.
        _code, text, record = self.mod.evaluate(
            self.payload("02-local-review-prose.jsonl"), environ={})
        self.assertEqual("coding-local-review", record["matched"])
        self.assertIn("coding-local-review", text)
        self.assertEqual("review", record["verb"])

    def test_gh_pr_merge_on_a_green_pr_is_allow_listed(self):
        # Operator decision 2026-10-30: a plain merge names work § After Opening a PR
        # already authorises, so it must not cost the operator a gate.
        _code, text, record = self.mod.evaluate(
            self.payload("09-gh-pr-merge.jsonl"), environ={})
        self.assertEqual("gh-pr-merge", record["matched"])
        self.assertIn("gh-pr-merge", text)

    def test_gh_pr_merge_admin_stays_gated(self):
        # ⚠️ The negative arm, and the one fixture this pair exists for: --admin
        # bypasses branch protection. It must never enter the allow-list, so the lint
        # allows the stop (exit 0) and the operator's gate stands. An exit 2 here is
        # the regression.
        code, text, record = self.mod.evaluate(
            self.payload("14-gh-pr-merge-admin.jsonl"), environ={})
        self.assertEqual(0, code)
        self.assertIsNone(record["matched"])
        self.assertEqual("not-allow-listed", record["reason"])
        self.assertEqual("", text)

    def test_vault_cli_session_close_is_allow_listed(self):
        # CLAUDE.md § Async State Closer: the session runs its own close, and offering
        # `approve: /vault-cli:session-close` is named there as the defect.
        _code, text, record = self.mod.evaluate(
            self.payload("13-vault-cli-session-close.jsonl"), environ={})
        self.assertEqual("vault-cli-session-close", record["matched"])
        self.assertIn("vault-cli-session-close", text)

    def test_admin_deny_survives_a_co_occurring_allow_entry(self):
        # ⚠️ The bypass the per-pattern lookahead could not close. `match_allow` returns
        # the FIRST match, so a body naming both session-close and an --admin merge was
        # released by the session-close entry. The deny is global for exactly this case.
        code, _text, record = self.mod.evaluate(
            self.payload("15-session-close-with-admin-merge.jsonl"), environ={})
        self.assertEqual(0, code)
        self.assertIsNone(record["matched"])
        self.assertEqual("not-allow-listed", record["reason"])

    def test_the_dropped_classes_stay_gated(self):
        # The other half of the 2026-10-30 decision: compaction and `git worktree remove`
        # were measured and deliberately left out, so each must still block nothing and
        # let the operator's gate stand.
        for name in ("16-compact-stays-gated.jsonl", "17-worktree-remove-stays-gated.jsonl"):
            with self.subTest(fixture=name):
                code, _text, record = self.mod.evaluate(self.payload(name), environ={})
                self.assertEqual(0, code)
                self.assertEqual("not-allow-listed", record["reason"])

    def test_a_partial_final_line_still_yields_the_turns_closer(self):
        # ⚠️ The measured defect (2026-10-31, session 95e9b174). The harness had not
        # finished writing the final message, so its line is unparseable; the extractor
        # skipped it and returned the PREVIOUS message's `👤 You: nothing`, recording
        # `not-a-gate` 266 ms after a real `gh pr merge` gate. A well-formed fixture
        # cannot reproduce this at any scan bound: `tail_lines` scans backwards from EOF,
        # so reaching the earlier message implies reaching the later one. Only a partial
        # final line reproduces it — measured, see the task's `# Results`.
        for name, matched in (
            ("18-partial-write-gh-pr-merge.jsonl", "gh-pr-merge"),
            ("19-partial-write-session-close.jsonl", "vault-cli-session-close"),
        ):
            with self.subTest(fixture=name):
                code, _text, record = self.mod.evaluate(self.payload(name), environ={})
                self.assertEqual(2, code)
                self.assertEqual("allow-listed", record["reason"])
                self.assertEqual(matched, record["matched"])

    def test_an_unreadable_final_line_never_falls_back_to_an_older_closer(self):
        # ⚠️ The `return None` branch. Without it the scan falls through to the earlier
        # `👤 You: nothing` and reports `not-a-gate` — the same stale-closer defect one
        # line further out. Both outcomes exit 0, so only the reason distinguishes them.
        _code, _text, record = self.mod.evaluate(
            self.payload("20-unreadable-assistant-no-closer.jsonl"), environ={})
        self.assertEqual("no-closer", record["reason"])
        self.assertIsNone(record["closer"])

    def test_a_partial_tool_result_quoting_a_closer_is_not_a_gate(self):
        # ⚠️ `_partial_closer` requires a `role`/`type` of `assistant`, so a tool result
        # that happens to quote a closer never becomes one — it falls through to the
        # earlier message instead.
        _code, _text, record = self.mod.evaluate(
            self.payload("21-partial-tool-result-quoting-a-closer.jsonl"), environ={})
        self.assertEqual("not-a-gate", record["reason"])
        self.assertIsNone(record["matched"])

    def test_a_quoted_subject_does_not_truncate_away_a_trailing_admin(self):
        # ⚠️ Cutting the salvaged segment at the first `"` stops at a JSON-ESCAPED quote,
        # so `--subject "Release 1.2" --admin --merge` truncated to `--subject \` and the
        # `--admin` deny at closer-gate-lint.py never fired — an admin merge released on
        # the salvage path, which is exactly what fixtures 14/15 exist to prevent.
        _code, _text, record = self.mod.evaluate(
            self.payload("22-partial-quoted-subject-before-admin.jsonl"), environ={})
        self.assertEqual("not-allow-listed", record["reason"])
        self.assertIsNone(record["matched"])
        self.assertIn("--admin", record["closer"])

    def test_a_closer_quoted_in_a_tool_use_input_is_not_salvaged(self):
        # ⚠️ The parsed path joins only `type == "text"` blocks, so the salvage must too —
        # a closer quoted in a `tool_use` input is not the operator's gate.
        _code, _text, record = self.mod.evaluate(
            self.payload("23-partial-tool-use-quoting-a-closer.jsonl"), environ={})
        self.assertEqual("no-closer", record["reason"])
        self.assertIsNone(record["closer"])

    def test_a_closer_cut_mid_command_is_not_recovered(self):
        # ⚠️ The write can stop INSIDE the closer. `--admi` is not `--admin`, so salvaging
        # it would let the deny miss and the lint release a branch-protection bypass. A
        # closer line that runs into an unterminated tail is therefore unrecoverable.
        _code, _text, record = self.mod.evaluate(
            self.payload("24-partial-cut-inside-the-closer.jsonl"), environ={})
        self.assertEqual("no-closer", record["reason"])
        self.assertIsNone(record["closer"])

    def test_a_literal_backslash_does_not_read_as_a_newline(self):
        # ⚠️ A literal backslash is `\\` in the raw body, so `C:\new` carries the same
        # `\n` pair as a real newline escape. Splitting on it truncated the closer before
        # `--admin`, so the deny never fired.
        _code, _text, record = self.mod.evaluate(
            self.payload("25-partial-literal-backslash-before-admin.jsonl"), environ={})
        self.assertEqual("not-allow-listed", record["reason"])
        self.assertIn("--admin", record["closer"])

    def test_the_message_never_calls_the_step_reversible(self):
        # ⚠️ A merge is irreversible. The old text said "authorise for a reversible,
        # in-scope, non-production step" AND "keep the line if the action is
        # irreversible" — self-contradictory on the exact closer the allow-list now
        # releases, so a careful model kept the gate and the operator still paid it.
        _code, text, _record = self.mod.evaluate(
            self.payload("09-gh-pr-merge.jsonl"), environ={})
        self.assertNotIn("reversible", text.lower())
        # The precondition replaces the escape hatch, and it names the merge's own rule.
        self.assertIn("bot-approved", text)
        self.assertIn("CI is green", text)

    def test_prod_deploy_stays_the_operators(self):
        _code, _text, record = self.mod.evaluate(
            self.payload("08-prod-buca.jsonl"), environ={})
        self.assertEqual("not-allow-listed", record["reason"])

    def test_stop_hook_active_allows_when_nothing_was_blocked(self):
        # The loop guard: without it a continued turn ending on the same closer re-blocks
        # forever. With no prior block on record the retry is allowed, exactly as before.
        code, _text, record = self.mod.evaluate(
            self.payload("01-github-pr-watch.jsonl", stop_hook_active=True),
            environ={self.mod.STATE_DIR_ENV: self.dir})
        self.assertEqual(0, code)
        self.assertEqual("stop-hook-active", record["reason"])

    def test_a_re_emitted_closer_is_blocked_once_more_then_allowed(self):
        # ⚠️ The SC2 fixture: a closer the lint blocked once must NOT be admitted on the
        # retry. The bound comes from the hook's own record, so the sequence is
        # block → blocked-retry → allow. Three asserts, because a fix that blocks the
        # retry but never releases it would loop, and that is the guard's whole purpose.
        env = {self.mod.STATE_DIR_ENV: self.dir}
        payload = self.payload("37-gh-pr-ready-with-repo-flag.jsonl")

        first = self.mod.evaluate(payload, environ=env)
        self.assertEqual(2, first[0])
        self.assertEqual("allow-listed", first[2]["reason"])
        self.mod.write_record(first[2], directory=self.dir)

        retry = self.mod.evaluate(dict(payload, stop_hook_active=True), environ=env)
        self.assertEqual(2, retry[0], "the retry must be blocked, not released")
        self.assertEqual("blocked-retry", retry[2]["reason"])
        self.assertIn("re-emitted unchanged", retry[1])
        self.mod.write_record(retry[2], directory=self.dir)

        third = self.mod.evaluate(dict(payload, stop_hook_active=True), environ=env)
        self.assertEqual(0, third[0], "a third identical stop is allowed — the guard is bounded")
        self.assertEqual("stop-hook-active", third[2]["reason"])

    def test_a_different_closer_on_the_retry_is_allowed(self):
        # The bound keys on the closer, not the session: a continued turn that ends on a
        # *different* gate is the guard's normal case and must not be re-blocked.
        env = {self.mod.STATE_DIR_ENV: self.dir}
        first = self.mod.evaluate(
            self.payload("37-gh-pr-ready-with-repo-flag.jsonl"), environ=env)
        self.mod.write_record(first[2], directory=self.dir)
        code, _text, record = self.mod.evaluate(
            self.payload("01-github-pr-watch.jsonl", stop_hook_active=True), environ=env)
        self.assertEqual(0, code)
        self.assertEqual("stop-hook-active", record["reason"])

    def _retry_transcript(self, you_text, ends_text=None):
        """One assistant message carrying `👤 You:` and, optionally, an `⏰ Ends:` line."""
        lines = ["🟢 ACTIVE · nothing running"]
        if ends_text is not None:
            lines.append("⏰ Ends:   " + ends_text)
        lines.append("👤 You: " + you_text)
        path = os.path.join(self.dir, "retry.jsonl")
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(json.dumps({
                "type": "assistant", "timestamp": "2026-11-05T20:00:00Z",
                "message": {"role": "assistant", "content": [
                    {"type": "text", "text": "\n".join(lines)}]}}) + "\n")
        return path

    def _blocked_then_retry(self, you_text, first_ends, retry_ends):
        env = {self.mod.STATE_DIR_ENV: self.dir}
        first = self.mod.evaluate(
            {"transcript_path": self._retry_transcript(you_text, first_ends),
             "stop_hook_active": False, "session_id": "test-session"}, environ=env)
        self.assertEqual(2, first[0], "the first stop must block, or the retry is not reached")
        self.mod.write_record(first[2], directory=self.dir)
        return self.mod.evaluate(
            {"transcript_path": self._retry_transcript(you_text, retry_ends),
             "stop_hook_active": True, "session_id": "test-session"}, environ=env)

    def test_a_changed_ends_line_on_the_retry_is_allowed(self):
        # ⚠️ The observable is part of "unchanged", not decoration. A continued turn
        # that keeps `👤 You:` byte-identical and fixes ONLY its `⏰ Ends:` line has done
        # what the block asked for; comparing `closer` alone re-blocked it, and the only
        # escape left was rewording a line that was already correct.
        code, _text, record = self._blocked_then_retry(
            "approve: `gh -R Seibert-Data/shared pr ready 24` then `/github-pr-review-trigger 24`",
            "a background shell dies with the turn",
            # ⚠️ An absolute path, not a `~` one: the fixture only needs the `file` arm to
            # match, and a home-directory path in test data reads as a machine-local
            # reference to the self-containment rule.
            "`/tmp/state/probe.json` is written")
        self.assertEqual(0, code, "a corrected Ends line must release the retry")
        self.assertEqual("stop-hook-active", record["reason"])

    def test_a_changed_ends_retry_reports_the_current_reason(self):
        # ⚠️ Whatever this stop emits is built from the CURRENT evaluation, never the
        # previous stop's. The previous complaint (`session-bound-ends`, whose wording names
        # `run-in-background-shell`) must not be re-printed on a retry that changed its
        # observable — re-printing it is what made a correct fix look unheeded.
        #
        # ⚠️ The exit code is deliberately NOT asserted. With the fix a changed Ends line is
        # RELEASED, so `text` is empty and the property holds trivially; without it the retry
        # is blocked and the property STILL holds, because `_retry_message()` is handed the
        # current evaluation's text — this pins that property rather than driving a second
        # code path, which is what the property already did before the retry fix.
        _code, text, _record = self._blocked_then_retry(
            "approve: `gh -R Seibert-Data/shared pr ready 24` then `/github-pr-review-trigger 24`",
            "a background shell dies with the turn",
            "PR #9999 in bborbe/nope")
        self.assertNotIn("run-in-background-shell", text)
        self.assertNotIn("dies with the turn", text)

    def test_the_block_record_carries_the_ends_it_judged(self):
        # ⚠️ The comparison is possible only because the record carries the line it
        # decided on, and it comes from the SAME single scan `evaluate` already performs —
        # no second transcript read is introduced.
        path = self._retry_transcript(
            "approve: `gh -R Seibert-Data/shared pr ready 24`",
            "a background shell dies with the turn")
        code, _text, record = self.mod.evaluate(
            {"transcript_path": path, "stop_hook_active": False,
             "session_id": "test-session"}, environ={})
        self.assertEqual(2, code)
        self.assertIn("a background shell dies with the turn", record["ends"])

        # A closer with no Ends line records `None`, so "cannot tell" stays distinguishable
        # from "the line was corrected".
        _code, _text, no_ends = self._closer("approve: `gh pr ready 24`")
        self.assertIsNone(no_ends["ends"])

    def test_kill_switch_allows(self):
        code, _text, record = self.mod.evaluate(
            self.payload("01-github-pr-watch.jsonl"),
            environ={self.mod.KILL_SWITCH_ENV: "off"})
        self.assertEqual(0, code)
        self.assertEqual("kill-switch", record["reason"])

    def test_truncated_transcript_fails_open(self):
        code, _text, record = self.mod.evaluate(
            self.payload("12-truncated.jsonl"), environ={})
        self.assertEqual(0, code)
        self.assertEqual("no-closer", record["reason"])

    def test_missing_transcript_path_fails_open(self):
        code, _text, record = self.mod.evaluate(
            {"stop_hook_active": False, "session_id": "x"}, environ={})
        self.assertEqual(0, code)
        self.assertEqual("no-transcript-path", record["reason"])

    def test_record_written_on_allow_and_block(self):
        _code, _text, block = self.mod.evaluate(
            self.payload("01-github-pr-watch.jsonl"), environ={})
        _code, _text, allow = self.mod.evaluate(
            self.payload("08-prod-buca.jsonl"), environ={})
        self.mod.write_record(block, directory=self.dir)
        self.mod.write_record(allow, directory=self.dir)
        path = os.path.join(self.dir, "test-session.jsonl")
        with open(path, encoding="utf-8") as fh:
            rows = [json.loads(line) for line in fh]
        self.assertEqual(["block", "allow"], [r["decision"] for r in rows])

    def test_cli_exit_codes(self):
        # The real contract is the process exit code, so exercise main() once per arm.
        env = dict(os.environ)
        env[self.mod.STATE_DIR_ENV] = self.dir
        for name, expected in (("01-github-pr-watch.jsonl", 2),
                               ("08-prod-buca.jsonl", 0)):
            with self.subTest(fixture=name):
                proc = subprocess.run(
                    [sys.executable, _SCRIPT],
                    input=json.dumps(self.payload(name)),
                    capture_output=True, text=True, env=env, check=False)
                self.assertEqual(expected, proc.returncode)
                if expected:
                    self.assertIn("closer-gate-lint", proc.stderr)
                else:
                    self.assertEqual("", proc.stderr)

    def test_each_session_bound_class_is_flagged_with_class_and_phrase(self):
        for name, cls in ENDS_POSITIVE.items():
            with self.subTest(fixture=name):
                code, text, record = self.mod.evaluate(self.payload(name), environ={})
                self.assertEqual(2, code)
                self.assertEqual("session-bound-ends", record["reason"])
                self.assertEqual("block", record["decision"])
                self.assertEqual(cls, record["class"])
                self.assertIn(record["phrase"], text)
                self.assertIn("must outlive the session", text)

    def test_pane_619_closer_is_the_regression(self):
        # ⚠️ The measured shape: `👤 You: nothing`, which the gate checks read as
        # `not-a-gate`. The `⏰ Ends:` check must run first or it never sees this line.
        _code, _text, record = self.mod.evaluate(
            self.payload("26-ends-background-agents-pane-619.jsonl"), environ={})
        self.assertEqual("chunk 7a and 7c completion notices (background agents)",
                         record["phrase"])
        self.assertIn("nothing", record["closer"])

    def test_a_monitor_watcher_does_not_make_the_observable_session_bound(self):
        # ⚠️ SC4's own clause — *"the in-session watcher may stay in the `(mechanism, id)`
        # slot"*. Measured 2026-11-25 on session de5e925c: the awaited thing is an external
        # git tag and the Monitor only watches it, but a whole-body read classed it
        # `monitor` — reding the day and restarting the goal's 7-day window.
        for line in (
            "⏰ Ends: tag on `bborbe/github-update-go-agent` containing `d0849b7a`, "
            "observed by Monitor `bkrc2l2og`.",
            "⏰ Ends: the next push to `bborbe/trading-lib` master (Monitor b6yrejohe, 15 min)",
            "⏰ Ends: `bborbe/claude-supervisor` master gains a commit via Monitor `bq7xk2m1a`",
            "⏰ Ends: the review lands (mechanism: Monitor bgrk3kjv1)",
            "⏰ Ends: the worker exits, or the task page turns terminal "
            "(mechanism: ScheduleWakeup 17:56)",
        ):
            with self.subTest(line=line):
                self.assertIsNone(self.mod.session_bound_class(line))

    def test_the_awaited_thing_itself_still_reds(self):
        # The other half of the same clause: a watcher slot is legal only when something
        # else is awaited. These name a mechanism AS the observable, so they stay red —
        # the producer rule is what keeps the largest real population (125 bare
        # `(ScheduleWakeup …)` slots) from being cleared by the strip.
        cases = {
            "⏰ Ends: Monitor bgtbwa5go reports the generator exited": "monitor",
            "⏰ Ends: nothing (Monitor bgtbwa5go)": "monitor",
            "⏰ Ends: next fleet round 18:26 (ScheduleWakeup, 900 s)": "schedule-wakeup",
            "⏰ Ends: the build finishes (run_in_background shell b7k2)":
                "run-in-background-shell",
            "⏰ Ends: chunk 7a and 7c completion notices (background agents)":
                "background-sub-agent",
            "⏰ Ends: the readiness audit returns "
            "(mechanism: harness sub-agent completion notification)": "background-sub-agent",
        }
        for line, cls in cases.items():
            with self.subTest(line=line):
                self.assertEqual(cls, self.mod.session_bound_class(line))

    def test_a_durable_observable_clears_a_watcher_in_the_slot(self):
        # The operator's "observable only" scope: the watcher may stay in the slot.
        for name in ("31-ends-file-path.jsonl", "32-ends-card-id.jsonl",
                     "33-ends-defer-date.jsonl", "34-ends-external-probe.jsonl",
                     "35-ends-monitor-in-path.jsonl", "36-ends-pr-watch-compliant.jsonl",
                     "38-ends-iso-datetime.jsonl"):
            with self.subTest(fixture=name):
                code, text, record = self.mod.evaluate(self.payload(name), environ={})
                self.assertEqual(0, code)
                self.assertEqual("", text)
                self.assertIsNone(record["class"])
                self.assertIsNone(record["phrase"])

    def test_a_liveness_probe_on_a_full_session_id_is_durable(self):
        # Measured 2026-11-19 in the Fleet Manager session: the lint blocked this
        # compliant line as `run-in-background-shell`. No DURABLE arm covered a local
        # probe, so the `(background shell …)` mechanism slot — which CLAUDE.md
        # § Async State Closer REQUIRES — decided the outcome. The probe is re-runnable
        # after the session ends, which is the closer contract's own test.
        for body in (
            "⏰ Ends:   `session-liveness.py --check 345a6131-f063-45bf-a2fb-7caba6718425`"
            " reads LIVE (background shell bnu7e6xx6)",
            "⏰ Ends:   `session-liveness.py --check` reads LIVE for"
            " `345a6131-f063-45bf-a2fb-7caba6718425` and"
            " `49b471f1-a8a6-48b0-b2b2-14b9cb2437e3` (background shell bnu7e6xx6)",
            # the name the emitted re-check command uses since PR #1465
            "⏰ Ends:   `liveness-oracle.py --check 345a6131-f063-45bf-a2fb-7caba6718425`"
            " reads LIVE (background shell bnu7e6xx6)",
        ):
            with self.subTest(body=body):
                self.assertIsNone(self.mod.session_bound_class(body))
        # The other half, and the guard against a permissive fix: the arm keys on the
        # probe AND a full uuid, so either half alone still blocks.
        for body in (
            # an 8-char prefix is not re-probeable (`/supervisor:open` refuses it)
            "⏰ Ends:   `session-liveness.py --check 345a6131` reads LIVE"
            " (background shell bnu7e6xx6)",
            "⏰ Ends:   `liveness-oracle.py --check 345a6131` reads LIVE"
            " (background shell bnu7e6xx6)",
            # the same uuid against a non-probe script
            "⏰ Ends:   `foo.py --check 345a6131-f063-45bf-a2fb-7caba6718425` reads LIVE"
            " (background shell bnu7e6xx6)",
            # the probe with no id at all
            "⏰ Ends:   `session-liveness.py --check` reads LIVE"
            " (background shell bnu7e6xx6)",
            # a uuid with no probe name
            "⏰ Ends:   345a6131-f063-45bf-a2fb-7caba6718425 is the id"
            " (background shell bnu7e6xx6)",
        ):
            with self.subTest(body=body):
                self.assertEqual("run-in-background-shell",
                                 self.mod.session_bound_class(body))

    def test_a_vault_cli_task_field_read_is_durable(self):
        # Second measured repro, same run: a task-file field stays readable after the
        # session ends, so it is durable — but the `(sub-agent spawn)` slot matched
        # `background-sub-agent` and no DURABLE arm covered the read.
        for body in (
            '⏰ Ends:   vault-cli --vault private-personal task get'
            ' "A Manager Is Never Headless and Arms Its Own Loop on Resume"'
            " claude_session_id is non-empty (sub-agent spawn)",
            '⏰ Ends:   `vault-cli task get "Some Task" phase` prints execution'
            " (background shell bnu7e6xx6)",
        ):
            with self.subTest(body=body):
                self.assertIsNone(self.mod.session_bound_class(body))
        # A bare `task get` names no field, so it re-reads nothing observable.
        self.assertEqual("background-sub-agent", self.mod.session_bound_class(
            '⏰ Ends:   vault-cli task get "Some Task" prints execution'
            " (sub-agent spawn)"))

    def test_a_non_durable_observable_is_still_blocked_by_its_slot(self):
        # ⚠️ The regression guard for the durable-first ordering, NOT a discriminator for
        # the new arms — it passes before and after. A background shell dies with the
        # session, so the slot decides; that is exactly why stripping the parenthetical
        # (the rejected fix) would newly allow this line.
        self.assertEqual("run-in-background-shell", self.mod.session_bound_class(
            "⏰ Ends: the background shell finishes (background shell bnu7e6xx6)"))
        self.assertIsNone(self.mod.session_bound_class(
            "⏰ Ends:   `/tmp/x.log` exists (background shell bnu7e6xx6)"))

    def test_an_unqualified_pr_reference_is_blocked(self):
        # ⚠️ Both recorded bare shapes, verbatim: `PR #516` and `PR 738` (no hash). A
        # matcher built to `PR #N` alone passes the second, which is just as unprobeable.
        for name, phrase in (
            ("46-ends-pr-bare-hash.jsonl", "PR #516"),
            ("47-ends-pr-bare-nohash.jsonl", "PR 738"),
            ("48-ends-pr-repo-only.jsonl", "nuke#567"),
        ):
            with self.subTest(fixture=name):
                code, text, record = self.mod.evaluate(self.payload(name), environ={})
                self.assertEqual(2, code)
                self.assertEqual("unqualified-pr-reference", record["reason"])
                self.assertEqual("block", record["decision"])
                self.assertEqual(phrase, record["phrase"])
                self.assertIn(phrase, text)
                self.assertIn("owner/repo#N", text)

    def test_a_qualified_pr_reference_passes_the_same_check(self):
        # ⚠️ The positive control. A matcher that blocked every PR-bearing closer would
        # satisfy the negative test above and refuse every compliant closer on the machine.
        for name in ("36-ends-pr-watch-compliant.jsonl", "49-ends-pr-qualified.jsonl",
                     "50-ends-pr-url.jsonl"):
            with self.subTest(fixture=name):
                code, text, record = self.mod.evaluate(self.payload(name), environ={})
                self.assertEqual(0, code)
                self.assertEqual("", text)
                self.assertIsNone(record["phrase"])

    def test_unqualified_pr_matches_the_recorded_shapes(self):
        # The four shapes the attention store actually carries, plus the two negatives
        # that must never be flagged.
        for body, expected in (
            ("⏰ Ends:   PR #516 bot verdict at d706efbc", "PR #516"),
            ("⏰ Ends:   PR 738 approved on its head SHA", "PR 738"),
            ("⏰ Ends:   PR#42 merged", "PR#42"),
            ("⏰ Ends:   nuke#567's current commit gets a verdict", "nuke#567"),
            # ⚠️ `pull request <n>` is bare too — `observable-reprobe.py`'s `_BARE` accepts
            # it, so a matcher that missed it would pass a closer the probe refuses.
            ("⏰ Ends:   pull request 12 gets a verdict", "pull request 12"),
            # ⚠️ The plural too: `observables("pull requests 12")` returns `[]`, so the
            # probe resolves nothing and the wait is unprobeable either way.
            ("⏰ Ends:   pull requests 12 get a verdict", "pull requests 12"),
        ):
            with self.subTest(body=body):
                self.assertEqual(expected, self.mod.unqualified_pr(body))
        for body in (
            # Qualified: `owner/repo#N` and a `/pull/N` URL both clear.
            "⏰ Ends:   bborbe/nuke#698 merged",
            "⏰ Ends:   https://github.com/bborbe/nuke/pull/698 reaches MERGED",
            # Scheme-less is a common copy shape and the probe resolves it, so it counts.
            "⏰ Ends:   github.com/bborbe/nuke/pull/698 reaches MERGED",
            # A bare `#N` with no `PR` word is deliberately out of scope — `#` also
            # introduces issue numbers and headings.
            "⏰ Ends:   the verdict lands on #973",
            "⏰ Ends:   ~/.claude/state/batch/7a.json exists",
        ):
            with self.subTest(body=body):
                self.assertIsNone(self.mod.unqualified_pr(body))

    def test_pr_without_number_matches_the_word_only_shapes(self):
        # The recorded word-only population: a PR named in words, with no number anywhere,
        # so `unqualified_pr` above cannot see it. `observables()` returns `[]` for every
        # one of these, which is why they are the same defect as a bare `PR #N`.
        for body, expected in (
            # The row that opened this: a repo AND a branch, and still no PR reference.
            ("⏰ Ends:   `bborbe/claude-supervisor` PR for branch `fix/x` reaching green",
             "PR"),
            ("⏰ Ends:   PR watch reports approval on `328f7ef9` and CI green", "PR"),
            ("⏰ Ends:   the PR watcher returns a verdict (background job bb3ta5gzx)", "PR"),
            # ⚠️ `pull request` in words is the same defect, and `_BARE` accepts the form
            # whenever a number follows it — so the word-only arm must catch the no-number
            # spelling or the two matchers leave a gap between them.
            ("⏰ Ends:   the pull request reaches green", "pull request"),
        ):
            with self.subTest(body=body):
                self.assertEqual(expected, self.mod.pr_without_number(body))
        for body in (
            # Any number the probe can see clears the slot — including the bare `#N` gap
            # this arm must NOT widen into.
            "⏰ Ends:   bborbe/nuke#698 merged",
            "⏰ Ends:   https://github.com/bborbe/nuke/pull/698 reaches MERGED",
            "⏰ Ends:   PR #516 bot verdict",
            # ⚠️ Lower case: the probe's `_BARE` carries `re.IGNORECASE`, so `pr 12` is an
            # observable. A case-sensitive mirror here would refuse a slot the probe can
            # resolve — the false block this file's doctrine forbids.
            "⏰ Ends:   the pr 12 verdict lands",
            "⏰ Ends:   the verdict lands on #973",
            # No PR word at all: a clock, a file, a person.
            "⏰ Ends:   ~/.claude/state/batch/7a.json exists",
            "⏰ Ends:   the vendor replies",
            # `PRs` is not `PR` — a word boundary, not a substring.
            "⏰ Ends:   PRs reach green",
        ):
            with self.subTest(body=body):
                self.assertIsNone(self.mod.pr_without_number(body))

    def test_a_qualified_reference_does_not_excuse_a_bare_one_in_the_same_slot(self):
        # ⚠️ Measured: `observables("PR #516 on bborbe/claude-supervisor#516")` returns TWO
        # entries, the second `repo: None`, and `verdict()` ANDs it to `unprobeable` — so
        # naming both leaves the wait unprobeable. A presence-based short-circuit passed
        # exactly this shape and would have shipped the defect the rule exists to remove.
        self.assertEqual("PR #516", self.mod.unqualified_pr(
            "⏰ Ends:   PR #516 on bborbe/claude-supervisor#516 gets a verdict"))
        self.assertEqual("PR #516", self.mod.unqualified_pr(
            "⏰ Ends:   PR #516 and bborbe/nuke#698 both land"))

    def test_a_watcher_timeout_is_not_a_clock_observable(self):
        # ⚠️ `times out ~18:40` dies with the watcher; only defer_date / an ISO date count.
        self.assertEqual("background-sub-agent", self.mod.session_bound_class(
            "⏰ Ends:   chunk 7a done (background agent a1, times out ~18:40)"))

    def test_an_iso_datetime_is_a_clock_observable(self):
        # ⚠️ Three boundary regressions, each caught on its own review round: a trailing
        # `\b` failed between `9` and `T`, then between the final digit and a `Z`, and a
        # `(?![\w-])` terminator newly blocked `2026-11-09-15:30` and
        # `2026-11-09-rollout` — `-` is a valid `fromisoformat` separator, and blocking a
        # compliant closer is the exact false positive this class exists to remove.
        # CLAUDE.md § Async State Closer names a clock as legal, so every form clears.
        for body in (
            "⏰ Ends:   2026-11-09T15:30:00+01:00 (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09T15:30Z (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09T15:30:00Z (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09T00:00:00Z (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09T15:30:00.5+01:00 (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09T15 (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09t15:30:00 (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09T15:30:00z (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09-15:30 (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09-rollout (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09 15:30 (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09 (CronCreate j4f2 as early wake)",
            "⏰ Ends:   defer_date 2026-11-09 (CronCreate j4f2 as early wake)",
            # ⚠️ Malformed time suffix, still a durable clock: its `T15` prefix is a
            # parser-accepted hour, so this clears on the same fail-open rule that lets
            # `2026-11-09 15:30abc` clear via its bare date. Blocking it would mean
            # rejecting a real date+hour the writer plainly meant.
            "⏰ Ends:   2026-11-09T15:30abc (CronCreate j4f2 as early wake)",
        ):
            with self.subTest(body=body):
                self.assertIsNone(self.mod.session_bound_class(body))
        # The other half, and the guard against a permissive fix: a truncated date blocks,
        # and two parser-accepted-but-separator-different clocks stay blocked (the known
        # limitation documented on the `clock` arm) — `2026-11-09123` reads as 23:00 and
        # `2026-11-09X15:30` as 15:30 under `parse_defer_date`, yet this arm accepts only
        # `[Tt ]` as the date/time separator.
        for body in (
            "⏰ Ends:   2026-11-9 (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09123 (CronCreate j4f2 as early wake)",
            "⏰ Ends:   2026-11-09X15:30 (CronCreate j4f2 as early wake)",
        ):
            with self.subTest(body=body):
                self.assertEqual("cron-create", self.mod.session_bound_class(body))

    def test_the_clock_comment_names_only_genuinely_rejected_forms(self):
        # ⚠️ Reads the SOURCE COMMENT, not the behaviour: a green suite passes with the
        # comment untouched, which is the defect this task exists to fix. The rejected
        # examples must name only forms the arm actually rejects, and the arm must be
        # documented as prefix-bounded rather than shape-bounded.
        with open(_SCRIPT, encoding="utf-8") as handle:
            source = handle.read()
        # The old rejected-examples list named two forms the arm CLEARS — `…T15` and
        # `…T15:30abc` — so their contiguous appearance as a rejected list is the failure.
        self.assertNotIn(
            "`2026-11-09T15`, `2026-11-09T15:30abc`",
            source,
            "the clock comment still lists `2026-11-09T15` / `2026-11-09T15:30abc` as "
            "rejected; both CLEAR the arm",
        )
        # The prefix-bounded looseness must be stated, not left implicit.
        self.assertIn(
            "PREFIX-bounded",
            source,
            "the clock comment must state that the arm is prefix-bounded",
        )
        # At least one genuinely rejected form must still be named, so deleting the
        # examples wholesale cannot satisfy the check vacuously.
        self.assertTrue(
            "2026-11-09abc" in source or "2026-11-0912" in source,
            "the clock comment must still name a genuinely rejected form",
        )
        # And the separator limitation must be stated, per the SC2 half.
        self.assertIn(
            "Known limitation",
            source,
            "the clock comment must state the separator limitation",
        )

    def test_a_representative_sample_of_parser_accepted_clocks_clears_the_clock_class(self):
        # ⚠️ A SAMPLE, not the parser's full accepted set. `parse_defer_date` accepts an
        # unbounded family — `fromisoformat` takes any single separator character and any
        # fraction precision — so no literal list can be exhaustive and this test must not
        # claim parity. What it pins is that the two sides agree on every shape seen so
        # far, including the three that each cost a review round (`…T15:30`, `…T15:30Z`,
        # `…-15:30`). The assertion is two-sided by construction: each value must be
        # parser-accepted AND lint-cleared, so an entry the parser rejects fails here
        # rather than silently widening the gate.
        # The parser is `claude-wrapper defer-date` now; `leaf-port.py` is its client, so
        # this still compares the real parser against the lint rather than a copy.
        spec = importlib.util.spec_from_file_location(
            "leaf_port", os.path.join(os.path.dirname(_HERE), "leaf-port.py"))
        defer = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(defer)
        sample = (
            "2026-11-09",
            "2026-11-09T00:00:00Z",
            "2026-11-09T15",
            "2026-11-09T15:30",
            "2026-11-09T15:30Z",
            "2026-11-09T15:30:00Z",
            "2026-11-09T15:30:00z",
            "2026-11-09t15:30:00",
            "2026-11-09T15:30:00+01:00",
            "2026-11-09T15:30:00-05:00",
            "2026-11-09T15:30:00",
            "2026-11-09 15:30:00",
            "2026-11-09-15:30",
        )
        for value in sample:
            with self.subTest(value=value):
                _parsed, reason = defer.parse_defer_date(value)  # leaf-port → the Go parser
                self.assertIsNone(reason, f"{value!r} is not parser-accepted — fix the sample")
                self.assertIsNone(
                    self.mod.session_bound_class(
                        f"⏰ Ends:   {value} (CronCreate j4f2 as early wake)"),
                    f"{value!r} is parser-accepted but the lint blocks it")

    def test_lowercase_monitor_in_a_path_is_not_the_monitor_class(self):
        self.assertIsNone(self.mod.session_bound_class(
            "⏰ Ends:   the monitor-check job reports done (polled 30s, b77)"))

    def test_ends_from_an_older_message_is_never_read(self):
        # ⚠️ The latest closer has no `⏰ Ends:`; an older WAITING message does. Reading
        # the older one would judge a wait the session already left.
        path = os.path.join(self.dir, "t.jsonl")
        older = {"type": "assistant", "message": {"content": [{"type": "text", "text":
                 "🟡 WAITING\n👤 You: nothing\n⏰ Ends:   notices (background agents)"}]}}
        newer = {"type": "assistant", "message": {"content": [{"type": "text", "text":
                 "🔵 READY\n👤 You: pick — 1. X (recommended) · 2. Y"}]}}
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(json.dumps(older) + "\n" + json.dumps(newer) + "\n")
        code, _text, record = self.mod.evaluate(
            {"transcript_path": path, "stop_hook_active": False, "session_id": "s"},
            environ={})
        self.assertEqual(0, code)
        self.assertIsNone(record["class"])

    def test_stop_hook_active_allows_a_session_bound_ends(self):
        code, _text, record = self.mod.evaluate(
            self.payload("26-ends-background-agents-pane-619.jsonl", stop_hook_active=True),
            environ={})
        self.assertEqual(0, code)
        self.assertEqual("stop-hook-active", record["reason"])

    def test_record_carries_class_and_phrase_on_allow_and_block(self):
        env = dict(os.environ)
        env[self.mod.STATE_DIR_ENV] = self.dir
        for name, expected in (("26-ends-background-agents-pane-619.jsonl", 2),
                               ("36-ends-pr-watch-compliant.jsonl", 0)):
            proc = subprocess.run(
                [sys.executable, _SCRIPT], input=json.dumps(self.payload(name)),
                capture_output=True, text=True, env=env, check=False)
            self.assertEqual(expected, proc.returncode)
        with open(os.path.join(self.dir, "test-session.jsonl"), encoding="utf-8") as fh:
            rows = [json.loads(line) for line in fh]
        self.assertEqual("background-sub-agent", rows[0]["class"])
        self.assertIn("background agents", rows[0]["phrase"])
        self.assertIn("class", rows[1])
        self.assertIsNone(rows[1]["class"])

    def test_cli_malformed_stdin_fails_open(self):
        env = dict(os.environ)
        env[self.mod.STATE_DIR_ENV] = self.dir
        proc = subprocess.run([sys.executable, _SCRIPT], input="not json",
                              capture_output=True, text=True, env=env, check=False)
        self.assertEqual(0, proc.returncode)


if __name__ == "__main__":
    unittest.main()
