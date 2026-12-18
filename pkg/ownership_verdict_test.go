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

// This table is `owner.py`'s priority order, row for row. The order is the
// contract: STOPPED outranks the session, no-session outranks the remaining loop
// states, and ABSENT outranks the unreadable loop states. A test that only
// checked "LIVE + OK is an owner" would pass on a table with the rows in the
// wrong order.
var _ = ginkgo.Describe("VerdictOf", func() {
	ginkgo.DescribeTable("matches the ownership table",
		func(session, loop, verdict, reason string) {
			gotVerdict, gotReason := VerdictOf(session, loop)
			gomega.Expect(gotVerdict).To(gomega.Equal(verdict))
			gomega.Expect(gotReason).To(gomega.Equal(reason))
		},
		// 1. A deliberate stand-down owns nothing, whatever its session reads.
		ginkgo.Entry("STOPPED outranks a live session", SessionVerdictLive, LoopStateStopped, OwnershipNotOwner, "loop-stopped"),
		ginkgo.Entry("STOPPED outranks no session", SessionVerdictNone, LoopStateStopped, OwnershipNotOwner, "loop-stopped"),
		// 2. A date-gated subject is cannot-tell, not a lapse.
		ginkgo.Entry("SLEEPING is cannot-tell", SessionVerdictLive, LoopStateSleeping, OwnershipCannotTell, "loop-sleeping"),
		ginkgo.Entry("SLEEPING outranks an absent session", SessionVerdictAbsent, LoopStateSleeping, OwnershipCannotTell, "loop-sleeping"),
		// 3. Nothing recorded owns the subject.
		ginkgo.Entry("no session owns nothing", SessionVerdictNone, LoopStateOK, OwnershipNotOwner, "no-session"),
		ginkgo.Entry("no session beside a stale loop is still unowned", SessionVerdictNone, LoopStateStale, OwnershipNotOwner, "no-session"),
		// 4. The instrument could not answer.
		ginkgo.Entry("UNKNOWN is never death", SessionVerdictUnknown, LoopStateOK, OwnershipCannotTell, "session-undecidable"),
		ginkgo.Entry("AMBIGUOUS is never death", SessionVerdictAmbiguous, LoopStateOK, OwnershipCannotTell, "session-undecidable"),
		ginkgo.Entry("MALFORMED is never death", SessionVerdictMalformed, LoopStateOK, OwnershipCannotTell, "session-undecidable"),
		// 5. The conversation is gone.
		ginkgo.Entry("ABSENT is a definite answer", SessionVerdictAbsent, LoopStateOK, OwnershipNotOwner, "session-absent"),
		ginkgo.Entry("ABSENT outranks an unreadable loop", SessionVerdictAbsent, LoopStateInvalid, OwnershipNotOwner, "session-absent"),
		// 6-8. The loop could not be read.
		ginkgo.Entry("INVALID is cannot-tell", SessionVerdictLive, LoopStateInvalid, OwnershipCannotTell, "loop-invalid"),
		ginkgo.Entry("UNREADABLE is cannot-tell", SessionVerdictLive, LoopStateUnreadable, OwnershipCannotTell, "loop-unreadable"),
		ginkgo.Entry("UNARMED is cannot-tell", SessionVerdictLive, LoopStateUnarmed, OwnershipCannotTell, "loop-unarmed"),
		ginkgo.Entry("WRONG-BRANCH is cannot-tell", SessionVerdictLive, LoopStateWrongBranch, OwnershipCannotTell, "loop-wrong-branch"),
		// 9. The definition — and every alive-loop word is an owner.
		ginkgo.Entry("LIVE + OK is an owner", SessionVerdictLive, LoopStateOK, OwnershipOwner, "live-armed"),
		ginkgo.Entry("LIVE + WORKING is an owner", SessionVerdictLive, LoopStateWorking, OwnershipOwner, "live-armed"),
		ginkgo.Entry("LIVE + LAPSED is an owner", SessionVerdictLive, LoopStateLapsed, OwnershipOwner, "live-armed"),
		ginkgo.Entry("LIVE + IDLE is an owner", SessionVerdictLive, LoopStateIdle, OwnershipOwner, "live-armed"),
		ginkgo.Entry("LIVE + STALE is an owner", SessionVerdictLive, LoopStateStale, OwnershipOwner, "live-armed"),
		// 10. A named session with no loop to read.
		ginkgo.Entry("LIVE + NONE is cannot-tell", SessionVerdictLive, LoopStateNone, OwnershipCannotTell, "loop-unread"),
		ginkgo.Entry("LIVE + EXITED falls through to cannot-tell", SessionVerdictLive, LoopStateExited, OwnershipCannotTell, "loop-unread"),
		// Empty strings are the same absence.
		ginkgo.Entry("empty inputs are no-session", "", "", OwnershipNotOwner, "no-session"),
	)

	ginkgo.It("knows every loop word the probe may answer", func() {
		for _, state := range LoopStates {
			gomega.Expect(LoopStateKnown(state)).To(gomega.BeTrue(), "state=%s", state)
		}
		gomega.Expect(LoopStateKnown("MADE-UP")).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("VaultRoot", func() {
	var configPath string

	ginkgo.BeforeEach(func() {
		configPath = filepath.Join(ginkgo.GinkgoT().TempDir(), "vaults.json")
		gomega.Expect(os.WriteFile(configPath, []byte(
			`[{"name":"private-personal","path":"/obsidian/private-personal"},`+
				`{"name":"Private-Trading","path":"/obsidian/private-trading"}]`,
		), 0o600)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("SUPERVISOR_VAULT_CONFIG", configPath)
	})

	ginkgo.It("passes an absolute path through unchanged", func() {
		gomega.Expect(VaultRoot(context.Background(), "/tmp/vault")).
			To(gomega.Equal("/tmp/vault"))
	})

	ginkgo.It("resolves a configured vault name to its root", func() {
		gomega.Expect(VaultRoot(context.Background(), "private-personal")).
			To(gomega.Equal("/obsidian/private-personal"))
		gomega.Expect(VaultRoot(context.Background(), "private-trading")).
			To(gomega.Equal("/obsidian/private-trading"))
	})

	ginkgo.It("maps an empty or unknown vault to no root", func() {
		gomega.Expect(VaultRoot(context.Background(), "")).To(gomega.BeEmpty())
		gomega.Expect(VaultRoot(context.Background(), "no-such-vault")).To(gomega.BeEmpty())
	})
})
