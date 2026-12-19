// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
)

// stripAges drops the Inactive column (index 4) from each row: it is derived from a
// live transcript age, so it moves between runs. The other four columns are frozen.
func stripAges(rows any) [][]any {
	list, ok := rows.([]any)
	if !ok {
		return nil
	}
	out := make([][]any, 0, len(list))
	for _, r := range list {
		cells, ok := r.([]any)
		if !ok {
			continue
		}
		if len(cells) > 4 {
			cells = cells[:4]
		}
		out = append(out, cells)
	}
	return out
}

// assertParity runs the board against a frozen fixture and compares it to the golden
// captured from scripts/fleet-board.py.
func assertParity(name string) {
	dir, err := filepath.Abs(filepath.Join("../../testdata/fleet-board", name))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	t := ginkgo.GinkgoT()
	t.Setenv("SESSIONS_DIR", filepath.Join(dir, "sessions"))
	// The transcript root is the FIXTURE, never the developer's real projects dir:
	// Fresh and the colour census walk it, and an unpinned root made these two specs
	// read (and stat) thousands of live files (chunked review, 2026-12-15, chunk 12).
	t.Setenv("PROJECTS_DIR", filepath.Join(dir, "projects"))
	t.Setenv("OBSIDIAN_DIR", filepath.Join(dir, "obsidian"))
	t.Setenv("ATTENTION_STATE_DIR", filepath.Join(dir, "attention"))
	t.Setenv("MANAGER_LIVENESS_STATE_DIR", filepath.Join(dir, "sweep"))
	t.Setenv("SUPERVISOR_HEARTBEAT_DIR", filepath.Join(dir, "hb"))
	vaultAPI := serveFixtureVaultAPI(filepath.Join(dir, "obsidian"))
	t.Setenv("VAULT_API_URL", vaultAPI.URL+"/api/v1")
	ginkgo.DeferCleanup(vaultAPI.Close)

	// stdout and stderr are SEPARATE buffers. A shared one mixes a warning line
	// (R3's unreadable `wezterm cli list` on a runner that has no wezterm) into the
	// JSON the assertions parse — the board is right and the test reads a syntax
	// error. Measured in CI on 2026-12-12: all three parity specs failed with
	// `invalid character 'l' in literal false`, and passed locally where wezterm
	// exists.
	var out, errBuf bytes.Buffer
	ctx := context.Background()
	err = fleetboard.Run(
		ctx,
		fleetboard.Options{Mode: fleetboard.ModeBoard, StuckMin: 20},
		fleetboard.DefaultSources(ctx, 20),
		&out, &errBuf,
	)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())

	var got map[string]any
	gomega.Expect(json.Unmarshal(out.Bytes(), &got)).To(gomega.Succeed())

	raw, err := os.ReadFile(filepath.Join(dir, "expected.json"))
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var want map[string]any
	gomega.Expect(json.Unmarshal(raw, &want)).To(gomega.Succeed())

	gomega.Expect(got["header"]).To(gomega.Equal(want["header"]))
	gomega.Expect(got["widths"]).To(gomega.Equal(want["widths"]))
	gomega.Expect(stripAges(got["rows"])).To(gomega.Equal(stripAges(want["rows"])))
}

