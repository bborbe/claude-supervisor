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
