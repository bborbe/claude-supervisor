// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

// HeldReason is `held_reason()` for the close-idle-tab verb: the hold's reason and
// whether one exists.
//
// It is the same reader the close path uses, so the two close verbs cannot
// disagree about whether the operator holds a session.
func HeldReason(store, sessionID string) (string, bool) {
	return heldReason(store, sessionID)
}
