// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// These assertions run against fixtures captured from `scripts/defer-date.py` at
// claude-supervisor 77a383fe — never against this package's own output, which would
// make the comparison self-referential. Regenerate only via testdata/leafport/README.md.

type deferFixture struct {
	ParseDeferDate []struct {
		In       *string `json:"in"`
		DateTime *struct {
			ISO string `json:"iso"`
		} `json:"datetime"`
		Reason *string `json:"reason"`
	} `json:"parse_defer_date"`
	DeferState []struct {
		In     *string         `json:"in"`
		Now    string          `json:"now"`
		State  string          `json:"state"`
		Detail json.RawMessage `json:"detail"`
	} `json:"defer_state"`
	Display []struct {
		In  *string `json:"in"`
		Out string  `json:"out"`
	} `json:"display"`
	AsNow []struct {
		In  string `json:"in"`
		Out *struct {
			ISO string `json:"iso"`
		} `json:"out"`
		Error *string `json:"error"`
	} `json:"as_now"`
	LeafTests []struct {
		Test string `json:"test"`
		Fn   string `json:"fn"`
	} `json:"leaf_tests"`
}

func loadDeferFixture() deferFixture {
	raw, err := os.ReadFile("../testdata/leafport/defer_date.json")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var fixture deferFixture
	gomega.Expect(json.Unmarshal(raw, &fixture)).To(gomega.Succeed())
	return fixture
}

func deferString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

var _ = ginkgo.Describe("defer date", func() {
	var (
		fixture  deferFixture
		previous *time.Location
		berlin   *time.Location
	)

	ginkgo.BeforeEach(func() {
		// The fixtures were captured in Europe/Berlin: a date-only defer resolves to
		// LOCAL midnight, so the zone is part of the oracle, not an ambient detail.
		loaded, err := time.LoadLocation("Europe/Berlin")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		berlin = loaded
		previous = time.Local
		time.Local = berlin
		fixture = loadDeferFixture()
	})

	ginkgo.AfterEach(func() {
		time.Local = previous
	})

	ginkgo.Describe("ParseDeferDate", func() {
		ginkgo.It("matches the Python for every captured input", func() {
			for _, row := range fixture.ParseDeferDate {
				value := deferString(row.In)
				parsed, ok, err := ParseDeferDate(context.Background(), value)

				switch {
				case row.DateTime != nil:
					gomega.Expect(err).NotTo(gomega.HaveOccurred(), "input %q", value)
					gomega.Expect(ok).To(gomega.BeTrue(), "input %q", value)
					gomega.Expect(parsed.Format(deferDisplayLayout)).
						To(gomega.Equal(row.DateTime.ISO), "input %q", value)
				case row.Reason != nil:
					gomega.Expect(ok).To(gomega.BeFalse(), "input %q", value)
					gomega.Expect(err).To(gomega.HaveOccurred(), "input %q", value)
					gomega.Expect(err.Error()).To(gomega.Equal(*row.Reason), "input %q", value)
				default:
					gomega.Expect(err).NotTo(gomega.HaveOccurred(), "input %q", value)
					gomega.Expect(ok).To(gomega.BeFalse(), "input %q", value)
				}
			}
		})
	})

	ginkgo.Describe("Display", func() {
		ginkgo.It("matches the Python for every captured input", func() {
			for _, row := range fixture.Display {
				gomega.Expect(Display(context.Background(), deferString(row.In))).
					To(gomega.Equal(row.Out), "input %q", deferString(row.In))
			}
		})
	})

	ginkgo.Describe("DeferState", func() {
		ginkgo.It("matches the Python for every captured input", func() {
			for _, row := range fixture.DeferState {
				now, err := time.ParseInLocation("2006-01-02T15:04:05", row.Now, berlin)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())

				status, at, stateErr := DeferState(context.Background(), deferString(row.In), now)

				gomega.Expect(string(status)).To(gomega.Equal(row.State), "input %q", deferString(row.In))
				switch {
				case string(row.Detail) == "null":
					gomega.Expect(stateErr).NotTo(gomega.HaveOccurred())
					gomega.Expect(at.IsZero()).To(gomega.BeTrue())
				case strings.HasPrefix(string(row.Detail), "{"):
					var detail struct {
						ISO string `json:"iso"`
					}
					gomega.Expect(json.Unmarshal(row.Detail, &detail)).To(gomega.Succeed())
					gomega.Expect(stateErr).NotTo(gomega.HaveOccurred())
					gomega.Expect(at.Format(deferDisplayLayout)).To(gomega.Equal(detail.ISO))
				default:
					var reason string
					gomega.Expect(json.Unmarshal(row.Detail, &reason)).To(gomega.Succeed())
					gomega.Expect(stateErr).To(gomega.HaveOccurred())
					gomega.Expect(stateErr.Error()).To(gomega.Equal(reason))
				}
			}
		})
	})

	ginkgo.Describe("AsNow", func() {
		ginkgo.It("normalises a date string and a y/m/d triple to local midnight", func() {
			for _, row := range fixture.AsNow {
				switch {
				case strings.HasPrefix(row.In, "'"):
					value := strings.Trim(row.In, "'")
					at, err := AsNow(context.Background(), value)
					gomega.Expect(err).NotTo(gomega.HaveOccurred(), "input %q", value)
					gomega.Expect(at.Format(deferDisplayLayout)).
						To(gomega.Equal(row.Out.ISO), "input %q", value)
				case strings.HasPrefix(row.In, "["):
					var parts []int
					gomega.Expect(json.Unmarshal([]byte(strings.ReplaceAll(row.In, " ", "")), &parts)).
						To(gomega.Succeed())
					at, err := AsNow(context.Background(), parts)
					gomega.Expect(err).NotTo(gomega.HaveOccurred(), "input %v", parts)
					gomega.Expect(at.Format(deferDisplayLayout)).
						To(gomega.Equal(row.Out.ISO), "input %v", parts)
				}
			}
		})

		ginkgo.It("passes a zoned time through unchanged", func() {
			want := time.Date(2026, 12, 1, 10, 30, 0, 0, berlin)
			at, err := AsNow(context.Background(), want)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(at.Equal(want)).To(gomega.BeTrue())
		})
	})
})

