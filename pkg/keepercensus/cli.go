// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package keepercensus

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// This file is slice 6 of the `keeper-census.py` → Go port: the CLI
// (`main`, `_main`) — `claude-wrapper keeper-census`. The parity rows in
// testdata/cli_golden.jsonl were captured from the Python by
// testdata/capture_cli.py before the port existed.
//
// Exit codes: 0 clean, 1 at least one row is unkept or double-kept, 2 refused.

// CLIDeps are the CLI's injectable probe seams. A nil field uses the real probe.
type CLIDeps struct {
	// ReadLive reads the session registry. nil uses ReadLive(DefaultDeps()).
	ReadLive func() (map[string]map[string]any, bool)
	// FleetSession reads the newest registered fleet manager's session id.
	FleetSession func() string
	// Cadence answers one subject's loop state.
	Cadence func(subject, branch, vault string) string
	// Notify posts one attention card and returns its item id or "".
	Notify func(dedupKey, payload string, options []string, context string) string
	// Now is the clock in epoch seconds. nil uses the wall clock.
	Now func() float64
	// EpisodesPath is the episode record path. "" uses EpisodesPath().
	EpisodesPath string
	// VaultAPI reads the page rows. nil uses the local vault-api index.
	VaultAPI VaultAPI
	// Vaults resolves --vault to its configured vault. nil uses the local
	// vault-api index's vault list.
	Vaults pkg.VaultLister
}

// DefaultCLIDeps wires the real probes.
func DefaultCLIDeps() CLIDeps {
	client := pkg.VaultAPIClientFromEnv(pkg.VaultAPIURL())
	return CLIDeps{
		VaultAPI: client,
		Vaults:   pkg.NewVaultAPILister(client),
		ReadLive: func() (map[string]map[string]any, bool) {
			return ReadLive(DefaultDeps())
		},
		FleetSession: func() string {
			return FleetSession(DefaultDeps())
		},
		Cadence: func(subject, branch, vault string) string {
			return Cadence(context.Background(), DefaultDeps(), subject, branch, vault)
		},
		Notify: func(dedupKey, payload string, options []string, context string) string {
			deps := DefaultDeps()
			bin := AttentionAskBin(deps.Getenv, deps.LookPath)
			return Notify(deps, bin, dedupKey, payload, options, context)
		},
		Now:          func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
		EpisodesPath: EpisodesPath(),
	}
}

func (d CLIDeps) withDefaults() CLIDeps {
	defaults := DefaultCLIDeps()
	if d.ReadLive == nil {
		d.ReadLive = defaults.ReadLive
	}
	if d.FleetSession == nil {
		d.FleetSession = defaults.FleetSession
	}
	if d.Cadence == nil {
		d.Cadence = defaults.Cadence
	}
	if d.Notify == nil {
		d.Notify = defaults.Notify
	}
	if d.Now == nil {
		d.Now = defaults.Now
	}
	if d.EpisodesPath == "" {
		d.EpisodesPath = EpisodesPath()
	}
	if d.VaultAPI == nil {
		d.VaultAPI = defaults.VaultAPI
	}
	if d.Vaults == nil {
		d.Vaults = defaults.Vaults
	}
	return d
}

const cliUsage = "usage: claude-wrapper keeper-census [-h] --vault VAULT [--no-card] [--leg-file LEG_FILE]\n" +
	"                      [--now NOW]\n"

const cliHelpText = cliUsage + `
The fleet round's keeper census: every live session has exactly one keeper.

options:
  -h, --help           show this help message and exit
  --vault VAULT        the vault ROOT path
  --no-card            print only — never post (the tests and a hand read use
                       this)
  --leg-file LEG_FILE  override the keeper-leg file (tests only)
  --now NOW            epoch seconds (tests only)
`

type cliOptions struct {
	vault    string
	vaultSet bool
	noCard   bool
	legFile  string
	now      float64
	nowSet   bool
}

func cliError(stderr io.Writer, message string) int {
	fmt.Fprint(stderr, cliUsage)
	fmt.Fprintf(stderr, "claude-wrapper keeper-census: error: %s\n", message)
	return 2
}

