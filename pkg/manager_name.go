// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

// ManagerName builds a manager's session name.
//
// A goal manager is `<Subject> Goal Manager` and a topic manager
// `<Subject> Topic Manager`, so the operator reads the tier from the tab title
// without opening the page. The `Fleet Manager` root is its own constant
// (FleetManagerLabel) and is never built here.
//
// A kind that is neither goal nor topic falls back to the legacy bare
// `<Subject> Manager`, which is the form every manager carried before the
// rename.
func ManagerName(subject, kind string) string {
	switch kind {
	case OpenKindGoal:
		return subject + " Goal Manager"
	case OpenKindTopic:
		return subject + " Topic Manager"
	}
	return subject + " Manager"
}

// ManagerNameCandidates lists every name a live manager for subject may answer
// to, most specific first: the tier-qualified name for kind, the other tier's
// name, then the legacy bare `<Subject> Manager`.
//
// Lookups must accept all of them. A manager opened before the rename is still
// live under the bare form, and a lookup that knows only the new name opens a
// second session for the same subject — the duplicate this list exists to
// prevent.
func ManagerNameCandidates(subject, kind string) []string {
	names := make([]string, 0, 3)
	seen := make(map[string]bool, 3)
	add := func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	add(ManagerName(subject, kind))
	add(ManagerName(subject, OpenKindGoal))
	add(ManagerName(subject, OpenKindTopic))
	add(subject + " Manager")
	return names
}
