// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionactivity_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessionactivity"
)

var _ = Describe("Scan incremental cache", func() {
	var (
		ctx  context.Context
		dir  string
		path string
	)

	BeforeEach(func() {
		ctx = context.Background()
		dir = GinkgoT().TempDir()
		path = filepath.Join(dir, "sess.jsonl")
	})

	appendContent := func(content string) {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		Expect(err).NotTo(HaveOccurred())
		_, err = file.WriteString(content)
		Expect(err).NotTo(HaveOccurred())
		Expect(file.Close()).To(Succeed())
	}

	It("counts lines appended after the first scan and drops calls that left the window", func() {
		appendContent(transcriptLine("2026-12-17T12:30:00.000Z", "old", 100))
		first, err := sessionactivity.Scan(ctx, path, "2026-12-17T12:45:00", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(first.Calls).To(Equal(0))

		appendContent(transcriptLine("2026-12-17T12:50:00.000Z", "new", 7))
		second, err := sessionactivity.Scan(ctx, path, "2026-12-17T12:45:00", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(second.Calls).To(Equal(1))
		Expect(second.OutTok).To(Equal(7))

		third, err := sessionactivity.Scan(ctx, path, "2026-12-17T12:55:00", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(third.Calls).To(Equal(0))
		Expect(third.OutTok).To(Equal(0))
	})

	It("carries the watching episode forward across scans", func() {
		appendContent(transcriptLine("2026-12-17T12:30:00.000Z", "🟡 WAITING\n⏰ Ends: PR watch", 0))
		first, err := sessionactivity.Scan(ctx, path, "2026-12-17T12:45:00", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(first.FirstWatching).NotTo(BeNil())
		Expect(*first.FirstWatching).To(Equal("2026-12-17T12:30:00.000Z"))

		appendContent(transcriptLine("2026-12-17T12:50:00.000Z", "🟡 WAITING\n⏰ Ends: PR watch", 0))
		second, err := sessionactivity.Scan(ctx, path, "2026-12-17T12:45:00", first.FirstWatching)
		Expect(err).NotTo(HaveOccurred())
		Expect(second.FirstWatching).NotTo(BeNil())
		Expect(*second.FirstWatching).To(Equal("2026-12-17T12:30:00.000Z"))
		Expect(second.LastEnds).To(Equal("PR watch"))

		appendContent(transcriptLine("2026-12-17T12:55:00.000Z", "doing work", 0))
		third, err := sessionactivity.Scan(ctx, path, "2026-12-17T12:45:00", second.FirstWatching)
		Expect(err).NotTo(HaveOccurred())
		Expect(third.FirstWatching).To(BeNil())
		Expect(third.EndedByActivity).To(BeTrue())
	})

	It("rescans from scratch when the file is rewritten in place", func() {
		appendContent(transcriptLine("2026-12-17T12:30:00.000Z", "old", 0))
		_, err := sessionactivity.Scan(ctx, path, "2026-12-17T12:45:00", nil)
		Expect(err).NotTo(HaveOccurred())

		rewritten := transcriptLine("2026-12-17T12:50:00.000Z", "🟡 WAITING\n⏰ Ends: fresh", 0)
		Expect(os.WriteFile(path, []byte(rewritten), 0o644)).To(Succeed())
		result, err := sessionactivity.Scan(ctx, path, "2026-12-17T12:45:00", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.FirstWatching).NotTo(BeNil())
		Expect(*result.FirstWatching).To(Equal("2026-12-17T12:50:00.000Z"))
		Expect(result.LastEnds).To(Equal("fresh"))
	})

	It("does not double count a trailing partial line when the rest arrives", func() {
		line := transcriptLine("2026-12-17T12:50:00.000Z", "new", 7)
		split := strings.Index(line, `"text"`)
		Expect(split).To(BeNumerically(">", 0))
		appendContent(line[:split])
		first, err := sessionactivity.Scan(ctx, path, "2026-12-17T12:45:00", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(first.Calls).To(Equal(0))

		appendContent(line[split:])
		second, err := sessionactivity.Scan(ctx, path, "2026-12-17T12:45:00", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(second.Calls).To(Equal(1))
		Expect(second.OutTok).To(Equal(7))
	})
})
