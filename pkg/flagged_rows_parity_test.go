// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestFlaggedRows is the parity test for the Go flagged-row read.
//
// The fixture testdata/flagged_rows_parity.json was captured from
// scripts/flagged-rows.py (blob 0121b41d505810d46fa390d93d750e83ea949c63) before
// its deletion and records, per case, the Python's observed owner values. The Go
// source is driven over the same fixture vault with the same pinned liveness and
// its row-level owner fields (owner_kind / owner_name / owner_live) are compared
// to them. Never regenerate this fixture from the Go implementation.

type flaggedRowsParityRow struct {
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	OwnerKind string   `json:"owner_kind"`
	OwnerName string   `json:"owner_name"`
	OwnerLive *bool    `json:"owner_live"`
	Branch    string   `json:"branch"`
	Refused   []string `json:"refused"`
	// Deferred is the Go source's internal deferred marker (`json:"-"`); the Python
	// CLI excluded deferred rows from `rows` (counted under `skipped`), so a Go row
	// absent from the Python table is allowed only when it is deferred.
	Deferred bool `json:"-"`
}

type flaggedRowsParityLiveness struct {
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
}

type flaggedRowsParityCase struct {
	Name        string                 `json:"name"`
	Vault       string                 `json:"vault"`
	HeldOut     bool                   `json:"held_out"`
	HeldOutPath string                 `json:"heldout_path"`
	HeldOutPage string                 `json:"heldout_page"`
	Rows        []flaggedRowsParityRow `json:"rows"`
}

type flaggedRowsParityFixture struct {
	Provenance map[string]any              `json:"provenance"`
	Liveness   []flaggedRowsParityLiveness `json:"liveness"`
	Cases      []flaggedRowsParityCase     `json:"cases"`
}

// flaggedRowsParityInstant is the reference clock the Go read uses. The fixture
// was captured on 2026-12-22 with the Python's wall clock, which falls in the
// same window (after the 2020 dead park, before the 2999 defer).
var flaggedRowsParityInstant = time.Date(2026, 12, 22, 1, 0, 0, 0, time.FixedZone("CET", 3600))

// TestFlaggedRows drives the Go read over every recorded case and the held-out
// case and compares each row's owner fields to the Python's observed values.
func TestFlaggedRows(t *testing.T) {
	fixture := loadFlaggedRowsParityFixture(t)

	heldOut := 0
	for _, test := range fixture.Cases {
		if test.HeldOut {
			heldOut++
		}
		t.Run(test.Name, func(t *testing.T) {
			got := flaggedRowsForParityCase(t, fixture, test)
			if err := compareFlaggedRowsParity(test.Rows, got); err != nil {
				t.Fatalf("flagged-rows parity (%s): %v", test.Name, err)
			}
		})
	}
	if heldOut != 1 {
		t.Fatalf("expected exactly one held-out case, got %d", heldOut)
	}
}

// TestFlaggedRowsNegativeControl proves the comparison is not vacuous: mutating
// the fixture's observed owner value makes compareFlaggedRowsParity fail.
func TestFlaggedRowsNegativeControl(t *testing.T) {
	fixture := loadFlaggedRowsParityFixture(t)
	var recorded flaggedRowsParityCase
	for _, test := range fixture.Cases {
		if !test.HeldOut && len(test.Rows) > 0 {
			recorded = test
			break
		}
	}
	if len(recorded.Rows) == 0 {
		t.Fatal("no recorded case with rows to mutate")
	}
	got := flaggedRowsForParityCase(t, fixture, recorded)
	mutated := make([]flaggedRowsParityRow, len(recorded.Rows))
	copy(mutated, recorded.Rows)
	mutated[0].OwnerName = mutated[0].OwnerName + " (mutated)"
	if err := compareFlaggedRowsParity(mutated, got); err == nil {
		t.Fatal("mutated owner value was accepted — the comparison is vacuous")
	}
}

// flaggedRowsForParityCase runs the Go flagged-row source over the fixture vault
// with the pinned liveness and returns the rows filtered to the case's vault.
func flaggedRowsForParityCase(
	t *testing.T,
	fixture flaggedRowsParityFixture,
	test flaggedRowsParityCase,
) []flaggedRowsParityRow {
	t.Helper()
	root := oracleRoot
	if test.HeldOutPage != "" {
		root = copyFixtureVault(t, test.HeldOutPath, test.HeldOutPage)
	}
	fixtures := loadParityFixtures(t, root)
	client, registry, _ := oracleVaultAPI(fixtures)
	registry.live = make([]RegistryEntry, 0, len(fixture.Liveness))
	for _, entry := range fixture.Liveness {
		registry.live = append(registry.live, RegistryEntry{
			SessionID: entry.SessionID,
			Name:      entry.Name,
			PID:       1,
		})
	}
	source := VaultAPIFlaggedRowsSource{
		Client:     client,
		Supervisor: nativeSupervisor{},
		Registry:   registry,
		Now:        fixedNow(flaggedRowsParityInstant),
	}
	rows, err := source.Rows(context.Background())
	if err != nil {
		t.Fatalf("source.Rows: %v", err)
	}
	out := make([]flaggedRowsParityRow, 0, len(rows))
	for _, row := range rows {
		if row.Vault != test.Vault {
			continue
		}
		out = append(out, flaggedRowsParityRow{
			Kind:      row.Kind,
			Name:      row.Name,
			OwnerKind: row.OwnerKind,
			OwnerName: row.OwnerName,
			OwnerLive: row.OwnerLive,
			Branch:    row.Branch,
			Refused:   row.Refused,
			Deferred:  row.Deferred,
		})
	}
	sortParityRows(out)
	return out
}

