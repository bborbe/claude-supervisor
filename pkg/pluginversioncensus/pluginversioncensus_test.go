// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pluginversioncensus_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/pluginversioncensus"
)

type sgrCase struct {
	Name     string `json:"name"`
	Escape   string `json:"escape"`
	SGRAttrs []int  `json:"sgr_attrs"`
}

type ansiCase struct {
	Name         string `json:"name"`
	Raw          string `json:"raw"`
	Plain        string `json:"plain"`
	VisibleIsDim bool   `json:"visible_is_dim"`
}

type paneCase struct {
	Name         string  `json:"name"`
	Text         string  `json:"text"`
	ComposerLine *string `json:"composer_line"`
	PaneIsReady  bool    `json:"pane_is_ready"`
}

type installedCase struct {
	Name    string          `json:"name"`
	Body    json.RawMessage `json:"body"`
	Version *string         `json:"version"`
}

type markerCase struct {
	Name     string   `json:"name"`
	Pids     []int    `json:"pids"`
	Versions []string `json:"versions"`
	Result   []any    `json:"result"`
}

type cliMarker struct {
	Version string `json:"version"`
	PID     int    `json:"pid"`
	Mtime   int64  `json:"mtime"`
}

type cliCase struct {
	Name      string          `json:"name"`
	Args      []string        `json:"args"`
	Installed json.RawMessage `json:"installed"`
	Sessions  json.RawMessage `json:"sessions"`
	Markers   []cliMarker     `json:"markers"`
	Stdout    string          `json:"stdout"`
	Stderr    string          `json:"stderr"`
	Exit      int             `json:"exit"`
}

type fixtures struct {
	SGR       []sgrCase       `json:"sgr"`
	ANSI      []ansiCase      `json:"ansi"`
	Panes     []paneCase      `json:"panes"`
	Installed []installedCase `json:"installed"`
	Markers   []markerCase    `json:"markers"`
	CLI       []cliCase       `json:"cli"`
}

func loadFixtures() fixtures {
	body, err := os.ReadFile(
		filepath.Join("..", "..", "testdata", "pluginversioncensus", "fixtures.json"),
	)
	Expect(err).NotTo(HaveOccurred())
	var loaded fixtures
	Expect(json.Unmarshal(body, &loaded)).To(Succeed())
	return loaded
}

func writeMarker(cacheDir, version string, pid int, mtime int64) {
	dir := filepath.Join(cacheDir, "claude-supervisor", "supervisor", version, ".in_use")
	Expect(os.MkdirAll(dir, 0o755)).To(Succeed())
	path := filepath.Join(dir, strconv.Itoa(pid))
	Expect(os.WriteFile(path, nil, 0o644)).To(Succeed())
	stamp := time.Unix(mtime, 0)
	Expect(os.Chtimes(path, stamp, stamp)).To(Succeed())
}

func writeSessions(tag string, sessions []map[string]any) string {
	root := GinkgoT().TempDir()
	path := filepath.Join(root, tag+".json")
	raw, err := json.Marshal(sessions)
	Expect(err).NotTo(HaveOccurred())
	Expect(os.WriteFile(path, raw, 0o644)).To(Succeed())
	return path
}

