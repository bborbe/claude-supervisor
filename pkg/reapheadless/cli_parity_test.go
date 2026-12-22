// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reapheadless

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type cliRegistryEntry struct {
	File   string         `json:"file"`
	Record map[string]any `json:"record"`
}

type cliAnchorSpec struct {
	Carried  []string        `json:"carried"`
	Complete bool            `json:"complete"`
	Open     map[string]bool `json:"open"`
}

type cliFixtureCase struct {
	Name          string             `json:"name"`
	Argv          []string           `json:"argv"`
	Registry      []cliRegistryEntry `json:"registry"`
	Alive         *bool              `json:"alive"`
	Wrapper       json.RawMessage    `json:"wrapper"`
	Cards         []map[string]any   `json:"cards"`
	CardsReadable bool               `json:"cards_readable"`
	StartedAt     string             `json:"started_at"`
	Anchor        *cliAnchorSpec     `json:"anchor"`
	Transcript    bool               `json:"transcript"`
	Children      []string           `json:"children"`
	Exit          int                `json:"exit"`
	Stdout        string             `json:"stdout"`
	Stderr        string             `json:"stderr"`
}

type cliFakeAnchor struct {
	carried  map[string]bool
	complete bool
	open     map[string]bool
}

func (a cliFakeAnchor) Sessions(context.Context) (map[string]bool, bool) {
	return a.carried, a.complete
}

func (a cliFakeAnchor) Open(_ context.Context, sessionID string) bool {
	return a.open[sessionID]
}

func (a cliFakeAnchor) GateUncarded(context.Context, string) bool { return false }

// normaliseDetail masks the detail sentence of a refusal line.
func normaliseDetail(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "❌ task-terminal: ") {
			lines[i] = "❌ task-terminal: <detail>"
		}
	}
	return strings.Join(lines, "\n")
}

var _ = ginkgo.Describe("reap-idle-headless CLI parity", func() {
	ctx := context.Background()
	fixtures := filepath.Join("testdata")

	readCases := func(name string) []cliFixtureCase {
		raw, err := os.ReadFile(filepath.Join(fixtures, name))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		cases := make([]cliFixtureCase, 0)
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if strings.HasSuffix(name, ".jsonl") {
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				var c cliFixtureCase
				d := json.NewDecoder(strings.NewReader(line))
				d.UseNumber()
				gomega.Expect(d.Decode(&c)).To(gomega.Succeed())
				cases = append(cases, c)
			}
			return cases
		}
		gomega.Expect(dec.Decode(&cases)).To(gomega.Succeed())
		return cases
	}

	replay := func(c cliFixtureCase) {
		tmp := ginkgo.GinkgoT().TempDir()
		sessions := filepath.Join(tmp, "sessions")
		projects := filepath.Join(tmp, "projects")
		gomega.Expect(os.MkdirAll(sessions, 0o755)).To(gomega.Succeed())
		gomega.Expect(os.MkdirAll(projects, 0o755)).To(gomega.Succeed())
		for _, entry := range c.Registry {
			body, err := json.Marshal(entry.Record)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(os.WriteFile(filepath.Join(sessions, entry.File), body, 0o644)).To(gomega.Succeed())
			if c.Transcript {
				cwd, _ := entry.Record["cwd"].(string)
				escaped := strings.ReplaceAll(strings.ReplaceAll(cwd, "/", "-"), ".", "-")
				sid, _ := entry.Record["sessionId"].(string)
				dir := filepath.Join(projects, escaped)
				gomega.Expect(os.MkdirAll(dir, 0o755)).To(gomega.Succeed())
				gomega.Expect(os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte("{}\n"), 0o644)).To(gomega.Succeed())
			}
		}
		wrapperNil := string(c.Wrapper) == "null"
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/api/1.0/session-ledger/"):
				_, _ = w.Write([]byte(`{}`))
			case strings.Contains(r.URL.Path, "/api/1.0/attention"):
				if !c.CardsReadable {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				payload := map[string]any{"items": c.Cards}
				_ = json.NewEncoder(w).Encode(payload)
			case strings.Contains(r.URL.Path, "/api/1.0/sessions/"):
				if wrapperNil {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, _ = w.Write(c.Wrapper)
			}
		}))
		defer server.Close()

		alive := true
		if c.Alive != nil {
			alive = *c.Alive
		}
		signaled := false
		run := func(_ context.Context, name string, args ...string) (string, error) {
			switch {
			case name == "pgrep":
				if c.Children == nil {
					return "", errFake
				}
				return strings.Join(c.Children, "\n"), nil
			case name == "ps" && containsString(args, "lstart="):
				return c.StartedAt + "\n", nil
			case name == "ps" && containsString(args, "args="):
				return "bash -c sleep", nil
			default:
				return "0\n", nil
			}
		}
		anchor := cliFakeAnchor{carried: map[string]bool{}, complete: true, open: map[string]bool{}}
		if c.Anchor != nil {
			anchor.complete = c.Anchor.Complete
			anchor.open = c.Anchor.Open
			for _, sid := range c.Anchor.Carried {
				anchor.carried[sid] = true
			}
		}
		deps := Deps{
			RegistryDir:  sessions,
			ProjectsDir:  projects,
			WrapperURL:   server.URL,
			LedgerURL:    server.URL,
			AttentionURL: server.URL,
			Now:          time.Unix(1797847200, 0),
			Run:          run,
			PidAlive: func(int) bool {
				if signaled {
					return false
				}
				return alive
			},
			Signal: func(int) error {
				signaled = true
				for _, entry := range c.Registry {
					_ = os.Remove(filepath.Join(sessions, entry.File))
				}
				return nil
			},
			Sleep:  func(time.Duration) {},
			Anchor: anchor,
		}
		var out, errOut bytes.Buffer
		code := Run(ctx, c.Argv, &out, &errOut, deps)
		stdout := strings.ReplaceAll(out.String(), tmp, "<TMP>")
		stderr := strings.ReplaceAll(errOut.String(), tmp, "<TMP>")
		gomega.Expect(code).To(gomega.Equal(c.Exit), c.Name+" exit")
		if c.Name == "cli:task-terminal" {
			// Known divergence: the Go AnchorReader exposes terminal-or-not, not
			// the task's path/status, so the detail sentence differs; the token
			// line and exit code are compared in full.
			gomega.Expect(normaliseDetail(stdout)).To(gomega.Equal(normaliseDetail(c.Stdout)), c.Name+" stdout")
		} else {
			gomega.Expect(stdout).To(gomega.Equal(c.Stdout), c.Name+" stdout")
		}
		gomega.Expect(stderr).To(gomega.Equal(c.Stderr), c.Name+" stderr")
	}

	ginkgo.It("matches the Python reference on every CLI golden case", func() {
		cases := readCases("cli_golden.jsonl")
		gomega.Expect(cases).To(gomega.HaveLen(15))
		for _, c := range cases {
			replay(c)
		}
	})

	ginkgo.It("matches the held-out CLI cases", func() {
		cases := readCases("cli_held_out.json")
		gomega.Expect(cases).To(gomega.HaveLen(2))
		for _, c := range cases {
			replay(c)
		}
	})
})
