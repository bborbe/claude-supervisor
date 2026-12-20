// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package regressionsweep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Config injects the clock, home directory, output streams and the vault-api
// reader. VaultAPI and Vaults default to the local index when nil.
type Config struct {
	Env      func(string) string
	HomeDir  func() (string, error)
	Now      func() time.Time
	Stdout   io.Writer
	Stderr   io.Writer
	VaultAPI VaultAPI
	Vaults   pkg.VaultLister
}

// DefaultConfig reads the real environment and streams.
func DefaultConfig() Config {
	client := pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)
	return Config{
		Env:      os.Getenv,
		HomeDir:  os.UserHomeDir,
		Now:      time.Now,
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
		VaultAPI: client,
		Vaults:   pkg.NewVaultAPILister(client),
	}
}

type args struct {
	topic        string
	vault        string
	since        string
	tasksDir     string
	out          string
	historyDir   string
	roundReceipt string
}

func parseArgs(argv []string) (args, error) {
	a := args{since: DefaultSince}
	value := func(i *int, inline string, hasEq bool) (string, bool) {
		if hasEq {
			return inline, true
		}
		if *i+1 >= len(argv) {
			return "", false
		}
		*i = *i + 1
		return argv[*i], true
	}
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		flag, inline, hasEq := strings.Cut(arg, "=")
		if !hasEq {
			flag = arg
		}
		switch flag {
		case "--topic", "--vault", "--since", "--tasks-dir", "--out", "--history-dir", "--round-receipt":
			v, ok := value(&i, inline, hasEq)
			if !ok {
				return a, fmt.Errorf("argument %s: expected one argument", flag)
			}
			switch flag {
			case "--topic":
				a.topic = v
			case "--vault":
				a.vault = v
			case "--since":
				a.since = v
			case "--tasks-dir":
				a.tasksDir = v
			case "--out":
				a.out = v
			case "--history-dir":
				a.historyDir = v
			case "--round-receipt":
				a.roundReceipt = v
			}
		default:
			return a, fmt.Errorf("unrecognized arguments: %s", arg)
		}
	}
	if a.topic == "" || a.vault == "" {
		missing := "--topic"
		if a.topic != "" {
			missing = "--vault"
		}
		return a, fmt.Errorf("the following arguments are required: %s", missing)
	}
	return a, nil
}

func expandHome(cfg Config, p string) string {
	if p == "~" || strings.HasPrefix(p, "~"+"/") {
		home, err := cfg.HomeDir()
		if err != nil {
			return p
		}
		if p == "~" {
			return home
		}
		return filepath.Join(home, p[2:])
	}
	return p
}

func resolvePath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		return resolved
	}
	return filepath.Clean(abs)
}

// Main is the CLI: `regression-sweep --topic … --vault …`, returning the exit
// code.
func Main(argv []string, cfg Config) int {
	if cfg.Env == nil {
		cfg.Env = os.Getenv
	}
	if cfg.HomeDir == nil {
		cfg.HomeDir = os.UserHomeDir
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Stdout == nil {
		cfg.Stdout = os.Stdout
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	if cfg.VaultAPI == nil || cfg.Vaults == nil {
		defaults := DefaultConfig()
		if cfg.VaultAPI == nil {
			cfg.VaultAPI = defaults.VaultAPI
		}
		if cfg.Vaults == nil {
			cfg.Vaults = defaults.Vaults
		}
	}
	a, parseErr := parseArgs(argv)
	if parseErr != nil {
		fmt.Fprintf(cfg.Stderr, "regression-sweep: error: %s\n", parseErr)
		return 2
	}
	vault := resolvePath(expandHome(cfg, a.vault))
	ctx := context.Background()
	var roundStarted *float64
	if a.roundReceipt != "" {
		if a.out == "" {
			fmt.Fprintln(cfg.Stderr, "regression-sweep: error: --round-receipt needs --out")
			return 2
		}
		value, ok := readRoundStarted(expandHome(cfg, a.roundReceipt))
		if !ok {
			fmt.Fprintln(cfg.Stderr, "regression-sweep: ERROR: no round_started_at in receipt")
			return 4
		}
		roundStarted = &value
		if alreadyWritten(expandHome(cfg, a.out), value) {
			fmt.Fprintf(cfg.Stdout, "regression-sweep: round %s already recorded — skip\n", formatNumber(value))
			return 0
		}
	}
	history := ""
	if a.historyDir != "" {
		history = resolvePath(expandHome(cfg, a.historyDir))
	}
	var previous map[string]any
	if history != "" {
		previous = loadSnapshot(history)
	}
	now := cfg.Now()
	vaultConfig, vaultErr := pkg.VaultForPath(ctx, cfg.Vaults, vault)
	var reading *Reading
	var flags map[string]bool
	var order []string
	var repairs map[string]string
	sweepErr := vaultErr
	if sweepErr == nil {
		reading, flags, order, repairs, sweepErr = sweep(
			ctx, cfg.VaultAPI, vaultConfig.Name, vault, a.topic, a.since, a.tasksDir, now,
		)
	}
	if sweepErr != nil {
		code := 1
		var sweepErrTyped *SweepError
		if errors.As(sweepErr, &sweepErrTyped) {
			code = sweepErrTyped.Code
		}
		fmt.Fprintf(cfg.Stderr, "regression-sweep: ERROR: %s\n", sweepErr.Error())
		if a.out != "" {
			errDoc := struct {
				Topic          string   `json:"topic"`
				Error          string   `json:"error"`
				Exit           int      `json:"exit"`
				RoundStartedAt *float64 `json:"round_started_at"`
				RecordedAt     string   `json:"recorded_at"`
			}{
				Topic:          a.topic,
				Error:          sweepErr.Error(),
				Exit:           code,
				RoundStartedAt: roundStarted,
				RecordedAt:     nowISO(now),
			}
			if writeErr := writeAtomic(expandHome(cfg, a.out), mustJSON(errDoc)); writeErr != nil {
				fmt.Fprintf(cfg.Stderr, "regression-sweep: ERROR: write %s: %v\n", a.out, writeErr)
			}
		}
		return code
	}
	pendingOrder, pending := diff(reading, flags, previous, repairs)
	fmt.Fprintln(cfg.Stdout, Render(reading))
	if roundStarted != nil {
		reading.RoundStarted = roundStarted
	}
	if a.out != "" {
		if writeErr := writeAtomic(expandHome(cfg, a.out), mustJSON(reading)); writeErr != nil {
			fmt.Fprintf(cfg.Stderr, "regression-sweep: ERROR: write %s: %v\n", a.out, writeErr)
			return 1
		}
	}
	if history != "" {
		if writeErr := writeSnapshot(history, snapshot{
			Round:       reading.Round,
			RuleVersion: RuleVersion,
			RecordedAt:  reading.RecordedAt,
			Flags:       orderedBoolMap{keys: order, vals: flags},
			Pending:     orderedStringMap{keys: pendingOrder, vals: pending},
			Debt:        reading.Debt,
		}); writeErr != nil {
			fmt.Fprintf(cfg.Stderr, "regression-sweep: ERROR: write snapshot: %v\n", writeErr)
			return 1
		}
	}
	return 0
}

func formatNumber(v float64) string {
	if v == math.Trunc(v) {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// MarshalReading is exported for tests that assert the JSON shape.
func MarshalReading(r *Reading) string { return mustJSON(r) }

// ReadReading decodes a reading JSON document.
func ReadReading(path string) (*Reading, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Reading
	if err := json.Unmarshal(content, &r); err != nil {
		return nil, err
	}
	return &r, nil
}
