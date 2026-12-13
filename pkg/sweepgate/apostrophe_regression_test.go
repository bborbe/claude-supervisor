// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"context"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The regression row for the doubled-apostrophe class: the fixture task's `goals:`
// row is written the way vault-cli writes it, and the gate must still admit it
// under the apostrophe-named goal. Remove UnescapeApostrophes and this spec goes
// red — the task is admitted to no subject, which is the silent direction the
// class has taken twice before (Python 2026-11-02, #1226).
var _ = ginkgo.Describe("regression: doubled-apostrophe goals are admitted", func() {
	ginkgo.It("finds a task whose goals row uses YAML's doubled apostrophe", func() {
		cfg := Config{Vault: filepath.Join("..", "..", "testdata", "sweepgate", "apostrophe"), Pages: diskPages{filepath.Join("..", "..", "testdata", "sweepgate", "apostrophe")}}
		snapshot, err := NewVaultSnapshotter(cfg).Snapshot(
			context.Background(), "The Fleet's Deterministic Python Jobs")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())

		var found *Task
		for i := range snapshot.Tasks {
			if snapshot.Tasks[i].Name == "Apostrophe Goal Task" {
				found = &snapshot.Tasks[i]
			}
		}
		gomega.Expect(found).NotTo(gomega.BeNil(),
			"the doubled-apostrophe goals row admitted no task under its goal")
		gomega.Expect(found.Goals).
			To(gomega.ContainElement("The Fleet's Deterministic Python Jobs"))
	})
})
