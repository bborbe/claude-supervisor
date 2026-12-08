// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// runCheck executes a check Func against root and returns its stdout, stderr and
// exit code.
func runCheck(fn Func, root string) (string, string, int) {
	var stdout, stderr bytes.Buffer
	code := fn(root, nil, &stdout, &stderr)
	return stdout.String(), stderr.String(), code
}

// writeFixture writes content to root/rel, creating parent directories.
func writeFixture(root, rel, content string) {
	path := filepath.Join(root, rel)
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("bucket-clause", func() {
	const clause = "Both doors into the record share one shape check — `--write-buckets` and " +
		"`--save`'s read path alike — so **every declared bucket must appear**, each mapping to a list of names."

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		// Each file nests the paragraph to its own depth, exactly as the real two do.
		writeFixture(root, "commands/steps/goal-sweep.md", "---\ntitle: x\n---\n\n   "+clause+"\n")
		writeFixture(root, "commands/goal-status.md", "---\ntitle: x\n---\n\n    "+clause+"\n")
	})

	ginkgo.It("passes on identical copies indented differently", func() {
		stdout, stderr, code := runCheck(runBucketClause, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("byte-identical"))
	})

	ginkgo.It("fails when a copy is perturbed", func() {
		writeFixture(root, "commands/goal-status.md",
			"\n"+strings.Replace(clause, "a list of names", "a non-empty list of names", 1)+"\n")
		_, stderr, code := runCheck(runBucketClause, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("disagree"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("commands/goal-status.md"))
	})

	ginkgo.It("fails when the clause is absent", func() {
		writeFixture(root, "commands/goal-status.md", "\n---\ntitle: x\n---\n\nNo clause here.\n")
		_, stderr, code := runCheck(runBucketClause, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("carries the clause 0 times"))
	})

	ginkgo.It("fails when the clause is duplicated", func() {
		writeFixture(root, "commands/steps/goal-sweep.md", "\n"+clause+"\n"+clause+"\n")
		_, stderr, code := runCheck(runBucketClause, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("carries the clause 2 times"))
	})

	ginkgo.It("fails when a command file is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "commands/steps/goal-sweep.md"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runBucketClause, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not exist"))
	})
})

var _ = ginkgo.Describe("inflight-limb", func() {
	const (
		rule = "⚠️ **An `in flight:` drop names the LIMB that answered, not only the value it read** — " +
			"`limb 1 (registry: shell)`, `limb 2 (tool.json state=open 4 min, Bash)`, or `limb 3 (transcript 2 min)`."
		exemplar = "  <task> — in flight: limb 2 (tool.json state=open 4 min, Bash) — working, not stuck"
	)

	body := func(ruleText, exemplarText string) string {
		lines := []string{"# head", "", ruleText, "", "Freshness / in-flight drops (2):"}
		if exemplarText != "" {
			lines = append(lines, exemplarText)
		}
		return strings.Join(lines, "\n") + "\n"
	}

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, inFlightLimbDrive, body(rule, exemplar))
	})

	ginkgo.It("passes on an intact tree", func() {
		stdout, stderr, code := runCheck(runInflightLimb, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal("  in-flight drop line names its limb (rule + worked exemplar)\n"))
	})

	ginkgo.It("fails when the exemplar names no limb", func() {
		writeFixture(root, inFlightLimbDrive,
			body(rule, "  <task> — in flight: tool.json state=open — working, not stuck"))
		_, stderr, code := runCheck(runInflightLimb, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("no longer names a limb"))
	})

	ginkgo.It("fails when the rule names no limb", func() {
		writeFixture(root, inFlightLimbDrive,
			body("⚠️ **An `in flight:` drop names the LIMB that answered.**", exemplar))
		_, stderr, code := runCheck(runInflightLimb, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("only detector"))
	})

	ginkgo.It("fails when the rule is duplicated", func() {
		writeFixture(root, inFlightLimbDrive, body(rule+"\n\n"+rule, exemplar))
		_, stderr, code := runCheck(runInflightLimb, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("found 2"))
	})

	ginkgo.It("fails when the exemplar is missing", func() {
		writeFixture(root, inFlightLimbDrive, body(rule, ""))
		_, _, code := runCheck(runInflightLimb, root)
		gomega.Expect(code).To(gomega.Equal(1))
	})
})

