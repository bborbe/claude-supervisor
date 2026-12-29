// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/statehome"
)

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// stateDir is `MANAGER_PREDISPATCH_STATE_DIR` or the default state directory.
func stateDir() string {
	if value, ok := os.LookupEnv("MANAGER_PREDISPATCH_STATE_DIR"); ok {
		return expandUser(value)
	}
	if dir := statehome.ServiceStateDir("manager-predispatch"); dir != "" {
		return dir
	}
	return expandUser("~/.local/state/claude-supervisor/manager-predispatch")
}

// expandUser mirrors os.path.expanduser for the leading-tilde shapes used here.
func expandUser(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return path
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// slug mirrors the Python's subject slug.
func slug(subject string) string {
	return strings.Trim(slugRe.ReplaceAllString(strings.ToLower(subject), "-"), "-")
}

func statePath(subject string) string {
	return filepath.Join(stateDir(), slug(subject)+".json")
}

func trackedPath(subject string) string {
	return filepath.Join(stateDir(), slug(subject)+".tracked.txt")
}

func bucketsPath(subject string) string {
	return filepath.Join(stateDir(), slug(subject)+".buckets.json")
}

// classifierRowsPath is this tick's classifier output, written beside the bucket
// record so the saved store can be compared against the classifier's own rows.
func classifierRowsPath(subject string) string {
	return filepath.Join(stateDir(), slug(subject)+".classifier-rows.json")
}

func verdictsPath(subject string) string {
	return filepath.Join(stateDir(), slug(subject)+".verdicts.json")
}

func payloadPath(subject string) string {
	return filepath.Join(stateDir(), slug(subject)+".table")
}

// legacyPathFor returns the pre-move twin of a moved store file, or "" when the
// store is overridden with MANAGER_PREDISPATCH_STATE_DIR or the path is not a
// file of the moved default directory.
func legacyPathFor(path string) string {
	if _, ok := os.LookupEnv("MANAGER_PREDISPATCH_STATE_DIR"); ok {
		return ""
	}
	if filepath.Dir(path) != stateDir() {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "state", "manager-predispatch", filepath.Base(path))
}

// readFileWithLegacy reads path, falling back to the pre-move
// `~/.claude/state/manager-predispatch` file when the moved file does not exist
// yet. Writes always land at the moved path.
func readFileWithLegacy(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil || !os.IsNotExist(err) {
		return data, err
	}
	if legacy := legacyPathFor(path); legacy != "" {
		return os.ReadFile(legacy)
	}
	return data, err
}

// existsWithLegacy reports whether path or its pre-move twin exists.
func existsWithLegacy(path string) bool {
	if pathExists(path) {
		return true
	}
	if legacy := legacyPathFor(path); legacy != "" {
		return pathExists(legacy)
	}
	return false
}

func loopSnapshotPath(vault, subject string) string {
	base := expandUser("~/Library/Application Support/attention-controller/sweep-gate-loop")
	if value, ok := os.LookupEnv("SWEEP_GATE_BASE"); ok {
		base = expandUser(value)
	}
	vaultName := strings.ToLower(filepath.Base(filepath.Clean(vault)))
	return filepath.Join(base, vaultName, slug(subject)+".snapshot.json")
}

// writeFileAtomic writes tmp + rename with mode 0600 at creation.
func writeFileAtomic(ctx context.Context, path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errorsWrapf(ctx, err, "create state directory for %s", path)
	}
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return errorsWrapf(ctx, err, "open %s", tmp)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return errorsWrapf(ctx, err, "write %s", tmp)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return errorsWrapf(ctx, err, "close %s", tmp)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return errorsWrapf(ctx, err, "rename %s", path)
	}
	return nil
}
