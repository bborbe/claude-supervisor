// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset_test

import (
	"bytes"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

var _ = Describe("fleet-reset main", func() {
	var out *bytes.Buffer
	var read bool

	// deps records whether ANY read happened, so a refusal can be asserted to have read
	// nothing.
	deps := func(survivors []fleetreset.Survivor, dirs []string) fleetreset.MainDeps {
		read = false
		return fleetreset.MainDeps{
			Stores:   fleetreset.NewStores,
			TaskDirs: func([]string) []string { return dirs },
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
			Strip:      func([]string, bool, *fleetreset.LinkState) (int, int, int) { return 0, 0, 0 },
			Out:        out,
		}
	}

	BeforeEach(func() { out = &bytes.Buffer{} })

	It("refuses without the confirm token and reads NOTHING", func() {
		// ⚠️ A destructive verb that reports counts before refusing has told the operator
		// the fleet is there and then declined to act on it.
		code := fleetreset.Main(fleetreset.Args{Root: "/r", Confirm: "wrong"}, deps(nil, nil))
		Expect(code).To(Equal(2))
		Expect(read).To(BeFalse(), "nothing was read")
		Expect(out.String()).To(ContainSubstring("refusing to act"))
	})

	It("accepts a dry run without the token", func() {
		code := fleetreset.Main(fleetreset.Args{Root: "/r", DryRun: true}, deps(nil, nil))
		Expect(code).To(Equal(0))
		Expect(read).To(BeTrue(), "a dry run does read, it just writes nothing")
		Expect(out.String()).To(ContainSubstring("dry-run"))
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
})
