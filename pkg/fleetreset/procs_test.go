// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset_test

import (
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

var _ = Describe("fleet-reset process helpers", func() {
	It("protects this process and its parent before any ps walk", func() {
		// A ps that always fails: the smallest protected set must still hold both.
		deps := fleetreset.ProcDeps{
			Self: 100, Parent: 50,
			Run:   func([]string) (string, int, error) { return "", 1, errors.New("ps failed") },
			Kill0: func(int) (bool, error) { return true, nil },
		}
		Expect(fleetreset.OwnPids(deps)).To(Equal(map[int]bool{100: true, 50: true}))
	})

	It("walks the ancestors and stops at 1 or a cycle", func() {
		parents := map[string]string{"50": "20", "20": "1"}
		deps := fleetreset.ProcDeps{
			Self: 100, Parent: 50,
			Run: func(args []string) (string, int, error) {
				return parents[args[3]], 0, nil
			},
			Kill0: func(int) (bool, error) { return true, nil },
		}
		Expect(fleetreset.OwnPids(deps)).To(Equal(map[int]bool{100: true, 50: true, 20: true}))
	})

	It("reports a ZOMBIE as not alive", func() {
		// ⚠️ The case the seam exists for: kill(pid, 0) succeeds, so only the STATE
		// separates a zombie from a running process. A false "alive" burns the grace
		// window and reports SURVIVED on every kill.
		deps := fleetreset.ProcDeps{
			Self: 1, Parent: 0,
			Run:   func([]string) (string, int, error) { return "Z+", 0, nil },
			Kill0: func(int) (bool, error) { return true, nil },
		}
		Expect(fleetreset.PidAlive(deps, 42)).To(BeFalse())
	})

	It("reports a running process as alive and a missing one as not", func() {
		running := fleetreset.ProcDeps{
			Run:   func([]string) (string, int, error) { return "S+", 0, nil },
			Kill0: func(int) (bool, error) { return true, nil },
		}
		Expect(fleetreset.PidAlive(running, 42)).To(BeTrue())

		missing := fleetreset.ProcDeps{
			Run:   func([]string) (string, int, error) { return "", 1, nil },
			Kill0: func(int) (bool, error) { return false, nil },
		}
		Expect(fleetreset.PidAlive(missing, 42)).To(BeFalse())
	})

	It("answers alive when the state read fails, because an unread process is not proven dead", func() {
		deps := fleetreset.ProcDeps{
			Run:   func([]string) (string, int, error) { return "", 1, errors.New("ps failed") },
			Kill0: func(int) (bool, error) { return true, nil },
		}
		Expect(fleetreset.PidAlive(deps, 42)).To(BeTrue())
	})

	It("reads comm, or empty when it cannot", func() {
		deps := fleetreset.ProcDeps{
			Run: func([]string) (string, int, error) { return "claude\n", 0, nil },
		}
		Expect(fleetreset.ProcComm(deps, 42)).To(Equal("claude"))
		failing := fleetreset.ProcDeps{
			Run: func([]string) (string, int, error) { return "", 1, errors.New("ps failed") },
		}
		Expect(fleetreset.ProcComm(failing, 42)).To(BeEmpty())
	})
})
