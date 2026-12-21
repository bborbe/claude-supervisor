// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// This file is the CI guard for the goal's PF (frontmatter) ownership-grep
// pattern: it fails when a non-exempt file matches the canonical PF pattern,
// so the zero in [[The Ownership Grep Returns Zero Hits in Every Repo]] cannot
// be reopened by a new non-owner frontmatter parse.
//
// It covers the canonical PF pattern only. The capstone's three Go-only
// frontmatter probes are owned by [[CI Fails When a Non-Exempt Go File
// Matches the Frontmatter Probes]]; this guard adds the canonical-PF tokens
// those probes do not match.
//
// The guard lives in a *_test.go file on purpose: the canonical EX exclusion
// set excludes *_test.go, so the guard's own pattern literals are never hits.
// Keep every pattern literal in this file.

const ogPatternPF = `[Ff]rontmatter[A-Z][A-Za-z]*|SplitFrontmatter|ParseFrontmatter|readFrontmatter|yaml\.Unmarshal|yaml\.NewDecoder|yaml\.safe_load`

// ogPathspecs is the canonical extension set and EX exclusion set.
var ogPathspecs = []string{
	"*.go", "*.py", "*.sh", "*.ts", "*.tsx",
	":(exclude,glob)**/vendor/**",
	":(exclude,glob)**/node_modules/**",
	":(exclude,glob)**/.venv/**",
	":(exclude,glob)**/testdata/**",
	":(exclude,glob)**/e2e/**",
	":(exclude,glob)**/test/**",
	":(exclude,glob)**/tests/**",
	":(exclude,glob)**/*_test.go",
	":(exclude,glob)**/*_test.py",
	":(exclude,glob)**/test_*.py",
	":(exclude,glob)**/*.test.ts",
	":(exclude,glob)**/*.spec.ts",
}

// ogExemption is a permanent exemption named by the goal's SC3.
type ogExemption struct {
	path   string
	reason string
}

// ogBaseline is a dated baseline entry: a non-exempt hit still present when the
// guard lands, naming the task that owns its removal.
type ogBaseline struct {
	path       string
	owner      string
	removeWhen string
}

// ogExemptions is the exact permanent exemption set the goal's SC3 names: the
// dated four-file exemption, the operator-decided out-of-scope
// pkg/managerpredispatch/vault.go, and the 10 .py readers owned by
// [[claude-supervisor Holds the Whole Claude Fleet in Go, With No Python]].
var ogExemptions = []ogExemption{
	{
		path:   "pkg/managerliveness/classify.go",
		reason: "dated four-file exemption (2026-12-15, path-keyed CLIs)",
	},
	{
		path:   "pkg/managerliveness/isotime.go",
		reason: "dated four-file exemption (2026-12-15, path-keyed CLIs)",
	},
	{
		path:   "pkg/managerliveness/page_clear.go",
		reason: "dated four-file exemption (2026-12-15, path-keyed CLIs)",
	},
	{
		path:   "pkg/sessionids/sessionids.go",
		reason: "dated four-file exemption (2026-12-15, path-keyed CLIs)",
	},
	{
		path:   "pkg/managerpredispatch/vault.go",
		reason: "operator-decided out of scope (card 84d36459, 2026-12-19)",
	},
	{
		path:   "scripts/close-worker.py",
		reason: "Python frontmatter reader owned by the Python-port goal",
	},
	{
		path:   "scripts/manager-launcher.py",
		reason: "Python frontmatter reader owned by the Python-port goal",
	},
	{
		path:   "scripts/owner.py",
		reason: "Python frontmatter reader owned by the Python-port goal",
	},
	{
		path:   "scripts/restart-worker.py",
		reason: "Python frontmatter reader owned by the Python-port goal",
	},
	{
		path:   "scripts/session-scope.py",
		reason: "Python frontmatter reader owned by the Python-port goal",
	},
	{
		path:   "scripts/task-decision-resolver.py",
		reason: "Python frontmatter reader owned by the Python-port goal",
	},
	{
		path:   "scripts/who-needs-me.py",
		reason: "Python frontmatter reader owned by the Python-port goal",
	},
	{
		path:   "pkg/keepercensus/testdata/capture_census.py",
		reason: "Python frontmatter reader fixture owned by the Python-port goal",
	},
	{
		path:   "pkg/keepercensus/testdata/capture_cli.py",
		reason: "Python frontmatter reader fixture owned by the Python-port goal",
	},
	{
		path:   "pkg/keepercensus/testdata/capture_keepers.py",
		reason: "Python frontmatter reader fixture owned by the Python-port goal",
	},
}

