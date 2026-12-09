// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// This file is SC1's evidence: the wired jobs decide WITHOUT spawning a subprocess.
//
// ⚠️ **What it does and does not prove.** It drives the in-process constructors with
// every probe injected and asserts they still return a verdict. If someone re-adds an
// exec inside the decision, the injected fakes stop being called and the assertions
// fail. It does NOT prove the three out-of-scope probes are absent — they are
// deliberately still exec'd — so the scope is the three scripts this task ports.
var _ = ginkgo.Describe("the wired jobs spawn nothing", func() {
	ctx := context.Background()

	ginkgo.It("renders the manager-liveness tick line unchanged", func() {
		// The operator greps this line, so its shape is part of the contract.
		gomega.Expect(JobLine(ManagerLivenessJobName, "tick", "lapses", "3", "notified", "yes")).
			To(gomega.Equal("job=manager-liveness-notify action=tick lapses=3 notified=yes"))
	})

	ginkgo.It("sweeps the liveness state without spawning", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		// An armed, healthy subject.
		gomega.Expect(os.WriteFile(filepath.Join(stateDir, "goal--a.cadence"),
			[]byte("900\n"), 0o644)).To(gomega.Succeed())

		check := NewLapseCheck(CheckConfig{
			StateDir:         stateDir,
			GateLoopStateDir: ginkgo.GinkgoT().TempDir(),
			ProjectsDir:      ginkgo.GinkgoT().TempDir(),
		}, libtime.NewCurrentDateTime())

		out, code, err := check(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.BeEmpty(), "a healthy subject owes no line")
	})

	ginkgo.It("decides the fleet keeper without spawning, with every probe injected", func() {
		// ⚠️ The keeper still execs fleet-keepalive.py, session-liveness.py and
		// attention-ask.py — those are separate ports. This asserts the DECISION is
		// in-process: every probe below is a fake, so a re-added exec would leave them
		// uncalled and the verdict wrong.
		stateDir := ginkgo.GinkgoT().TempDir()
		verdictCalled := false
		notifyCalled := false
		check := NewInProcessFleetCheck(FleetKeeperWiring{
			StateDir:    stateDir,
			RegisterDir: ginkgo.GinkgoT().TempDir(),
			Now:         libtime.NewCurrentDateTime(),
			Keepalive: func(context.Context) (string, string) {
				verdictCalled = true
				return "ok", "the fleet round is 3 min old"
			},
			Notify: func(context.Context, string, string, []string) string {
				notifyCalled = true
				return "item-1"
			},
		})

		out, code, err := check(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(verdictCalled).To(gomega.BeTrue())
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out).To(gomega.HavePrefix("ok\n"))
		gomega.Expect(out).To(gomega.ContainSubstring("the fleet round is 3 min old"))
		gomega.Expect(notifyCalled).To(gomega.BeFalse(), "a healthy round cards nothing")
	})

	ginkgo.It("renders the keeper's verdict pair as two lines", func() {
		stateDir := ginkgo.GinkgoT().TempDir()
		check := NewInProcessFleetCheck(FleetKeeperWiring{
			StateDir:    stateDir,
			RegisterDir: ginkgo.GinkgoT().TempDir(),
			Now:         libtime.NewCurrentDateTime(),
			Keepalive: func(context.Context) (string, string) {
				return "unknown", "ledger unreadable"
			},
			Notify: func(context.Context, string, string, []string) string { return "item-1" },
		})
		out, code, err := check(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(code).To(gomega.Equal(1), "cannot-tell exits 1")
		lines := splitNonEmpty(out)
		gomega.Expect(lines).To(gomega.HaveLen(2),
			"the keeper's contract is a two-line verdict pair")
		gomega.Expect(lines[0]).To(gomega.Equal("cannot-tell"))
	})

	ginkgo.It("keeps the tick's clock per call, not frozen at construction", func() {
		// ⚠️ The job ticks every 60 s; a clock captured at construction would freeze
		// every age with it.
		stateDir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(stateDir, "goal--a.cadence"),
			[]byte("900\n"), 0o644)).To(gomega.Succeed())
		mtime := time.Now().Add(-10 * time.Hour)
		gomega.Expect(os.Chtimes(filepath.Join(stateDir, "goal--a.cadence"), mtime, mtime)).
			To(gomega.Succeed())

		check := NewLapseCheck(CheckConfig{
			StateDir:         stateDir,
			GateLoopStateDir: ginkgo.GinkgoT().TempDir(),
			ProjectsDir:      ginkgo.GinkgoT().TempDir(),
		}, libtime.NewCurrentDateTime())

		out, code, err := check(ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(code).To(gomega.Equal(CheckExitStale), "an aged cadence owes a lapse")
		gomega.Expect(out).To(gomega.HavePrefix("STALE goal--a "))
	})
})

// splitNonEmpty splits on newlines, dropping empties.
func splitNonEmpty(text string) []string {
	out := []string{}
	for _, line := range strings.Split(text, "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}
