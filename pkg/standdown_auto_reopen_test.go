// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Ported from the former scripts/tests Python suite (this file pins the same contract).
//
// The subject stand-down marker has ONE read: the Go `manager-liveness --json` `stopped`
// field. The Python `def is_subject_stopped` that used to mirror it was deleted with
// `scripts/manager-liveness.py`, so no Python file may define it any more — the
// consumer (`adopt-orphans.py`) delegates to the Go binary rather than calling one.

var _ = ginkgo.Describe("the stand-down predicate has one home", func() {
	ginkgo.It("has no Python definition of is_subject_stopped and the consumer uses the Go field", func() {
		entries, err := os.ReadDir("../scripts")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var hits []string
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".py") {
				continue
			}
			body, err := os.ReadFile(filepath.Join("../scripts", entry.Name()))
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			if strings.Contains(string(body), "def is_subject_stopped") {
				hits = append(hits, entry.Name())
			}
		}
		gomega.Expect(hits).To(gomega.BeEmpty(),
			"the Python predicate is gone; the Go field is its only home")

		consumerBody, err := os.ReadFile("../scripts/adopt-orphans.py")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		consumer := string(consumerBody)
		gomega.Expect(consumer).To(gomega.ContainSubstring("manager-liveness"))
		gomega.Expect(consumer).To(gomega.ContainSubstring(`"stopped"`))
	})
})