// ogBaselineEntries is the dated baseline allowlist: non-exempt canonical-PF
// hits still present when the guard lands, each naming its owning task and
// removal trigger.
var ogBaselineEntries = []ogBaseline{
	{
		path:       "pkg/collisioncandidates/collisioncandidates.go",
		owner:      "The Fleet Round's Collision Signal Fires on a Filename Shared Across Repositories",
		removeWhen: "remove when the collision-candidates frontmatter parse is routed through vault-api",
	},
	{
		path:       "pkg/goalclosureread/goalclosureread.go",
		owner:      "Remove the Residual Frontmatter-Probe Hits in claude-supervisor",
		removeWhen: "remove when the residual frontmatter-probe hits PR merges",
	},
	{
		path:       "pkg/keepercensus/pages.go",
		owner:      "Remove the Residual Frontmatter-Probe Hits in claude-supervisor",
		removeWhen: "remove when the residual frontmatter-probe hits PR merges",
	},
	{
		path:       "pkg/managerpredispatch/gate.go",
		owner:      "Remove the Residual Frontmatter-Probe Hits in claude-supervisor",
		removeWhen: "remove when the residual frontmatter-probe hits PR merges",
	},
	{
		path:       "pkg/open_decision.go",
		owner:      "Remove the Residual Frontmatter-Probe Hits in claude-supervisor",
		removeWhen: "remove when the residual frontmatter-probe hits PR merges",
	},
	{
		path:       "pkg/unarmedgoals/unarmedgoals.go",
		owner:      "Remove the Residual Frontmatter-Probe Hits in claude-supervisor",
		removeWhen: "remove when the residual frontmatter-probe hits PR merges",
	},
	{
		path:       "pkg/nextfocus/rank_board.go",
		owner:      "nextfocus Reads Task Frontmatter Through vault-api",
		removeWhen: "remove when the nextfocus conversion merges",
	},
	{
		path:       "pkg/nextfocus/rank_build.go",
		owner:      "nextfocus Reads Task Frontmatter Through vault-api",
		removeWhen: "remove when the nextfocus conversion merges",
	},
	{
		path:       "pkg/nextfocus/rank_pure.go",
		owner:      "nextfocus Reads Task Frontmatter Through vault-api",
		removeWhen: "remove when the nextfocus conversion merges",
	},
}

type ogHit struct {
	path string
	line int
	text string
}

type ogViolation struct {
	path string
	line int
	text string
}

func ogAllowed(path string) bool {
	for _, exemption := range ogExemptions {
		if exemption.path == path {
			return true
		}
	}
	for _, entry := range ogBaselineEntries {
		if entry.path == path {
			return true
		}
	}
	return false
}

func ogScanRepo(root string) ([]ogViolation, error) {
	hits, err := ogGrep(root)
	if err != nil {
		return nil, err
	}
	violations := make([]ogViolation, 0)
	for _, hit := range hits {
		if ogAllowed(hit.path) {
			continue
		}
		violations = append(violations, ogViolation{
			path: hit.path, line: hit.line, text: hit.text,
		})
	}
	return violations, nil
}

func ogGrep(root string) ([]ogHit, error) {
	args := []string{"-C", root, "grep", "-nE", ogPatternPF, "--"}
	args = append(args, ogPathspecs...)
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		var exitError *exec.ExitError
		if errors.As(err, &exitError) && exitError.ExitCode() == 1 {
			return nil, nil
		}
		return nil, fmt.Errorf("git grep %q: %w", ogPatternPF, err)
	}
	return ogParseHits(string(out)), nil
}

