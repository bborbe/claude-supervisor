// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset_test

import (
	"bytes"
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

var _ = Describe("fleet-reset main", func() {
	var out *bytes.Buffer
	var read bool

	// deps records whether ANY read happened, so a refusal can be asserted to have read
	// nothing.
	deps := func(survivors []fleetreset.Survivor, vaults []fleetreset.VaultRef) fleetreset.MainDeps {
		read = false
		return fleetreset.MainDeps{
			Stores:     fleetreset.NewStores,
			TaskVaults: func([]string) []fleetreset.VaultRef { return vaults },
			Stop: func(fleetreset.Stores, bool, float64) ([]string, []fleetreset.Survivor, int) {
				read = true
				return []string{"   stopped x"}, survivors, 0
			},
			ClearDir:   func(string, bool) (int, int) { return 0, 0 },
			ClearFile:  func(string, int, bool) (int, int) { return 0, 0 },
			CountHolds: func(string) int { return 0 },
			FileCount:  func(string) int { return 0 },
			Registry:   func(string) []fleetreset.RegistryEntry { return nil },
			Snapshot:   func(fleetreset.Stores, []string) *fleetreset.LinkState { return &fleetreset.LinkState{} },
			Sessions:   func(context.Context, []fleetreset.VaultRef) ([]string, error) { return nil, nil },
			Strip: func(context.Context, []fleetreset.VaultRef, bool, *fleetreset.LinkState) (int, int, int, error) {
				return 0, 0, 0, nil
			},
			Out: out,
		}
	}

	BeforeEach(func() { out = &bytes.Buffer{} })

	It("refuses without the confirm token and reads NOTHING", func() {
		// ⚠️ A destructive verb that reports counts before refusing has told the operator
		// the fleet is there and then declined to act on it.
		code := fleetreset.Main(fleetreset.Args{Root: "/r", Confirm: "wrong"}, deps(nil, nil))
		Expect(code).To(Equal(2))
		Expect(read).To(BeFalse(), "nothing was read")
		Expect(out.String()).To(ContainSubstring(
			"❌ fleet-reset: refusing to act without --confirm fleet-reset. " +
				"Nothing was changed. Run --dry-run first to see the plan."))
	})

	It("accepts a dry run without the token", func() {
		code := fleetreset.Main(fleetreset.Args{Root: "/r", DryRun: true}, deps(nil, nil))
		Expect(code).To(Equal(0))
		Expect(read).To(BeTrue(), "a dry run does read, it just writes nothing")
		Expect(out.String()).To(ContainSubstring("dry-run"))
	})

	It("refuses an invalid destructive root", func() {
		Expect(fleetreset.Main(fleetreset.Args{Root: "/", Confirm: fleetreset.ConfirmToken},
			deps(nil, nil))).To(Equal(2))
		Expect(fleetreset.Main(fleetreset.Args{Root: "relative", Confirm: fleetreset.ConfirmToken},
			deps(nil, nil))).To(Equal(2))
		Expect(fleetreset.Main(fleetreset.Args{Root: "", Confirm: fleetreset.ConfirmToken},
			deps(nil, nil))).To(Equal(2))
	})

	It("refuses --strip-task-links with no task directory", func() {
		code := fleetreset.Main(fleetreset.Args{
			Root: "/r", Confirm: fleetreset.ConfirmToken, StripTaskLinks: true,
		}, deps(nil, nil))
		Expect(code).To(Equal(2))
		Expect(out.String()).To(ContainSubstring("no task directory"))
	})

	It("exits 3 when a pid survived, and 0 when none did", func() {
		Expect(fleetreset.Main(fleetreset.Args{Root: "/r", Confirm: fleetreset.ConfirmToken},
			deps(nil, nil))).To(Equal(0))
		Expect(fleetreset.Main(fleetreset.Args{Root: "/r", Confirm: fleetreset.ConfirmToken},
			deps([]fleetreset.Survivor{{Path: "/p", PID: 42, Label: "x"}}, nil))).To(Equal(3),
			"a survivor must not read as a clean reset, and 1 is the store-failure code")
	})

	It("prints the state-only note when the strip was not requested", func() {
		fleetreset.Main(fleetreset.Args{Root: "/r", DryRun: true}, deps(nil, nil))
		Expect(out.String()).To(ContainSubstring("NOT requested"))
	})

	It("reports survivors and runs the strip even when a store failed, then exits 1", func() {
		d := deps([]fleetreset.Survivor{{Path: "/p", PID: 42, Label: "x"}}, []fleetreset.VaultRef{{Name: "v", Dir: "/tasks"}})
		d.ClearFile = func(string, int, bool) (int, int) { return 1, 1 }
		stripRan := false
		d.Strip = func(context.Context, []fleetreset.VaultRef, bool, *fleetreset.LinkState) (int, int, int, error) {
			stripRan = true
			return 0, 0, 0, nil
		}
		code := fleetreset.Main(fleetreset.Args{
			Root: "/r", Confirm: fleetreset.ConfirmToken, StripTaskLinks: true,
		}, d)
		Expect(code).To(Equal(1))
		Expect(stripRan).To(BeTrue())
		Expect(out.String()).To(ContainSubstring("survived the stop"))
	})

	It("exits 1 when the task-link strip fails", func() {
		d := deps(nil, []fleetreset.VaultRef{{Name: "v", Dir: "/tasks"}})
		d.Strip = func(context.Context, []fleetreset.VaultRef, bool, *fleetreset.LinkState) (int, int, int, error) {
			return 1, 0, 0, errors.New("write failed")
		}
		code := fleetreset.Main(fleetreset.Args{
			Root: "/r", Confirm: fleetreset.ConfirmToken, StripTaskLinks: true,
		}, d)
		Expect(code).To(Equal(1))
		Expect(out.String()).To(ContainSubstring("task-link strip failed"))
	})
})
