// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// This file is the port's parity gate: every fixture is replayed step by step
// through `scripts/manager-liveness.py` (the reference, while it still exists) and
// through the Go port, each over its own identically seeded state tree.
//
// ⚠️ The Python leg is a REFERENCE, not a runtime dependency. It runs from a
// sandbox copy of the script and its import-time siblings, with ONE addition: a
// runner that freezes `time.time()` / `time.strftime()` at the step's instant, so
// the Go side's injected clock and the reference read the same "now". Seeded files
// carry mtimes set with utime; files a step writes are re-stamped to the step's
// instant, so a multi-step sequence ages identically on both sides.
//
// Asserted per step: exit code, stdout, and — except for usage errors, whose text
// names the program — stderr; and per step the whole state tree (names, contents,
// mtimes). When the script is deleted the leg is skipped and the pins (`wantExit`,
// `wantOut`) still hold the Go verdicts to the recorded answers.
var _ = ginkgo.Describe("the manager-liveness parity", func() {
	ctx := context.Background()
	repoRoot := func() string {
		wd, err := os.Getwd()
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		return filepath.Dir(filepath.Dir(wd))
	}()

	var previousLocal *time.Location
	ginkgo.BeforeEach(func() {
		zone, err := time.LoadLocation("Europe/Berlin")
		gomega.Expect(err).To(gomega.Not(gomega.HaveOccurred()))
		previousLocal = time.Local
		time.Local = zone
	})
	ginkgo.AfterEach(func() { time.Local = previousLocal })

	newWorld := func(fx fixture) *world {
		w := &world{root: ginkgo.GinkgoT().TempDir()}
		gomega.Expect(os.MkdirAll(w.sessions(), 0o755)).To(gomega.Succeed())
		if fx.setup != nil {
			fx.setup(w)
		}
		return w
	}

	substitute := func(w *world, args []string) []string {
		out := make([]string, len(args))
		for index, arg := range args {
			out[index] = strings.ReplaceAll(arg, "{vault}", w.vault())
		}
		return out
	}

	// The retirement is ASSERTED, not left to a silent skip: `defer-date.py` is deleted,
	// so every fixture below runs its Go assertions alone. This spec makes that visible
	// in the spec list, and fails if the reference ever comes back without this note
	// being reconsidered.
	ginkgo.It("retires the Python reference parity — defer-date.py is deleted", func() {
		gomega.Expect(newPythonSandbox(repoRoot)).To(gomega.BeNil(),
			"the Python reference is gone; the fixtures below run Go-only by design")
	})

	for _, fx := range allFixtures() {
		ginkgo.It(fx.name, func() {
			sandbox := newPythonSandbox(repoRoot)
			goWorld := newWorld(fx)
			var pyWorld *world
			if sandbox != nil {
				pyWorld = newWorld(fx)
			}
			for index, s := range fx.steps {
				goStep, pyStep := s, s
				goStep.args = substitute(goWorld, s.args)
				got := runGo(ctx, goWorld, fx, goStep)
				settle(goWorld, s.at)
				got.files = snapshot(goWorld)
				got = got.normalize(goWorld)

				if s.wantExit >= 0 {
					gomega.Expect(got.exit).To(gomega.Equal(s.wantExit),
						"step %d %v: exit pin (stderr=%q)", index, goStep.args, got.stderr)
				}
				if s.wantOut != "" {
					gomega.Expect(got.stdout).To(gomega.HavePrefix(s.wantOut),
						"step %d %v: stdout pin", index, goStep.args)
				}
				if sandbox == nil {
					continue
				}
				pyStep.args = substitute(pyWorld, s.args)
				want := sandbox.run(ctx, pyWorld, fx, pyStep)
				settle(pyWorld, s.at)
				want.files = snapshot(pyWorld)
				want = want.normalize(pyWorld)

				label := func(what string) string {
					return what + ": fixture=" + fx.name + " step=" + string(rune('0'+index)) + " args=" + strings.Join(goStep.args, " ")
				}
				gomega.Expect(got.exit).To(gomega.Equal(want.exit), label("exit code"))
				gomega.Expect(got.stdout).To(gomega.Equal(want.stdout), label("stdout"))
				if want.exit != 2 {
					gomega.Expect(got.stderr).To(gomega.Equal(want.stderr), label("stderr"))
				}
				gomega.Expect(sortedKeys(got.files)).To(gomega.Equal(sortedKeys(want.files)), label("state file set"))
				for _, name := range sortedKeys(want.files) {
					gomega.Expect(got.files[name]).To(gomega.Equal(want.files[name]), label("state file "+name))
				}
			}
		})
	}
})
