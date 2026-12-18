// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const b10Clause = "**The cache — re-audit only what changed.** Persist each row's verdict and score **keyed to the row file's content**, and re-audit only when that key changes. ⚠️ **The key is COMPUTED, never derived by you: call `claude-wrapper manager-predispatch --content-keys` with the row paths on stdin and take the `<key>\\t<path>` it prints.** ⚠️ **The formula, restated here for that check and not for re-use** — `sha256` over the row file's bytes with the four tick-written fields the audit does not judge removed, truncated to the first 16 hex. The excluded fields are `mode:`, `last_auto_resume`, `claude_session_id` and `metrics_sessions`. ⚠️ **`status:` and `phase:` are NOT excluded, and the cut is *the fields whose value the audit does not read*, never *everything a tick writes*.** Drop each key line together with that key's continuation block — no YAML parse, no re-serialisation, no newline normalisation."

const b10MeasuredNote = " ⚠️ Measured 2026-10-06: the key is `f66c7a1136d52022` with its `mode: interactive` line present and `2763ce6e2710efe6` with it removed."

const b10ClauseFixture = b10Clause + b10MeasuredNote + "\n\n**(2) The next clause.**\n"

const b10ContentKeyOK = "  content-key-formula ok: agents/goal-drive.md clause (1) states the derivation (sha256[:16]), names all 4 excluded fields, states the cut as a rule, keeps `status:` / `phase:` in the key, and pins the removal to a raw-byte line deletion that takes each key's continuation block with it and parses no YAML\n"

const b10DefaultConstants = `{"excluded": ["mode", "last_auto_resume", "claude_session_id", "metrics_sessions"], "hex": 16}`

var _ = ginkgo.Describe("checkbox-regex-drift", func() {
	const localLine = "\tcheckboxRegex = `^x$`\n"
	const remoteLine = "\tCheckboxRegex = regexp.MustCompile(`^x$`)\n"

	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		writeFixture(root, "pkg/goalclosureread/goalclosureread.go", localLine)
	})
	ginkgo.AfterEach(func() {
		checkboxRegexDriftFetch = checkboxRegexDriftCurlFetch
	})
	b10InjectFetch := func(response string, err error) {
		checkboxRegexDriftFetch = func(url string) (string, error) {
			return response, err
		}
	}

	ginkgo.It("passes a matching pair", func() {
		b10InjectFetch(remoteLine, nil)
		stdout, stderr, code := runCheck(runCheckboxRegexDrift, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal("  checkbox-regex-drift ok: checkboxRegex matches vault-cli's storage.CheckboxRegex\n"))
	})

	ginkgo.It("fails drift and prints both literals", func() {
		b10InjectFetch("\tCheckboxRegex = regexp.MustCompile(`^y$`)\n", nil)
		stdout, stderr, code := runCheck(runCheckboxRegexDrift, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.Equal(
			"checkbox-regex-drift FAILED: the copy has drifted from its source\n" +
				"  checkboxRegex (pkg/goalclosureread/goalclosureread.go): ^x$\n" +
				"  storage.CheckboxRegex (vault-cli):        ^y$\n" +
				"  Update checkboxRegex to match, or update vault-cli if the change is intended.\n"))
	})

	ginkgo.It("fails closed when the upstream cannot be read", func() {
		b10InjectFetch("", errors.New("curl: (7) Failed to connect"))
		_, stderr, code := runCheck(runCheckboxRegexDrift, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.Equal(
			"checkbox-regex-drift FAILED: cannot read the upstream regex, so drift cannot be ruled out — curl: (7) Failed to connect\n" +
				"  upstream: https://raw.githubusercontent.com/bborbe/vault-cli/master/pkg/storage/base.go\n"))
	})

	ginkgo.It("fails when upstream carries no literal", func() {
		b10InjectFetch("package storage\n", nil)
		_, stderr, code := runCheck(runCheckboxRegexDrift, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.Equal(
			"checkbox-regex-drift FAILED: upstream carries no `CheckboxRegex = regexp.MustCompile(`...`)` — the literal moved or was renamed\n" +
				"  upstream: https://raw.githubusercontent.com/bborbe/vault-cli/master/pkg/storage/base.go\n"))
	})

	ginkgo.It("fails when the reader carries no mirror", func() {
		writeFixture(root, "pkg/goalclosureread/goalclosureread.go", "# no mirror here\n")
		b10InjectFetch(remoteLine, nil)
		_, stderr, code := runCheck(runCheckboxRegexDrift, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.Equal(
			"checkbox-regex-drift FAILED: no `checkboxRegex = `...`` in goalclosureread.go — the mirror moved or was renamed\n"))
	})

	ginkgo.It("ignores a differently named assignment", func() {
		writeFixture(root, "pkg/goalclosureread/goalclosureread.go", "\tmyCheckboxRegex = `^x$`\n")
		b10InjectFetch(remoteLine, nil)
		_, stderr, code := runCheck(runCheckboxRegexDrift, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.Equal(
			"checkbox-regex-drift FAILED: no `checkboxRegex = `...`` in goalclosureread.go — the mirror moved or was renamed\n"))
	})

	ginkgo.It("passes a CRLF reader and upstream", func() {
		writeFixture(root, "pkg/goalclosureread/goalclosureread.go", strings.ReplaceAll(localLine, "\n", "\r\n"))
		b10InjectFetch(strings.ReplaceAll(remoteLine, "\n", "\r\n"), nil)
		stdout, stderr, code := runCheck(runCheckboxRegexDrift, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal("  checkbox-regex-drift ok: checkboxRegex matches vault-cli's storage.CheckboxRegex\n"))
	})

	ginkgo.It("passes the shipped reader against its own literal", func() {
		repoRoot, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		reader, err := os.ReadFile(filepath.Join(repoRoot, "pkg", "goalclosureread", "goalclosureread.go"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		match := checkboxRegexDriftLocal.FindStringSubmatch(string(reader))
		gomega.Expect(match).NotTo(gomega.BeNil())
		b10InjectFetch("\tCheckboxRegex = regexp.MustCompile(`"+match[1]+"`)\n", nil)
		_, stderr, code := runCheck(runCheckboxRegexDrift, repoRoot)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
	})
})

