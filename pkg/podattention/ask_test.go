// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/podattention"
)

// askCase is one row of testdata/cmd_ask.json — the Python's `cmd_ask` run against a
// stubbed `urlopen`, so the printed line and the exit code are the Python's own.
type askCase struct {
	Label string `json:"label"`
	Code  int    `json:"code"`
	Out   string `json:"out"`
}

func loadAskCases() []askCase {
	raw, err := os.ReadFile("testdata/cmd_ask.json")
	Expect(err).To(BeNil())
	var cases []askCase
	Expect(json.Unmarshal(raw, &cases)).To(BeNil())
	return cases
}

var _ = Describe("cmd_ask parity", func() {
	It("matches the Python's exit code and printed line on every arm", func() {
		cases := loadAskCases()
		Expect(cases).NotTo(BeEmpty())
		// The fixture must discriminate: a success, a refusal and a store failure.
		codes := map[int]bool{}
		for _, c := range cases {
			codes[c.Code] = true
		}
		Expect(codes[0]).To(BeTrue(), "a success arm")
		Expect(codes[1]).To(BeTrue(), "a store-failure arm")
		Expect(codes[2]).To(BeTrue(), "a refusal arm")

		now := func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }
		okDo := func(method, target string, headers map[string]string, body []byte, timeout float64) ([]byte, error) {
			return []byte(`{"item_id":"item-42"}`), nil
		}
		failDo := func(method, target string, headers map[string]string, body []byte, timeout float64) ([]byte, error) {
			return nil, &podattention.StoreError{Code: 400, Detail: `{"error":"bad producer_kind"}`}
		}
		for _, c := range cases {
			var out bytes.Buffer
			deps := podattention.AskDeps{
				StoreDeps: podattention.StoreDeps{
					Store: "http://127.0.0.1:8080", Timeout: 3, Do: okDo,
				},
				Environ: map[string]string{"CLAUDE_CODE_SESSION_ID": "s"},
				Now:     now, Out: &out,
			}
			args := podattention.AskArgs{ProducerID: "p1", DedupKey: "k", Payload: "hello", InterruptClass: "pick"}
			switch c.Label {
			case "remote-no-token":
				deps.StoreDeps.Store = "https://s.example.com"
			case "no-producer":
				args.ProducerID = ""
				deps.Environ = map[string]string{}
			case "empty-option":
				args.Option = []string{"a", " "}
			case "bad-recommend":
				args.Option = []string{"a"}
				args.Recommend = "z"
			case "bad-ttl":
				deps.AskTTLRaw = "0"
			case "past-expires":
				args.ExpiresAt = "2020-01-01T00:00:00Z"
			case "http-400":
				deps.StoreDeps.Do = failDo
			}
			Expect(podattention.CmdAsk(args, deps)).To(Equal(c.Code), c.Label)
			Expect(out.String()).To(Equal(c.Out), c.Label)
		}
	})

	It("renders a store error with its status and the store's own body", func() {
		err := &podattention.StoreError{Code: 400, Detail: `{"error":"bad producer_kind"}`}
		Expect(err.Error()).To(Equal(`store returned 400 for the push -- {"error":"bad producer_kind"}`))
		var typed *podattention.StoreError
		Expect(errors.As(error(err), &typed)).To(BeTrue(), "a caller must be able to recover the status")
		Expect(typed.Code).To(Equal(400))
	})
})
