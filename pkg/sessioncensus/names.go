// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import "strings"

const (
	// RootManagerName is the one manager with no subject page. It is matched
	// exactly (case-insensitive), never by suffix.
	RootManagerName = "Fleet Manager"
	managerSuffix   = "manager"
	goalSuffix      = "goal"
	topicSuffix     = "topic"
)

// ManagerNameResolves reports whether a registry name names a manager: the
// root by exact name, or a name that resolves to a subject page once a
// trailing ` Manager` — and then a trailing ` Goal` / ` Topic` on that
// stripped form — is removed.
//
// ⚠️ AC1's mutation edits THIS function to `return false` and expects the
// `parity` spec to fail: with name resolution disabled the fixture's sixteen
// manager rows render as worker/unknown and the payload differs. Keep the rule
// here and nowhere else, or the mutation stops being a one-line code change.
func ManagerNameResolves(name string, subjects map[string]bool) bool {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "" {
		return false
	}
	if trimmed == strings.ToLower(RootManagerName) {
		return true
	}
	if subjects[trimmed] {
		return true
	}
	stripped, ok := cutTrailingSuffix(trimmed, " "+managerSuffix)
	if !ok {
		return false
	}
	if subjects[stripped] {
		return true
	}
	for _, suffix := range []string{" " + goalSuffix, " " + topicSuffix} {
		if base, found := cutTrailingSuffix(stripped, suffix); found && subjects[base] {
			return true
		}
	}
	return false
}

// cutTrailingSuffix removes one trailing suffix and reports whether it was
// there. strings.TrimSuffix alone cannot answer the second half.
func cutTrailingSuffix(value, suffix string) (string, bool) {
	trimmed := strings.TrimSuffix(value, suffix)
	return trimmed, trimmed != value
}
