// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetregister"
)

// fleet-owner resolves the fleet-tier role from the worker-manager registration,
// so a dead session (and one with no session-ledger row) still resolves.
var _ = ginkgo.Describe("fleet-owner", func() {
	ginkgo.It("names a registered fleet manager and refuses a non-fleet registration", func() {
		dir := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("SUPERVISOR_WORKER_MANAGER_DIR", dir)
		ginkgo.GinkgoT().Setenv("WORKER_MANAGER_STATE_DIR", "")

		const (
			fleetID = "e9560541-c7f2-4475-a6ab-49d240030e54"
			goalID  = "d9433d1d-bdf5-4074-95c1-d4744c6088d3"
			noRecID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		)
		_, err := fleetregister.Write(fleetID, "private-personal", time.Now())
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		// A goal manager's registration names branch "goal", not "fleet".
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, goalID+".json"),
			[]byte(`{"branch":"goal","resolved_at":"2026-12-20T18:25:01+01:00","subject":"a goal","vault":"private-personal"}`),
			0o600,
		)).To(gomega.Succeed())

		var out, errOut bytes.Buffer
		code := runFleetOwner(
			[]string{"--session", fleetID, "--session", goalID, "--session", noRecID},
			&out, &errOut,
		)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("FLEET_OWNER " + fleetID))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("NOT_FLEET_OWNER " + goalID + " goal"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("NOT_FLEET_OWNER " + noRecID + " unregistered"))
	})

	ginkgo.It("refuses a call with no --session", func() {
		var out, errOut bytes.Buffer
		code := runFleetOwner(nil, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("usage: fleet-owner"))
	})
})
