// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ownership_test

import (
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// TestOwnership runs the package's ginkgo specs. It lived in pure_test.go
// until the dead frontmatter parser was deleted; the remaining specs (goals,
// locate, topic) still need the entrypoint.
func TestOwnership(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Ownership Suite")
}
