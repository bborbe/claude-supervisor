// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/errors"
	"golang.org/x/sys/unix"
)

// captureMaxBytes bounds one capture, so a runaway program cannot fill the heap.
const captureMaxBytes = 4 * 1024 * 1024

// capturePollMillis is how long one wait for output lasts before the deadlines are
// looked at again.
const capturePollMillis = 50

// captureScreen runs cmd on a terminal of its own and returns what it draws, until
// it was quiet for the given time or total has passed. cmd is always ended.
func captureScreen(
	ctx context.Context,
	cmd *exec.Cmd,
	rows int,
	cols int,
	total time.Duration,
	quiet time.Duration,
) (string, error) {
	master, slave, err := openPTY(ctx)
	if err != nil {
		return "", err
	}
	defer master.Close()
	defer slave.Close()
	if err := setTerminalSize(ctx, master, rows, cols); err != nil {
		return "", err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		return "", errors.Wrap(ctx, err, "start screen capture failed")
	}
	screen := readUntilQuiet(ctx, master, total, quiet)
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if ctx.Err() != nil {
		return "", errors.Wrap(ctx, ctx.Err(), "screen capture cancelled")
	}
	if strings.TrimSpace(screen) == "" {
		return "", errors.New(ctx, "the session drew no screen")
	}
	return screen, nil
}

// readUntilQuiet measures real time on purpose: it waits for another process, which
// no injected clock moves.
func readUntilQuiet(
	ctx context.Context,
	master *os.File,
	total time.Duration,
	quiet time.Duration,
) string {
	fd := int(master.Fd())
	deadline := time.Now().Add(total)
	captured := make([]byte, 0, 64*1024)
	chunk := make([]byte, 64*1024)
	lastData := time.Now()
	for ctx.Err() == nil && time.Now().Before(deadline) && len(captured) < captureMaxBytes {
		if len(captured) > 0 && time.Since(lastData) >= quiet {
			break
		}
		//nolint:gosec // G115: a file descriptor fits an int32.
		ready, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, capturePollMillis)
		if err == unix.EINTR || (err == nil && ready == 0) {
			continue
		}
		if err != nil {
			break
		}
		read, err := unix.Read(fd, chunk)
		if err != nil || read <= 0 {
			break
		}
		captured = append(captured, chunk[:read]...)
		lastData = time.Now()
	}
	return string(captured)
}

// terminalSize asks the terminal device tty for its size.
func terminalSize(tty string) (rows int, cols int, ok bool) {
	name := strings.TrimPrefix(tty, "/dev/")
	if name == "" || name == "??" {
		return 0, 0, false
	}
	// #nosec G304 -- a device name from the process table, for the session's own pid.
	file, err := os.OpenFile("/dev/"+name, os.O_RDONLY|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, 0, false
	}
	defer file.Close()
	size, err := unix.IoctlGetWinsize(int(file.Fd()), unix.TIOCGWINSZ)
	if err != nil || size.Row == 0 || size.Col == 0 {
		return 0, 0, false
	}
	return int(size.Row), int(size.Col), true
}

func setTerminalSize(ctx context.Context, terminal *os.File, rows int, cols int) error {
	//nolint:gosec // G115: a terminal's size was a uint16 before, or is a constant.
	size := &unix.Winsize{Row: uint16(rows), Col: uint16(cols)}
	if err := unix.IoctlSetWinsize(int(terminal.Fd()), unix.TIOCSWINSZ, size); err != nil {
		return errors.Wrap(ctx, err, "set terminal size failed")
	}
	return nil
}
