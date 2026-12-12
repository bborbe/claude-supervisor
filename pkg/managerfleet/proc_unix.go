// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build unix

package managerfleet

import "syscall"

// processAlive reports whether pid names a live process.
//
// Signal 0 performs the permission and existence checks without sending a
// signal. EPERM means the process exists but is not ours, which is still alive.
//
// This is raw pid liveness — the same test `restart-precheck.py`'s
// `pid_is_alive` makes — deliberately NOT `sessionidentity.Entry.Alive`, which
// additionally matches the record's procStart and reports nil when it cannot.
// A nil there would read as "no other occupant" and make a shared dirty
// worktree look like the target's own, which is the wrong direction for a close.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	return err == syscall.EPERM
}
