// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// refSubjectRE is the Python's `_REF_SUBJECT`.
var refSubjectRE = regexp.MustCompile(`^(?:owner|session):([0-9a-fA-F]+)$`)

// dashlessUUIDLen is the Python's `_DASHLESS_UUID_LEN`.
const dashlessUUIDLen = 32

// ResolveVault returns the vault root, in the plan's order; "" when nothing resolves.
//
// `--vault` → the worker-manager registration's `vault` → the configured vault holding
// one of `self_goals` → cwd.
//
// ⚠️ Never `SUPERVISOR_VAULTS_ROOT`: that is the parent of vaults, and `owner.py
// --keeper` joins `<vault>/24 Goals`, so the parent resolves nothing.
func ResolveVault(producerID string, goals []string, explicit string) string {
	if explicit != "" {
		if info, err := os.Stat(explicit); err == nil && info.IsDir() {
			return explicit
		}
	}
	regPath := filepath.Join(WorkerManagerDir(), producerID+".json")
	if reg, ok := ReadJSONFile(regPath).(map[string]any); ok {
		if name, ok := reg["vault"].(string); ok && name != "" {
			candidate := filepath.Join(ObsidianRoot(), name)
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				return candidate
			}
		}
	}
	root := ObsidianRoot()
	if entries, err := os.ReadDir(root); err == nil {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		for _, name := range names {
			path := filepath.Join(root, name)
			if info, err := os.Stat(path); err != nil || !info.IsDir() {
				continue
			}
			for _, goal := range goals {
				if info, err := os.Stat(filepath.Join(path, "24 Goals", goal+".md")); err == nil && !info.IsDir() {
					return path
				}
			}
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return cwd
}

// TruncatedRef returns ref when its subject is a truncated session id, else "".
//
// A 32-character hex subject is a valid dashless UUID and is accepted; every other
// hex-only length is not a session id at all.
func TruncatedRef(ref string) string {
	if ref == "" {
		return ""
	}
	match := refSubjectRE.FindStringSubmatch(ref)
	if match == nil {
		return ""
	}
	if len(match[1]) == dashlessUUIDLen {
		return ""
	}
	return ref
}

// ProducerOrRefuse returns (producerID, livenessRef, refusal). refusal is non-nil when
// the producer gate refuses.
//
// ⚠️ `owner:`, not `session:` — the store prunes an open asked item whose liveness
// subject is not live, so a session-scoped default would delete every card on the
// poster's exit. An explicit ref is taken on trust by the store, so a truncated one is
// refused here.
func ProducerOrRefuse(producerID, livenessRef, sessionID string) (string, string, *string) {
	if producerID == "" {
		producerID = sessionID
	}
	if producerID == "" {
		refusal := "REFUSED: no --producer-id and CLAUDE_CODE_SESSION_ID is unset, so this item " +
			"would have no producer to poll it back. Pass --producer-id explicitly."
		return "", "", &refusal
	}
	if truncated := TruncatedRef(livenessRef); truncated != "" {
		subject := ""
		if idx := strings.Index(truncated, ":"); idx >= 0 {
			subject = truncated[idx+1:]
		}
		refusal := `REFUSED: --liveness-ref "` + truncated + `" is a truncated session id — ` +
			strconv.Itoa(len(subject)) + " hex characters where a full " +
			"36-character UUID (or a 32-character dashless one) belongs. Pass the " +
			"full session id, or a producer label such as `drive-escalate`."
		return "", "", &refusal
	}
	ref := livenessRef
	if ref == "" {
		ref = "owner:" + producerID
	}
	return producerID, ref, nil
}
