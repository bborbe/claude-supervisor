// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hook_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/hook"
)

var _ = Describe("HandbackCapGuard", func() {
	guard := hook.NewHandbackCapGuard()
	var dir string

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		Expect(os.Setenv("HOOK_HANDBACK_CAP_DIR", dir)).To(Succeed())
		DeferCleanup(func() { _ = os.Unsetenv("HOOK_HANDBACK_CAP_DIR") })
	})

	input := func(agentType, agentID, message string) hook.Input {
		raw, err := json.Marshal(map[string]string{"message": message})
		Expect(err).NotTo(HaveOccurred())
		return hook.Input{
			HookEventName: hook.EventPreToolUse,
			ToolName:      "SubagentHandback",
			ToolInput:     raw,
			AgentType:     agentType,
			AgentID:       agentID,
		}
	}
	decide := func(agentType, agentID, message string) hook.Decision {
		in := input(agentType, agentID, message)
		if !guard.Applies(in) {
			return hook.Decision{}
		}
		return guard.Evaluate(in)
	}

	DescribeTable("refuses only an oversized hand-back from a capped agent",
		func(agentType string, size int, denied bool) {
			decision := decide(agentType, "agent-1", strings.Repeat("x", size))
			Expect(decision.Deny).To(Equal(denied))
		},
		Entry("1149 B from fleet-round", "supervisor:fleet-round", 1149, true),
		Entry("567 B from fleet-round", "supervisor:fleet-round", 567, false),
		Entry("exactly the cap", "supervisor:fleet-round", 1024, false),
		Entry("one byte over the cap", "supervisor:fleet-round", 1025, true),
		Entry("the bare name", "fleet-round", 1149, true),
		Entry("another capped agent", "supervisor:goal-drive", 1149, true),
		Entry("5 KB from another agent type", "general-purpose", 5120, false),
		Entry("a missing agent type", "", 5120, false),
		Entry("an unknown agent type", "Explore", 5120, false),
		Entry("another plugin's fleet-round is not ours", "other:fleet-round", 5120, false),
	)

	It("measures bytes, not characters", func() {
		// 600 two-byte characters are 1200 bytes: over the cap although only 600 characters.
		Expect(decide("supervisor:fleet-round", "agent-bytes", strings.Repeat("é", 600)).Deny).To(BeTrue())
		// 500 two-byte characters are 1000 bytes: under the cap.
		Expect(decide("supervisor:fleet-round", "agent-bytes-2", strings.Repeat("é", 500)).Deny).To(BeFalse())
	})

	It("names the size, the cap and what to do", func() {
		decision := decide("supervisor:fleet-round", "agent-reason", strings.Repeat("x", 1149))
		Expect(decision.Deny).To(BeTrue())
		Expect(decision.Reason).To(ContainSubstring("1149 bytes"))
		Expect(decision.Reason).To(ContainSubstring("1024 bytes"))
		Expect(decision.Reason).To(ContainSubstring("verdict lines only"))
		Expect(decision.Reason).To(ContainSubstring("payload file"))
	})

	It("refuses at most twice per agent run, then allows and logs it", func() {
		big := strings.Repeat("x", 1149)
		Expect(decide("supervisor:fleet-round", "agent-3", big).Deny).To(BeTrue())
		Expect(decide("supervisor:fleet-round", "agent-3", big).Deny).To(BeTrue())
		Expect(decide("supervisor:fleet-round", "agent-3", big).Deny).To(BeFalse())

		// A second run is counted on its own.
		Expect(decide("supervisor:fleet-round", "agent-4", big).Deny).To(BeTrue())

		entries, err := os.ReadDir(dir)
		Expect(err).NotTo(HaveOccurred())
		var allowed string
		for _, e := range entries {
			if e.Name() == "allowed.jsonl" {
				data, err := os.ReadFile(filepath.Join(dir, e.Name()))
				Expect(err).NotTo(HaveOccurred())
				allowed = string(data)
			}
		}
		Expect(allowed).To(ContainSubstring(`"agent_key":"agent-3"`))
		Expect(allowed).To(ContainSubstring(`"bytes":1149`))
		Expect(allowed).To(ContainSubstring(`"decision":"allowed-after-cap"`))
	})

	It("allows a missing or unreadable tool input", func() {
		Expect(guard.Evaluate(hook.Input{
			HookEventName: hook.EventPreToolUse, ToolName: "SubagentHandback",
			AgentType: "supervisor:fleet-round", AgentID: "agent-x",
		}).Deny).To(BeFalse())
		Expect(guard.Evaluate(hook.Input{
			HookEventName: hook.EventPreToolUse, ToolName: "SubagentHandback",
			ToolInput: json.RawMessage("{not json"), AgentType: "supervisor:fleet-round", AgentID: "agent-x",
		}).Deny).To(BeFalse())
	})

	It("applies only to a PreToolUse call of SubagentHandback", func() {
		big := strings.Repeat("x", 1149)
		post := input("supervisor:fleet-round", "agent-post", big)
		post.HookEventName = hook.EventPostToolUse
		Expect(guard.Applies(post)).To(BeFalse())
		other := input("supervisor:fleet-round", "agent-other", big)
		other.ToolName = "Bash"
		Expect(guard.Applies(other)).To(BeFalse())
	})

	It("is in the default registry", func() {
		Expect(hook.NewDefaultRegistry().Names()).To(ContainElement("handback-cap"))
	})

	It("denies through the default registry", func() {
		Expect(hook.NewDefaultRegistry().Evaluate(
			input("supervisor:fleet-round", "agent-default", strings.Repeat("x", 1149)),
		).Deny).To(BeTrue())
	})
})
