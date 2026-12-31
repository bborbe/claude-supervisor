// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/pickguard"
)

var _ = ginkgo.Describe("manager-pick-guard subcommand", func() {
	ginkgo.It("reads the payload from stdin JSON and denies a two-way question", func() {
		stdin := strings.NewReader(`{"payload":"Start a headless session on the task?","dedup_key":"k1"}`)
		var out, errOut bytes.Buffer
		code := managerPickGuardRun(nil, stdin, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		var d pickguard.Decision
		gomega.Expect(json.Unmarshal(out.Bytes(), &d)).To(gomega.Succeed())
		gomega.Expect(d.Class).To(gomega.Equal(pickguard.ClassStartSession))
		gomega.Expect(d.Allow).To(gomega.BeFalse())
		gomega.Expect(d.Door).To(gomega.Equal(pickguard.DoorTwoWay))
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
