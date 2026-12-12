// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetroster

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

func TestFleetSessions(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "fleetsessions suite")
}

// fixtureRun is one captured invocation: the argv and the observable surface.
type fixtureRun struct {
	Args   []string `json:"args"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// fixture is the captured oracle for `scripts/fleet-sessions.py`.
//
// It carries every ambient input, not only the transcripts, because the render
// reads five things: the two roots, the spawn ledger, `ps` and `vault-cli`. A
// transcript-only fixture would pass a port that read the host's own roots, its
// own `ps` and a live ledger.
type fixture struct {
	FixedEpoch int64                    `json:"fixed_epoch"`
	TZ         string                   `json:"tz"`
	Env        map[string]string        `json:"env"`
	LedgerPath string                   `json:"ledger_path"`
	LedgerBody []map[string]interface{} `json:"ledger_body"`
	// PSStdout is the captured `ps -axww -o args=` output. It is injected through
	// Config.PS rather than through a PATH shim: under a full-suite parallel run a
	// shell-script `ps` is starved past its timeout and empties the `--resume` set,
	// failing the parity spec for a reason unrelated to the port.
	PSStdout string                `json:"ps_stdout"`
	Tree     map[string]string     `json:"tree"`
	Runs     map[string]fixtureRun `json:"runs"`
}

// loadFixture reads the captured oracle.
func loadFixture() fixture {
	ginkgo.GinkgoHelper()
	path := filepath.Join("..", "..", "testdata", "cmdhelpers", "fleet_sessions.json")
	data, err := os.ReadFile(path)
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), "fixture %s must exist", path)
	var fx fixture
	gomega.Expect(json.Unmarshal(data, &fx)).To(gomega.Succeed())
	return fx
}

// materialise writes the fixture's input tree into dir, substituting <DIR>, and
// returns the directory. Files whose body starts with a shebang are made
// executable, because the `ps` and `vault-cli` shims are run through PATH.
func materialise(fx fixture) string {
	ginkgo.GinkgoHelper()
	dir := ginkgo.GinkgoT().TempDir()
	for name, body := range fx.Tree {
		path := filepath.Join(dir, filepath.FromSlash(name))
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o750)).To(gomega.Succeed())
		content := strings.ReplaceAll(body, "<DIR>", dir)
		mode := os.FileMode(0o644)
		if strings.HasPrefix(content, "#!") {
			mode = 0o755
		}
		gomega.Expect(os.WriteFile(path, []byte(content), mode)).To(gomega.Succeed())
	}
	return dir
}

// serveLedger answers the ledger path with the fixture's captured body.
func serveLedger(fx fixture) *httptest.Server {
	ginkgo.GinkgoHelper()
	body, err := json.Marshal(fx.LedgerBody)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != fx.LedgerPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	ginkgo.DeferCleanup(server.Close)
	return server
}

// injectEnv points the command at the fixture's tree and ledger, never at the
// host's roots. PATH is prefixed with the shim directory so `ps` and `vault-cli`
// resolve to the captured answers.
func injectEnv(dir string, server *httptest.Server) {
	ginkgo.GinkgoHelper()
	t := ginkgo.GinkgoT()
	t.Setenv("SUPERVISOR_PROJECTS_DIR", filepath.Join(dir, "projects"))
	t.Setenv("OBSIDIAN_DIR", filepath.Join(dir, "obsidian"))
	t.Setenv("ATTENTION_STORE_URL", server.URL)
	t.Setenv("PATH", filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	// The retired ledger-directory override must change nothing.
	t.Setenv("ATTENTION_STORE_DIR", filepath.Join(dir, "retired-ledger-dir"))
}

// render runs the roster against the fixture and returns its output with the
// tempdir and the server URL normalised the way the capture normalised them.
func render(fx fixture, dir string, server *httptest.Server) string {
	ginkgo.GinkgoHelper()
	location, err := time.LoadLocation(fx.TZ)
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), "the fixture pins TZ %s", fx.TZ)
	out := Render(context.Background(), Config{
		Now:   time.Unix(fx.FixedEpoch, 0),
		Local: location,
		PS: func(context.Context) (string, error) {
			return fx.PSStdout, nil
		},
	})
	return strings.ReplaceAll(strings.ReplaceAll(out, dir, "<DIR>"), server.URL, "<STORE>")
}

var _ = ginkgo.Describe("fleet-sessions parity", func() {
	var fx fixture
	var dir string
	var server *httptest.Server

	ginkgo.BeforeEach(func() {
		fx = loadFixture()
		dir = materialise(fx)
		server = serveLedger(fx)
		injectEnv(dir, server)
	})

	ginkgo.It("renders the captured roster byte for byte", func() {
		out := render(fx, dir, server)
		gomega.Expect(out).To(gomega.Equal(fx.Runs["bare"].Stdout))
		gomega.Expect(fx.Runs["bare"].Exit).To(gomega.Equal(0))
	})

	ginkgo.It("renders a non-empty roster, so a stub cannot pass", func() {
		out := render(fx, dir, server)
		rows := rosterRows(out)
		gomega.Expect(rows).To(gomega.HaveLen(4), "the fixture pins four sessions")
		gomega.Expect(out).NotTo(gomega.ContainSubstring("no ~/.claude/projects"))
	})

	ginkgo.It("prints the stamped task title and the unknown pair", func() {
		out := render(fx, dir, server)
		// The alphabetically-first of two stamps on one session, and a session the
		// ledger does not know — both are what a fixed-roster stub would miss.
		gomega.Expect(rowFor(out, "aaaa1111")).To(gomega.ContainSubstring("Alpha Task"))
		gomega.Expect(rowFor(out, "dddd1111")).To(gomega.HaveSuffix("unknown     unknown"))
		gomega.Expect(rowFor(out, "bbbb1111")).To(gomega.ContainSubstring("●"))
	})

	ginkgo.It("labels both spawn counts and derives them from the ledger", func() {
		out := render(fx, dir, server)
		gomega.Expect(out).To(gomega.ContainSubstring("spawned today (UTC): 1"))
		gomega.Expect(out).To(gomega.ContainSubstring("spawned today (local): 2"))
	})

	ginkgo.It("returns the early return when the projects root is absent", func() {
		ginkgo.GinkgoT().Setenv("SUPERVISOR_PROJECTS_DIR", filepath.Join(dir, "absent-projects"))
		out := strings.ReplaceAll(Render(context.Background(), Config{}), dir, "<DIR>")
		gomega.Expect(out).To(gomega.Equal(fx.Runs["no_projects"].Stdout))
	})
})

// rosterRows returns the data rows of a rendered roster.
func rosterRows(out string) []string {
	agePrefix := regexp.MustCompile(`^[0-9]+[smhd] ago `)
	rows := []string{}
	for _, line := range strings.Split(out, "\n") {
		if agePrefix.MatchString(line) {
			rows = append(rows, line)
		}
	}
	return rows
}

// rowFor returns the roster line naming a session id, or "".
func rowFor(out, sessionID string) string {
	for _, line := range rosterRows(out) {
		if strings.Contains(line, sessionID) {
			return line
		}
	}
	return ""
}
