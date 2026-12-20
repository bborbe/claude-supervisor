// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regressionsweep_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.yaml.in/yaml/v3"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/regressionsweep"
)

func TestRegressionSweep(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "regressionsweep suite")
}

func lines(s string) []string { return strings.Split(s, "\n") }

// fixtureVaultAPI serves a temp vault tree through the vault-api row and page
// shapes the sweep reads, and an outage on demand. It is test code: the fixture
// pages are parsed here, in a _test.go file.
type fixtureVaultAPI struct {
	root         string
	vaultName    string
	rowsOverride map[string][]pkg.VaultAPIRow
	rowsErr      error
	pageErr      error
}

func (f *fixtureVaultAPI) ListAll(
	_ context.Context, kind string,
) ([]pkg.VaultAPIRow, error) {
	return f.rows(kind)
}

func (f *fixtureVaultAPI) ListFields(
	_ context.Context, kind string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	return f.rows(kind)
}

func (f *fixtureVaultAPI) rows(kind string) ([]pkg.VaultAPIRow, error) {
	if f.rowsErr != nil {
		return nil, f.rowsErr
	}
	if override, ok := f.rowsOverride[kind]; ok {
		return override, nil
	}
	folder := map[string]string{"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}[kind]
	entries, err := os.ReadDir(filepath.Join(f.root, folder))
	if err != nil {
		return []pkg.VaultAPIRow{}, nil
	}
	out := []pkg.VaultAPIRow{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(f.root, folder, entry.Name()))
		if readErr != nil {
			continue
		}
		text := strings.ReplaceAll(string(raw), "\r\n", "\n")
		fm, _ := fixtureSplit(text)
		stem := strings.TrimSuffix(entry.Name(), ".md")
		row := pkg.VaultAPIRow{
			ID:     stem,
			Title:  stem,
			Path:   folder + "/" + entry.Name(),
			Vault:  f.vaultName,
			Status: fixtureScalar(fm, "status"),
			Goals:  fixtureList(fm, "goals"),
		}
		if createdDate := fixtureScalar(fm, "created_date"); createdDate != "" {
			value := createdDate
			row.CreatedDate = &value
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (f *fixtureVaultAPI) Page(
	_ context.Context, kind, id, _ string,
) (pkg.VaultAPIPage, error) {
	if f.pageErr != nil {
		return pkg.VaultAPIPage{}, f.pageErr
	}
	folder := map[string]string{"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}[kind]
	path := filepath.Join(f.root, folder, id+".md")
	raw, err := os.ReadFile(path)
	if err != nil {
		return pkg.VaultAPIPage{}, errors.New("no such page")
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	fm, body := fixtureSplit(text)
	page := pkg.VaultAPIPage{Body: body, Frontmatter: map[string]any{}}
	_ = yaml.Unmarshal([]byte(fm), &page.Frontmatter)
	if kind == "topic" {
		page.Members = fixtureMembers(body)
	}
	page.Created = fixtureScalar(fm, "created")
	page.WikilinkLinks = fixtureWikilinkTargets(page.Frontmatter)
	return page, nil
}

var fixtureWikilinkRe = regexp.MustCompile(`\[\[([^\[\]|#]+)(?:[#|][^\]]*)?\]\]`)

// fixtureWikilinkTargets mirrors the `wikilink_targets` field vault-api serves:
// every `[[target]]` name the frontmatter values carry, deduplicated in key
// order.
func fixtureWikilinkTargets(fm map[string]any) []string {
	out := []string{}
	seen := map[string]struct{}{}
	keys := make([]string, 0, len(fm))
	for key := range fm {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		for _, m := range fixtureWikilinkRe.FindAllStringSubmatch(fmt.Sprint(fm[key]), -1) {
			if _, ok := seen[m[1]]; ok {
				continue
			}
			seen[m[1]] = struct{}{}
			out = append(out, m[1])
		}
	}
	return out
}

type fixtureVaultLister struct{ vault pkg.Vault }

func (l fixtureVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return []pkg.Vault{l.vault}, nil
}

var fixtureFrontmatterRe = regexp.MustCompile(`(?s)^---\n(.*?)\n---`)

func fixtureSplit(text string) (string, string) {
	match := fixtureFrontmatterRe.FindStringSubmatchIndex(text)
	if match == nil {
		return "", text
	}
	return text[match[2]:match[3]], text[match[1]:]
}

func fixtureScalar(block, key string) string {
	match := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:\s*(.+)$`).FindStringSubmatch(block)
	if match == nil {
		return ""
	}
	value := strings.TrimSpace(match[1])
	value = strings.Trim(value, `"`)
	value = strings.Trim(value, `'`)
	return value
}

func fixtureList(block, key string) []string {
	out := []string{}
	collecting := false
	heading := regexp.MustCompile(`^` + regexp.QuoteMeta(key) + `:\s*$`)
	item := regexp.MustCompile(`^\s+-\s+(.*)$`)
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if heading.MatchString(line) {
			collecting = true
			continue
		}
		if collecting {
			if match := item.FindStringSubmatch(line); match != nil {
				value := strings.TrimSpace(match[1])
				value = strings.Trim(value, `"`)
				value = strings.Trim(value, `'`)
				out = append(out, value)
			} else if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, " ") {
				break
			}
		}
	}
	return out
}

var fixtureGoalsSection = regexp.MustCompile(`(?ms)^## Goals\s*\n(.*?)(?:\n## |\n# |\z)`)

var fixtureGoalsItem = regexp.MustCompile(`^\s*-\s*\[\[(.+?)\]\]`)

func fixtureMembers(body string) []string {
	match := fixtureGoalsSection.FindStringSubmatch(body)
	if match == nil {
		return []string{}
	}
	members := []string{}
	for _, line := range strings.Split(match[1], "\n") {
		if hit := fixtureGoalsItem.FindStringSubmatch(line); hit != nil {
			members = append(members, strings.TrimSpace(hit[1]))
		}
	}
	return members
}

var _ = Describe("regressionsweep", func() {
	Describe("HasMetric", func() {
		It("accepts a section with a fenced command and a measured reading", func() {
			body := lines("Intro\n\n# Regression metric\n\n**Command:**\n\n```\nrun x\n```\n\n**Reading:** 12 rows")
			Expect(regressionsweep.HasMetric(body)).To(BeTrue())
		})
		It("accepts a fenced transcript whose output line carries a number", func() {
			body := lines("# Regression metric\n\n```\n$ run x\nrows=7\n```")
			Expect(regressionsweep.HasMetric(body)).To(BeTrue())
		})
		It("refuses a heading with an empty, prose-only or unmeasured section", func() {
			Expect(regressionsweep.HasMetric(lines("# Regression metric"))).To(BeFalse())
			Expect(regressionsweep.HasMetric(lines("# Regression metric\n\nprose only"))).To(BeFalse())
			Expect(regressionsweep.HasMetric(lines(
				"# Regression metric\n\n**Command:**\n\n```\necho ok\n```\n\n**Metric:** whether X reproduces",
			))).To(BeFalse())
		})
		It("refuses a threshold beside a stub command", func() {
			Expect(regressionsweep.HasMetric(lines(
				"# Regression metric\n\n**Command:**\n\n```\necho ok\n```\n\n**Threshold:** 0",
			))).To(BeFalse())
		})
		It("refuses a lone prompt line whose own digits are not a reading", func() {
			Expect(regressionsweep.HasMetric(lines(
				"# Regression metric\n\n```\n$ python3 foo.py\n```",
			))).To(BeFalse())
		})
		It("ignores headings inside fenced blocks", func() {
			body := lines("```\n# Regression metric\n```\n\n# Regression metric\n\n**Command:** x\n\n**Reading:** 1")
			Expect(regressionsweep.HasMetric(body)).To(BeTrue())
		})
	})

	Describe("helpers", func() {
		It("strips folders and .md from wikilink targets", func() {
			Expect(regressionsweep.LinkName("24 Goals/X.md")).To(Equal("X"))
			Expect(regressionsweep.LinkName("X")).To(Equal("X"))
		})
	})

	Describe("CLI refusals and round receipt", func() {
		var root, vault, topicDir, tasksDir string
		BeforeEach(func() {
			root = GinkgoT().TempDir()
			vault = filepath.Join(root, "vault")
			topicDir = filepath.Join(vault, "23 Topics")
			tasksDir = filepath.Join(vault, "25 Tasks")
			Expect(os.MkdirAll(topicDir, 0o755)).To(Succeed())
			Expect(os.MkdirAll(tasksDir, 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(topicDir, "T.md"), []byte("## Goals\n- [[G]]\n"), 0o644)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(tasksDir, "A.md"), []byte(
				"---\ncreated_date: \"2026-11-01\"\ngoals:\n    - '[[G]]'\n---\nNo metric.\n",
			), 0o644)).To(Succeed())
		})
		cfg := func(out, errOut *bytes.Buffer) regressionsweep.Config {
			return regressionsweep.Config{
				Env:      func(string) string { return "" },
				HomeDir:  func() (string, error) { return root, nil },
				Now:      func() time.Time { return time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC) },
				Stdout:   out,
				Stderr:   errOut,
				VaultAPI: &fixtureVaultAPI{root: vault, vaultName: "vault"},
				Vaults:   fixtureVaultLister{vault: pkg.Vault{Name: "vault", Path: vault}},
			}
		}

		It("refuses an unknown topic with exit 2 and writes the error JSON to --out", func() {
			var out, errOut bytes.Buffer
			outPath := filepath.Join(root, "out", "err.json")
			code := regressionsweep.Main([]string{"--topic", "Nope", "--vault", vault, "--out", outPath}, cfg(&out, &errOut))
			Expect(code).To(Equal(2))
			Expect(errOut.String()).To(ContainSubstring("topic page not found"))
			written, err := os.ReadFile(outPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(written)).To(ContainSubstring(`"exit": 2`))
		})

		It("refuses --round-receipt without --out with exit 2", func() {
			var out, errOut bytes.Buffer
			code := regressionsweep.Main([]string{
				"--topic", "T", "--vault", vault, "--round-receipt", filepath.Join(root, "r.json"),
			}, cfg(&out, &errOut))
			Expect(code).To(Equal(2))
			Expect(errOut.String()).To(ContainSubstring("--round-receipt needs --out"))
		})

		It("exits 4 when the receipt has no round_started_at", func() {
			var out, errOut bytes.Buffer
			receipt := filepath.Join(root, "r.json")
			Expect(os.WriteFile(receipt, []byte(`{"other":1}`), 0o644)).To(Succeed())
			code := regressionsweep.Main([]string{
				"--topic", "T", "--vault", vault,
				"--out", filepath.Join(root, "o.json"), "--round-receipt", receipt,
			}, cfg(&out, &errOut))
			Expect(code).To(Equal(4))
			Expect(errOut.String()).To(ContainSubstring("no round_started_at in receipt"))
		})

		It("writes once per round and skips the second call for the same round", func() {
			receipt := filepath.Join(root, "r.json")
			Expect(os.WriteFile(receipt, []byte(`{"round_started_at": 1765968000}`), 0o644)).To(Succeed())
			outPath := filepath.Join(root, "o.json")
			args := []string{
				"--topic", "T", "--vault", vault, "--out", outPath, "--round-receipt", receipt,
			}
			var out, errOut bytes.Buffer
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			Expect(out.String()).To(ContainSubstring("[NO HISTORY"))
			out.Reset()
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			Expect(out.String()).To(ContainSubstring("already recorded — skip"))
		})

		It("retries a failed round instead of treating the error document as a recorded reading", func() {
			receipt := filepath.Join(root, "r.json")
			Expect(os.WriteFile(receipt, []byte(`{"round_started_at": 1765968000}`), 0o644)).To(Succeed())
			outPath := filepath.Join(root, "o.json")
			args := []string{
				"--topic", "Nope", "--vault", vault, "--out", outPath, "--round-receipt", receipt,
			}
			var out, errOut bytes.Buffer
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(2))
			written, err := os.ReadFile(outPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(written)).To(ContainSubstring(`"error"`))
			Expect(string(written)).To(ContainSubstring(`"round_started_at": 1765968000`))
			Expect(os.WriteFile(filepath.Join(topicDir, "Nope.md"), []byte("## Goals\n- [[G]]\n"), 0o644)).To(Succeed())
			out.Reset()
			errOut.Reset()
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			Expect(out.String()).To(ContainSubstring("[NO HISTORY"))
			Expect(out.String()).NotTo(ContainSubstring("already recorded — skip"))
		})

		It("answers from the client even when an on-disk page says otherwise", func() {
			// The on-disk task links goal G; the client row links a different goal,
			// so the task drops out of the population and the sweep refuses with
			// exit 3 rather than reading the disk page.
			var out, errOut bytes.Buffer
			code := regressionsweep.Main([]string{
				"--topic", "T", "--vault", vault,
			}, regressionsweep.Config{
				Env:     func(string) string { return "" },
				HomeDir: func() (string, error) { return root, nil },
				Now:     func() time.Time { return time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC) },
				Stdout:  &out,
				Stderr:  &errOut,
				VaultAPI: &fixtureVaultAPI{
					root: vault, vaultName: "vault",
					rowsOverride: map[string][]pkg.VaultAPIRow{
						"task": {{
							ID: "A", Title: "A", Path: "25 Tasks/A.md", Vault: "vault",
							Status: "next", Goals: []string{"[[Other]]"},
						}},
					},
				},
				Vaults: fixtureVaultLister{vault: pkg.Vault{Name: "vault", Path: vault}},
			})
			Expect(code).To(Equal(3))
			Expect(errOut.String()).To(ContainSubstring("links any of the 1 goals"))
		})

		It("fails closed on a vault-api outage", func() {
			var out, errOut bytes.Buffer
			code := regressionsweep.Main([]string{
				"--topic", "T", "--vault", vault,
			}, regressionsweep.Config{
				Env:      func(string) string { return "" },
				HomeDir:  func() (string, error) { return root, nil },
				Now:      func() time.Time { return time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC) },
				Stdout:   &out,
				Stderr:   &errOut,
				VaultAPI: &fixtureVaultAPI{root: vault, vaultName: "vault", rowsErr: pkg.ErrVaultAPIUnavailable},
				Vaults:   fixtureVaultLister{vault: pkg.Vault{Name: "vault", Path: vault}},
			})
			Expect(code).To(Equal(1))
			Expect(errOut.String()).To(ContainSubstring("vault-api unavailable"))
		})

		It("refuses a bad receipt and reports a vault error before reading the vault-api", func() {
			var out, errOut bytes.Buffer
			outPath := filepath.Join(root, "o.json")
			broken := regressionsweep.Config{
				Env: func(string) string { return "" }, HomeDir: func() (string, error) { return root, nil },
				Now:    func() time.Time { return time.Date(2026, 12, 17, 17, 0, 0, 0, time.UTC) },
				Stdout: &out, Stderr: &errOut,
				VaultAPI: &fixtureVaultAPI{root: vault, vaultName: "vault", rowsErr: pkg.ErrVaultAPIUnavailable},
				Vaults:   fixtureVaultLister{vault: pkg.Vault{Name: "other", Path: "/elsewhere"}},
			}
			Expect(regressionsweep.Main([]string{"--topic", "T", "--vault", vault, "--round-receipt", filepath.Join(root, "r.json")}, broken)).To(Equal(2))
			Expect(regressionsweep.Main([]string{"--topic", "T", "--vault", vault, "--out", outPath}, broken)).To(Equal(1))
			written, err := os.ReadFile(outPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(written)).To(ContainSubstring(`"error"`))
		})

		It("counts a frontmatter-only wikilink as a repair target", func() {
			Expect(os.Remove(filepath.Join(tasksDir, "A.md"))).To(Succeed())
			Expect(os.WriteFile(filepath.Join(tasksDir, "B.md"), []byte(
				"---\ncreated_date: \"2026-11-01\"\ngoals:\n    - '[[G]]'\n---\n# Regression metric\n\n**Command:**\n\n```\nrun x\n```\n\n**Reading:** 12 rows\n",
			), 0o644)).To(Succeed())
			history := filepath.Join(root, "history")
			outPath := filepath.Join(root, "o.json")
			args := []string{"--topic", "T", "--vault", vault, "--out", outPath, "--history-dir", history}
			var out, errOut bytes.Buffer
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			for _, name := range []string{"A", "C", "D", "E"} {
				Expect(os.WriteFile(filepath.Join(tasksDir, name+".md"), []byte(
					"---\ncreated_date: \"2026-11-01\"\ngoals:\n    - '[[G]]'\n---\nNo metric.\n",
				), 0o644)).To(Succeed())
			}
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			Expect(os.WriteFile(filepath.Join(tasksDir, "R.md"), []byte(
				"---\ncreated_date: \"2026-12-18\"\ngoals:\n    - '[[G]]'\n    - '[[C]]'\nblocked_by: '[[A]] [[D]]'\nrelated: '[[E]]'\n---\nRepair.\n",
			), 0o644)).To(Succeed())
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			written, err := os.ReadFile(outPath)
			Expect(err).NotTo(HaveOccurred())
			var reading map[string]any
			Expect(json.Unmarshal(written, &reading)).To(Succeed())
			Expect(reading["caught"]).To(Equal([]any{"A", "C", "D", "E"}))
		})

		It("resolves named frontmatter wikilinks from the typed wikilink_targets field as repair targets", func() {
			Expect(os.Remove(filepath.Join(tasksDir, "A.md"))).To(Succeed())
			Expect(os.WriteFile(filepath.Join(tasksDir, "M.md"), []byte(
				"---\ncreated_date: \"2026-11-01\"\ngoals:\n    - '[[G]]'\n---\n# Regression metric\n\n**Command:**\n\n```\nrun x\n```\n\n**Reading:** 12 rows\n",
			), 0o644)).To(Succeed())
			history := filepath.Join(root, "history")
			outPath := filepath.Join(root, "o.json")
			args := []string{"--topic", "T", "--vault", vault, "--out", outPath, "--history-dir", history}
			var out, errOut bytes.Buffer
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			for _, name := range []string{"A", "B"} {
				Expect(os.WriteFile(filepath.Join(tasksDir, name+".md"), []byte(
					"---\ncreated_date: \"2026-11-01\"\ngoals:\n    - '[[G]]'\n---\nNo metric.\n",
				), 0o644)).To(Succeed())
			}
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			Expect(os.WriteFile(filepath.Join(tasksDir, "R.md"), []byte(
				"---\ncreated_date: \"2026-12-18\"\ngoals:\n    - '[[G]]'\n    - '[[A]]'\n    - '[[B]]'\n---\nRepair.\n",
			), 0o644)).To(Succeed())
			Expect(regressionsweep.Main(args, cfg(&out, &errOut))).To(Equal(0))
			written, err := os.ReadFile(outPath)
			Expect(err).NotTo(HaveOccurred())
			var reading map[string]any
			Expect(json.Unmarshal(written, &reading)).To(Succeed())
			Expect(reading["caught"]).To(Equal([]any{"A", "B"}))
		})
	})
})
