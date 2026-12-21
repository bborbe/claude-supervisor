// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/orphancandidates"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// orphanFixtureVaultAPI serves the parity fixture's <dir>/tasks pages through
// the vault-api row shape. It is test code.
type orphanFixtureVaultAPI struct{ root string }

func (f *orphanFixtureVaultAPI) ListFields(
	_ context.Context, _ string, _ []string,
) ([]pkg.VaultAPIRow, error) {
	entries, err := os.ReadDir(filepath.Join(f.root, "tasks"))
	if err != nil {
		return nil, err
	}
	rows := []pkg.VaultAPIRow{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(f.root, "tasks", entry.Name()))
		if readErr != nil {
			continue
		}
		fm, _, _ := regressionFixtureParse(string(raw))
		rows = append(rows, pkg.VaultAPIRow{
			ID:           strings.TrimSuffix(entry.Name(), ".md"),
			Title:        strings.TrimSuffix(entry.Name(), ".md"),
			Path:         "tasks/" + entry.Name(),
			Vault:        "v",
			Status:       fm.Status,
			DeferDateRaw: fm.DeferDate,
			CreatedBy:    fm.CreatedBy,
			SessionID:    fm.SessionID,
		})
	}
	return rows, nil
}

type orphanFixtureVaultLister struct{ root string }

func (l orphanFixtureVaultLister) List(context.Context) ([]pkg.Vault, error) {
	return []pkg.Vault{{Name: "v", Path: l.root}}, nil
}

type orphanCase struct {
	Name        string           `json:"name"`
	HeldOut     bool             `json:"held_out"`
	Index       int              `json:"index"`
	Files       map[string][]any `json:"files"`
	FleetStdout *string          `json:"fleet_stdout"`
	Holds       any              `json:"holds"`
	RoleMap     any              `json:"role_map"`
	Panes       any              `json:"panes"`
	Argv        []string         `json:"argv"`
	Exit        int              `json:"exit"`
	Stdout      string           `json:"stdout"`
	Stderr      string           `json:"stderr"`
}

func scrubOrphan(text string) string {
	return strings.ReplaceAll(text, "orphan-candidates.py", "orphan-candidates")
}

type orphanRunner struct{ fleetStdout *string }

func (r orphanRunner) Run(_ context.Context, argv []string) (int, string, string, error) {
	// The liveness probe is `claude-wrapper fleet-sessions` (the Go home of
	// fleet-sessions.py); the older `python3 <script>` argv is kept for parity
	// fixtures captured before the re-point.
	if len(argv) > 1 && argv[1] == "fleet-sessions" ||
		len(argv) > 0 && argv[0] == "python3" {
		if r.fleetStdout == nil {
			return 2, "", "boom\n", nil
		}
		return 0, *r.fleetStdout, "", nil
	}
	return 1, "", "", nil
}
func orphanPanes(spec any) ([]orphancandidates.Pane, bool, map[string]string) {
	names := map[string]string{}
	m, ok := spec.(map[string]any)
	if !ok {
		return nil, false, names
	}
	if rawNames, ok := m["names"].(map[string]any); ok {
		for k, v := range rawNames {
			if s, ok := v.(string); ok {
				names[k] = s
			}
		}
	}
	if m["panes"] == "FAILED" {
		return nil, false, names
	}
	rawList, _ := m["panes"].([]any)
	var panes []orphancandidates.Pane
	for _, item := range rawList {
		entry, _ := item.(map[string]any)
		if entry == nil {
			continue
		}
		title, _ := entry["title"].(string)
		panes = append(panes, orphancandidates.Pane{
			PaneID: entry["pane_id"], WindowID: entry["window_id"], Title: title,
		})
	}
	return panes, true, names
}

var orphanFixedNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func writeOrphanTasks(dir string, files map[string][]any) {
	tasks := filepath.Join(dir, "tasks")
	gomega.Expect(os.MkdirAll(tasks, 0o700)).To(gomega.Succeed())
	for name, spec := range files {
		front, _ := spec[0].(string)
		age, _ := spec[1].(float64)
		path := filepath.Join(tasks, name)
		gomega.Expect(os.WriteFile(path, []byte("---\n"+front+"\n---\n"), 0o600)).To(gomega.Succeed())
		stamp := orphanFixedNow.Add(-time.Duration(age * float64(time.Hour)))
		gomega.Expect(os.Chtimes(path, stamp, stamp)).To(gomega.Succeed())
	}
}

var _ = ginkgo.Describe("orphan-candidates parity", func() {
	ginkgo.It("matches the captured Python output", func() {
		body, err := os.ReadFile(filepath.Join("testdata", "cmdhelpers", "orphan_candidates.json"))
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		var cases []orphanCase
		gomega.Expect(json.Unmarshal(body, &cases)).To(gomega.Succeed())
		heldOut := 0
		for _, test := range cases {
			if test.HeldOut {
				heldOut++
				continue
			}
			dir := ginkgo.GinkgoT().TempDir()
			writeOrphanTasks(dir, test.Files)
			holdsPath := filepath.Join(dir, "session-holds.json")
			if s, ok := test.Holds.(string); ok {
				gomega.Expect(os.WriteFile(holdsPath, []byte(s), 0o600)).To(gomega.Succeed())
			}
			roleMapPath := filepath.Join(dir, "role-map.json")
			if test.RoleMap != nil {
				raw, err := json.Marshal(test.RoleMap)
				gomega.Expect(err).NotTo(gomega.HaveOccurred())
				gomega.Expect(os.WriteFile(roleMapPath, raw, 0o600)).To(gomega.Succeed())
			}
			panes, panesOK, names := orphanPanes(test.Panes)
			deps := orphancandidates.Deps{
				HoldsPath: holdsPath, RoleMapPath: roleMapPath, Now: func() time.Time { return orphanFixedNow },
				Runner:        orphanRunner{fleetStdout: test.FleetStdout},
				RegistryNames: func() map[string]string { return names },
				Panes:         func() ([]orphancandidates.Pane, bool) { return panes, panesOK },
				VaultAPI:      &orphanFixtureVaultAPI{root: dir},
				Vaults:        orphanFixtureVaultLister{root: dir},
			}
			argv := make([]string, 0, len(test.Argv))
			for _, a := range test.Argv {
				argv = append(argv, strings.ReplaceAll(a, "<ROOT>", dir))
			}
			var stdout, stderr bytes.Buffer
			exit := orphancandidates.RunWithDeps(context.Background(), argv, &stdout, &stderr, deps)
			gomega.Expect(exit).To(gomega.Equal(test.Exit), test.Name+": exit")
			gomega.Expect(scrubOrphan(strings.ReplaceAll(stdout.String(), dir, "<ROOT>"))).
				To(gomega.Equal(scrubOrphan(test.Stdout)), test.Name+": stdout")
			gomega.Expect(scrubOrphan(strings.ReplaceAll(stderr.String(), dir, "<ROOT>"))).
				To(gomega.Equal(scrubOrphan(test.Stderr)), test.Name+": stderr")
		}
		gomega.Expect(heldOut).To(gomega.Equal(1), "exactly one held-out case")
	})
	ginkgo.It("registers the helper", func() {
		gomega.Expect(subcommandNames()).To(gomega.ContainElement("orphan-candidates"))
	})
})
