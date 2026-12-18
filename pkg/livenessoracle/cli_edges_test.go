// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package livenessoracle_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/livenessoracle"
)

func runCLI(argv ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	exit := livenessoracle.Run(context.Background(), argv, &stdout, &stderr)
	return exit, stdout.String(), stderr.String()
}

func writeRegistryDir(records []map[string]any) string {
	dir := GinkgoT().TempDir()
	for index, record := range records {
		raw, err := json.Marshal(record)
		Expect(err).NotTo(HaveOccurred())
		path := filepath.Join(dir, fmt.Sprintf("entry-%d.json", index))
		Expect(os.WriteFile(path, raw, 0o600)).To(Succeed())
	}
	return dir
}

// cleanHome points every registry and store lookup at a fresh temp dir.
func cleanHome() string {
	home := GinkgoT().TempDir()
	GinkgoT().Setenv("HOME", home)
	GinkgoT().Setenv("SUPERVISOR_SESSIONS_DIR", "")
	GinkgoT().Setenv("SESSIONS_DIR", "")
	GinkgoT().Setenv("SUPERVISOR_START_CACHE", filepath.Join(home, "starts.json"))
	GinkgoT().Setenv("SUPERVISOR_HEARTBEAT_DIR", filepath.Join(home, "live"))
	return home
}

func serveRows(rows []map[string]any) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/1.0/session-heartbeat":
			_ = json.NewEncoder(w).Encode(rows)
		case "/api/1.0/session-ledger":
			_, _ = w.Write([]byte("[]"))
		default:
			http.NotFound(w, r)
		}
	}))
}

