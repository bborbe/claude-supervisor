// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package standingpermission_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/standingpermission"
)

// The expectations below are the Python's own cases, captured from
// `scripts/tests/test_standing_permission.py` before the port: every stdout line
// and exit code is the contract the Go subcommand must keep.

// fakeAsk stands in for the attention-ask client: `post` prints one item id, `poll`
// prints the configured line.
type fakeAsk struct {
	pollLine string
	calls    [][]string
}

func (f *fakeAsk) exec(_ context.Context, _ time.Duration, name string, args ...string) standingpermission.ExecResult {
	f.calls = append(f.calls, append([]string{name}, args...))
	if len(args) > 0 && args[0] == "post" {
		return standingpermission.ExecResult{Stdout: "ITEM_ID: " + strings.Repeat("a", 32) + "\n"}
	}
	line := f.pollLine
	if line == "" {
		line = "ANSWERED: option: yes, standing"
	}
	return standingpermission.ExecResult{Stdout: line + "\n"}
}

// posted reports whether any recorded call was a `post`.
func (f *fakeAsk) posted() bool {
	for _, call := range f.calls {
		if len(call) > 1 && call[1] == "post" {
			return true
		}
	}
	return false
}

// fixedNow is a pinned local clock so granted_at is deterministic.
var fixedNow = time.Date(2026, time.December, 20, 18, 0, 0, 0, time.FixedZone("CET", 3600))

// harness is one isolated store plus a fake attention-ask.
type harness struct {
	store  string
	ask    *fakeAsk
	config standingpermission.Config
}

func newHarness(store string, poll string) *harness {
	ask := &fakeAsk{pollLine: poll}
	return &harness{
		store: store,
		ask:   ask,
		config: standingpermission.Config{
			Exec: ask.exec,
			Now:  func() time.Time { return fixedNow },
			Getenv: func(name string) string {
				if name == "STANDING_PERMISSION_DIR" {
					return store
				}
				return ""
			},
		},
	}
}

func (h *harness) run(argv ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := standingpermission.Run(context.Background(), h.config, argv, &out, &errOut)
	return code, out.String(), errOut.String()
}

// writeEntry writes one raw store file.
func writeEntry(store, name, body string) {
	gomega.Expect(os.MkdirAll(store, 0o755)).To(gomega.Succeed())
	gomega.Expect(os.WriteFile(filepath.Join(store, name+".json"), []byte(body), 0o600)).To(gomega.Succeed())
}

// entryJSON renders one store entry.
func entryJSON(fields map[string]any) string {
	encoded, err := json.Marshal(fields)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return string(encoded)
}

