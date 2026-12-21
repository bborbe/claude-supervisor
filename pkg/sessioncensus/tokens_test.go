// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// writeTokenTranscript writes one transcript into <projects>/proj.
func writeTokenTranscript(projects, id string, body string, mtime time.Time) string {
	dir := filepath.Join(projects, "proj")
	gomega.Expect(os.MkdirAll(dir, 0o750)).To(gomega.Succeed())
	path := filepath.Join(dir, id+".jsonl")
	gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
	gomega.Expect(os.Chtimes(path, mtime, mtime)).To(gomega.Succeed())
	return path
}

// assistantLine renders one assistant record at stamp with the given token count.
func assistantLine(stamp string, tokens int) string {
	return fmt.Sprintf(
		`{"type":"assistant","timestamp":"%s.000Z","message":{"usage":{"output_tokens":%d}}}`,
		stamp, tokens,
	)
}

var _ = ginkgo.Describe("tokens: the window and the arithmetic", func() {
	ctx := context.Background()

	ginkgo.It("sums only the assistant records inside the window", func() {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtm(now))
		projects := ginkgo.GinkgoT().TempDir()
		body := strings.Join([]string{
			`{"type":"assistant","timestamp":"2026-12-10T11:59:00.000Z","message":{"usage":{"output_tokens":10}}}`,
			`{"type":"assistant","timestamp":"2026-12-10T11:58:00.000Z","message":{"usage":{"output_tokens":20}}}`,
			`{"type":"assistant","timestamp":"2026-12-10T11:40:00.000Z","message":{"usage":{"output_tokens":40}}}`,
			`{"type":"user","timestamp":"2026-12-10T11:59:30.000Z","message":{"usage":{"output_tokens":99}}}`,
		}, "\n")
		writeTokenTranscript(projects, "sess", body, now.Add(-time.Minute))

		counter := TokenCounter{ProjectsDir: projects, Now: clock}
		counts := counter.Counts(ctx, []string{"sess"})
		gomega.Expect(counts).To(gomega.HaveKey("sess"))
		gomega.Expect(counts["sess"]).To(gomega.Equal(30))
	})

	ginkgo.It("omits a transcript untouched since the window opened", func() {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtm(now))
		projects := ginkgo.GinkgoT().TempDir()
		body := `{"type":"assistant","timestamp":"2026-12-10T11:50:00.000Z","message":{"usage":{"output_tokens":10}}}`
		writeTokenTranscript(projects, "stale", body, now.Add(-20*time.Minute))

		counter := TokenCounter{ProjectsDir: projects, Now: clock}
		counts := counter.Counts(ctx, []string{"stale"})
		gomega.Expect(counts).NotTo(gomega.HaveKey("stale"))
	})
})

