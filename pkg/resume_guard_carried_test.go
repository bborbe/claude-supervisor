// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("the terminal-resume guard's carried task", func() {
	carried := func() *CarriedTask {
		return &CarriedTask{
			Title:     "Some Task",
			Status:    "in_progress",
			SessionID: "s-1",
			Vault:     "private-personal",
		}
	}

	ginkgo.It("accepts a carried task naming the resumed session and task", func() {
		ref := carriedTaskRef(spawnAgentArgs{
			Resume:      "s-1",
			Task:        "Some Task",
			CarriedTask: carried(),
		})
		gomega.Expect(ref).NotTo(gomega.BeNil())
		gomega.Expect(ref.Title).To(gomega.Equal("Some Task"))
		gomega.Expect(ref.Status).To(gomega.Equal("in_progress"))
		gomega.Expect(ref.Vault).To(gomega.Equal("private-personal"))
	})

	ginkgo.It("rejects a carried task for a different session, task or with no status", func() {
		gomega.Expect(carriedTaskRef(spawnAgentArgs{
			Resume: "other-session", Task: "Some Task", CarriedTask: carried(),
		})).To(gomega.BeNil())
		gomega.Expect(carriedTaskRef(spawnAgentArgs{
			Resume: "s-1", Task: "Other Task", CarriedTask: carried(),
		})).To(gomega.BeNil())
		empty := carried()
		empty.Status = ""
		gomega.Expect(carriedTaskRef(spawnAgentArgs{
			Resume: "s-1", Task: "Some Task", CarriedTask: empty,
		})).To(gomega.BeNil())
		gomega.Expect(carriedTaskRef(spawnAgentArgs{Resume: "s-1"})).To(gomega.BeNil())
	})

	ginkgo.It("answers taskForResume from the carried task without a vault list", func() {
		server := &RosterToolServer{}
		ref, err := server.taskForResume(context.Background(), spawnAgentArgs{
			Resume:      "s-1",
			Task:        "Some Task",
			Vault:       "private-personal",
			CarriedTask: carried(),
		}, "")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(ref).NotTo(gomega.BeNil())
		gomega.Expect(ref.Status).To(gomega.Equal("in_progress"))
	})

	ginkgo.It("refuses a terminal carried task without reading the vault", func() {
		terminal := carried()
		terminal.Status = "completed"
		server := &RosterToolServer{}
		err := server.refuseTerminalResume(context.Background(), spawnAgentArgs{
			Resume:      "s-1",
			Task:        "Some Task",
			CarriedTask: terminal,
		}, "")
		gomega.Expect(stderrors.Is(err, ErrTaskTerminal)).To(gomega.BeTrue())
	})
})
