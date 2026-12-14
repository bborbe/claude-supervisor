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

// unclaimable-tasks is a one-shot read the fleet-sweep reader calls. It is a flag mode
// on the installed binary rather than a separate binary, so a command step names the
// binary it already has — the same shape `-crashed-managers-mode` takes.
//
// The mode is a pure read: it never builds the supervisor, binds no listener and writes
// no state.

// unclaimableTasksListFlag collects a repeatable string flag.
type unclaimableTasksListFlag []string

// String renders the collected values for the flag package's usage output.
func (f *unclaimableTasksListFlag) String() string { return fmt.Sprint(*f) }

// Set appends one value.
func (f *unclaimableTasksListFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

var (
	unclaimableTasksMode = flag.String("unclaimable-tasks-mode", "",
		"render the digest's unclaimable: section and exit: text or json")
	unclaimableTasksSince = flag.String("unclaimable-tasks-since", pkg.UnclaimableDefaultSince,
		"earliest window date counted as recent")
	unclaimableTasksLimit = flag.Int("unclaimable-tasks-limit", 10,
		"max recent rows to print")
	unclaimableTasksRoots unclaimableTasksListFlag
)

func init() {
	flag.Var(&unclaimableTasksRoots, "unclaimable-tasks-root",
		"directory to scan instead of the configured vaults; repeatable")
}

// maybeRunUnclaimableTasks runs the one-shot render and exits when its mode flag is set.
func maybeRunUnclaimableTasks(ctx context.Context) {
	if *unclaimableTasksMode == "" {
		return
	}
	os.Exit(runUnclaimableTasksMode(ctx))
}

func runUnclaimableTasksMode(ctx context.Context) int {
	mode := *unclaimableTasksMode
	if mode != "text" && mode != "json" {
		fmt.Fprintf(os.Stderr, "unknown -unclaimable-tasks-mode %q (want text or json)\n", mode)
		return pkg.UnclaimableExitUsage
	}
	client := pkg.VaultAPIClientFromEnv(pkg.DefaultVaultAPIURL)
	vaultLister := pkg.NewCachingVaultLister(pkg.NewVaultAPILister(client), pkg.VaultListCacheTTL)
	return pkg.RunUnclaimableTasks(ctx, pkg.UnclaimableConfig{
		Since:       *unclaimableTasksSince,
		Limit:       *unclaimableTasksLimit,
		Roots:       unclaimableTasksRoots,
		Lister:      client,
		VaultLister: vaultLister,
		JSON:        mode == "json",
	}, os.Stdout, os.Stderr)
}