var _ = ginkgo.Describe("tokens: the cached listing and decode answer the same as the pre-fix code", func() {
	ctx := context.Background()

	// referenceCount is the implementation this change replaced, kept verbatim
	// in shape so the new counter is compared against the behaviour it replaced
	// rather than against a number a test author computed by hand.
	referenceCount := func(projectsDir, sessionID string, cutoff time.Time) (int, bool) {
		matches, err := filepath.Glob(filepath.Join(projectsDir, "*", sessionID+".jsonl"))
		if err != nil {
			return 0, false
		}
		var newestPath string
		var newestTime time.Time
		for _, path := range matches {
			info, statErr := os.Stat(path)
			if statErr != nil {
				continue
			}
			if newestPath == "" || info.ModTime().After(newestTime) {
				newestPath, newestTime = path, info.ModTime()
			}
		}
		if newestPath == "" {
			return 0, false
		}
		file, err := os.Open(newestPath)
		if err != nil {
			return 0, false
		}
		defer func() { _ = file.Close() }()
		info, err := file.Stat()
		if err != nil {
			return 0, false
		}
		offset := info.Size() - tokenTailBytes
		if offset < 0 {
			offset = 0
		}
		if _, err := file.Seek(offset, 0); err != nil {
			return 0, false
		}
		tail := make([]byte, info.Size()-offset)
		if _, err := io.ReadFull(file, tail); err != nil {
			return 0, false
		}
		cutoffISO := cutoff.UTC().Format(tokenStampLayout)
		lines := strings.Split(string(tail), "\n")
		if offset > 0 && len(lines) > 0 {
			lines = lines[1:]
		}
		total := 0
		for _, line := range lines {
			if !strings.Contains(line, `"assistant"`) {
				continue
			}
			var record tokenRecord
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				continue
			}
			if record.Type != "assistant" {
				continue
			}
			if len(record.Timestamp) < len(tokenStampLayout) {
				continue
			}
			if record.Timestamp[:len(tokenStampLayout)] < cutoffISO {
				continue
			}
			total += record.Message.Usage.OutputTokens
		}
		return total, true
	}

	ginkgo.It("matches the pre-fix count for a small and an over-4 MB transcript", func() {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtm(now))
		projects := ginkgo.GinkgoT().TempDir()

		small := strings.Join([]string{
			assistantLine("2026-12-10T11:59:00", 10),
			assistantLine("2026-12-10T11:58:00", 20),
			assistantLine("2026-12-10T11:40:00", 40),
		}, "\n")
		writeTokenTranscript(projects, "small", small, now.Add(-time.Minute))

		// The large transcript is more than tokenTailBytes, so the read starts
		// mid-file and its first line is partial — the case a naive equivalence
		// test never reaches.
		var large strings.Builder
		large.Grow(tokenTailBytes + 200_000)
		for large.Len() < tokenTailBytes+100_000 {
			large.WriteString(assistantLine("2026-12-10T09:00:00", 1))
			large.WriteString("\n")
		}
		large.WriteString(assistantLine("2026-12-10T11:59:30", 1000))
		large.WriteString("\n")
		large.WriteString(assistantLine("2026-12-10T11:59:31", 2000))
		large.WriteString("\n")
		gomega.Expect(large.Len()).To(gomega.BeNumerically(">", tokenTailBytes))
		writeTokenTranscript(projects, "large", large.String(), now.Add(-time.Minute))

		counter := TokenCounter{ProjectsDir: projects, Now: clock}
		counts := counter.Counts(ctx, []string{"small", "large"})

		for _, id := range []string{"small", "large"} {
			want, ok := referenceCount(projects, id, now.Add(-15*time.Minute))
			gomega.Expect(ok).To(gomega.BeTrue(), id)
			gomega.Expect(counts).To(gomega.HaveKey(id), id)
			gomega.Expect(counts[id]).To(gomega.Equal(want), id)
		}
		gomega.Expect(counts["large"]).To(gomega.Equal(3000))
	})

	ginkgo.It("re-reads a transcript that grew between two calls", func() {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtm(now))
		projects := ginkgo.GinkgoT().TempDir()
		path := writeTokenTranscript(
			projects, "grow", assistantLine("2026-12-10T11:59:00", 10), now.Add(-time.Minute),
		)

		counter := TokenCounter{ProjectsDir: projects, Now: clock}
		gomega.Expect(counter.Counts(ctx, []string{"grow"})["grow"]).To(gomega.Equal(10))

		// Appending does NOT move the directory's mtime, so this also proves the
		// decode cache is keyed on the file rather than on the listing.
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		gomega.Expect(err).To(gomega.BeNil())
		_, err = file.WriteString("\n" + assistantLine("2026-12-10T11:59:30", 25))
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(file.Close()).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, now, now)).To(gomega.Succeed())

		gomega.Expect(counter.Counts(ctx, []string{"grow"})["grow"]).To(gomega.Equal(35))
	})

	ginkgo.It("picks up a transcript that appears in a directory it had not read", func() {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtm(now))
		projects := ginkgo.GinkgoT().TempDir()

		counter := TokenCounter{ProjectsDir: projects, Now: clock}
		gomega.Expect(counter.Counts(ctx, []string{"late"})).NotTo(gomega.HaveKey("late"))

		writeTokenTranscript(
			projects, "late", assistantLine("2026-12-10T11:59:00", 7), now.Add(-time.Minute),
		)
		gomega.Expect(counter.Counts(ctx, []string{"late"})["late"]).To(gomega.Equal(7))
	})
})

