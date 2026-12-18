// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package managerfor answers which live manager owns a goal — the CLI the
// approval gate calls. It is the Go home of `scripts/manager-for.py`.
//
// One rule, not a second matcher: it delegates to `fleetboard.ManagerForGoal`,
// which reads `BuildGrouping` + `manager_subject`. The approval gate and the
// board's `manager:` column therefore cannot disagree.
//
// Exit codes are a contract:
//
//	0  the query ran; stdout carries the manager (or `null` / `no manager`)
//	2  the fleet could not be read, or the vault path is not a directory — the
//	   answer is UNKNOWN and a caller must never read it as "no manager"
package managerfor

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/fleetboard"
	"github.com/bborbe/claude-supervisor/pkg/sessionidentity"
)

// Deps are the entry point's seams.
type Deps struct {
	Stdout  io.Writer
	Stderr  io.Writer
	Context context.Context
	// IsDir reports whether the vault path is a directory.
	IsDir func(path string) bool
	// LiveRegistry returns the live sessions in the shape BuildGrouping reads,
	// or ok=false when the liveness read failed (never an empty fleet).
	LiveRegistry func(ctx context.Context, registryDir string) (fleetboard.Registry, bool)
	// VaultIndex scopes the index to the given vault roots.
	VaultIndex func(ctx context.Context, roots []string) *fleetboard.VaultIndex
	// Colours returns the colour census, session id -> colour.
	Colours func(ctx context.Context) map[string]string
	// LoopSlugs returns the subjects whose manager loop left a record.
	LoopSlugs func() map[string]bool
}

// DefaultDeps wires the entry point to the real machine.
func DefaultDeps() Deps {
	return Deps{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		IsDir: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.IsDir()
		},
		LiveRegistry: LiveRegistry,
		VaultIndex: func(ctx context.Context, roots []string) *fleetboard.VaultIndex {
			return fleetboard.VaultIndexFromLiveVaultAPI(ctx, roots)
		},
		Colours:      fleetboard.ColourCensus,
		LoopSlugs: func() map[string]bool {
			return fleetboard.LoopSlugs(fleetboard.SweepGateDir())
		},
	}
}

// LiveRegistry builds the live-session registry from the session-identity
// registry, which is the registry half of the liveness read manager-for used.
//
// A record whose identity is known dead is dropped; a record whose identity is
// unknown (Alive nil: pid occupied, no usable procStart) is kept, exactly as the
// liveness list keeps every entry not marked `alive: false`. An unreadable
// registry is ok=false — the two-state answer the caller refuses on, never an
// empty fleet.
func LiveRegistry(ctx context.Context, registryDir string) (fleetboard.Registry, bool) {
	entries, ok := sessionidentity.NewRegistry(registryDir).ReadContext(ctx)
	if !ok {
		return nil, false
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, false
	}
	out := make(fleetboard.Registry, len(entries))
	for sid, entry := range entries {
		if ctx != nil && ctx.Err() != nil {
			return nil, false
		}
		if entry.Alive != nil && !*entry.Alive {
			continue
		}
		out[sid] = fleetboard.RegistryEntry{
			Status: entry.Status,
			Name:   entry.Name,
			Cwd:    entry.CWD,
		}
	}
	return out, true
}

// options are the parsed flags.
type options struct {
	goal        string
	vault       string
	haveGoal    bool
	haveVault   bool
	asJSON      bool
	registryDir string
}

// Main is the Python's `main(argv)`: `manager-for --goal ... --vault ...`.
func Main(argv []string, deps Deps) int {
	stdout := deps.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	stderr := deps.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	opts, code, done := parseArgs(argv, stdout, stderr)
	if done {
		return code
	}
	if !deps.IsDir(opts.vault) {
		fmt.Fprintf(stderr, "manager-for: vault not found: %s\n", opts.vault)
		return 2
	}
	ctx := deps.Context
	if ctx == nil {
		fmt.Fprintln(stderr, "manager-for: missing context")
		return 2
	}
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "manager-for: timed out")
		return 2
	}
	registry, ok := deps.LiveRegistry(ctx, opts.registryDir)
	if !ok {
		fmt.Fprintln(stderr, "manager-for: live session read failed")
		return 2
	}
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "manager-for: timed out")
		return 2
	}
	index := deps.VaultIndex(ctx, []string{opts.vault})
	if index == nil || ctx.Err() != nil {
		fmt.Fprintln(stderr, "manager-for: timed out")
		return 2
	}
	colours := deps.Colours(ctx)
	slugs := deps.LoopSlugs()
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "manager-for: timed out")
		return 2
	}
	name, source := fleetboard.ManagerForGoal(
		opts.goal,
		index,
		registry,
		colours,
		slugs,
		map[string][]string{},
	)
	if opts.asJSON {
		fmt.Fprintf(
			stdout,
			"{\"goal\": %s, \"manager\": %s, \"source\": %s}\n",
			jsonValue(opts.goal),
			jsonOptional(name),
			jsonOptional(source),
		)
		return 0
	}
	if name != "" {
		fmt.Fprintln(stdout, name)
	} else {
		fmt.Fprintln(stdout, "no manager")
	}
	return 0
}

