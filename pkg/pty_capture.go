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
	"github.com/golang/glog"
	"golang.org/x/sys/unix"
)

// captureMaxBytes bounds one capture, so a runaway program cannot fill the heap.
const captureMaxBytes = 4 * 1024 * 1024

// capturePollMillis is how long one wait for output lasts before the deadlines are
// looked at again.
const capturePollMillis = 50

// redrawWait is how long a program may take to start drawing after its terminal
// changed size.
const redrawWait = time.Second

const (
	// restoreWait is how long the client at least gets to pass the restored size on.
	restoreWait = 150 * time.Millisecond
	// restoreLimit is how long it gets on a busy machine, where that is not enough.
	restoreLimit = 2 * time.Second
)

// captureScreen runs cmd on a terminal of its own and returns what it draws, until
// it was quiet for the given time or total has passed. cmd is always ended.
//
// A program that is asked to redraw may see nothing to do and draw nothing: Claude
// Code 2.1.358 ignores both of dtach's redraw methods while the size is the same.
// When complete does not accept what was drawn, the terminal is made one row
// shorter, which does make it redraw. Growing it back draws nothing, so what was
// drawn at the smaller size is the result. The size is always restored, or the
// session would keep the wrong one.
func captureScreen(
	ctx context.Context,
	cmd *exec.Cmd,
	rows int,
	cols int,
	total time.Duration,
	quiet time.Duration,
	complete func(screen string) bool,
	restored func() bool,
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
	screen := readUntilQuiet(ctx, master, total, quiet, complete)
	if !complete(screen) && rows > 1 {
		if redrawn := forceRedraw(ctx, master, rows, cols, quiet, complete, restored); redrawn != "" {
			screen = redrawn
		}
	}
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

// forceRedraw makes the terminal one row shorter, returns what the program draws
// for that, and restores the size.
func forceRedraw(
	ctx context.Context,
	master *os.File,
	rows int,
	cols int,
	quiet time.Duration,
	complete func(screen string) bool,
	restored func() bool,
) string {
	redrawn := ""
	if err := setTerminalSize(ctx, master, rows-1, cols); err == nil {
		redrawn = readUntilQuiet(ctx, master, redrawWait, quiet, complete)
	}
	if err := setTerminalSize(ctx, master, rows, cols); err != nil {
		glog.Warningf("restore the size of a session's terminal failed: %v", err)
		return redrawn
	}
	// Ended at once, the client would not pass the size on. A busy session draws
	// all the time, so this does not wait for quiet.
	limit := time.Now().Add(restoreLimit)
	for {
		_ = readUntilQuiet(context.WithoutCancel(ctx), master, restoreWait, quiet, nil)
		if restored() {
			return redrawn
		}
		if time.Now().After(limit) {
			glog.Warningf("a session's terminal did not get its size of %d rows back", rows)
			return redrawn
		}
	}
}

// readUntilQuiet also stops once complete has accepted the screen for the length of
// quiet: a busy session redraws its spinner all the time and never goes quiet, and
// what was read first would be old by the time a key is pressed.
//
// It measures real time on purpose: it waits for another process, which
// no injected clock moves.
func readUntilQuiet(
	ctx context.Context,
	master *os.File,
	total time.Duration,
	quiet time.Duration,
	complete func(screen string) bool,
) string {
	fd := int(master.Fd())
	deadline := time.Now().Add(total)
	captured := make([]byte, 0, 64*1024)
	chunk := make([]byte, 64*1024)
	lastData := time.Now()
	var accepted time.Time
	for ctx.Err() == nil && time.Now().Before(deadline) && len(captured) < captureMaxBytes {
		if len(captured) > 0 && time.Since(lastData) >= quiet {
			break
		}
		if !accepted.IsZero() && time.Since(accepted) >= quiet {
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
		if accepted.IsZero() && complete != nil && complete(string(captured)) {
			accepted = lastData
		}
	}
	return string(captured)
}

// terminalSize asks the terminal device tty for its size. 0 rows and columns are an
// answer: a session that was started detached has no size until a client attaches.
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
	if err != nil {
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
