// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closergatelint_test

import (
	"bufio"
	"encoding/json"
	"os"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/closergatelint"
)

// ownerNamedGoldenPath is the parity golden captured from
// `closer-gate-lint.py`'s own `owner_named(body, text)` via
// `scripts/tests/testdata/closer-gate-lint-owner-named/capture.py`. The Python
// is the live predicate, so the two must not disagree about a single row.
const ownerNamedGoldenPath = "../../scripts/tests/testdata/closer-gate-lint-owner-named/golden.jsonl"

type ownerNamedRow struct {
	Fixture    string `json:"fixture"`
	Body       string `json:"body"`
	Text       string `json:"text"`
	OwnerNamed bool   `json:"owner_named"`
}

var _ = ginkgo.Describe("OwnerNamed", func() {
	ginkgo.It("answers exactly what the Python predicate answered for every fixture row", func() {
		handle, err := os.Open(ownerNamedGoldenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer handle.Close()

		var rows []ownerNamedRow
		scanner := bufio.NewScanner(handle)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			var row ownerNamedRow
			gomega.Expect(json.Unmarshal(scanner.Bytes(), &row)).To(gomega.Succeed())
			rows = append(rows, row)
		}
		gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).NotTo(gomega.BeEmpty(), "the golden must not be empty")

		// Every required row class must appear, or a matcher could pass by
		// answering false everywhere or true everywhere.
		seen := map[string]bool{}
		for _, row := range rows {
			seen[row.Fixture] = true
			gomega.Expect(closergatelint.OwnerNamed(row.Body, row.Text)).To(
				gomega.Equal(row.OwnerNamed), "fixture %s", row.Fixture)
		}
		for _, name := range []string{
			"body-card-id", "body-operator-verb", "ends-text-match",
			"ends-only-owner", "not-named", "empty-body",
		} {
			gomega.Expect(seen).To(gomega.HaveKey(name),
				"the golden must cover fixture %q", name)
		}
	})
})
