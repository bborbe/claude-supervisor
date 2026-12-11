// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// The retired flags are the whole point of this file: `--all`, `--minutes N` and
// `--vault NAME` must be accepted and ignored, because callers still pass them and
// the roster is always every project. A flag set that rejected one of them would
// turn the fleet sweep's roster read into a silent park.
//
// The byte-level parity with the Python is asserted in `pkg/fleetsessions`, where
// the clock can be injected; this test owns the argv surface only.

var _ = ginkgo.Describe("fleet-sessions subcommand", func() {
	var out, errOut *bytes.Buffer

	ginkgo.BeforeEach(func() {
		dir := ginkgo.GinkgoT().TempDir()
		writeFleetSessionsTree(dir)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("[]"))
		}))
		ginkgo.DeferCleanup(server.Close)
		t := ginkgo.GinkgoT()
		t.Setenv("SUPERVISOR_PROJECTS_DIR", filepath.Join(dir, "projects"))
		t.Setenv("OBSIDIAN_DIR", filepath.Join(dir, "obsidian"))
		t.Setenv("ATTENTION_STORE_URL", server.URL)
		t.Setenv("PATH", filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, errOut = &bytes.Buffer{}, &bytes.Buffer{}
	})

	ginkgo.It("renders a non-empty roster with no arguments", func() {
		gomega.Expect(runFleetSessions(nil, out, errOut)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("LAST-ACTIVE"))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("aaaa1111"))
		gomega.Expect(errOut.String()).To(gomega.BeEmpty())
	})

	ginkgo.It("accepts and ignores the retired flags", func() {
		gomega.Expect(runFleetSessions(nil, out, errOut)).To(gomega.Equal(0))
		bare := out.String()

		retiredOut := &bytes.Buffer{}
		gomega.Expect(runFleetSessions(
			[]string{"--all", "--minutes", "5", "--vault", "X"}, retiredOut, errOut,
		)).To(gomega.Equal(0))
		gomega.Expect(retiredOut.String()).To(gomega.Equal(bare))
	})

	ginkgo.It("returns the early return when the projects root is absent", func() {
		ginkgo.GinkgoT().Setenv("SUPERVISOR_PROJECTS_DIR", filepath.Join(
			ginkgo.GinkgoT().TempDir(), "absent-projects",
		))
		gomega.Expect(runFleetSessions(nil, out, errOut)).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.Equal("no ~/.claude/projects\n"))
	})
})

// writeFleetSessionsTree materialises one session, one non-session transcript and
// the two external probes the roster shells out to.
func writeFleetSessionsTree(dir string) {
	ginkgo.GinkgoHelper()
	const sessionID = "aaaa1111-2222-3333-4444-555566667777"
	files := map[string]string{
		"projects/-Users-x-Obsidian-private-personal/" + sessionID + ".jsonl": `{"timestamp":"2026-12-11T12:59:30.000Z"}` + "\n",
		"projects/-Users-x-Obsidian-private-personal/notes.jsonl":             `{"timestamp":"2026-12-11T12:00:00.000Z"}` + "\n",
		"bin/ps":        "#!/bin/sh\ncat <<'EOF'\nclaude --model opus\nEOF\n",
		"bin/vault-cli": "#!/bin/sh\ncat <<'EOF'\n[]\nEOF\n",
	}
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(gomega.Succeed())
		mode := os.FileMode(0o644)
		if strings.HasPrefix(body, "#!") {
			mode = 0o755
		}
		gomega.Expect(os.WriteFile(path, []byte(body), mode)).To(gomega.Succeed())
	}
	gomega.Expect(os.MkdirAll(filepath.Join(dir, "obsidian"), 0o750)).To(gomega.Succeed())
}
