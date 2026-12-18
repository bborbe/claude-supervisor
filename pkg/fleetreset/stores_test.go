// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset_test

import (
	"errors"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

var _ = Describe("fleet-reset stores, wait and lock", func() {
	It("derives every store from one root", func() {
		s := fleetreset.NewStores("/r")
		Expect(s.Sessions).To(Equal(filepath.Join("/r", "sessions")))
		Expect(s.State).To(Equal(filepath.Join("/r", "state")))
		Expect(s.WorkerManager).To(Equal(filepath.Join("/r", "state", "worker-manager")))
		Expect(s.OpenItems).To(Equal(filepath.Join("/r", "state", "open-items")))
		Expect(s.Holds).To(Equal(filepath.Join("/r", "state", "session-holds.json")))
		Expect(s.Snapshot).To(Equal(filepath.Join("/r", "state", "fleet-snapshot.json")))
		Expect(s.Lock).To(Equal(filepath.Join("/r", "state", "fleet-reset.lock")))
	})

	It("reports gone as soon as the pid leaves", func() {
		now := 0.0
		alive := true
		deps := fleetreset.WaitDeps{
			Now:      func() float64 { return now },
			Sleep:    func(s float64) { now += s; alive = false },
			PidAlive: func(int) bool { return alive },
		}
		Expect(fleetreset.WaitGone(deps, 42, 5)).To(BeTrue())
	})

	It("checks ONCE more after the deadline, so an exit on the last poll is not a survivor", func() {
		// ⚠️ Returning the loop's last reading instead would race the timeout and report
		// SURVIVED for a process that had already exited.
		now := 0.0
		calls := 0
		deps := fleetreset.WaitDeps{
			Now:      func() float64 { return now },
			Sleep:    func(s float64) { now += s },
			PidAlive: func(int) bool { calls++; return calls < 3 },
		}
		Expect(fleetreset.WaitGone(deps, 42, 0.15)).To(BeTrue())
	})

	It("reports a survivor when the pid never leaves", func() {
		now := 0.0
		deps := fleetreset.WaitDeps{
			Now:      func() float64 { return now },
			Sleep:    func(s float64) { now += s },
			PidAlive: func(int) bool { return true },
		}
		Expect(fleetreset.WaitGone(deps, 42, 0.25)).To(BeFalse())
	})

	It("takes NO lock in a dry run", func() {
		// ⚠️ Creating the lock file is itself a write, and a dry run must not write.
		acquired := false
		deps := fleetreset.LockDeps{Acquire: func(string) (func(), error) {
			acquired = true
			return func() {}, nil
		}}
		release, err := fleetreset.Lock(deps, "/r/lock", true)
		Expect(err).To(BeNil())
		Expect(acquired).To(BeFalse())
		release()
	})

	It("takes the lock when not a dry run, creates its parent, and propagates its error", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "state", "fleet-reset.lock")
		acquired := false
		deps := fleetreset.LockDeps{Acquire: func(string) (func(), error) {
			acquired = true
			return func() {}, nil
		}}
		release, err := fleetreset.Lock(deps, path, false)
		Expect(err).To(BeNil())
		Expect(acquired).To(BeTrue())
		release()
		_, statErr := os.Stat(filepath.Dir(path))
		Expect(statErr).To(BeNil(), "the state parent is created")

		failing := fleetreset.LockDeps{Acquire: func(string) (func(), error) {
			return nil, errors.New("flock failed")
		}}
		_, err = fleetreset.Lock(failing, path, false)
		Expect(err).To(HaveOccurred())
	})
})
