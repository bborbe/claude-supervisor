// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// stampCheckFakeClient serves fixed typed task rows for one vault.
type stampCheckFakeClient struct {
	VaultScopedTaskLister
	rows []VaultAPIRow
	err  error
}

func (c stampCheckFakeClient) ListVault(context.Context, string, string) ([]VaultAPIRow, error) {
	return c.rows, c.err
}

// stampCheckSuite pins the classification branches the Python suite covered one
// test at a time, so the single end-to-end fixture run is not the only evidence
// that a branch still behaves. Each case is a typed vault-api row read through the
// same classifier the command uses.
var _ = ginkgo.Describe("stamp-check classification", func() {
	row := func(name, stamp, status string, workers ...string) VaultAPIRow {
		return VaultAPIRow{
			Title:           name,
			Path:            "25 Tasks/" + name + ".md",
			SessionID:       stamp,
			Status:          status,
			MetricsSessions: workers,
		}
	}
	classify := func(rows ...VaultAPIRow) StampCheckDocument {
		return StampCheckClassifyRows(rows)
	}

	ginkgo.It("treats an empty stamp as no stamp", func() {
		document := classify(row("A", "", "in_progress"))
		gomega.Expect(document.Unstamped).To(gomega.Equal(1))
		gomega.Expect(document.Stamps).To(gomega.Equal(0))
	})

	ginkgo.It("reads a quoted stamp", func() {
		document := classify(row("A", "abcdef12-0000-4000-8000-000000000001", "in_progress"))
		gomega.Expect(document.Stamps).To(gomega.Equal(1))
		gomega.Expect(document.Unstamped).To(gomega.Equal(0))
	})

	ginkgo.It("counts a single-file stamp without listing it", func() {
		document := classify(
			row("A", "abcdef12", "in_progress"),
			row("B", "", "in_progress"),
		)
		gomega.Expect(document.Stamps).To(gomega.Equal(1))
		gomega.Expect(document.Files).To(gomega.Equal(2))
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Suspects).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.BeEmpty())
	})

	ginkgo.It("defaults a missing status to open, so two open tasks are a violation", func() {
		document := classify(
			row("A", "abcdef12", ""),
			row("B", "abcdef12", ""),
		)
		gomega.Expect(document.Violations).To(gomega.HaveLen(1))
		gomega.Expect(document.Violations[0].Open).To(gomega.ConsistOf("A", "B"))
	})

	ginkgo.It("permits history behind one open task", func() {
		document := classify(
			row("A", "abcdef12", "in_progress"),
			row("B", "abcdef12", "completed"),
			row("C", "abcdef12", "completed"),
		)
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.HaveLen(1))
		gomega.Expect(document.Permitted[0].Open).To(gomega.ConsistOf("A"))
	})

	ginkgo.It("permits a stamp whose only files are terminal", func() {
		document := classify(
			row("A", "abcdef12", "completed"),
			row("B", "abcdef12", "aborted"),
		)
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.HaveLen(1))
		gomega.Expect(document.Permitted[0].Open).To(gomega.BeEmpty())
	})

	ginkgo.It("flags an open task worked by someone else as a suspect", func() {
		document := classify(
			row("A", "abcdef12", "in_progress", "ffffffff-0000-4000-8000-000000000002"),
			row("B", "abcdef12", "completed"),
		)
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Suspects).To(gomega.HaveLen(1))
		gomega.Expect(document.Suspects[0].WorkedBy).To(
			gomega.ConsistOf("ffffffff-0000-4000-8000-000000000002"))
	})

	ginkgo.It("does not suspect an open task worked by its own stamp", func() {
		const own = "abcdef12-0000-4000-8000-000000000001"
		document := classify(
			row("A", own, "in_progress", own),
			row("B", own, "completed"),
		)
		gomega.Expect(document.Suspects).To(gomega.BeEmpty())
		gomega.Expect(document.Permitted).To(gomega.HaveLen(1))
	})

	ginkgo.It("takes the client's rows over a disagreeing page on disk", func() {
		// The disk page carries a stamp on two open tasks (a violation); the
		// client's typed rows carry different stamps (no violation). The client's
		// answer wins because the page is never parsed.
		dir := ginkgo.GinkgoT().TempDir()
		for _, name := range []string{"A", "B"} {
			body := "---\nclaude_session_id: diskstamp\nstatus: in_progress\n---\n"
			gomega.Expect(os.WriteFile(filepath.Join(dir, name+".md"), []byte(body), 0o600)).
				To(gomega.Succeed())
		}
		client := stampCheckFakeClient{rows: []VaultAPIRow{
			row("A", "client-stamp-a", "in_progress"),
			row("B", "client-stamp-b", "in_progress"),
		}}
		document, err := StampCheckClassify(context.Background(), client, dir)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(document.Violations).To(gomega.BeEmpty())
		gomega.Expect(document.Stamps).To(gomega.Equal(2))
	})

	ginkgo.DescribeTable("the exit code",
		func(rows []VaultAPIRow, expected int) {
			var out, errOut bytes.Buffer
			code := RunStampCheck(
				context.Background(),
				stampCheckFakeClient{rows: rows},
				ginkgo.GinkgoT().TempDir(),
				true,
				&out,
				&errOut,
			)
			gomega.Expect(code).To(gomega.Equal(expected))
		},
		ginkgo.Entry("clean exits 0",
			[]VaultAPIRow{row("A", "abcdef12", "in_progress")}, 0),
		ginkgo.Entry("a violation exits 1",
			[]VaultAPIRow{
				row("A", "abcdef12", "in_progress"),
				row("B", "abcdef12", "in_progress"),
			}, 1),
	)

	ginkgo.DescribeTable("a vault that cannot be reported clean",
		func(client stampCheckFakeClient, expected int) {
			var out, errOut bytes.Buffer
			code := RunStampCheck(
				context.Background(),
				client,
				filepath.Join(ginkgo.GinkgoT().TempDir(), "25 Tasks"),
				true,
				&out,
				&errOut,
			)
			gomega.Expect(code).To(gomega.Equal(expected))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("refusing to report it clean"))
		},
		ginkgo.Entry("a failed vault read exits 2",
			stampCheckFakeClient{err: ErrVaultAPIUnavailable}, 2),
		ginkgo.Entry("an empty vault exits 2", stampCheckFakeClient{}, 2),
	)
})