// storeFiles lists the store's JSON files.
func storeFiles(store string) []string {
	matches, err := filepath.Glob(filepath.Join(store, "*.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return matches
}

var _ = ginkgo.Describe("standing-permission", func() {
	var store string
	var h *harness

	ginkgo.BeforeEach(func() {
		store = ginkgo.GinkgoT().TempDir()
		h = newHarness(store, "")
	})

	ginkgo.It("refuses a check without an entry", func() {
		code, stdout, _ := h.run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("NOT-GRANTED"))
	})

	ginkgo.It("refuses a request of an operator-only form and writes nothing", func() {
		code, stdout, _ := h.run("request", "--key", "bad", "--tool", "Bash", "--input", "cat ~/.netrc")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.ContainSubstring("operator-only form: secret"))
		gomega.Expect(storeFiles(store)).To(gomega.BeEmpty())
		gomega.Expect(h.ask.calls).To(gomega.BeEmpty())
	})

	ginkgo.It("honours a valid entry", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{
			"key": "execute-goal", "card_id": strings.Repeat("a", 32),
			"granted_at": "now", "tool": "Bash", "input": "echo hi",
		}))
		code, stdout, _ := h.run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("GRANTED"))
	})

	ginkgo.It("ignores a key that disagrees with the filename", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{
			"key": "other", "card_id": strings.Repeat("a", 32),
		}))
		code, stdout, _ := h.run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("NOT-GRANTED"))
	})

	ginkgo.It("ignores unreadable JSON", func() {
		writeEntry(store, "execute-goal", "{not json")
		code, _, _ := h.run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(1))
	})

	ginkgo.It("ignores JSON with trailing data", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{
			"key": "execute-goal", "card_id": strings.Repeat("a", 32),
		})+" trailing")
		code, _, _ := h.run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(1))
	})

	ginkgo.It("ignores an entry without a card id", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{"key": "execute-goal"}))
		code, _, _ := h.run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(1))
	})

	ginkgo.It("refuses a stored grant for an operator-only call", func() {
		writeEntry(store, "secret-read", entryJSON(map[string]any{
			"key": "secret-read", "card_id": strings.Repeat("b", 32),
		}))
		code, stdout, _ := h.run("check", "--key", "secret-read", "--tool", "Bash", "--input", "cat ~/.netrc")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("operator-only form: secret"))
	})

	ginkgo.It("is key-scoped", func() {
		writeEntry(store, "plan-goal", entryJSON(map[string]any{
			"key": "plan-goal", "card_id": strings.Repeat("d", 32),
		}))
		code, stdout, _ := h.run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("NOT-GRANTED"))
	})

	ginkgo.It("is call-scoped", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{
			"key": "execute-goal", "tool": "Skill",
			"input": `{"skill":"vault-cli:execute-goal"}`, "card_id": strings.Repeat("e", 32),
		}))
		code, stdout, _ := h.run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("not this call"))
		gomega.Expect(filepath.Join(store, "execute-goal.json")).To(gomega.BeAnExistingFile())
	})

	ginkgo.It("matches the call it was asked for", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{
			"key": "execute-goal", "tool": "Skill",
			"input": `{"skill":"vault-cli:execute-goal"}`, "card_id": strings.Repeat("f", 32),
		}))
		code, stdout, _ := h.run("check", "--key", "execute-goal", "--tool", "Skill",
			"--input", `{"skill":"vault-cli:execute-goal"}`)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("GRANTED"))
	})

	ginkgo.It("refuses a hand-written entry whose card is open", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{
			"key": "execute-goal", "card_id": strings.Repeat("1", 32),
		}))
		h.ask.pollLine = "OPEN"
		code, stdout, _ := h.run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("not an operator answer"))
	})

	ginkgo.It("refuses a card answered no", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{
			"key": "execute-goal", "card_id": strings.Repeat("2", 32),
		}))
		h.ask.pollLine = "ANSWERED: option: no"
		code, stdout, _ := h.run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("not an operator answer"))
	})

	ginkgo.It("does not release a pending request", func() {
		h.ask.pollLine = "OPEN"
		code, stdout, _ := h.run("request", "--key", "execute-goal", "--tool", "Skill",
			"--input", `{"skill":"vault-cli:execute-goal"}`)
		gomega.Expect(code).To(gomega.Equal(3))
		gomega.Expect(stdout).To(gomega.ContainSubstring("PENDING"))
		gomega.Expect(filepath.Join(store, "execute-goal.json")).NotTo(gomega.BeAnExistingFile())
	})

	ginkgo.It("refuses a half-specified check as a usage error", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{
			"key": "execute-goal", "card_id": strings.Repeat("3", 32),
		}))
		code, stdout, stderr := h.run("check", "--key", "execute-goal", "--tool", "Skill")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stderr).To(gomega.ContainSubstring("required"))
		gomega.Expect(stdout).NotTo(gomega.ContainSubstring("GRANTED"))
	})

	ginkgo.It("resumes polling an existing card and grants", func() {
		code, stdout, _ := h.run("request", "--key", "execute-goal", "--tool", "Skill",
			"--input", `{"skill":"vault-cli:execute-goal"}`, "--resume", strings.Repeat("4", 32))
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("GRANTED"))
		gomega.Expect(h.ask.posted()).To(gomega.BeFalse())
		raw, err := os.ReadFile(filepath.Join(store, "execute-goal.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(raw)).To(gomega.ContainSubstring(strings.Repeat("4", 32)))
	})

	ginkgo.It("reuses an existing grant without posting", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{
			"key": "execute-goal", "tool": "Skill",
			"input": `{"skill":"vault-cli:execute-goal"}`, "card_id": strings.Repeat("5", 32),
		}))
		code, stdout, _ := h.run("request", "--key", "execute-goal", "--tool", "Skill",
			"--input", `{"skill":"vault-cli:execute-goal"}`)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("(existing)"))
		gomega.Expect(stdout).NotTo(gomega.ContainSubstring("POSTED"))
		gomega.Expect(h.ask.posted()).To(gomega.BeFalse())
	})

	ginkgo.It("refuses a traversing key on revoke", func() {
		code, stdout, _ := h.run("revoke", "--key", "../../settings")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.ContainSubstring("REFUSED"))
	})

	ginkgo.It("refuses a traversing key on show", func() {
		code, stdout, _ := h.run("show", "--key", "../../settings")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.ContainSubstring("REFUSED"))
	})

	ginkgo.It("revokes an entry", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{
			"key": "execute-goal", "card_id": strings.Repeat("c", 32),
		}))
		code, stdout, _ := h.run("revoke", "--key", "execute-goal")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal("REVOKED: execute-goal\n"))
		gomega.Expect(filepath.Join(store, "execute-goal.json")).NotTo(gomega.BeAnExistingFile())
	})

	ginkgo.It("reports NONE on an empty store", func() {
		code, stdout, _ := h.run("show")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal("NONE\n"))
	})

	ginkgo.It("refuses an invalid key", func() {
		code, stdout, _ := h.run("check", "--key", "../escape", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(2))
		gomega.Expect(stdout).To(gomega.ContainSubstring("REFUSED"))
	})

	ginkgo.It("prints show output the way Python json.dumps(sort_keys=True) does", func() {
		writeEntry(store, "execute-goal", entryJSON(map[string]any{
			"key": "execute-goal", "card_id": strings.Repeat("a", 32),
			"granted_at": "now", "tool": "Bash", "input": "echo hi",
		}))
		code, stdout, _ := h.run("show", "--key", "execute-goal")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.Equal(
			`{"card_id": "` + strings.Repeat("a", 32) +
				`", "granted_at": "now", "input": "echo hi", "key": "execute-goal", "tool": "Bash"}` + "\n"))
	})

	ginkgo.It("writes the grant with the Python writer's field order and format", func() {
		code, _, _ := h.run("request", "--key", "execute-goal", "--tool", "Skill",
			"--input", `{"skill":"vault-cli:execute-goal"}`, "--resume", strings.Repeat("4", 32))
		gomega.Expect(code).To(gomega.Equal(0))
		raw, err := os.ReadFile(filepath.Join(store, "execute-goal.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(string(raw)).To(gomega.Equal(`{
  "key": "execute-goal",
  "tool": "Skill",
  "input": "{\"skill\":\"vault-cli:execute-goal\"}",
  "action": "Skill: {\"skill\":\"vault-cli:execute-goal\"}",
  "form": null,
  "card_id": "` + strings.Repeat("4", 32) + `",
  "granted_at": "2026-12-20T18:00:00+0100",
  "granted_by": "operator"
}
`))
	})

	ginkgo.It("posts the standing card with the Python payload and options", func() {
		code, stdout, _ := h.run("request", "--key", "execute-goal", "--tool", "Skill",
			"--input", `{"skill":"vault-cli:execute-goal"}`)
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("POSTED: execute-goal card=" + strings.Repeat("a", 32)))
		gomega.Expect(stdout).To(gomega.ContainSubstring("GRANTED: execute-goal card=" + strings.Repeat("a", 32)))
		gomega.Expect(h.ask.calls).To(gomega.HaveLen(2))
		post := h.ask.calls[0]
		gomega.Expect(post[1]).To(gomega.Equal("post"))
		gomega.Expect(post).To(gomega.ContainElement("--dedup-key"))
		gomega.Expect(post).To(gomega.ContainElement("standing-execute-goal"))
		gomega.Expect(post).To(gomega.ContainElement("--recommend"))
		gomega.Expect(post).To(gomega.ContainElements("--option", "yes, standing", "--option", "no"))
	})

	ginkgo.It("reports a declined card without writing a grant", func() {
		h.ask.pollLine = "ANSWERED: option: no"
		code, stdout, _ := h.run("request", "--key", "execute-goal", "--tool", "Skill",
			"--input", `{"skill":"vault-cli:execute-goal"}`)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("DECLINED"))
		gomega.Expect(filepath.Join(store, "execute-goal.json")).NotTo(gomega.BeAnExistingFile())
	})

	ginkgo.It("reports a non-ANSWERED terminal without writing a grant", func() {
		h.ask.pollLine = "HIDDEN"
		code, stdout, _ := h.run("request", "--key", "execute-goal", "--tool", "Skill",
			"--input", `{"skill":"vault-cli:execute-goal"}`)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("NOT-GRANTED: HIDDEN"))
		gomega.Expect(filepath.Join(store, "execute-goal.json")).NotTo(gomega.BeAnExistingFile())
	})
})

var _ = ginkgo.Describe("the default exec path", func() {
	ginkgo.It("runs the STANDING_PERMISSION_ASK binary and parses its lines", func() {
		store := ginkgo.GinkgoT().TempDir()
		script := filepath.Join(store, "ask.sh")
		gomega.Expect(os.WriteFile(script, []byte(
			"#!/bin/sh\n"+
				"if [ \"$1\" = \"post\" ]; then echo \"ITEM_ID: "+strings.Repeat("a", 32)+"\"; "+
				"else echo \"ANSWERED: option: yes, standing\"; fi\n"), 0o755)).To(gomega.Succeed())
		cfg := standingpermission.Config{
			Now: func() time.Time { return fixedNow },
			Getenv: func(name string) string {
				switch name {
				case "STANDING_PERMISSION_DIR":
					return store
				case "STANDING_PERMISSION_ASK":
					return script
				default:
					return ""
				}
			},
		}
		var out bytes.Buffer
		code := standingpermission.Run(context.Background(), cfg,
			[]string{"request", "--key", "execute-goal", "--tool", "Skill",
				"--input", `{"skill":"vault-cli:execute-goal"}`}, &out, &bytes.Buffer{})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("GRANTED: execute-goal"))
		gomega.Expect(filepath.Join(store, "execute-goal.json")).To(gomega.BeAnExistingFile())
	})
})

var _ = ginkgo.Describe("the Bash scope rule", func() {
	const scope = "cd /Users/bborbe/Documents/workspaces/echo-sky-run-improve-1-4 && npx vitest run"
	const key = "vitest-run-echo-sky-run-1-4"

	var store string
	var h *harness

	ginkgo.BeforeEach(func() {
		store = ginkgo.GinkgoT().TempDir()
		writeEntry(store, key, entryJSON(map[string]any{
			"key": key, "tool": "Bash", "input": scope, "card_id": strings.Repeat("7", 32),
		}))
		h = newHarness(store, "")
	})

	ginkgo.It("passes the four live shapes", func() {
		shapes := []string{
			scope,
			scope + " 2>&1 | sed -n '1,80p'",
			scope + ` 2>&1 | grep -E "FAIL|PASS" | head -n 20`,
			scope + " src/levels/level2-3.replay.test.ts",
		}
		for _, live := range shapes {
			code, stdout, _ := h.run("check", "--key", key, "--tool", "Bash", "--input", live)
			gomega.Expect(code).To(gomega.Equal(0), live)
			gomega.Expect(stdout).To(gomega.ContainSubstring("GRANTED"), live)
		}
	})

	ginkgo.It("refuses a different command class", func() {
		code, stdout, _ := h.run("check", "--key", key, "--tool", "Bash",
			"--input", "cd /Users/bborbe/Documents/workspaces/echo-sky-run-improve-1-4 && npm run build")
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("not this call"))
	})

	ginkgo.It("refuses a matching prefix with a write tail", func() {
		code, _, _ := h.run("check", "--key", key, "--tool", "Bash",
			"--input", scope+" && echo hi")
		gomega.Expect(code).To(gomega.Equal(1))
	})

	ginkgo.It("refuses a separator-suffixed stored scope", func() {
		writeEntry(store, key, entryJSON(map[string]any{
			"key": key, "tool": "Bash", "input": scope + " &&", "card_id": strings.Repeat("7", 32),
		}))
		code, _, _ := h.run("check", "--key", key, "--tool", "Bash",
			"--input", scope+" && echo hi")
		gomega.Expect(code).To(gomega.Equal(1))
	})

	ginkgo.It("keeps non-Bash matching exact", func() {
		writeEntry(store, "skill-key", entryJSON(map[string]any{
			"key": "skill-key", "tool": "Skill", "input": `{"a": 1}`,
			"card_id": strings.Repeat("8", 32),
		}))
		code, stdout, _ := h.run("check", "--key", "skill-key", "--tool", "Skill", "--input", `{"a":1}`)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(stdout).To(gomega.ContainSubstring("not this call"))
	})
})

var _ = ginkgo.Describe("the legacy store fallback", func() {
	ginkgo.It("reads, shows, prefers the current store, revokes and respects an explicit dir", func() {
		home := ginkgo.GinkgoT().TempDir()
		legacy := filepath.Join(home, ".claude", "state", "standing-permissions")
		current := filepath.Join(home, ".local", "state", "claude-supervisor", "standing-permissions")
		ginkgo.GinkgoT().Setenv("HOME", home)
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", "")
		ginkgo.GinkgoT().Setenv("STANDING_PERMISSION_DIR", "")

		entry := func(cardID string) string {
			return entryJSON(map[string]any{
				"key": "execute-goal", "card_id": cardID, "granted_at": "now",
				"tool": "Bash", "input": "echo hi",
			})
		}
		ask := &fakeAsk{}
		cfg := standingpermission.Config{Exec: ask.exec}
		runDefault := func(argv ...string) (int, string) {
			var out, errOut bytes.Buffer
			code := standingpermission.Run(context.Background(), cfg, argv, &out, &errOut)
			return code, out.String()
		}

		// A grant in the legacy store still releases its call.
		writeEntry(legacy, "execute-goal", entry(strings.Repeat("a", 32)))
		code, stdout := runDefault("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(stdout).To(gomega.ContainSubstring("GRANTED"))
		_, shown := runDefault("show")
		gomega.Expect(shown).To(gomega.ContainSubstring("execute-goal"))

		// The current store wins over the legacy one.
		writeEntry(current, "execute-goal", entry(strings.Repeat("b", 32)))
		_, preferred := runDefault("show", "--key", "execute-goal")
		gomega.Expect(preferred).To(gomega.ContainSubstring(strings.Repeat("b", 32)))
		gomega.Expect(preferred).NotTo(gomega.ContainSubstring(strings.Repeat("a", 32)))

		// Revoke removes the grant from both stores.
		code, revoked := runDefault("revoke", "--key", "execute-goal")
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(revoked).To(gomega.ContainSubstring("REVOKED"))
		gomega.Expect(filepath.Join(legacy, "execute-goal.json")).NotTo(gomega.BeAnExistingFile())
		gomega.Expect(filepath.Join(current, "execute-goal.json")).NotTo(gomega.BeAnExistingFile())
	})

	ginkgo.It("does not read the legacy store for an explicit store dir", func() {
		home := ginkgo.GinkgoT().TempDir()
		legacy := filepath.Join(home, ".claude", "state", "standing-permissions")
		writeEntry(legacy, "execute-goal", entryJSON(map[string]any{
			"key": "execute-goal", "card_id": strings.Repeat("a", 32), "granted_at": "now",
			"tool": "Bash", "input": "echo hi",
		}))
		ginkgo.GinkgoT().Setenv("HOME", home)
		ginkgo.GinkgoT().Setenv("XDG_STATE_HOME", "")
		cfg := standingpermission.Config{
			Exec: (&fakeAsk{}).exec,
			Getenv: func(name string) string {
				if name == "STANDING_PERMISSION_DIR" {
					return filepath.Join(home, "elsewhere")
				}
				return ""
			},
		}
		var out, errOut bytes.Buffer
		code := standingpermission.Run(context.Background(), cfg,
			[]string{"check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi"},
			&out, &errOut)
		gomega.Expect(code).To(gomega.Equal(1))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("NOT-GRANTED"))
	})
})
