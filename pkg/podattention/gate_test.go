// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/podattention"
)

// gateCase is one row of testdata/cmd_gate.json — the Python's `cmd_gate` run with a
// stubbed `urlopen`, an injected clock and an injected sleep, so the printed line, the
// exit code and the number of polls are the Python's own.
type gateCase struct {
	Label  string    `json:"label"`
	Code   int       `json:"code"`
	Out    string    `json:"out"`
	Sleeps []float64 `json:"sleeps"`
}

func loadGateCases() []gateCase {
	raw, err := os.ReadFile("testdata/cmd_gate.json")
	Expect(err).To(BeNil())
	var cases []gateCase
	Expect(json.Unmarshal(raw, &cases)).To(BeNil())
	return cases
}

var _ = Describe("cmd_gate parity", func() {
	It("matches the Python's exit code and printed line on every arm", func() {
		cases := loadGateCases()
		Expect(cases).NotTo(BeEmpty())
		codes := map[int]bool{}
		for _, c := range cases {
			codes[c.Code] = true
		}
		Expect(codes[0]).To(BeTrue(), "a decided arm")
		Expect(codes[1]).To(BeTrue(), "a no-decision arm")
		Expect(codes[2]).To(BeTrue(), "a refusal arm")

		allowed := map[string]any{"state": "answered", "decision": "allow", "resolved_by": "arm-1"}
		now := func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }

		for _, c := range cases {
			var out bytes.Buffer
			clock := 0.0
			polls := []any{allowed}
			do := func(method, target string, headers map[string]string, body []byte, timeout float64) ([]byte, error) {
				if method == "POST" {
					if c.Label == "post-400" {
						return nil, &podattention.StoreError{Code: 400, Detail: `{"error":"bad"}`}
					}
					return []byte(`{"item_id":"item-1"}`), nil
				}
				if len(polls) == 0 {
					return nil, &podattention.StoreError{Code: 404, Detail: "no such item"}
				}
				next := polls[0]
				polls = polls[1:]
				return json.Marshal(next)
			}
			deps := podattention.GateDeps{
				StoreDeps: podattention.StoreDeps{Store: "http://127.0.0.1:8080", Timeout: 3, Do: do},
				Environ:   map[string]string{"CLAUDE_CODE_SESSION_ID": "s"},
				Now:       now,
				Clock:     func() float64 { return clock },
				Sleep:     func(seconds float64) { clock += seconds },
				Out:       &out,
			}
			args := podattention.GateArgs{ProducerID: "p1", DedupKey: "k", Payload: "hello",
				Timeout: 30, Interval: 5}
			switch c.Label {
			case "open-then-timeout":
				args.Timeout, args.Interval = 10, 5
				polls = []any{map[string]any{"state": "open"}, map[string]any{"state": "open"},
					map[string]any{"state": "open"}}
			case "404-then-timeout":
				args.Timeout, args.Interval = 5, 5
				polls = nil
			case "unreachable-then-timeout":
				// ⚠️ Skipped for the verbatim comparison: the reason embeds the transport's
				// own error text (`<urlopen error boom>` in Python), which no Go error
				// reproduces. The prefix is asserted instead.
				args.Timeout, args.Interval = 5, 5
				do = func(method, target string, headers map[string]string, body []byte, timeout float64) ([]byte, error) {
					if method == "POST" {
						return []byte(`{"item_id":"item-1"}`), nil
					}
					return nil, errUnreachable{}
				}
				deps.StoreDeps.Do = do
			case "post-400":
				// handled by do above
			case "remote-no-token":
				deps.StoreDeps.Store = "https://s.example.com"
			case "no-producer":
				args.ProducerID = ""
				deps.Environ = map[string]string{}
			case "past-expires":
				args.ExpiresAt = "2020-01-01T00:00:00Z"
			}
			Expect(podattention.CmdGate(args, deps)).To(Equal(c.Code), c.Label)
			if c.Label == "unreachable-then-timeout" {
				Expect(strings.HasPrefix(out.String(), "ITEM_ID: item-1\nNO_DECISION: store unreachable (")).
					To(BeTrue(), c.Label)
				continue
			}
			Expect(out.String()).To(Equal(c.Out), c.Label)
			Expect(clock).To(Equal(sumSleeps(c.Sleeps)), c.Label)
		}
	})
})

// errUnreachable stands in for a transport failure.
type errUnreachable struct{}

func (errUnreachable) Error() string { return "boom" }

// sumSleeps is the wall-clock the Python's injected sleep advanced.
func sumSleeps(sleeps []float64) float64 {
	total := 0.0
	for _, s := range sleeps {
		total += s
	}
	return total
}
