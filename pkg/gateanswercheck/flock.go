// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import (
	"os"
	"syscall"
)

// flockExclusive takes the ledger's exclusive lock. The lock spans read → decide → write,
// so two answerers dispatched for the same item cannot both find it unseen.
func flockExclusive(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
}

// flockUnlock releases it.
func flockUnlock(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
}
