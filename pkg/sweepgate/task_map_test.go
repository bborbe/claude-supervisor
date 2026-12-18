// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The typed-row builders are what the vault-api task source feeds
// (pkg/task_source_vaultapi.go): a list row goes through TaskFromRow, and a
// decoded record page through TaskFromPage. A key the index does not serve is
// not an error — it reads as the field's zero value.
var _ = ginkgo.Describe("TaskFromRow", func() {
	ginkgo.It("returns zero values for a row whose fields are absent", func() {
		task := TaskFromRow(TaskRow{Name: "Alpha"})

		gomega.Expect(task.Name).To(gomega.Equal("Alpha"))
		gomega.Expect(task.Status).To(gomega.BeEmpty())
		gomega.Expect(task.Phase).To(gomega.BeEmpty())
		gomega.Expect(task.Role).To(gomega.BeEmpty())
		gomega.Expect(task.Session).To(gomega.BeEmpty())
		gomega.Expect(task.SessionIDs).To(gomega.BeEmpty())
		gomega.Expect(task.Goals).To(gomega.BeEmpty())
		gomega.Expect(task.BlockedBy).To(gomega.BeEmpty())
		gomega.Expect(task.DeferDate).To(gomega.BeEmpty())
		gomega.Expect(task.DeclaredWait).To(gomega.BeEmpty())
		gomega.Expect(task.ProgressHash).To(gomega.BeEmpty())
		gomega.Expect(task.Met).To(gomega.BeEmpty())
		gomega.Expect(task.OperatorFlagged).To(gomega.BeFalse())
		gomega.Expect(task.BodyDerived).To(gomega.BeFalse())
		gomega.Expect(task.Mtime.IsZero()).To(gomega.BeTrue())
		// The spawn layer accepts only two modes, so an absent mode reads as the
		// fleet default rather than the Go zero string.
		gomega.Expect(task.Mode).To(gomega.Equal("interactive"))
	})
})

var _ = ginkgo.Describe("TaskFromPage", func() {
	ginkgo.It("returns zero values for a page whose frontmatter omits the keys", func() {
		task := TaskFromPage("Alpha", map[string]any{}, "", time.Time{})

		gomega.Expect(task.Name).To(gomega.Equal("Alpha"))
		gomega.Expect(task.Status).To(gomega.BeEmpty())
		gomega.Expect(task.Phase).To(gomega.BeEmpty())
		gomega.Expect(task.Role).To(gomega.BeEmpty())
		gomega.Expect(task.Session).To(gomega.BeEmpty())
		gomega.Expect(task.SessionIDs).To(gomega.BeEmpty())
		gomega.Expect(task.Goals).To(gomega.BeEmpty())
		gomega.Expect(task.BlockedBy).To(gomega.BeEmpty())
		gomega.Expect(task.DeferDate).To(gomega.BeEmpty())
		gomega.Expect(task.DeclaredWait).To(gomega.BeEmpty())
		gomega.Expect(task.OperatorFlagged).To(gomega.BeFalse())
		gomega.Expect(task.Mode).To(gomega.Equal("interactive"))
		// The body-derived fields are computed from the body, not the frontmatter:
		// an empty body hashes the empty Progress section and counts no boxes.
		gomega.Expect(task.ProgressHash).To(gomega.Equal(ProgressHash("")))
		gomega.Expect(task.Met).To(gomega.Equal("—"))
	})
})
