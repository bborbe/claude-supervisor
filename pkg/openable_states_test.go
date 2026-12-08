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
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

// oracleRoot is the fixture tree the hand-written oracle reads.
const oracleRoot = "testdata/flagged-states"

// oracleFixedInstant is the clock every fixture is judged against. It sits well
// after the 2020 dead park and well before the 2999 defer, so both stay stable.
var oracleFixedInstant = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)

// oracleManifestEntry is one hand-written expectation. It is the ORACLE: the test
// compares the real endpoint against it and never rewrites it.
type oracleManifestEntry struct {
	Vault            string `json:"vault"`
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	ExpectedState    string `json:"expected_state"`
	ExpectedDecision string `json:"expected_decision"`
	ExpectedDeadPark bool   `json:"expected_dead_park"`
	Note             string `json:"note"`
	// KnownGap names a state the endpoint cannot produce today, so the expected
	// values record the CURRENT behaviour rather than the desired one. The test
	// still asserts them: when the gap closes the assertion fails and the entry is
	// promoted to a real expectation. Empty for a normal entry.
	KnownGap string `json:"known_gap"`
}

// oracleFixture is one parsed fixture page.
type oracleFixture struct {
	Vault string
	Kind  string
	Name  string
	ID    string
	FM    map[string]any
	Body  string
	Flag  bool
}

// TestOpenableStates drives the real (*FlaggedTick).Openable over a fixture vault
// and compares every row's verdict to the hand-written manifest. It is a plain
// testing test (not ginkgo) so `-run TestOpenableStates` selects it directly.
func TestOpenableStates(t *testing.T) {
	ctx := context.Background()

	manifest := loadOracleManifest(t)
	fixtures := loadOracleFixtures(t)
	client, registry, children := oracleVaultAPI(fixtures)

	source := VaultAPIFlaggedRowsSource{
		Client:     client,
		Supervisor: nativeSupervisor{children: children},
		Registry:   registry,
		Now:        fixedNow(oracleFixedInstant),
	}
	rows, err := source.Rows(ctx)
	if err != nil {
		t.Fatalf("source.Rows: %v", err)
	}

	// Constructed rather than newTick: newTick calls ginkgo.GinkgoT().TempDir(),
	// which needs a running ginkgo spec, and this test is a plain testing test.
	tick := &FlaggedTick{
		Source: staticSource{rows: rows},
		Caps:   &recordingCaps{},
		Chain:  NewRegistryChainProbe(registry),
		Now:    fixedNow(oracleFixedInstant),
		Logf:   func(string, ...any) {},
		Home:   t.TempDir(),
		Getenv: func(string) string { return "" },
	}
	got, err := tick.Openable(ctx)
	if err != nil {
		t.Fatalf("tick.Openable: %v", err)
	}

	byKey := map[string]OpenableEntry{}
	for _, entry := range got {
		byKey[oracleKey(entry.Vault, entry.Name)] = entry
	}

	named := map[string]bool{}
	for _, want := range manifest {
		named[oracleKey(want.Vault, want.Name)] = true
		entry, ok := byKey[oracleKey(want.Vault, want.Name)]
		if want.ExpectedState == "unreachable" {
			if ok {
				t.Errorf(
					"%s/%s: manifest says unreachable but the endpoint named it "+
						"(decision=%s reason=%s); %s",
					want.Vault, want.Name, entry.Decision, entry.Reason, want.Note,
				)
			}
			continue
		}
		if !ok {
			t.Errorf("%s/%s: endpoint did not name the row; expected %s (%s)",
				want.Vault, want.Name, want.ExpectedState, want.Note)
			continue
		}
		checkOracleEntry(t, want, entry)
	}

	// Every returned entry must be named by the manifest. An unnamed row is a
	// state the oracle does not cover, which is exactly what it must not silently
	// accept.
	for _, entry := range got {
		if !named[oracleKey(entry.Vault, entry.Name)] {
			t.Errorf("%s/%s: endpoint returned a row the manifest does not name "+
				"(kind=%s decision=%s reason=%s)",
				entry.Vault, entry.Name, entry.Kind, entry.Decision, entry.Reason)
		}
	}
}

