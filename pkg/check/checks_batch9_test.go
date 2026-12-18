// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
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
func b9Changelog(releases, bulletBytes int) string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(b9Preamble, "\n"))
	b.WriteString("\n\n## Unreleased\n\n- fix: something in flight")
	for i := releases; i >= 1; i-- {
		fmt.Fprintf(&b, "\n\n## v0.%d.0\n\n- feat: %s", i, strings.Repeat("x", bulletBytes))
	}
	b.WriteString("\n")
	return b.String()
}

// b9NewerChangelog is a changelog whose releases are strictly newer than b9Changelog's,
// so a second rotation really cuts and its sections belong ahead of the archived ones.
func b9NewerChangelog() string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(b9Preamble, "\n"))
	b.WriteString("\n\n## Unreleased\n\n- fix: second batch")
	for i := 800; i > 400; i-- {
		fmt.Fprintf(&b, "\n\n## v0.%d.0\n\n- feat: %s", i, strings.Repeat("x", 2000))
	}
	b.WriteString("\n")
	return b.String()
}

var (
	b9ReleasedRe = regexp.MustCompile(`(?m)^## v\d+\.\d+\.\d+$`)
	b9VersionRe  = regexp.MustCompile(`(?m)^## v(\d+)\.(\d+)\.(\d+)$`)
	b9HeadingRe  = regexp.MustCompile(`(?m)^## .*$`)
)

func b9SectionCount(text string) int { return len(b9ReleasedRe.FindAllString(text, -1)) }

