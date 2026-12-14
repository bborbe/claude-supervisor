// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// wakeGuardFixture is one row of `testdata/panewakeguard/fixtures.json`, narrowed to the
// fields this file needs. The verdict vocabulary itself is pinned by
// `pane_guard_reason_test.go`; what is new here is the **read → verdict** path: the pane
// text arrives through the injected reader, not through a direct function argument.
type wakeGuardFixture struct {
	Name          string  `json:"name"`
	Text          *string `json:"text"`
	ModuleVerdict string  `json:"module_verdict"`
}

// loadWakeGuardFixture returns the named fixture case.
func loadWakeGuardFixture(name string) wakeGuardFixture {
	body, err := os.ReadFile(filepath.Join("..", "testdata", "panewakeguard", "fixtures.json"))
	gomega.Expect(err).To(gomega.BeNil())
	var cases []wakeGuardFixture
	gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
	for _, one := range cases {
		if one.Name == name {
			return one
		}
	}
	ginkgo.Fail("fixture case not found: " + name)
	return wakeGuardFixture{}
}

var _ = ginkgo.Describe("runWakeGuard", func() {
	ginkgo.It("wakes an idle pane at an empty composer", func() {
		fixture := loadWakeGuardFixture("wake-empty-composer")
		gomega.Expect(fixture.ModuleVerdict).To(gomega.Equal(VerdictWake))
		text := *fixture.Text

		var readPaneID string
		verdict := runWakeGuard(
			context.Background(), time.Second, "pane-42", "",
			func(_ context.Context, paneID string) *string {
				readPaneID = paneID
				return &text
			},
		)

		gomega.Expect(verdict).To(gomega.Equal(VerdictWake))
		gomega.Expect(readPaneID).To(gomega.Equal("pane-42"))
		gomega.Expect(IsWakeVerdict(verdict)).To(gomega.BeTrue())
	})

	ginkgo.It("refuses a composer holding typed text", func() {
		fixture := loadWakeGuardFixture("skip-composer-not-empty")
		gomega.Expect(fixture.ModuleVerdict).To(gomega.Equal(VerdictSkipComposerNotEmpty))
		text := *fixture.Text

		verdict := runWakeGuard(
			context.Background(), time.Second, "pane-42", "",
			func(context.Context, string) *string { return &text },
		)

		gomega.Expect(verdict).To(gomega.Equal(VerdictSkipComposerNotEmpty))
		gomega.Expect(IsWakeVerdict(verdict)).To(gomega.BeFalse())
	})

	ginkgo.It("refuses an unreadable pane as the fail-closed case", func() {
		verdict := runWakeGuard(
			context.Background(), time.Second, "pane-42", "",
			func(context.Context, string) *string { return nil },
		)

		// An unreadable pane is the one fail-closed verdict, never a wake: the guard must
		// not licence typing into a pane it could not see. It is distinct from an EMPTY
		// pane, which reads back as `skip:unclassified`.
		gomega.Expect(verdict).To(gomega.Equal(VerdictErrorUnreadable))
		gomega.Expect(IsWakeVerdict(verdict)).To(gomega.BeFalse())
	})

	ginkgo.It("treats a readable but empty pane as unclassified", func() {
		empty := ""
		verdict := runWakeGuard(
			context.Background(), time.Second, "pane-42", "",
			func(context.Context, string) *string { return &empty },
		)

		gomega.Expect(verdict).To(gomega.Equal(VerdictSkipUnclassified))
		gomega.Expect(IsWakeVerdict(verdict)).To(gomega.BeFalse())
	})

	ginkgo.It("bounds the read with the guard timeout", func() {
		timeout := 50 * time.Millisecond
		var deadline time.Time
		var hasDeadline bool

		_ = runWakeGuard(
			context.Background(), timeout, "pane-42", "",
			func(ctx context.Context, _ string) *string {
				deadline, hasDeadline = ctx.Deadline()
				return nil
			},
		)

		gomega.Expect(hasDeadline).To(gomega.BeTrue())
		gomega.Expect(time.Until(deadline)).To(gomega.BeNumerically("<=", timeout))
	})
})
