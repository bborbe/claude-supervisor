// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
)

// expired-defer is a one-shot read the fleet-sweep reader calls. It is a flag mode on
// the installed binary rather than a separate binary, so a command step names the binary
// it already has — the same shape `-crashed-managers-mode` takes.
//
// The mode is a pure read: it never builds the supervisor, binds no listener and writes
// no state.

// expiredDeferListFlag collects a repeatable string flag.
type expiredDeferListFlag []string

// String renders the collected values for the flag package's usage output.
func (f *expiredDeferListFlag) String() string { return fmt.Sprint(*f) }

// Set appends one value.
func (f *expiredDeferListFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

var (
	expiredDeferMode = flag.String("expired-defer-mode", "",
		"count tasks at in_progress with a lapsed defer_date and exit: text, json or check")
	expiredDeferToday = flag.String("expired-defer-today", "",
		"YYYY-MM-DD to treat as today (default: the local date)")
	expiredDeferRoots expiredDeferListFlag
)

func init() {
	flag.Var(&expiredDeferRoots, "expired-defer-root",
		"task root to scan; repeatable (default: the three vault task roots)")
}

// maybeRunExpiredDefer runs the one-shot scan and exits when its mode flag is set.
func maybeRunExpiredDefer(ctx context.Context) {
	if *expiredDeferMode == "" {
		return
	}
	os.Exit(runExpiredDeferMode(ctx))
}

// expiredDeferDefaultRoots are the three task roots the vault's regression metric names.
// `private-agent` keeps its tasks under `tasks/`; the two Obsidian vaults use the
// numbered `25 Tasks/`. They live here rather than in `pkg` so the library carries no
// home-directory path.
func expiredDeferDefaultRoots() []string {
	return []string{
		expandHome("~/Documents/Obsidian/private-personal/25 Tasks"),
		expandHome("~/Documents/Obsidian/private-agent/tasks"),
		expandHome("~/Documents/Obsidian/seibert-personal/25 Tasks"),
	}
}

func runExpiredDeferMode(ctx context.Context) int {
	mode := *expiredDeferMode
	if mode != "text" && mode != "json" && mode != "check" {
		fmt.Fprintf(os.Stderr, "unknown -expired-defer-mode %q (want text, json or check)\n", mode)
		return pkg.ExpiredDeferExitUsage
	}
	roots := expiredDeferRoots
	if len(roots) == 0 {
		roots = expiredDeferDefaultRoots()
	}
	client := pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)
	vaultLister := pkg.NewCachingVaultLister(pkg.NewVaultAPILister(client), pkg.VaultListCacheTTL)
	return pkg.RunExpiredDefer(ctx, pkg.ExpiredDeferConfig{
		Roots:       roots,
		Lister:      client,
		VaultLister: vaultLister,
		Today:       *expiredDeferToday,
		JSON:        mode == "json",
		Check:       mode == "check",
	}, os.Stdout, os.Stderr)
}
