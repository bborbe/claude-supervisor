// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package openitems

import (
	"encoding/json"
	stderrors "errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

// ErrRootUnresolved is returned when the service state root cannot be resolved,
// so no ledger path can be built.
var ErrRootUnresolved = stderrors.New("open-items root unresolved")

// Root is where session ledgers live: this service's own state root
// (`$XDG_STATE_HOME/claude-supervisor/open-items`, else
// `~/.local/state/claude-supervisor/open-items`) — the directory
// `scripts/open-items.py` writes after the move off `~/.claude/state`.
var Root = defaultRoot()

func defaultRoot() string {
	base := serviceStateDir()
	if base == "" {
		return ""
	}
	return filepath.Join(base, "open-items")
}

// LegacyRoot is the pre-move ledger directory (`~/.claude/state/open-items`), read as
// a fallback when the moved ledger file does not exist yet. Writes always land at Root.
var LegacyRoot = legacyRoot()

func legacyRoot() string {
	home, err := statehome.HomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "open-items")
}

// serviceStateDir is this service's own state root, honouring XDG_STATE_HOME as the
// Python scripts do.
func serviceStateDir() string {
	return statehome.ServiceStateRoot()
}

// PathFor is the ledger file for a session.
func PathFor(sid string) string {
	if Root == "" {
		return ""
	}
	return filepath.Join(Root, sid+".json")
}

// Save writes a ledger atomically.
//
// ⚠️ **Write to a temp file then rename**, never in place: a crash mid-write would otherwise
// leave a truncated JSON that every reader fails to parse, and a ledger that cannot be read
// is indistinguishable from one that was never written.
//
// ⚠️ **`origin_session_id` is set on first save and never overwritten** — it records which
// session created the ledger, which is what `ForkedFrom` needs to detect a `/branch` copy.
func Save(data map[string]any, now func() string) error {
	data["updated_at"] = now()
	if _, ok := data["origin_session_id"]; !ok {
		data["origin_session_id"] = data["session_id"]
	}
	sid, _ := data["session_id"].(string)
	path := PathFor(sid)
	if path == "" {
		return ErrRootUnresolved
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(append(encoded, '\n')); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// Load reads a session's ledger, healing legacy entries.
//
// ⚠️ **The FILENAME is the authority for whose ledger this is, never the stored field.** A
// copied or hand-edited file carrying a foreign `session_id` would otherwise make every write
// land in that other session's ledger.
//
// ⚠️ **A heal is PERSISTED, not re-derived on every read** — anything reading the JSON
// directly rather than through this path would otherwise still see the broken shape, and a
// heal that only ever reaches the render is not a heal of the store.
func Load(sid string, now func() string) (map[string]any, error) {
	path := PathFor(sid)
	if path == "" {
		return nil, ErrRootUnresolved
	}
	if _, statErr := os.Stat(path); os.IsNotExist(statErr) &&
		LegacyRoot != "" && LegacyRoot != Root {
		legacy := filepath.Join(LegacyRoot, sid+".json")
		if _, lerr := os.Stat(legacy); lerr == nil {
			path = legacy
		}
	}
	empty := func() map[string]any {
		return map[string]any{"session_id": sid, "updated_at": nil, "items": []any{}}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return empty(), nil
		}
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	data["session_id"] = sid
	if _, ok := data["items"]; !ok {
		data["items"] = []any{}
	}
	items, _ := data["items"].([]any)
	healed := false
	for _, raw := range items {
		if item, ok := raw.(map[string]any); ok && Migrate(item) {
			healed = true
		}
	}
	if healed {
		if err := Save(data, now); err != nil {
			return nil, err
		}
	}
	return data, nil
}

// homeDir is the operator's home, or "" when unavailable.
func homeDir() string {
	home, err := statehome.HomeDir()
	if err != nil {
		return ""
	}
	return home
}

// ConfiguredTaskDirs is every configured vault's task directory.
//
// ⚠️ **Read from the operator's config, never hardcoded** — this ships in a plugin that must
// not depend on any particular vault. vault-cli's config is the single source of truth for
// where each vault keeps its tasks, so a folder rename needs no edit here.
//
// ⚠️ **Returns an EMPTY slice on any failure, and the caller must then report a
// task-carrying entry as UNRESOLVABLE rather than as fine.** "Could not check" and "checked,
// resolves" rendering the same way is the exact defect this file exists to fix.
func ConfiguredTaskDirs(run func() (string, error)) []string {
	out, err := run()
	if err != nil {
		return []string{}
	}
	var vaults []struct {
		Path     string `json:"path"`
		TasksDir string `json:"tasks_dir"`
	}
	if err := json.Unmarshal([]byte(out), &vaults); err != nil {
		return []string{}
	}
	dirs := []string{}
	for _, vault := range vaults {
		path := expandHome(vault.Path)
		if path != "" && vault.TasksDir != "" {
			dirs = append(dirs, filepath.Join(path, vault.TasksDir))
		}
	}
	return dirs
}

// expandHome resolves a leading `~`.
func expandHome(path string) string {
	if !strings.HasPrefix(path, "~") {
		return path
	}
	return filepath.Join(homeDir(), strings.TrimPrefix(path, "~"))
}
