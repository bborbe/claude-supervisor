// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Ported from `scripts/liveness-oracle.py`: these specs pin the `--check`
// message wording to the Python strings byte-for-byte. The live comparison
// found the Go oracle's earlier paraphrases (`a live process holds it`, the
// truncated registry-missing sentence) did not match what the Python prints on
// the same live tree.
var _ = ginkgo.Describe("liveness-oracle check message parity", func() {
	sid := "7cb0089c-b42f-4715-b67b-75d43e464c36"

	ginkgo.It("names pid and target in the held-holder LIVE message", func() {
		table := PsTable{{"44169", "claude --resume " + sid}}
		state, detail := HolderFromTable(table, sid)
		gomega.Expect(state).To(gomega.Equal(OracleHolderHeld))
		gomega.Expect(detail).To(gomega.Equal("live process 44169 holds " + sid))

		verdict := OracleVerdict(OracleInput{
			SessionID:    sid,
			Readable:     true,
			RowMissing:   true,
			Registry:     OracleRegistry{Readable: true, Entries: map[string]OracleEntry{}},
			Holder:       state,
			HolderDetail: detail,
		})
		gomega.Expect(verdict.State).To(gomega.Equal(LivenessLive))
		gomega.Expect(verdict.Message).To(gomega.Equal(
			sid + " — live process 44169 holds " + sid + ", so the record's death is not believed",
		))
	})

	ginkgo.It("counts the ambiguous holders and lists the first three sorted targets", func() {
		table := PsTable{
			{"101", "claude --resume dddddddd-0000-0000-0000-000000000001"},
			{"102", "claude --resume dddddddd-0000-0000-0000-000000000002"},
			{"103", "claude --resume dddddddd-0000-0000-0000-000000000003"},
			{"104", "claude --resume dddddddd-0000-0000-0000-000000000004"},
		}
		state, detail := HolderFromTable(table, "dddddddd")
		gomega.Expect(state).To(gomega.Equal(OracleHolderAmbiguous))
		gomega.Expect(detail).To(gomega.Equal(
			"4 live processes hold ids matching it " +
				"(dddddddd-0000-0000-0000-000000000001, " +
				"dddddddd-0000-0000-0000-000000000002, " +
				"dddddddd-0000-0000-0000-000000000003)",
		))
	})

	ginkgo.It("prints the full startup-shape UNKNOWN sentence for a missing registry entry", func() {
		verdict := OracleVerdict(OracleInput{
			SessionID:    "11111111-2222-3333-4444-555555555555",
			Readable:     true,
			RowMissing:   true,
			Registry:     OracleRegistry{Readable: true, Entries: map[string]OracleEntry{}},
			Holder:       OracleHolderNone,
			HolderDetail: "no live process holds it",
		})
		gomega.Expect(verdict.State).To(gomega.Equal(LivenessUnknown))
		gomega.Expect(verdict.Message).To(gomega.Equal(
			"the identity registry holds no entry for 11111111-2222-3333-4444-555555555555, " +
				"so the endpoint's coverage of live sessions could not be measured for it and " +
				"ABSENT cannot be licensed (a session spawned moments ago is absent from the " +
				"registry until it is written)",
		))
	})

	ginkgo.It("names the registry pid in the local fallback's alive message", func() {
		alive := true
		pid := 4242
		verdict := localVerdict(OracleInput{
			Registry: OracleRegistry{
				Readable: true,
				Entries:  map[string]OracleEntry{sid: {Alive: &alive, PID: &pid}},
			},
			Holder:       OracleHolderNone,
			HolderDetail: "no live process holds it",
		}, sid, "session-heartbeat endpoint unreachable")
		gomega.Expect(verdict.State).To(gomega.Equal(LivenessLive))
		gomega.Expect(verdict.Message).To(gomega.Equal(
			"session-heartbeat endpoint unreachable (identity registry reports pid 4242 alive)",
		))
	})
})
