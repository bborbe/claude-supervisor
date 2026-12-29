// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build linux

package pkg

import (
	"context"
	"os"
	"strconv"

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
	number := 0
	err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0)
	if err == nil {
		number, err = unix.IoctlGetInt(fd, unix.TIOCGPTN)
	}
	if err == nil {
		// #nosec G304 -- the number the kernel just gave to our own terminal.
		slave, err = os.OpenFile("/dev/pts/"+strconv.Itoa(number), os.O_RDWR|unix.O_NOCTTY, 0)
	}
	if err != nil {
		master.Close()
		return nil, nil, errors.Wrap(ctx, err, "open terminal failed")
	}
	return master, slave, nil
}
