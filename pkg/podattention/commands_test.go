// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention_test

import (
	"bytes"
	"encoding/json"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/podattention"
)

// commandsDoc is testdata/commands.json — captured from the Python's own
// `resolved_session_id`, `_producer_or_refuse` and `_guard`, with `STORE`/`TOKEN` patched
// per case and the environment set per case.
type commandsDoc struct {
	ResolvedSessionID []struct {
		Label    string            `json:"label"`
		Environ  map[string]string `json:"environ"`
		Expected string            `json:"expected"`
	} `json:"resolved_session_id"`
	ProducerOrRefuse []struct {
		Label    string            `json:"label"`
		PID      string            `json:"pid"`
		Environ  map[string]string `json:"environ"`
		Expected struct {
			OK    bool   `json:"ok"`
			Value string `json:"value"`
			Out   string `json:"out"`
		} `json:"expected"`
	} `json:"producer_or_refuse"`
	Guard []struct {
		Label    string `json:"label"`
		Store    string `json:"store"`
		Token    string `json:"token"`
		Expected struct {
			OK    bool   `json:"ok"`
			Value bool   `json:"value"`
			Out   string `json:"out"`
		} `json:"expected"`
	} `json:"guard"`
}

func loadCommandsDoc() commandsDoc {
	raw, err := os.ReadFile("testdata/commands.json")
	Expect(err).To(BeNil())
	var doc commandsDoc
	Expect(json.Unmarshal(raw, &doc)).To(BeNil())
	return doc
}

var _ = Describe("pod-attention command helpers parity", func() {
	It("agrees on resolved_session_id", func() {
		cases := loadCommandsDoc().ResolvedSessionID
		Expect(cases).NotTo(BeEmpty())
		Expect(podattention.SessionIDEnv).To(Equal("CLAUDE_CODE_SESSION_ID"))
		for _, c := range cases {
			Expect(podattention.ResolvedSessionID(c.Environ)).To(Equal(c.Expected), c.Label)
		}
	})

	It("agrees on producer_or_refuse, including the refusal text", func() {
		cases := loadCommandsDoc().ProducerOrRefuse
		Expect(cases).NotTo(BeEmpty())
		for _, c := range cases {
			var out bytes.Buffer
			got := podattention.ProducerOrRefuse(c.PID, c.Environ, &out)
			Expect(got).To(Equal(c.Expected.Value), c.Label)
			Expect(out.String()).To(Equal(c.Expected.Out), c.Label)
		}
	})

	It("agrees on guard, including the refusal text", func() {
		cases := loadCommandsDoc().Guard
		Expect(cases).NotTo(BeEmpty())
		// The fixture must discriminate: both a refusal and a pass must appear.
		refusals, passes := 0, 0
		for _, c := range cases {
			if c.Expected.Value {
				refusals++
			} else {
				passes++
			}
		}
		Expect(refusals).To(BeNumerically(">=", 1))
		Expect(passes).To(BeNumerically(">=", 1))
		for _, c := range cases {
			var out bytes.Buffer
			got := podattention.Guard(podattention.StoreDeps{Store: c.Store, Token: c.Token}, &out)
			Expect(got).To(Equal(c.Expected.Value), c.Label)
			Expect(out.String()).To(Equal(c.Expected.Out), c.Label)
		}
	})
})
