// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package workerquestion_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/workerquestion"
)

func TestWorkerQuestion(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "worker-question-router helpers")
}

var _ = ginkgo.Describe("the worker-question helpers", func() {
	ginkgo.It("accepts and refuses session ids the way the Python did", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "helpers.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			ValidSessionID []struct {
				In  string `json:"in"`
				Out bool   `json:"out"`
			} `json:"valid_session_id"`
			DedupKeyWithNonce []struct {
				Label     string `json:"label"`
				Session   string `json:"session"`
				Question  string `json:"question"`
				ToolUseID string `json:"tool_use_id"`
				Out       string `json:"out"`
			} `json:"dedup_key_with_nonce"`
			Pinned struct {
				Epoch int64  `json:"epoch"`
				Out   string `json:"out"`
			} `json:"dedup_key_no_nonce_pinned"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.Succeed())

		for _, testCase := range fixture.ValidSessionID {
			gomega.Expect(workerquestion.ValidSessionID(testCase.In)).To(gomega.Equal(testCase.Out), testCase.In)
		}
		for _, testCase := range fixture.DedupKeyWithNonce {
			// The two arms whose tool_use_id trims empty were captured against the REAL clock, so
			// their expected value embeds the 5-minute bucket at capture time and cannot be
			// replayed with a fixed one — the pinned arm below covers that path instead.
			if testCase.Label == "no-tool-use" || testCase.Label == "blank-tool-use" {
				continue
			}
			gomega.Expect(workerquestion.DedupKey(testCase.Session, testCase.Question, testCase.ToolUseID, time.Unix(0, 0))).
				To(gomega.Equal(testCase.Out), testCase.Label)
		}
		// A whitespace-only tool_use_id must fall back to the bucket exactly as an absent one does.
		at := time.Unix(fixture.Pinned.Epoch, 0)
		gomega.Expect(workerquestion.DedupKey("sid-1", "what now?", "   ", at)).
			To(gomega.Equal(workerquestion.DedupKey("sid-1", "what now?", "", at)))
		// The no-nonce arm embeds a 5-minute bucket; pin the clock to the captured epoch.
		gomega.Expect(workerquestion.DedupKey("sid-1", "what now?", "", time.Unix(fixture.Pinned.Epoch, 0))).
			To(gomega.Equal(fixture.Pinned.Out))
	})
})
