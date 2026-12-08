// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package criteriagate

import stderrors "errors"

// The payload refusals. Each maps onto the Python's exit-2 `fail()` arms: a
// planner that guesses on a bad payload opens the wrong row.
var (
	// ErrMissingGoal is a payload with no `goal` key, or one whose value is null.
	ErrMissingGoal = stderrors.New("missing key: goal")
	// ErrMissingGoalText is a payload with no `goal_text` key, or a null one.
	ErrMissingGoalText = stderrors.New("missing key: goal_text")
	// ErrMissingRows is a payload with no `rows` key, or a null one.
	ErrMissingRows = stderrors.New("missing key: rows")
	// ErrMissingTask is a row carrying no task name.
	ErrMissingTask = stderrors.New("a row carries no task name")
	// ErrNotObject is a payload that is not a JSON object.
	ErrNotObject = stderrors.New("stdin must be a JSON object")
	// ErrUsage is a call that is not `decide`.
	ErrUsage = stderrors.New("usage: criterion-gate decide < payload.json")
)
