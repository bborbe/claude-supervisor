// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package reset

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// NowISO is the local time with its offset, to the second.
func NowISO(now time.Time) string {
	return now.Format("2006-01-02T15:04:05-07:00")
}

// ReadJSON is the file's object, or empty when it is absent, unparseable, or not an object.
//
// ⚠️ **Every failure is `{}`, never an error.** A corrupt state file must not stop the reset;
// the caller treats "no digest key" as "nothing to reset", which is the same outcome.
func ReadJSON(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return map[string]any{}
	}
	return data
}

// WriteJSON writes the object atomically: a tmp file, then a rename.
func WriteJSON(path string, data map[string]any) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(encoded, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// VaultConfig is the slice of a vault's config the reset reads.
type VaultConfig struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	TasksDir  string `json:"tasks_dir"`
	TopicsDir string `json:"topics_dir"`
	GoalsDir  string `json:"goals_dir"`
}

// PageFor is the branch (`topic` or `goal`) and path of the page `subject` names.
//
// ⚠️ **Topic is tried before goal.** A name that exists in both resolves to the topic page,
// which is the order the Python used.
func PageFor(subject string, cfg VaultConfig) (branch, path string) {
	root := expandHome(cfg.Path)
	for _, candidate := range []struct{ branch, dir string }{
		{"topic", cfg.TopicsDir},
		{"goal", cfg.GoalsDir},
	} {
		if candidate.dir == "" {
			continue
		}
		full := filepath.Join(root, candidate.dir, subject+".md")
		if _, err := os.Stat(full); err == nil {
			return candidate.branch, full
		}
	}
	return "", ""
}

// expandHome resolves a leading `~`.
func expandHome(path string) string {
	if !strings.HasPrefix(path, "~") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~"))
}

// statusPattern reads the frontmatter's `status:` value.
var statusPattern = regexp.MustCompile(`(?m)^status:\s*(\S+)`)

// TaskStatus is the task page's frontmatter status, or "" when it has none or cannot be read.
//
// ⚠️ **Only the frontmatter is searched.** A `status:` line quoted inside a `# Progress` entry
// must never be read as the task's state, so the slice stops at the first `\n---`.
func TaskStatus(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	text := string(raw)
	if head, _, found := strings.Cut(text, "\n---"); found {
		text = head
	}
	match := statusPattern.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return strings.Trim(match[1], `'"`)
}

// VaultConfigByName is the vault-cli config entry for `name` (case-insensitive), or nil.
//
// ⚠️ **Returns nil on ANY failure — a missing vault-cli, a non-zero exit, unparseable JSON.**
// The caller must then treat the vault as unknown rather than as absent; collapsing the two
// would report "no such vault" from a lookup that never ran.
func VaultConfigByName(name string, run func() (string, error)) *VaultConfig {
	out, err := run()
	if err != nil {
		return nil
	}
	var vaults []VaultConfig
	if err := json.Unmarshal([]byte(out), &vaults); err != nil {
		return nil
	}
	for index := range vaults {
		if strings.EqualFold(vaults[index].Name, name) {
			return &vaults[index]
		}
	}
	return nil
}
