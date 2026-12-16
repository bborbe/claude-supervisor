// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package menuguard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("menuguard record and probe", func() {
	It("trims a record file to its most recent lines past the cap", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "bound.jsonl")
		var content strings.Builder
		for i := 0; i < 500; i++ {
			content.WriteString(`{"i":`)
			content.WriteString(jsonNumber(i))
			content.WriteString("}\n")
		}
		Expect(os.WriteFile(path, []byte(content.String()), 0o644)).To(Succeed())
		trimRecords(path, 1000, 5)
		data, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		Expect(lines).To(HaveLen(5))
		Expect(lines[len(lines)-1]).To(Equal(`{"i":499}`))
	})

	It("leaves a file under the cap alone", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "small.jsonl")
		Expect(os.WriteFile(path, []byte("{\"i\":1}\n"), 0o644)).To(Succeed())
		trimRecords(path, recordCapBytes, 5)
		data, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).To(Equal("{\"i\":1}\n"))
	})

	It("writes a record with the pinned shape and fails open on an internal error", func() {
		dir := GinkgoT().TempDir()
		deps := Deps{
			Getenv:   func(string) string { panic("boom") },
			Now:      time.Now,
			StateDir: func() string { return dir },
		}
		var stderr strings.Builder
		code := Main(strings.NewReader(`{"session_id":"s-1"}`), &stderr, deps)
		Expect(code).To(Equal(0))
		Expect(stderr.String()).To(Equal(""))
		data, err := os.ReadFile(filepath.Join(dir, "unknown-session.jsonl"))
		Expect(err).NotTo(HaveOccurred())
		var record map[string]any
		Expect(json.Unmarshal([]byte(strings.TrimSpace(string(data))), &record)).To(Succeed())
		Expect(record["decision"]).To(Equal("allow"))
		Expect(record["reason"]).To(Equal(FailOpenInternal))
		Expect(record["session_id"]).To(BeNil())
		Expect(record["manager"]).To(BeNil())
		Expect(record["manager_arm"]).To(BeNil())
		Expect(record["verbs"]).To(Equal([]any{}))
		Expect(record["prompt"]).To(BeNil())
		Expect(record).To(HaveKey("ts"))
	})

	It("sanitizes the record filename", func() {
		Expect(RecordPath("../a/b", "/state")).To(Equal("/state/.._a_b.jsonl"))
		Expect(RecordPath("", "/state")).To(Equal("/state/unknown-session.jsonl"))
	})

	It("probes the attention store health endpoint", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/healthz" {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()
		Expect(StoreReachable(context.Background(), server.URL)).To(BeTrue())

		failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer failing.Close()
		Expect(StoreReachable(context.Background(), failing.URL)).To(BeFalse())
		Expect(StoreReachable(context.Background(), "http://127.0.0.1:1")).To(BeFalse())
	})

	It("matches every manager verb's own name and canonical spelling", func() {
		Expect(ManagerVerbs).To(ContainElements("open", "re-scope", "re-measure"))
		for _, verb := range ManagerVerbs {
			got, _, ok := LeadingManagerVerb(verb + " the row")
			Expect(ok).To(BeTrue(), "verb %q must match its own name", verb)
			Expect(got).To(Equal(verb), "verb %q must round-trip through the group map", verb)
		}
	})

	It("returns no option labels for malformed payload shapes", func() {
		Expect(OptionLabels(nil)).To(BeEmpty())
		Expect(OptionLabels(map[string]any{"questions": "x"})).To(BeEmpty())
		Expect(OptionLabels(map[string]any{"questions": []any{map[string]any{"options": "x"}}})).To(BeEmpty())
		Expect(OptionLabels(map[string]any{"questions": []any{map[string]any{
			"options": []any{map[string]any{"label": "  "}, map[string]any{"label": "Open the row"}},
		}}})).To(Equal([]string{"Open the row"}))
	})
})

func jsonNumber(i int) string {
	data, _ := json.Marshal(i)
	return string(data)
}
