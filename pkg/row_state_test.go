// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("DeriveRowSessionState", func() {
	liveVerdict := &LivenessVerdict{SessionID: "s1", Liveness: LivenessLive, Source: "registry"}
	exitedVerdict := &LivenessVerdict{SessionID: "s1", Liveness: LivenessNotLive, Source: "child-table"}
	headlessChild := &Session{ID: "s1", State: StateIdle, Mode: string(RowSessionTypeHeadless)}
	interactiveChild := &Session{ID: "s1", State: StateIdle, Mode: string(RowSessionTypeInteractive)}
	tabEntry := &RegistryEntry{SessionID: "s1", PID: 42, Entrypoint: "cli"}

	ginkgo.DescribeTable("one row's actual session state and type",
		func(facts RowStateFacts, wantState RowSessionState, wantType RowSessionType) {
			state, sessionType := DeriveRowSessionState(facts)
			gomega.Expect(state).To(gomega.Equal(wantState))
			gomega.Expect(sessionType).To(gomega.Equal(wantType))
		},
		ginkgo.Entry("no recorded session id is no session",
			RowStateFacts{SessionID: ""},
			RowSessionStateNoSession, RowSessionType("")),
		ginkgo.Entry("an unreadable registry is unknown",
			RowStateFacts{SessionID: "s1", RegistryUnreadable: true, Verdict: liveVerdict},
			RowSessionStateUnknown, RowSessionType("")),
		ginkgo.Entry("a launch in flight is starting",
			RowStateFacts{SessionID: "s1", LaunchState: LaunchStateStarting},
			RowSessionStateStarting, RowSessionType("")),
		ginkgo.Entry("a launch in flight is starting with the page's headless mode",
			RowStateFacts{
				SessionID: "s1", LaunchState: LaunchStateStarting, Mode: string(RowSessionTypeHeadless),
			},
			RowSessionStateStarting, RowSessionTypeHeadless),
		ginkgo.Entry("a launch in flight is starting with the page's interactive mode",
			RowStateFacts{
				SessionID: "s1", LaunchState: LaunchStateStarting, Mode: string(RowSessionTypeInteractive),
			},
			RowSessionStateStarting, RowSessionTypeInteractive),
		ginkgo.Entry("a starting child row is starting with its mode",
			RowStateFacts{
				SessionID: "s1",
				Child:     &Session{ID: "s1", State: StateStarting, Mode: string(RowSessionTypeHeadless)},
			},
			RowSessionStateStarting, RowSessionTypeHeadless),
		ginkgo.Entry("a live headless child is live",
			RowStateFacts{SessionID: "s1", Verdict: liveVerdict, Child: headlessChild},
			RowSessionStateLive, RowSessionTypeHeadless),
		ginkgo.Entry("a live interactive child is live",
			RowStateFacts{SessionID: "s1", Verdict: liveVerdict, Child: interactiveChild},
			RowSessionStateLive, RowSessionTypeInteractive),
		ginkgo.Entry("a live registry tab is interactive",
			RowStateFacts{SessionID: "s1", Verdict: liveVerdict, RegistryEntry: tabEntry},
			RowSessionStateLive, RowSessionTypeInteractive),
		ginkgo.Entry("a live registry sdk-cli entry is headless",
			RowStateFacts{
				SessionID:     "s1",
				Verdict:       liveVerdict,
				RegistryEntry: &RegistryEntry{SessionID: "s1", PID: 42, Entrypoint: "sdk-cli"},
			},
			RowSessionStateLive, RowSessionTypeHeadless),
		ginkgo.Entry("a live session the page wants closed is closing",
			RowStateFacts{
				SessionID: "s1", WantsClosed: true, Verdict: liveVerdict, Child: headlessChild,
			},
			RowSessionStateClosing, RowSessionTypeHeadless),
		ginkgo.Entry("an unreadable launch state on a non-live session is unknown",
			RowStateFacts{
				SessionID: "s1", LaunchState: LaunchStateUnknown, Verdict: exitedVerdict,
			},
			RowSessionStateUnknown, RowSessionType("")),
		ginkgo.Entry("a session no source names is unknown",
			RowStateFacts{SessionID: "s1"},
			RowSessionStateUnknown, RowSessionType("")),
		ginkgo.Entry("an ended session with a record is no session",
			RowStateFacts{
				SessionID: "s1",
				Verdict:   exitedVerdict,
				Child:     &Session{ID: "s1", State: StateExited, Mode: string(RowSessionTypeHeadless)},
			},
			RowSessionStateNoSession, RowSessionType("")),
	)
})
