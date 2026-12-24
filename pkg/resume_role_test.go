// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	stderrors "errors"
	"os"
	"path/filepath"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// resumeRoleLedger serves fixed rows for the resume-role specs.
type resumeRoleLedger struct {
	rows []LedgerRow
	err  error
}

func (l *resumeRoleLedger) Rows(context.Context) ([]LedgerRow, error) {
	return l.rows, l.err
}

func (l *resumeRoleLedger) Post(context.Context, string, LedgerRow) error { return nil }

func (l *resumeRoleLedger) Patch(context.Context, string, LedgerPatch) error { return nil }

// A resume that names no role must run — and post its record — under the role
// the session was spawned with. The attention controller's headless answer
// delivery resumes through POST /api/1.0/sessions with only `resume` and `cwd`,
// so without this the record carried no role while the ledger row read `agent`,
// and the session-record comparison counted `ledger.role` on every pass the
// record stayed live (measured 2026-12-23/24 on two headless sessions).
var _ = ginkgo.Describe("Spawn resume role", func() {
	var (
		ctx      context.Context
		dir      string
		exit     string
		resumed  string
	)

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		dir = ginkgo.GinkgoT().TempDir()
		resumed = newID()
		exit = filepath.Join(dir, "exit.sh")
		gomega.Expect(os.WriteFile(exit, []byte("#!/bin/sh\nexit 0\n"), 0o700)).To(gomega.Succeed())
	})

	newSupervisor := func(ledger LedgerReader) *supervisor {
		s, ok := NewSupervisor(
			exit,
			libtime.NewCurrentDateTime(),
			"http://localhost:0",
			NewSessionStore(ginkgo.GinkgoT().TempDir()),
		).(*supervisor)
		gomega.Expect(ok).To(gomega.BeTrue())
		s.ledger = ledger
		return s
	}

	waitExited := func(s *supervisor, id string) {
		gomega.Eventually(func() State {
			session, err := s.Get(ctx, id)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			return session.State
		}, "5s").Should(gomega.Equal(StateExited))
	}

	ginkgo.It("reads the role from the resumed session's ledger row when the spawn names none", func() {
		s := newSupervisor(&resumeRoleLedger{rows: []LedgerRow{{SessionID: resumed, Role: RoleManager}}})
		session, err := s.Spawn(ctx, SpawnOptions{Cwd: dir, Resume: resumed})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(session.Role).To(gomega.Equal(RoleManager))
		waitExited(s, resumed)
	})

	ginkgo.It("keeps a ledger row's agent role on an empty-role resume", func() {
		s := newSupervisor(&resumeRoleLedger{rows: []LedgerRow{{SessionID: resumed, Role: RoleAgent}}})
		session, err := s.Spawn(ctx, SpawnOptions{Cwd: dir, Resume: resumed})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(session.Role).To(gomega.Equal(RoleAgent))
		waitExited(s, resumed)
	})

	ginkgo.It("defaults to agent when the ledger holds no row for the resumed session", func() {
		s := newSupervisor(&resumeRoleLedger{})
		session, err := s.Spawn(ctx, SpawnOptions{Cwd: dir, Resume: resumed})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(session.Role).To(gomega.Equal(RoleAgent))
		waitExited(s, resumed)
	})

	ginkgo.It("defaults to agent when the ledger read fails", func() {
		s := newSupervisor(&resumeRoleLedger{err: stderrors.New("store down")})
		session, err := s.Spawn(ctx, SpawnOptions{Cwd: dir, Resume: resumed})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(session.Role).To(gomega.Equal(RoleAgent))
		waitExited(s, resumed)
	})

	ginkgo.It("keeps an explicit role over the ledger row", func() {
		s := newSupervisor(&resumeRoleLedger{rows: []LedgerRow{{SessionID: resumed, Role: RoleManager}}})
		session, err := s.Spawn(ctx, SpawnOptions{Cwd: dir, Resume: resumed, Role: RoleHuman})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(session.Role).To(gomega.Equal(RoleHuman))
		waitExited(s, resumed)
	})

	ginkgo.It("ignores an unknown role word in the ledger row", func() {
		s := newSupervisor(&resumeRoleLedger{rows: []LedgerRow{{SessionID: resumed, Role: "worker"}}})
		session, err := s.Spawn(ctx, SpawnOptions{Cwd: dir, Resume: resumed})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(session.Role).To(gomega.Equal(RoleAgent))
		waitExited(s, resumed)
	})
})
