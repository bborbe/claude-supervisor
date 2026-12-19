// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// `flag-provenance --file` and `standdown-order --file` resolve the page's typed
// vault-api row by path. These pin the CLI wiring the pkg-level tests cannot
// reach: the not-found answer, the fail-closed outage exit code, and the stop
// verdict on a task row served by vault-api.
var _ = ginkgo.Describe("flag-provenance and standdown-order --file", func() {
	run := func(fn func([]string, io.Writer, io.Writer) int, argv ...string) (string, string, int) {
		var out, errOut bytes.Buffer
		code := fn(argv, &out, &errOut)
		return out.String(), errOut.String(), code
	}

	// serveVaultAPI starts a vault-api stub holding `rows` for the temp vault.
	serveVaultAPI := func(vault string, rows []map[string]any, outage bool) *httptest.Server {
		mux := http.NewServeMux()
		mux.HandleFunc("/api/v1/vaults", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]string{{"name": "vault", "path": vault}},
				"total": 1,
			})
		})
		mux.HandleFunc("/api/v1/tasks", func(w http.ResponseWriter, _ *http.Request) {
			if outage {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": rows})
		})
		mux.HandleFunc("/api/v1/topics", func(w http.ResponseWriter, _ *http.Request) {
			if outage {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": rows})
		})
		return httptest.NewServer(mux)
	}

	setVaultAPI := func(server *httptest.Server) {
		previous := *flaggedTickVaultAPIURL
		*flaggedTickVaultAPIURL = server.URL + "/api/v1"
		ginkgo.DeferCleanup(func() { *flaggedTickVaultAPIURL = previous })
	}

	taskPath := func(vault string) string {
		return filepath.Join(vault, "25 Tasks", "My Task.md")
	}

	ginkgo.It("answers flag-provenance --file from the vault-api row", func() {
		vault := ginkgo.GinkgoT().TempDir()
		server := serveVaultAPI(vault, []map[string]any{{
			"title": "My Task", "path": "25 Tasks/My Task.md",
			"flag": true, "flag_set_by": "operator",
			"flag_set_at": "2026-11-24T18:00:00+01:00",
		}}, false)
		ginkgo.DeferCleanup(server.Close)
		setVaultAPI(server)

		out, errOut, code := run(runFlagProvenance, "--file", taskPath(vault), "--json")

		gomega.Expect(code).To(gomega.Equal(0), errOut)
		var result flagProvenanceResult
		gomega.Expect(json.Unmarshal([]byte(out), &result)).To(gomega.Succeed())
		gomega.Expect(result.FlagSet).To(gomega.BeTrue())
		gomega.Expect(result.Admits).To(gomega.BeTrue())
		gomega.Expect(result.Approved).To(gomega.BeTrue())
		gomega.Expect(result.Refusal).To(gomega.BeNil())
		gomega.Expect(*result.ApprovalInstant).To(gomega.Equal("2026-11-24T18:00:00+01:00"))
	})

	ginkgo.It("answers flag-provenance --kind topic from the topic row, flag_set_at included", func() {
		vault := ginkgo.GinkgoT().TempDir()
		server := serveVaultAPI(vault, []map[string]any{{
			"vault": "vault", "title": "My Topic", "path": "23 Topics/My Topic.md",
			"flag": true, "flag_set_by": "operator",
			"flag_set_at": "2026-11-24T18:00:00+01:00",
		}}, false)
		ginkgo.DeferCleanup(server.Close)
		setVaultAPI(server)

		out, errOut, code := run(runFlagProvenance,
			"--file", filepath.Join(vault, "23 Topics", "My Topic.md"),
			"--kind", "topic", "--json",
		)

		gomega.Expect(code).To(gomega.Equal(0), errOut)
		var result flagProvenanceResult
		gomega.Expect(json.Unmarshal([]byte(out), &result)).To(gomega.Succeed())
		gomega.Expect(result.Approved).To(gomega.BeTrue())
		gomega.Expect(result.ApprovalInstant).NotTo(gomega.BeNil(),
			"vault-api serves flag_set_at on the topic projection since v0.91.0")
		gomega.Expect(*result.ApprovalInstant).To(gomega.Equal("2026-11-24T18:00:00+01:00"))
	})

	ginkgo.It("fails closed with exit 1 for an unknown --kind", func() {
		vault := ginkgo.GinkgoT().TempDir()
		server := serveVaultAPI(vault, nil, false)
		ginkgo.DeferCleanup(server.Close)
		setVaultAPI(server)

		_, errOut, code := run(runFlagProvenance, "--file", taskPath(vault), "--kind", "bogus", "--json")

		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(errOut).To(gomega.ContainSubstring("unknown kind"))
	})

	ginkgo.It("answers flag-provenance --file as an unreadable page when no row resolves", func() {
		vault := ginkgo.GinkgoT().TempDir()
		server := serveVaultAPI(vault, nil, false)
		ginkgo.DeferCleanup(server.Close)
		setVaultAPI(server)

		out, errOut, code := run(runFlagProvenance, "--file", taskPath(vault), "--json")

		gomega.Expect(code).To(gomega.Equal(0), errOut)
		var result flagProvenanceResult
		gomega.Expect(json.Unmarshal([]byte(out), &result)).To(gomega.Succeed())
		gomega.Expect(result.FlagSet).To(gomega.BeFalse())
		gomega.Expect(result.Refusal).NotTo(gomega.BeNil())
		gomega.Expect(*result.Refusal).To(gomega.Equal("unreadable page"))
	})

	ginkgo.It("fails closed with exit 1 when vault-api is unavailable", func() {
		vault := ginkgo.GinkgoT().TempDir()
		server := serveVaultAPI(vault, nil, true)
		ginkgo.DeferCleanup(server.Close)
		setVaultAPI(server)

		_, errOut, code := run(runFlagProvenance, "--file", taskPath(vault), "--json")

		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(errOut).To(gomega.ContainSubstring("flag-provenance"))
	})

	ginkgo.It("answers standdown-order --file skip=true for a stopped task row", func() {
		vault := ginkgo.GinkgoT().TempDir()
		server := serveVaultAPI(vault, []map[string]any{{
			"title": "My Task", "path": "25 Tasks/My Task.md",
			"flag": true, "flag_set_by": "operator",
			"flag_set_at": "2026-11-24T18:00:00+01:00",
			"stopped":     true,
			"stop_date":   "2026-11-24T19:00:00+01:00",
		}}, false)
		ginkgo.DeferCleanup(server.Close)
		setVaultAPI(server)

		out, errOut, code := run(runStanddownOrder, "--file", taskPath(vault), "--json")

		gomega.Expect(code).To(gomega.Equal(0), errOut)
		var result standdownOrderResult
		gomega.Expect(json.Unmarshal([]byte(out), &result)).To(gomega.Succeed())
		gomega.Expect(result.Skip).To(gomega.BeTrue(),
			"the task row's stopped/stop_date fields drive the verdict")
	})

	ginkgo.It("answers standdown-order --file skip=false when no row resolves", func() {
		vault := ginkgo.GinkgoT().TempDir()
		server := serveVaultAPI(vault, nil, false)
		ginkgo.DeferCleanup(server.Close)
		setVaultAPI(server)

		out, errOut, code := run(runStanddownOrder, "--file", taskPath(vault), "--json")

		gomega.Expect(code).To(gomega.Equal(0), errOut)
		var result standdownOrderResult
		gomega.Expect(json.Unmarshal([]byte(out), &result)).To(gomega.Succeed())
		gomega.Expect(result.Skip).To(gomega.BeFalse())
	})

	ginkgo.It("fails closed with exit 1 when vault-api is unavailable", func() {
		vault := ginkgo.GinkgoT().TempDir()
		server := serveVaultAPI(vault, nil, true)
		ginkgo.DeferCleanup(server.Close)
		setVaultAPI(server)

		_, errOut, code := run(runStanddownOrder, "--file", taskPath(vault), "--json")

		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(errOut).To(gomega.ContainSubstring("standdown-order"))
	})
})
