// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build darwin

package pkg

import (
	"context"
	"os"
	"unsafe"

	"github.com/bborbe/errors"
	"golang.org/x/sys/unix"
)

// openPTY allocates a terminal and returns the side that sees its output and the
// side a program runs on.
func openPTY(ctx context.Context) (master *os.File, slave *os.File, err error) {
	master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, errors.Wrap(ctx, err, "open /dev/ptmx failed")
	}
	fd := int(master.Fd())
	var name [128]byte
	err = unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0)
	if err == nil {
		err = unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0)
	}
	if err == nil {
		// #nosec G103 -- the ioctl writes the name into a buffer of the size it defines.
		_, _, errno := unix.Syscall(
			unix.SYS_IOCTL, uintptr(fd), uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&name[0])),
		)
		if errno != 0 {
			err = errno
		}
	}
	if err == nil {
		// #nosec G304 -- the name the kernel just gave to our own terminal.
		slave, err = os.OpenFile(unix.ByteSliceToString(name[:]), os.O_RDWR|unix.O_NOCTTY, 0)
	}
	if err != nil {
		master.Close()
		return nil, nil, errors.Wrap(ctx, err, "open terminal failed")
	}
	return master, slave, nil
}
