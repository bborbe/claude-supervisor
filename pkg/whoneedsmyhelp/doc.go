// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package whoneedsmyhelp ports the retired Python who-needs-my-help helper to Go.
//
// It performs one pass over every live session: what it is parked on, why, and
// who may clear it. The four rendered sections are Sweep, Handover, Root cause
// and Managers to query. The port keeps the Python's arguments, stdout, stderr
// and exit codes (0, 1 refusal, 2 usage).
package whoneedsmyhelp