// The leaf-level coverage assertion. `test_defer_date.py` has 38 test methods, but only
// the 16 in `TestParseDeferDate` and `TestDeferState` exercise this package's own
// functions; the other 22 drive readers that are out of scope here. Each fixture case
// records the Python test that motivates it, and this spec asserts the recorded name set
// equals that leaf-level set — so a case the fixture misses fails here instead of
// passing silently through the batch loop.
var _ = ginkgo.Describe("defer date leaf-test coverage", func() {
	// Read from scripts/tests/test_defer_date.py at the fixture's capture revision.
	expected := []string{
		"test_a_date_only_today_is_due",
		"test_date_only_is_the_start_of_that_local_day",
		"test_empty_and_none_are_no_defer",
		"test_full_timestamp_keeps_time_and_offset",
		"test_garbage_is_invalid_not_due",
		"test_garbage_is_invalid_with_a_reason",
		"test_impossible_date_is_invalid",
		"test_naive_datetime_is_local",
		"test_no_defer_is_none",
		"test_now_accepts_a_date_and_a_tuple",
		"test_offset_is_kept_across_midnight_utc",
		"test_one_hour_ahead_is_deferred",
		"test_one_hour_behind_is_due",
		"test_quoted_date_only_is_the_same_day",
		"test_vault_cli_midnight_utc_is_the_start_of_the_local_day",
		"test_z_suffix_is_utc",
	}

	ginkgo.It("covers every leaf-level Python test exactly", func() {
		fixture := loadDeferFixture()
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
		fixture := loadDeferFixture()
		for _, row := range fixture.LeafTests {
			gomega.Expect(row.Fn).To(gomega.BeElementOf(
				"parse_defer_date", "defer_state", "display", "as_now"))
		}
	})
})
