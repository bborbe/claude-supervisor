// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package workertarget resolves the fleet-wide worker target — the Go port of
// `scripts/worker-target.py`.
//
// The number is not restated here: it calls pkg.ResolveMaxConcurrent, the Go
// port of the node `resolveMaxConcurrent` in `server/spawn-mode.mjs`, so the
// target a manager reads and the cap the server applies cannot drift apart.
package workertarget

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Config injects the environment, config file and output streams.
type Config struct {
	Env      func(string) string
	HomeDir  func() (string, error)
	ReadFile func(string) ([]byte, error)
	Stdout   io.Writer
	Stderr   io.Writer
}

// DefaultConfig reads the real environment and filesystem.
func DefaultConfig() Config {
	return Config{
		Env:      os.Getenv,
		HomeDir:  os.UserHomeDir,
		ReadFile: os.ReadFile,
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
	}
}

// Resolve returns the resolved limits, or a refusal reason when the config could
// not be read or a value is invalid. An unreadable or invalid config is UNKNOWN,
// never the default; a missing file is "no config" and resolves the default.
func Resolve(ctx context.Context, cfg Config) (pkg.ConcurrentLimits, string) {
	home, _ := cfg.HomeDir()
	path, err := pkg.SupervisorConfigPath(ctx, home, cfg.Env)
	if err != nil {
		return pkg.ConcurrentLimits{}, err.Error()
	}
	if raw, readErr := cfg.ReadFile(path); readErr != nil {
		if !os.IsNotExist(readErr) {
			return pkg.ConcurrentLimits{}, fmt.Sprintf("cannot read %s: %v", path, readErr)
		}
	} else if !json.Valid(raw) {
		return pkg.ConcurrentLimits{}, fmt.Sprintf("cannot read %s: invalid JSON", path)
	}
	file := pkg.LoadSpawnConfig(ctx, path)
	limits, err := pkg.ResolveMaxConcurrent(
		ctx,
		cfg.Env(pkg.EnvMaxConcurrent),
		cfg.Env(pkg.EnvMaxConcurrentHard),
		file,
		path,
	)
	if err != nil {
		return pkg.ConcurrentLimits{}, err.Error()
	}
	return limits, ""
}

// Main is the CLI: `worker-target [--source] [--hard]`, returning the exit code.
func Main(argv []string, cfg Config) int {
	source, hard := false, false
	for _, arg := range argv {
		switch arg {
		case "--source":
			source = true
		case "--hard":
			hard = true
		default:
			fmt.Fprintf(cfg.Stderr, "worker-target: unrecognized arguments: %s\n", arg)
			return 2
		}
	}
	limits, refusal := Resolve(context.Background(), cfg)
	if refusal != "" {
		fmt.Fprintf(cfg.Stderr, "UNKNOWN — %s\n", refusal)
		return 2
	}
	value, origin := limits.Limit, limits.Source
	if hard {
		value, origin = limits.HardLimit, limits.HardSource
	}
	target := "unlimited"
	if value != nil {
		target = strconv.Itoa(*value)
	}
	if source {
		fmt.Fprintf(cfg.Stdout, "%s %s\n", target, origin)
		return 0
	}
	fmt.Fprintln(cfg.Stdout, target)
	return 0
}