// checkOracleEntry compares one row's verdict to its manifest expectation.
func checkOracleEntry(t *testing.T, want oracleManifestEntry, entry OpenableEntry) {
	t.Helper()
	if want.KnownGap != "" {
		t.Logf("KNOWN GAP %s/%s (asserted, not accepted): %s", want.Vault, want.Name, want.KnownGap)
	}
	if entry.Decision != want.ExpectedDecision {
		t.Errorf("%s/%s: decision=%q want %q (reason=%q) — %s",
			want.Vault, want.Name, entry.Decision, want.ExpectedDecision, entry.Reason, want.Note)
	}
	if want.ExpectedState == "open" {
		if entry.Reason != "" {
			t.Errorf("%s/%s: expected an open row with no reason, got reason=%q",
				want.Vault, want.Name, entry.Reason)
		}
		if entry.DeadPark != want.ExpectedDeadPark {
			t.Errorf("%s/%s: dead_park=%t want %t",
				want.Vault, want.Name, entry.DeadPark, want.ExpectedDeadPark)
		}
		return
	}
	if entry.Reason != want.ExpectedState {
		t.Errorf("%s/%s: reason=%q want %q (decision=%q) — %s",
			want.Vault, want.Name, entry.Reason, want.ExpectedState, entry.Decision, want.Note)
	}
}

// oracleKey is the (vault, name) join the manifest and the endpoint share.
func oracleKey(vault, name string) string { return vault + "\x00" + name }

// loadOracleManifest reads and decodes the hand-written manifest.
func loadOracleManifest(t *testing.T) []oracleManifestEntry {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(oracleRoot, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var entries []oracleManifestEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("manifest is empty")
	}
	return entries
}

// loadOracleFixtures walks the fixture vault and parses every page.
func loadOracleFixtures(t *testing.T) []oracleFixture {
	t.Helper()
	var fixtures []oracleFixture
	err := filepath.WalkDir(oracleRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		fixture, parseErr := parseOraclePage(oracleRoot, path)
		if parseErr != nil {
			return parseErr
		}
		fixtures = append(fixtures, fixture)
		return nil
	})
	if err != nil {
		t.Fatalf("walk fixtures: %v", err)
	}
	if len(fixtures) == 0 {
		t.Fatal("no fixture pages found")
	}
	return fixtures
}

// parseOraclePage parses one page's frontmatter and body. The path is
// <root>/<vault>/<kind dir>/<Name>.md.
func parseOraclePage(root, path string) (oracleFixture, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return oracleFixture{}, err
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 3 {
		return oracleFixture{}, fmt.Errorf("unexpected fixture path %q", rel)
	}
	kind, ok := oracleKindForDir(parts[1])
	if !ok {
		return oracleFixture{}, fmt.Errorf("unknown kind dir %q in %q", parts[1], rel)
	}
	name := strings.TrimSuffix(parts[2], ".md")

	content, err := os.ReadFile(path)
	if err != nil {
		return oracleFixture{}, err
	}
	fmText, body, err := splitOracleFrontmatter(string(content))
	if err != nil {
		return oracleFixture{}, fmt.Errorf("%s: %w", rel, err)
	}
	fm := map[string]any{}
	if err := yaml.Unmarshal([]byte(fmText), &fm); err != nil {
		return oracleFixture{}, fmt.Errorf("%s: parse frontmatter: %w", rel, err)
	}

	return oracleFixture{
		Vault: parts[0],
		Kind:  kind,
		Name:  name,
		ID:    kind + "-" + oracleSlug(name),
		FM:    fm,
		Body:  body,
		Flag:  oracleBool(fm, "flag", true),
	}, nil
}

// splitOracleFrontmatter splits a `---` fenced frontmatter block from the body.
func splitOracleFrontmatter(content string) (string, string, error) {
	if !strings.HasPrefix(content, "---\n") {
		return "", "", fmt.Errorf("missing opening frontmatter fence")
	}
	rest := content[len("---\n"):]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", "", fmt.Errorf("missing closing frontmatter fence")
	}
	fm := rest[:end]
	body := rest[end+len("\n---"):]
	body = strings.TrimPrefix(body, "\n")
	return fm, body, nil
}

