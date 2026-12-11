// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// sliceCStore serves one item, its answer POST and its delivery report. The expectations are
// the Python's own outputs for `permission_tier_refusal`, `answer_text_refusal`,
// `cmd_answer_permission` and `cmd_answer_content`.
func sliceCStore(
	item Item,
	claimMismatchOnce bool,
	delivery map[string]any,
) (*httptest.Server, *[]map[string]any) {
	posts := make([]map[string]any, 0, 2)
	reads := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention/i1":
			reads++
			current := item
			if reads > 1 {
				current.CanRelease = true
				current.InvocationID = "inv-1"
			}
			_ = json.NewEncoder(w).Encode(current)
		case r.Method == http.MethodPost && r.URL.Path == "/api/1.0/attention/i1/answer":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			posts = append(posts, body)
			if claimMismatchOnce && len(posts) == 1 {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"VALIDATION_ERROR",` +
					`"details":{"reason":"answer resolver does not match the live claim"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"answered_at":"2026-12-11T00:00:00Z","answered_by":"operator"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/1.0/attention/i1/attempt":
			_ = json.NewEncoder(w).Encode(delivery)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	return server, &posts
}

var _ = ginkgo.Describe("slice (c)", func() {
	ginkgo.BeforeEach(func() {
		gomega.Expect(os.Setenv("ATTENTION_DELIVERY_WAIT", "0.05")).To(gomega.Succeed())
	})
	ginkgo.AfterEach(func() {
		_ = os.Unsetenv("ATTENTION_DELIVERY_WAIT")
	})

	cfgFor := func(server *httptest.Server, stateDir string) Config {
		return Config{
			StoreURL:     server.URL,
			Timeout:      3 * time.Second,
			StateDir:     stateDir,
			PicksEnabled: true,
			Sleep:        func(time.Duration) {},
			ClaimWait:    time.Second,
			ClaimPoll:    time.Millisecond,
		}
	}

	permissionItem := Item{ItemID: "i1", AnswerMechanism: "permission", Payload: "Bash: git status"}
	contentItem := Item{ItemID: "i1", AnswerMechanism: "message", ProducerID: "p1"}

	ginkgo.Describe("PermissionTierRefusal", func() {
		entries := []permissiontier.AllowlistEntry{{Tool: "Bash", Prefix: "ls"}}

		ginkgo.It("never refuses the operator's own arm", func() {
			gomega.Expect(PermissionTierRefusal(
				Item{Payload: "Bash: cat ~/.netrc"}, "operator", entries)).To(gomega.BeEmpty())
		})

		ginkgo.It("reads a payload naming no tool as operator", func() {
			gomega.Expect(PermissionTierRefusal(Item{Payload: ""}, "manager", entries)).
				To(gomega.Equal("operator tier: payload names no tool"))
		})

		ginkgo.It("leaves a manager and an allowlist card answerable", func() {
			for _, payload := range []string{"Bash: git status", "Bash: ls"} {
				gomega.Expect(PermissionTierRefusal(
					Item{Payload: payload}, "manager", entries)).To(gomega.BeEmpty(), payload)
			}
		})

		ginkgo.It("refuses an operator-only form for a lower arm", func() {
			gomega.Expect(PermissionTierRefusal(
				Item{Payload: "Bash: cat ~/.netrc"}, "manager", entries)).
				To(gomega.Equal("operator tier: operator-only form: secret"))
		})
	})

	ginkgo.Describe("AnswerTextRefusal", func() {
		ginkgo.It("names the kill switch, the missing party and the gate answerer", func() {
			gomega.Expect(AnswerTextRefusal("operator", "operator", false)).
				To(gomega.Equal("--answer-text is disabled while PICK_ANSWERING_ENABLED is false"))
			gomega.Expect(AnswerTextRefusal("operator", "", true)).
				To(gomega.Equal("--answer-text needs an explicit --answerer operator|manager"))
			gomega.Expect(AnswerTextRefusal(GateAnswererArm, "operator", true)).
				To(gomega.Equal("the gate answerer answers only as --answerer manager — it is never the operator"))
		})

		ginkgo.It("allows an explicit party", func() {
			gomega.Expect(AnswerTextRefusal("operator", "operator", true)).To(gomega.BeEmpty())
			gomega.Expect(AnswerTextRefusal(GateAnswererArm, "manager", true)).To(gomega.BeEmpty())
		})
	})

	ginkgo.Describe("CmdAnswerPermission", func() {
		ginkgo.It("refuses a missing verdict", func() {
			server, _ := sliceCStore(permissionItem, false, nil)
			defer server.Close()
			var out bytes.Buffer
			code := CmdAnswerPermission(context.Background(), cfgFor(server, ""), permissionItem,
				"operator", "s1", "", "", &out)
			gomega.Expect(code).To(gomega.Equal(2))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("needs --decision"))
		})

		ginkgo.It("refuses an operator-tier card for a lower arm before any write", func() {
			operatorItem := Item{ItemID: "i1", AnswerMechanism: "permission", Payload: "Bash: cat ~/.netrc"}
			server, posts := sliceCStore(operatorItem, false, nil)
			defer server.Close()
			var out bytes.Buffer
			code := CmdAnswerPermission(context.Background(), cfgFor(server, ""), operatorItem,
				"manager", "s1", "allow", "", &out)
			gomega.Expect(code).To(gomega.Equal(2))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("operator tier"))
			gomega.Expect(*posts).To(gomega.BeEmpty())
		})

		ginkgo.It("re-reads the claim once and names the invocation on the repost", func() {
			server, posts := sliceCStore(permissionItem, true,
				map[string]any{"status": "delivered", "carrier": "claude-wrapper:board"})
			defer server.Close()
			var out bytes.Buffer
			code := CmdAnswerPermission(context.Background(), cfgFor(server, ""), permissionItem,
				"operator", "s1", "allow", "", &out)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(*posts).To(gomega.HaveLen(2))
			gomega.Expect((*posts)[0]).NotTo(gomega.HaveKey("invocation_id"))
			gomega.Expect((*posts)[1]["invocation_id"]).To(gomega.Equal("inv-1"))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("ANSWERED: i1"))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("RESOLVED_BY: invocation:inv-1"))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("DECISION: allow"))
		})

		ginkgo.It("reports a stored verdict with no observed delivery", func() {
			server, _ := sliceCStore(permissionItem, false, map[string]any{"status": "held", "carrier": "tier-manager"})
			defer server.Close()
			var out bytes.Buffer
			code := CmdAnswerPermission(context.Background(), cfgFor(server, ""), permissionItem,
				"operator", "s1", "allow", "", &out)
			gomega.Expect(code).To(gomega.Equal(ExitNotDelivered))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("RECORDED: i1"))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("NOT_DELIVERED: held by tier-manager"))
		})
	})

	ginkgo.Describe("CmdAnswerContent", func() {
		ginkgo.It("refuses without an explicit party", func() {
			server, posts := sliceCStore(contentItem, false, nil)
			defer server.Close()
			var out bytes.Buffer
			code := CmdAnswerContent(context.Background(), cfgFor(server, ""), contentItem,
				"operator", "s1", "hello", "", &out)
			gomega.Expect(code).To(gomega.Equal(2))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("needs an explicit --answerer"))
			gomega.Expect(*posts).To(gomega.BeEmpty())
		})

		ginkgo.It("refuses an operator answer from the gate answerer", func() {
			server, _ := sliceCStore(contentItem, false, nil)
			defer server.Close()
			var out bytes.Buffer
			code := CmdAnswerContent(context.Background(), cfgFor(server, ""), contentItem,
				GateAnswererArm, "s1", "hello", "operator", &out)
			gomega.Expect(code).To(gomega.Equal(2))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("gate answerer answers only as"))
		})

		ginkgo.It("posts the text with its party and reports delivery", func() {
			server, posts := sliceCStore(contentItem, false,
				map[string]any{"status": "delivered", "carrier": "claude-wrapper:board"})
			defer server.Close()
			var out bytes.Buffer
			code := CmdAnswerContent(context.Background(), cfgFor(server, ""), contentItem,
				"operator", "s1", "hello", "operator", &out)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(*posts).To(gomega.HaveLen(1))
			gomega.Expect((*posts)[0]["answer"]).To(gomega.Equal(map[string]any{
				"kind": "text", "value": "hello", "answerer": "operator",
			}))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("ANSWERED: i1"))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("ANSWER: hello"))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("DELIVERY: delivered by"))
		})

		ginkgo.It("reports a stored answer with no observed delivery", func() {
			server, _ := sliceCStore(contentItem, false, map[string]any{"status": "failed", "carrier": "x"})
			defer server.Close()
			var out bytes.Buffer
			code := CmdAnswerContent(context.Background(), cfgFor(server, ""), contentItem,
				"operator", "s1", "hello", "manager", &out)
			gomega.Expect(code).To(gomega.Equal(ExitNotDelivered))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("RECORDED: i1"))
			gomega.Expect(out.String()).To(gomega.ContainSubstring("NOT_DELIVERED: failed by x"))
		})
	})
})