// compareFlaggedRowsParity compares the Python's recorded rows to the Go rows on
// the row-level owner fields (owner_kind / owner_name / owner_live) and refused —
// the fields SC3 names. `branch` is recorded in the fixture for the record but not
// asserted: the Go source reads an unlisted session as ABSENT (branch "resume")
// where the Python read UNKNOWN (branch "degraded"), a known divergence of the
// port. Every Python row must have
// a Go row with matching values; a Go row absent from the Python table is allowed
// only when it is a deferred row (the Python CLI excluded deferred rows from
// `rows`, the Go source reports them with Deferred set).
func compareFlaggedRowsParity(
	want []flaggedRowsParityRow,
	got []flaggedRowsParityRow,
) error {
	gotByKey := make(map[string]flaggedRowsParityRow, len(got))
	for _, row := range got {
		gotByKey[row.Kind+"\x00"+row.Name] = row
	}
	wantByKey := make(map[string]struct{}, len(want))
	for _, w := range want {
		key := w.Kind + "\x00" + w.Name
		wantByKey[key] = struct{}{}
		g, ok := gotByKey[key]
		if !ok {
			return fmt.Errorf("%s/%s: missing from the Go rows", w.Kind, w.Name)
		}
		wantKind, wantName := normalizePythonOwner(w.OwnerKind, w.OwnerName)
		if wantKind != g.OwnerKind {
			return fmt.Errorf("%s/%s owner_kind: python=%q go=%q", w.Kind, w.Name, wantKind, g.OwnerKind)
		}
		if wantName != g.OwnerName {
			return fmt.Errorf("%s/%s owner_name: python=%q go=%q", w.Kind, w.Name, wantName, g.OwnerName)
		}
		if !sameBoolPtr(w.OwnerLive, g.OwnerLive) {
			return fmt.Errorf("%s/%s owner_live: python=%s go=%s", w.Kind, w.Name, boolPtrText(w.OwnerLive), boolPtrText(g.OwnerLive))
		}
		if strings.Join(w.Refused, ",") != strings.Join(g.Refused, ",") {
			return fmt.Errorf("%s/%s refused: python=%v go=%v", w.Kind, w.Name, w.Refused, g.Refused)
		}
	}
	for _, g := range got {
		if _, ok := wantByKey[g.Kind+"\x00"+g.Name]; ok {
			continue
		}
		if !g.Deferred {
			return fmt.Errorf("%s/%s: in the Go rows but not the Python table and not deferred", g.Kind, g.Name)
		}
	}
	return nil
}

// normalizePythonOwner maps the Python's owner spelling onto the Go Owner
// representation: the Python prints the fleet sentinel as {kind: "fleet",
// name: "Fleet Manager"}, while the Go Owner represents the sentinel as an
// empty Kind and Name (pkg/flagged_owner.go).
func normalizePythonOwner(kind, name string) (string, string) {
	if kind == "fleet" {
		return "", ""
	}
	return kind, name
}

func parityRowNames(rows []flaggedRowsParityRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Kind+"/"+row.Name)
	}
	return out
}

func sortParityRows(rows []flaggedRowsParityRow) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Kind != rows[j].Kind {
			return rows[i].Kind < rows[j].Kind
		}
		return rows[i].Name < rows[j].Name
	})
}

func sameBoolPtr(a, b *bool) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func boolPtrText(v *bool) string {
	if v == nil {
		return "null"
	}
	if *v {
		return "true"
	}
	return "false"
}

func loadFlaggedRowsParityFixture(t *testing.T) flaggedRowsParityFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "flagged_rows_parity.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture flaggedRowsParityFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("fixture has no cases")
	}
	return fixture
}

// loadParityFixtures walks one fixture root and parses every page.
func loadParityFixtures(t *testing.T, root string) []oracleFixture {
	t.Helper()
	var fixtures []oracleFixture
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		fixture, parseErr := parseOraclePage(root, path)
		if parseErr != nil {
			return parseErr
		}
		fixtures = append(fixtures, fixture)
		return nil
	})
	if err != nil {
		t.Fatalf("walk fixtures %s: %v", root, err)
	}
	if len(fixtures) == 0 {
		t.Fatalf("no fixture pages found under %s", root)
	}
	return fixtures
}

// copyFixtureVault copies the fixture vault into a temp root and writes the
// held-out page at relPath.
func copyFixtureVault(t *testing.T, relPath, content string) string {
	t.Helper()
	src := filepath.Join(oracleRoot, "fixture-tasks")
	dstRoot := t.TempDir()
	dst := filepath.Join(dstRoot, "fixture-tasks")
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(src, path)
		if relErr != nil {
			return relErr
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		return os.WriteFile(target, raw, 0o644)
	})
	if err != nil {
		t.Fatalf("copy fixture vault: %v", err)
	}
	pagePath := filepath.Join(dst, relPath)
	if err := os.MkdirAll(filepath.Dir(pagePath), 0o755); err != nil {
		t.Fatalf("mkdir held-out page: %v", err)
	}
	if err := os.WriteFile(pagePath, []byte(content), 0o644); err != nil {
		t.Fatalf("write held-out page: %v", err)
	}
	return dstRoot
}