func b10ContentKeyTree(clause string) (root, constants, wrapper string) {
	root = ginkgo.GinkgoT().TempDir()
	writeFixture(root, "agents/goal-drive.md", clause)
	writeFixture(root, "pkg/managerpredispatch/contentkey.go", "package managerpredispatch\n")
	constants = filepath.Join(root, "constants.json")
	gomega.Expect(os.WriteFile(constants, []byte(b10DefaultConstants), 0o644)).To(gomega.Succeed())
	wrapper = filepath.Join(root, "bin", "claude-wrapper")
	gomega.Expect(os.MkdirAll(filepath.Dir(wrapper), 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(wrapper, []byte("#!/bin/sh\ncat '"+constants+"'\n"), 0o755)).To(gomega.Succeed())
	ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_BIN", wrapper)
	return root, constants, wrapper
}

func b10WriteFile(path, content string) {
	gomega.Expect(os.WriteFile(path, []byte(content), 0o644)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("content-key-formula", func() {
	ginkgo.It("passes a valid clause", func() {
		root, _, _ := b10ContentKeyTree(b10ClauseFixture)
		stdout, stderr, code := runCheck(runContentKeyFormula, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stderr).To(gomega.BeEmpty())
		gomega.Expect(stdout).To(gomega.Equal(b10ContentKeyOK))
	})

	ginkgo.It("passes a CRLF clause file", func() {
		root, _, _ := b10ContentKeyTree(strings.ReplaceAll(b10ClauseFixture, "\n", "\r\n"))
		stdout, stderr, code := runCheck(runContentKeyFormula, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(b10ContentKeyOK))
	})

	ginkgo.It("passes an earlier sha256 mention without its truncation", func() {
		root, _, _ := b10ContentKeyTree(
			"**The cache — re-audit only what changed.** A note: `sha256[:16]` of the file is shown below. " +
				b10Clause + b10MeasuredNote + "\n\n**(2) The next clause.**\n")
		stdout, stderr, code := runCheck(runContentKeyFormula, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal(b10ContentKeyOK))
	})

	b10Failure := func(clause, wantStderr string) {
		root, _, _ := b10ContentKeyTree(clause)
		stdout, stderr, code := runCheck(runContentKeyFormula, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.BeEmpty())
		gomega.Expect(stderr).To(gomega.Equal(wantStderr))
	}

	ginkgo.It("fails when the single-home call is missing", func() {
		b10Failure(
			strings.Replace(b10Clause, "call `claude-wrapper manager-predispatch --content-keys`", "compute it", 1)+
				b10MeasuredNote+"\n\n**(2) The next clause.**\n",
			"  content-key-formula FAIL: agents/goal-drive.md clause (1): the clause does not name `--content-keys` — without the call a leg has no implementation to reach for and writes its own, which is the per-leg drift measured on 2026-10-12 (a `mode:`-only exclusion against this clause's four fields) while every other assertion here stayed green\n")
	})

	ginkgo.It("fails when mode: is removed from the exclusion sentence", func() {
		b10Failure(
			strings.Replace(b10Clause, "`mode:`, `last_auto_resume`", "`last_auto_resume`", 1)+
				b10MeasuredNote+"\n\n**(2) The next clause.**\n",
			"  content-key-formula FAIL: agents/goal-drive.md clause (1): the exclusion sentence omits `mode:` — an excluded field the clause does not name is a field the next leg hashes anyway\n")
	})

	ginkgo.It("fails when algorithm tokens sit in separate sentences", func() {
		b10Failure(
			strings.Replace(b10Clause, "removed, truncated to the first 16 hex.", "removed. A leg wrote 16 hex once, another 12.", 1)+
				b10MeasuredNote+"\n\n**(2) The next clause.**\n",
			"  content-key-formula FAIL: agents/goal-drive.md clause (1): no single sentence states both `sha256` and `16 hex` — a home without an algorithm, or an algorithm without its truncation, is one each leg finishes itself, which is the drift this guards (three truncation lengths were measured on disk 2026-10-06)\n")
	})

	ginkgo.It("fails when the truncation is removed", func() {
		b10Failure(
			strings.Replace(b10Clause, ", truncated to the first 16 hex", "", 1)+
				b10MeasuredNote+"\n\n**(2) The next clause.**\n",
			"  content-key-formula FAIL: agents/goal-drive.md clause (1): no single sentence states both `sha256` and `16 hex` — a home without an algorithm, or an algorithm without its truncation, is one each leg finishes itself, which is the drift this guards (three truncation lengths were measured on disk 2026-10-06)\n")
	})

	ginkgo.It("fails when the removal mechanism is removed", func() {
		b10Failure(
			strings.Replace(b10Clause, " — no YAML parse, no re-serialisation, no newline normalisation", "", 1)+
				b10MeasuredNote+"\n\n**(2) The next clause.**\n",
			"  content-key-formula FAIL: agents/goal-drive.md clause (1): the removal no longer pins its *mechanism* — without `no YAML parse, no re-serialisation, no newline normalisation` a later edit can swap raw byte deletion for a YAML parse-and-re-serialise, which disagrees on CRLF, on the blank line a deleted entry leaves behind, on quoted and multi-line values, and on a trailing newline, while every other assertion here stays green\n")
	})

	ginkgo.It("fails when the cut rule is removed", func() {
		b10Failure(
			strings.Replace(b10Clause, "the cut is *the fields whose value the audit does not read*", "the cut is deliberate", 1)+
				b10MeasuredNote+"\n\n**(2) The next clause.**\n",
			"  content-key-formula FAIL: agents/goal-drive.md clause (1): the cut is not stated as *the fields whose value the audit does not read* — without the rule the four names read as a sample, and the next reader extends them to everything a tick writes\n")
	})

	ginkgo.It("fails when the phase carve-out is removed", func() {
		b10Failure(
			strings.Replace(b10Clause, "`status:` and `phase:` are NOT excluded", "`status:` is excluded", 1)+
				b10MeasuredNote+"\n\n**(2) The next clause.**\n",
			"  content-key-formula FAIL: agents/goal-drive.md clause (1): the clause no longer says `status:` / `phase:` are NOT excluded — excluding them freezes a row's verdict label across an approval, since a `phase` move from `todo` to `planning` is what turns `✅ Ready for approval` into `🚀 Ready`\n")
	})

	ginkgo.It("fails when the block extent is removed", func() {
		b10Failure(
			strings.Replace(b10Clause, "together with that key's continuation block", "", 1)+
				b10MeasuredNote+"\n\n**(2) The next clause.**\n",
			"  content-key-formula FAIL: agents/goal-drive.md clause (1): the removal no longer states a *continuation block* — `metrics_sessions` is a multi-line YAML block, so dropping only its key line leaves the indented `- session_id:` entries in the key, and those uuids change on every worker run: the key churns per tick and the exclusion buys nothing\n")
	})

	ginkgo.It("reports itself stale when the clause is renamed", func() {
		b10Failure(
			strings.Replace(b10Clause, "**The cache — re-audit only what changed.**", "**The cache.**", 1)+
				b10MeasuredNote+"\n\n**(2) The next clause.**\n",
			"  content-key-formula FAIL: agents/goal-drive.md: clause (1) no longer opens with '**The cache — re-audit only what changed.**' — this check is stale, fix it before trusting a pass\n")
	})

	ginkgo.It("fails closed when clause (1) has no following heading", func() {
		b10Failure(
			b10Clause+b10MeasuredNote+"\n",
			"  content-key-formula FAIL: agents/goal-drive.md: clause (1) has no following `**(2)` heading to bound it — this check is stale. Without the bound the window widens to the rest of the file, so every assertion below could be satisfied by a later clause and the check would report green against text that is not the clause it guards. Fix the bound before trusting a pass\n")
	})

	ginkgo.It("fails closed when the home file is missing", func() {
		root, _, _ := b10ContentKeyTree(b10ClauseFixture)
		gomega.Expect(os.Remove(filepath.Join(root, "agents", "goal-drive.md"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runContentKeyFormula, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.Equal(
			"  content-key-formula FAIL: agents/goal-drive.md: the key derivation's home is missing\n"))
	})

	ginkgo.It("fails when the constants reader drifts on excluded fields", func() {
		root, constants, _ := b10ContentKeyTree(b10ClauseFixture)
		b10WriteFile(constants, `{"excluded": ["mode", "last_auto_resume", "claude_session_id"], "hex": 16}`)
		_, stderr, code := runCheck(runContentKeyFormula, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.Equal(
			"  content-key-formula FAIL: pkg/managerpredispatch/contentkey.go: CONTENT_KEY_EXCLUDED is ('mode', 'last_auto_resume', 'claude_session_id'), not ('mode', 'last_auto_resume', 'claude_session_id', 'metrics_sessions') — the implementation's exclusion set and the clause's list are the two halves of one contract, and a drift between them is the 2026-10-12 defect\n"))
	})

	ginkgo.It("fails when the constants reader drifts on the truncation", func() {
		root, constants, _ := b10ContentKeyTree(b10ClauseFixture)
		b10WriteFile(constants, `{"excluded": ["mode", "last_auto_resume", "claude_session_id", "metrics_sessions"], "hex": 12}`)
		_, stderr, code := runCheck(runContentKeyFormula, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.Equal(
			"  content-key-formula FAIL: pkg/managerpredispatch/contentkey.go: CONTENT_KEY_HEX is 12, not 16 — a key written at one length can never match another, so a drifted subject re-audits every one of its rows\n"))
	})

	ginkgo.It("fails when the constants reader omits hex", func() {
		root, constants, _ := b10ContentKeyTree(b10ClauseFixture)
		b10WriteFile(constants, `{"excluded": ["mode", "last_auto_resume", "claude_session_id", "metrics_sessions"]}`)
		_, stderr, code := runCheck(runContentKeyFormula, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.Equal(
			"  content-key-formula FAIL: pkg/managerpredispatch/contentkey.go: CONTENT_KEY_HEX is None, not 16 — a key written at one length can never match another, so a drifted subject re-audits every one of its rows\n"))
	})

	ginkgo.It("fails when the constants reader omits excluded", func() {
		root, constants, _ := b10ContentKeyTree(b10ClauseFixture)
		b10WriteFile(constants, `{"hex": 16}`)
		_, stderr, code := runCheck(runContentKeyFormula, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.Equal(
			"  content-key-formula FAIL: pkg/managerpredispatch/contentkey.go: CONTENT_KEY_EXCLUDED is (), not ('mode', 'last_auto_resume', 'claude_session_id', 'metrics_sessions') — the implementation's exclusion set and the clause's list are the two halves of one contract, and a drift between them is the 2026-10-12 defect\n"))
	})

	ginkgo.It("fails when the constants reader exits non-zero", func() {
		root, _, wrapper := b10ContentKeyTree(b10ClauseFixture)
		b10WriteFile(wrapper, "#!/bin/sh\necho boom >&2\nexit 3\n")
		_, stderr, code := runCheck(runContentKeyFormula, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.Equal(
			"  content-key-formula FAIL: pkg/managerpredispatch/contentkey.go: the constants reader exited 3: boom\n"))
	})

	ginkgo.It("fails when the Go derivation home is missing", func() {
		root, _, _ := b10ContentKeyTree(b10ClauseFixture)
		gomega.Expect(os.Remove(filepath.Join(root, "pkg", "managerpredispatch", "contentkey.go"))).To(gomega.Succeed())
		_, stderr, code := runCheck(runContentKeyFormula, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.Equal(
			"  content-key-formula FAIL: pkg/managerpredispatch/contentkey.go: the derivation's single home is missing\n"))
	})

	ginkgo.It("passes the shipped clause", func() {
		repoRoot, err := RepoRoot()
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		constants := filepath.Join(ginkgo.GinkgoT().TempDir(), "constants.json")
		b10WriteFile(constants, b10DefaultConstants)
		wrapper := filepath.Join(ginkgo.GinkgoT().TempDir(), "claude-wrapper")
		b10WriteFile(wrapper, "#!/bin/sh\ncat '"+constants+"'\n")
		gomega.Expect(os.Chmod(wrapper, 0o755)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_BIN", wrapper)
		_, stderr, code := runCheck(runContentKeyFormula, repoRoot)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
	})
})
