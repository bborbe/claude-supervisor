// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/pickguard"
)

var _ = ginkgo.Describe("manager-pick-guard subcommand", func() {
	var stopLog string
	ginkgo.BeforeEach(func() {
		stopLog = filepath.Join(ginkgo.GinkgoT().TempDir(), "stops.jsonl")
		gomega.Expect(os.Setenv("SUPERVISOR_MANAGER_PICK_GUARD_STOP_LOG", stopLog)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() { _ = os.Unsetenv("SUPERVISOR_MANAGER_PICK_GUARD_STOP_LOG") })
	})

	ginkgo.It("reads the payload from stdin JSON and denies a two-way question", func() {
		stdin := strings.NewReader(`{"payload":"Start a headless session on the task?","dedup_key":"k1","session_id":"sess-1","site":"attention-ask"}`)
		var out, errOut bytes.Buffer
		code := managerPickGuardRun(nil, stdin, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		var d pickguard.Decision
		gomega.Expect(json.Unmarshal(out.Bytes(), &d)).To(gomega.Succeed())
		gomega.Expect(d.Class).To(gomega.Equal(pickguard.ClassStartSession))
		gomega.Expect(d.Allow).To(gomega.BeFalse())
		gomega.Expect(d.Door).To(gomega.Equal(pickguard.DoorTwoWay))
	})

	ginkgo.It("writes one stop-log line for a stopped card", func() {
		stdin := strings.NewReader(`{"payload":"Start a headless session on the task? password=hunter2","dedup_key":"k1","session_id":"sess-1","site":"attention-ask"}`)
		var out, errOut bytes.Buffer
		code := managerPickGuardRun(nil, stdin, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		data, err := os.ReadFile(stopLog)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var rec pickguard.StopRecord
		gomega.Expect(json.Unmarshal(bytes.TrimSpace(data), &rec)).To(gomega.Succeed())
		gomega.Expect(rec.Class).To(gomega.Equal(pickguard.ClassStartSession))
		gomega.Expect(rec.SessionID).To(gomega.Equal("sess-1"))
		gomega.Expect(rec.Site).To(gomega.Equal("attention-ask"))
		gomega.Expect(rec.DedupKey).To(gomega.Equal("k1"))
		gomega.Expect(rec.Question).To(gomega.ContainSubstring("[REDACTED]"))
		gomega.Expect(rec.Question).NotTo(gomega.ContainSubstring("hunter2"))
		gomega.Expect(rec.TS).NotTo(gomega.BeEmpty())
	})

	ginkgo.It("keeps the verdict and exits 0 when the stop log cannot be written", func() {
		blocker := filepath.Join(ginkgo.GinkgoT().TempDir(), "blocker")
		gomega.Expect(os.WriteFile(blocker, []byte("x"), 0o644)).To(gomega.Succeed())
		gomega.Expect(os.Setenv("SUPERVISOR_MANAGER_PICK_GUARD_STOP_LOG", filepath.Join(blocker, "stops.jsonl"))).To(gomega.Succeed())
		stdin := strings.NewReader(`{"payload":"Start a headless session on the task?","dedup_key":"k1"}`)
		var out, errOut bytes.Buffer
		code := managerPickGuardRun(nil, stdin, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		var d pickguard.Decision
		gomega.Expect(json.Unmarshal(out.Bytes(), &d)).To(gomega.Succeed())
		gomega.Expect(d.Allow).To(gomega.BeFalse())
		gomega.Expect(errOut.String()).To(gomega.ContainSubstring("stop log write failed"))
	})

	ginkgo.It("does not write the stop log in --batch mode", func() {
		stdin := strings.NewReader(`{"payload":"Start the task?","dedup_key":"a"}` + "\n")
		var out, errOut bytes.Buffer
		code := managerPickGuardRun([]string{"--batch"}, stdin, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		_, err := os.Stat(stopLog)
		gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
	})

	ginkgo.It("allows a protected question read from stdin", func() {
		stdin := strings.NewReader(`{"payload":"Reword SC2 of the task?","dedup_key":"k2"}`)
		var out, errOut bytes.Buffer
		code := managerPickGuardRun(nil, stdin, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		var d pickguard.Decision
		gomega.Expect(json.Unmarshal(out.Bytes(), &d)).To(gomega.Succeed())
		gomega.Expect(d.Allow).To(gomega.BeTrue())
	})

	ginkgo.It("answers one Decision per --batch line", func() {
		stdin := strings.NewReader(
			`{"payload":"Start the task?","dedup_key":"a"}` + "\n" +
				`{"payload":"Approve the task?","dedup_key":"b"}` + "\n")
		var out, errOut bytes.Buffer
		code := managerPickGuardRun([]string{"--batch"}, stdin, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		gomega.Expect(lines).To(gomega.HaveLen(2))
		var first, second pickguard.Decision
		gomega.Expect(json.Unmarshal([]byte(lines[0]), &first)).To(gomega.Succeed())
		gomega.Expect(json.Unmarshal([]byte(lines[1]), &second)).To(gomega.Succeed())
		gomega.Expect(first.Allow).To(gomega.BeFalse())
		gomega.Expect(second.Allow).To(gomega.BeTrue())
	})

	ginkgo.It("exits 2 on a malformed stdin payload", func() {
		var out, errOut bytes.Buffer
		code := managerPickGuardRun(nil, strings.NewReader("not json"), &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(2))
	})

	ginkgo.It("keeps the --payload flag working", func() {
		var out, errOut bytes.Buffer
		code := managerPickGuardRun([]string{"--payload", "Raise \"Wire the export\"?"}, strings.NewReader(""), &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		var d pickguard.Decision
		gomega.Expect(json.Unmarshal(out.Bytes(), &d)).To(gomega.Succeed())
		gomega.Expect(d.Allow).To(gomega.BeFalse())
	})
})
