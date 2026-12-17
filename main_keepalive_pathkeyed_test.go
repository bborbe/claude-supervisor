// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// stalledRowsIndex is a fake vault-api index for the stall-clock specs.
type stalledRowsIndex struct {
	byKind map[string][]pkg.VaultAPIRow
	err    error
}

func (f stalledRowsIndex) ListVault(
	_ context.Context,
	kind, _ string,
) ([]pkg.VaultAPIRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.byKind[kind], nil
}

var _ = ginkgo.Describe("resolveStalledPage", func() {
	ctx := context.Background()

	ginkgo.It("answers from the index, not from a page the disk still carries", func() {
		// The disk holds a page the index does NOT serve. A reader that still
		// resolved by path would find it; the converted reader must not.
		root := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.MkdirAll(filepath.Join(root, "25 Tasks"), 0o700)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(
			filepath.Join(root, "25 Tasks", "Disk Only Task.md"),
			[]byte("---\nstatus: in_progress\n---\n"), 0o600,
		)).To(gomega.Succeed())

		index := stalledRowsIndex{byKind: map[string][]pkg.VaultAPIRow{
			"task": {{
				ID:    "client-id",
				Title: "Index Task",
				Path:  filepath.Join(root, "25 Tasks", "Index Task.md"),
			}},
		}}
		vaults := []pkg.Vault{{Name: "v1", Path: root}}

		row, kind, vaultName, found, err := resolveStalledPage(ctx, index, vaults, "Index Task")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(kind).To(gomega.Equal("task"))
		gomega.Expect(vaultName).To(gomega.Equal("v1"))
		gomega.Expect(row.Title).To(gomega.Equal("Index Task"))
		gomega.Expect(row.Path).To(gomega.Equal(filepath.Join(root, "25 Tasks", "Index Task.md")))

		// The disk-only page is invisible: the client's answer is the only one.
		_, _, _, diskFound, diskErr := resolveStalledPage(ctx, index, vaults, "Disk Only Task")
		gomega.Expect(diskErr).NotTo(gomega.HaveOccurred())
		gomega.Expect(diskFound).To(gomega.BeFalse())
	})

	ginkgo.It("reports a goal page's kind so the caller skips it as a manager page", func() {
		index := stalledRowsIndex{byKind: map[string][]pkg.VaultAPIRow{
			"goal": {{ID: "g1", Title: "Ship It", Path: "/vault/24 Goals/Ship It.md"}},
		}}
		_, kind, _, found, _ := resolveStalledPage(
			ctx, index, []pkg.Vault{{Name: "v1", Path: "/vault"}}, "Ship It",
		)
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(kind).To(gomega.Equal("goal"))
	})

	ginkgo.It("treats an index outage as not found rather than as a stale tab", func() {
		index := stalledRowsIndex{err: pkg.ErrVaultAPIUnavailable}
		_, _, _, found, err := resolveStalledPage(
			ctx, index, []pkg.Vault{{Name: "v1", Path: "/vault"}}, "Anything",
		)
		gomega.Expect(found).To(gomega.BeFalse())
		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})

var _ = ginkgo.Describe("stalledRowsForSession", func() {
	ctx := context.Background()

	ginkgo.It("passes the client's task, vault and directory to the script", func() {
		var gotArgs []string
		run := func(_ context.Context, args ...string) (string, int, error) {
			gotArgs = args
			return "restart\n", 0, nil
		}
		index := stalledRowsIndex{byKind: map[string][]pkg.VaultAPIRow{
			"task": {{
				ID:    "client-id",
				Title: "Index Task",
				// vault-api serves the path RELATIVE to the vault root; the leg must
				// join it onto the configured vault path before passing --dir.
				Path: "25 Tasks/Index Task.md",
			}},
		}}
		rows := stalledRowsForSession(
			ctx, run, index,
			[]pkg.Vault{{Name: "v1", Path: "/vault"}},
			"abcd1234-full-session-id",
			fleetSnapshotRow{StallCount: 2, TaskFile: "Index Task"},
		)
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Verdict).To(gomega.Equal("restart"))
		gomega.Expect(rows[0].Task).To(gomega.Equal("Index Task"))
		gomega.Expect(gotArgs).To(gomega.ContainElements(
			"--vault", "v1",
			"--task", "Index Task",
			"--dir", "/vault/25 Tasks",
		))
	})

	ginkgo.It("reports an index outage as cannot-tell, not as no page", func() {
		run := func(_ context.Context, _ ...string) (string, int, error) {
			ginkgo.Fail("the script must not run when the index is unreadable")
			return "", 0, nil
		}
		index := stalledRowsIndex{err: pkg.ErrVaultAPIUnavailable}
		rows := stalledRowsForSession(
			ctx, run, index,
			[]pkg.Vault{{Name: "v1", Path: "/vault"}},
			"abcd1234-full-session-id",
			fleetSnapshotRow{StallCount: 2, TaskFile: "Index Task"},
		)
		gomega.Expect(rows).To(gomega.HaveLen(1))
		gomega.Expect(rows[0].Verdict).To(gomega.Equal("cannot-tell"))
		gomega.Expect(rows[0].Task).To(gomega.Equal("Index Task"))
	})

	ginkgo.It("skips a manager page the index resolves as a goal", func() {
		ran := false
		run := func(_ context.Context, _ ...string) (string, int, error) {
			ran = true
			return "restart\n", 0, nil
		}
		index := stalledRowsIndex{byKind: map[string][]pkg.VaultAPIRow{
			"goal": {{ID: "g1", Title: "Ship It", Path: "/vault/24 Goals/Ship It.md"}},
		}}
		rows := stalledRowsForSession(
			ctx, run, index,
			[]pkg.Vault{{Name: "v1", Path: "/vault"}},
			"abcd1234-full-session-id",
			fleetSnapshotRow{StallCount: 2, TaskFile: "Ship It"},
		)
		gomega.Expect(rows).To(gomega.BeEmpty())
		gomega.Expect(ran).To(gomega.BeFalse())
	})
})