func b9Heads(text string) []string { return b9ReleasedRe.FindAllString(text, -1) }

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
		gomega.Expect(stderr).To(gomega.ContainSubstring(fmt.Sprintf("%d", archiveMaxBytes)))
	})

	ginkgo.It("leaves a small changelog alone", func() {
		source := b9Preamble + "## Unreleased\n\n- feat: current\n\n## v1.0.0\n\n- feat: first release\n"
		writeFixture(root, "CHANGELOG.md", source)
		stdout, stderr, code := runCheck(runChangelogArchive, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("nothing to archive"))
		kept, err := readFileString(root + "/CHANGELOG.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(kept).To(gomega.Equal(source))
		_, statErr := os.Stat(root + "/CHANGELOG-archive.md")
		gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue())
	})

	ginkgo.It("refuses an unrecognised section heading", func() {
		writeFixture(root, "CHANGELOG.md", b9Preamble+"## Something Else\n\n- x\n")
		_, stderr, code := runCheck(runChangelogArchive, root)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stderr).To(gomega.ContainSubstring("unrecognised section heading"))
		_, statErr := os.Stat(root + "/CHANGELOG-archive.md")
		gomega.Expect(os.IsNotExist(statErr)).To(gomega.BeTrue())
	})

	ginkgo.It("archives down to the target and keeps Unreleased first", func() {
		writeFixture(root, "CHANGELOG.md", b9Changelog(400, 2000))
		_, stderr, code := runCheck(runChangelogArchive, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		kept, err := readFileString(root + "/CHANGELOG.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(len(kept)).To(gomega.BeNumerically("<=", archiveTargetBytes))
		gomega.Expect(b9HeadingRe.FindString(kept)).To(gomega.Equal("## Unreleased"))
	})

	ginkgo.It("nothing is dropped and the text is sliced verbatim", func() {
		source := b9Changelog(400, 2000)
		writeFixture(root, "CHANGELOG.md", source)
		_, stderr, code := runCheck(runChangelogArchive, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		kept, err := readFileString(root + "/CHANGELOG.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		archived, err := readFileString(root + "/CHANGELOG-archive.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(b9SectionCount(kept) + b9SectionCount(archived)).To(gomega.Equal(b9SectionCount(source)))

		ptr := regexp.MustCompile(`(?m)^_Releases older than (\S+) `).FindStringSubmatch(kept)
		gomega.Expect(ptr).NotTo(gomega.BeNil(), kept[maxInt(0, len(kept)-400):])
		cut := strings.Index(source, "## "+ptr[1])
		gomega.Expect(cut).To(gomega.BeNumerically(">=", 0))

		// Retained text is the input's own prefix; the archive is its own suffix.
		gomega.Expect(strings.HasPrefix(kept, strings.TrimRight(source[:cut], "\n")+"\n\n_Releases older than ")).To(gomega.BeTrue(),
			"the retained text is not the input's own bytes")
		gomega.Expect(strings.HasSuffix(strings.TrimRight(kept, "\n"), "(CHANGELOG-archive.md)._")).To(gomega.BeTrue())
		gomega.Expect(archived).To(gomega.Equal(archiveHeader + source[cut:]))
	})

	ginkgo.It("a second run is a no-op", func() {
		writeFixture(root, "CHANGELOG.md", b9Changelog(400, 2000))
		_, stderr, code := runCheck(runChangelogArchive, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		beforeKept, _ := readFileString(root + "/CHANGELOG.md")
		beforeArch, _ := readFileString(root + "/CHANGELOG-archive.md")

		stdout, stderr2, code2 := runCheck(runChangelogArchive, root)
		gomega.Expect(code2).To(gomega.Equal(0), stderr2)
		gomega.Expect(stdout).To(gomega.ContainSubstring("nothing to archive"))
		afterKept, _ := readFileString(root + "/CHANGELOG.md")
		afterArch, _ := readFileString(root + "/CHANGELOG-archive.md")
		gomega.Expect(afterKept).To(gomega.Equal(beforeKept))
		gomega.Expect(afterArch).To(gomega.Equal(beforeArch))
	})

	ginkgo.It("extends the archive on a second rotation instead of replacing it", func() {
		writeFixture(root, "CHANGELOG.md", b9Changelog(400, 2000))
		_, stderr, code := runCheck(runChangelogArchive, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		firstArchive, err := readFileString(root + "/CHANGELOG-archive.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		firstSections := b9SectionCount(firstArchive)
		firstHeads := b9Heads(firstArchive)
		oldest := firstHeads[len(firstHeads)-1]

		// Grow the changelog past the target again, with strictly NEWER versions, so the
		// next run really rotates and its sections belong ahead of the archived ones.
		writeFixture(root, "CHANGELOG.md", b9NewerChangelog())
		_, stderr2, code2 := runCheck(runChangelogArchive, root)
		gomega.Expect(code2).To(gomega.Equal(0), stderr2)

		archiveNow, err := readFileString(root + "/CHANGELOG-archive.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(b9SectionCount(archiveNow)).To(gomega.BeNumerically(">", firstSections),
			"the second rotation did not add to the archive")
		gomega.Expect(archiveNow).To(gomega.ContainSubstring(oldest), "a previously archived release was dropped")

		seen := map[string]bool{}
		for _, h := range b9Heads(archiveNow) {
			gomega.Expect(seen[h]).To(gomega.BeFalse(), "a release was duplicated in the archive: "+h)
			seen[h] = true
		}
		for _, h := range firstHeads {
			gomega.Expect(archiveNow).To(gomega.ContainSubstring(h), "a previously archived section was dropped: "+h)
		}
		// A heading surviving is not the section surviving: the contract is byte-for-byte
		// slicing, so assert the OLDEST prior section's full text, verbatim.
		oldestBlock := strings.TrimRight(firstArchive[strings.Index(firstArchive, oldest):], "\n")
		gomega.Expect(archiveNow).To(gomega.ContainSubstring(oldestBlock),
			"a previously archived section's body was rewritten, not carried verbatim")

		// The archive is newest first: strictly descending version order.
		versions := b9VersionRe.FindAllStringSubmatch(archiveNow, -1)
		prev := [3]int{1 << 30, 0, 0}
		for _, v := range versions {
			cur := [3]int{atoiInt(v[1]), atoiInt(v[2]), atoiInt(v[3])}
			gomega.Expect(cur[0] < prev[0] || (cur[0] == prev[0] && cur[1] < prev[1]) ||
				(cur[0] == prev[0] && cur[1] == prev[1] && cur[2] < prev[2])).To(gomega.BeTrue(),
				"the archive is not in strictly descending version order")
			prev = cur
		}
	})

	ginkgo.It("separates every merge junction with a blank line", func() {
		writeFixture(root, "CHANGELOG.md", b9Changelog(400, 2000))
		_, stderr, code := runCheck(runChangelogArchive, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		first, err := readFileString(root + "/CHANGELOG-archive.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		writeFixture(root, "CHANGELOG.md", b9NewerChangelog())
		_, stderr2, code2 := runCheck(runChangelogArchive, root)
		gomega.Expect(code2).To(gomega.Equal(0), stderr2)
		archiveNow, err := readFileString(root + "/CHANGELOG-archive.md")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(archiveNow).NotTo(gomega.Equal(first))

		// Every section heading in the archive is preceded by exactly one blank line.
		for _, m := range b9ReleasedRe.FindAllStringIndex(archiveNow, -1) {
			gomega.Expect(archiveNow[:m[0]]).To(gomega.HaveSuffix("\n\n"),
				"heading with no blank line before it: "+archiveNow[m[0]:m[1]])
		}
	})

	ginkgo.It("normalises CRLF input the way Python's read_text did", func() {
		crlf := strings.ReplaceAll(b9Unreleased, "\n", "\r\n")
		writeFixture(root, "CHANGELOG.md", crlf)
		stdout, stderr, code := runCheck(runChangelog, root)
		gomega.Expect(code).To(gomega.Equal(0), stderr)
		gomega.Expect(stdout).To(gomega.ContainSubstring("changelog ok"))
	})
})

func atoiInt(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func readFileString(path string) (string, error) {
	b, err := os.ReadFile(path)
	return string(b), err
}
