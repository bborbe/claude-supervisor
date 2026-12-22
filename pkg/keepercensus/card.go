// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepercensus

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// This file is slice 5 of the `keeper-census.py` → Go port: the episode record
// and the card (`_load_episodes`, `_save_episodes`, `card_payload`,
// `raise_card`). The parity rows in testdata/card_golden.jsonl were captured
// from the Python by testdata/capture_card.py before the port existed.

// defaultStateDir is the moved keeper-census directory:
// `$XDG_STATE_HOME/claude-supervisor/keeper-census`, else
// `~/.local/state/claude-supervisor/keeper-census`. Empty when the home
// directory cannot be resolved — never a cwd-relative path.
func defaultStateDir() string {
	return statehome.ServiceStateDir("keeper-census")
}

// StateDir returns the keeper-census state directory: $KEEPER_CENSUS_DIR, else
// the moved service state root.
func StateDir() string {
	if dir := strings.TrimSpace(os.Getenv("KEEPER_CENSUS_DIR")); dir != "" {
		return expandHome(dir)
	}
	return defaultStateDir()
}

// legacyEpisodesPath is the pre-move episodes file, read as a fallback only
// while the default moved dir is in use (an explicit KEEPER_CENSUS_DIR has no
// legacy twin), mirroring `keeper-census.py`'s `_legacy_episodes()`.
func legacyEpisodesPath() string {
	if strings.TrimSpace(os.Getenv("KEEPER_CENSUS_DIR")) != "" || StateDir() != defaultStateDir() {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "keeper-census", "episodes.json")
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}

// EpisodesPath returns the episodes record path.
// EpisodesPath returns the episodes record path, or "" when the state root
// cannot be resolved (the CLI refuses rather than writing a cwd-relative file).
func EpisodesPath() string {
	dir := StateDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "episodes.json")
}

// LoadEpisodes returns the episodes record, or an empty map on any read error
// or a body that is not a JSON object — the port of `keeper-census.py`'s
// `_load_episodes()`. The pre-move episodes file is read as a fallback when the
// moved file is absent or unreadable.
func LoadEpisodes(path string) map[string]any {
	paths := []string{path}
	if path == EpisodesPath() {
		if legacy := legacyEpisodesPath(); legacy != "" && legacy != path {
			paths = append(paths, legacy)
		}
	}
	var record map[string]any
	for _, candidate := range paths {
		raw, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			continue
		}
		if typed, ok := decoded.(map[string]any); ok {
			record = typed
		} else {
			record = map[string]any{}
		}
		break
	}
	if record == nil {
		return map[string]any{}
	}
	return record
}

// SaveEpisodes persists the record — or deletes it when empty, so a green fleet
// leaves no stale file — the port of `keeper-census.py`'s `_save_episodes()`.
// The pre-move episodes file is removed alongside the moved one when empty.
func SaveEpisodes(path string, record map[string]any) bool {
	if len(record) == 0 {
		paths := []string{path}
		if path == EpisodesPath() {
			if legacy := legacyEpisodesPath(); legacy != "" && legacy != path {
				paths = append(paths, legacy)
			}
		}
		for _, candidate := range paths {
			if err := os.Remove(candidate); err != nil && !os.IsNotExist(err) {
				return false
			}
		}
		return true
	}
	if path == "" {
		return false
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return false
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return false
	}
	if err := os.Rename(tmp, path); err != nil {
		return false
	}
	return true
}

// CardPayload returns the one card's text: every red row, capped so the card
// stays readable — the port of `keeper-census.py`'s `card_payload(rows)`.
func CardPayload(rows []Row) string {
	red := make([]Row, 0)
	for _, row := range rows {
		if row.Red != "" {
			red = append(red, row)
		}
	}
	lines := []string{fmt.Sprintf(
		"Keeper census: %d row(s) break the invariant that every live session "+
			"has exactly one keeper (`docs/session-tiers.md` § Keep-alive).", len(red))}
	for i, row := range red {
		if i >= cardRowLimit {
			break
		}
		why := row.Why
		if why == "" {
			why = strings.Join(row.Keepers, ", ")
		}
		lines = append(lines, fmt.Sprintf("• %s %s \"%s\" — %s", row.Red, row.Tier, row.Name, why))
	}
	if len(red) > cardRowLimit {
		lines = append(lines, fmt.Sprintf("… and %d more (run claude-wrapper keeper-census).",
			len(red)-cardRowLimit))
	}
	return strings.Join(lines, "\n")
}

// RaiseCard posts ONE card for a red census, once per episode-day. Returns its
// item id or "" — the port of `keeper-census.py`'s `raise_card(rows, now)`.
//
// ⚠️ The key carries the episode's start time and day: a constant key lets an
// ANSWERED card swallow every later episode, and a card expires after 24 h, so
// a fleet still red a day later must be asked again.
//
// `notify` posts one attention card and returns its item id or "".
func RaiseCard(
	rows []Row,
	now float64,
	path string,
	notify func(dedupKey, payload string, options []string, context string) string,
) string {
	red := make([]Row, 0)
	for _, row := range rows {
		if row.Red != "" {
			red = append(red, row)
		}
	}
	if len(red) == 0 {
		SaveEpisodes(path, map[string]any{}) // green: every episode ends
		return ""
	}
	episodes := LoadEpisodes(path)
	since := now
	episode, _ := episodes["red"].(map[string]any)
	item := ""
	dayVal := 0.0
	hasDay := false
	if episode != nil {
		if value, ok := asNumber(episode["since"]); ok {
			since = value
		}
		item, _ = episode["item"].(string)
		if value, ok := asNumber(episode["day"]); ok {
			dayVal = value
			hasDay = true
		}
	}
	day := int64(math.Floor((now - since) / 86400))
	if episode != nil && item != "" {
		if hasDay && dayVal == float64(day) {
			return item
		}
		if !hasDay && day == 0 {
			return item
		}
	}
	dedup := fmt.Sprintf("keeper-census-red-%d-d%d", int64(since), day)
	unkept := 0
	double := 0
	for _, row := range red {
		if row.Red == "unkept" {
			unkept++
		}
		if row.Red == "double-kept" {
			double++
		}
	}
	item = notify(dedup, CardPayload(rows), []string{"acknowledge"},
		fmt.Sprintf("keeper census · unkept=%d double-kept=%d", unkept, double))
	var storedItem any = item
	if item == "" {
		storedItem = nil
	}
	if !SaveEpisodes(path, map[string]any{"red": map[string]any{
		"since": since, "item": storedItem, "day": day,
	}}) {
		// ⚠️ An unwritable record cannot remember the key, so every tick would mint
		// a new episode and post again. One card says so instead.
		notify(fmt.Sprintf("keeper-census-state-unwritable-%d", int64(now)/86400),
			fmt.Sprintf("The keeper census cannot write %s, so it cannot remember which red "+
				"reading it already reported; it may repost that card every round.", path),
			[]string{"acknowledge"}, "keeper census")
	}
	return item
}

func asNumber(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	}
	return 0, false
}
