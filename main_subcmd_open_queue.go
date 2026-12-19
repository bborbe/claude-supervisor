// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/openqueue"
)

// `claude-wrapper open-queue` — gate on the flag, rank the admitted queue, and
// select the rows a fleet round may open. It is the Go home of
// `scripts/open-queue.py`.
func init() {
	registerSubcommand("open-queue", func(argv []string) int {
		return openqueue.Main(argv, openQueueDeps())
	})
}

// openQueueDeps wires the entry point to the real machine.
func openQueueDeps() openqueue.MainDeps {
	return openqueue.MainDeps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Inputs: openqueue.Inputs{
			Approved:     openQueueApproved,
			Rows:         openQueueRows,
			VaultName:    openQueueVaultName,
			Capacity:     openQueueCapacity,
			Stopped:      openQueueStopped,
			DeclaredWait: openQueueDeclaredWait,
		},
	}
}

// openQueueVaultName resolves the configured vault whose root owns vaultRoot, so
// the rows read is keyed by the vault's configured name, never the directory
// basename.
func openQueueVaultName(ctx context.Context, vaultRoot string) (string, error) {
	client := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
	vault, err := pkg.VaultForPath(ctx, pkg.NewVaultAPILister(client), vaultRoot)
	if err != nil {
		return "", err
	}
	return vault.Name, nil
}

// openQueueRows reads one vault's typed vault-api rows for the collect: the task
// and goal rows, and each topic's declared members.
func openQueueRows(ctx context.Context, vault string) (openqueue.VaultRows, error) {
	client := pkg.VaultAPIClientFromEnv(*flaggedTickVaultAPIURL)
	rows := openqueue.VaultRows{}
	tasks, err := client.ListVaultFields(ctx, "task", vault, []string{
		"vault", "path", "title", "status", "phase", "phase_raw", "phase_set",
		"flag", "flag_set_by", "flag_set_at", "stopped", "stop_date",
		"approved_at", "defer_date", "defer_date_raw", "defer_date_invalid",
		"blocked_by", "blocked_by_scalar", "blocked_by_raw", "goals", "managed_by",
		"claude_session_id", "metrics_sessions", "priority", "priority_set",
	})
	if err != nil {
		return rows, err
	}
	rows.Tasks = tasks
	goals, err := client.ListVaultFields(ctx, "goal", vault, nil)
	if err != nil {
		return rows, err
	}
	rows.Goals = goals
	topics, err := client.ListVaultFields(ctx, "topic", vault, nil)
	if err != nil {
		return rows, err
	}
	for _, topic := range topics {
		page, pageErr := client.Page(ctx, "topic", topic.ID, vault)
		if pageErr != nil {
			return rows, pageErr
		}
		rows.Topics = append(rows.Topics, openqueue.TopicMembers{
			Title: topic.Title, Members: page.Members,
		})
	}
	return rows, nil
}
