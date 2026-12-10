// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"os"
	"time"
	_ "time/tzdata"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Asserted against fixtures captured from `scripts/standdown-order.py` at
// claude-supervisor 77a383fe. Regenerate only via testdata/leafport/README.md.

type standdownOrderFixture struct {
	ParseInstant []struct {
		In  *string `json:"in"`
		Out *struct {
			ISO string `json:"iso"`
		} `json:"out"`
	} `json:"parse_instant"`
	IsStopped []struct {
		Case      string `json:"case"`
		Block     string `json:"block"`
		IsStopped bool   `json:"is_stopped"`
	} `json:"is_stopped"`
	LeafTests []struct {
		Test string `json:"test"`
		Fn   string `json:"fn"`
	} `json:"leaf_tests"`
}

func loadStanddownOrderFixture() standdownOrderFixture {
	raw, err := os.ReadFile("../testdata/leafport/standdown_order.json")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture standdownOrderFixture
	gomega.Expect(json.Unmarshal(raw, &fixture)).To(gomega.Succeed())
	return fixture
}

var _ = ginkgo.Describe("standdown order", func() {
	var (
		fixture  standdownOrderFixture
		previous *time.Location
		berlin   *time.Location
	)

	ginkgo.BeforeEach(func() {
		loaded, err := time.LoadLocation("Europe/Berlin")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		berlin = loaded
		previous = time.Local
		time.Local = berlin
		fixture = loadStanddownOrderFixture()
	})

	ginkgo.AfterEach(func() {
		time.Local = previous
	})

	ginkgo.It("parses every captured instant like the Python", func() {
		gomega.Expect(fixture.ParseInstant).NotTo(gomega.BeEmpty())
		for _, row := range fixture.ParseInstant {
			value := ""
			if row.In != nil {
				value = *row.In
			}
			parsed, ok := ParseInstant(value)
			if row.Out == nil {
				gomega.Expect(ok).To(gomega.BeFalse(), "input %q", value)
				continue
			}
			gomega.Expect(ok).To(gomega.BeTrue(), "input %q", value)
			gomega.Expect(parsed.Format(deferDisplayLayout)).To(gomega.Equal(row.Out.ISO), "input %q", value)
		}
	})

	ginkgo.It("keeps or opens the row exactly as the Python does", func() {
		gomega.Expect(fixture.IsStopped).NotTo(gomega.BeEmpty())
		for _, row := range fixture.IsStopped {
			block := row.Block
			gomega.Expect(IsStopped(&block)).To(gomega.Equal(row.IsStopped), "case %q", row.Case)
		}
	})
})

// The leaf-level coverage assertion. `test_standdown_order.py` has 23 test methods, but
// only the 14 in `ParseInstantTest` and `OrderingTest` exercise this package's functions;
// the other 9 drive the open-queue and keepalive readers, which are out of scope. Each
// fixture case records the Python test that motivates it, and this spec asserts the
// recorded name set equals that leaf-level set — so a case the fixture misses fails here
// instead of passing silently.
var _ = ginkgo.Describe("standdown order leaf-test coverage", func() {
	// Read from scripts/tests/test_standdown_order.py at the fixture's capture revision.
	expected := []string{
		"test_agent_set_flag_never_reopens_a_stop",
		"test_flag_after_stop_opens",
		"test_legacy_operator_flag_reopens",
		"test_no_stop_date_keeps_the_presence_skip",
		"test_not_stopped_is_never_skipped",
		"test_offset_and_z_and_naive_are_all_aware",
		"test_ordering_uses_the_raw_flag_instant_not_approved_at",
		"test_stop_after_flag_skips",
		"test_tie_opens",
		"test_unattributed_flag_never_reopens_a_stop",
		"test_unflagged_row_never_reopens_a_stop",
		"test_unparseable_flag_keeps_the_presence_skip",
		"test_unreadable_values_are_none_never_now",
		"test_z_is_utc_and_orders_against_an_offset",
	}

	ginkgo.It("covers every leaf-level Python test exactly", func() {
		fixture := loadStanddownOrderFixture()
		seen := map[string]bool{}
		for _, row := range fixture.LeafTests {
			seen[row.Test] = true
		}
		got := make([]string, 0, len(seen))
		for name := range seen {
			got = append(got, name)
		}
		gomega.Expect(got).To(gomega.ConsistOf(expected))
	})

	ginkgo.It("names a function for every recorded case", func() {
		fixture := loadStanddownOrderFixture()
		for _, row := range fixture.LeafTests {
			gomega.Expect(row.Fn).To(gomega.BeElementOf("parse_instant", "is_stopped"))
		}
	})
})