var _ = ginkgo.Describe("tokens: incremental tail reads", func() {
	ctx := context.Background()

	ginkgo.It("folds only the appended bytes of a large transcript that grew", func() {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtm(now))
		projects := ginkgo.GinkgoT().TempDir()

		var large strings.Builder
		large.Grow(tokenTailBytes + 100_000)
		for large.Len() < tokenTailBytes+50_000 {
			large.WriteString(assistantLine("2026-12-10T09:00:00", 1))
			large.WriteString("\n")
		}
		large.WriteString(assistantLine("2026-12-10T11:59:30", 1000) + "\n")
		path := writeTokenTranscript(projects, "big", large.String(), now.Add(-time.Minute))

		counter := TokenCounter{ProjectsDir: projects, Now: clock}
		gomega.Expect(counter.Counts(ctx, []string{"big"})["big"]).To(gomega.Equal(1000))

		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		gomega.Expect(err).To(gomega.BeNil())
		_, err = file.WriteString(assistantLine("2026-12-10T11:59:40", 500) + "\n")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(file.Close()).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, now, now)).To(gomega.Succeed())

		gomega.Expect(counter.Counts(ctx, []string{"big"})["big"]).To(gomega.Equal(1500))
	})

	ginkgo.It("leaves a torn trailing line unfolded until it is complete", func() {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtm(now))
		projects := ginkgo.GinkgoT().TempDir()
		line := assistantLine("2026-12-10T11:59:30", 25)
		partial := line[:len(line)-2]
		path := writeTokenTranscript(projects, "torn",
			assistantLine("2026-12-10T11:59:00", 10)+"\n"+partial, now.Add(-time.Minute))

		counter := TokenCounter{ProjectsDir: projects, Now: clock}
		gomega.Expect(counter.Counts(ctx, []string{"torn"})["torn"]).To(gomega.Equal(10))

		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		gomega.Expect(err).To(gomega.BeNil())
		_, err = file.WriteString(line[len(line)-2:] + "\n")
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(file.Close()).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, now, now)).To(gomega.Succeed())

		gomega.Expect(counter.Counts(ctx, []string{"torn"})["torn"]).To(gomega.Equal(35))
	})
})

var _ = ginkgo.Describe("tokens: rewrite detection before an incremental append", func() {
	ctx := context.Background()

	newClock := func(now time.Time) libtime.CurrentDateTime {
		clock := libtime.NewCurrentDateTime()
		clock.SetNow(libtm(now))
		return clock
	}

	ginkgo.It("re-reads a transcript rewritten larger in place instead of appending to the old sums", func() {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		projects := ginkgo.GinkgoT().TempDir()
		path := writeTokenTranscript(projects, "rewrite",
			assistantLine("2026-12-10T11:59:00", 10)+"\n", now.Add(-time.Minute))

		counter := TokenCounter{ProjectsDir: projects, Now: newClock(now)}
		gomega.Expect(counter.Counts(ctx, []string{"rewrite"})["rewrite"]).To(gomega.Equal(10))

		body := strings.Join([]string{
			assistantLine("2026-12-10T11:59:10", 7),
			assistantLine("2026-12-10T11:59:20", 9),
			assistantLine("2026-12-10T11:59:30", 11),
		}, "\n") + "\n"
		gomega.Expect(os.WriteFile(path, []byte(body), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(path, now, now.Add(time.Second))).To(gomega.Succeed())

		gomega.Expect(counter.Counts(ctx, []string{"rewrite"})["rewrite"]).To(gomega.Equal(27))
	})

	ginkgo.It("re-reads a transcript replaced by a larger file at the same path", func() {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		projects := ginkgo.GinkgoT().TempDir()
		path := writeTokenTranscript(projects, "replace",
			assistantLine("2026-12-10T11:59:00", 10)+"\n", now.Add(-time.Minute))

		counter := TokenCounter{ProjectsDir: projects, Now: newClock(now)}
		gomega.Expect(counter.Counts(ctx, []string{"replace"})["replace"]).To(gomega.Equal(10))

		body := strings.Join([]string{
			assistantLine("2026-12-10T11:59:10", 4),
			assistantLine("2026-12-10T11:59:20", 6),
			assistantLine("2026-12-10T11:59:30", 8),
		}, "\n") + "\n"
		replacement := path + ".new"
		gomega.Expect(os.WriteFile(replacement, []byte(body), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.Chtimes(replacement, now, now.Add(time.Second))).To(gomega.Succeed())
		gomega.Expect(os.Rename(replacement, path)).To(gomega.Succeed())

		gomega.Expect(counter.Counts(ctx, []string{"replace"})["replace"]).To(gomega.Equal(18))
	})
})
