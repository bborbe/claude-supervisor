// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The expectations below were captured from `scripts/attention-answer.py`'s
// `mirror_gate()` over this exact fixture, before the port:
//
//	open1    -> ('s1', 'question')
//	closed1  -> None
//	perm1    -> ('s3', 'permission')
//	noopen   -> None
//	reopened -> None
//	absent   -> None
var _ = ginkgo.Describe("MirrorGateFor", func() {
	buildFixture := func() string {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "a.events.jsonl"), []byte(
			`{"item_id":"open1","type":"open","kind":"question","session_id":"s1"}`+"\n"+
				`{"item_id":"closed1","type":"open","kind":"question","session_id":"s2"}`+"\n"+
				`{"item_id":"closed1","closed_by":"s2"}`+"\n"+
				`{"item_id":"perm1","type":"open","kind":"permission","session_id":"s3"}`+"\n"+
				`{"item_id":"noopen","closed_by":"x"}`+"\n"), 0o600)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(filepath.Join(dir, "b.events.jsonl"), []byte(
			`{"item_id":"reopened","type":"open","kind":"question","session_id":"s4"}`+"\n"+
				`{"item_id":"reopened","closed_by":"s4"}`+"\n"+
				`{"item_id":"reopened","type":"open","kind":"question","session_id":"s4"}`+"\n"),
			0o600)).To(gomega.Succeed())
		return dir
	}

	ginkgo.It("resolves an open card to its producing session and kind", func() {
		gate, found := MirrorGateFor(buildFixture(), "open1")
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(gate.SessionID).To(gomega.Equal("s1"))
		gomega.Expect(gate.Kind).To(gomega.Equal("question"))
	})

	ginkgo.It("refuses a card any close line has closed, in any file", func() {
		_, found := MirrorGateFor(buildFixture(), "closed1")
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("returns a permission card so the caller can refuse it as laundering", func() {
		gate, found := MirrorGateFor(buildFixture(), "perm1")
		gomega.Expect(found).To(gomega.BeTrue())
		gomega.Expect(gate.Kind).To(gomega.Equal("permission"))
	})

	ginkgo.It("refuses a record that only ever closed", func() {
		_, found := MirrorGateFor(buildFixture(), "noopen")
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("refuses a card re-opened after it closed — any-close-wins, order-independent", func() {
		_, found := MirrorGateFor(buildFixture(), "reopened")
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("refuses an id the log never named", func() {
		_, found := MirrorGateFor(buildFixture(), "absent")
		gomega.Expect(found).To(gomega.BeFalse())
	})

	ginkgo.It("refuses when there is no state dir at all", func() {
		_, found := MirrorGateFor("", "open1")
		gomega.Expect(found).To(gomega.BeFalse())
	})
})
