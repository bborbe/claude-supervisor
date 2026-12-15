// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/serviceguard"
)

// `claude-wrapper service-guard` — the standing resource guard for long-running local
// services. Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("service-guard", func(argv []string) int {
		return serviceguard.Run(argv, os.Stdout, os.Stderr, serviceGuardRunner,
			func(seconds float64) { time.Sleep(time.Duration(seconds * float64(time.Second))) })
	})
}

// serviceGuardRunner runs one command and returns its stdout.
//
// ⚠️ **The four instruments are exec'd, not re-derived**: `launchctl list` resolves a
// label's pid, `pgrep -f` a pattern's pids, `footprint -p` the memory (never `ps -o rss`,
// which diverges by an order of magnitude on macOS) and `ps -o pcpu=` the CPU. A second
// definition of any of them would disagree with the bars the owning tasks are written
// against.
func serviceGuardRunner(cmd []string) (string, error) {
	if len(cmd) == 0 {
		return "", fmt.Errorf("empty command")
	}
	command := exec.Command(cmd[0], cmd[1:]...) //nolint:gosec // fixed instrument names
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return "", err
		}
		return stdout.String(), nil
	case <-time.After(30 * time.Second):
		_ = command.Process.Kill()
		<-done
		return "", fmt.Errorf("%s timed out after 30s", cmd[0])
	}
}
