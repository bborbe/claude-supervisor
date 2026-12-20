// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("session-identity --json", func() {
	ginkgo.It("answers ok false for a missing directory", func() {
		var out, errOut bytes.Buffer
		missing := filepath.Join(ginkgo.GinkgoT().TempDir(), "nope")
		code := runSessionIdentity([]string{"--dir", missing, "--json"}, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		var payload map[string]any
		gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
		gomega.Expect(payload["ok"]).To(gomega.BeFalse())

		out.Reset()
		code = runSessionIdentity([]string{"--dir", missing, "--entries", "--json"}, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
		gomega.Expect(payload["ok"]).To(gomega.BeFalse())
	})

	ginkgo.It("keeps the registry key as an empty object for a readable empty directory", func() {
		dir := ginkgo.GinkgoT().TempDir()
		var out, errOut bytes.Buffer
		code := runSessionIdentity([]string{"--dir", dir, "--json"}, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		var payload map[string]json.RawMessage
		gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
		gomega.Expect(payload).To(gomega.HaveKey("registry"))
		gomega.Expect(string(payload["registry"])).To(gomega.Equal("{}"))
	})

	ginkgo.It("keeps the entries key as an empty array for a readable empty directory", func() {
		dir := ginkgo.GinkgoT().TempDir()
		var out, errOut bytes.Buffer
		code := runSessionIdentity([]string{"--dir", dir, "--entries", "--json"}, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		var payload map[string]json.RawMessage
		gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
		gomega.Expect(payload).To(gomega.HaveKey("entries"))
		gomega.Expect(string(payload["entries"])).To(gomega.Equal("[]"))
	})

	ginkgo.It("skips a malformed record file and keeps the readable one", func() {
		dir := ginkgo.GinkgoT().TempDir()
		gomega.Expect(os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{not json"), 0o600)).To(gomega.Succeed())
		record := `{"sessionId":"abc","pid":4194303,"status":"idle","name":"n"}`
		gomega.Expect(os.WriteFile(filepath.Join(dir, "good.json"), []byte(record), 0o600)).To(gomega.Succeed())
		var out, errOut bytes.Buffer
		code := runSessionIdentity([]string{"--dir", dir, "--json"}, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		var payload struct {
			OK       bool                       `json:"ok"`
			Registry map[string]json.RawMessage `json:"registry"`
		}
		gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
		gomega.Expect(payload.OK).To(gomega.BeTrue())
		gomega.Expect(payload.Registry).To(gomega.HaveLen(1))
		gomega.Expect(payload.Registry).To(gomega.HaveKey("abc"))
	})

	ginkgo.It("answers the full entry field mapping for a registry record", func() {
		dir := ginkgo.GinkgoT().TempDir()
		record := `{"sessionId":"abc","pid":4194303,"status":"idle","name":"n",` +
			`"formerNames":["old",{"name":"older"}],"cwd":"/tmp","nameSource":"peer"}`
		gomega.Expect(os.WriteFile(filepath.Join(dir, "1.json"), []byte(record), 0o600)).To(gomega.Succeed())
		var out, errOut bytes.Buffer
		code := runSessionIdentity([]string{"--dir", dir, "--json"}, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		var payload struct {
			OK       bool `json:"ok"`
			Registry map[string]struct {
				PID         *int     `json:"pid"`
				Status      string   `json:"status"`
				Name        string   `json:"name"`
				FormerNames []string `json:"formerNames"`
				CWD         string   `json:"cwd"`
				NameSource  string   `json:"nameSource"`
				Alive       *bool    `json:"alive"`
			} `json:"registry"`
		}
		gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
		gomega.Expect(payload.OK).To(gomega.BeTrue())
		entry := payload.Registry["abc"]
		gomega.Expect(entry.PID).NotTo(gomega.BeNil())
		gomega.Expect(*entry.PID).To(gomega.Equal(4194303))
		gomega.Expect(entry.Status).To(gomega.Equal("idle"))
		gomega.Expect(entry.Name).To(gomega.Equal("n"))
		gomega.Expect(entry.FormerNames).To(gomega.Equal([]string{"old", "older"}))
		gomega.Expect(entry.CWD).To(gomega.Equal("/tmp"))
		gomega.Expect(entry.NameSource).To(gomega.Equal("peer"))
		gomega.Expect(entry.Alive).NotTo(gomega.BeNil())
		gomega.Expect(*entry.Alive).To(gomega.BeFalse())
	})

	ginkgo.It("emits formerNames [] and pid null for a record that carries neither", func() {
		dir := ginkgo.GinkgoT().TempDir()
		record := `{"sessionId":"nopid","status":"idle"}`
		gomega.Expect(os.WriteFile(filepath.Join(dir, "1.json"), []byte(record), 0o600)).To(gomega.Succeed())
		var out, errOut bytes.Buffer
		code := runSessionIdentity([]string{"--dir", dir, "--json"}, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(0))
		var payload map[string]json.RawMessage
		gomega.Expect(json.Unmarshal(out.Bytes(), &payload)).To(gomega.Succeed())
		var registry map[string]map[string]json.RawMessage
		gomega.Expect(json.Unmarshal(payload["registry"], &registry)).To(gomega.Succeed())
		entry := registry["nopid"]
		gomega.Expect(string(entry["formerNames"])).To(gomega.Equal("[]"))
		gomega.Expect(string(entry["pid"])).To(gomega.Equal("null"))
		gomega.Expect(string(entry["alive"])).To(gomega.Equal("null"))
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

	ginkgo.It("refuses an unknown flag with exit 2", func() {
		var out, errOut bytes.Buffer
		code := runSessionIdentity([]string{"--nope"}, &out, &errOut)
		gomega.Expect(code).To(gomega.Equal(2))
	})
})
