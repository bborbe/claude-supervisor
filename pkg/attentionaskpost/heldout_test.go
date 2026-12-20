// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"bytes"
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

// Held-out parity cases for slices 1–5: inputs NOT present in any fixtures.json,
// with expected values captured from the frozen Python at a4561d23e. Slice 6's
// held-out cases live in bridge_test.go.
var _ = ginkgo.Describe("held-out parity cases (slices 1-5)", func() {
	ginkgo.It("slice 1: BuildOptions, SubjectOf and ExpiresAtOrDefault", func() {
		// Python: build_options(["alpha","beta"], "beta")
		options, err := attentionaskpost.BuildOptions([]string{"alpha", "beta"}, "beta")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(options).To(gomega.Equal([]attentionaskpost.Option{
			{Label: "alpha", Recommended: false},
			{Label: "beta", Recommended: true},
		}))
		// Python: subject_of("task:private-personal:Some:Task")
		subject, err := attentionaskpost.SubjectOf("task:private-personal:Some:Task")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(subject).NotTo(gomega.BeNil())
		gomega.Expect(subject.Kind).To(gomega.Equal("task"))
		gomega.Expect(subject.Vault).To(gomega.Equal("private-personal"))
		gomega.Expect(subject.Name).To(gomega.Equal("Some:Task"))
		// Python: _validated_expires_at("2026-12-20T02:00:00+0000") -> raw string
		expires, err := attentionaskpost.ExpiresAtOrDefault(
			"2026-12-20T02:00:00+0000", time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(expires).To(gomega.Equal("2026-12-20T02:00:00+0000"))
	})

	ginkgo.It("slice 2: NamesReloadRoute and PaneAskRefusal", func() {
		// Python: names_reload_route([{"label":"/reload-plugins"}], "p") -> True
		gomega.Expect(attentionaskpost.NamesReloadRoute(
			[]attentionaskpost.Option{{Label: "/reload-plugins"}}, "p")).To(gomega.BeTrue())
		// Python: pane_ask_refusal("type something into pane 12")
		refusal := attentionaskpost.PaneAskRefusal("type something into pane 12", "")
		gomega.Expect(refusal).NotTo(gomega.BeNil())
		gomega.Expect(*refusal).To(gomega.Equal(
			"this card asks the operator to type into pane 12, which is the " +
				"asking session's own action: run `wezterm cli send-text --pane-id " +
				"12` and Enter yourself, or drop the ask if that pane is gone."))
	})

	ginkgo.It("slice 3: KeeperTag, TruncatedRef and IsStoreItemID", func() {
		// Python: keeper_tag("goal", "sid-9", "DEGRADED")
		gomega.Expect(attentionaskpost.KeeperTag("goal", "sid-9", "DEGRADED")).
			To(gomega.Equal("keeper=goal/sid-9/DEGRADED tier=manager"))
		// Python: _truncated_ref("owner:0123456789abcdef")
		gomega.Expect(attentionaskpost.TruncatedRef("owner:0123456789abcdef")).
			To(gomega.Equal("owner:0123456789abcdef"))
		// Python: is_store_item_id("0123456789ABCDEF0123456789abcdef") -> False
		gomega.Expect(attentionaskpost.IsStoreItemID("0123456789ABCDEF0123456789abcdef")).
			To(gomega.BeFalse())
	})

	ginkgo.It("slice 4: RecordPostedCloser writes the captured record shape", func() {
		// Python: record_posted_closer("prod-9", "approve: do x", "dedup-9", "item-9")
		// with time.time() pinned to 1800000000.0 and CLAUDE_CODE_SESSION_ID unset.
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("CLAUDE_CODE_SESSION_ID", "")
		attentionaskpost.RecordPostedCloser(
			"prod-9", "approve: do x", "dedup-9", "item-9", time.Unix(1800000000, 0))
		gomega.Expect(attentionaskpost.ReadCarrier("prod-9", attentionaskpost.PostedSuffix)).
			To(gomega.Equal(map[string]any{
				"closer":    "approve: do x",
				"dedup_key": "dedup-9",
				"item_id":   "item-9",
				"ts":        float64(1800000000),
			}))
	})

	ginkgo.It("slice 5: an ack with only --recommend refuses with the captured message", func() {
		// Python: attention-ask post --dedup-key fx-heldout --payload p
		// --producer-id fx-producer --mechanism ack --recommend x -> exit 2, stdout below.
		ginkgo.GinkgoT().Setenv("ATTENTION_STORE_URL", "http://127.0.0.1:9")
		ginkgo.GinkgoT().Setenv("ATTENTION_STATE_DIR", ginkgo.GinkgoT().TempDir())
		ginkgo.GinkgoT().Setenv("CLAUDE_SESSIONS_DIR", ginkgo.GinkgoT().TempDir())
		var buf bytes.Buffer
		rc := attentionaskpost.CmdPost(context.Background(), attentionaskpost.PostArgs{
			ProducerID: "fx-producer", DedupKey: "fx-heldout", Payload: "p",
			Mechanism: "ack", Recommend: "x",
		}, &buf)
		gomega.Expect(rc).To(gomega.Equal(2))
		gomega.Expect(buf.String()).To(gomega.Equal(
			"REFUSED: --mechanism ack asks nothing, so --option and --recommend are not " +
				"allowed — post the card with no choices, or drop the --mechanism flag to " +
				"ask a message question.\n"))
	})
})
