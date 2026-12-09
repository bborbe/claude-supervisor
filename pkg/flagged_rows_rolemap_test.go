// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("flagged-rows role_map", func() {
	ginkgo.It("reads a JSON role map, or nil when unreadable/invalid", func() {
		dir := ginkgo.GinkgoT().TempDir()
		path := filepath.Join(dir, "roles.json")
		gomega.Expect(os.WriteFile(path, []byte(`{"role": {"chip": "cyan"}}`), 0o644)).
			To(gomega.Succeed())
		gomega.Expect(FlaggedRoleMap(path)).To(gomega.HaveKey("role"))

		bad := filepath.Join(dir, "bad.json")
		gomega.Expect(os.WriteFile(bad, []byte(`not json`), 0o644)).To(gomega.Succeed())
		gomega.Expect(FlaggedRoleMap(bad)).To(gomega.BeNil())

		gomega.Expect(FlaggedRoleMap(filepath.Join(dir, "missing.json"))).To(gomega.BeNil())
	})
})