// jsonValue renders one string as JSON the way Python's json.dumps does:
// ensure_ascii=True escapes every non-ASCII rune, and HTML characters stay raw.
func jsonValue(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r > 0x7e {
				if r > 0xffff {
					r -= 0x10000
					hi := 0xd800 + (r >> 10)
					lo := 0xdc00 + (r & 0x3ff)
					fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
				} else {
					fmt.Fprintf(&b, `\u%04x`, r)
				}
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// jsonOptional renders a string as JSON, or null when empty.
func jsonOptional(value string) string {
	if value == "" {
		return "null"
	}
	return jsonValue(value)
}

// parseArgs parses the argparse-shaped flags, matching its exit-2 refusals.
func parseArgs(argv []string, stdout, stderr io.Writer) (options, int, bool) {
	var opts options
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		switch {
		case arg == "-h" || arg == "--help":
			printHelp(stdout)
			return opts, 0, true
		case arg == "--json":
			opts.asJSON = true
		case strings.HasPrefix(arg, "--json="):
			fmt.Fprintf(stderr, "manager-for.py: error: argument --json: ignored explicit argument %q\n",
				strings.TrimPrefix(arg, "--json="))
			return opts, 2, true
		default:
			next, handled, code := parseValueFlag(argv, index, arg, &opts, stderr)
			if handled {
				if code >= 0 {
					return opts, code, true
				}
				index = next
				continue
			}
			fmt.Fprintf(stderr, "manager-for.py: error: unrecognized arguments: %s\n", arg)
			return opts, 2, true
		}
	}
	missing := []string{}
	if !opts.haveGoal {
		missing = append(missing, "--goal")
	}
	if !opts.haveVault {
		missing = append(missing, "--vault")
	}
	if len(missing) > 0 {
		fmt.Fprintf(stderr,
			"manager-for.py: error: the following arguments are required: %s\n",
			strings.Join(missing, ", "))
		return opts, 2, true
	}
	return opts, 0, false
}

// parseValueFlag handles the flags that take one value.
func parseValueFlag(
	argv []string, index int, arg string, opts *options, stderr io.Writer,
) (int, bool, int) {
	for _, name := range []string{"--goal", "--vault", "--registry-dir"} {
		if arg != name && !strings.HasPrefix(arg, name+"=") {
			continue
		}
		value, next, ok := flagValue(argv, index, name)
		if !ok {
			fmt.Fprintf(stderr, "manager-for.py: error: argument %s: expected one argument\n", name)
			return index, true, 2
		}
		switch name {
		case "--goal":
			opts.goal, opts.haveGoal = value, true
		case "--vault":
			opts.vault, opts.haveVault = value, true
		case "--registry-dir":
			opts.registryDir = value
		}
		return next, true, -1
	}
	return index, false, -1
}

// flagValue returns the value for one flag and the index of that value.
func flagValue(argv []string, index int, name string) (string, int, bool) {
	arg := argv[index]
	if strings.HasPrefix(arg, name+"=") {
		return strings.TrimPrefix(arg, name+"="), index, true
	}
	if index+1 >= len(argv) {
		return "", index, false
	}
	return argv[index+1], index + 1, true
}

// printHelp writes the argparse-style usage line and options.
func printHelp(stdout io.Writer) {
	fmt.Fprintln(stdout, "usage: manager-for.py [-h] --goal GOAL --vault VAULT [--json]")
	fmt.Fprintln(stdout, "                         [--registry-dir REGISTRY_DIR]")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Which live manager owns a goal — the CLI the approval gate calls.")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "options:")
	fmt.Fprintln(stdout, "  -h, --help            show this help message and exit")
	fmt.Fprintln(stdout, "  --goal GOAL           goal title, without the wikilink brackets")
	fmt.Fprintln(stdout, "  --vault VAULT         absolute vault path to scope the index to")
	fmt.Fprintln(stdout, "  --json                emit one JSON object")
	fmt.Fprintln(stdout, "  --registry-dir REGISTRY_DIR")
	fmt.Fprintln(stdout, "                        override the session registry path")
}