var _ = ginkgo.Describe("Parity with the Python board", func() {
	ginkgo.It("renders the base fixture — root, manager, worker, unmanaged, one gate", func() {
		assertParity("fixture")
	})

	ginkgo.It("renders all four buckets — running, needs-input, idle, problem", func() {
		assertParity("buckets")
	})

	// The document's stable fields: counts, saturation and row tallies. The
	// live-derived fields (ages, details) are excluded.
	ginkgo.It("matches the JSON document's stable fields", func() {
		dir, err := filepath.Abs("../../testdata/fleet-board/buckets")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		t := ginkgo.GinkgoT()
		t.Setenv("SESSIONS_DIR", filepath.Join(dir, "sessions"))
		// The transcript root is the FIXTURE, never the developer's real
		// ~/.claude/projects: Fresh walks it, and an unpinned root makes every
		// board spec read (and stat) thousands of live files — measured 2026-12-14,
		// 85 s for one spec.
		t.Setenv("PROJECTS_DIR", filepath.Join(dir, "projects"))
		t.Setenv("OBSIDIAN_DIR", filepath.Join(dir, "obsidian"))
		t.Setenv("ATTENTION_STATE_DIR", filepath.Join(dir, "attention"))
		t.Setenv("MANAGER_LIVENESS_STATE_DIR", filepath.Join(dir, "sweep"))
		t.Setenv("SUPERVISOR_HEARTBEAT_DIR", filepath.Join(dir, "hb"))
		vaultAPI := serveFixtureVaultAPI(filepath.Join(dir, "obsidian"))
		t.Setenv("VAULT_API_URL", vaultAPI.URL+"/api/v1")
		ginkgo.DeferCleanup(vaultAPI.Close)

		var out, errBuf bytes.Buffer
		ctx := context.Background()
		gomega.Expect(fleetboard.Run(
			ctx,
			fleetboard.Options{Mode: fleetboard.ModeJSON, StuckMin: 20},
			fleetboard.DefaultSources(ctx, 20),
			&out, &errBuf,
		)).To(gomega.Succeed())

		var got map[string]any
		gomega.Expect(json.Unmarshal(out.Bytes(), &got)).To(gomega.Succeed())

		raw, err := os.ReadFile(filepath.Join(dir, "expected-json.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var want map[string]any
		gomega.Expect(json.Unmarshal(raw, &want)).To(gomega.Succeed())

		for _, key := range []string{
			"counts", "unblocks_counts", "saturation",
			"registry_count", "row_count", "tree_rows",
			// The sessions projection is compared too. It was excluded, which is how a
			// real divergence shipped: the fixture records `null` for an absent
			// subject/task_title/parent and the port emitted "" — invisible to a
			// six-key comparison (chunked review, 2026-12-13).
			"sessions",
			// coverage_errors is `[]` on a clean board, never `null` (chunked review,
			// 2026-12-14, chunk 4).
			"coverage_errors",
		} {
			gomega.Expect(got[key]).To(gomega.Equal(want[key]), "field %s", key)
		}
	})

	// R3: an unreadable pane list keeps every row and says so.
	ginkgo.It("keeps every row and warns when wezterm is unreadable", func() {
		dir, err := filepath.Abs("../../testdata/fleet-board/buckets")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		t := ginkgo.GinkgoT()
		t.Setenv("SESSIONS_DIR", filepath.Join(dir, "sessions"))
		// The transcript root is the FIXTURE, never the developer's real
		// ~/.claude/projects: Fresh walks it, and an unpinned root makes every
		// board spec read (and stat) thousands of live files — measured 2026-12-14,
		// 85 s for one spec.
		t.Setenv("PROJECTS_DIR", filepath.Join(dir, "projects"))
		t.Setenv("OBSIDIAN_DIR", filepath.Join(dir, "obsidian"))
		t.Setenv("ATTENTION_STATE_DIR", filepath.Join(dir, "attention"))
		t.Setenv("MANAGER_LIVENESS_STATE_DIR", filepath.Join(dir, "sweep"))
		t.Setenv("SUPERVISOR_HEARTBEAT_DIR", filepath.Join(dir, "hb"))
		// An unreachable wrapper makes the pane-list read fail deterministically.
		t.Setenv("SUPERVISOR_WRAPPER_URL", "http://127.0.0.1:1")
		vaultAPI := serveFixtureVaultAPI(filepath.Join(dir, "obsidian"))
		t.Setenv("VAULT_API_URL", vaultAPI.URL+"/api/v1")
		ginkgo.DeferCleanup(vaultAPI.Close)

		var out, errBuf bytes.Buffer
		ctx := context.Background()
		gomega.Expect(fleetboard.Run(
			ctx,
			fleetboard.Options{Mode: fleetboard.ModeBoard, StuckMin: 20},
			fleetboard.DefaultSources(ctx, 20),
			&out, &errBuf,
		)).To(gomega.Succeed())

		gomega.Expect(errBuf.String()).To(gomega.ContainSubstring("`pane list` unreadable"))

		var got map[string]any
		gomega.Expect(json.Unmarshal(out.Bytes(), &got)).To(gomega.Succeed())
		gomega.Expect(got["rows"]).To(gomega.HaveLen(5), "every row is kept")
	})

	// R1 and R2: an unreadable registry is a refusal, not an empty fleet.
	ginkgo.It("refuses an unreadable registry in both modes, as the Python does", func() {
		t := ginkgo.GinkgoT()
		t.Setenv("SESSIONS_DIR", "/tmp/fleetboard-no-such-registry")

		cases := []struct {
			mode fleetboard.Mode
			want string
		}{
			{fleetboard.ModeManagerCount, "session registry unreadable — no manager count"},
			{fleetboard.ModeBoard, "session registry unreadable — refusing to render a table"},
		}
		for _, c := range cases {
			var out, errBuf bytes.Buffer
			ctx := context.Background()
			err := fleetboard.Run(
				ctx,
				fleetboard.Options{Mode: c.mode, StuckMin: 20},
				fleetboard.DefaultSources(ctx, 20),
				&out, &errBuf,
			)
			gomega.Expect(err).To(gomega.HaveOccurred())
			gomega.Expect(errBuf.String()).To(gomega.ContainSubstring(c.want))
			gomega.Expect(out.String()).To(gomega.BeEmpty(), "a refusal writes no table")
		}
	})
})

// serveFixtureVaultAPI serves a fixture obsidian tree as the vault-api the board's
// vault index reads: the vaults list, the three row kinds and each topic's
// declared members.
func serveFixtureVaultAPI(obsidianDir string) *httptest.Server {
	var vaults []map[string]any
	rows := map[string][]map[string]any{}
	members := map[string][]string{}
	vaultDirs, _ := os.ReadDir(obsidianDir)
	for _, vaultDir := range vaultDirs {
		if !vaultDir.IsDir() {
			continue
		}
		vaultName := vaultDir.Name()
		vaultPath := filepath.Join(obsidianDir, vaultName)
		vaults = append(vaults, map[string]any{"name": vaultName, "path": vaultPath})
		for _, spec := range []struct{ dir, kind string }{
			{"23 Topics", "topic"}, {"24 Goals", "goal"}, {"25 Tasks", "task"},
		} {
			entries, err := os.ReadDir(filepath.Join(vaultPath, spec.dir))
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
					continue
				}
				raw, readErr := os.ReadFile(filepath.Join(vaultPath, spec.dir, entry.Name()))
				if readErr != nil {
					continue
				}
				title := strings.TrimSuffix(entry.Name(), ".md")
				row := map[string]any{
					"id": title, "vault": vaultName, "title": title,
					"path": spec.dir + "/" + entry.Name(),
				}
				text := string(raw)
				switch spec.kind {
				case "task":
					row["goals"] = fixtureListField(text, "goals")
					if managed := fixtureFirstField(text, "managed_by"); managed != "" {
						row["managed_by"] = managed
					}
				case "topic":
					members[title] = fixtureGoalsSection(text)
				}
				rows[spec.kind] = append(rows[spec.kind], row)
			}
		}
	}
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		path := request.URL.Path
		switch {
		case strings.HasSuffix(path, "/vaults"):
			_ = json.NewEncoder(writer).Encode(map[string]any{"items": vaults})
		case strings.HasSuffix(path, "/topics"), strings.HasSuffix(path, "/goals"),
			strings.HasSuffix(path, "/tasks"):
			kind := "task"
			switch {
			case strings.HasSuffix(path, "/topics"):
				kind = "topic"
			case strings.HasSuffix(path, "/goals"):
				kind = "goal"
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"items": rows[kind]})
		case strings.HasSuffix(path, "/content"):
			parts := strings.Split(strings.Trim(path, "/"), "/")
			id := ""
			if len(parts) >= 2 {
				id = parts[len(parts)-2]
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"frontmatter": map[string]any{},
				"body":        "",
				"members":     members[id],
			})
		default:
			_ = json.NewEncoder(writer).Encode(map[string]any{"items": []any{}})
		}
	}))
}