var _ = Describe("liveness-oracle edges", func() {
	It("emits formerNames as [] for every degraded row", func() {
		home := cleanHome()
		headlessDir := filepath.Join(home, "live")
		Expect(os.MkdirAll(headlessDir, 0o755)).To(Succeed())
		Expect(os.WriteFile(
			filepath.Join(headlessDir, "eeeeeeee-0000-0000-0000-000000000009.json"),
			[]byte("{}"),
			0o644,
		)).To(Succeed())
		reg := writeRegistryDir([]map[string]any{{
			"sessionId":   "11111111-0000-0000-0000-000000000001",
			"pid":         1,
			"status":      "idle",
			"name":        "worker-live",
			"formerNames": []string{},
			"cwd":         "/tmp/live",
			"nameSource":  "peer",
		}})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "down", http.StatusInternalServerError)
		}))
		defer server.Close()

		exit, stdout, stderr := runCLI("--list", "--json", "--dir", reg, "--endpoint", server.URL)
		Expect(exit).To(Equal(0))
		Expect(stdout).To(ContainSubstring(`"formerNames": []`))
		Expect(stdout).NotTo(ContainSubstring(`"formerNames": null`))
		Expect(stderr).To(ContainSubstring("WARNING — the session-heartbeat endpoint"))
		Expect(stderr).To(ContainSubstring("rows=2 registry_live=1 degraded=2"))
	})

	It("escapes non-ASCII names as Python json.dump does", func() {
		cleanHome()
		rows := []map[string]any{
			{"session_id": "11111111-0000-0000-0000-000000000001", "live": true,
				"source": "heartbeat", "state": "idle", "age_seconds": 3},
		}
		server := serveRows(rows)
		defer server.Close()
		reg := writeRegistryDir([]map[string]any{{
			"sessionId":   "11111111-0000-0000-0000-000000000001",
			"pid":         1,
			"status":      "idle",
			"name":        "⚙ a<b>&c",
			"formerNames": []string{},
			"cwd":         "/tmp/x",
			"nameSource":  "peer",
		}})

		exit, stdout, _ := runCLI("--list", "--json", "--dir", reg, "--endpoint", server.URL)
		Expect(exit).To(Equal(0))
		bs := string(byte(92))
		Expect(stdout).To(ContainSubstring(`"name": "` + bs + `u2699 a<b>&c"`))
		Expect(stdout).NotTo(ContainSubstring("⚙"))
		Expect(stdout).NotTo(ContainSubstring(bs + `u003c`))
	})

	It("reports --coverage counts and classified misses", func() {
		cleanHome()
		rows := []map[string]any{
			{"session_id": "11111111-0000-0000-0000-000000000001", "live": true,
				"source": "heartbeat", "state": "idle", "age_seconds": 3},
			{"session_id": "22222222-0000-0000-0000-000000000002", "live": false,
				"source": "heartbeat", "state": "idle"},
			{"session_id": "cccccccc000000000000000000000003", "live": false,
				"source": "heartbeat", "state": "idle", "age_seconds": 9},
		}
		server := serveRows(rows)
		defer server.Close()
		reg := writeRegistryDir([]map[string]any{
			{"sessionId": "11111111-0000-0000-0000-000000000001", "pid": 1, "name": "a"},
			{"sessionId": "22222222-0000-0000-0000-000000000002", "pid": 1, "name": "b"},
			{"sessionId": "cccccccc-0000-0000-0000-000000000003", "pid": 1, "name": "c"},
			{"sessionId": "dddddddd-0000-0000-0000-000000000004", "pid": 1, "name": "d"},
		})

		exit, stdout, _ := runCLI("--coverage", "--dir", reg, "--endpoint", server.URL)
		Expect(exit).To(Equal(1))
		Expect(stdout).To(Equal(
			"endpoint_live=1 registry_live=4 missing=3 not-registered=1 expired=1 key-mismatch=1\n",
		))

		exit, stdout, stderr := runCLI("--coverage", "--json", "--dir", reg, "--endpoint", server.URL)
		Expect(exit).To(Equal(1))
		Expect(stderr).To(BeEmpty())
		Expect(stdout).To(ContainSubstring(`"verdict": "incomplete"`))
		Expect(stdout).To(ContainSubstring(`"cause": "expired"`))
		Expect(stdout).To(ContainSubstring(`"age_seconds": null`))
		Expect(stdout).To(ContainSubstring(`"found_as": "cccccccc000000000000000000000003"`))
		Expect(stdout).NotTo(ContainSubstring(`"found_as": ""`))
	})

	It("falls back to the local verdict when the oracle answers unusably", func() {
		sid := "aaaaaaaa-0000-0000-0000-000000000001"
		cases := []struct {
			name string
			url  string
			body string
			code int
		}{
			{name: "unreachable", url: "http://127.0.0.1:1/api/1.0/liveness/oracle"},
			{name: "non-200", body: "", code: http.StatusInternalServerError},
			{name: "malformed", body: "not json", code: http.StatusOK},
			{name: "non-list", body: `{"a":1}`, code: http.StatusOK},
			{name: "unknown-state", code: http.StatusOK,
				body: `[{"session_id":"` + sid + `","state":"unknown","message":"cannot tell"}]`},
		}
		for _, tc := range cases {
			cleanHome()
			store := serveRows([]map[string]any{
				{"session_id": sid, "live": true, "source": "heartbeat", "state": "idle", "age_seconds": 1},
			})
			oracleURL := tc.url
			if oracleURL == "" {
				oracle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if tc.code != http.StatusOK {
						w.WriteHeader(tc.code)
						return
					}
					_, _ = w.Write([]byte(tc.body))
				}))
				oracleURL = oracle.URL
				defer oracle.Close()
			}
			GinkgoT().Setenv("WRAPPER_LIVENESS_ORACLE_URL", oracleURL)
			reg := writeRegistryDir(nil)

			exit, stdout, _ := runCLI("--check", sid, "--dir", reg, "--endpoint", store.URL)
			Expect(exit).To(Equal(0), tc.name)
			Expect(stdout).To(HavePrefix("LIVE — "), tc.name)
			store.Close()
		}
	})

	It("retries heartbeat and ledger reads and logs the retry vocabulary", func() {
		cleanHome()
		var heartbeatCalls, ledgerCalls int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/1.0/session-heartbeat":
				heartbeatCalls++
				if heartbeatCalls == 1 {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, _ = w.Write([]byte("[]"))
			case "/api/1.0/session-ledger":
				ledgerCalls++
				if ledgerCalls == 1 {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, _ = w.Write([]byte("[]"))
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()
		reg := writeRegistryDir(nil)

		exit, stdout, stderr := runCLI("--list", "--dir", reg, "--endpoint", server.URL)
		Expect(exit).To(Equal(0))
		Expect(stdout).To(Equal("no live sessions on the session-heartbeat endpoint\n"))
		Expect(stderr).To(ContainSubstring("session-heartbeat read failed after "))
		Expect(stderr).To(ContainSubstring("HTTP 500 (attempt 1 of 2, retrying)"))
		Expect(stderr).To(ContainSubstring("session-ledger read failed after "))
		Expect(stderr).To(ContainSubstring("HTTP 500 (attempt 1 of 2, retrying)"))
		Expect(heartbeatCalls).To(Equal(3))
		Expect(ledgerCalls).To(Equal(2))
	})

	It("logs the final read failure cause without a retry suffix", func() {
		cleanHome()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()
		reg := writeRegistryDir(nil)

		exit, stdout, stderr := runCLI("--list", "--dir", reg, "--endpoint", server.URL)
		Expect(exit).To(Equal(2))
		Expect(stdout).To(BeEmpty())
		Expect(stderr).To(ContainSubstring("session-heartbeat read failed after "))
		Expect(stderr).To(ContainSubstring("HTTP 500 (attempt 1 of 2, retrying)"))
		Expect(stderr).To(ContainSubstring("ms: HTTP 500"))
		Expect(stderr).NotTo(ContainSubstring("attempt 2 of 2"))
		Expect(stderr).To(ContainSubstring("UNKNOWN — the session-heartbeat endpoint at"))
	})

	It("surfaces the ledger read failure cause", func() {
		cleanHome()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/1.0/session-heartbeat" {
				_, _ = w.Write([]byte("[]"))
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()
		reg := writeRegistryDir(nil)

		exit, _, stderr := runCLI("--list", "--dir", reg, "--endpoint", server.URL)
		Expect(exit).To(Equal(2))
		Expect(stderr).To(ContainSubstring("session-ledger read failed after "))
		Expect(stderr).To(ContainSubstring("HTTP 500 (attempt 1 of 2, retrying)"))
		Expect(stderr).To(ContainSubstring("cannot read the session-ledger endpoint at"))
	})

	It("renders the MALFORMED message with Python repr escaping", func() {
		cases := []struct {
			arg  string
			want string
		}{
			{arg: "bad\nid", want: `'bad\nid'`},
			{arg: `a\b`, want: `'a\\b'`},
			{arg: "it's", want: `"it's"`},
			{arg: "a\tb", want: `'a\tb'`},
		}
		for _, tc := range cases {
			exit, stdout, stderr := runCLI("--check", tc.arg)
			Expect(exit).To(Equal(4), tc.want)
			Expect(stdout).To(BeEmpty(), tc.want)
			Expect(stderr).To(Equal("MALFORMED — "+tc.want+" is not a single session id: "+
				"the argument is malformed (expected one id, or a prefix of one — 8+ lowercase "+
				"alphanumerics, hyphens only at UUID separator positions)\n"), tc.want)
		}
	})

	It("matches argparse refusals and the compatibility warning", func() {
		exit, _, stderr := runCLI("--json=x")
		Expect(exit).To(Equal(2))
		Expect(stderr).To(ContainSubstring("argument --json: ignored explicit argument 'x'"))

		exit, _, stderr = runCLI("--check", "--list")
		Expect(exit).To(Equal(2))
		Expect(stderr).To(ContainSubstring("argument --check: expected one argument"))

		exit, _, stderr = runCLI("--ttl", "abc")
		Expect(exit).To(Equal(2))
		Expect(stderr).To(ContainSubstring("argument --ttl: invalid int value: 'abc'"))

		exit, _, stderr = runCLI("--check", "", "--ttl", "5", "--heartbeat-dir", "/tmp/nope")
		Expect(exit).To(Equal(2))
		Expect(stderr).To(ContainSubstring(
			"WARNING — --heartbeat-dir and --ttl are NOT honoured",
		))

		exit, stdout, _ := runCLI("--help")
		Expect(exit).To(Equal(0))
		Expect(stdout).To(ContainSubstring("accepted for backward compatibility and NOT honoured."))
		Expect(strings.Count(stdout, "usage: ")).To(Equal(1))
	})
})