func ogParseHits(output string) []ogHit {
	var hits []ogHit
	for _, line := range strings.Split(strings.TrimRight(output, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		number, err := strconv.Atoi(parts[1])
		if err != nil {
			continue
		}
		hits = append(hits, ogHit{path: parts[0], line: number, text: parts[2]})
	}
	return hits
}

func ogFormatViolations(violations []ogViolation) string {
	lines := make([]string, 0, len(violations))
	for _, violation := range violations {
		lines = append(lines, fmt.Sprintf("PF %s:%d: %s",
			violation.path, violation.line, strings.TrimSpace(violation.text)))
	}
	return strings.Join(lines, "\n")
}

func ogRepoRoot() string {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return strings.TrimSpace(string(out))
}

func ogNewGitFixture() string {
	root := ginkgo.GinkgoT().TempDir()
	out, err := exec.Command("git", "init", "-q", root).CombinedOutput()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
	return root
}

func ogWrite(root, rel, content string) {
	path := filepath.Join(root, rel)
	gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
}

func ogTrackAll(root string) {
	out, err := exec.Command("git", "-C", root, "add", "-A").CombinedOutput()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
}

var _ = ginkgo.Describe("ownership grep guard", func() {
	ginkgo.It("passes on the clean tree", func() {
		violations, err := ogScanRepo(ogRepoRoot())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(violations).To(gomega.BeEmpty(), ogFormatViolations(violations))
	})

	ginkgo.It("fails on a planted PF match", func() {
		root := ogNewGitFixture()
		ogWrite(root, "pkg/planted.go", "package pkg\n\nfunc ParseFrontmatter(s string) {}\n")
		ogTrackAll(root)
		violations, err := ogScanRepo(root)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(violations).NotTo(gomega.BeEmpty())
		gomega.Expect(violations[0].path).To(gomega.Equal("pkg/planted.go"))
	})

	ginkgo.It("passes a PF match in an excluded path", func() {
		root := ogNewGitFixture()
		ogWrite(root, "pkg/planted_test.go", "package pkg\n\nvar x = ParseFrontmatter\n")
		ogWrite(root, "vendor/lib/x.go", "package lib\n\nvar x = ParseFrontmatter\n")
		ogTrackAll(root)
		violations, err := ogScanRepo(root)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(violations).To(gomega.BeEmpty(), ogFormatViolations(violations))
	})

	ginkgo.It("passes a PF hit on an exempt path", func() {
		root := ogNewGitFixture()
		ogWrite(root, "pkg/managerliveness/classify.go",
			"package pkg\n\nvar x = frontmatterValue{}\n")
		ogTrackAll(root)
		violations, err := ogScanRepo(root)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(violations).To(gomega.BeEmpty(), ogFormatViolations(violations))
	})

	ginkgo.It("passes a PF hit on a baseline path", func() {
		root := ogNewGitFixture()
		ogWrite(root, "pkg/keepercensus/pages.go", "package pkg\n\nvar frontmatterRE = 1\n")
		ogTrackAll(root)
		violations, err := ogScanRepo(root)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(violations).To(gomega.BeEmpty(), ogFormatViolations(violations))
	})

	ginkgo.It("sees the recorded hits, so the clean pass is not vacuous", func() {
		hits, err := ogGrep(ogRepoRoot())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		baselineHits := 0
		for _, hit := range hits {
			if hit.path == "pkg/goalclosureread/goalclosureread.go" ||
				hit.path == "pkg/keepercensus/pages.go" ||
				hit.path == "pkg/nextfocus/rank_pure.go" {
				baselineHits++
			}
		}
		gomega.Expect(baselineHits).NotTo(gomega.BeZero())
	})

	ginkgo.It("equals the named exemption set", func() {
		want := []string{
			"pkg/managerliveness/classify.go",
			"pkg/managerliveness/isotime.go",
			"pkg/managerliveness/page_clear.go",
			"pkg/sessionids/sessionids.go",
			"pkg/managerpredispatch/vault.go",
			"scripts/close-worker.py",
			"scripts/manager-launcher.py",
			"scripts/owner.py",
			"scripts/restart-worker.py",
			"scripts/session-scope.py",
			"scripts/task-decision-resolver.py",
			"scripts/who-needs-me.py",
			"pkg/keepercensus/testdata/capture_census.py",
			"pkg/keepercensus/testdata/capture_cli.py",
			"pkg/keepercensus/testdata/capture_keepers.py",
		}
		got := make([]string, 0, len(ogExemptions))
		for _, exemption := range ogExemptions {
			got = append(got, exemption.path)
		}
		gomega.Expect(got).To(gomega.ConsistOf(want))
	})

	ginkgo.It("names an owning task and removal trigger on every baseline entry", func() {
		for _, entry := range ogBaselineEntries {
			gomega.Expect(entry.owner).NotTo(gomega.BeEmpty())
			gomega.Expect(entry.removeWhen).NotTo(gomega.BeEmpty())
		}
	})
})