func parseCLIArgs(argv []string, stdout, stderr io.Writer) (cliOptions, int, bool) {
	opts := cliOptions{}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if arg == "-h" || arg == "--help" {
			fmt.Fprint(stdout, cliHelpText)
			return opts, 0, true
		}
		name, value, hasValue := splitCLIFlag(arg)
		switch name {
		case "--vault":
			if !hasValue {
				if index+1 >= len(argv) {
					return opts, cliError(stderr, "argument --vault: expected one argument"), true
				}
				index++
				value = argv[index]
			}
			opts.vault = value
			opts.vaultSet = true
		case "--leg-file":
			if !hasValue {
				if index+1 >= len(argv) {
					return opts, cliError(stderr, "argument --leg-file: expected one argument"), true
				}
				index++
				value = argv[index]
			}
			opts.legFile = value
		case "--now":
			if !hasValue {
				if index+1 >= len(argv) {
					return opts, cliError(stderr, "argument --now: expected one argument"), true
				}
				index++
				value = argv[index]
			}
			parsed, err := strconv.ParseFloat(value, 64)
			if err != nil {
				return opts, cliError(stderr,
					fmt.Sprintf("argument --now: invalid float value: '%s'", value)), true
			}
			opts.now = parsed
			opts.nowSet = true
		case "--no-card":
			if hasValue {
				return opts, cliError(stderr,
					fmt.Sprintf("argument --no-card: ignored explicit argument '%s'", value)), true
			}
			opts.noCard = true
		default:
			return opts, cliError(stderr, "unrecognized arguments: "+arg), true
		}
	}
	if !opts.vaultSet {
		return opts, cliError(stderr, "the following arguments are required: --vault"), true
	}
	return opts, 0, false
}

func splitCLIFlag(arg string) (name, value string, hasValue bool) {
	if strings.HasPrefix(arg, "--") {
		if before, after, found := strings.Cut(arg, "="); found {
			return before, after, true
		}
	}
	return arg, "", false
}

// Run is the `claude-wrapper keeper-census` CLI: the port of
// `keeper-census.py`'s `main()`/`_main()`. It returns the process exit code.
func Run(ctx context.Context, argv []string, stdout, stderr io.Writer, deps CLIDeps) int {
	deps = deps.withDefaults()
	opts, code, done := parseCLIArgs(argv, stdout, stderr)
	if done {
		return code
	}
	if !opts.noCard && deps.EpisodesPath == "" {
		fmt.Fprintln(stderr, "keeper-census: refused — the state root could not be resolved "+
			"(HOME unset), so the episode record has no path")
		return 2
	}
	now := deps.Now()
	if opts.nowSet {
		now = opts.now
	}
	if info, err := os.Stat(opts.vault); err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "keeper-census: refused — no vault at %s\n", opts.vault)
		return 2
	}
	live, ok := deps.ReadLive()
	if !ok {
		fmt.Fprintln(stderr, "keeper-census: refused — the session registry could not be read, "+
			"so the live fleet is unknown (never 0)")
		return 2
	}
	if len(PageDirs(opts.vault)) == 0 {
		// An unrecognised layout has no pages to join, so every live session would
		// read unrecorded — a false fleet produced by a wrong path.
		looked := make([]string, 0, 6)
		looked = append(looked, TopicDirs...)
		looked = append(looked, GoalDirs...)
		looked = append(looked, TaskDirs...)
		fmt.Fprintf(stderr, "keeper-census: refused — no topic, goal or task page directory under "+
			"%s (looked for %s); a vault this script cannot read must not read as a fleet with no pages\n",
			opts.vault, strings.Join(looked, ", "))
		return 2
	}
	scan, scanErr := Scan(ctx, opts.vault, deps.VaultAPI, deps.Vaults)
	if scanErr != nil {
		fmt.Fprintf(stderr, "keeper-census: refused — %v\n", scanErr)
		return 2
	}
	world := &World{
		Vault:          opts.vault,
		Live:           live,
		BySession:      scan.BySession,
		BySessionOrder: scan.BySessionOrder,
		ByName:         scan.ByName,
		GoalTopics:     scan.GoalTopics,
		Legs:           Legs(opts.legFile),
		Cadence:        deps.Cadence,
		Fleet:          deps.FleetSession(),
	}
	PrefetchOwners(world)
	rows, mismatches := Census(ctx, world)
	card := ""
	if !opts.noCard {
		card = RaiseCard(rows, now, deps.EpisodesPath, deps.Notify)
	}
	text, unkept, double := Render(rows, mismatches, len(live), world.Legs, opts.vault,
		card, GoalRungCannot(world))
	fmt.Fprintln(stdout, text)
	if unkept > 0 || double > 0 {
		return 1
	}
	return 0
}
