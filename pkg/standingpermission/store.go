// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package standingpermission

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// grantRecord is the stored grant's field set and order, verbatim from the Python
// writer: key, tool, input, action, form, card_id, granted_at, granted_by.
type grantRecord struct {
	Key       string  `json:"key"`
	Tool      string  `json:"tool"`
	Input     string  `json:"input"`
	Action    string  `json:"action"`
	Form      *string `json:"form"`
	CardID    string  `json:"card_id"`
	GrantedAt string  `json:"granted_at"`
	GrantedBy string  `json:"granted_by"`
}

// storeDirs returns the directories a grant is read from: the current store, then the
// legacy one. An explicit STANDING_PERMISSION_DIR is the caller's own choice and gets
// no fallback — a test or a relocated store must never read the operator's real grants.
func (r *runner) storeDirs() []string {
	if explicit := r.getenv(pkg.StandingPermissionDirEnv); explicit != "" {
		return []string{explicit}
	}
	dirs := make([]string, 0, 2)
	if current := pkg.DefaultStandingPermissionStoreDir(); current != "" {
		dirs = append(dirs, current)
	}
	if legacy := pkg.LegacyStandingPermissionStoreDir(); legacy != "" {
		dirs = append(dirs, legacy)
	}
	return dirs
}

// stateDir is the one directory a grant is written to.
func (r *runner) stateDir() string {
	dirs := r.storeDirs()
	if len(dirs) == 0 {
		return ""
	}
	return dirs[0]
}

// loadGrant returns the stored grant for key, or nil when it is absent or unusable.
//
// Unreadable JSON, a non-object, a `key` that disagrees with the filename, or a
// missing `card_id` all read as NO GRANT. A store file is a local fact that anything
// can write, so the reader trusts nothing about its shape. The current store is
// checked first, then the legacy one.
func (r *runner) loadGrant(key string) map[string]any {
	for _, dir := range r.storeDirs() {
		if grant := readGrantFrom(dir, key); grant != nil {
			return grant
		}
	}
	return nil
}

// readGrantFrom reads one directory's grant for key, or nil when it is absent or unusable.
func readGrantFrom(directory, key string) map[string]any {
	raw, err := os.ReadFile(filepath.Join(directory, key+".json")) //#nosec G304 -- path is this store's own directory entry
	if err != nil {
		return nil
	}
	var grant map[string]any
	if err := decodeJSONMap(string(raw), &grant); err != nil || grant == nil {
		return nil
	}
	if keyValue, ok := grant["key"].(string); !ok || keyValue != key {
		return nil
	}
	if !pyTruthy(grant["card_id"]) {
		return nil
	}
	return grant
}

// writeGrant writes the grant atomically and owner-only.
//
// A half-written store file would be a grant whose shape the reader refuses, so the
// write goes to a sibling temp file and is renamed into place.
func (r *runner) writeGrant(key string, grant grantRecord) error {
	dir := r.stateDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Owner-only: the directory lists card ids, which are the provenance keys.
	// #nosec G302 -- the store directory is 0700 by design (owner-only, as the Python writer did).
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	// A unique temp name, not `<key>.tmp`: two keys differing only after a dot (`a`
	// and `a.b`) would otherwise share one temp path, and a concurrent writer would
	// publish the other's grant.
	tmp, err := os.CreateTemp(dir, "."+key+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	encoder := json.NewEncoder(tmp)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(grant); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(dir, key+".json")); err != nil {
		cleanup()
		return err
	}
	return nil
}

// runRevoke is the `revoke` verb.
func (r *runner) runRevoke(argv []string) int {
	flags, ok := parseFlags("revoke", argv, []flagSpec{
		{name: "key", required: true},
	}, r.errOut)
	if !ok {
		return ExitRefused
	}
	key := flags.str("key")
	if !pkg.StandingPermissionKeyValid(key) {
		return r.fail("REFUSED: "+pyRepr(key)+" is not a valid permission key.", ExitRefused)
	}
	removed := false
	for _, dir := range r.storeDirs() {
		err := os.Remove(filepath.Join(dir, key+".json"))
		switch {
		case err == nil:
			removed = true
		case errors.Is(err, fs.ErrNotExist):
			continue
		default:
			return r.fail("FAILED: "+err.Error(), ExitNotGranted)
		}
	}
	if !removed {
		fmt.Fprintln(r.out, "NOT-GRANTED: no store entry for "+key)
		return ExitNotGranted
	}
	fmt.Fprintln(r.out, "REVOKED: "+key)
	return ExitGranted
}

// runShow is the `show` verb.
func (r *runner) runShow(argv []string) int {
	flags, ok := parseFlags("show", argv, []flagSpec{
		{name: "key"},
	}, r.errOut)
	if !ok {
		return ExitRefused
	}
	key := flags.str("key")
	if key != "" && !pkg.StandingPermissionKeyValid(key) {
		return r.fail("REFUSED: "+pyRepr(key)+" is not a valid permission key.", ExitRefused)
	}
	keys := []string{key}
	if key == "" {
		keys = r.storedKeys()
	}
	found := false
	for _, candidate := range keys {
		grant := r.loadGrant(candidate)
		if grant == nil {
			continue
		}
		found = true
		fmt.Fprintln(r.out, pyJSONSorted(grant))
	}
	if !found {
		fmt.Fprintln(r.out, "NONE")
	}
	return ExitGranted
}

// storedKeys lists the sorted keys found in every store directory.
func (r *runner) storedKeys() []string {
	seen := map[string]bool{}
	for _, dir := range r.storeDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".json") {
				continue
			}
			seen[strings.TrimSuffix(name, ".json")] = true
		}
	}
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
