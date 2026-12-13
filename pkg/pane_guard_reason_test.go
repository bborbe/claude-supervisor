// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg_test

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// guardCase is one row of `testdata/panewakeguard/fixtures.json`, captured from
// `scripts/pane-wake-guard.py` before it is ported. `module_verdict` is the Python's
// `verdict()` return for the same inputs; the CLI arm recorded in the same file is the
// stdout/exit half, asserted by the subcommand's own test.
//
// ⚠️ `kwargs` is `map[string]any`, not `map[string]string`: the capture writes
// `"allow_machine_wait": true` as a JSON bool, and unmarshalling that into a string map
// fails before any case is compared.
type guardCase struct {
	Name          string         `json:"name"`
	Text          *string        `json:"text"`
	Kwargs        map[string]any `json:"kwargs"`
	ModuleVerdict string         `json:"module_verdict"`
}

// kwarg returns one capture kwarg as a string, and the bool flag separately.
func (c guardCase) str(key string) string {
	value, ok := c.Kwargs[key].(string)
	if !ok {
		return ""
	}
	return value
}

func (c guardCase) flag(key string) bool {
	value, ok := c.Kwargs[key].(bool)
	return ok && value
}

func loadGuardCases() []guardCase {
	body, err := os.ReadFile(filepath.Join("..", "testdata", "panewakeguard", "fixtures.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var cases []guardCase
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

var _ = ginkgo.Describe("pane-wake-guard parity", func() {
	ginkgo.It("matches the captured Python verdict for every case", func() {
		for _, test := range loadGuardCases() {
			got := pkg.PaneGuardVerdictWithReason(
				test.Text,
				test.flag("allow_machine_wait"),
				test.str("subject_state"),
				test.str("blocked_reason"),
			)
			gomega.Expect(got).To(gomega.Equal(test.ModuleVerdict), "case %q", test.Name)
		}
	})

	ginkgo.It("refuses a blocked reason that names its own reopen", func() {
		// The one arm the screen-only function cannot produce — the reason the fixture
		// exists. A readable reason is evidence; an unreadable one is the absence of it.
		empty := ""
		gomega.Expect(pkg.PaneGuardVerdictWithReason(&empty, false, "", "future-date:2026-12-20T00:00:00+01:00")).
			To(gomega.Equal(pkg.VerdictSkipBlocked))
		gomega.Expect(pkg.PaneGuardVerdictWithReason(&empty, false, "", "stood-down")).
			To(gomega.Equal(pkg.VerdictSkipBlocked))
		gomega.Expect(pkg.PaneGuardVerdictWithReason(&empty, false, "", pkg.SubjectStateUnreadable)).
			To(gomega.Equal(pkg.VerdictSkipStateUnreadable))
	})

	ginkgo.It("still wakes on an operator card, which names no reopen", func() {
		// `operator-card:<id>` is deliberately not a blocked prefix: the manager is
		// waiting on that card, so a wake is exactly what it needs.
		empty := "❯ \n"
		gomega.Expect(pkg.PaneGuardVerdictWithReason(&empty, false, "", "operator-card:abc")).
			To(gomega.Equal(pkg.VerdictWake))
	})
})
