// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
	"github.com/bborbe/claude-supervisor/pkg/decisionresolve"
)

// explodingDecisionClient fails the test if the wide-reach resolver is called:
// an option-less card asks nothing, so the Python short-circuits before it.
type explodingDecisionClient struct{}

func (explodingDecisionClient) TaskRows(context.Context, string) ([]decisionresolve.TaskRow, error) {
	panic("resolver must not be called for an option-less card")
}

func (explodingDecisionClient) TaskBody(context.Context, string, string) (string, error) {
	panic("resolver must not be called for an option-less card")
}

func (explodingDecisionClient) Decisions(
	context.Context, string,
) ([]decisionresolve.DecisionRecord, error) {
	panic("resolver must not be called for an option-less card")
}

var _ = ginkgo.Describe("PostQuestion", func() {
	ginkgo.It("posts the body and returns the decoded item", func() {
		var gotBody map[string]any
		var gotAuth, gotContentType string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotContentType = r.Header.Get("Content-Type")
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"item_id":"abc123"}`))
		}))
		defer server.Close()
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", server.URL)
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TOKEN", "tok")
		item, err := attentionaskpost.PostQuestion(context.Background(), attentionaskpost.PostQuestionBody{
			ProducerID:      "prod-1",
			ProducerKind:    "session",
			LivenessRef:     "owner:sid-1",
			DedupKey:        "dedup-1",
			InterruptClass:  "question",
			Payload:         "ask",
			AnswerMechanism: "message",
			OperatorOnly:    true,
			Options:         []attentionaskpost.Option{{Label: "yes", Recommended: true}},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(item["item_id"]).To(gomega.Equal("abc123"))
		gomega.Expect(gotAuth).To(gomega.Equal("Bearer tok"))
		gomega.Expect(gotContentType).To(gomega.Equal("application/json"))
		gomega.Expect(gotBody["producer_id"]).To(gomega.Equal("prod-1"))
		gomega.Expect(gotBody["operator_only"]).To(gomega.Equal(true))
		options := gotBody["options"].([]any)
		gomega.Expect(options).To(gomega.HaveLen(1))
		gomega.Expect(options[0].(map[string]any)["label"]).To(gomega.Equal("yes"))
	})

	ginkgo.It("returns a StoreHTTPError on a non-2xx reply", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("bad body"))
		}))
		defer server.Close()
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", server.URL)
		_, err := attentionaskpost.PostQuestion(context.Background(), attentionaskpost.PostQuestionBody{ProducerID: "p"})
		gomega.Expect(err).To(gomega.HaveOccurred())
		httpErr, ok := attentionaskpost.AsStoreHTTPError(err)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(httpErr.Code).To(gomega.Equal(400))
		gomega.Expect(httpErr.Body).To(gomega.Equal("bad body"))
	})
})

var _ = ginkgo.Describe("CmdPost refusals", func() {
	ginkgo.It("refuses a post with no producer and no session", func() {
		var buf bytes.Buffer
		rc := attentionaskpost.CmdPost(context.Background(), attentionaskpost.PostArgs{Payload: "p"}, &buf)
		gomega.Expect(rc).To(gomega.Equal(2))
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("REFUSED: no --producer-id"))
	})

	ginkgo.It("refuses an ack with options", func() {
		var buf bytes.Buffer
		rc := attentionaskpost.CmdPost(context.Background(), attentionaskpost.PostArgs{
			ProducerID: "prod-1", Payload: "p", Mechanism: "ack", Option: []string{"yes"},
		}, &buf)
		gomega.Expect(rc).To(gomega.Equal(2))
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("--mechanism ack asks nothing"))
	})

	ginkgo.It("refuses a pane-ask payload", func() {
		var buf bytes.Buffer
		rc := attentionaskpost.CmdPost(context.Background(), attentionaskpost.PostArgs{
			ProducerID: "prod-1", Payload: "please type something into pane 42",
		}, &buf)
		gomega.Expect(rc).To(gomega.Equal(2))
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("REFUSED: this card asks the operator to type into pane 42"))
	})
})

var _ = ginkgo.Describe("orchestration parity fixtures", func() {
	ginkgo.It("replays the captured refusal and store-failure exits", func() {
		raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "attentionaskpost", "orchestration", "fixtures.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []struct {
			Name   string `json:"name"`
			Exit   int    `json:"exit"`
			Stdout string `json:"stdout"`
		}
		gomega.Expect(json.Unmarshal(raw, &cases)).To(gomega.Succeed())
		byName := map[string]struct {
			Exit   int
			Stdout string
		}{}
		for _, c := range cases {
			byName[c.Name] = struct {
				Exit   int
				Stdout string
			}{c.Exit, c.Stdout}
		}
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", "http://127.0.0.1:9")
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TIMEOUT", "1")
		ginkgo.GinkgoT().Setenv("OBSIDIAN_DIR", ginkgo.GinkgoT().TempDir())

		run := func(name string, args attentionaskpost.PostArgs) string {
			var buf bytes.Buffer
			rc := attentionaskpost.CmdPost(context.Background(), args, &buf)
			gomega.Expect(rc).To(gomega.Equal(byName[name].Exit), name)
			return buf.String()
		}
		base := attentionaskpost.PostArgs{ProducerID: "fx-producer", DedupKey: "fx-k", Payload: "p"}
		ack := base
		ack.Mechanism = "ack"
		ack.Option = []string{"yes"}
		gomega.Expect(run("ack-with-option", ack)).
			To(gomega.ContainSubstring("REFUSED: --mechanism ack asks nothing"))
		empty := base
		empty.Option = []string{""}
		gomega.Expect(run("empty-option-label", empty)).
			To(gomega.ContainSubstring("REFUSED: --option must not be empty"))
		recommend := base
		recommend.Option = []string{"a"}
		recommend.Recommend = "b"
		gomega.Expect(run("recommend-not-in-options", recommend)).
			To(gomega.ContainSubstring("REFUSED: --recommend 'b' is not one of the --option labels"))
		unreachable := base
		unreachable.Mechanism = "ack"
		gomega.Expect(run("store-unreachable-ack", unreachable)).
			To(gomega.ContainSubstring("FAILED: attention store unreachable at http://127.0.0.1:9"))
		gomega.Expect(byName["store-unreachable-ack"].Stdout).To(gomega.ContainSubstring("FAILED: attention store unreachable"))
	})
})

var _ = ginkgo.Describe("CmdPost wide-reach short-circuit", func() {
	ginkgo.It("does not call the decision resolver for an option-less card", func() {
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", "http://127.0.0.1:9")
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_TIMEOUT", "1")
		ginkgo.GinkgoT().Setenv("CLAUDE_SESSIONS_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("OBSIDIAN_DIR", ginkgo.GinkgoT().TempDir())
		var buf bytes.Buffer
		rc := attentionaskpost.CmdPost(context.Background(), attentionaskpost.PostArgs{
			ProducerID: "fx-producer", DedupKey: "fx-k", Payload: "p", Mechanism: "ack",
			DecisionClient: explodingDecisionClient{},
		}, &buf)
		gomega.Expect(rc).To(gomega.Equal(1))
		gomega.Expect(buf.String()).To(gomega.ContainSubstring("FAILED: attention store unreachable"))
	})
})

var _ = ginkgo.Describe("ManagerFirstInputs", func() {
	ginkgo.It("accepts a non-worker poster as not-a-worker", func() {
		ginkgo.GinkgoT().Setenv("CLAUDE_SESSIONS_DIR", ginkgo.GinkgoT().TempDir())
		accept, reason, _, _, _ := attentionaskpost.ManagerFirstInputs(
			context.Background(), "prod-1", "dedup-1", "", false, false, time.Now())
		gomega.Expect(accept).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal("not-a-worker"))
	})
})