// fixtureFirstField reads one frontmatter key's scalar value, or the first entry
// of its one-item list shape.
func fixtureFirstField(text, key string) string {
	if values := fixtureListField(text, key); len(values) > 0 {
		return values[0]
	}
	for _, line := range strings.Split(text, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), key+":"); ok {
			return strings.Trim(strings.TrimSpace(rest), `"'`)
		}
	}
	return ""
}

// fixtureListField reads a block or inline list frontmatter key.
func fixtureListField(text, key string) []string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, key+":") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, key+":"))
		if rest != "" {
			var out []string
			for _, part := range strings.Split(strings.Trim(rest, "[]"), ",") {
				if item := strings.Trim(strings.TrimSpace(part), `"'`); item != "" {
					out = append(out, item)
				}
			}
			return out
		}
		var out []string
		for _, next := range lines[i+1:] {
			if !strings.HasPrefix(next, " ") && !strings.HasPrefix(next, "\t") {
				break
			}
			item := strings.TrimSpace(next)
			if strings.HasPrefix(item, "- ") {
				out = append(out, strings.Trim(strings.TrimSpace(strings.TrimPrefix(item, "- ")), `"'`))
			}
		}
		return out
	}
	return nil
}

// fixtureGoalsSection reads a topic page's `## Goals` wikilink members.
func fixtureGoalsSection(text string) []string {
	var out []string
	inside := false
	re := regexp.MustCompile(`\[\[([^\]|#]+)`)
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "#") {
			inside = strings.TrimSpace(strings.TrimLeft(strings.ToLower(line), "#")) == "goals"
			continue
		}
		if !inside {
			continue
		}
		if match := re.FindStringSubmatch(line); match != nil {
			out = append(out, match[1])
		}
	}
	return out
}
