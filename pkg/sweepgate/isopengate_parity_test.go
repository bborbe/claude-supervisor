// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// isOpenGateGoldenPath holds the cases `scripts/who-needs-me.py`'s `is_open_gate`
// answered. Captured, never hand-written: regenerate with capture.py in the same
// directory after any change to the reference.
const isOpenGateGoldenPath = "testdata/isopengate/golden.jsonl"

// isOpenGateCase is one captured record and the Python's verdict on it.
type isOpenGateCase struct {
	Name          string     `json:"name"`
	Record        FeedRecord `json:"record"`
	OpenPanes     []string   `json:"open_panes"`
	TaskStatus    *string    `json:"task_status"`
	IncludePanels bool       `json:"include_panels"`
	Want          bool       `json:"want"`
	Note          string     `json:"note"`
}

// loadIsOpenGateGolden reads the captured cases.
func loadIsOpenGateGolden() []isOpenGateCase {
	handle, err := os.Open(filepath.Join(isOpenGateGoldenPath))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	defer func() { _ = handle.Close() }()

	cases := make([]isOpenGateCase, 0)
	scanner := bufio.NewScanner(handle)
	for scanner.Scan() {
		var one isOpenGateCase
		gomega.Expect(json.Unmarshal(scanner.Bytes(), &one)).To(gomega.Succeed())
		cases = append(cases, one)
	}
	gomega.Expect(scanner.Err()).NotTo(gomega.HaveOccurred())
	gomega.Expect(cases).NotTo(gomega.BeEmpty())
	return cases
}

// gateContextFor builds the context a case names, the same shape the sweep passes.
func gateContextFor(one isOpenGateCase) GateContext {
	panes := make(map[string]struct{}, len(one.OpenPanes))
	for _, pane := range one.OpenPanes {
		panes[pane] = struct{}{}
	}
	var status func(FeedRecord) string
	if one.TaskStatus != nil {
		want := *one.TaskStatus
		status = func(FeedRecord) string { return want }
	}
	return GateContext{
		Panes:         panes,
		TaskStatus:    status,
		IncludePanels: one.IncludePanels,
	}
}

var _ = ginkgo.Describe("IsOpenGate parity with who-needs-me.py", func() {
	for _, one := range loadIsOpenGateGolden() {
		one := one
		ginkgo.It("matches the Python on: "+one.Name, func() {
			gomega.Expect(IsOpenGate(context.Background(), one.Record, gateContextFor(one))).
				To(gomega.Equal(one.Want), one.Note)
		})
	}
})

// Each ported branch gets a break-test: removing the branch flips exactly the
// case asserted here, so a port that silently drops it cannot pass.
var _ = ginkgo.Describe("each ported branch is load-bearing", func() {
	ginkgo.It("is_reapable flips on the anchored task's status", func() {
		rec := FeedRecord{
			Kind:   "question",
			State:  "open",
			Detail: "approve: /vault-cli:session-close",
		}
		completed := func(FeedRecord) string { return "completed" }
		live := func(FeedRecord) string { return "in_progress" }
		gomega.Expect(IsOpenGate(context.Background(), rec, GateContext{TaskStatus: completed})).To(gomega.BeFalse())
		gomega.Expect(IsOpenGate(context.Background(), rec, GateContext{TaskStatus: live})).To(gomega.BeTrue())
	})

	ginkgo.It("names_peer_gate flips on the open pane set", func() {
		rec := FeedRecord{
			Kind:   "question",
			State:  "open",
			Pane:   "17",
			Detail: "👤 You: review: the approval in pane 285 is yours alone",
		}
		peerOpen := map[string]struct{}{"285": {}}
		otherOpen := map[string]struct{}{"300": {}}
		gomega.Expect(IsOpenGate(context.Background(), rec, GateContext{Panes: peerOpen})).To(gomega.BeFalse())
		gomega.Expect(IsOpenGate(context.Background(), rec, GateContext{Panes: otherOpen})).To(gomega.BeTrue())
	})

	ginkgo.It("include_panels flips on a rendered Stop panel", func() {
		rec := FeedRecord{
			Kind:   "question",
			State:  "open",
			Event:  "Stop",
			Detail: "👤 You: pick — 1. ship it · 2. hold",
		}
		gomega.Expect(IsOpenGate(context.Background(), rec, GateContext{})).To(gomega.BeFalse())
		gomega.Expect(IsOpenGate(context.Background(), rec, GateContext{IncludePanels: true})).To(gomega.BeTrue())
	})
})

// oldIsOpenGate is the pre-port rule, kept only to record the per-call-site diff
// SC2 asks for. It is never called outside this test.
func oldIsOpenGate(rec FeedRecord) bool {
	if rec.State == "answered" {
		return false
	}
	if rec.Kind != "permission" && rec.Kind != "question" {
		return false
	}
	if rec.Event == "Stop" {
		return false
	}
	return !strings.HasPrefix(normalizeDetail(rec.Detail), "later (on ")
}

