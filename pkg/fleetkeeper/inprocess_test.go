// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetkeeper_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	libtime "github.com/bborbe/time"

	"github.com/bborbe/claude-supervisor/pkg/fleetkeeper"
)

var _ = ginkgo.Describe("the default in-process probes", func() {
	ginkgo.It("reads the digest ledger and manager-liveness without any subprocess", func() {
		root := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_FLEET_KEEPER_DIR", filepath.Join(root, "state"))
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WORKER_MANAGER_DIR", filepath.Join(root, "register"))
		ginkgo.GinkgoT().Setenv("MANAGER_LIVENESS_STATE_DIR", filepath.Join(root, "liveness"))
		ledger := filepath.Join(root, "ledger.txt")
		gomega.Expect(os.WriteFile(ledger, []byte("t age=5000s limit=1080s digest=d9\n"), 0o644)).To(gomega.Succeed())

		keeper := fleetkeeper.New()
		keeper.Exec = func(context.Context, string, ...string) (fleetkeeper.ExecResult, error) {
			return fleetkeeper.ExecResult{}, errors.New("no subprocess may run")
		}
		out, code := keeper.Run(context.Background(), []string{"--ledger", ledger, "--now", "1800000000"})
		// stale + no registered manager + a lapse that has only just started: pending.
		gomega.Expect(out).To(gomega.HavePrefix("pending\n"))
		gomega.Expect(code).To(gomega.Equal(0))

		okLedger := filepath.Join(root, "ok.txt")
		gomega.Expect(os.WriteFile(okLedger, []byte("t age=5s limit=1080s digest=d9\n"), 0o644)).To(gomega.Succeed())
		out, code = keeper.Run(context.Background(), []string{"--ledger", okLedger})
		gomega.Expect(out).To(gomega.HavePrefix("ok\ndigest d9 is 5s old, inside its 1080s limit; the lapse since "))
		gomega.Expect(out).To(gomega.HaveSuffix(" recovered\n"))
		gomega.Expect(code).To(gomega.Equal(0))
	})

	ginkgo.It("refuses a malformed argument with usage exit 2", func() {
		keeper := fleetkeeper.New()
		keeper.Err = &discard{}
		out, code := keeper.Run(context.Background(), []string{"--bogus"})
		gomega.Expect(out).To(gomega.BeEmpty())
		gomega.Expect(code).To(gomega.Equal(2))
	})
})

type discard struct{}

func (*discard) Write(raw []byte) (int, error) { return len(raw), nil }

var _ = ginkgo.Describe("the injected clock", func() {
	ginkgo.It("stamps the log from the injected clock and honours --now", func() {
		root := ginkgo.GinkgoT().TempDir()
		state := filepath.Join(root, "state")
		ginkgo.GinkgoT().Setenv("SUPERVISOR_FLEET_KEEPER_DIR", state)
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WORKER_MANAGER_DIR", filepath.Join(root, "register"))
		ginkgo.GinkgoT().Setenv("MANAGER_LIVENESS_STATE_DIR", filepath.Join(root, "liveness"))
		ledger := filepath.Join(root, "ledger.txt")
		gomega.Expect(os.WriteFile(ledger, []byte("t age=5000s limit=1080s digest=d9\n"), 0o644)).To(gomega.Succeed())

		keeper := fleetkeeper.New()
		keeper.Now = libtime.CurrentDateTimeGetterFunc(func() libtime.DateTime {
			return libtime.DateTime(time.Unix(1800000000, 0))
		})
		_, _ = keeper.Run(context.Background(), []string{"--ledger", ledger})
		log, err := os.ReadFile(filepath.Join(state, "keeper.log"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(log)).To(gomega.HavePrefix("2027-01-15T08:00:00Z\t"))

		_, _ = keeper.Run(context.Background(), []string{"--ledger", ledger, "--now", "1800003600"})
		log, err = os.ReadFile(filepath.Join(state, "keeper.log"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(log)).To(gomega.ContainSubstring("2027-01-15T09:00:00Z\t"))
	})
})
