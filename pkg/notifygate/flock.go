// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"os"
	"syscall"

	"github.com/bborbe/errors"
)

// flockExclusive takes a blocking exclusive lock, the Python's `fcntl.flock(LOCK_EX)`.
//
// Unix-only and timeout-free by design, matching the existing `syscall.Flock` pattern in
// claim_store.go: the lock is held for one sweep, and the publish carries its own bound.
func flockExclusive(handle *os.File) error {
	if err := syscall.Flock(int(handle.Fd()), syscall.LOCK_EX); err != nil {
		return errors.Wrap(nil, err, "flock exclusive")
	}
	return nil
}

// flockUnlock releases a lock taken by flockExclusive.
func flockUnlock(handle *os.File) error {
	if err := syscall.Flock(int(handle.Fd()), syscall.LOCK_UN); err != nil {
		return errors.Wrap(nil, err, "flock unlock")
	}
	return nil
}
