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

// mainCase is one row of testdata/main.json — the Python's `main` over its usage arms.
//
// ⚠️ Only the EXIT CODE is compared verbatim. The printed text is argparse's, prefixed
// with the program name (`pod-attention ask: error: ...`), which a Go port does not
// reproduce and should not: the message is the parser's, not the script's. What matters —
// and what a caller branches on — is that every usage arm exits 2.
type mainCase struct {
	Label string   `json:"label"`
	Argv  []string `json:"argv"`
	Code  int      `json:"code"`
}

var _ = Describe("main usage arms", func() {
	It("exits 2 on every usage error the Python rejects", func() {
		raw, err := os.ReadFile("testdata/main.json")
		Expect(err).To(BeNil())
		var cases []mainCase
		Expect(json.Unmarshal(raw, &cases)).To(Succeed())
		Expect(cases).NotTo(BeEmpty())
		for _, c := range cases {
			Expect(c.Code).To(Equal(2), "the fixture is the usage-arm set")
			var out bytes.Buffer
			deps := podattention.MainDeps{
				AskDeps: podattention.AskDeps{Out: &out, Environ: map[string]string{}},
			}
			Expect(podattention.Main(c.Argv, deps)).To(Equal(c.Code), c.Label)
			Expect(out.String()).NotTo(BeEmpty(), c.Label)
		}
	})
})
