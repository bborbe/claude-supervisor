// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// ⚠️ The defect this file guards: the park-nudge leg resolved
// `session-activity.py` from `filtered[0].Path`, but the vault-api list's first
// entry is `private-boss`, which has no `.claude/scripts/session-activity.py`.
// The script exited non-zero with empty stdout and the tick logged
// `result=error reason=read park nudges failed: activity reading unreadable:
// unexpected end of JSON input` (measured 2026-12-15 on v0.502.0).
var _ = ginkgo.Describe("parkNudgeActivityPath", func() {
	ginkgo.It("resolves the installed probe under HOME, never a vault path", func() {
		home := ginkgo.GinkgoT().TempDir()
		ginkgo.GinkgoT().Setenv("HOME", home)
		gomega.Expect(parkNudgeActivityPath()).
			To(gomega.Equal(filepath.Join(home, ".local", "bin", "session-activity.py")))
	})
})
