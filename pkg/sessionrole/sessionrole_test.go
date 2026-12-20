// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessionrole_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/sessionrole"
)

func TestSessionRole(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "session-role suite")
}

const managerSID = "11111111-2222-3333-4444-555555555555"

func writePage(root, vault, sub, name, body string) {
	dir := filepath.Join(root, vault, sub)
	gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)).To(gomega.Succeed())
}

var _ = ginkgo.Describe("session-role", func() {
	ginkgo.It("returns a non-session declared value untouched", func() {
		reader := sessionrole.NewReader(sessionrole.Options{StoreURL: "http://127.0.0.1:1"})
		for _, declared := range []string{"cron", "agent", "dark-factory"} {
			gomega.Expect(reader.ResolveProducerKind(context.Background(), managerSID, declared)).To(gomega.Equal(declared))
		}
	})

	ginkgo.It("resolves manager from the session ledger", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gomega.Expect(r.URL.Path).To(gomega.Equal("/api/1.0/session-ledger/" + managerSID))
			_, _ = w.Write([]byte(`{"session_id":"` + managerSID + `","role":"manager"}`))
		}))
		defer server.Close()
		reader := sessionrole.NewReader(sessionrole.Options{StoreURL: server.URL, ObsidianDir: ginkgo.GinkgoT().TempDir()})
		gomega.Expect(reader.ResolveProducerKind(context.Background(), managerSID, "session")).To(gomega.Equal("manager"))
	})

	ginkgo.It("resolves manager from a page whose claude_session_id names the session", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()
		root := ginkgo.GinkgoT().TempDir()
		writePage(root, "private-personal", "24 Goals", "The Goal.md", "---\nclaude_session_id: \""+managerSID+"\"\n---\n\n# Goal\n")
		writePage(root, "private-personal", "25 Tasks", "Other.md", "Progress: claude_session_id: "+managerSID+"\n")
		reader := sessionrole.NewReader(sessionrole.Options{StoreURL: server.URL, ObsidianDir: root})
		gomega.Expect(reader.ResolveProducerKind(context.Background(), managerSID, "session")).To(gomega.Equal("manager"))
	})

	ginkgo.It("defaults to session for missing, unreadable and undeclared cases", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"role":"worker"}`))
		}))
		defer server.Close()
		root := ginkgo.GinkgoT().TempDir()
		writePage(root, "private-personal", "24 Goals", "Mention.md", "Progress: claude_session_id: "+managerSID+"\n")
		reader := sessionrole.NewReader(sessionrole.Options{StoreURL: server.URL, ObsidianDir: root})
		gomega.Expect(reader.ResolveProducerKind(context.Background(), "", "session")).To(gomega.Equal("session"))
		gomega.Expect(reader.ResolveProducerKind(context.Background(), managerSID, "session")).To(gomega.Equal("session"))
		dead := sessionrole.NewReader(sessionrole.Options{StoreURL: "http://127.0.0.1:1", ObsidianDir: root})
		gomega.Expect(dead.ResolveProducerKind(context.Background(), "22222222-2222-3333-4444-555555555555", "session")).To(gomega.Equal("session"))
	})

	ginkgo.It("sends the configured headers on the ledger request", func() {
		var gotAuth string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"role":"manager"}`))
		}))
		defer server.Close()
		reader := sessionrole.NewReader(sessionrole.Options{
			StoreURL: server.URL, ObsidianDir: ginkgo.GinkgoT().TempDir(),
			Headers: map[string]string{"Authorization": "Bearer tok"},
		})
		gomega.Expect(reader.ResolveProducerKind(context.Background(), managerSID, "session")).
			To(gomega.Equal("manager"))
		gomega.Expect(gotAuth).To(gomega.Equal("Bearer tok"))
	})
})
