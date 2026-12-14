// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionterminate_test

import (
	"context"
	stderrors "errors"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
	"github.com/bborbe/claude-supervisor/pkg/sessionterminate"
)

// fakeRegistry answers Read from a fixed table. ok false is "the registry could
// not be read", which is a different fact from an empty table.
type fakeRegistry struct {
	entries map[string]sessionidentity.Entry
	ok      bool
}

func (r *fakeRegistry) Read() (map[string]sessionidentity.Entry, bool) {
	return r.entries, r.ok
}

// fakeSignaler records every pid it was asked to signal.
type fakeSignaler struct {
	signalled []int
	err       error
}

func (s *fakeSignaler) Signal(pid int) error {
	s.signalled = append(s.signalled, pid)
	return s.err
}

// alive builds the three-state Alive pointer an entry carries.
func alive(value bool) *bool { return &value }

// entry builds one registry entry. The session id is the map key, not a field of
// the entry.
func entry(pid int, name string, live *bool) sessionidentity.Entry {
	return sessionidentity.Entry{PID: pid, Name: name, Alive: live}
}

// newTerminator wires a terminator over a fixed registry and a recording
// signaler.
func newTerminator(
	entries map[string]sessionidentity.Entry, ok bool,
) (*sessionterminate.Terminator, *fakeSignaler) {
	signaler := &fakeSignaler{}
	terminator := &sessionterminate.Terminator{
		Registry: &fakeRegistry{entries: entries, ok: ok},
		Signaler: signaler,
		Logf:     func(string) {},
	}
	return terminator, signaler
}

