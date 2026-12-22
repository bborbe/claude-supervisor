// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"context"
	"io"

	"github.com/bborbe/errors"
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
// ⚠️ **Only the stdin wait reacts to the context's cancellation.** The subcommand traps SIGINT
// and SIGTERM into ctx (`signal.NotifyContext`), so a signal must end a wait on an open stdin
// with a non-zero exit instead of hanging. Once the payload is read the rest of the command runs
// on `context.WithoutCancel(ctx)`: a signal arriving during the critical section must not kill an
// in-flight publish or lose the commit, because a gate published but not committed would be
// notified again on the next sweep.
//
// Exit codes: **2** for a bad argument (argparse's contract), **1** for a refused sweep payload or a
// round failure, **0** on success.
func Main(ctx context.Context, argv []string, deps MainDeps) int {
	layer, err := ParseArgs(ctx, argv)
	if err != nil {
		_, _ = io.WriteString(deps.Stderr, err.Error())
		return 2
	}
	payload, readErr := readStdin(ctx, deps.Stdin)
	if readErr != nil {
		_, _ = io.WriteString(deps.Stderr, readErr.Error()+"\n")
		return 1
	}
	roundCtx := context.WithoutCancel(ctx)
	gates, parseErr := ParseGates(roundCtx, payload)
	if parseErr != nil {
		_, _ = io.WriteString(deps.Stderr, parseErr.Error()+"\n")
		return 1
	}

	path := deps.LedgerPath(layer)
	if path == "" {
		_, _ = io.WriteString(deps.Stderr, "notify-gate: cannot resolve the ledger path\n")
		return 1
	}
	lock, lockErr := deps.LockLedger(roundCtx, path)
	if lockErr != nil {
		_, _ = io.WriteString(deps.Stderr, "notify-gate: cannot lock the ledger: "+lockErr.Error()+"\n")
		return 1
	}
	defer func() { _ = lock.Close() }()

	ledger, loadErr := deps.LoadLedger(roundCtx, path)
	if loadErr != nil {
		_, _ = io.WriteString(deps.Stderr, "notify-gate: cannot read the ledger: "+loadErr.Error()+"\n")
		return 1
	}
	input, buildErr := deps.BuildInput(roundCtx, gates, ledger, layer)
	if buildErr != nil {
		_, _ = io.WriteString(deps.Stderr, buildErr.Error()+"\n")
		return 1
	}
	if _, runErr := deps.RunRound(roundCtx, input, deps.Stdout); runErr != nil {
		_, _ = io.WriteString(deps.Stderr, runErr.Error()+"\n")
		return 1
	}
	return 0
}

// readStdin reads the sweep payload while observing ctx's cancellation.
//
// A blocking Read on an open stdin cannot be interrupted, so the read runs in a goroutine and
// the wait selects on ctx.Done(): a trapped SIGINT/SIGTERM cancels ctx and ends the wait with an
// error instead of hanging until stdin closes. The abandoned goroutine dies with the process.
func readStdin(ctx context.Context, stdin io.Reader) ([]byte, error) {
	type result struct {
		payload []byte
		err     error
	}
	read := make(chan result, 1)
	go func() {
		payload, err := io.ReadAll(stdin)
		read <- result{payload: payload, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, errors.Errorf(context.Background(), "notify-gate: interrupted while waiting on stdin")
	case r := <-read:
		if r.err != nil {
			return nil, errors.Wrapf(ctx, r.err, "notify-gate: cannot read stdin")
		}
		return r.payload, nil
	}
}
