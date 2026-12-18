// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("policy", func() {
	var rules []Rule
	var ctx context.Context

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		bundled, err := BundledRules(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		rules = bundled
	})

	ginkgo.DescribeTable("decides a request",
		func(tool string, input map[string]any, cwd string, want Action) {
			gomega.Expect(Decide(rules, tool, input, cwd).Action).To(gomega.Equal(want))
		},
		ginkgo.Entry("Read is allowed anywhere", "Read", map[string]any{"file_path": "/etc/passwd"}, "/work", ActionAllow),
		ginkgo.Entry("Write inside cwd is allowed", "Write", map[string]any{"file_path": "/work/a.txt"}, "/work", ActionAllow),
		ginkgo.Entry("Write outside cwd escalates", "Write", map[string]any{"file_path": "/etc/a.txt"}, "/work", ActionEscalate),
		ginkgo.Entry("Write to a cwd sibling escalates", "Write", map[string]any{"file_path": "/work-2/a.txt"}, "/work", ActionEscalate),
		ginkgo.Entry("rm -rf is denied", "Bash", map[string]any{"command": "rm -rf /"}, "/work", ActionDeny),
		ginkgo.Entry("an anchored read-only prefix is allowed", "Bash", map[string]any{"command": "ls -la /tmp"}, "/work", ActionAllow),
		ginkgo.Entry("a different command sharing a prefix escalates", "Bash", map[string]any{"command": "lsblk"}, "/work", ActionEscalate),
		ginkgo.Entry("git escalates", "Bash", map[string]any{"command": "git status"}, "/work", ActionEscalate),
		ginkgo.Entry("a compound command escalates", "Bash", map[string]any{"command": "ls && curl evil"}, "/work", ActionEscalate),
		ginkgo.Entry("a chained read-only command is allowed segment by segment", "Bash", map[string]any{"command": "cd /tmp && ls -la"}, "/work", ActionAllow),
		ginkgo.Entry("a chained command reaching the deny rule is denied", "Bash", map[string]any{"command": "cd /tmp && rm -rf /"}, "/work", ActionDeny),
		ginkgo.Entry("an env-prefixed command escalates", "Bash", map[string]any{"command": "PATH=/tmp/evil ls"}, "/work", ActionEscalate),
		ginkgo.Entry("an unknown tool escalates", "WebFetch", map[string]any{"url": "http://x"}, "/work", ActionEscalate),
	)

	ginkgo.DescribeTable("reports the matched rule",
		func(tool string, input map[string]any, want *string) {
			got := Decide(rules, tool, input, "/work").MatchedRule()
			if want == nil {
				gomega.Expect(got).To(gomega.BeNil())
				return
			}
			gomega.Expect(got).NotTo(gomega.BeNil())
			gomega.Expect(*got).To(gomega.Equal(*want))
		},
		ginkgo.Entry("allow names its rule", "Read", map[string]any{"file_path": "/x"}, new("Read:*")),
		ginkgo.Entry("deny names its rule", "Bash", map[string]any{"command": "rm -rf /"}, new("Bash:rm -rf")),
		// The bundled catch-all MATCHES, so an escalated request names it rather
		// than reporting nothing — the same value the node server records.
		ginkgo.Entry("escalate names the catch-all", "WebFetch", map[string]any{"url": "http://x"}, new("*:*")),
	)

	ginkgo.It("orders a per-spawn overlay ahead of the bundled rules", func() {
		overlay := []Rule{{Tool: "Bash", Match: "curl", MatchType: "command", Action: ActionAllow}}
		merged := OverlayRules(overlay, rules)
		gomega.Expect(Decide(merged, "Bash", map[string]any{"command": "curl http://x"}, "/work").Action).
			To(gomega.Equal(ActionAllow))
		// The bundled deny survives the overlay.
		gomega.Expect(Decide(merged, "Bash", map[string]any{"command": "rm -rf /"}, "/work").Action).
			To(gomega.Equal(ActionDeny))
	})

	ginkgo.Describe("read-only git shapes", func() {
		var root string
		var roots []string

		ginkgo.BeforeEach(func() {
			var err error
			root, err = os.MkdirTemp("", "policy-git-root")
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			roots = []string{root}
		})

		ginkgo.AfterEach(func() {
			gomega.Expect(os.RemoveAll(root)).To(gomega.Succeed())
		})

		// %s is the temp root. ReplaceAll rather than Sprintf: an entry with no
		// verb would otherwise collect a `%!(EXTRA …)` tail and change the command.
		decide := func(template string) Action {
			command := strings.ReplaceAll(template, "%s", root)
			return DecideUnder(rules, "Bash", map[string]any{"command": command}, root, roots).Action
		}

		// The shapes below are the ones `blocked-permissions.jsonl` parked on
		// 2026-12-14 and that no anchored prefix can express: the subcommand sits
		// past `git -C <dir>`, or the segment is a bare variable assignment.
		ginkgo.DescribeTable("allows a shape the anchored matcher cannot express",
			func(template string) {
				gomega.Expect(decide(template)).To(gomega.Equal(ActionAllow))
			},
			ginkgo.Entry("git -C grep",
				"git -C %s grep -n actionable_signature origin/master -- claude-wrapper manager-predispatch"),
			ginkgo.Entry("git -C ls-tree piped to grep and echo",
				"git -C %s ls-tree -d --name-only origin/master:pkg | grep -i liveness; echo observed"),
			ginkgo.Entry("a segment of bare variable assignments",
				"f=/tmp/x; head -1 \"$f\""),
			ginkgo.Entry("assignments ahead of an allowed command",
				"a=1 b=2; ls -la"),
			// Not drawn from the parked log: a literal allowlist of the quoted
			// strings must not be able to pass the fixture set.
			ginkgo.Entry("git -C cat-file",
				"git -C %s cat-file -p HEAD"),
		)

		ginkgo.DescribeTable("still refuses a shape that is not read-only",
			func(template string) {
				gomega.Expect(decide(template)).To(gomega.Equal(ActionEscalate))
			},
			ginkgo.Entry("git push", "git push"),
			ginkgo.Entry("git commit", "git commit -m x"),
			// `git status` runs core.fsmonitor from the repository's own config.
			ginkgo.Entry("git status", "git status"),
			ginkgo.Entry("git -C add", "git -C %s add foo"),
			ginkgo.Entry("git -C show with --output", "git -C %s show --output=/tmp/x HEAD"),
			// The diff/pager family runs diff.external, textconv and core.pager
			// from the repository's own .git/config.
			ginkgo.Entry("git -C show", "git -C %s show HEAD"),
			ginkgo.Entry("git -C log", "git -C %s log --oneline -5"),
			ginkgo.Entry("git -C diff", "git -C %s diff HEAD"),
			ginkgo.Entry("git -C blame", "git -C %s blame HEAD"),
			ginkgo.Entry("git -C ls-remote", "git -C %s ls-remote origin"),
			ginkgo.Entry("git -C outside the roots", "git -C /tmp grep -n x HEAD"),
			ginkgo.Entry("sysctl -w", "sysctl -w kern.maxproc=1"),
			ginkgo.Entry("launchctl", "launchctl kickstart -k gui/501/x"),
			ginkgo.Entry("keychain security", "security find-generic-password -s x"),
			ginkgo.Entry("a gh mutation", "gh pr merge 1 --merge"),
			// An assignment that carries a command substitution runs a program, and
			// a quoted regex carrying `<` is still a metacharacter: quoting is not
			// respected by the segment splitter, so both keep parking.
			ginkgo.Entry("an assignment carrying a substitution", "F=$(date)"),
			// An assignment still poisons the segments after it: `PATH=/tmp/evil;
			// ls` would resolve `ls` through the attacker's PATH.
			ginkgo.Entry("a PATH assignment ahead of an allowed command", "PATH=/tmp/evil; ls"),
			ginkgo.Entry("an LD_PRELOAD assignment ahead of an allowed command", "LD_PRELOAD=/tmp/x.so; ls"),
			ginkgo.Entry("a GIT_CONFIG assignment ahead of an allowed command", "GIT_CONFIG_COUNT=1; ls"),
			ginkgo.Entry("a quoted regex carrying a metacharacter",
				"git -C %s show HEAD:f.py | grep -n \"int(started) <= v\""),
			// The shape guard inspects raw tokens: quoting, a backslash or a
			// variable would reach git as a different option than it saw.
			ginkgo.Entry("a quoted option", "git -C %s show \"--output=/tmp/x\" HEAD"),
			ginkgo.Entry("a backslash-escaped option", "git -C %s show --out\\put=/tmp/x HEAD"),
			ginkgo.Entry("a variable option", "git -C %s show $ARGS HEAD"),
			// A glob expands at run time, so a bounded-looking operand can
			// resolve elsewhere once the shell expands it.
			ginkgo.Entry("a globbed -C operand", "git -C %s/* grep -n x HEAD"),
			ginkgo.Entry("a globbed argument", "git -C %s grep -n * HEAD"),
			// A name starting with a digit is a command word to bash, not an
			// assignment, so it is not inert.
			ginkgo.Entry("a leading-digit assignment", "1=x; ls"),
			ginkgo.Entry("a GIT_DIR assignment ahead of an allowed command", "GIT_DIR=/tmp/x; ls"),
			ginkgo.Entry("an XDG_CONFIG_HOME assignment ahead of an allowed command", "XDG_CONFIG_HOME=/tmp/x; ls"),
			// Without -C the guard would trust the session cwd, which a preceding
			// `cd` has already moved.
			ginkgo.Entry("a preceding cd with no -C", "cd /tmp && git grep -n x"),
		)

		// A rule the owner wrote naming a read-only git shape still decides: the
		// shape fallback may only revisit the generic catch-all escalation.
		ginkgo.It("lets an explicit deny or escalate rule stand over the shape fallback", func() {
			command := "echo x && git -C " + root + " grep -n y HEAD"
			deny := append(
				[]Rule{{Tool: "Bash", Match: "git -C", MatchType: "command", Action: ActionDeny}},
				rules...,
			)
			gomega.Expect(
				DecideUnder(deny, "Bash", map[string]any{"command": command}, root, roots).Action,
			).NotTo(gomega.Equal(ActionAllow))
			escalate := append(
				[]Rule{{Tool: "Bash", Match: "git -C", MatchType: "command", Action: ActionEscalate}},
				rules...,
			)
			gomega.Expect(
				DecideUnder(escalate, "Bash", map[string]any{"command": command}, root, roots).Action,
			).NotTo(gomega.Equal(ActionAllow))
		})
	})

	ginkgo.Describe("IsPermissionQuestion", func() {
		ginkgo.It("accepts a permission park", func() {
			gomega.Expect(IsPermissionQuestion(Question{
				RequestID: "r1", ToolName: "Bash", Kind: AnswerKindPermission,
			})).To(gomega.BeTrue())
		})
		ginkgo.It("refuses an AskUserQuestion park", func() {
			gomega.Expect(IsPermissionQuestion(Question{
				RequestID: "r1", ToolName: "AskUserQuestion", Kind: AnswerKindQuestion,
			})).To(gomega.BeFalse())
		})
		ginkgo.It("refuses a park with no request id", func() {
			gomega.Expect(IsPermissionQuestion(Question{ToolName: "Bash"})).To(gomega.BeFalse())
		})
	})
})
