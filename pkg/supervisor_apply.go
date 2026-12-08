// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

// applyInit folds a `system/init` event into the session.
//
// The mode is taken from init on every turn, not only the first: init is
// re-emitted for each turn, so a mode changed on a running child appears here on
// the next one. Reading it only at startup would pin the field to the spawn
// value and report a stale mode as current.
func (c *child) applyInit(event map[string]any) {
	if model, ok := event["model"].(string); ok && model != "" && c.session.Model == "" {
		c.session.Model = model
		c.session.ModelSource = "init"
	}
	if mode, ok := event["permissionMode"].(string); ok && mode != "" {
		c.session.PermissionMode = mode
	}
	if c.session.State == StateStarting {
		c.session.State = StateIdle
	}
	// init is re-emitted for every turn, so this clear runs more than once on a
	// running child; it is idempotent, and the first one is what removes the
	// point before the deadline could act on it.
	c.session.Stall = nil
}

// applyControlResponse stores the mode a set_permission_mode answer reports.
//
// Without this the change would be visible only in the HTTP response that asked
// for it: GET would keep reporting whatever the last init event said, which is
// the mode the child started with. Measured 2026-10-29 — a change answered
// `acceptEdits` left the session reading `default` until the next turn's init.
//
// A `mode` field is the discriminator rather than a request id: no other control
// response this wrapper reads carries one, and tracking ids here would duplicate
// the waiter that already does.
func (c *child) applyControlResponse(event map[string]any) {
	response, ok := event["response"].(map[string]any)
	if !ok {
		return
	}
	if subtype, _ := response["subtype"].(string); subtype != "success" {
		return
	}
	inner, ok := response["response"].(map[string]any)
	if !ok {
		return
	}
	if mode, ok := inner["mode"].(string); ok && mode != "" {
		c.session.PermissionMode = mode
	}
}

// applyStreamEvent moves the session between generating and idle on the stream's
// own message boundaries.
func (c *child) applyStreamEvent(event map[string]any) {
	inner, ok := event["event"].(map[string]any)
	if !ok {
		return
	}
	switch inner["type"] {
	case "message_start":
		c.session.State = StateGenerating
	case "message_stop":
		c.session.State = StateIdle
	}
}
