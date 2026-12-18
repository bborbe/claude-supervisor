// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reset_test

import (
	"encoding/json"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/goalsdeclaration"
	"github.com/bborbe/claude-supervisor/pkg/reset"
)

// parityFixture is the cross-language oracle shared with
// scripts/tests/test_manager_predispatch.py.
//
// ⚠️ **Why this file exists.** `reset.py` was deleted, and two Python tests in
// `test_manager_predispatch.py` imported it by path to assert that the gate's extractor and
// the caller's scan were one implementation. Deleting the script without repointing them
// turned a real cross-implementation check into a FileNotFoundError — and simply dropping
// the tests would have lost the assertion. So the Go implementation now produces the
// answers, this spec pins that the fixture still matches it, and the Python tests read the
// same file. Drift on either side fails; a fixture regenerated after a Go change is
// re-asserted against the Python on the next run.
type parityFixture struct {
	GoalsOf []struct {
		Label string   `json:"label"`
		Page  string   `json:"page"`
		Names []string `json:"names"`
	} `json:"goals_of"`
	MembersOf struct {
		Page    string   `json:"page"`
		Members []string `json:"members"`
	} `json:"members_of"`
}

func readParityFixture() parityFixture {
	raw, err := os.ReadFile("testdata/parity_manager_predispatch.json")
	Expect(err).To(BeNil())
	var f parityFixture
	Expect(json.Unmarshal(raw, &f)).To(BeNil())
	return f
}

// fixtureFrontmatter returns the frontmatter block a fixture page carries, the
// slice the shared goals normaliser reads. Test-only: production reset now reads
// `goals:` from the vault-api row projection, so the page extraction lives here.
func fixtureFrontmatter(page string) string {
	text := strings.ReplaceAll(page, "\r\n", "\n")
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	if at := strings.Index(text, "\n---"); at >= 0 {
		return text[:at]
	}
	return ""
}

var _ = Describe("parity fixture shared with manager-predispatch", func() {
	It("still matches the shared goals normaliser on every shape it captured", func() {
		f := readParityFixture()
		Expect(f.GoalsOf).NotTo(BeEmpty(), "the fixture must carry cases")
		for _, c := range f.GoalsOf {
			got := goalsdeclaration.GoalNames(fixtureFrontmatter(c.Page))
			Expect(got).To(Equal(c.Names), c.Label)
		}
	})

	It("still matches MembersOfText on the captured topic page", func() {
		f := readParityFixture()
		Expect(f.MembersOf.Page).NotTo(BeEmpty(), "the fixture must carry the page")
		Expect(reset.MembersOfText(f.MembersOf.Page)).To(Equal(f.MembersOf.Members))
	})
})
