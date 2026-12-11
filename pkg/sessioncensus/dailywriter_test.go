// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// writePage writes a goal page and returns its path.
func writePage(t ginkgo.GinkgoTInterface, dir string, body string) string {
	path := filepath.Join(dir, "goal.md")
	gomega.Expect(os.WriteFile(path, []byte(body), 0o644)).To(gomega.Succeed())
	return path
}

// firstDatedIndex is the index of the first "## " line in the page.
func firstDatedIndex(text string) int {
	for index, line := range strings.SplitAfter(text, "\n") {
		if strings.HasPrefix(line, "## ") {
			return index
		}
	}
	return -1
}

// readPage reads a page's bytes.
func readPageBytes(path string) string {
	data, err := os.ReadFile(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(data)
}

// pageWithTwoEntries is a page carrying a results heading and two dated entries.
const pageWithTwoEntries = "# Results\n" +
	"\n" +
	"## 2026-12-09 23:55 — day-end idle census (first)\n" +
	"\n" +
	"first body\n" +
	"\n" +
	"## 2026-12-08 23:55 — day-end idle census (second)\n" +
	"\n" +
	"second body\n"

var _ = ginkgo.Describe("daily-writer: placement, idempotence and compare-and-swap", func() {
	ginkgo.It("reports an entry for a date that already carries one", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := writePage(ginkgo.GinkgoT(), dir, "# Results\n\n"+
			"## 2026-12-10 23:55 — day-end idle census (carrier)\n")
		writer := DailyWriter{Path: path}

		found, err := writer.HasEntry(context.Background(), "2026-12-10")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())

		found, err = writer.HasEntry(context.Background(), "2026-12-11")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("returns an error, never false, when the page cannot be read", func() {
		writer := DailyWriter{Path: filepath.Join(ginkgo.GinkgoT().TempDir(), "missing.md")}

		found, err := writer.HasEntry(context.Background(), "2026-12-10")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("reads a real page's signature", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := writePage(ginkgo.GinkgoT(), dir, "# Results\n")

		before, err := signature(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		time.Sleep(10 * time.Millisecond)
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		_, err = file.WriteString("x")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(file.Close()).To(gomega.Succeed())
		after, err := signature(path)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		gomega.Expect(after.Size).To(gomega.BeNumerically(">", before.Size))
		gomega.Expect(after.ModTimeNanos).NotTo(gomega.Equal(before.ModTimeNanos))
		gomega.Expect(before.Inode).NotTo(gomega.BeZero())
		gomega.Expect(after.Inode).To(gomega.Equal(before.Inode))
	})

	ginkgo.It("inserts directly below the results heading", func() {
		dir := ginkgo.GinkgoT().TempDir()
		stage := ginkgo.GinkgoT().TempDir()
		path := writePage(ginkgo.GinkgoT(), dir, pageWithTwoEntries)
		writer := DailyWriter{Path: path, TempDir: stage}
		entry := "## 2026-12-10 23:55 — day-end idle census (new)\n\nline one\nline two"

		before := firstDatedIndex(readPageBytes(path))
		verdict, err := writer.Insert(context.Background(), "2026-12-10", entry)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(verdict).To(gomega.Equal(DailyWritten))

		afterText := readPageBytes(path)
		after := firstDatedIndex(afterText)
		gomega.Expect(after).To(gomega.Equal(before))
		lines := strings.SplitAfter(afterText, "\n")
		gomega.Expect(lines[after]).To(gomega.Equal(
			"## 2026-12-10 23:55 — day-end idle census (new)\n",
		))
		gomega.Expect(afterText).To(gomega.ContainSubstring(entry))
		gomega.Expect(strings.Index(afterText, "## 2026-12-09")).
			To(gomega.BeNumerically("<", strings.Index(afterText, "## 2026-12-08")))
	})

	ginkgo.It("fails and writes nothing when the heading is absent", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := writePage(ginkgo.GinkgoT(), dir, "## 2026-12-10 23:55 — day-end idle census (x)\n")
		writer := DailyWriter{Path: path, TempDir: ginkgo.GinkgoT().TempDir()}
		original := readPageBytes(path)

		_, err := writer.Insert(context.Background(), "2026-12-10", "## 2026-12-10 new\n")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(readPageBytes(path)).To(gomega.Equal(original))
	})

	ginkgo.It("fails and writes nothing when nothing dated follows the heading", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := writePage(ginkgo.GinkgoT(), dir, "# Results\n")
		writer := DailyWriter{Path: path, TempDir: ginkgo.GinkgoT().TempDir()}
		original := readPageBytes(path)

		_, err := writer.Insert(context.Background(), "2026-12-10", "## 2026-12-10 new\n")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(readPageBytes(path)).To(gomega.Equal(original))
	})

	ginkgo.It("skips a second run on the same date", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := writePage(ginkgo.GinkgoT(), dir, pageWithTwoEntries)
		writer := DailyWriter{Path: path, TempDir: ginkgo.GinkgoT().TempDir()}
		entry := "## 2026-12-10 23:55 — day-end idle census (new)\n\nline"

		first, err := writer.Insert(context.Background(), "2026-12-10", entry)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(first).To(gomega.Equal(DailyWritten))

		afterFirst := readPageBytes(path)
		second, err := writer.Insert(context.Background(), "2026-12-10", entry)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(second).To(gomega.Equal(DailySkipped))
		gomega.Expect(readPageBytes(path)).To(gomega.Equal(afterFirst))
	})

	ginkgo.It("re-reads when the page moves under the write and keeps the other writer's line", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := writePage(ginkgo.GinkgoT(), dir, pageWithTwoEntries)
		calls := 0
		writer := DailyWriter{
			Path:    path,
			TempDir: ginkgo.GinkgoT().TempDir(),
			Stat: func(p string) (PageSignature, error) {
				calls++
				if calls == 2 {
					file, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					_, err = file.WriteString("\n## 2026-12-10 19:00 — manager note\n")
					gomega.Expect(err).NotTo(gomega.HaveOccurred())
					gomega.Expect(file.Close()).To(gomega.Succeed())
				}
				return signature(p)
			},
		}
		entry := "## 2026-12-10 23:55 — day-end idle census (new)\n\nline"

		verdict, err := writer.Insert(context.Background(), "2026-12-10", entry)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(verdict).To(gomega.Equal(DailyWritten))

		finalText := readPageBytes(path)
		gomega.Expect(finalText).To(gomega.ContainSubstring(entry))
		gomega.Expect(finalText).To(gomega.ContainSubstring("manager note"))
		gomega.Expect(calls).To(gomega.BeNumerically(">", 2))
	})

	ginkgo.It("fails after three attempts when the signature keeps moving", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := writePage(ginkgo.GinkgoT(), dir, pageWithTwoEntries)
		original := readPageBytes(path)
		calls := 0
		writer := DailyWriter{
			Path:    path,
			TempDir: ginkgo.GinkgoT().TempDir(),
			Stat: func(string) (PageSignature, error) {
				calls++
				return PageSignature{
					ModTimeNanos: int64(calls),
					Size:         int64(calls),
					Inode:        uint64(calls),
				}, nil
			},
		}

		_, err := writer.Insert(context.Background(), "2026-12-10", "## 2026-12-10 new\n")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("3 attempts"))
		gomega.Expect(readPageBytes(path)).To(gomega.Equal(original))
	})

	ginkgo.It("leaves no temporary file beside the page", func() {
		dir := ginkgo.GinkgoT().TempDir()
		stage := ginkgo.GinkgoT().TempDir()
		path := writePage(ginkgo.GinkgoT(), dir, pageWithTwoEntries)
		writer := DailyWriter{Path: path, TempDir: stage}

		_, err := writer.Insert(context.Background(), "2026-12-10", "## 2026-12-10 new\n")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		pageEntries, err := os.ReadDir(dir)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(pageEntries).To(gomega.HaveLen(1))
		staged, err := os.ReadDir(stage)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		for _, entry := range staged {
			gomega.Expect(strings.HasSuffix(entry.Name(), ".tmp")).To(gomega.BeFalse())
		}
	})
})
