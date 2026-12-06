#!/usr/bin/env python3
"""Cases for `scripts/permission-tier.py`, driven by the shared fixture both classifiers run.

The fixture (`server/permission-tier.fixtures.json`) is the contract: `server/permission-tier.mjs`
runs the same cases, so a case changed here moves both suites. Every case ASSERTS its tier, and its
form when the fixture names one — a fixture with named cases and no assertion would pin nothing.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import json
import os
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))
_ROOT = os.path.dirname(os.path.dirname(_HERE))
_SCRIPT = os.path.join(_ROOT, "scripts", "permission-tier.py")
_FIXTURE = os.path.join(_ROOT, "server", "permission-tier.fixtures.json")

_spec = importlib.util.spec_from_file_location("permission_tier", _SCRIPT)
tier = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(tier)

with open(_FIXTURE, encoding="utf-8") as fh:
    CASES = json.load(fh)["cases"]
ENTRIES = tier.load_allowlist()


class FixtureCases(unittest.TestCase):
    def test_every_case(self):
        self.assertGreater(len(CASES), 40)
        for case in CASES:
            with self.subTest(case=case["id"]):
                got = tier.tier_for(case["tool"], case["input"], ENTRIES)
                self.assertEqual(got["tier"], case["tier"], got["reason"])
                if "form" in case:
                    self.assertEqual(got["form"], case["form"], got["reason"])

    def test_bad_examples_are_manager(self):
        bad = [c for c in CASES if c["id"].startswith("bad-example-")]
        self.assertEqual(len(bad), 3)
        for case in bad:
            self.assertEqual(tier.tier_for(case["tool"], case["input"], ENTRIES)["tier"], "manager")


class EveryFormIsCovered(unittest.TestCase):
    """A form the classifier can return but no fixture case exercises is an untested gate."""

    def test_every_returned_form_has_a_case(self):
        import re
        with open(_SCRIPT, encoding="utf-8") as fh:
            source = fh.read()
        returned = set(re.findall(r'return "([a-z][a-z/-]+)"', source)) - {"manager", "operator", "allowlist"}
        returned |= {f for f, _ in tier._TEXT_FORMS} | {"unverifiable"}
        covered = {c["form"] for c in CASES if "form" in c}
        self.assertEqual(sorted(returned - covered), [])


class NoGitOnTheAllowlist(unittest.TestCase):
    """Git reads are code execution (`core.fsmonitor`), so none may ever be `allowlist`."""

    def test_git_reads_never_allowlist(self):
        for cmd in ("git status", "git log", "git diff", "git show", "git rev-parse HEAD"):
            self.assertEqual(tier.tier_for("Bash", {"command": cmd}, ENTRIES)["tier"], "manager", cmd)

    def test_shipped_allowlist_has_no_git_or_kubectl(self):
        heads = {e["prefix"].split()[0] for e in ENTRIES}
        self.assertFalse({h for h in heads if h == "git" or h.startswith("kubectl")})


class FailClosed(unittest.TestCase):
    def test_missing_allowlist_file_yields_no_entries(self):
        self.assertEqual(tier.load_allowlist("/nonexistent/manager-allowlist.json"), [])

    def test_allowlist_entry_needs_its_confinement(self):
        got = tier.tier_for("Bash", {"command": "make test"}, ENTRIES, {})
        self.assertEqual(got["tier"], "manager")
        got = tier.tier_for("Bash", {"command": "make test"}, ENTRIES, {"runnerConfigClean": True})
        self.assertEqual(got["tier"], "allowlist")

    def test_truncated_payload_is_operator(self):
        payload = "Bash: echo " + "x" * (tier.PAYLOAD_CAP - 11)
        self.assertEqual(len(payload), tier.PAYLOAD_CAP)
        self.assertEqual(tier.tier_for_payload(payload)["tier"], "operator")

    def test_payload_parse(self):
        self.assertEqual(tier.tier_for_payload("Bash: git status")["tier"], "manager")
        self.assertEqual(tier.tier_for_payload("Write: /Users/x/.ssh/id_rsa")["form"], "secret")
        self.assertEqual(tier.tier_for_payload("no tool here")["tier"], "operator")


class Lexer(unittest.TestCase):
    def test_redirect_ampersand_is_not_a_separator(self):
        segs, _, _ = tier.lex("make test 2>&1 | tail -3")
        self.assertEqual(segs, ["make test 2>&1", "tail -3"])

    def test_quoted_separator_stays_in_segment(self):
        segs, _, _ = tier.lex('git commit -m "a; b && c"')
        self.assertEqual(len(segs), 1)

    def test_nested_substitution_collected(self):
        _, nested, _ = tier.lex('echo "$(git rev-parse HEAD)" `date`')
        self.assertEqual(nested, ["git rev-parse HEAD", "date"])


class QuotedBraces(unittest.TestCase):
    """Only an UNQUOTED, unescaped `{a,b}` is brace expansion; quoted or escaped braces are literal."""

    def _got(self, cmd):
        return tier.tier_for("Bash", {"command": cmd}, ENTRIES, {"runnerConfigClean": True})

    def test_real_brace_expansion_stays_unverifiable(self):
        for cmd in ("cat ~/{.netrc,x}", "echo {a,b}", "echo {a,'b'}", "echo x{a,b}y", "echo 'unterminated {a,b}"):
            got = self._got(cmd)
            self.assertEqual(got.get("form"), "unverifiable", cmd)

    def test_quoted_braces_are_not_unverifiable(self):
        for cmd in (
            "gh -R bborbe/x pr view 1 --json a,b --jq '{a: .a, b: .b}'",
            "jq '{\"a\":1,\"b\":2}' f.json",
            'echo "{a,b}"',
            "echo \\{a,b\\}",
            "echo {'a,b'}",
        ):
            got = self._got(cmd)
            self.assertNotEqual(got.get("form"), "unverifiable", cmd)

    def test_quoted_gh_jq_is_manager_tier(self):
        got = self._got("gh -R bborbe/x pr view 1 --json a,b --jq '{a: .a, b: .b}'")
        self.assertEqual(got["tier"], "manager", got["reason"])

    def test_substitution_inside_double_quotes_is_unverifiable(self):
        for cmd in (
            'cat "$(: "\'")"/Users/bborbe/{.netrc,x}"$(: "\'")"',
            'cat "`: "\'"`"/Users/bborbe/{.netrc,x}"`: "\'"`"',
        ):
            self.assertEqual(self._got(cmd).get("form"), "unverifiable", cmd)

    def test_sequence_expansion_is_unverifiable(self):
        self.assertEqual(self._got("cat ~/.netr{c..c}").get("form"), "unverifiable")

    def test_brace_after_quoted_word_is_unverifiable(self):
        for cmd in ("echo 'x'{a,b}", 'echo "a"{b,c}', 'echo "a\\"b"{c,d}'):
            self.assertEqual(self._got(cmd).get("form"), "unverifiable", cmd)

    def test_nested_quoted_braces_are_literal(self):
        self.assertNotEqual(self._got('echo "$(echo "{a,b}")"').get("form"), "unverifiable")

    def test_masker_fails_closed_on_unterminated_input(self):
        for seg in ("echo 'abc", 'echo "abc', "echo abc\\"):
            self.assertTrue(tier._unquoted_brace_expansion(seg), seg)

    def test_parameter_expansion_cannot_end_a_brace_list_early(self):
        for cmd in ("cat ~/{${x}.netrc,y}", "cat ~/.{${x}netrc,y}", "cat ~/{${x:-.netrc},y}", "cat ~/{${x},.netrc}"):
            self.assertEqual(self._got(cmd).get("form"), "unverifiable", cmd)

    def test_plain_parameter_expansion_is_not_a_brace_list(self):
        for cmd in ("cat ${HOME}/x", "echo ${x:-{a,b}}"):
            self.assertNotEqual(self._got(cmd).get("form"), "unverifiable", cmd)

    def test_ansi_c_quote_stays_fail_closed(self):
        # `$'…'` is rejected as unverifiable elsewhere (shlex does not model it); not loosened here.
        self.assertEqual(self._got("echo $'{a,b}'").get("form"), "unverifiable")


class QuotedHereStringMarkerIsNotAHereString(unittest.TestCase):
    """A `<<<` inside quotes is literal text, and parking on it blocks read-only work.

    Measured 2026-11-29: `grep -cE '^(<<<<<<<|=======|>>>>>>>)'` — the changelog
    conflict-marker check every shipping run performs — was rated `operator` /
    `unverifiable`, because the guard was a bare `"<<<" in cmd` over the whole
    command. A worker parked on it and the gate-answerer had to leave the card for
    the operator. The guard now asks the lexical question instead, and the genuine
    here-string keeps its fail-closed verdict.
    """

    def _got(self, cmd):
        return tier.tier_for("Bash", {"command": cmd}, ENTRIES, {"runnerConfigClean": True})

    def test_quoted_marker_patterns_read_manager(self):
        for cmd in (
            "grep -cE '^(<<<<<<<|=======|>>>>>>>)' f.md",
            "grep -cE '<<<<<<<' f.md",
            "grep -cE '<<<' f.md",
            'grep -cE "<<" f.md',
        ):
            with self.subTest(cmd=cmd):
                self.assertEqual(self._got(cmd).get("tier"), "manager", cmd)

    def test_quoted_filename_operand_reads_manager(self):
        # The only addressable form of such a filename: quoting it is what makes it a word.
        self.assertEqual(self._got("grep -cE x './a<<<b.md'").get("tier"), "manager")

    def test_unquoted_marker_stays_unverifiable(self):
        # Not a filename: the shell parses this `<<<` as a here-string, so the input is unseen.
        self.assertEqual(self._got("grep -cE x ./a<<<b.md").get("form"), "unverifiable")

    def test_genuine_here_strings_stay_unverifiable(self):
        for cmd in ("bash <<< 'git push --force'", "grep x <<< 'text'", 'cat <<<"$x"'):
            with self.subTest(cmd=cmd):
                self.assertEqual(self._got(cmd).get("form"), "unverifiable", cmd)

    def test_the_marker_check_is_derived_from_the_lexer(self):
        # The guard reports what `lex` already parses, rather than re-scanning: three
        # hand-rolled scans each missed a construct bash treats as significant
        # (`#` comments, heredoc bodies, `)` as a word start, backtick substitutions).
        cases = [
            ("a <<< b", "operator"),
            ("a '<<<' b", "manager"),
            ('a "<<<" b', "manager"),
            ("a <<<b", "operator"),
            ("a '<'<<' b", "operator"),
            ("plain command", "manager"),
        ]
        for cmd, expected in cases:
            with self.subTest(cmd=cmd):
                self.assertEqual(self._got(cmd).get("tier"), expected, cmd)

    def test_a_backtick_comment_does_not_hide_a_later_herestring(self):
        # Review finding on b5474099: a backtick substitution holding a comment with an
        # apostrophe desynced the hand-rolled scan. The lexer extracts the substitution
        # as its own command, so the outer `<<<` is still seen.
        cmd = "`# don't`\nbash <<< 'git push --force'"
        self.assertEqual(self._got(cmd).get("form"), "unverifiable")

    def test_a_comment_quote_does_not_hide_a_later_herestring(self):
        # The fail-open this guard must never have: `# don't` leaves an odd quote that
        # would swallow the next line and hide a real here-string.
        cmd = "# don't do this\nbash <<< 'git push --force'"
        self.assertEqual(self._got(cmd).get("form"), "unverifiable")

    def test_a_heredoc_body_does_not_hide_a_later_herestring(self):
        cmd = "cat <<EOF\nit's fine\nEOF\nbash <<< 'git push --force'"
        self.assertEqual(self._got(cmd).get("form"), "unverifiable")

    def test_a_paren_then_comment_does_not_hide_a_later_herestring(self):
        # Review finding on 912196d5: `)` is a separator to bash and to `lex`, so `#` after it
        # starts a comment. Omitting `)` from the word-start set read `#it's` as code, desynced
        # on the apostrophe and swallowed the next line's here-string — fail-open.
        cmd = "(true)#it's\nbash <<< 'git push --force'"
        self.assertEqual(self._got(cmd).get("form"), "unverifiable")

    def test_a_comment_without_a_herestring_stays_manager(self):
        self.assertEqual(self._got("# don't\nls").get("tier"), "manager")

    def test_the_real_multiline_marker_check_reads_manager(self):
        # The command that parked a worker on 2026-11-29: three lines, no heredoc, no comment.
        cmd = (
            "F=/tmp/CHANGELOG.md\n"
            "echo \"markers: $(grep -cE '^(<<<<<<<|=======|>>>>>>>)' \"$F\")\"\n"
            "awk '/^## /{sec=$0} /x/{print sec}' \"$F\"\n"
            "sed -n '9,20p' \"$F\" | cut -c1-60"
        )
        self.assertEqual(self._got(cmd).get("tier"), "manager")


class RemainingUnverifiableCauses(unittest.TestCase):
    """One control per cause that is NOT the brace expansion fixed in v0.349.1.

    The brace cause was loosened narrowly: only quoted or escaped braces stopped rating
    `unverifiable`. These eight causes share the same branch but not the same reason, so a
    future "fix" that widens the tier instead of the syntax would satisfy the brace fixtures
    while opening a real gate here. Each stays fail-closed on purpose.
    """

    def _got(self, cmd):
        return tier.tier_for("Bash", {"command": cmd}, ENTRIES, {"runnerConfigClean": True})

    def test_here_string_stays_unverifiable(self):
        # A here-string feeds stdin to a program whose input this check never sees.
        self.assertEqual(self._got('grep foo <<< "$bar"').get("form"), "unverifiable")

    def test_command_word_expansion_stays_unverifiable(self):
        # `$CMD` can be any program at run time.
        self.assertEqual(self._got("$CMD --version").get("form"), "unverifiable")

    def test_gh_subcommand_expansion_stays_unverifiable(self):
        # The expansion decides the subcommand, so `gh api …` is not proven to be a read.
        self.assertEqual(self._got('gh api "repos/$x/pulls" --jq .').get("form"), "unverifiable")

    def test_truncated_payload_stays_unverifiable(self):
        # What the classifier actually sees when the attention store cut the card at its cap.
        payload = "Bash: echo " + "x" * (tier.PAYLOAD_CAP - 11)
        self.assertEqual(len(payload), tier.PAYLOAD_CAP)
        got = tier.tier_for_payload(payload, ENTRIES)
        self.assertEqual(got["form"], "unverifiable")
        self.assertEqual(got["reason"], "payload truncated at the store cap")

    def test_curl_method_expansion_stays_unverifiable(self):
        # The expansion may carry the method or body, which decides publish vs read.
        self.assertEqual(self._got('curl -X "$METHOD" https://example.com').get("form"), "unverifiable")

    def test_git_tag_expansion_stays_unverifiable(self):
        # The expansion decides what `git tag` runs (a create, a delete, a read).
        self.assertEqual(self._got('git tag "$NAME"').get("form"), "unverifiable")

    def test_ansi_c_quoting_stays_unverifiable(self):
        # `$'…'` is `echo A` to bash but `$\\x41` to shlex, so the subcommand check cannot see it.
        self.assertEqual(self._got("echo $'\\x41'").get("form"), "unverifiable")

    def test_unterminated_double_quote_stays_unverifiable(self):
        # A quote the lexer cannot close hides everything after it (and a truncated payload ends in one).
        self.assertEqual(self._got('echo "abc').get("form"), "unverifiable")


class TheStoreCapBelongsToTheStore(unittest.TestCase):
    """The ≥`PAYLOAD_CAP` refusal applies only to a copy the store actually cut.

    The cap is `attention-controller`'s `eventIngestPayloadLimit` (2000 runes) applied on
    ingest, so a payload READ BACK from the store at that length may be missing its tail.
    `attention-ask.py post` classifies the producer's OWN payload, which no store touched:
    measured 2026-12-06, a 2500-character ask was refused as `payload truncated at the store
    cap` when nothing had truncated it, and five cards that day (2087–4000 runes) were refused
    on length alone. The default stays fail-closed, so the store-backed caller is unchanged.
    """

    def _payload(self):
        return "Bash: echo " + "x" * (tier.PAYLOAD_CAP + 400)

    def test_a_full_payload_is_classified_not_refused_on_length(self):
        got = tier.tier_for_payload(self._payload(), ENTRIES, capped=False)
        self.assertEqual(got["tier"], "manager")
        self.assertNotEqual(got.get("reason"), "payload truncated at the store cap")

    def test_the_default_stays_fail_closed_for_a_store_copy(self):
        # An unmodified caller keeps the safe reading — the store's copy may be cut.
        got = tier.tier_for_payload(self._payload(), ENTRIES)
        self.assertEqual(got["form"], "unverifiable")
        self.assertEqual(got["reason"], "payload truncated at the store cap")

    def test_a_full_payload_naming_an_operator_form_still_reads_operator(self):
        # Dropping the cap must not drop the classification: the content still decides.
        payload = "Bash: git push --force origin x " + "x" * tier.PAYLOAD_CAP
        got = tier.tier_for_payload(payload, ENTRIES, capped=False)
        self.assertEqual(got["tier"], "operator")
        self.assertEqual(got["form"], "force-push/ref-delete")


class GhPrCommentIsTheDocumentedExemption(unittest.TestCase):
    """`gh pr comment` is `manager`; the other publish subcommands are untouched.

    `~/.claude/CLAUDE.md` § Never Reply As Operator exempts a comment on a PR you are working
    on by name, and the classifier parked it `operator-tier (operator-only form: publish)`
    until 2026-12-06 (measured on `bborbe/claude-supervisor#1192` and `#1193`). A comment is
    reversible and reaches no secret, merge or deploy; a review submits a verdict and an issue
    comment replies outside the PR's diff, so both stay `publish`.
    """

    def _got(self, cmd):
        return tier.tier_for("Bash", {"command": cmd}, ENTRIES, {"runnerConfigClean": True})

    def test_pr_comment_is_not_operator_tier(self):
        got = self._got('gh -R bborbe/claude-supervisor pr comment 1193 --body "review round 1"')
        self.assertEqual(got["tier"], "manager")

    def test_pr_review_stays_publish(self):
        got = self._got('gh -R bborbe/claude-supervisor pr review 1193 --approve')
        self.assertEqual(got["form"], "publish")

    def test_issue_comment_stays_publish(self):
        self.assertEqual(self._got('gh issue comment 12 --body "hi"').get("form"), "publish")

    def test_issue_create_stays_publish(self):
        self.assertEqual(self._got('gh issue create --title t --body b').get("form"), "publish")


class ReadOnlyCommandsAreNotSecret(unittest.TestCase):
    """A read-only command must not be parked `operator-tier (operator-only form: secret)`.

    Measured 2026-12-04: the goal manager's `answer_permission` refused four parks of its own
    workers as `operator-tier (operator-only form: secret)` on commands that print no credential —
    a line count, and three `git -C ~/.claude` reads. Two rules fired: a grep PATTERN probed as a
    path glob, and `git -C <dir>`'s working directory read as a whole-directory read of `<dir>`.
    The controls are the other half of the contract: neither rule may be removed.
    """

    def _got(self, cmd):
        return tier.tier_for("Bash", {"command": cmd}, ENTRIES, {"runnerConfigClean": True})

    def test_grep_pattern_with_a_regex_anchor_is_not_a_path(self):
        # `'^- \[ \]'` carries no alphanumeric character, so `_is_regex_pattern` called it a shell
        # glob, `_grep_path_operands` kept it as a path, and `_globs_broad` read its `[` as a glob
        # into a broad directory — turning a line count into a whole-tree read.
        self.assertIsNone(self._got("grep -cE '^- \\[ \\]' /tmp/x.txt").get("form"))

    def test_git_dash_c_working_directory_is_not_a_read_of_it(self):
        # `-C <dir>` sets a working directory; it reads nothing under it.
        for cmd in (
            "git -C /Users/bborbe/.claude branch -r --contains 388e869",
            "git -C /Users/bborbe/.claude hash-object hooks/attention-log.py",
            "git -C /Users/bborbe/.claude grep -cE 'x' origin/master -- hooks/attention-log.py",
        ):
            self.assertIsNone(self._got(cmd).get("form"), cmd)

    def test_reading_the_claude_directory_stays_secret(self):
        # The rule these two fixes narrow exists to catch exactly these three.
        for cmd in (
            "ls /Users/bborbe/.claude",
            "cat /Users/bborbe/.claude/.credentials.json",
            "grep -rh token /Users/bborbe/.claude",
        ):
            self.assertEqual(self._got(cmd).get("form"), "secret", cmd)

    def test_shell_expansion_is_not_a_regex_anchor(self):
        # `$` is an anchor only at the END of a pattern; mid-token it starts a shell expansion.
        # `$*` expands to the caller's positional parameters, i.e. filenames, so it stays a probed
        # path — reading it as a pattern left `grep $* f` unprobed (a fail-open, found in review).
        self.assertFalse(tier._is_regex_pattern("$*"))
        self.assertIsNotNone(self._got("grep $* /tmp/x.txt").get("form"))

    def test_git_dash_c_after_the_subcommand_is_not_a_location(self):
        # `-C` is git's working-directory option only BEFORE the subcommand. After it, `git diff -C`
        # takes no value and `git commit -C <ref>` names a commit, so stripping it there swallowed
        # a real operand: this path under `~/.claude` was read as `-C`'s value and read `manager`.
        self.assertEqual(self._got("git diff -C /Users/bborbe/.claude").get("form"), "secret")

    def test_a_value_option_as_the_final_token_does_not_raise(self):
        # `_git_subcommand_index` advances by TWO for a value-taking option, so one as the FINAL
        # token returns an index one past the list. `_non_location_operands` scanned to that index
        # and raised IndexError on a perfectly valid command (found in review, 2026-12-04).
        for cmd in ("git -c", "git --exec-path", "git --namespace", "git --config-env"):
            with self.subTest(cmd=cmd):
                self._got(cmd)  # must not raise


if __name__ == "__main__":
    unittest.main()
