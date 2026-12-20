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
)

var _ = ginkgo.Describe("SC3 cleanup Go helpers", func() {
	ginkgo.Describe("session-identity --json", func() {
		ginkgo.It("answers ok false for a missing directory", func() {
			var out, errOut bytes.Buffer
			missing := filepath.Join(ginkgo.GinkgoT().TempDir(), "nope")
			code := runSessionIdentity([]string{"--dir", missing, "--json"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			var payload map[string]any
			gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
			gomega.Expect(payload["ok"]).To(gomega.BeFalse())
		})
		ginkgo.It("answers the session-id dict for a registry record", func() {
			dir := ginkgo.GinkgoT().TempDir()
			record := `{"sessionId":"abc","pid":999999,"status":"idle","name":"n"}`
			gomega.Expect(os.WriteFile(filepath.Join(dir, "1.json"), []byte(record), 0o600)).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := runSessionIdentity([]string{"--dir", dir, "--json"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			var payload struct {
				OK       bool                       `json:"ok"`
				Registry map[string]json.RawMessage `json:"registry"`
			}
			gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
			gomega.Expect(payload.OK).To(gomega.BeTrue())
			gomega.Expect(payload.Registry).To(gomega.HaveKey("abc"))
		})
		ginkgo.It("preserves two records claiming one session id in --entries", func() {
			dir := ginkgo.GinkgoT().TempDir()
			record := `{"sessionId":"abc","pid":999999,"status":"idle","name":"n"}`
			gomega.Expect(os.WriteFile(filepath.Join(dir, "1.json"), []byte(record), 0o600)).To(gomega.Succeed())
			gomega.Expect(os.WriteFile(filepath.Join(dir, "2.json"), []byte(record), 0o600)).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := runSessionIdentity([]string{"--dir", dir, "--entries", "--json"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			var payload struct {
				OK      bool                    `json:"ok"`
				Entries []sessionIdentityRecord `json:"entries"`
			}
			gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
			gomega.Expect(payload.OK).To(gomega.BeTrue())
			gomega.Expect(payload.Entries).To(gomega.HaveLen(2))
		})
	})

	ginkgo.Describe("live-workers --json", func() {
		ginkgo.It("emits ok true with the store path", func() {
			dir := ginkgo.GinkgoT().TempDir()
			var out, errOut bytes.Buffer
			code := runLiveWorkers([]string{"--dir", dir, "--json"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			var payload map[string]any
			gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
			gomega.Expect(payload["ok"]).To(gomega.BeTrue())
			gomega.Expect(payload["dir"]).To(gomega.Equal(dir))
		})
	})

	ginkgo.Describe("goals-declaration --batch", func() {
		ginkgo.It("answers each request in order", func() {
			in := strings.NewReader(
				`{"frontmatter":"goals:\n    - Some Goal\n"}` + "\n" +
					`{"frontmatter":"status: next\n"}` + "\n")
			var out, errOut bytes.Buffer
			code := runGoalsDeclaration([]string{"--batch"}, in, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			gomega.Expect(lines).To(gomega.HaveLen(2))
			gomega.Expect(lines[0]).To(gomega.ContainSubstring(`"Some Goal"`))
			gomega.Expect(lines[1]).To(gomega.Equal(`{"goals":[]}`))
		})
	})

	ginkgo.Describe("flagged-eligible --batch", func() {
		ginkgo.It("answers eligible with an empty reason", func() {
			in := strings.NewReader(
				`{"block":"flag: true\nstatus: in_progress","kind":"goal","now":"2026-12-19T12:00:00+01:00"}` + "\n")
			var out, errOut bytes.Buffer
			code := runFlaggedEligible([]string{"--batch"}, in, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(strings.TrimSpace(out.String())).To(gomega.Equal(`{"reason":""}`))
		})
		ginkgo.It("answers ineligible with the gate reason", func() {
			in := strings.NewReader(`{"block":"status: in_progress","kind":"goal"}` + "\n")
			var out, errOut bytes.Buffer
			code := runFlaggedEligible([]string{"--batch"}, in, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(strings.TrimSpace(out.String())).To(gomega.ContainSubstring(`"not flagged"`))
		})
	})

	ginkgo.Describe("manager-launcher", func() {
		ginkgo.It("refuses a missing launcher with exit 1", func() {
			var out, errOut bytes.Buffer
			code := runManagerLauncher(
				[]string{"--default-source", "vault", filepath.Join(ginkgo.GinkgoT().TempDir(), "nope")},
				&out, &errOut)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(errOut.String()).To(gomega.ContainSubstring("does not exist"))
		})
		ginkgo.It("prints path and source for an existing launcher", func() {
			dir := ginkgo.GinkgoT().TempDir()
			launcher := filepath.Join(dir, "cc-x")
			gomega.Expect(os.WriteFile(launcher, []byte("#!/bin/sh\n"), 0o700)).To(gomega.Succeed())
			var out, errOut bytes.Buffer
			code := runManagerLauncher(
				[]string{"--default-source", "manager-default", launcher}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal(launcher + "\tmanager-default\n"))
		})
	})

	ginkgo.Describe("fleet-sessions helper modes", func() {
		ginkgo.It("formats the human age", func() {
			var out, errOut bytes.Buffer
			code := runFleetSessions([]string{"--human-age", "30"}, &out, &errOut)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal("30s ago\n"))
		})
	})
})
