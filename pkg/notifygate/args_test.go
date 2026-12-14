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

var _ = ginkgo.Describe("the argument contract of notify-gate", func() {
	ginkgo.It("reads --layer and refuses a missing or unknown argument with argparse's text", func() {
		data, err := os.ReadFile(filepath.Join("testdata", "args.json"))
		gomega.Expect(err).To(gomega.BeNil())
		var fixture struct {
			ParseArgs []struct {
				Label   string   `json:"label"`
				Argv    []string `json:"argv"`
				Kind    string   `json:"kind"`
				Value   string   `json:"value"`
				Code    int      `json:"code"`
				Message string   `json:"message"`
			} `json:"parse_args"`
		}
		gomega.Expect(json.Unmarshal(data, &fixture)).To(gomega.Succeed())
		gomega.Expect(fixture.ParseArgs).NotTo(gomega.BeEmpty())

		for _, testCase := range fixture.ParseArgs {
			ginkgo.By("case " + testCase.Label)
			layer, err := notifygate.ParseArgs(context.Background(), testCase.Argv)
			if testCase.Kind == "ok" {
				gomega.Expect(err).To(gomega.BeNil())
				gomega.Expect(layer).To(gomega.Equal(testCase.Value))
				continue
			}
			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(err.Error()).To(gomega.Equal(testCase.Message))
			gomega.Expect(testCase.Code).To(gomega.Equal(2))
			gomega.Expect(strings.HasPrefix(err.Error(), notifygate.UsageLine)).To(gomega.BeTrue())
		}
	})
})
