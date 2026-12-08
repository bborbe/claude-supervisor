// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package criteriagate is the Go port of `scripts/criterion-gate.py`: the one
// home for the decision which approved rows a goal round may OPEN.
//
// Approval means a task is ALLOWED to start, not that it SHOULD start now. The
// reason to start a row is an open Success Criterion or DoD item on its parent
// goal that the row closes, with no live task already covering it. A goal is done
// when its criteria are met, not when every task is done — leftover tasks of a
// criteria-met goal are aborted with a reason, never opened.
//
// The verdict vocabulary is the Python's, unchanged:
//
//	open          the row's trace names an UNTICKED criterion and no live task's
//	              row names that same criterion
//	ticked        the row's `— closes` names a criterion already ticked
//	covered       a live task's row already names that same criterion
//	supports      the row carries `— supports SC<n>` or `— no criterion: …`
//	untraced      the goal's row carries no trace token at all
//	criteria-met  every SC and DoD box on the goal is ticked
//
// The package is pure: it reads a payload, writes a result, and touches neither
// the filesystem nor the clock. The CLI in `RunCLI` is the only I/O edge.
package criteriagate
