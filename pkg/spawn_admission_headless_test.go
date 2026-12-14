// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("a successful headless spawn keeps its admission reservation", func() {
	var (
		ctx    context.Context
		dir    string
		server *RosterToolServer
		ledger *raceLedger
		caps   *spawnCaps
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		var err error
		dir, err = os.MkdirTemp("", "admission-headless-*")
		gomega.Expect(err).To(gomega.BeNil())
		launcher := filepath.Join(dir, "cc-test")
		gomega.Expect(os.WriteFile(launcher, []byte("claude \"$@\"\n"), 0o600)).To(gomega.Succeed())

		ledger = &raceLedger{}
		caps = testCaps(
			ledger,
			notYetLiveHeartbeats{},
			writeSpawnConfig(raceConfig(4, 6)),
			ginkgo.GinkgoT().TempDir(),
		)

		server = withAnswerPath(&RosterToolServer{
			Supervisor: &toolSupervisor{live: make(chan Event, 64)},
			Spawner:    &fakeSpawner{},
			Caps:       caps,
			Vaults: &fakeVaults{vaults: []Vault{{
				Name: "test-vault", Path: dir, WorkerLauncher: launcher,
			}}},
			Runner: &bindRunner{},
		})
	})

	ginkgo.AfterEach(func() { _ = os.RemoveAll(dir) })

	// The deferred release in startHeadless fires on EVERY return, so the success
	// path must clear the flag before it returns. Without that, the reservation is
	// deleted the moment the spawn succeeds and the admission protection this row
	// adds is silently gone — which no existing spec caught, because none of them
	// drives startHeadless through a successful spawn.
	ginkgo.It("still counts the spawn after the open returns", func() {
		_, _, err := server.SpawnOpenHeadless(ctx, OpenHeadlessRequest{
			Vault: "test-vault",
		})
		gomega.Expect(err).To(gomega.BeNil())

		// The session is not live in this fake, so the ledger row does not count it.
		// The bound reservation is the only thing that can.
		count, err := caps.countWorkers(ctx)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(count).To(gomega.Equal(1),
			"a successful spawn must keep its reservation until the session is live")
	})
})
