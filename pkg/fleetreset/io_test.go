// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreset_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
)

var _ = Describe("fleet-reset filesystem helpers", func() {
	var dir string

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
	})

	It("counts only *.json files directly in the directory", func() {
		Expect(os.WriteFile(filepath.Join(dir, "a.json"), []byte("{}"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "b.json"), []byte("{}"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "c.txt"), []byte("x"), 0o644)).To(Succeed())
		// ⚠️ A DIRECTORY named *.json counts in both implementations — Python's glob matches
		// it by name and so does filepath.Glob. The expectation is 3, not 2, and I wrote 2
		// first: the port was right and my test encoded a belief about glob that is false.
		Expect(os.Mkdir(filepath.Join(dir, "sub.json"), 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, ".hidden.json"), []byte("{}"), 0o644)).To(Succeed())
		Expect(fleetreset.CountJSONs(dir)).To(Equal(3), "dotfiles are skipped like Python glob")
	})

	It("counts hold ENTRIES, not the file, and an absent store as zero", func() {
		Expect(fleetreset.CountHolds(filepath.Join(dir, "missing.json"))).To(Equal(0))
		path := filepath.Join(dir, "holds.json")
		Expect(os.WriteFile(path, []byte(`{"holds":{"a":{},"b":{}}}`), 0o644)).To(Succeed())
		Expect(fleetreset.CountHolds(path)).To(Equal(2), "two entries, not one file")
		Expect(os.WriteFile(path, []byte(`{"holds":[]}`), 0o644)).To(Succeed())
		Expect(fleetreset.CountHolds(path)).To(Equal(0), "a list is not a holds map")
	})

	It("reads an unreadable or non-object JSON as an empty map", func() {
		Expect(fleetreset.ReadJSON(filepath.Join(dir, "nope.json"))).To(BeEmpty())
		path := filepath.Join(dir, "bad.json")
		Expect(os.WriteFile(path, []byte("not json"), 0o644)).To(Succeed())
		Expect(fleetreset.ReadJSON(path)).To(BeEmpty())
		Expect(os.WriteFile(path, []byte(`[1,2]`), 0o644)).To(Succeed())
		Expect(fleetreset.ReadJSON(path)).To(BeEmpty())
	})

	It("counts a file as 1 and an absent path as 0", func() {
		path := filepath.Join(dir, "f.json")
		Expect(fleetreset.FileCount(path)).To(Equal(0))
		Expect(os.WriteFile(path, []byte("{}"), 0o644)).To(Succeed())
		Expect(fleetreset.FileCount(path)).To(Equal(1))
	})

	It("returns parsable registry entries sorted, skipping unreadable files", func() {
		Expect(os.WriteFile(filepath.Join(dir, "b.json"), []byte(`{"sessionId":"b"}`), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"sessionId":"a"}`), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{"), 0o644)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "list.json"), []byte("[]"), 0o644)).To(Succeed())
		entries := fleetreset.RegistryEntries(dir)
		Expect(entries).To(HaveLen(2))
		Expect(filepath.Base(entries[0].Path)).To(Equal("a.json"), "sorted by path")
		Expect(filepath.Base(entries[1].Path)).To(Equal("b.json"))
	})
})
