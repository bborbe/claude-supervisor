// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/managerrule"
	"github.com/bborbe/claude-supervisor/pkg/menuguard"
)

// `claude-wrapper manager-menu-guard` — the PreToolUse AskUserQuestion guard that denies
// a manager session's menu when an option offers a manager-owned action.
//
// With no arguments it is the hook (stdin payload, exit 0/2). The `--*` query forms expose
// the same predicate and manager rule to the remaining Python callers.

func init() {
	registerSubcommand("manager-menu-guard", runManagerMenuGuard)
}

func runManagerMenuGuard(argv []string) int {
	if len(argv) == 0 {
		deps := menuguard.EnvDeps(os.Stdin, os.Stderr, func() bool {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			return menuguard.StoreReachable(ctx, strings.TrimSpace(os.Getenv("ATTENTION_STORE_URL")))
		})
		return menuguard.Main(os.Stdin, os.Stderr, deps)
	}
	switch argv[0] {
	case "--check-labels":
		pageTitles := []string{}
		for _, arg := range argv[1:] {
			if arg == "--page-titles" {
				pageTitles = menuguard.VaultPageTitles()
			}
		}
		var labels []string
		if err := json.NewDecoder(os.Stdin).Decode(&labels); err != nil {
			fmt.Fprintf(os.Stderr, "manager-menu-guard: %v\n", err)
			return 2
		}
		return writeJSON(menuguard.CheckLabels(labels, pageTitles))
	case "--option-labels":
		var input any
		if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
			fmt.Fprintf(os.Stderr, "manager-menu-guard: %v\n", err)
			return 2
		}
		return writeJSON(menuguard.OptionLabels(input))
	case "--manager-arm":
		var entry map[string]any
		if err := json.NewDecoder(os.Stdin).Decode(&entry); err != nil {
			fmt.Fprintf(os.Stderr, "manager-menu-guard: %v\n", err)
			return 2
		}
		return writeJSON(menuguard.ManagerArmForEntry(entry))
	case "--is-manager":
		if len(argv) < 2 {
			fmt.Fprintln(os.Stderr, "usage: claude-wrapper manager-menu-guard --is-manager <session-id>")
			return 2
		}
		return writeJSON(menuguard.IsManager(argv[1]))
	case "--vault-page-names":
		return writeJSON(menuguard.VaultPageNames())
	case "--vault-page-titles":
		return writeJSON(menuguard.VaultPageTitles())
	case "--manager-verbs":
		return writeJSON(menuguard.ManagerVerbs)
	case "--registry-entry":
		if len(argv) < 2 {
			fmt.Fprintln(os.Stderr, "usage: claude-wrapper manager-menu-guard --registry-entry <session-id>")
			return 2
		}
		entry := managerrule.RegistryEntry(argv[1])
		if entry == nil {
			return writeJSON(nil)
		}
		return writeJSON(entry)
	case "--projects-dir":
		return writeJSON(managerrule.ProjectsDir())
	default:
		fmt.Fprintf(os.Stderr, "manager-menu-guard: unknown argument %q\n", argv[0])
		return 2
	}
}

func writeJSON(value any) int {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		fmt.Fprintf(os.Stderr, "manager-menu-guard: %v\n", err)
		return 2
	}
	return 0
}