// oracleKindForDir maps a fixture folder onto the tick's kind vocabulary.
func oracleKindForDir(dir string) (string, bool) {
	switch dir {
	case "25 Tasks":
		return "task", true
	case "24 Goals":
		return "goal", true
	case "23 Topics":
		return "topic", true
	}
	return "", false
}

// oracleVaultAPI builds the fake client, registry and child table from the
// fixtures. Only a flagged page enters the eligible set; every page enters the
// unfiltered set so blocker status and subject indexes are complete.
func oracleVaultAPI(
	fixtures []oracleFixture,
) (fakeVaultAPI, *fakeRegistry, []Session) {
	client := fakeVaultAPI{
		eligible: map[string][]VaultAPIRow{},
		all:      map[string][]VaultAPIRow{},
		pages:    map[string]VaultAPIPage{},
	}
	registry := &fakeRegistry{}
	var children []Session

	for _, f := range fixtures {
		row := oracleRowFor(f)
		client.all[f.Kind] = append(client.all[f.Kind], row)
		if f.Flag {
			client.eligible[f.Kind] = append(client.eligible[f.Kind], row)
		}
		client.pages[f.ID] = VaultAPIPage{Frontmatter: f.FM, Body: f.Body}

		if oracleBool(f.FM, "oracle_live", false) {
			session := oracleString(f.FM, "claude_session_id")
			if session == "" {
				session = "sess-" + oracleSlug(f.Name)
			}
			// The tab title the flagged tick records, so the real chain probe
			// (registryChainProbe) matches the live manager by name.
			registry.live = append(registry.live, RegistryEntry{
				SessionID: session, Name: TabNameFor(f.Name), PID: 1,
			})
			children = append(children, Session{
				ID: session, State: State("running"), StartedAt: oracleFixedInstant,
			})
		}
	}
	return client, registry, children
}

// oracleRowFor projects one fixture page onto the vault-API index row.
func oracleRowFor(f oracleFixture) VaultAPIRow {
	return VaultAPIRow{
		ID:        f.ID,
		Title:     f.Name,
		Status:    oracleString(f.FM, "status"),
		Flag:      f.Flag,
		Vault:     f.Vault,
		SessionID: oracleString(f.FM, "claude_session_id"),
		FlagSetBy: oracleString(f.FM, "flag_set_by"),
		Role:      oracleString(f.FM, "role"),
		Mode:      oracleString(f.FM, "mode"),
		DeferDate: oracleString(f.FM, "defer_date"),
		BlockedBy: oracleStrings(f.FM, "blocked_by"),
		Goals:     oracleStrings(f.FM, "goals"),
		// A goal's deliberate stand-down is served on the list projection, which
		// the tick reads through these two fields (flagged_rows_vaultapi.go
		// rowForItem). Without them the fixture would omit the only input
		// standDownHolds has for a goal.
		Stopped:  oracleBool(f.FM, "stopped", false),
		StopDate: oracleTimePtr(f.FM, "stop_date"),
	}
}

// oracleTimePtr reads one RFC3339 timestamp from parsed frontmatter, returning nil
// when absent or unparseable — the fail-closed reading standDownHolds applies.
func oracleTimePtr(fm map[string]any, key string) *time.Time {
	text := oracleString(fm, key)
	if text == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return nil
	}
	return &parsed
}

// oracleString reads one scalar from parsed frontmatter.
func oracleString(fm map[string]any, key string) string {
	value, ok := fm[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// oracleBool reads one boolean from parsed frontmatter, falling back to def.
func oracleBool(fm map[string]any, key string, def bool) bool {
	value, ok := fm[key]
	if !ok {
		return def
	}
	if flag, ok := value.(bool); ok {
		return flag
	}
	return def
}

// oracleStrings reads one list of strings from parsed frontmatter.
func oracleStrings(fm map[string]any, key string) []string {
	value, ok := fm[key]
	if !ok || value == nil {
		return nil
	}
	switch items := value.(type) {
	case []any:
		out := make([]string, 0, len(items))
		for _, item := range items {
			out = append(out, fmt.Sprint(item))
		}
		return out
	case string:
		return []string{items}
	}
	return nil
}

// oracleSlug reduces a page name to a stable id fragment.
func oracleSlug(name string) string {
	replacer := strings.NewReplacer(" ", "-", "/", "-")
	return strings.ToLower(replacer.Replace(name))
}
