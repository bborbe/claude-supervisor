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
