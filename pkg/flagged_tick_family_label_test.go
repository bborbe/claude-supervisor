// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// A consolidated daemon runs one tick per vault family, and every tick writes
// into ONE log with the same line shape. Measured 2026-12-13: a `foreign-vault:174`
// line was read as the private tick's own count when it belonged to the seibert
// tick, whose 174 foreign rows ARE the private vault's — and the private tick's
// correct `foreign-vault:15` sat in a line that looked identical. The label is
// what makes the two distinguishable without reading the row names.
var _ = ginkgo.Describe("the family label on a tick's lines", func() {
	ginkgo.It("names the family on the summary line and keeps the opened= prefix", func() {
		result := FlaggedTickResult{
			Opened:     []string{"private-personal/task/a-row"},
			Considered: 3,
			Family:     "private",
		}

		line := result.Line()
		ginkgo.GinkgoWriter.Printf("summary=%s\n", line)

		gomega.Expect(line).To(gomega.HavePrefix("flagged-tick opened=1 refused=0 skipped=0 considered=3"))
		gomega.Expect(line).To(gomega.ContainSubstring(" family=private "))
		// The documented evidence shape other tools and task criteria grep for.
		gomega.Expect(line).To(gomega.ContainSubstring("flagged-tick opened="))
		gomega.Expect(line).To(gomega.ContainSubstring("rows=private-personal/task/a-row"))
	})

	ginkgo.It("names the family on the detail line and keeps the detail prefix", func() {
		result := FlaggedTickResult{
			Skipped: []string{"private-personal/goal/fixture: foreign-vault"},
			Family:  "seibert",
		}

		detail := result.Detail()
		ginkgo.GinkgoWriter.Printf("detail=%s\n", detail)

		gomega.Expect(detail).To(gomega.HavePrefix("flagged-tick detail family=seibert refused="))
		gomega.Expect(detail).To(gomega.ContainSubstring("private-personal/goal/fixture: foreign-vault"))
	})

	ginkgo.It("omits the field when the daemon named no vault", func() {
		result := FlaggedTickResult{Considered: 1}

		gomega.Expect(result.Line()).ToNot(gomega.ContainSubstring("family="))
		gomega.Expect(result.Line()).To(gomega.ContainSubstring("flagged-tick opened=0 refused=0 skipped=0 considered=1 rows="))

		withDetail := FlaggedTickResult{Refused: []string{"some-row: agent-set-flag"}}
		gomega.Expect(withDetail.Detail()).ToNot(gomega.ContainSubstring("family="))
		gomega.Expect(withDetail.Detail()).To(gomega.HavePrefix("flagged-tick detail refused="))
	})

	ginkgo.It("makes two families' ticks distinguishable in one log", func() {
		privateTick := FlaggedTickResult{
			Skipped: []string{"seibert-brogrammers/goal/BRO-1: foreign-vault"},
			Family:  "private",
		}
		seibertTick := FlaggedTickResult{
			Skipped: []string{"private-personal/goal/fixture: foreign-vault"},
			Family:  "seibert",
		}

		lines := []string{privateTick.Line(), seibertTick.Line(), privateTick.Detail(), seibertTick.Detail()}
		joined := strings.Join(lines, "\n")
		ginkgo.GinkgoWriter.Printf("one-log=%s\n", joined)

		gomega.Expect(joined).To(gomega.ContainSubstring("family=private"))
		gomega.Expect(joined).To(gomega.ContainSubstring("family=seibert"))
		// The regression itself: each foreign-vault entry now sits on a line whose
		// family says whose foreign it is.
		for _, line := range lines {
			if strings.Contains(line, "foreign-vault") {
				gomega.Expect(line).To(gomega.MatchRegexp(`family=(private|seibert)`))
			}
		}
	})

	ginkgo.It("carries the label from the tick's own vault, not from a field a caller sets", func() {
		tick := newTick(nil, &recordingReopener{}, &recordingCaps{})
		tick.OwnVault = DaemonVault{Name: "private-personal"}
		var lines []string
		tick.Logf = func(format string, args ...any) {
			lines = append(lines, fmt.Sprintf(format, args...))
		}
		cache := &flaggedRowCache{}
		cache.store([]FlaggedRow{rowWith("agent", "headless", "good-row")}, nil, 0, time.Now())

		tick.tickAndLog(context.Background(), cache)
		logged := strings.Join(lines, "\n")
		ginkgo.GinkgoWriter.Printf("lines=%s\n", logged)

		gomega.Expect(logged).To(gomega.ContainSubstring("family=private"))
		gomega.Expect(logged).To(gomega.ContainSubstring("flagged-tick opened="))
	})

	ginkgo.It("labels a seibert-family tick as seibert", func() {
		tick := newTick(nil, &recordingReopener{}, &recordingCaps{})
		tick.OwnVault = DaemonVault{Name: "seibert-brogrammers"}
		var lines []string
		tick.Logf = func(format string, args ...any) {
			lines = append(lines, fmt.Sprintf(format, args...))
		}
		cache := &flaggedRowCache{}
		cache.store([]FlaggedRow{rowWith("agent", "headless", "good-row")}, nil, 0, time.Now())

		tick.tickAndLog(context.Background(), cache)
		logged := strings.Join(lines, "\n")

		gomega.Expect(logged).To(gomega.ContainSubstring("family=seibert"))
		gomega.Expect(logged).ToNot(gomega.ContainSubstring("family=private"))
	})
})
