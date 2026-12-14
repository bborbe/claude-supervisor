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

var _ = Describe("fleet-reset clear helpers", func() {
	var dir string

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
	})

	It("reports a dry run's AFTER as 0, not the count still on disk", func() {
		// ⚠️ Printing `2 -> 2` under --dry-run describes a no-op, the opposite of the
		// plan the operator is approving.
		Expect(os.WriteFile(filepath.Join(dir, "a.json"), []byte("{}"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "b.json"), []byte("{}"), 0o644)).To(Succeed())
		before, after := fleetreset.ClearJSONDir(dir, true)
		Expect(before).To(Equal(2))
		Expect(after).To(Equal(0), "what it WOULD leave")
		Expect(fleetreset.CountJSONs(dir)).To(Equal(2), "and nothing was removed")
	})

	It("empties the directory when not a dry run", func() {
		Expect(os.WriteFile(filepath.Join(dir, "a.json"), []byte("{}"), 0o644)).To(Succeed())
		before, after := fleetreset.ClearJSONDir(dir, false)
		Expect(before).To(Equal(1))
		Expect(after).To(Equal(0))
		Expect(fleetreset.CountJSONs(dir)).To(Equal(0))
	})

	It("leaves a missing directory alone rather than failing", func() {
		before, after := fleetreset.ClearJSONDir(filepath.Join(dir, "nope"), false)
		Expect(before).To(Equal(0))
		Expect(after).To(Equal(0))
	})

	It("clears one file, reporting 0 after a dry run", func() {
		path := filepath.Join(dir, "x.json")
		Expect(os.WriteFile(path, []byte("{}"), 0o644)).To(Succeed())
		b, a := fleetreset.ClearFile(path, 1, true)
		Expect(b).To(Equal(1))
		Expect(a).To(Equal(0))
		Expect(fleetreset.FileCount(path)).To(Equal(1))

		b, a = fleetreset.ClearFile(path, 1, false)
		Expect(b).To(Equal(1))
		Expect(a).To(Equal(0))
		Expect(fleetreset.FileCount(path)).To(Equal(0))
	})

	It("returns an empty task-dir list on every failure arm", func() {
		Expect(fleetreset.TaskDirs(nil, fleetreset.TaskDirDeps{
			Run: func([]string) (string, int, error) { return "", 1, nil },
		})).To(BeEmpty(), "a failed vault-cli proves nothing")
		Expect(fleetreset.TaskDirs(nil, fleetreset.TaskDirDeps{
			Run: func([]string) (string, int, error) { return "not json", 0, nil },
		})).To(BeEmpty())
		Expect(fleetreset.TaskDirs(nil, fleetreset.TaskDirDeps{
			Run: func([]string) (string, int, error) { return "", 0, errors.New("boom") },
		})).To(BeEmpty())
	})

	It("joins each vault's path and tasks_dir, skipping incomplete entries", func() {
		dirs := fleetreset.TaskDirs(nil, fleetreset.TaskDirDeps{
			Run: func([]string) (string, int, error) {
				return `[{"path":"/v1","tasks_dir":"25 Tasks"},{"path":"/v2"},{"tasks_dir":"x"},{"path":"/v3","tasks_dir":"T"}]`, 0, nil
			},
		})
		Expect(dirs).To(Equal([]string{"/v1/25 Tasks", "/v3/T"}))
	})

	It("returns the explicit dirs verbatim, in order", func() {
		Expect(fleetreset.TaskDirs([]string{"/a", "/b"}, fleetreset.TaskDirDeps{})).To(Equal([]string{"/a", "/b"}))
	})
})
