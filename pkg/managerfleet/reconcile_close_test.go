// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet_test

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/managerfleet"
	"github.com/bborbe/claude-supervisor/pkg/sessionterminate"
)

// namedSessionCloser records which closer was reached and answers closed.
type namedSessionCloser struct {
	name string
	seen *[]string
}

func (c namedSessionCloser) Close(_ context.Context, sessionID string) (string, string, error) {
	*c.seen = append(*c.seen, c.name+":"+sessionID)
	return "", "", nil
}

var _ = ginkgo.Describe("the stopper's guarded close legs", func() {
	var seen []string

	ginkgo.BeforeEach(func() { seen = nil })

	stopper := func() *managerfleet.Stopper {
		return &managerfleet.Stopper{
			Driver:             &managerfleet.Driver{},
			Closer:             namedSessionCloser{name: "plain", seen: &seen},
			OperatorStopCloser: namedSessionCloser{name: "stop", seen: &seen},
		}
	}

	ginkgo.It("CloseStopGuarded uses the operator-stop closer and takes the slot", func() {
		result, _ := stopper().CloseStopGuarded(context.Background(), "task", "sid-1")
		gomega.Expect(result).To(gomega.Equal(managerfleet.StopClosed))
		gomega.Expect(seen).To(gomega.Equal([]string{"stop:sid-1"}))
	})

	ginkgo.It("CloseGuarded keeps the plain closer", func() {
		result, _ := stopper().CloseGuarded(context.Background(), "task", "sid-2")
		gomega.Expect(result).To(gomega.Equal(managerfleet.StopClosed))
		gomega.Expect(seen).To(gomega.Equal([]string{"plain:sid-2"}))
	})

	ginkgo.It("CloseStopGuarded falls back to the plain closer when none is wired", func() {
		s := stopper()
		s.OperatorStopCloser = nil
		result, _ := s.CloseStopGuarded(context.Background(), "task", "sid-3")
		gomega.Expect(result).To(gomega.Equal(managerfleet.StopClosed))
		gomega.Expect(seen).To(gomega.Equal([]string{"plain:sid-3"}))
	})

	ginkgo.It("CloseStopForced kills a busy wrapper child with no busy-target guard", func() {
		vault := &stopVaultCLI{sessionID: "sid-busy"}
		children := &fakeChildren{sessions: map[string]*pkg.Session{
			"sid-busy": {ID: "sid-busy", State: pkg.StateGenerating, PendingTurns: 2},
		}}
		s := &managerfleet.Stopper{
			Driver:   &managerfleet.Driver{},
			VaultCLI: vault,
			Closer:   namedSessionCloser{name: "plain", seen: &seen},
			Children: children,
		}
		result, detail := s.CloseStopForced(context.Background(), "sid-busy")
		gomega.Expect(result).To(gomega.Equal(managerfleet.StopClosed))
		gomega.Expect(detail).To(gomega.ContainSubstring("killed (forced"))
		gomega.Expect(children.stopped).To(gomega.Equal([]string{"sid-busy"}))
		gomega.Expect(seen).To(gomega.BeEmpty())
		gomega.Expect(vault.calls).To(gomega.BeEmpty(), "the forced close writes nothing to the page")
	})

	ginkgo.It("CloseStopForced falls through to the terminator for a non-child session", func() {
		terminator := &fakeTerminator{result: sessionterminate.Result{
			Result: sessionterminate.ResultTerminated,
			Detail: "sent SIGTERM to pid 42",
		}}
		s := &managerfleet.Stopper{
			Driver:     &managerfleet.Driver{},
			Children:   &fakeChildren{sessions: map[string]*pkg.Session{}},
			Terminator: terminator,
		}
		result, _ := s.CloseStopForced(context.Background(), "sid-tab")
		gomega.Expect(result).To(gomega.Equal(managerfleet.StopClosed))
		gomega.Expect(terminator.calls).To(gomega.Equal([]string{"sid-tab"}))
	})
})
