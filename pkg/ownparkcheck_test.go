// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// OwnParkVerdict's spawner-less branch: a row the flagged tick wrote carries an
// empty spawner_session_id AND spawner_less, and the verdict must classify it as
// spawner-less rather than fail it as "names no spawner". An unmarked empty
// spawner stays unknown and keeps failing closed.
var _ = ginkgo.Describe("OwnParkVerdict spawner_less", func() {
	const (
		self   = "7253a6aa-0000-4000-8000-000000000001"
		worker = "7619ab7a-9344-4165-81da-d604cba38918"
	)

	ginkgo.It("classifies a marked spawner-less row as spawner-less, not unknown", func() {
		own, reason := OwnParkVerdict(self, worker, SpawnLedger{
			worker: {"session_id": worker, "spawner_session_id": "", "spawner_less": true},
		})
		gomega.Expect(own).To(gomega.BeFalse())
		gomega.Expect(reason).To(gomega.Equal(
			"spawner-less session: no spawner edge (spawner_less or flagged-tick)",
		))
	})

	ginkgo.It("derives spawner-less for a pre-fix flagged-tick row with no marker", func() {
		// The historical producers predate the marker: their rows carry
		// mode_source flagged-tick and an empty spawner, and must classify the
		// same way without a backfill.
		own, reason := OwnParkVerdict(self, worker, SpawnLedger{
			worker: {
				"session_id": worker, "spawner_session_id": "",
				"mode_source": "flagged-tick",
			},
		})
		gomega.Expect(own).To(gomega.BeFalse())
		gomega.Expect(reason).To(gomega.Equal(
			"spawner-less session: no spawner edge (spawner_less or flagged-tick)",
		))
	})

	ginkgo.It("keeps an unmarked empty spawner as spawner-unknown (fail closed)", func() {
		own, reason := OwnParkVerdict(self, worker, SpawnLedger{
			worker: {"session_id": worker, "spawner_session_id": ""},
		})
		gomega.Expect(own).To(gomega.BeFalse())
		gomega.Expect(reason).To(gomega.Equal("ledger row names no spawner"))
	})

	ginkgo.It("keeps a non-flagged-tick empty spawner as spawner-unknown (negative control)", func() {
		own, reason := OwnParkVerdict(self, worker, SpawnLedger{
			worker: {
				"session_id": worker, "spawner_session_id": "",
				"mode_source": "open",
			},
		})
		gomega.Expect(own).To(gomega.BeFalse())
		gomega.Expect(reason).To(gomega.Equal("ledger row names no spawner"))
	})

	ginkgo.It("ignores a non-boolean spawner_less value", func() {
		own, reason := OwnParkVerdict(self, worker, SpawnLedger{
			worker: {"session_id": worker, "spawner_session_id": "", "spawner_less": "true"},
		})
		gomega.Expect(own).To(gomega.BeFalse())
		gomega.Expect(reason).To(gomega.Equal("ledger row names no spawner"))
	})

	ginkgo.It("still owns a row spawned by this session", func() {
		own, reason := OwnParkVerdict(self, worker, SpawnLedger{
			worker: {"session_id": worker, "spawner_session_id": self},
		})
		gomega.Expect(own).To(gomega.BeTrue())
		gomega.Expect(reason).To(gomega.Equal("spawned by this session"))
	})
})
