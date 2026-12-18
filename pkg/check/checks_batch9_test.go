// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const b9Preamble = "# Changelog\n\nAll notable changes.\n\n"
const b9Unreleased = b9Preamble + "## Unreleased\n\n- feat: something new\n"
const b9Released = b9Preamble + "## v1.0.0\n\n- feat: first release\n"

func b9Git(dir string, args ...string) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), string(out))
}

func b9Commit(dir, message string) {
	b9Git(dir, "add", "-A")
	b9Git(dir, "-c", "user.email=test@example.com", "-c", "user.name=test", "commit", "-q", "-m", message)
}

var _ = ginkgo.Describe("changelog", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
		b9Git(root, "init", "-q")
	})

	ginkgo.It("passes an Unreleased section", func() {
		writeFixture(root, "CHANGELOG.md", b9Unreleased)
		b9Commit(root, "init")
		stdout, stderr, code := runCheck(runChangelog, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.Equal("  changelog ok: 1 unreleased entries, all prefixed\n"))
	})

	ginkgo.It("passes a released tree with nothing unreleased", func() {
		writeFixture(root, "CHANGELOG.md", b9Released)
		b9Commit(root, "init")
		b9Git(root, "tag", "v1.0.0")
		_, stderr, code := runCheck(runChangelog, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
	})

	ginkgo.It("fails a released tree with unreleased code and names the file", func() {
		writeFixture(root, "CHANGELOG.md", b9Released)
		b9Commit(root, "init")
		b9Git(root, "tag", "v1.0.0")
		writeFixture(root, "server/thing.mjs", "export const x = 1;\n")
		b9Commit(root, "code landed with no Unreleased section")
		_, stderr, code := runCheck(runChangelog, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("differ from the newest tag"))
		gomega.Expect(stderr).To(gomega.ContainSubstring("server/thing.mjs"))
	})

	ginkgo.It("passes when only CHANGELOG.md was repaired after the cut", func() {
		writeFixture(root, "CHANGELOG.md", b9Released)
		b9Commit(root, "init")
		b9Git(root, "tag", "v1.0.0")
		writeFixture(root, "CHANGELOG.md", b9Released+"\n- fix: reworded inside the released section\n")
		b9Commit(root, "repair released text")
		_, stderr, code := runCheck(runChangelog, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
	})

	ginkgo.It("passes a from-commits repo with unreleased code", func() {
		writeFixture(root, ".maintainer.yaml", "changelog: from-commits\nrelease:\n  autoRelease: true\n")
		writeFixture(root, "CHANGELOG.md", b9Released)
		b9Commit(root, "init")
		b9Git(root, "tag", "v1.0.0")
		writeFixture(root, "server/thing.mjs", "export const x = 1;\n")
		b9Commit(root, "code landed with no Unreleased section")
		stdout, stderr, code := runCheck(runChangelog, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("from-commits repo"))
	})

	ginkgo.It("does not treat a commented from-commits marker as an opt-in", func() {
		writeFixture(root, ".maintainer.yaml", "# changelog: from-commits\nrelease:\n  autoRelease: true\n")
		writeFixture(root, "CHANGELOG.md", b9Released)
		b9Commit(root, "init")
		b9Git(root, "tag", "v1.0.0")
		writeFixture(root, "server/thing.mjs", "export const x = 1;\n")
		b9Commit(root, "code landed with no Unreleased section")
		_, stderr, code := runCheck(runChangelog, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("differ from the newest tag"))
	})

	ginkgo.It("fails an Unreleased section with no entries", func() {
		writeFixture(root, "CHANGELOG.md", b9Preamble+"## Unreleased\n")
		b9Commit(root, "init")
		_, stderr, code := runCheck(runChangelog, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("'## Unreleased' has no entries"))
	})

	ginkgo.It("fails an entry without a conventional prefix", func() {
		writeFixture(root, "CHANGELOG.md", b9Preamble+"## Unreleased\n\n- something happened\n")
		b9Commit(root, "init")
		_, stderr, code := runCheck(runChangelog, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("entries without a conventional prefix"))
	})
})

// b9Sections builds a CHANGELOG with n released sections, each roughly size bytes.
func b9Sections(n, size int) string {
	var b strings.Builder
	b.WriteString(b9Preamble)
	body := strings.Repeat("x", size)
	for i := n; i >= 1; i-- {
		fmt.Fprintf(&b, "## v0.%d.0\n\n- feat: section %d %s\n\n", i, i, body)
	}
	return b.String()
}

