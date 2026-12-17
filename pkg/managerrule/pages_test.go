// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerrule

import (
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("pages", func() {
	It("finds an agent-color record that straddles a read-window boundary", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "transcript.jsonl")
		content := strings.Repeat("x", 100) + "\n" + `{"type":"agent-color","agentColor":"orange"}` + "\n"
		Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
		colour, ok := BoundedLastColour(path, 20, 1024)
		Expect(ok).To(BeTrue())
		Expect(colour).To(Equal("orange"))
	})

	It("reads page titles through a symlinked vault directory", func() {
		root := GinkgoT().TempDir()
		real := filepath.Join(root, "real-vault", "23 Topics")
		Expect(os.MkdirAll(real, 0o755)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(real, "Sentry Agent.md"), []byte(""), 0o644)).To(Succeed())
		obsidian := filepath.Join(root, "obsidian")
		Expect(os.MkdirAll(obsidian, 0o755)).To(Succeed())
		Expect(os.Symlink(filepath.Join(root, "real-vault"), filepath.Join(obsidian, "Vault"))).To(Succeed())
		GinkgoT().Setenv("OBSIDIAN_DIR", obsidian)
		topics, _ := VaultPageNames()
		Expect(topics).To(HaveKeyWithValue("sentry agent", "Sentry Agent"))
	})
})