var _ = Describe("plugin-version-census parity", func() {
	It("reproduces the captured sgr cases", func() {
		for _, test := range loadFixtures().SGR {
			params := pkg.SGRParams(test.Escape)
			if params == nil {
				params = []int{}
			}
			sort.Ints(params)
			Expect(params).To(Equal(test.SGRAttrs), test.Name)
		}
	})

	It("reproduces the captured ansi cases", func() {
		for _, test := range loadFixtures().ANSI {
			Expect(pkg.StripANSI(test.Raw)).To(Equal(test.Plain), test.Name+": plain")
			Expect(pkg.VisibleIsDim(test.Raw)).To(Equal(test.VisibleIsDim), test.Name+": dim")
		}
	})

	It("reproduces the captured panes cases", func() {
		for _, test := range loadFixtures().Panes {
			line, ok := pluginversioncensus.ComposerLine(test.Text)
			if test.ComposerLine == nil {
				Expect(ok).To(BeFalse(), test.Name+": composer line")
			} else {
				Expect(ok).To(BeTrue(), test.Name+": composer line")
				Expect(line).To(Equal(*test.ComposerLine), test.Name+": composer line")
			}
			Expect(pkg.PaneIsReady(test.Text)).To(Equal(test.PaneIsReady), test.Name+": ready")
		}
	})

	It("reproduces the captured installed cases", func() {
		for _, test := range loadFixtures().Installed {
			root := GinkgoT().TempDir()
			path := filepath.Join(root, "installed.json")
			switch string(test.Body) {
			case "null":
				path = filepath.Join(root, "absent.json")
			case `"<malformed>"`:
				Expect(os.WriteFile(path, []byte("{not json"), 0o644)).To(Succeed())
			default:
				Expect(os.WriteFile(path, test.Body, 0o644)).To(Succeed())
			}
			got := pluginversioncensus.InstalledVersion(path, "supervisor", "claude-supervisor")
			if test.Version == nil {
				Expect(got).To(BeNil(), test.Name)
			} else {
				Expect(got).NotTo(BeNil(), test.Name)
				Expect(*got).To(Equal(*test.Version), test.Name)
			}
		}
	})

	It("reproduces the captured markers cases", func() {
		for _, test := range loadFixtures().Markers {
			root := GinkgoT().TempDir()
			for _, entry := range test.Versions {
				version, rawMtime, found := strings.Cut(entry, "@")
				Expect(found).To(BeTrue(), entry)
				mtime, err := strconv.ParseInt(rawMtime, 10, 64)
				Expect(err).NotTo(HaveOccurred())
				writeMarker(root, version, test.Pids[0], mtime)
			}
			got := pluginversioncensus.NewestMarker(
				root, "claude-supervisor", "supervisor", test.Pids[0],
			)
			if test.Result == nil {
				Expect(got).To(BeNil(), test.Name)
				continue
			}
			Expect(got).NotTo(BeNil(), test.Name)
			Expect(got.Version).To(Equal(test.Result[0]), test.Name+": version")
			Expect(got.Mtime).To(BeNumerically("==", test.Result[1]), test.Name+": mtime")
		}
	})

	It("reproduces the captured cli cases", func() {
		for _, test := range loadFixtures().CLI {
			root := GinkgoT().TempDir()
			cacheDir := filepath.Join(root, "cache")
			argv := make([]string, 0)
			if len(test.Installed) > 0 && string(test.Installed) != "null" {
				installedPath := filepath.Join(root, "installed.json")
				Expect(os.WriteFile(installedPath, test.Installed, 0o644)).To(Succeed())
				sessionsPath := filepath.Join(root, "sessions.json")
				Expect(os.WriteFile(sessionsPath, test.Sessions, 0o644)).To(Succeed())
				for _, marker := range test.Markers {
					writeMarker(cacheDir, marker.Version, marker.PID, marker.Mtime)
				}
				argv = append(
					argv,
					"--installed-json", installedPath,
					"--sessions-json", sessionsPath,
					"--cache-dir", cacheDir,
				)
			}
			argv = append(argv, test.Args...)
			var stdout, stderr bytes.Buffer
			exit := pluginversioncensus.Run(context.Background(), argv, &stdout, &stderr)
			Expect(exit).To(Equal(test.Exit), test.Name+": exit")
			Expect(stdout.String()).To(Equal(test.Stdout), test.Name+": stdout")
			Expect(stderr.String()).To(Equal(test.Stderr), test.Name+": stderr")
		}
	})
})

