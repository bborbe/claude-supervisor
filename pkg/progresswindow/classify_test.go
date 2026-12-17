// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow_test

import (
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/progresswindow"
)

var _ = ginkgo.Describe("progress-window classify and wait", func() {
	ginkgo.It("classifies loop, oscillate and read-loop", func() {
		call := func(name string, input map[string]any) *progresswindow.Call {
			return &progresswindow.Call{Name: name, Input: input}
		}
		loop := map[progresswindow.GroupKey][]*progresswindow.Call{{Label: "x"}: {call("Read", nil), call("Read", nil), call("Read", nil)}}
		gomega.Expect(progresswindow.ClassifyBusy(loop, nil, nil)).To(gomega.Equal("LOOP"))
		edits := []*progresswindow.Call{
			call("Edit", map[string]any{"file_path": "a", "old_string": "x", "new_string": "y"}),
			call("Edit", map[string]any{"file_path": "a", "old_string": "y", "new_string": "x"}),
		}
		gomega.Expect(progresswindow.ClassifyBusy(map[progresswindow.GroupKey][]*progresswindow.Call{}, edits, edits)).To(gomega.Equal("OSCILLATE"))
		reads := make([]*progresswindow.Call, 0, 10)
		for range 10 {
			reads = append(reads, call("Read", nil))
		}
		gomega.Expect(progresswindow.ClassifyBusy(map[progresswindow.GroupKey][]*progresswindow.Call{}, reads, nil)).To(gomega.Equal("READ-LOOP"))
		gomega.Expect(progresswindow.ClassifyBusy(map[progresswindow.GroupKey][]*progresswindow.Call{}, reads, reads)).To(gomega.Equal(""))
	})

	ginkgo.It("grades declared waits against the wrapper clock", func() {
		now := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
		script := "#!/bin/sh\nif [ \"$2\" = \"--check\" ]; then printf '{\"verdict\":\"declared\",\"ts\":%s,\"ends\":\"2026-10-18T13:00:00Z\",\"mechanism\":\"m\"}\\n' \"$STUB_TS\"; else echo \"$STUB_CLOCK\"; fi\n"
		wrapper := filepath.Join(ginkgo.GinkgoT().TempDir(), "wrapper")
		gomega.Expect(os.WriteFile(wrapper, []byte(script), 0o755)).To(gomega.Succeed())
		ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_BIN", wrapper)
		ginkgo.GinkgoT().Setenv("STUB_TS", strconv.FormatInt(now.Unix()-100, 10))
		ginkgo.GinkgoT().Setenv("STUB_CLOCK", strconv.FormatInt(now.Unix()+10, 10))
		ok := progresswindow.WaitState("sid", now)
		gomega.Expect(ok).NotTo(gomega.BeNil())
		gomega.Expect(ok.State).To(gomega.Equal("WAITING-OK"))
		gomega.Expect(*ok.ExpectedS).To(gomega.Equal(110))
		ginkgo.GinkgoT().Setenv("STUB_CLOCK", strconv.FormatInt(now.Unix()-60, 10))
		stale := progresswindow.WaitState("sid", now)
		gomega.Expect(stale.State).To(gomega.Equal("WAITING-STALE"))
		ginkgo.GinkgoT().Setenv("CLAUDE_WRAPPER_BIN", filepath.Join(ginkgo.GinkgoT().TempDir(), "missing"))
		gomega.Expect(progresswindow.WaitState("sid", now)).To(gomega.BeNil())
	})
})
