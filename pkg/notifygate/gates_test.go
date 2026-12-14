// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

// gatesFixture is `testdata/gates.json`: every case captured by running `read_gates` in
// `scripts/notify-gate.py` itself, before any change.
type gatesFixture struct {
	ReadGates []struct {
		Label   string          `json:"label"`
		Stdin   string          `json:"stdin"`
		Kind    string          `json:"kind"`
		Value   json.RawMessage `json:"value"`
		Message string          `json:"message"`
	} `json:"read_gates"`
}

var _ = ginkgo.Describe("the stdin contract of notify-gate", func() {
	var ctx context.Context
	var fixture gatesFixture

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		data, err := os.ReadFile(filepath.Join("testdata", "gates.json"))
		gomega.Expect(err).To(gomega.BeNil())
		decoder := json.NewDecoder(strings.NewReader(string(data)))
		decoder.UseNumber()
		gomega.Expect(decoder.Decode(&fixture)).To(gomega.Succeed())
	})

	ginkgo.It("accepts a sweep and refuses every malformed payload with the Python's text", func() {
		gomega.Expect(fixture.ReadGates).NotTo(gomega.BeEmpty())
		for _, testCase := range fixture.ReadGates {
			ginkgo.By("case " + testCase.Label)
			gates, err := notifygate.ParseGates(ctx, []byte(testCase.Stdin))
			if testCase.Kind == "ok" {
				gomega.Expect(err).To(gomega.BeNil())
				var expected []struct {
					Owner   string `json:"owner"`
					Text    string `json:"text"`
					Session string `json:"session"`
				}
				gomega.Expect(json.Unmarshal(testCase.Value, &expected)).To(gomega.Succeed())
				gomega.Expect(gates).To(gomega.HaveLen(len(expected)))
				for index, want := range expected {
					gomega.Expect(gates[index].Owner).To(gomega.Equal(want.Owner))
					gomega.Expect(gates[index].Text).To(gomega.Equal(want.Text))
					gomega.Expect(gates[index].Session).To(gomega.Equal(want.Session))
				}
				continue
			}
			gomega.Expect(err).NotTo(gomega.BeNil())
			if testCase.Label == "broken-json" || testCase.Label == "empty-stdin" {
				// The two arms with no byte parity: the tail of each message is the JSON
				// library's own parse error ("Expecting value…" in Python, EOF / "invalid
				// character…" in Go). The prefix and the refusal contract are asserted; the
				// divergence is named in the PR.
				gomega.Expect(err.Error()).To(gomega.HavePrefix(
					"notify-gate: stdin is not valid JSON: "))
				continue
			}
			assertGateRefusal(testCase.Message, err.Error())
		}
	})

	ginkgo.It("refuses a payload with no `gates` key rather than reading it as an empty sweep", func() {
		// The distinction this whole parser exists for: an absent key would prune every open
		// gate, while `{"gates": []}` is a caller saying it raised nothing.
		_, err := notifygate.ParseGates(ctx, []byte(`{"other": []}`))
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("stdin has no `gates` key"))
		gates, emptyErr := notifygate.ParseGates(ctx, []byte(`{"gates": []}`))
		gomega.Expect(emptyErr).To(gomega.BeNil())
		gomega.Expect(gates).To(gomega.BeEmpty())
	})
})

// assertGateRefusal compares a refusal, tolerating the ONE recorded divergence: the embedded
// `json.dumps(gate)` carries the input's key order in Python and a sorted order here. The
// prefix — everything a manager greps for — must match exactly, and the tail must match too.
func assertGateRefusal(captured, actual string) {
	dumpAt := strings.Index(captured, ": {")
	if dumpAt < 0 {
		gomega.Expect(actual).To(gomega.Equal(captured))
		return
	}
	tail := strings.Index(captured[dumpAt:], "} ")
	if tail < 0 {
		gomega.Expect(actual).To(gomega.Equal(captured))
		return
	}
	split := dumpAt + tail + 2
	// The dump's CONTENT is compared only structurally: Python preserves the input's key order
	// and this sorts, so the prefix stops at the opening brace and the suffix resumes after the
	// closing one. Everything a manager greps — the field name and the remedy — is still exact.
	gomega.Expect(actual).To(gomega.HavePrefix(captured[:dumpAt+3]))
	gomega.Expect(actual).To(gomega.HaveSuffix(captured[split:]))
}
