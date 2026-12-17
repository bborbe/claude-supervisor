// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/bborbe/errors"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fakePaneRestarter captures the restart_session request body and answers with
// a canned reply, so a spec asserts the exact verb arguments the recreator sends.
type fakePaneRestarter struct {
	body   map[string]any
	reply  string
	err    error
	called int
}

func (f *fakePaneRestarter) RestartSession(
	_ context.Context,
	args json.RawMessage,
) ([]byte, error) {
	f.called++
	_ = json.Unmarshal(args, &f.body)
	if f.err != nil {
		return nil, f.err
	}
	return []byte(f.reply), nil
}

// deadPID is a pid no live process holds, so the recreator's best-effort SIGCONT
// cannot signal anything real in a test.
const deadPID = 999999

var _ = ginkgo.Describe("NewKeepalivePaneRecreator", func() {
	ctx := context.Background()

	writeRecord := func(dir, sessionID, content string) {
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, sessionID+".json"), []byte(content), 0o600,
		)).To(gomega.Succeed())
	}

	// A topic manager's registration composes its loop command as the resumed
	// session's opening turn, and the reply's pane_id is returned to the sender.
	ginkgo.It("restarts in interactive mode with the topic loop prompt and returns the pane id", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRecord(dir, "s1", `{"subject":"Fleet Services Have One Owner Each","branch":"topic"}`)
		restarter := &fakePaneRestarter{reply: `{"session_id":"s1","pane_id":"42"}`}
		registry := stubRegistry{entries: []RegistryEntry{{PID: deadPID, SessionID: "s1"}}}

		paneID, err := NewKeepalivePaneRecreator(restarter, registry, dir)(ctx, "s1")

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(paneID).To(gomega.Equal("42"))
		gomega.Expect(restarter.called).To(gomega.Equal(1))
		gomega.Expect(restarter.body).To(gomega.Equal(map[string]any{
			"session_id": "s1",
			"mode":       RestartModeInteractive,
			"prompt":     `/supervisor:topic-loop "Fleet Services Have One Owner Each"`,
			"reason":     "lapse",
		}))
	})

	ginkgo.It("composes the goal loop prompt for a goal branch", func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeRecord(dir, "s1", `{"subject":"My Goal","branch":"goal"}`)
		restarter := &fakePaneRestarter{reply: `{"pane_id":"7"}`}

		_, err := NewKeepalivePaneRecreator(restarter, stubRegistry{}, dir)(ctx, "s1")

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(restarter.body["prompt"]).To(gomega.Equal(`/supervisor:goal-loop "My Goal"`))
	})

	// A session with no worker-manager record still gets its pane re-created — an
	// interactive resume may carry no opening turn.
	ginkgo.It("sends an empty prompt when no worker-manager record exists", func() {
		dir := ginkgo.GinkgoT().TempDir()
		restarter := &fakePaneRestarter{reply: `{"pane_id":"7"}`}

		paneID, err := NewKeepalivePaneRecreator(restarter, stubRegistry{}, dir)(ctx, "s1")

		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		gomega.Expect(paneID).To(gomega.Equal("7"))
		gomega.Expect(restarter.body["prompt"]).To(gomega.Equal(""))
	})

	ginkgo.It("surfaces a restart verb error", func() {
		restarter := &fakePaneRestarter{err: errors.New(ctx, "busy-target: the target is mid-turn")}

		_, err := NewKeepalivePaneRecreator(restarter, stubRegistry{}, ginkgo.GinkgoT().TempDir())(ctx, "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("busy-target"))
	})

	ginkgo.It("refuses a reply with no pane_id", func() {
		restarter := &fakePaneRestarter{reply: `{"session_id":"s1"}`}

		_, err := NewKeepalivePaneRecreator(restarter, stubRegistry{}, ginkgo.GinkgoT().TempDir())(ctx, "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses an unparseable reply", func() {
		restarter := &fakePaneRestarter{reply: `not-json`}

		_, err := NewKeepalivePaneRecreator(restarter, stubRegistry{}, ginkgo.GinkgoT().TempDir())(ctx, "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("surfaces an unreadable registry", func() {
		restarter := &fakePaneRestarter{reply: `{"pane_id":"7"}`}
		registry := stubRegistry{err: errors.New(ctx, "registry unreadable")}

		_, err := NewKeepalivePaneRecreator(restarter, registry, ginkgo.GinkgoT().TempDir())(ctx, "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(restarter.called).To(gomega.Equal(0))
	})

	ginkgo.It("refuses a recreator wired without a restarter", func() {
		_, err := NewKeepalivePaneRecreator(nil, stubRegistry{}, ginkgo.GinkgoT().TempDir())(ctx, "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
	})

	ginkgo.It("refuses a recreator wired without a registry", func() {
		restarter := &fakePaneRestarter{reply: `{"pane_id":"7"}`}

		_, err := NewKeepalivePaneRecreator(restarter, nil, ginkgo.GinkgoT().TempDir())(ctx, "s1")

		gomega.Expect(err).To(gomega.HaveOccurred())
	})
})