// The per-site verdict diff: which of the five call sites reclassify a row, and
// which do not. A site whose context is the zero GateContext is identical to the
// pre-port rule by construction; only the two sites that now pass a pane set or a
// task-status lookup can move a row.
var _ = ginkgo.Describe("per-call-site verdict diff", func() {
	fixture := []FeedRecord{
		{SessionID: "plain", Kind: "permission", State: "open", Detail: "Allow?"},
		{SessionID: "panel", Kind: "question", State: "open", Event: "Stop", Detail: "pick — 1. ship"},
		{SessionID: "peer-open", Kind: "question", State: "open", Pane: "285", Detail: "Allow?"},
		{SessionID: "peer", Kind: "question", State: "open", Pane: "17", Detail: "see pane 285"},
		{SessionID: "reap", Kind: "question", State: "open", Detail: "approve: /vault-cli:session-close"},
	}

	zeroContext := func() GateContext { return GateContext{} }

	cardContext := func() GateContext {
		return GateContext{Panes: openPanes(context.Background(), fixture, GateContext{})}
	}

	parkContext := func() GateContext {
		status := map[string]string{"reap": "completed"}
		return GateContext{
			Panes:      openPanes(context.Background(), fixture, GateContext{TaskStatus: func(rec FeedRecord) string { return status[rec.SessionID] }}),
			TaskStatus: func(rec FeedRecord) string { return status[rec.SessionID] },
		}
	}

	ginkgo.It("keeps the three zero-context sites identical to the old rule", func() {
		for _, rec := range fixture {
			gomega.Expect(IsOpenGate(context.Background(), rec, zeroContext())).To(gomega.Equal(oldIsOpenGate(rec)),
				"record "+rec.SessionID)
		}
	})

	ginkgo.It("moves exactly the peer-gate row at the card site", func() {
		moved := map[string]bool{}
		for _, rec := range fixture {
			if IsOpenGate(context.Background(), rec, cardContext()) != oldIsOpenGate(rec) {
				moved[rec.SessionID] = true
			}
		}
		gomega.Expect(moved).To(gomega.Equal(map[string]bool{"peer": true}))
	})

	ginkgo.It("moves exactly the peer-gate and reapable rows at the parks site", func() {
		moved := map[string]bool{}
		for _, rec := range fixture {
			if IsOpenGate(context.Background(), rec, parkContext()) != oldIsOpenGate(rec) {
				moved[rec.SessionID] = true
			}
		}
		gomega.Expect(moved).To(gomega.Equal(map[string]bool{"peer": true, "reap": true}))
	})
})

// closerLine is the reference's `_closer_line`: a `👤 You:` line wins and the verb is
// everything after its first colon. Without it a production closer never matches the
// `approve:` prefix — the defect a review caught on this port's first head.
var _ = ginkgo.Describe("closerLine", func() {
	ginkgo.It("strips the 👤 You: prefix", func() {
		gomega.Expect(closerLine("👤 You: approve: /vault-cli:session-close")).
			To(gomega.Equal("approve: /vault-cli:session-close"))
		gomega.Expect(closerLine(
			"👤 You: pick — 1. /vault-cli:session-close (recommended) · 2. keep working")).
			To(gomega.Equal("pick — 1. /vault-cli:session-close (recommended) · 2. keep working"))
	})

	ginkgo.It("takes the last 👤 You: line in a multi-line panel", func() {
		block := "prose\n👤 You: review: first\n👤 You: approve: /vault-cli:session-close"
		gomega.Expect(closerLine(block)).To(gomega.Equal("approve: /vault-cli:session-close"))
	})

	ginkgo.It("falls back to the whole detail when no 👤 You: line exists", func() {
		gomega.Expect(closerLine("approve: /vault-cli:session-close")).
			To(gomega.Equal("approve: /vault-cli:session-close"))
	})

	ginkgo.It("makes isReapable fire on a production closer line", func() {
		rec := FeedRecord{
			Kind:   "question",
			State:  "open",
			Detail: "👤 You: approve: /vault-cli:session-close",
		}
		completed := func(FeedRecord) string { return "completed" }
		gomega.Expect(IsOpenGate(context.Background(), rec, GateContext{TaskStatus: completed})).To(gomega.BeFalse())
	})
})

// A multi-line panel detail still feeds both the closer-line branch (reapable)
// and the whole-detail branches (parked verb, peer pane).
var _ = ginkgo.Describe("multi-line Detail", func() {
	ginkgo.It("makes a multi-line close gate reapable on a completed task", func() {
		rec := FeedRecord{
			Kind:   "question",
			State:  "open",
			Detail: "some prose\n👤 You: approve: /vault-cli:session-close",
		}
		completed := func(FeedRecord) string { return "completed" }
		gomega.Expect(IsOpenGate(context.Background(), rec, GateContext{TaskStatus: completed})).To(gomega.BeFalse())
	})

	ginkgo.It("still sees a peer pane named outside the closer line", func() {
		rec := FeedRecord{
			Kind:   "question",
			State:  "open",
			Pane:   "17",
			Detail: "👤 You: review: first\nsee pane 285 for the approval",
		}
		open := map[string]struct{}{"285": {}}
		gomega.Expect(IsOpenGate(context.Background(), rec, GateContext{Panes: open})).To(gomega.BeFalse())
	})

	ginkgo.It("keeps a detail that starts with the parked verb parked", func() {
		rec := FeedRecord{
			Kind:   "question",
			State:  "open",
			Detail: "later (on CI): wait\n👤 You: approve: /vault-cli:session-close",
		}
		completed := func(FeedRecord) string { return "completed" }
		gomega.Expect(IsOpenGate(context.Background(), rec, GateContext{TaskStatus: completed})).To(gomega.BeFalse())
	})

	ginkgo.It("does not let the appended detail leak into a pick menu's first option", func() {
		rec := FeedRecord{
			Kind:   "question",
			State:  "open",
			Detail: "👤 You: pick — 1. keep working\nsee /vault-cli:session-close elsewhere",
		}
		completed := func(FeedRecord) string { return "completed" }
		gomega.Expect(IsOpenGate(context.Background(), rec, GateContext{TaskStatus: completed})).To(gomega.BeTrue())
	})
})
