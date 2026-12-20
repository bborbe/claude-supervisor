// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/attentionaskpost"
)

var _ = ginkgo.Describe("Warn", func() {
	ginkgo.It("writes the attention-ask prefixed line to stderr", func() {
		var buf bytes.Buffer
		attentionaskpost.Warn(&buf, "manager guard unavailable")
		gomega.Expect(buf.String()).To(gomega.Equal("attention-ask: manager guard unavailable\n"))
	})
})

var _ = ginkgo.Describe("ObsidianRoot", func() {
	ginkgo.AfterEach(func() { _ = os.Unsetenv("OBSIDIAN_DIR") })

	ginkgo.It("honours OBSIDIAN_DIR", func() {
		gomega.Expect(os.Setenv("OBSIDIAN_DIR", "/tmp/obs")).To(gomega.Succeed())
		gomega.Expect(attentionaskpost.ObsidianRoot()).To(gomega.Equal("/tmp/obs"))
	})
})

var _ = ginkgo.Describe("WorkerManagerDir", func() {
	ginkgo.AfterEach(func() {
		_ = os.Unsetenv("SUPERVISOR_WORKER_MANAGER_DIR")
		_ = os.Unsetenv("WORKER_MANAGER_STATE_DIR")
	})

	ginkgo.It("prefers SUPERVISOR_WORKER_MANAGER_DIR", func() {
		gomega.Expect(os.Setenv("SUPERVISOR_WORKER_MANAGER_DIR", "/tmp/a")).To(gomega.Succeed())
		gomega.Expect(os.Setenv("WORKER_MANAGER_STATE_DIR", "/tmp/b")).To(gomega.Succeed())
		gomega.Expect(attentionaskpost.WorkerManagerDir()).To(gomega.Equal("/tmp/a"))
	})

	ginkgo.It("falls back to WORKER_MANAGER_STATE_DIR", func() {
		gomega.Expect(os.Setenv("WORKER_MANAGER_STATE_DIR", "/tmp/b")).To(gomega.Succeed())
		gomega.Expect(attentionaskpost.WorkerManagerDir()).To(gomega.Equal("/tmp/b"))
	})
})

var _ = ginkgo.Describe("ReadJSONFile", func() {
	ginkgo.It("decodes a valid file", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "a.json")
		gomega.Expect(os.WriteFile(path, []byte(`{"a":1}`), 0o600)).To(gomega.Succeed())
		gomega.Expect(attentionaskpost.ReadJSONFile(path)).To(gomega.Equal(map[string]any{"a": float64(1)}))
	})

	ginkgo.It("returns nil for a missing file", func() {
		gomega.Expect(attentionaskpost.ReadJSONFile("/nonexistent/x.json")).To(gomega.BeNil())
	})

	ginkgo.It("returns nil for invalid JSON", func() {
		path := filepath.Join(ginkgo.GinkgoT().TempDir(), "b.json")
		gomega.Expect(os.WriteFile(path, []byte("not json"), 0o600)).To(gomega.Succeed())
		gomega.Expect(attentionaskpost.ReadJSONFile(path)).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("NamesReloadRoute", func() {
	ginkgo.It("is true when an option label names it", func() {
		gomega.Expect(attentionaskpost.NamesReloadRoute(
			[]attentionaskpost.Option{{Label: "/reload-plugins"}}, "",
		)).To(gomega.BeTrue())
	})

	ginkgo.It("is true when the payload names it", func() {
		gomega.Expect(attentionaskpost.NamesReloadRoute(nil, "run /reload-plugins")).To(gomega.BeTrue())
	})

	ginkgo.It("is false otherwise", func() {
		gomega.Expect(attentionaskpost.NamesReloadRoute(
			[]attentionaskpost.Option{{Label: "yes"}}, "plain payload",
		)).To(gomega.BeFalse())
	})
})

var _ = ginkgo.Describe("PaneAskRefusal", func() {
	ginkgo.It("refuses a type-into-pane ask", func() {
		got := attentionaskpost.PaneAskRefusal("please type something into pane 42", "")
		gomega.Expect(got).NotTo(gomega.BeNil())
		gomega.Expect(*got).To(gomega.ContainSubstring("pane 42"))
		gomega.Expect(*got).To(gomega.ContainSubstring("wezterm cli send-text --pane-id 42"))
	})

	ginkgo.It("refuses an in-pane-and-press-enter ask in the context", func() {
		got := attentionaskpost.PaneAskRefusal("do this", "then in pane 7 and press enter")
		gomega.Expect(got).NotTo(gomega.BeNil())
		gomega.Expect(*got).To(gomega.ContainSubstring("pane 7"))
	})

	ginkgo.It("returns nil for an ordinary payload", func() {
		gomega.Expect(attentionaskpost.PaneAskRefusal("please review", "context")).To(gomega.BeNil())
	})
})

var _ = ginkgo.Describe("guard parity fixtures", func() {
	ginkgo.It("carries the four captured refusal cases", func() {
		raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "attentionaskpost", "guards", "fixtures.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []struct {
			Name   string            `json:"name"`
			Exit   int               `json:"exit"`
			Stdout string            `json:"stdout"`
			Items  map[string]string `json:"items"`
		}
		gomega.Expect(json.Unmarshal(raw, &cases)).To(gomega.Succeed())
		gomega.Expect(cases).To(gomega.HaveLen(4))
		for _, c := range cases {
			gomega.Expect(c.Exit).To(gomega.Equal(2), c.Name)
			gomega.Expect(strings.HasPrefix(c.Stdout, "REFUSED")).To(gomega.BeTrue(), c.Name)
			gomega.Expect(c.Items).To(gomega.BeEmpty(), c.Name)
		}
	})
})
