// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/fleetreset"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// acquireLock takes an exclusive sidecar flock on path.
func acquireLock(path string) (func(), error) {
	if parent := filepath.Dir(path); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return nil, err
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
	}, nil
}

// The process primitives `claude-wrapper fleet-reset` wires into pkg/fleetreset.

// runPS runs `ps` with the given arguments and returns its stdout.
func runPS(args []string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", args...).Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// killZero answers whether `kill(pid, 0)` succeeds.
//
// ⚠️ A true answer is not proof of a live process: a zombie still accepts signal 0. The
// caller's state read is what separates the two.
func killZero(pid int) (bool, error) {
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true, nil
	}
	if err == syscall.ESRCH {
		return false, nil
	}
	if err == syscall.EPERM {
		return true, nil
	}
	return false, err
}

// signalProcess sends one signal, mapping the two outcomes the caller distinguishes.
func signalProcess(pid, signal int) error {
	err := syscall.Kill(pid, syscall.Signal(signal))
	if err == nil {
		return nil
	}
	if err == syscall.ESRCH {
		return fleetreset.ErrProcessVanished
	}
	if err == syscall.EPERM {
		return fleetreset.ErrPermissionRefused
	}
	return err
}

// monotonicSeconds is a monotonic seconds reading.
func monotonicSeconds() float64 {
	return float64(time.Since(startInstant).Nanoseconds()) / 1e9
}

// startInstant anchors the monotonic clock.
var startInstant = time.Now()

// sleepSeconds sleeps for the given seconds.
func sleepSeconds(seconds float64) {
	time.Sleep(time.Duration(seconds * float64(time.Second)))
}

// runVaultCLI runs `vault-cli` with the given arguments.
func runVaultCLI(args []string) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "vault-cli", args...)
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return string(out), exitErr.ExitCode(), nil
		}
		return "", 1, err
	}
	return string(out), 0, nil
}

// probeLiveness runs the liveness oracle for one session id.
//
// ⚠️ **Read from the EXIT CODE, not the text** — the oracle prints LIVE on stdout and every
// other verdict on stderr, so a stdout-only reader could never report ABSENT.
func probeLiveness(sid string) (string, string, int, error) {
	script := os.Getenv("FLEET_RESET_LIVENESS_ORACLE")
	if script == "" {
		script = expandHome(pkg.SupervisorScriptsDir + "/liveness-oracle.py")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", script, "--check", sid)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return string(out), stderr.String(), exitErr.ExitCode(), nil
		}
		return "", "", 2, err
	}
	return string(out), stderr.String(), 0, nil
}

// unusedStrconv keeps the import honest for the numeric helpers above.
var _ = strconv.Itoa