var _ = ginkgo.Describe("changelog-archive", func() {
	var root string
	ginkgo.BeforeEach(func() {
		root = ginkgo.GinkgoT().TempDir()
	})

	ginkgo.It("passes --check below the guard", func() {
		writeFixture(root, "CHANGELOG.md", b9Unreleased)
		stdout, stderr, code := runCheck6bArgs(runChangelogArchive, root, []string{"--check"})
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("changelog size ok"))
	})

	ginkgo.It("fails --check above the guard and names the remedy", func() {
		writeFixture(root, "CHANGELOG.md", b9Preamble+strings.Repeat("y", archiveMaxBytes+10))
		_, stderr, code := runCheck6bArgs(runChangelogArchive, root, []string{"--check"})
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("make changelog-archive"))
	})

	ginkgo.It("leaves a small changelog alone", func() {
		writeFixture(root, "CHANGELOG.md",
			b9Preamble+"## Unreleased\n\n- feat: current\n\n## v1.0.0\n\n- feat: first release\n")
		stdout, stderr, code := runCheck(runChangelogArchive, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("nothing to archive"))
	})

	ginkgo.It("refuses an unrecognised section heading", func() {
		writeFixture(root, "CHANGELOG.md", b9Preamble+"## Something Else\n\n- x\n")
		_, stderr, code := runCheck(runChangelogArchive, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognised section heading"))
	})

	ginkgo.It("extends the archive on a second rotation instead of replacing it", func() {
		// First rotation archives the older half of a large changelog.
		text := b9Preamble + "## Unreleased\n\n- feat: current\n\n" + strings.TrimPrefix(b9Sections(24, 20000), b9Preamble)
		writeFixture(root, "CHANGELOG.md", text)
		_, stderr, code := runCheck(runChangelogArchive, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		first, err := readFileString(root + "/CHANGELOG-archive.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(first).To(gomega.ContainSubstring("## v0.1.0"))

		// Grow CHANGELOG.md again and rotate a second time: the prior archive's sections
		// must survive and the new junction must be separated by a blank line.
		more := strings.TrimPrefix(b9Sections(24, 20000), b9Preamble)
		kept, err := readFileString(root + "/CHANGELOG.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		writeFixture(root, "CHANGELOG.md", kept+"\n"+more)
		_, stderr2, code2 := runCheck(runChangelogArchive, root)
		gomega.Expect(code2).To(gomega.Equal(0), stderr2)
		second, err := readFileString(root + "/CHANGELOG-archive.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(second).To(gomega.ContainSubstring("## v0.1.0"))
		gomega.Expect(second).To(gomega.ContainSubstring("\n\n## v0."))
	})

	ginkgo.It("normalises CRLF input the way Python's read_text did", func() {
		crlf := strings.ReplaceAll(b9Unreleased, "\n", "\r\n")
		writeFixture(root, "CHANGELOG.md", crlf)
		stdout, stderr, code := runCheck(runChangelog, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("changelog ok"))
	})

	ginkgo.It("archives the older sections and keeps the newest plus Unreleased", func() {
		text := b9Preamble + "## Unreleased\n\n- feat: current\n\n" + strings.TrimPrefix(b9Sections(24, 20000), b9Preamble)
		writeFixture(root, "CHANGELOG.md", text)
		stdout, stderr, code := runCheck(runChangelogArchive, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("moved"))
		kept, err := readFileString(root + "/CHANGELOG.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(kept).To(gomega.ContainSubstring("## Unreleased"))
		gomega.Expect(kept).To(gomega.ContainSubstring("_Releases older than"))
		arch, err := readFileString(root + "/CHANGELOG-archive.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(arch).To(gomega.ContainSubstring("# Changelog Archive"))
		gomega.Expect(arch).To(gomega.ContainSubstring("## v0.1.0"))
		// A second run is a no-op.
		stdout2, _, code2 := runCheck(runChangelogArchive, root)
		gomega.Expect(code2).To(gomega.Equal(0))
		gomega.Expect(stdout2).To(gomega.ContainSubstring("nothing to archive"))
	})
})

func readFileString(path string) (string, error) {
	b, err := os.ReadFile(path)
	return string(b), err
}
