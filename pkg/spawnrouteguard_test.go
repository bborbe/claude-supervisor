// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// spawnRouteGuardParity is the fixture captured from scripts/spawn-route-guard.py before
// its deletion. The Go port must return the same (decision, reason) for every case.
type spawnRouteGuardParity struct {
	RoleMap map[string]any              `json:"role_map"`
	Pages   map[string]string           `json:"pages"`
	Cases   []spawnRouteGuardParityCase `json:"cases"`
}

// spawnRouteGuardParityCase is one hook payload and the verdict the Python returned.
type spawnRouteGuardParityCase struct {
	Name      string `json:"name"`
	Command   string `json:"command"`
	SessionID string `json:"session_id"`
	Decision  string `json:"decision"`
	Reason    string `json:"reason"`
}

// spawnRouteGuardFixture materialises the parity fixture under a temporary directory and
// returns the config pointing at it.
func spawnRouteGuardFixture() (SpawnRouteGuardConfig, spawnRouteGuardParity) {
	root, err := os.MkdirTemp("", "spawn-route-guard-")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	ginkgo.DeferCleanup(func() { _ = os.RemoveAll(root) })

	data, err := os.ReadFile(filepath.Join("..", "testdata", "spawn-route-guard", "parity.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var parity spawnRouteGuardParity
	gomega.Expect(json.Unmarshal(data, &parity)).To(gomega.Succeed())

	roleMapPath := filepath.Join(root, "wezterm-role-map.json")
	roleMap, err := json.Marshal(parity.RoleMap)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(os.WriteFile(roleMapPath, roleMap, 0o644)).To(gomega.Succeed())

	vaultRoot := filepath.Join(root, "Obsidian")
	for name, body := range parity.Pages {
		path := filepath.Join(vaultRoot, name)
		gomega.Expect(os.MkdirAll(filepath.Dir(path), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(path, []byte(body), 0o644)).To(gomega.Succeed())
	}

	return SpawnRouteGuardConfig{
		StateDir:    filepath.Join(root, "state"),
		RoleMapPath: roleMapPath,
		VaultRoot:   vaultRoot,
		Now:         func() time.Time { return time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC) },
	}, parity
}

var _ = ginkgo.Describe("spawn-route-guard", func() {
	ginkgo.It("matches the parity fixture captured from the Python", func() {
		cfg, parity := spawnRouteGuardFixture()
		gomega.Expect(parity.Cases).NotTo(gomega.BeEmpty())
		for _, oneCase := range parity.Cases {
			decision, reason := SpawnRouteGuardVerdict(context.Background(), cfg, oneCase.Command)
			gomega.Expect(decision).To(gomega.Equal(oneCase.Decision), oneCase.Name)
			gomega.Expect(reason).To(gomega.Equal(oneCase.Reason), oneCase.Name)
		}
	})

	ginkgo.Describe("RunSpawnRouteGuard", func() {
		payload := func(tool, command, session string) string {
			return fmt.Sprintf(`{"tool_name":%q,"session_id":%q,"tool_input":{"command":%q}}`,
				tool, session, command)
		}

		ginkgo.It("allows a non-Bash tool without recording", func() {
			cfg, _ := spawnRouteGuardFixture()
			var stderr bytes.Buffer
			code := RunSpawnRouteGuard(context.Background(), cfg, strings.NewReader(payload("Read", "", "s")), &stderr)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(stderr.String()).To(gomega.BeEmpty())
			_, err := os.Stat(filepath.Join(cfg.StateDir, "s.jsonl"))
			gomega.Expect(os.IsNotExist(err)).To(gomega.BeTrue())
		})

		ginkgo.It("allows an unparseable payload", func() {
			cfg, _ := spawnRouteGuardFixture()
			var stderr bytes.Buffer
			code := RunSpawnRouteGuard(context.Background(), cfg, strings.NewReader("{not json"), &stderr)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(stderr.String()).To(gomega.BeEmpty())
		})

		ginkgo.It("denies with the byte-identical hold-window text and exit 2", func() {
			cfg, _ := spawnRouteGuardFixture()
			var stderr bytes.Buffer
			code := RunSpawnRouteGuard(context.Background(), cfg,
				strings.NewReader(payload("Bash", "wezterm cli spawn --window-id 7", "s")), &stderr)
			gomega.Expect(code).To(gomega.Equal(2))
			gomega.Expect(stderr.String()).To(gomega.Equal(
				"Refused: the role map's Hold window is the operator's parking lot; a spawn " +
					"into it holds a spawn-cap slot while doing no work.\n" +
					"Route the open through the wrapper instead: POST http://127.0.0.1:18090/api/1.0/open\n" +
					"(or the `open_rows` MCP tool). It resolves role→mode, runs the answer-path " +
					"probe and picks the window; a hand-run `wezterm cli spawn` is the shape " +
					"that opened 13 agent rows into Hold on 2026-11-18.\n",
			))
		})

		ginkgo.It("denies with the byte-identical agent-tab text", func() {
			cfg, _ := spawnRouteGuardFixture()
			var stderr bytes.Buffer
			code := RunSpawnRouteGuard(context.Background(), cfg, strings.NewReader(payload("Bash",
				"wezterm cli spawn --resume aaaaaaaa-1111-2222-3333-444444444444", "s")), &stderr)
			gomega.Expect(code).To(gomega.Equal(2))
			gomega.Expect(stderr.String()).To(gomega.Equal(
				"Refused: role: agent never opens a tab — role × mode matrix Rule 2 — " +
					"whatever the row's stored mode: says.\n" +
					"Route the open through the wrapper instead: POST http://127.0.0.1:18090/api/1.0/open\n" +
					"(or the `open_rows` MCP tool). It resolves role→mode, runs the answer-path " +
					"probe and picks the window; a hand-run `wezterm cli spawn` is the shape " +
					"that opened 13 agent rows into Hold on 2026-11-18.\n",
			))
		})

		ginkgo.It("allows a spawn on the kill switch and records it", func() {
			cfg, _ := spawnRouteGuardFixture()
			cfg.KillSwitch = "off"
			// The Python's kill-switch branch reads the session from the environment, never
			// from the payload, so the record is keyed by CLAUDE_CODE_SESSION_ID.
			cfg.SessionID = "s"
			var stderr bytes.Buffer
			code := RunSpawnRouteGuard(context.Background(), cfg,
				strings.NewReader(payload("Bash", "wezterm cli spawn --window-id 7", "s")), &stderr)
			gomega.Expect(code).To(gomega.Equal(0))
			gomega.Expect(stderr.String()).To(gomega.BeEmpty())
			record := spawnRouteGuardReadRecords(cfg, "s")
			gomega.Expect(record).To(gomega.HaveLen(1))
			gomega.Expect(record[0]["decision"]).To(gomega.Equal("allow"))
			gomega.Expect(record[0]["reason"]).To(gomega.Equal("kill-switch"))
		})

		ginkgo.It("records an allow and a deny alike", func() {
			cfg, _ := spawnRouteGuardFixture()
			var stderr bytes.Buffer
			RunSpawnRouteGuard(context.Background(), cfg, strings.NewReader(payload("Bash", "ls", "s")), &stderr)
			RunSpawnRouteGuard(context.Background(), cfg, strings.NewReader(payload("Bash", "wezterm cli spawn --window-id 7", "s")), &stderr)
			record := spawnRouteGuardReadRecords(cfg, "s")
			gomega.Expect(record).To(gomega.HaveLen(2))
			gomega.Expect(record[0]["decision"]).To(gomega.Equal("allow"))
			gomega.Expect(record[1]["decision"]).To(gomega.Equal("deny"))
			gomega.Expect(record[1]["reason"]).To(gomega.Equal("hold-window:7"))
			gomega.Expect(record[1]["ts"]).To(gomega.Equal("2026-12-10T18:00:00Z"))
		})

		ginkgo.It("falls back to CLAUDE_CODE_SESSION_ID when the payload carries none", func() {
			cfg, _ := spawnRouteGuardFixture()
			cfg.SessionID = "env-session"
			var stderr bytes.Buffer
			RunSpawnRouteGuard(context.Background(), cfg,
				strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"ls"}}`), &stderr)
			gomega.Expect(spawnRouteGuardReadRecords(cfg, "env-session")).To(gomega.HaveLen(1))
		})
	})

	ginkgo.Describe("record trim", func() {
		ginkgo.It("keeps the most recent 200 lines once the file passes 256 KB", func() {
			cfg, _ := spawnRouteGuardFixture()
			gomega.Expect(os.MkdirAll(cfg.StateDir, 0o755)).To(gomega.Succeed())
			path := filepath.Join(cfg.StateDir, "big.jsonl")
			body := strings.Repeat(strings.Repeat("x", 1023)+"\n", 300)
			gomega.Expect(os.WriteFile(path, []byte(body), 0o644)).To(gomega.Succeed())
			spawnRouteGuardTrim(path)
			data, err := os.ReadFile(path)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(strings.Count(string(data), "\n")).To(gomega.Equal(200))
		})

		ginkgo.It("leaves a small file alone", func() {
			cfg, _ := spawnRouteGuardFixture()
			gomega.Expect(os.MkdirAll(cfg.StateDir, 0o755)).To(gomega.Succeed())
			path := filepath.Join(cfg.StateDir, "small.jsonl")
			gomega.Expect(os.WriteFile(path, []byte("one\n"), 0o644)).To(gomega.Succeed())
			spawnRouteGuardTrim(path)
			data, err := os.ReadFile(path)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			gomega.Expect(string(data)).To(gomega.Equal("one\n"))
		})
	})

	ginkgo.Describe("role map", func() {
		ginkgo.It("treats a missing role map as no violation", func() {
			cfg, _ := spawnRouteGuardFixture()
			cfg.RoleMapPath = filepath.Join(cfg.VaultRoot, "absent.json")
			decision, reason := SpawnRouteGuardVerdict(context.Background(), cfg, "wezterm cli spawn --window-id 7")
			gomega.Expect(decision).To(gomega.Equal("allow"))
			gomega.Expect(reason).To(gomega.Equal("no-arm-fired"))
		})

		ginkgo.It("treats a null window_id as no violation", func() {
			cfg, _ := spawnRouteGuardFixture()
			path := filepath.Join(cfg.VaultRoot, "null-hold.json")
			gomega.Expect(os.WriteFile(path, []byte(`{"Hold":{"window_id":null}}`), 0o644)).To(gomega.Succeed())
			cfg.RoleMapPath = path
			decision, _ := SpawnRouteGuardVerdict(context.Background(), cfg, "wezterm cli spawn --window-id 7")
			gomega.Expect(decision).To(gomega.Equal("allow"))
		})

		ginkgo.It("reads a quoted session id", func() {
			cfg, _ := spawnRouteGuardFixture()
			page := filepath.Join(cfg.VaultRoot, "private-personal", "25 Tasks", "Quoted Row.md")
			gomega.Expect(os.WriteFile(page, []byte(
				"---\nclaude_session_id: \"ffffffff-1111-2222-3333-444444444444\"\nrole: agent\n---\n",
			), 0o644)).To(gomega.Succeed())
			decision, reason := SpawnRouteGuardVerdict(context.Background(), cfg,
				"wezterm cli spawn --resume ffffffff-1111-2222-3333-444444444444")
			gomega.Expect(decision).To(gomega.Equal("deny"))
			gomega.Expect(reason).To(gomega.Equal("agent-tab:ffffffff"))
		})
	})
})

// spawnRouteGuardReadRecords returns the parsed records written for sessionID.
func spawnRouteGuardReadRecords(cfg SpawnRouteGuardConfig, sessionID string) []map[string]any {
	data, err := os.ReadFile(filepath.Join(cfg.StateDir, sessionID+".jsonl"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	records := make([]map[string]any, 0)
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		gomega.Expect(json.Unmarshal([]byte(line), &record)).To(gomega.Succeed())
		records = append(records, record)
	}
	return records
}
