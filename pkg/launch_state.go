// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "context"

// LaunchState is the launch-side state of one session id: whether an in-flight
// resume holds it in this daemon, or the durable resume hold marks it.
type LaunchState string

const (
	// LaunchStateIdle means neither an in-flight launch nor a durable hold names
	// the id.
	LaunchStateIdle LaunchState = ""
	// LaunchStateStarting means a resume of this id is in flight in this daemon
	// (reserved by reserve and not yet released).
	LaunchStateStarting LaunchState = "starting"
	// LaunchStateHeld means the durable hand-resume mark names the id — a
	// launcher armed a resume and the mark outlives the interactive process.
	LaunchStateHeld LaunchState = "held"
	// LaunchStateUnknown means the hold store could not be read.
	LaunchStateUnknown LaunchState = "unknown"
)

// LaunchStateInspector reports the launch-side state of a session id. It is an
// optional interface a caller type-asserts on Supervisor, not part of the
// Supervisor interface, so existing implementations stay valid.
type LaunchStateInspector interface {
	LaunchState(ctx context.Context, id string) LaunchState
}

// LaunchState reports whether id is held by an in-flight launch or a durable
// resume hold.
func (s *supervisor) LaunchState(ctx context.Context, id string) LaunchState {
	s.mutex.Lock()
	_, starting := s.starting[id]
	s.mutex.Unlock()
	if starting {
		return LaunchStateStarting
	}
	if s.hold == nil {
		return LaunchStateIdle
	}
	state, _ := s.hold(ctx, id)
	switch state {
	case HoldHeld:
		return LaunchStateHeld
	case HoldUnknown:
		return LaunchStateUnknown
	default:
		return LaunchStateIdle
	}
}
