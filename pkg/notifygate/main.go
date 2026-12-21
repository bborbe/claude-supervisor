// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"context"
	"io"
)

// MainDeps is everything `main` touches, injected.
//
// It exists so the composition — parse, read the sweep, take the lock, run the round — is
// assertable without a live ledger, a live store or a wezterm. The subcommand supplies the real
// implementations; a test supplies fakes.
type MainDeps struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// LedgerPath is `ledger_path(layer)`.
	LedgerPath func(layer string) string
	// LoadLedger reads the layer's ledger.
	LoadLedger func(ctx context.Context, path string) (map[string]Entry, error)
	// LockLedger takes the layer's lock; Close releases it.
	LockLedger func(ctx context.Context, path string) (io.Closer, error)
	// BuildInput assembles the round's sources for this layer.
	BuildInput func(ctx context.Context, gates []Gate, ledger map[string]Entry, layer string) (RoundInput, error)
	// RunRound is the orchestration.
	RunRound func(ctx context.Context, in RoundInput, out io.Writer) (map[string]Entry, error)
}

// Main is `main()`: the whole command, returning the process exit code.
//
// ⚠️ **The lock spans read → publish → commit as ONE critical section.** It is taken before the
// ledger is read and released only when the round returns, because two overlapping sweeps of the
// same layer would otherwise both read a ledger that predates the other's commit — losing one side's
// delivery count and re-notifying that gate later. Taking it any later makes the read stale.
//
// Exit codes: **2** for a bad argument (argparse's contract), **1** for a refused sweep payload or a
// round failure, **0** on success.
func Main(ctx context.Context, argv []string, deps MainDeps) int {
	layer, err := ParseArgs(ctx, argv)
	if err != nil {
		_, _ = io.WriteString(deps.Stderr, err.Error())
		return 2
	}
	payload, readErr := io.ReadAll(deps.Stdin)
	if readErr != nil {
		_, _ = io.WriteString(deps.Stderr, "notify-gate: cannot read stdin: "+readErr.Error()+"\n")
		return 1
	}
	gates, parseErr := ParseGates(ctx, payload)
	if parseErr != nil {
		_, _ = io.WriteString(deps.Stderr, parseErr.Error()+"\n")
		return 1
	}

	path := deps.LedgerPath(layer)
	if path == "" {
		_, _ = io.WriteString(deps.Stderr, "notify-gate: cannot resolve the ledger path\n")
		return 1
	}
	lock, lockErr := deps.LockLedger(ctx, path)
	if lockErr != nil {
		_, _ = io.WriteString(deps.Stderr, "notify-gate: cannot lock the ledger: "+lockErr.Error()+"\n")
		return 1
	}
	defer func() { _ = lock.Close() }()

	ledger, loadErr := deps.LoadLedger(ctx, path)
	if loadErr != nil {
		_, _ = io.WriteString(deps.Stderr, "notify-gate: cannot read the ledger: "+loadErr.Error()+"\n")
		return 1
	}
	input, buildErr := deps.BuildInput(ctx, gates, ledger, layer)
	if buildErr != nil {
		_, _ = io.WriteString(deps.Stderr, buildErr.Error()+"\n")
		return 1
	}
	if _, runErr := deps.RunRound(ctx, input, deps.Stdout); runErr != nil {
		_, _ = io.WriteString(deps.Stderr, runErr.Error()+"\n")
		return 1
	}
	return 0
}