var _ = ginkgo.Describe("round-gate-exit-code problems", func() {
	const good = "Some prose.\n\n```bash\n" +
		"python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/check-handback-size.py \\\n" +
		"  --transcript ~/.claude/projects/*/<this session id>/subagents/agent-<agentId>.jsonl\n" +
		"gate_rc=$?\n```\n"
	const piped = "```bash\n" +
		"python3 \"$P/check-handback-size.py\" --transcript \"$T\" 2>&1 | tail -5; echo \"size_exit=$?\"\n```\n"
	const noCapture = "```bash\npython3 \"$P/check-handback-size.py\" --transcript \"$T\"\n```\n"
	const absent = "```bash\npython3 \"$P/some-other-check.py\"\n```\n"

	ginkgo.It("passes a clean block", func() {
		gomega.Expect(roundGateProblems(good)).To(gomega.BeEmpty())
	})

	ginkgo.It("fails a piped invocation", func() {
		problems := roundGateProblems(piped)
		gomega.Expect(problems).To(gomega.HaveLen(1))
		gomega.Expect(problems[0]).To(gomega.ContainSubstring("piped"))
	})

	ginkgo.It("fails a missing capture", func() {
		problems := roundGateProblems(noCapture)
		gomega.Expect(problems).To(gomega.HaveLen(1))
		gomega.Expect(problems[0]).To(gomega.ContainSubstring("gate_rc=$?"))
	})

	ginkgo.It("fails an absent gate", func() {
		problems := roundGateProblems(absent)
		gomega.Expect(problems).To(gomega.HaveLen(1))
		gomega.Expect(problems[0]).To(gomega.ContainSubstring("no `check-handback-size.py` invocation"))
	})

	ginkgo.It("reads a backslash continuation as one logical line", func() {
		gate := make([]string, 0, 1)
		for _, line := range logicalLines(good) {
			if strings.Contains(line, "check-handback-size.py") {
				gate = append(gate, line)
			}
		}
		gomega.Expect(gate).To(gomega.HaveLen(1))
		gomega.Expect(gate[0]).To(gomega.ContainSubstring("--transcript"))
	})
})

var _ = ginkgo.Describe("step-when", func() {
	const router = "# Router\n\n| # | Step | When | File |\n|---|---|---|---|\n" +
		"| 1 | Do it | Always | `${CLAUDE_PLUGIN_ROOT}/commands/steps/do-it.md` |\n"

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "commands/router.md", router)
		writeFixture(root, "commands/steps/do-it.md", "When: Always\n\nBody.\n")
	})

	ginkgo.It("passes when the step restates its router row", func() {
		stdout, stderr, code := runCheck(runStepWhen, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal("step-when ok: 1 step file(s) restate their router row's When exactly\n"))
	})

	ginkgo.It("fails when the When disagrees", func() {
		writeFixture(root, "commands/steps/do-it.md", "When: Sometimes\n\nBody.\n")
		_, stderr, code := runCheck(runStepWhen, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("disagrees"))
	})

	ginkgo.It("fails when the step file is missing", func() {
		gomega.Expect(os.Remove(filepath.Join(root, "commands/steps/do-it.md"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runStepWhen, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("does not exist"))
	})

	ginkgo.It("fails when the step carries no When line", func() {
		writeFixture(root, "commands/steps/do-it.md", "Body only.\n")
		_, stderr, code := runCheck(runStepWhen, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("carries no `When:` line"))
	})
})

var _ = ginkgo.Describe("versions", func() {
	aligned := func(plugin, metadata, pluginEntry, changelogTop string) string {
		root := ginkgo.GinkgoT().TempDir()
		writeFixture(root, ".claude-plugin/plugin.json", `{"version":"`+plugin+`"}`)
		writeFixture(root, ".claude-plugin/marketplace.json",
			`{"metadata":{"version":"`+metadata+`"},"plugins":[{"version":"`+pluginEntry+`"}]}`)
		writeFixture(root, "CHANGELOG.md", "# Changelog\n\n"+changelogTop+"\n\n- feat: x\n")
		return root
	}

	ginkgo.It("passes when all four agree", func() {
		root := aligned("9.9.9", "9.9.9", "9.9.9", "## v9.9.9")
		stdout, stderr, code := runCheck(runVersions, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal("  versions aligned: 9.9.9\n"))
	})

	ginkgo.It("passes with an Unreleased top heading and reports the suffix", func() {
		root := aligned("9.9.9", "9.9.9", "9.9.9", "## Unreleased")
		stdout, stderr, code := runCheck(runVersions, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"  versions aligned: 9.9.9  (top heading is not a released version — no bump yet)\n"))
	})

	ginkgo.It("fails when a version disagrees", func() {
		root := aligned("9.9.9", "9.9.8", "9.9.9", "## v9.9.9")
		_, stderr, code := runCheck(runVersions, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("VERSION MISMATCH:"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("marketplace metadata.version"))
	})
})

// The shipped-tree block proves each check passes on the tree it ships in — a
// temp fixture cannot show that. The exact success lines were captured from the
// Python scripts before deletion; the version and step count are asserted by
// shape because they legitimately change with each release and each new step.
var _ = ginkgo.Describe("the shipped tree", func() {
	var root string
	ginkgo.BeforeEach(func() {
		var err error
		root, err = RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
	})

	ginkgo.It("passes bucket-clause", func() {
		stdout, stderr, code := runCheck(runBucketClause, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"bucket-clause ok: 2 command(s) carry the clause, byte-identical\n"))
	})

	ginkgo.It("passes inflight-limb", func() {
		stdout, stderr, code := runCheck(runInflightLimb, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"  in-flight drop line names its limb (rule + worked exemplar)\n"))
	})

	ginkgo.It("passes round-gate-exit-code", func() {
		stdout, stderr, code := runCheck(runRoundGateExitCode, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(
			"round-gate-exit-code ok: the gate is unpiped and its exit code is captured\n"))
	})

	ginkgo.It("passes step-when", func() {
		stdout, stderr, code := runCheck(runStepWhen, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^step-when ok: \d+ step file\(s\) restate their router row's When exactly\n$`))
	})

	ginkgo.It("passes versions", func() {
		stdout, stderr, code := runCheck(runVersions, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.MatchRegexp(
			`^  versions aligned: \d+\.\d+\.\d+(  \(top heading is not a released version — no bump yet\))?\n$`))
	})
})
