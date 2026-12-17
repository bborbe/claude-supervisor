// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package livenessoracle_test

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/livenessoracle"
)

const (
	fixtureLive      = "aaaaaaaa-0000-0000-0000-000000000001"
	fixtureNotLive   = "bbbbbbbb-0000-0000-0000-000000000002"
	fixtureMalformed = "cccccccc-0000-0000-0000-000000000003"
	fixtureTwinA     = "dddddddd-0000-0000-0000-000000000004"
	fixtureTwinB     = "dddddddd-0000-0000-0000-000000000005"
)

// oracleFixtureRows is capture.py's ROWS: the oracle endpoint's answer for the
// five `--check` fixture cases.
var oracleFixtureRows = []map[string]any{
	{"session_id": fixtureLive, "state": "live", "message": fixtureLive},
	{"session_id": fixtureNotLive, "state": "not-live", "message": "no heartbeat"},
	{"session_id": fixtureMalformed, "state": "malformed", "message": "not a session id"},
	{"session_id": fixtureTwinA, "state": "live", "message": fixtureTwinA},
	{"session_id": fixtureTwinB, "state": "live", "message": fixtureTwinB},
}

type checkCase struct {
	Name   string   `json:"name"`
	Args   []string `json:"args"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

type listCase struct {
	Name      string          `json:"name"`
	Args      []string        `json:"args"`
	Heartbeat []any           `json:"heartbeat"`
	Ledger    []any           `json:"ledger"`
	Registry  json.RawMessage `json:"registry"`
	Stdout    string          `json:"stdout"`
	Stderr    string          `json:"stderr"`
	Exit      int             `json:"exit"`
}

func serveOracleFixture() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rows := oracleFixtureRows
		if wanted := r.URL.Query()["session"]; len(wanted) > 0 {
			set := make(map[string]bool, len(wanted))
			for _, value := range wanted {
				set[strings.ToLower(value)] = true
			}
			filtered := make([]map[string]any, 0, len(rows))
			for _, row := range rows {
				sid, _ := row["session_id"].(string)
				if set[strings.ToLower(sid)] {
					filtered = append(filtered, row)
				}
			}
			rows = filtered
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rows)
	}))
}

// unusedPID returns a pid no live process holds, so the fixture's dead registry
// record reads dead on any host rather than depending on pid 999999 being free.
func unusedPID() int {
	for pid := 4194303; pid > 4000000; pid-- {
		err := syscall.Kill(pid, 0)
		if err != nil && !stderrors.Is(err, syscall.EPERM) {
			return pid
		}
	}
	return 999999
}

var _ = Describe("liveness-oracle parity", func() {
	It("reproduces the captured --check cases", func() {
		body, err := os.ReadFile(
			filepath.Join("..", "..", "testdata", "livenessoracle", "fixtures.json"),
		)
		Expect(err).NotTo(HaveOccurred())
		var cases []checkCase
		Expect(json.Unmarshal(body, &cases)).To(Succeed())
		Expect(cases).NotTo(BeEmpty())

		server := serveOracleFixture()
		defer server.Close()
		GinkgoT().Setenv("WRAPPER_LIVENESS_ORACLE_URL", server.URL+"/api/1.0/liveness/oracle")

		for _, test := range cases {
			var stdout, stderr bytes.Buffer
			exit := livenessoracle.Run(context.Background(), test.Args, &stdout, &stderr)
			Expect(exit).To(Equal(test.Exit), test.Name+": exit")
			Expect(stdout.String()).To(Equal(test.Stdout), test.Name+": stdout")
			Expect(stderr.String()).To(Equal(test.Stderr), test.Name+": stderr")
		}
	})

	It("reproduces the captured --list cases", func() {
		body, err := os.ReadFile(
			filepath.Join("..", "..", "testdata", "livenessoracle", "list-fixtures.json"),
		)
		Expect(err).NotTo(HaveOccurred())
		var cases []listCase
		Expect(json.Unmarshal(body, &cases)).To(Succeed())
		Expect(cases).NotTo(BeEmpty())

		for _, test := range cases {
			home := GinkgoT().TempDir()
			GinkgoT().Setenv("HOME", home)
			GinkgoT().Setenv("SUPERVISOR_SESSIONS_DIR", "")
			GinkgoT().Setenv("SESSIONS_DIR", "")
			GinkgoT().Setenv("SUPERVISOR_START_CACHE", filepath.Join(home, "starts.json"))

			heartbeat, err := json.Marshal(test.Heartbeat)
			Expect(err).NotTo(HaveOccurred())
			ledger, err := json.Marshal(test.Ledger)
			Expect(err).NotTo(HaveOccurred())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/1.0/session-heartbeat":
					_, _ = w.Write(heartbeat)
				case "/api/1.0/session-ledger":
					_, _ = w.Write(ledger)
				default:
					http.NotFound(w, r)
				}
			}))

			argv := append([]string{}, test.Args...)
			if len(test.Registry) > 0 && string(test.Registry) != "null" {
				var records []map[string]any
				Expect(json.Unmarshal(test.Registry, &records)).To(Succeed())
				dir := filepath.Join(home, "sessions")
				Expect(os.MkdirAll(dir, 0o755)).To(Succeed())
				for index, record := range records {
					if pid, ok := record["pid"].(float64); ok && int(pid) == 999999 {
						record["pid"] = unusedPID()
					}
					raw, marshalErr := json.Marshal(record)
					Expect(marshalErr).NotTo(HaveOccurred())
					path := filepath.Join(dir, fmt.Sprintf("entry-%d.json", index))
					Expect(os.WriteFile(path, raw, 0o600)).To(Succeed())
				}
				argv = append(argv, "--dir", dir)
			}
			argv = append(argv, "--endpoint", server.URL)

			var stdout, stderr bytes.Buffer
			exit := livenessoracle.Run(context.Background(), argv, &stdout, &stderr)
			server.Close()

			Expect(exit).To(Equal(test.Exit), test.Name+": exit")
			Expect(stdout.String()).To(Equal(test.Stdout), test.Name+": stdout")
			Expect(stderr.String()).To(Equal(test.Stderr), test.Name+": stderr")
		}
	})
})
