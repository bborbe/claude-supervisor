// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionanswer

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("attempt", func() {
	ginkgo.Describe("MirrorKnown", func() {
		ginkgo.It("finds an id the event log has named, open or closed", func() {
			dir := ginkgo.GinkgoT().TempDir()
			log := filepath.Join(dir, "s1.events.jsonl")
			gomega.Expect(os.WriteFile(log, []byte(
				`{"item_id":"other"}`+"\n"+`{"item_id":"target"}`+"\n"), 0o600)).To(gomega.Succeed())
			gomega.Expect(MirrorKnown(dir, "target")).To(gomega.BeTrue())
		})

		ginkgo.It("does not claim a store id the log never named", func() {
			dir := ginkgo.GinkgoT().TempDir()
			log := filepath.Join(dir, "s1.events.jsonl")
			gomega.Expect(os.WriteFile(log, []byte(`{"item_id":"other"}`+"\n"), 0o600)).To(gomega.Succeed())
			gomega.Expect(MirrorKnown(dir, "target")).To(gomega.BeFalse())
		})

		ginkgo.It("survives a malformed line rather than abandoning the log", func() {
			dir := ginkgo.GinkgoT().TempDir()
			log := filepath.Join(dir, "s1.events.jsonl")
			gomega.Expect(os.WriteFile(log, []byte(
				"not json\n"+`{"item_id":"target"}`+"\n"), 0o600)).To(gomega.Succeed())
			gomega.Expect(MirrorKnown(dir, "target")).To(gomega.BeTrue())
		})
	})

	ginkgo.Describe("CmdAttempt", func() {
		ginkgo.It("refuses an outcome rather than defaulting it, in the Python's own wording", func() {
			var out bytes.Buffer
			code := CmdAttempt(context.Background(), Config{}, "", "i1", "carrier", "", &out)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal(
				"REFUSED: --outcome must be delivered or failed, got ''\n"))
		})

		ginkgo.It("records the attempt and prints the carrier", func() {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer server.Close()
			var out bytes.Buffer
			code := CmdAttempt(context.Background(),
				Config{StoreURL: server.URL, Timeout: 3 * time.Second},
				"", "i1", "watcher:attention-watcher", "delivered", &out)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal(
				"ATTEMPT: i1 delivered by watcher:attention-watcher\n"))
		})

		ginkgo.It("reads a 404 on a mirror id as nothing to record, not a failed delivery", func() {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			}))
			defer server.Close()
			dir := ginkgo.GinkgoT().TempDir()
			gomega.Expect(os.WriteFile(filepath.Join(dir, "s1.events.jsonl"),
				[]byte(`{"item_id":"i1"}`+"\n"), 0o600)).To(gomega.Succeed())
			var out bytes.Buffer
			code := CmdAttempt(context.Background(),
				Config{StoreURL: server.URL, Timeout: 3 * time.Second},
				dir, "i1", "carrier", "delivered", &out)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(out.String()).To(gomega.Equal(
				"ATTEMPT: i1 delivered by carrier (mirror card — no store record, nothing recorded)\n"))
		})

		ginkgo.It("keeps the FAILED signal for a 404 the log does not know", func() {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			}))
			defer server.Close()
			var out bytes.Buffer
			code := CmdAttempt(context.Background(),
				Config{StoreURL: server.URL, Timeout: 3 * time.Second},
				ginkgo.GinkgoT().TempDir(), "i1", "carrier", "delivered", &out)
			gomega.Expect(code).To(gomega.Equal(1))
			gomega.Expect(out.String()).To(gomega.Equal("FAILED: store returned 404\n"))
		})
	})
})
