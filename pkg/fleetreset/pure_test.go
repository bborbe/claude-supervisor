// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset_test

import (
	"encoding/json"
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

type doc struct {
	LinkKeys []string `json:"link_keys"`
}

func loadDoc() doc {
	raw, err := os.ReadFile("testdata/frontmatter.json")
	Expect(err).To(BeNil())
	var d doc
	Expect(json.Unmarshal(raw, &d)).To(BeNil())
	return d
}

func TestFleetReset(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "fleet reset")
}

var _ = Describe("fleet-reset link keys", func() {
	It("carries the Python's link keys", func() {
		Expect(fleetreset.LinkKeys).To(Equal(loadDoc().LinkKeys))
	})
})
