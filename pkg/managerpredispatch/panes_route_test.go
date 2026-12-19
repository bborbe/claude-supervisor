// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/managerpredispatch"
)

var _ = Describe("gateEnv pane listing", func() {
	setupRoot := func() string {
		root := GinkgoT().TempDir()
		realRoot, err := filepath.EvalSymlinks(root)
		Expect(err).NotTo(HaveOccurred())
		root = realRoot
		vault := filepath.Join(root, "vault")
		write := func(rel, body string) {
			path := filepath.Join(vault, rel)
			Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(Succeed())
			Expect(os.WriteFile(path, []byte(body), 0o644)).To(Succeed())
		}
		write("24 Goals/Goal One.md", "---\npage_type: goal\n---\n\n## Tasks\n\n- [[Alpha Task]]\n")
		write("23 Topics/Topic One.md", "---\npage_type: topic\n---\nTags: [[Topic]]\n\n---\n\n## Goals\n\n- [[Goal One]]\n")
		write("25 Tasks/Alpha Task.md", "---\nstatus: in_progress\nphase: execution\ngoals:\n    - '[[Goal One]]'\nclaude_session_id: sess-1\n---\n\n# Tasks\n\n- [ ] one\n")
		roleMap := filepath.Join(root, "role-map.json")
		Expect(os.WriteFile(roleMap, []byte(`{"Hold":{"window_id":2}}`), 0o600)).To(Succeed())
		GinkgoT().Setenv("HOME", root)
		GinkgoT().Setenv("TZ", "UTC")
		GinkgoT().Setenv("MANAGER_PREDISPATCH_STATE_DIR", filepath.Join(root, "state"))
		GinkgoT().Setenv("SWEEP_GATE_BASE", filepath.Join(root, "sweep-gate-loop"))
		GinkgoT().Setenv("SUPERVISOR_ROLE_MAP", roleMap)
		return root
	}

	It("reads the pane listing from the claude-wrapper pane route", func() {
		root := setupRoot()
		restoreVaultAPI := wireDiskVaultAPI(root)
		defer restoreVaultAPI()
		requested := make(chan string, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requested <- r.Method + " " + r.URL.Path
			_, _ = w.Write([]byte(`{"panes":[{"window_id":2,"pane_id":83,"title":"hold"}]}`))
		}))
		defer srv.Close()
		GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

		var stdout, stderr bytes.Buffer
		managerpredispatch.Run(context.Background(),
			[]string{"--vault", filepath.Join(root, "vault"), "--subject", "Goal One", "--print"},
			strings.NewReader(""), &stdout, &stderr)
		Expect(<-requested).To(Equal("GET /api/1.0/panes"))
	})

	It("treats a failed route read as an unreadable pane list, never an empty one", func() {
		root := setupRoot()
		restoreVaultAPI := wireDiskVaultAPI(root)
		defer restoreVaultAPI()
		requested := make(chan string, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requested <- r.Method + " " + r.URL.Path
			http.Error(w, "mux wedged", http.StatusInternalServerError)
		}))
		defer srv.Close()
		GinkgoT().Setenv("SUPERVISOR_WRAPPER_URL", srv.URL)

		var stdout, stderr bytes.Buffer
		managerpredispatch.Run(context.Background(),
			[]string{"--vault", filepath.Join(root, "vault"), "--subject", "Goal One", "--print"},
			strings.NewReader(""), &stdout, &stderr)
		Expect(<-requested).To(Equal("GET /api/1.0/panes"))
	})
})
