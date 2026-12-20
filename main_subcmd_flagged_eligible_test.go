// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("flagged-eligible --batch", func() {
	ginkgo.It("answers eligible with an empty reason", func() {
		in := strings.NewReader(
			`{"block":"flag: true\nstatus: in_progress","kind":"goal","now":"2026-12-19T12:00:00+01:00"}` + "\n")
		var out, errOut bytes.Buffer
		code := runFlaggedEligible([]string{"--batch"}, in, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(strings.TrimSpace(out.String())).To(gomega.Equal(`{"reason":""}`))
	})
	ginkgo.It("answers ineligible with the gate reason", func() {
		in := strings.NewReader(`{"block":"status: in_progress","kind":"goal"}` + "\n")
		var out, errOut bytes.Buffer
		code := runFlaggedEligible([]string{"--batch"}, in, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(strings.TrimSpace(out.String())).To(gomega.ContainSubstring(`"not flagged"`))
	})
})
