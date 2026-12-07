// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The delivery path is where the recorded-but-not-delivered failure lived, so
// these specs assert the payload the CHILD receives, not that a call returned.
var _ = ginkgo.Describe("question verdict", func() {
	params := json.RawMessage(`{"name":"permission_prompt","arguments":{
		"tool_name":"AskUserQuestion",
		"tool_use_id":"tu-1",
		"input":{"questions":[{"question":"Which nonce?","header":"Nonce",
			"options":[{"label":"QUESTION-NONCE-9T2K","description":"the nonce"}],
			"multiSelect":false}]}}}`)

	ginkgo.It("echoes the original questions back beside the answers", func() {
		// updatedInput must satisfy the tool's own input schema, so `questions`
		// is required. Returning answers alone makes the child reject the answer
		// with `The required parameter "questions" is missing`.
		verdict := questionVerdict(params, map[string]string{"Which nonce?": "QUESTION-NONCE-9T2K"})

		var decoded struct {
			Behavior     string         `json:"behavior"`
			UpdatedInput map[string]any `json:"updatedInput"`
		}
		gomega.Expect(json.Unmarshal([]byte(verdict), &decoded)).To(gomega.Succeed())
		gomega.Expect(decoded.Behavior).To(gomega.Equal("allow"))
		gomega.Expect(decoded.UpdatedInput).To(gomega.HaveKey("questions"))
		gomega.Expect(decoded.UpdatedInput).To(gomega.HaveKey("answers"))
		gomega.Expect(decoded.UpdatedInput["answers"]).
			To(gomega.Equal(map[string]any{"Which nonce?": "QUESTION-NONCE-9T2K"}))
	})

	ginkgo.It("refuses rather than answering unreadably", func() {
		verdict := questionVerdict(json.RawMessage(`not json`), map[string]string{"q": "a"})

		var decoded struct {
			Behavior string `json:"behavior"`
		}
		gomega.Expect(json.Unmarshal([]byte(verdict), &decoded)).To(gomega.Succeed())
		gomega.Expect(decoded.Behavior).To(gomega.Equal("deny"))
	})

	ginkgo.It("reads the tool name out of a permission-prompt call", func() {
		gomega.Expect(toolNameOf(params)).To(gomega.Equal("AskUserQuestion"))
		gomega.Expect(toolNameOf(json.RawMessage(`nope`))).To(gomega.BeEmpty())
	})

	ginkgo.It("routes each answer kind to its own verdict", func() {
		server := &MCPServer{}

		question := server.verdictForAnswer(
			pollResult{Kind: string(AnswerKindQuestion), Answers: map[string]string{"q": "a"}},
			params,
		)
		gomega.Expect(question).To(gomega.ContainSubstring(`"updatedInput"`))

		permission := server.verdictForAnswer(
			pollResult{Kind: string(AnswerKindPermission), Behavior: "deny"},
			params,
		)
		gomega.Expect(permission).To(gomega.Equal(`{"behavior":"deny","message":"denied by claude-wrapper"}`))
	})

	ginkgo.It("grants only an explicit allow and denies every other behavior", func() {
		gomega.Expect(verdictForMessage("allow", "")).To(gomega.Equal(`{"behavior":"allow"}`))
		for _, behavior := range []string{"", "maybe", "deny"} {
			verdict := verdictForMessage(behavior, "")
			gomega.Expect(verdict).To(gomega.ContainSubstring(`"behavior":"deny"`))
		}
	})

	// The two exits below are the fail-open this suite exists to pin: a
	// permission prompt that reached no answer must be DENIED. Before the fix
	// both returned `{"behavior":"allow"}` and the child proceeded unapproved.
	permissionParams := json.RawMessage(`{"name":"permission_prompt","arguments":{
		"tool_name":"Write",
		"tool_use_id":"tu-2",
		"input":{"file_path":"/tmp/inert-marker.txt"}}}`)

	decodeVerdict := func(verdict string) (string, string) {
		var decoded struct {
			Behavior string `json:"behavior"`
			Message  string `json:"message"`
		}
		gomega.Expect(json.Unmarshal([]byte(verdict), &decoded)).To(gomega.Succeed())
		return decoded.Behavior, decoded.Message
	}

	ginkgo.It("denies a permission prompt when it cannot register at all", func() {
		// No wrapper URL and no session id is the registration-failure exit: the
		// tool has nowhere to report, so nothing can ever answer it.
		server := &MCPServer{Now: libtime.NewCurrentDateTime(), Hold: 50 * time.Millisecond}

		behavior, message := decodeVerdict(server.decide(context.Background(), permissionParams))
		gomega.Expect(behavior).To(gomega.Equal("deny"))
		gomega.Expect(message).To(gomega.ContainSubstring("not answered"))
	})

	ginkgo.It("denies a permission prompt when its hold expires unanswered", func() {
		wrapper := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodPost {
				resp.WriteHeader(http.StatusOK)
				return
			}
			_, _ = resp.Write([]byte(`{"answered":false}`))
		}))
		defer wrapper.Close()

		server := &MCPServer{
			Now:        libtime.NewCurrentDateTime(),
			WrapperURL: wrapper.URL,
			SessionID:  "s1",
			Hold:       100 * time.Millisecond,
		}

		behavior, message := decodeVerdict(server.decide(context.Background(), permissionParams))
		gomega.Expect(behavior).To(gomega.Equal("deny"))
		gomega.Expect(message).To(gomega.ContainSubstring("not answered"))
	})

	ginkgo.It("denies a permission prompt when the wrapper rejects the registration", func() {
		// A 4xx is not a restart: the tool must not retry it, and the exit is a
		// denial. This exercises a real rejected registration, not only the
		// missing-configuration guard above.
		wrapper := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
			resp.WriteHeader(http.StatusBadRequest)
		}))
		defer wrapper.Close()

		server := &MCPServer{
			Now:        libtime.NewCurrentDateTime(),
			WrapperURL: wrapper.URL,
			SessionID:  "s1",
			Hold:       time.Second,
		}

		behavior, message := decodeVerdict(server.decide(context.Background(), permissionParams))
		gomega.Expect(behavior).To(gomega.Equal("deny"))
		gomega.Expect(message).To(gomega.ContainSubstring("not answered"))
	})
})
