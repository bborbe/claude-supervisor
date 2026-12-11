// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package closergatelint_test

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/closergatelint"
)

// goldenPath is the classifier's parity golden, captured from
// `closer-gate-lint.py`'s own `session_bound_class()` over every committed lint
// fixture that carries an `⏰ Ends:` line. It is the port's oracle: the Python is
// the live detector, so the two must not disagree about a single line.
const goldenPath = "../../scripts/tests/testdata/closer-gate-lint-session-bound/golden.jsonl"

type goldenRow struct {
	Fixture string  `json:"fixture"`
	Ends    string  `json:"ends"`
	Class   *string `json:"class"`
}

func TestCloserGateLint(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Closer Gate Lint Suite")
}

var _ = ginkgo.Describe("SessionBoundClass", func() {
	ginkgo.It("answers exactly what the Python classifier answered for every fixture", func() {
		handle, err := os.Open(goldenPath)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		defer handle.Close()

		var rows []goldenRow
		scanner := bufio.NewScanner(handle)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			var row goldenRow
			gomega.Expect(json.Unmarshal(scanner.Bytes(), &row)).To(gomega.Succeed())
			rows = append(rows, row)
		}
		gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
		gomega.Expect(rows).NotTo(gomega.BeEmpty(), "the golden must not be empty")

		// Every class the contract defines must appear, or a matcher could pass by
		// answering "" everywhere.
		seen := map[string]bool{}
		for _, row := range rows {
			want := ""
			if row.Class != nil {
				want = *row.Class
			}
			seen[want] = true
			gomega.Expect(closergatelint.SessionBoundClass(row.Ends)).To(
				gomega.Equal(want), "fixture %s", row.Fixture)
		}
		for _, name := range []string{
			"", "background-sub-agent", "monitor", "run-in-background-shell",
			"schedule-wakeup", "cron-create",
		} {
			gomega.Expect(seen).To(gomega.HaveKey(name),
				"the golden must cover class %q", name)
		}
	})

	// The producer/watcher split is the one rule the classes cannot express, so it
	// gets its own rows rather than relying on the fixtures that happen to carry it.
	ginkgo.DescribeTable("producer versus watcher",
		func(line, expected string) {
			gomega.Expect(closergatelint.SessionBoundClass(line)).To(gomega.Equal(expected))
		},
		ginkgo.Entry("a Monitor that only watches an external tag",
			"⏰ Ends: tag on `bborbe/x` containing `d0849b7a`, observed by Monitor `bkrc2l2og`", ""),
		ginkgo.Entry("a Monitor that IS the observable",
			"⏰ Ends: Monitor bgtbwa5go reports the generator exited", "monitor"),
		ginkgo.Entry("a bare ScheduleWakeup is a producer",
			"⏰ Ends: next fleet round 18:26 (ScheduleWakeup, 900 s)", "schedule-wakeup"),
		ginkgo.Entry("a `mechanism: ScheduleWakeup` slot is a watcher",
			"⏰ Ends: the tag lands (mechanism: ScheduleWakeup, 900 s)", ""),
		ginkgo.Entry("a sub-agent parenthetical stays a producer",
			"⏰ Ends: the audit finishes (background agents)", "background-sub-agent"),
		ginkgo.Entry("a slot holding only filler falls back to the whole body",
			"⏰ Ends: nothing (Monitor x)", "monitor"),
		ginkgo.Entry("a durable file path clears a producer word",
			"⏰ Ends: /tmp/build.log appears (background agents)", ""),
		ginkgo.Entry("a date clears a ScheduleWakeup",
			"⏰ Ends: 2026-12-01 (ScheduleWakeup)", ""),
		ginkgo.Entry("an empty body names nothing", "⏰ Ends:", ""),
	)
})
