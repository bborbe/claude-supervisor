// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

// The Python's fail-open warning lines, preserved so a caller that gates on guard
// availability can emit the same message when the guard is unavailable.
const (
	// ManagerGuardUnavailableWarning is the Python's `manager guard unavailable …`.
	ManagerGuardUnavailableWarning = "manager guard unavailable — manager-owned check skipped"

	// WideReachGuardUnavailableWarning is the Python's
	// `task-decision resolver unavailable …`.
	WideReachGuardUnavailableWarning = "task-decision resolver unavailable"
)

// ManagerGuardAvailable mirrors the Python's `manager_guard()` availability answer.
//
// ⚠️ In the Python this is an importlib load that returns None on failure and writes a
// fail-open warning. In the Go port the predicate is compiled in, so it is always
// available — the warning above is kept for callers that gate on availability.
func ManagerGuardAvailable() bool {
	return true
}

// WideReachGuardAvailable mirrors the Python's `wide_reach_guard()` availability answer.
//
// ⚠️ A load failure in the Python is NOT a silent allow: `WideReachRefusal` refuses on
// it. In Go the resolver is compiled in, so it is always available.
func WideReachGuardAvailable() bool {
	return true
}
