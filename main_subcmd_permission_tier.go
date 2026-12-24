// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/permissiontier"
)

// `claude-wrapper permission-tier` — the ONE classifier for a parked tool call. A port of
// `scripts/permission-tier.py`, with the same arguments, stdout and exit codes.
//
// Registered through the shared dispatcher in `main_subcommands.go`.

// init registers the helper with the subcommand dispatcher.
func init() {
	registerSubcommand("permission-tier", func(argv []string) int {
		return runPermissionTier(argv, os.Stdin, os.Stdout, os.Stderr)
	})
}

// runPermissionTier is the Python's `main(argv)`.
func runPermissionTier(argv []string, stdin io.Reader, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("permission-tier", flag.ContinueOnError)
	flags.SetOutput(errOut)
	tool := flags.String("tool", "", "")
	input := flags.String("input", "", "Bash command text, or a JSON object for other tools")
	payload := flags.String("payload", "", "an attention-card payload, `Tool: text`; `-` reads it from stdin")
	payloadFull := flags.Bool("payload-full", false,
		"the --payload value is the full text, not cut at the store cap; requires --payload - (stdin)")
	runnerConfigClean := flags.Bool("runner-config-clean", false,
		"the caller checked the runner config is unmodified (confined test entries)")
	if err := flags.Parse(argv); err != nil {
		return 2
	}
	if *payloadFull && (!flagWasSet(flags, "payload") || *payload != "-") {
		// A full payload can be up to the producer's 4,000-rune detail; only the stdin
		// form is accepted so it never appears in argv or the process list.
		fmt.Fprintln(errOut, "permission-tier: --payload-full requires --payload - (stdin)")
		flags.Usage()
		return 2
	}

	context := permissiontier.Context{RunnerConfigClean: *runnerConfigClean}
	entries := loadPermissionTierAllowlist()
	var verdict permissiontier.Verdict
	switch {
	case flagWasSet(flags, "payload"):
		payloadText := *payload
		if payloadText == "-" {
			raw, err := io.ReadAll(stdin)
			if err != nil {
				fmt.Fprintln(errOut, err)
				return 1
			}
			payloadText = string(raw)
		}
		verdict = permissiontier.TierForPayload(payloadText, entries, !*payloadFull)
	case *tool != "":
		command := *input
		if command == "-" {
			// The wrapper sends large inputs on stdin, where argv would hit E2BIG.
			raw, err := io.ReadAll(stdin)
			if err != nil {
				fmt.Fprintln(errOut, err)
				return 1
			}
			command = string(raw)
		}
		var inputMap map[string]any
		if *tool == "Bash" {
			inputMap = map[string]any{"command": command}
		} else {
			jsonText := command
			if jsonText == "" {
				jsonText = "{}"
			}
			if err := json.Unmarshal([]byte(jsonText), &inputMap); err != nil {
				inputMap = map[string]any{"file_path": command}
			}
		}
		verdict = permissiontier.TierFor(*tool, inputMap, entries, context)
	default:
		fmt.Fprintln(errOut, "permission-tier: pass --payload, or --tool with --input")
		flags.Usage()
		return 2
	}
	fmt.Fprintln(out, pythonVerdictJSON(verdict))
	return 0
}

// flagWasSet reports whether a flag was named on the command line.
func flagWasSet(flags *flag.FlagSet, name string) bool {
	found := false
	flags.Visit(func(visited *flag.Flag) {
		if visited.Name == name {
			found = true
		}
	})
	return found
}

// loadPermissionTierAllowlist reads `server/manager-allowlist.json`, fail-closed: a missing or
// malformed file yields no entries, so nothing is `allowlist`.
func loadPermissionTierAllowlist() []permissiontier.AllowlistEntry {
	for _, candidate := range permissionTierAllowlistCandidates() {
		raw, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		var document struct {
			Entries []permissiontier.AllowlistEntry `json:"entries"`
		}
		if err := json.Unmarshal(raw, &document); err != nil {
			return nil
		}
		return document.Entries
	}
	return nil
}

// permissionTierAllowlistCandidates is the plugin root candidates, in order: the env override,
// the binary's own directory, the repo root beside a test binary, the marketplace checkout, and
// the working directory (the repo root when `make test` runs the suite).
func permissionTierAllowlistCandidates() []string {
	candidates := make([]string, 0, 5)
	if root := os.Getenv("CLAUDE_PLUGIN_ROOT"); root != "" {
		candidates = append(candidates, filepath.Join(root, "server", "manager-allowlist.json"))
	}
	if executable, err := os.Executable(); err == nil {
		binDir := filepath.Dir(executable)
		candidates = append(candidates,
			filepath.Join(binDir, "server", "manager-allowlist.json"),
			filepath.Join(binDir, "..", "server", "manager-allowlist.json"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".claude", "plugins", "marketplaces",
			"claude-supervisor", "server", "manager-allowlist.json"))
	}
	candidates = append(candidates, filepath.Join("server", "manager-allowlist.json"))
	return candidates
}

// pythonVerdictJSON renders the verdict the way `json.dumps` does: key order tier, form,
// reason; `", "` and `": "` separators; `null` for an absent form.
func pythonVerdictJSON(verdict permissiontier.Verdict) string {
	form := "null"
	if verdict.Form != nil {
		form = pythonJSONString(*verdict.Form)
	}
	return `{"tier": ` + pythonJSONString(verdict.Tier) +
		`, "form": ` + form +
		`, "reason": ` + pythonJSONString(verdict.Reason) + `}`
}

// pythonJSONString renders a string the way `json.dumps` does with ensure_ascii=True.
func pythonJSONString(value string) string {
	var builder strings.Builder
	builder.WriteByte('"')
	for _, ch := range value {
		switch ch {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		default:
			switch {
			case ch < 0x20 || ch > 0x7e:
				if ch > 0xffff {
					// Python emits a surrogate pair for a non-BMP rune.
					high := 0xd800 + ((ch - 0x10000) >> 10)
					low := 0xdc00 + ((ch - 0x10000) & 0x3ff)
					fmt.Fprintf(&builder, `\u%04x\u%04x`, high, low)
				} else {
					fmt.Fprintf(&builder, `\u%04x`, ch)
				}
			default:
				builder.WriteRune(ch)
			}
		}
	}
	builder.WriteByte('"')
	return builder.String()
}
