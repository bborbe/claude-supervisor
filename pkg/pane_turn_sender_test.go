// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"

	"github.com/bborbe/errors"
	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// stubPaneJoiner scripts the pid → pane join.
type stubPaneJoiner struct {
	panes map[int]string
	err   error
}

func (s stubPaneJoiner) PanesForPIDs(context.Context, []int) (map[int]string, error) {
	return s.panes, s.err
}

// scriptedTurnSender records every turn and returns a scripted error.
type scriptedTurnSender struct {
	calls []string
	err   error
}

func (r *scriptedTurnSender) Send(_ context.Context, id string, text string) error {
	r.calls = append(r.calls, id+"|"+text)
	return r.err
}

var _ = ginkgo.Describe("FallbackTurnSender", func() {
	ctx := context.Background()

	// ⚠️ The regression this change exists for: a tab manager is live in the
	// registry with a pane but is not a child of this daemon, so the supervisor
	// answers ErrSessionNotFound and the wake turn was recorded send-failed and
	// lost (2 179 such records by 2026-12-04).
	ginkgo.It("writes through the fallback when the primary does not hold the session", func() {
		primary := &scriptedTurnSender{
			err: errors.Wrapf(ctx, ErrSessionNotFound, "unknown session %q", "mgr-1"),
		}
		fallback := &scriptedTurnSender{}

		err := (&FallbackTurnSender{Primary: primary, Fallback: fallback}).
			Send(ctx, "mgr-1", "wake")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fallback.calls).To(gomega.Equal([]string{"mgr-1|wake"}))
	})

	ginkgo.It("does not fall back on any other error", func() {
		primary := &scriptedTurnSender{err: errors.New(ctx, "stdin closed")}
		fallback := &scriptedTurnSender{}

		err := (&FallbackTurnSender{Primary: primary, Fallback: fallback}).
			Send(ctx, "mgr-1", "wake")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(fallback.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("does not fall back when the primary delivered", func() {
		primary := &scriptedTurnSender{}
		fallback := &scriptedTurnSender{}

		err := (&FallbackTurnSender{Primary: primary, Fallback: fallback}).
			Send(ctx, "mgr-1", "wake")

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(fallback.calls).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("NewPaneTurnSender", func() {
	ctx := context.Background()

	// The wake confirmation is a spinner over an empty composer — the same
	// evidence FleetPusher's wake path accepts.
	readyTabs := func() *fakeTabs {
		return &fakeTabs{before: "❯ \n", after: "✻ Thinking… (3s\n❯ \n"}
	}

	// ⚠️ A long-idle manager pane carries the dim next-prompt suggestion, which
	// `ComposerReady` refuses and `PaneIsReady` accepts. The spawn pair would
	// stall the full composer deadline and then report a false `send-failed`.
	ginkgo.It("types into a long-idle pane whose composer holds the dim suggestion", func() {
		tabs := &fakeTabs{
			before: "❯ \x1b[2mTry \"fix the tests\"\x1b[0m\n",
			after:  "✻ Thinking… (3s\n❯ \n",
		}
		sender := NewPaneTurnSender(
			stubRegistry{entries: []RegistryEntry{{SessionID: "mgr-1", PID: 42}}},
			stubPaneJoiner{panes: map[int]string{42: "pane-7"}},
			tabs,
			libtime.NewCurrentDateTime(),
		)

		gomega.Expect(sender.Send(ctx, "mgr-1", "wake")).To(gomega.Succeed())
		gomega.Expect(tabs.sent).To(gomega.Equal(map[string]int{"pane-7": 1}))
	})

	ginkgo.It("writes the turn into the pane of a live tab session", func() {
		tabs := readyTabs()
		sender := NewPaneTurnSender(
			stubRegistry{entries: []RegistryEntry{{SessionID: "mgr-1", PID: 42}}},
			stubPaneJoiner{panes: map[int]string{42: "pane-7"}},
			tabs,
			libtime.NewCurrentDateTime(),
		)

		gomega.Expect(sender.Send(ctx, "mgr-1", "wake")).To(gomega.Succeed())
		gomega.Expect(tabs.sent).To(gomega.Equal(map[string]int{"pane-7": 1}))
	})

	ginkgo.It("reports a session that is not live in the registry", func() {
		sender := NewPaneTurnSender(
			stubRegistry{},
			stubPaneJoiner{},
			readyTabs(),
			libtime.NewCurrentDateTime(),
		)

		err := sender.Send(ctx, "mgr-1", "wake")

		gomega.Expect(stderrors.Is(err, ErrSessionNotFound)).To(gomega.BeTrue())
	})

	ginkgo.It("reports a session with no pane", func() {
		sender := NewPaneTurnSender(
			stubRegistry{entries: []RegistryEntry{{SessionID: "mgr-1", PID: 42}}},
			stubPaneJoiner{panes: map[int]string{}},
			readyTabs(),
			libtime.NewCurrentDateTime(),
		)

		err := sender.Send(ctx, "mgr-1", "wake")

		gomega.Expect(stderrors.Is(err, ErrKeepaliveNoPane)).To(gomega.BeTrue())
	})
})
