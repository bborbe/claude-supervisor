// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"bytes"
	"context"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

var _ = ginkgo.Describe("the round", func() {
	var ctx context.Context
	var out *bytes.Buffer
	var published []string
	var stamped []string
	var committed map[string]notifygate.Entry

	beforeEach := func() {
		ctx = context.Background()
		out = &bytes.Buffer{}
		published = nil
		stamped = nil
		committed = nil
	}
	base := func(gates ...notifygate.Gate) notifygate.RoundInput {
		return notifygate.RoundInput{
			Gates:      gates,
			Ledger:     map[string]notifygate.Entry{},
			Me:         "me",
			Holds:      map[string]any{},
			Registry:   map[string]string{},
			ItemsOK:    true,
			Notify:     notifygate.Notify{Env: "dev", BaseURL: "http://core", Type: "pending-approval"},
			Now:        time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC),
			Publish:    func(_ context.Context, message string) (string, error) { published = append(published, message); return "ok", nil },
			Stamp:      func(_ context.Context, itemID, _ string) string { stamped = append(stamped, itemID); return "" },
			RefreshItems: func(context.Context) ([]notifygate.Item, bool) { return nil, false },
			Commit: func(_ context.Context, _ map[string]notifygate.Entry, _ []string, updates map[string]notifygate.Entry, _ string) (map[string]notifygate.Entry, error) {
				committed = updates
				return updates, nil
			},
		}
	}

	ginkgo.BeforeEach(beforeEach)

	ginkgo.It("publishes a due gate and records all six ledger fields", func() {
		in := base(notifygate.Gate{Owner: "o", Text: "answer it", Session: "s1"})
		_, err := notifygate.RunRound(ctx, in, out)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(published).To(gomega.HaveLen(1))
		gomega.Expect(published[0]).To(gomega.ContainSubstring("answer it"))
		gomega.Expect(committed).To(gomega.HaveLen(1))
		for _, entry := range committed {
			gomega.Expect(entry.Deliveries).To(gomega.Equal(1))
			gomega.Expect(entry.Owner).To(gomega.Equal("o"))
			gomega.Expect(entry.Text).To(gomega.Equal("answer it"))
			gomega.Expect(entry.EscalatedBy).To(gomega.Equal("me"))
			gomega.Expect(entry.LastDeliveryAt).NotTo(gomega.BeEmpty())
			gomega.Expect(entry.FirstRaisedAt).NotTo(gomega.BeEmpty())
		}
		gomega.Expect(out.String()).To(gomega.ContainSubstring("delivered 1"))
	})

	ginkgo.It("never publishes a held gate, and says so", func() {
		in := base(notifygate.Gate{Owner: "o", Text: "answer it", Session: "s1"})
		in.Holds = map[string]any{"s1": map[string]any{"by": "op"}}
		_, err := notifygate.RunRound(ctx, in, out)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(published).To(gomega.BeEmpty())
		gomega.Expect(out.String()).To(gomega.ContainSubstring("HELD"))
	})

	ginkgo.It("skips a gate another session already escalated", func() {
		in := base(notifygate.Gate{Owner: "o", Text: "answer it", Session: "s1"})
		in.Items = []notifygate.Item{{"producer_id": "s1", "item_id": "i1", "escalated_by": "other"}}
		_, err := notifygate.RunRound(ctx, in, out)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(published).To(gomega.BeEmpty())
		gomega.Expect(out.String()).To(gomega.ContainSubstring("already escalated by session other"))
	})

	ginkgo.It("reports an empty sweep without publishing", func() {
		in := base()
		_, err := notifygate.RunRound(ctx, in, out)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(published).To(gomega.BeEmpty())
		gomega.Expect(out.String()).To(gomega.ContainSubstring("0 due"))
	})

	ginkgo.It("escalates anyway when the store is unreachable, and names the loss", func() {
		in := base(notifygate.Gate{Owner: "o", Text: "answer it", Session: "s1"})
		in.ItemsOK = false
		_, err := notifygate.RunRound(ctx, in, out)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(published).To(gomega.HaveLen(1))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("WITHOUT cross-layer de-dup"))
	})

	ginkgo.It("stamps only after a successful publish", func() {
		in := base(notifygate.Gate{Owner: "o", Text: "answer it", Session: "s1"})
		in.Items = []notifygate.Item{{"producer_id": "s1", "item_id": "i1"}}
		_, err := notifygate.RunRound(ctx, in, out)
		gomega.Expect(err).To(gomega.BeNil())
		gomega.Expect(stamped).To(gomega.Equal([]string{"i1"}))
	})

	ginkgo.It("does not re-send an earlier delivery when a later publish fails", func() {
		in := base(
			notifygate.Gate{Owner: "a", Text: "first", Session: "s1"},
			notifygate.Gate{Owner: "b", Text: "second", Session: "s2"},
		)
		calls := 0
		in.Publish = func(_ context.Context, message string) (string, error) {
			calls++
			if calls == 2 {
				return "", context.Canceled
			}
			published = append(published, message)
			return "ok", nil
		}
		_, err := notifygate.RunRound(ctx, in, out)
		gomega.Expect(err).NotTo(gomega.BeNil())
		// The first delivery must still be recorded, or it is re-sent next sweep.
		gomega.Expect(committed).To(gomega.HaveLen(1))
		for _, entry := range committed {
			gomega.Expect(entry.Text).To(gomega.Equal("first"))
		}
		gomega.Expect(strings.Join(published, "")).To(gomega.ContainSubstring("first"))
	})
})