var _ = Describe("refusals and contracts", func() {
	It("marks a marker-carrying session unknown when the installed version is unreadable", func() {
		cacheDir := GinkgoT().TempDir()
		writeMarker(cacheDir, "0.500.0", 1001, 2000)
		sessions := []pluginversioncensus.Session{{SessionID: "aaaaaaaa-1", Name: "a", PID: intPtr(1001)}}
		rows := pluginversioncensus.Census(sessions, nil, cacheDir, "claude-supervisor", "supervisor")
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].State).To(Equal("unknown"))
	})

	It("marks a live session with no marker unknown, never stale", func() {
		cacheDir := GinkgoT().TempDir()
		installed := "0.500.0"
		sessions := []pluginversioncensus.Session{{SessionID: "bbbbbbbb-1", Name: "b", PID: intPtr(1002)}}
		rows := pluginversioncensus.Census(
			sessions, &installed, cacheDir, "claude-supervisor", "supervisor",
		)
		Expect(rows).To(HaveLen(1))
		Expect(rows[0].State).To(Equal("unknown"))
	})

	It("reports a failed pane read once and never as no-resolvable-pane", func() {
		cacheDir := GinkgoT().TempDir()
		writeMarker(cacheDir, "0.490.0", 1002, 2000)
		installedPath := filepath.Join(GinkgoT().TempDir(), "installed.json")
		Expect(os.WriteFile(
			installedPath,
			[]byte(`{"plugins":{"supervisor@claude-supervisor":[{"installPath":"/c/supervisor/0.500.0"}]}}`),
			0o644,
		)).To(Succeed())
		sessionsPath := writeSessions("sessions", []map[string]any{
			{"sessionId": "bbbbbbbb-0000-0000-0000-000000000002", "name": "worker-b", "pid": 1002},
		})
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.RunWithDeps(
			context.Background(),
			[]string{"--installed-json", installedPath, "--sessions-json", sessionsPath,
				"--cache-dir", cacheDir},
			&stdout, &stderr,
			pluginversioncensus.Deps{Joiner: failingJoiner{}},
		)
		Expect(exit).To(Equal(0))
		Expect(stderr.String()).To(ContainSubstring(
			"pane read failed (wezterm or ps unreachable) — no jump targets resolved",
		))
		Expect(stdout.String()).To(ContainSubstring("worker-b  —"))
	})

	It("reports no resolvable pane on reload when pane resolution failed", func() {
		cacheDir := GinkgoT().TempDir()
		writeMarker(cacheDir, "0.490.0", 1002, 2000)
		installedPath := filepath.Join(GinkgoT().TempDir(), "installed.json")
		Expect(os.WriteFile(
			installedPath,
			[]byte(`{"plugins":{"supervisor@claude-supervisor":[{"installPath":"/c/supervisor/0.500.0"}]}}`),
			0o644,
		)).To(Succeed())
		sessionsPath := writeSessions("sessions", []map[string]any{
			{"sessionId": "bbbbbbbb-0000-0000-0000-000000000002", "name": "worker-b", "pid": 1002},
		})
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.RunWithDeps(
			context.Background(),
			[]string{"--reload", "--installed-json", installedPath,
				"--sessions-json", sessionsPath, "--cache-dir", cacheDir},
			&stdout, &stderr,
			pluginversioncensus.Deps{Joiner: failingJoiner{}},
		)
		Expect(exit).To(Equal(0))
		Expect(stdout.String()).To(ContainSubstring("(no resolvable pane)"))
		Expect(stdout.String()).To(ContainSubstring("lever: reached 0 pane(s)"))
	})

	It("refuses an unreadable sessions file with exit 2", func() {
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.Run(
			context.Background(),
			[]string{"--sessions-json", filepath.Join(GinkgoT().TempDir(), "absent.json")},
			&stdout, &stderr,
		)
		Expect(exit).To(Equal(2))
		Expect(stderr.String()).To(ContainSubstring("could not read"))
	})

	It("refuses a sessions file that is not a list of records with exit 2", func() {
		path := filepath.Join(GinkgoT().TempDir(), "sessions.json")
		Expect(os.WriteFile(path, []byte(`{"a":1}`), 0o644)).To(Succeed())
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.Run(
			context.Background(), []string{"--sessions-json", path}, &stdout, &stderr,
		)
		Expect(exit).To(Equal(2))
		Expect(stderr.String()).To(ContainSubstring("must hold a list of session records"))
	})

	It("refuses a flag with a missing value with exit 2", func() {
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.Run(
			context.Background(), []string{"--cache-dir"}, &stdout, &stderr,
		)
		Expect(exit).To(Equal(2))
		Expect(stderr.String()).To(ContainSubstring("argument --cache-dir: expected one argument"))
	})

	It("answers an unverified reload when the pid has no marker", func() {
		pid := 4242
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		result := pluginversioncensus.ReloadPane(
			ctx, "5", &pid, GinkgoT().TempDir(),
			"claude-supervisor", "supervisor",
		)
		Expect(result.OK).To(BeFalse())
		Expect(result.Why).To(Equal("no marker before the send — unverified"))
		Expect(result.Pane).NotTo(BeNil())
		Expect(*result.Pane).To(Equal("5"))
	})

	It("refuses an unreadable liveness probe instead of reporting an empty fleet", func() {
		home := GinkgoT().TempDir()
		GinkgoT().Setenv("HOME", home)
		GinkgoT().Setenv("SUPERVISOR_SESSIONS_DIR", "")
		GinkgoT().Setenv("SESSIONS_DIR", "")
		GinkgoT().Setenv("ATTENTION_STORE_URL", "http://127.0.0.1:1")
		_, err := pluginversioncensus.LiveSessions(context.Background())
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("liveness-oracle exited"))
	})

	It("formats marker_mtime like Python's repr(float)", func() {
		cases := []struct {
			value float64
			want  string
		}{
			{value: 2000, want: "2000.0"},
			{value: 1797529664.1876829, want: "1797529664.1876829"},
			{value: 1e16, want: "1e+16"},
			{value: 1e-5, want: "1e-05"},
		}
		for _, tc := range cases {
			raw, err := json.Marshal(pluginversioncensus.PythonFloat(tc.value))
			Expect(err).NotTo(HaveOccurred())
			Expect(string(raw)).To(Equal(tc.want))
		}
	})

	It("escapes non-ASCII JSON output like Python's ensure_ascii", func() {
		home := GinkgoT().TempDir()
		GinkgoT().Setenv("HOME", home)
		sessionsPath := filepath.Join(home, "sessions.json")
		Expect(os.WriteFile(
			sessionsPath,
			[]byte(`[{"sessionId":"aaaaaaaa-0000-0000-0000-000000000001","name":"⚙ Scenario","pid":1001}]`),
			0o644,
		)).To(Succeed())
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.Run(
			context.Background(),
			[]string{"--json", "--no-panes", "--sessions-json", sessionsPath,
				"--installed-json", filepath.Join(home, "absent.json")},
			&stdout, &stderr,
		)
		Expect(exit).To(Equal(0))
		Expect(stdout.String()).To(ContainSubstring("\"\\u2699 Scenario\""))
		Expect(stdout.String()).NotTo(ContainSubstring("⚙"))
	})

	It("reloads a stale session's resolved pane through the injected lever", func() {
		cacheDir := GinkgoT().TempDir()
		writeMarker(cacheDir, "0.490.0", 1002, 2000)
		installedPath := filepath.Join(GinkgoT().TempDir(), "installed.json")
		Expect(os.WriteFile(
			installedPath,
			[]byte(`{"plugins":{"supervisor@claude-supervisor":[{"installPath":"/c/supervisor/0.500.0"}]}}`),
			0o644,
		)).To(Succeed())
		sessionsPath := writeSessions("sessions", []map[string]any{
			{"sessionId": "bbbbbbbb-0000-0000-0000-000000000002", "name": "worker-b", "pid": 1002},
		})
		var gotPanes []string
		reload := func(
			_ context.Context, paneID string, _ *int, _, _, _ string,
		) pluginversioncensus.LeverResult {
			gotPanes = append(gotPanes, paneID)
			return pluginversioncensus.LeverResult{OK: true, Why: "marker moved 0.490.0 → 0.500.0"}
		}
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.RunWithDeps(
			context.Background(),
			[]string{"--reload", "--installed-json", installedPath,
				"--sessions-json", sessionsPath, "--cache-dir", cacheDir},
			&stdout, &stderr,
			pluginversioncensus.Deps{Joiner: mapJoiner{1002: "7"}, Reload: reload},
		)
		Expect(exit).To(Equal(0))
		Expect(gotPanes).To(Equal([]string{"7"}))
		Expect(stdout.String()).To(ContainSubstring("reloaded"))
		Expect(stdout.String()).To(ContainSubstring("lever: reached 1 pane(s)"))
	})

	It("emits the lever JSON with pane, ok and why keys and omits pane when unresolved", func() {
		cacheDir := GinkgoT().TempDir()
		writeMarker(cacheDir, "0.490.0", 1002, 2000)
		installedPath := filepath.Join(GinkgoT().TempDir(), "installed.json")
		Expect(os.WriteFile(
			installedPath,
			[]byte(`{"plugins":{"supervisor@claude-supervisor":[{"installPath":"/c/supervisor/0.500.0"}]}}`),
			0o644,
		)).To(Succeed())
		sessionsPath := writeSessions("sessions", []map[string]any{
			{"sessionId": "bbbbbbbb-0000-0000-0000-000000000002", "name": "worker-b", "pid": 1002},
		})
		reload := func(
			_ context.Context, paneID string, _ *int, _, _, _ string,
		) pluginversioncensus.LeverResult {
			return pluginversioncensus.LeverResult{OK: true, Why: "marker moved 0.490.0 → 0.500.0"}
		}
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.RunWithDeps(
			context.Background(),
			[]string{"--json", "--reload", "--installed-json", installedPath,
				"--sessions-json", sessionsPath, "--cache-dir", cacheDir},
			&stdout, &stderr,
			pluginversioncensus.Deps{Joiner: mapJoiner{1002: "7"}, Reload: reload},
		)
		Expect(exit).To(Equal(0))
		Expect(stdout.String()).To(ContainSubstring(`"lever": {`))
		Expect(stdout.String()).To(ContainSubstring(`"pane": "7"`))
		Expect(stdout.String()).To(ContainSubstring(`"ok": true`))
		decoded := decodeLever(stdout.Bytes())
		Expect(decoded["bbbbbbbb-0000-0000-0000-000000000002"]).To(HaveKeyWithValue("pane", "7"))

		stdout.Reset()
		stderr.Reset()
		exit = pluginversioncensus.RunWithDeps(
			context.Background(),
			[]string{"--json", "--reload", "--installed-json", installedPath,
				"--sessions-json", sessionsPath, "--cache-dir", cacheDir},
			&stdout, &stderr,
			pluginversioncensus.Deps{Joiner: failingJoiner{}, Reload: reload},
		)
		Expect(exit).To(Equal(0))
		Expect(stdout.String()).To(ContainSubstring(`"why": "no resolvable pane"`))
		unresolved := decodeLever(stdout.Bytes())
		Expect(unresolved["bbbbbbbb-0000-0000-0000-000000000002"]).NotTo(HaveKey("pane"))
	})

	It("includes pane and jump in JSON rows when panes were resolved", func() {
		cacheDir := GinkgoT().TempDir()
		writeMarker(cacheDir, "0.490.0", 1002, 2000)
		installedPath := filepath.Join(GinkgoT().TempDir(), "installed.json")
		Expect(os.WriteFile(
			installedPath,
			[]byte(`{"plugins":{"supervisor@claude-supervisor":[{"installPath":"/c/supervisor/0.500.0"}]}}`),
			0o644,
		)).To(Succeed())
		sessionsPath := writeSessions("sessions", []map[string]any{
			{"sessionId": "bbbbbbbb-0000-0000-0000-000000000002", "name": "worker-b", "pid": 1002},
		})
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.RunWithDeps(
			context.Background(),
			[]string{"--json", "--installed-json", installedPath,
				"--sessions-json", sessionsPath, "--cache-dir", cacheDir},
			&stdout, &stderr,
			pluginversioncensus.Deps{Joiner: mapJoiner{1002: "7"}},
		)
		Expect(exit).To(Equal(0))
		Expect(stdout.String()).To(ContainSubstring(`"pane": "7"`))
		Expect(stdout.String()).To(ContainSubstring(`"jump": "/supervisor:jump 7"`))
	})

	It("does not HTML-escape JSON row strings like Python json.dumps", func() {
		home := GinkgoT().TempDir()
		sessionsPath := filepath.Join(home, "sessions.json")
		Expect(os.WriteFile(
			sessionsPath,
			[]byte(`[{"sessionId":"aaaaaaaa-0000-0000-0000-000000000001","name":"a<b>&c","pid":1001}]`),
			0o644,
		)).To(Succeed())
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.Run(
			context.Background(),
			[]string{"--json", "--no-panes", "--sessions-json", sessionsPath,
				"--installed-json", filepath.Join(home, "absent.json")},
			&stdout, &stderr,
		)
		Expect(exit).To(Equal(0))
		Expect(stdout.String()).To(ContainSubstring(`"name": "a<b>&c"`))
		Expect(stdout.String()).NotTo(ContainSubstring("\\u003c"))
	})

	It("rejects an explicit argument on a boolean flag as argparse does", func() {
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.Run(
			context.Background(), []string{"--json=x"}, &stdout, &stderr,
		)
		Expect(exit).To(Equal(2))
		Expect(stderr.String()).To(ContainSubstring("argument --json: ignored explicit argument 'x'"))
	})

	It("refuses an option-like token as a flag value as argparse does", func() {
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.Run(
			context.Background(), []string{"--marketplace", "--plugin"}, &stdout, &stderr,
		)
		Expect(exit).To(Equal(2))
		Expect(stderr.String()).To(ContainSubstring("argument --marketplace: expected one argument"))
	})

	It("accepts a unique long-option prefix as argparse does", func() {
		home := GinkgoT().TempDir()
		sessionsPath := filepath.Join(home, "sessions.json")
		Expect(os.WriteFile(
			sessionsPath,
			[]byte(`[{"sessionId":"aaaaaaaa-0000-0000-0000-000000000001","name":"a","pid":1001}]`),
			0o644,
		)).To(Succeed())
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.Run(
			context.Background(),
			[]string{"--jso", "--no-panes", "--sessions-json", sessionsPath,
				"--installed-json", filepath.Join(home, "absent.json")},
			&stdout, &stderr,
		)
		Expect(exit).To(Equal(0))
		Expect(stdout.String()).To(ContainSubstring(`"rows"`))
	})

	It("prints argparse's help text verbatim", func() {
		var stdout, stderr bytes.Buffer
		exit := pluginversioncensus.Run(
			context.Background(), []string{"--help"}, &stdout, &stderr,
		)
		Expect(exit).To(Equal(0))
		Expect(stdout.String()).To(ContainSubstring(
			"  --reload              THE LEVER: type /reload-plugins into every stale\n" +
				"                        session's pane, then re-read\n",
		))
		Expect(stdout.String()).To(ContainSubstring(
			"                        read the live-session records from this file instead\n" +
				"                        of liveness-oracle" + ".py\n",
		))
	})
})

type failingJoiner struct{}

func (failingJoiner) PanesForPIDs(
	context.Context,
	[]int,
) (map[int]string, error) {
	return nil, os.ErrNotExist
}

var _ pkg.PaneJoiner = failingJoiner{}

type mapJoiner map[int]string

func (m mapJoiner) PanesForPIDs(context.Context, []int) (map[int]string, error) {
	out := make(map[int]string, len(m))
	for pid, pane := range m {
		out[pid] = pane
	}
	return out, nil
}

var _ pkg.PaneJoiner = mapJoiner{}

// decodeLever parses the `--json` payload's lever.results map.
func decodeLever(raw []byte) map[string]map[string]any {
	var payload struct {
		Lever struct {
			Results map[string]map[string]any `json:"results"`
		} `json:"lever"`
	}
	Expect(json.Unmarshal(raw, &payload)).To(Succeed())
	return payload.Lever.Results
}

func intPtr(value int) *int {
	return &value
}
