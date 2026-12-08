// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"path/filepath"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// A permission timeout is the one denial a headless worker can act on: the park
// was escalated to the manager that owns it, so the deny has to say so. The
// pre-fix behaviour delivered a bare `denied by claude-wrapper` after the whole
// 15-minute wait, which reads as a verdict on the command rather than a request
// nobody answered — and the worker has no way to tell the difference.
var _ = ginkgo.Describe("scheduleTimeout", func() {
	ginkgo.It("delivers a deny whose message names the tool and the manager route", func() {
		ctx := context.Background()
		dir := ginkgo.GinkgoT().TempDir()
		now := libtime.NewCurrentDateTime()
		s := &supervisor{
			ctx:      ctx,
			now:      now,
			store:    NewSessionStore(filepath.Join(dir, "sessions")),
			sessions: map[string]*child{"s1": {}},
			pending:  NewPending(),
			policy: SupervisorPolicy{
				Decider: &PermissionDecider{
					Log: NewPermissionLog(filepath.Join(dir, "permissions.jsonl"), now),
					Now: now,
				},
				PermissionTimeout: 20 * time.Millisecond,
			},
		}
		question := Question{
			RequestID: "req-timeout-message",
			ToolName:  "Bash",
			Kind:      AnswerKindPermission,
		}
		s.pending.Register(question.RequestID, question)
		s.scheduleTimeout("s1", s.sessions["s1"], question)

		gomega.Eventually(func() Answer {
			pending, err := s.pending.Peek(question.RequestID)
			if err != nil || !pending.Answered {
				return Answer{}
			}
			return pending.Answer
		}, "3s", "10ms").Should(gomega.And(
			gomega.HaveField("Behavior", "deny"),
			gomega.HaveField("Message", gomega.And(
				gomega.ContainSubstring("Bash"),
				gomega.ContainSubstring("manager"),
			)),
		))
	})
})
