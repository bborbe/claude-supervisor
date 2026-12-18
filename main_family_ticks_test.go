// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"strings"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

var _ = ginkgo.Describe("startFamilyTicks", func() {
	ginkgo.It("logs a disabled line for every family whose interval is zero", func() {
		// Measured 2026-12-17: a daemon started with -flagged-tick-interval=0
		// and the seibert family's interval removed logged no flagged-tick line
		// at all for its 11m22s life, so the 24 h measurement could not tell an
		// intentional disable from a broken tick-less daemon.
		var buf bytes.Buffer
		previous := log.Writer()
		log.SetOutput(&buf)
		ginkgo.DeferCleanup(func() { log.SetOutput(previous) })

		families := []pkg.FamilyConfig{
			{Vault: pkg.DaemonVault{Name: "private-personal"}, Interval: 0},
			{Vault: pkg.DaemonVault{Name: "seibert-brogrammers"}, Interval: 0},
		}
		makeTick := func(pkg.FamilyConfig) *pkg.FlaggedTick {
			ginkgo.Fail("makeTick must not be called for a disabled family")
			return nil
		}

		startFamilyTicks(
			context.Background(), http.NewServeMux(), families, makeTick,
			nil, nil, libtime.NewCurrentDateTime(),
		)

		out := buf.String()
		gomega.Expect(out).To(gomega.ContainSubstring(
			"flagged tick disabled family=private (--flagged-tick-interval=0s)",
		))
		gomega.Expect(out).To(gomega.ContainSubstring(
			"flagged tick disabled family=seibert (--flagged-tick-interval=0s)",
		))
		gomega.Expect(strings.Count(out, "flagged tick disabled")).To(gomega.Equal(2))
	})
})