var _ = Describe("Terminate", func() {
	It("signals the pid of the named session", func() {
		terminator, signaler := newTerminator(map[string]sessionidentity.Entry{
			"session-a": entry(4242, "Task A", alive(true)),
		}, true)

		result := terminator.Terminate(context.Background(), "session-a", "")

		Expect(signaler.signalled).To(Equal([]int{4242}))
		Expect(result.Result).To(Equal(sessionterminate.ResultTerminated))
		Expect(result.Terminated).To(BeTrue())
		Expect(result.SessionID).To(Equal("session-a"))
		Expect(result.PID).To(Equal(4242))
	})

	// The launch fallback: a card whose launch has not recorded a session id yet
	// still has a tab title, and the registry is the join from that title back to
	// the id.
	It("falls back to the one session registered under the name", func() {
		terminator, signaler := newTerminator(map[string]sessionidentity.Entry{
			"session-b": entry(5252, "Starting Task", alive(true)),
		}, true)

		result := terminator.Terminate(context.Background(), "", "Starting Task")

		Expect(signaler.signalled).To(Equal([]int{5252}))
		Expect(result.Result).To(Equal(sessionterminate.ResultTerminated))
		Expect(result.SessionID).To(Equal("session-b"))
	})

	It("prefers the session id over the name", func() {
		terminator, signaler := newTerminator(map[string]sessionidentity.Entry{
			"session-c": entry(6262, "Task C", alive(true)),
			"session-d": entry(7272, "Task C", alive(true)),
		}, true)

		result := terminator.Terminate(context.Background(), "session-d", "Task C")

		Expect(signaler.signalled).To(Equal([]int{7272}))
		Expect(result.SessionID).To(Equal("session-d"))
	})

	// A name two sessions answer to is refused rather than guessed, exactly as
	// the board's own name resolution refuses it.
	It("refuses an ambiguous name and signals nothing", func() {
		terminator, signaler := newTerminator(map[string]sessionidentity.Entry{
			"session-e": entry(8282, "Same Title", alive(true)),
			"session-f": entry(9292, "Same Title", alive(true)),
		}, true)

		result := terminator.Terminate(context.Background(), "", "Same Title")

		Expect(signaler.signalled).To(BeEmpty())
		Expect(result.Result).To(Equal(sessionterminate.ResultRefusedAmbiguousName))
		Expect(result.Terminated).To(BeFalse())
	})

	It("refuses a session the registry does not list", func() {
		terminator, signaler := newTerminator(map[string]sessionidentity.Entry{
			"session-g": entry(1234, "Task G", alive(true)),
		}, true)

		result := terminator.Terminate(context.Background(), "session-missing", "")

		Expect(signaler.signalled).To(BeEmpty())
		Expect(result.Result).To(Equal(sessionterminate.ResultRefusedUnknownSession))
		Expect(result.Terminated).To(BeFalse())
	})

	// The identity check is what makes a pid safe to signal: a pid the OS
	// recycled belongs to another process, and signalling it would kill an
	// unrelated session.
	It("reports already-gone without signalling when the pid is not this session's", func() {
		terminator, signaler := newTerminator(map[string]sessionidentity.Entry{
			"session-h": entry(5678, "Task H", alive(false)),
		}, true)

		result := terminator.Terminate(context.Background(), "session-h", "")

		Expect(signaler.signalled).To(BeEmpty())
		Expect(result.Result).To(Equal(sessionterminate.ResultAlreadyGone))
		Expect(result.Terminated).To(BeFalse())
	})

	// nil Alive is "cannot tell", never "dead": the pid is occupied but the record
	// carries no comparable start time.
	It("refuses a pid whose identity cannot be proven", func() {
		terminator, signaler := newTerminator(map[string]sessionidentity.Entry{
			"session-i": entry(6789, "Task I", nil),
		}, true)

		result := terminator.Terminate(context.Background(), "session-i", "")

		Expect(signaler.signalled).To(BeEmpty())
		Expect(result.Result).To(Equal(sessionterminate.ResultRefusedIdentityUnproven))
		Expect(result.Terminated).To(BeFalse())
	})

	// An unreadable registry is "cannot tell", and answering it as
	// nothing-to-terminate would make a take-over a silent no-op.
	It("refuses when the registry cannot be read", func() {
		terminator, signaler := newTerminator(nil, false)

		result := terminator.Terminate(context.Background(), "session-j", "")

		Expect(signaler.signalled).To(BeEmpty())
		Expect(result.Result).To(Equal(sessionterminate.ResultRefusedRegistryUnreadable))
		Expect(result.Terminated).To(BeFalse())
	})

	// The process can exit between the registry read and the signal, which is a
	// success-shaped outcome rather than a failure.
	It("reports already-gone when the process died before the signal", func() {
		terminator, signaler := newTerminator(map[string]sessionidentity.Entry{
			"session-k": entry(7890, "Task K", alive(true)),
		}, true)
		signaler.err = os.ErrProcessDone

		result := terminator.Terminate(context.Background(), "session-k", "")

		Expect(signaler.signalled).To(Equal([]int{7890}))
		Expect(result.Result).To(Equal(sessionterminate.ResultAlreadyGone))
		Expect(result.Terminated).To(BeFalse())
	})

	It("refuses when the signal is rejected", func() {
		terminator, signaler := newTerminator(map[string]sessionidentity.Entry{
			"session-l": entry(8901, "Task L", alive(true)),
		}, true)
		signaler.err = stderrors.New("operation not permitted")

		result := terminator.Terminate(context.Background(), "session-l", "")

		Expect(result.Result).To(Equal(sessionterminate.ResultRefusedSignalFailed))
		Expect(result.Terminated).To(BeFalse())
		Expect(result.Detail).To(ContainSubstring("operation not permitted"))
	})
})

var _ = Describe("TerminateSession", func() {
	It("answers JSON carrying the token", func() {
		terminator, _ := newTerminator(map[string]sessionidentity.Entry{
			"session-m": entry(9012, "Task M", alive(true)),
		}, true)

		out, err := terminator.TerminateSession(
			context.Background(), []byte(`{"session_id":"session-m"}`))

		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(ContainSubstring(`"result":"terminated"`))
		Expect(string(out)).To(ContainSubstring(`"terminated":true`))
	})

	It("rejects a body that is not JSON", func() {
		terminator, signaler := newTerminator(nil, true)

		_, err := terminator.TerminateSession(context.Background(), []byte(`not json`))

		Expect(err).To(HaveOccurred())
		Expect(stderrors.Is(err, pkg.ErrInvalidTerminateRequest)).To(BeTrue())
		Expect(signaler.signalled).To(BeEmpty())
	})

	// A request naming neither target has nothing to terminate; answering it with
	// a refusal token would read as "the session was not found".
	It("rejects a body naming neither a session id nor a name", func() {
		terminator, signaler := newTerminator(nil, true)

		_, err := terminator.TerminateSession(context.Background(), []byte(`{}`))

		Expect(err).To(HaveOccurred())
		Expect(stderrors.Is(err, pkg.ErrInvalidTerminateRequest)).To(BeTrue())
		Expect(signaler.signalled).To(BeEmpty())
	})
})
