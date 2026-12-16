// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package proposemanagers proposes a manager for a goal that holds approved work
// and no live manager. It is the Go home of `scripts/propose-managers.py`.
//
// Walk the task files, group the approved non-terminal ones by their `goals:`,
// drop the goals that already have a live manager, and emit one attention-board
// card per remaining goal — an ASK, never a spawn.
//
// Exit codes:
//
//	0  one or more cards emitted (or, without --post, would be); --compare: every
//	   candidate suppressed
//	3  nothing to do — no qualifying goal, or no free slot; --compare: no snapshot
//	   is recorded for at least one candidate
//	10 --compare only: at least one candidate's ask CHANGED and must re-post
//	2  REFUSED — the cap, the live-manager count, a tasks dir or the dedup keys
//	   could not be resolved. Never read as 3.
package proposemanagers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// Cap is the resolved manager cap pair.
type Cap struct {
	Soft       *int
	Hard       *int
	Source     string
	HardSource string
}

// Inputs are the injectable readers and seams.
type Inputs struct {
	// ResolveCap returns the manager cap pair, or ok=false when unreadable.
	ResolveCap func() (*Cap, bool)
	// LiveManagers returns one board read's labels and registrations, or
	// ok=false when the board could not be read.
	LiveManagers func() (*LiveManagers, bool)
	// Vaults returns every configured vault that declares a tasks_dir, or
	// ok=false when vault-cli could not be read.
	Vaults func() ([]Vault, bool)
	// Post posts one card and returns its item id, or ok=false on failure.
	Post func(card Card) (string, bool)
	// LivenessOk reports whether the subject's manager loop on branch is held.
	LivenessOk func(subject, branch string) bool
	// StateDir overrides the declined-ask state directory. "" is the default.
	StateDir string
	// WorkerManagerDir is the registration directory. "" resolves from the env.
	WorkerManagerDir string
	// Now is the clock used for posted_at when --now is absent.
	Now func() time.Time
}

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stdout  io.Writer
	Stderr  io.Writer
	Context context.Context
	Inputs  Inputs
}

// options are the parsed flags.
type options struct {
	tasksDirs []string
	post      bool
	compare   bool
	clear     bool
	asJSON    bool
	goal      *string
	threshold int
	stateDir  *string
	now       *string
}

// Main runs propose-managers.
func Main(argv []string, deps MainDeps) int {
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

	stateDir := deps.Inputs.stateDir()
	if opts.stateDir != nil && *opts.stateDir != "" {
		stateDir = *opts.stateDir
	}

	if opts.clear {
		if opts.goal == nil || *opts.goal == "" {
			fmt.Fprintln(stderr, "UNKNOWN — --clear needs --goal")
			return 2
		}
		removed := ClearState(stateDir, *opts.goal)
		if removed {
			fmt.Fprintf(stdout, "cleared %s\n", *opts.goal)
		} else {
			fmt.Fprintf(stdout, "no state for %s\n", *opts.goal)
		}
		return 0
	}

	if opts.post && opts.asJSON {
		fmt.Fprintln(stderr,
			"UNKNOWN — --json implies a dry run and cannot be combined with --post")
		return 2
	}
	if opts.post && opts.compare {
		fmt.Fprintln(stderr,
			"UNKNOWN — --compare posts nothing and cannot be combined with --post")
		return 2
	}

	var roots []Vault
	var rootsOK bool
	if len(opts.tasksDirs) > 0 {
		roots = RootsFromArgs(opts.tasksDirs, stderr)
		rootsOK = roots != nil
	} else {
		roots, rootsOK = deps.Inputs.vaults()
	}
	if !rootsOK {
		return 2
	}
	if len(roots) == 0 {
		fmt.Fprintln(stderr, "UNKNOWN — no vault declares a tasks_dir")
		return 2
	}

	resolved, ok := deps.Inputs.resolveCap()
	if !ok || resolved == nil {
		return 2
	}
	soft, hard, hardSource := resolved.Soft, resolved.Hard, resolved.HardSource

	live, ok := deps.Inputs.liveManagers()
	if !ok || live == nil {
		fmt.Fprintln(stderr,
			"UNKNOWN — the live-manager count could not be taken (fleet-board.py --json)")
		return 2
	}
	labels, registrations := live.Labels, live.Registrations
	count := len(labels)

	var free *int
	if hard != nil {
		value := *hard - count
		if value < 0 {
			value = 0
		}
		free = &value
	}

	topics := map[string]map[string]bool{}
	for _, root := range roots {
		for goal, names := range TopicsByGoal(root) {
			if topics[goal] == nil {
				topics[goal] = map[string]bool{}
			}
			for name := range names {
				topics[goal][name] = true
			}
		}
	}

	candidates := Qualify(
		Scan(roots), labels, topics, opts.threshold, registrations, deps.Inputs.LivenessOk,
	)
	collisions := KeyCollisions(candidates)
	if len(collisions) > 0 {
		keys := make([]string, 0, len(collisions))
		for key := range collisions {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			goals := append([]string{}, collisions[key]...)
			sort.Strings(goals)
			fmt.Fprintf(stderr,
				"UNKNOWN — dedup key %s is shared by %d goals (%s); the key carries no vault, so one card would be silently swallowed\n",
				key, len(goals), strings.Join(goals, ", "))
		}
		return 2
	}

	cards := CapCards(candidates, free)

	if opts.compare {
		return runCompare(cards, stateDir, stdout, stderr)
	}

	if opts.asJSON {
		return writeJSON(stdout, stderr, candidates, cards, free, resolved, count, stateDir)
	}

	hardText := "unlimited"
	if hard != nil {
		hardText = strconv.Itoa(*hard)
	}
	softText := "unlimited"
	if soft != nil {
		softText = strconv.Itoa(*soft)
	}
	fmt.Fprintf(stdout, "managers: %d live / %s hard cap (soft %s, source: %s)\n",
		count, hardText, softText, hardSource)
	fmt.Fprintf(stdout, "qualifying goals: %d · free slots: %s\n",
		len(candidates), limitText(free))

	if len(cards) == 0 {
		reason := "no free slot"
		if len(candidates) > 0 && free != nil && *free == 0 {
			reason = "at the manager cap"
		} else if len(candidates) == 0 {
			reason = "no qualifying goal"
		}
		fmt.Fprintf(stdout, "no card — %s\n", reason)
		return 3
	}

	for _, candidate := range cards {
		fmt.Fprintf(stdout, "  card: %s — %s (%s, %d approved)\n",
			CardKey(candidate), candidate.Goal, candidate.Vault, candidate.Approved)
	}

	if !opts.post {
		fmt.Fprintln(stdout, "(dry run — pass --post to put these on the board)")
		return 0
	}

	now := ""
	if opts.now != nil {
		now = *opts.now
	}
	return runPost(cards, free, hard, now, stateDir, deps.Inputs, stdout, stderr)
}

// runCompare prints one verdict per candidate and posts nothing.
func runCompare(cards []Candidate, stateDir string, stdout, stderr io.Writer) int {
	if len(cards) == 0 {
		fmt.Fprintln(stdout, "compare: no qualifying goal — nothing to compare")
		return 3
	}
	repost := 0
	nostate := 0
	refused := 0
	for _, candidate := range cards {
		token, reason, _ := Compare(stateDir, candidate)
		switch token {
		case "refused":
			fmt.Fprintf(stderr, "compare: %s — REFUSED: %s\n", candidate.Goal, reason)
			refused++
		case "nostate":
			fmt.Fprintf(stdout, "compare: %s — NOSTATE: %s\n", candidate.Goal, reason)
			nostate++
		case "repost":
			fmt.Fprintf(stdout, "compare: %s — REPOST: %s\n", candidate.Goal, reason)
			repost++
		default:
			fmt.Fprintf(stdout, "compare: %s — SUPPRESS: %s\n", candidate.Goal, reason)
		}
	}
	if refused > 0 {
		return 2
	}
	if nostate > 0 {
		return 3
	}
	if repost > 0 {
		return 10
	}
	return 0
}

// runPost compares first, then posts what changed — and records the ask posted.
func runPost(
	cards []Candidate,
	free, capLimit *int,
	now, stateDir string,
	inputs Inputs,
	stdout, stderr io.Writer,
) int {
	posted := 0
	suppressed := 0
	failed := 0
	for _, candidate := range cards {
		token, reason, _ := Compare(stateDir, candidate)
		if token == "refused" {
			fmt.Fprintf(stderr, "  ❌ %s: %s\n", candidate.Goal, reason)
			failed++
			continue
		}
		if token == "suppress" {
			fmt.Fprintf(stdout, "  SUPPRESS: %s\n", reason)
			suppressed++
			continue
		}
		card := CardFor(candidate, free, capLimit)
		if token == "repost" {
			fmt.Fprintf(stdout, "  REPOST: %s\n", reason)
			card.Context = card.Context + " · reposted: " + reason
		}
		item := ""
		if inputs.Post != nil {
			item, _ = inputs.Post(card)
		}
		if item != "" {
			_, _ = WriteState(stateDir, candidate, item, now)
			posted++
			fmt.Fprintf(stdout, "  posted: %s\n", item)
		} else {
			failed++
		}
	}
	if failed > 0 {
		return 2
	}
	if posted > 0 || suppressed > 0 {
		return 0
	}
	return 3
}

// compareEntry is one `--json` compare row.
type compareEntry struct {
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
	ItemID  any    `json:"item_id"`
}

// jsonCap is the `--json` cap block.
type jsonCap struct {
	Soft       *int   `json:"soft"`
	Hard       *int   `json:"hard"`
	Source     string `json:"source"`
	HardSource string `json:"hardSource"`
}

// jsonOutput is the `--json` envelope.
type jsonOutput struct {
	Cap          jsonCap        `json:"cap"`
	LiveManagers int            `json:"liveManagers"`
	Free         *int           `json:"free"`
	Qualifying   []Candidate    `json:"qualifying"`
	Cards        []Card         `json:"cards"`
	Compare      []compareEntry `json:"compare"`
}

// writeJSON emits the payload as Python's `json.dumps(..., indent=2)` does.
func writeJSON(
	stdout, stderr io.Writer,
	candidates, cards []Candidate,
	free *int,
	resolved *Cap,
	count int,
	stateDir string,
) int {
	compare := make([]compareEntry, 0, len(cards))
	cardList := make([]Card, 0, len(cards))
	for _, candidate := range cards {
		token, reason, itemID := Compare(stateDir, candidate)
		compare = append(compare, compareEntry{Verdict: token, Reason: reason, ItemID: itemID})
		cardList = append(cardList, CardFor(candidate, free, resolved.Hard))
	}
	payload := jsonOutput{
		Cap: jsonCap{
			Soft:       resolved.Soft,
			Hard:       resolved.Hard,
			Source:     resolved.Source,
			HardSource: resolved.HardSource,
		},
		LiveManagers: count,
		Free:         free,
		Qualifying:   candidates,
		Cards:        cardList,
		Compare:      compare,
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		fmt.Fprintf(stderr, "propose-managers: %v\n", err)
		return 1
	}
	if _, err := stdout.Write(escapeNonASCII(buffer.Bytes())); err != nil {
		fmt.Fprintf(stderr, "propose-managers: %v\n", err)
		return 1
	}
	if len(cards) > 0 {
		return 0
	}
	return 3
}

// escapeNonASCII rewrites every rune outside printable ASCII as Python's
// `ensure_ascii=True` does.
func escapeNonASCII(in []byte) []byte {
	var out strings.Builder
	out.Grow(len(in))
	for _, r := range string(in) {
		if r < 0x7F {
			out.WriteRune(r)
			continue
		}
		if r > 0xFFFF {
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, hi, lo)
			continue
		}
		fmt.Fprintf(&out, `\u%04x`, r)
	}
	return []byte(out.String())
}

// parseArgs mirrors the Python argparse surface.
func parseArgs(argv []string, stdout, stderr io.Writer) (options, int, bool) {
	opts := options{threshold: GoalThreshold}
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		switch {
		case arg == "-h" || arg == "--help":
			printHelp(stdout)
			return opts, 0, true
		case arg == "--post":
			opts.post = true
			continue
		case arg == "--compare":
			opts.compare = true
			continue
		case arg == "--clear":
			opts.clear = true
			continue
		case arg == "--json":
			opts.asJSON = true
			continue
		}
		if strings.HasPrefix(arg, "--post=") {
			return opts, argparseFail(stderr, fmt.Sprintf(
				"argument --post: ignored explicit argument %s",
				PyRepr(strings.TrimPrefix(arg, "--post=")))), true
		}
		if strings.HasPrefix(arg, "--compare=") {
			return opts, argparseFail(stderr, fmt.Sprintf(
				"argument --compare: ignored explicit argument %s",
				PyRepr(strings.TrimPrefix(arg, "--compare=")))), true
		}
		if strings.HasPrefix(arg, "--clear=") {
			return opts, argparseFail(stderr, fmt.Sprintf(
				"argument --clear: ignored explicit argument %s",
				PyRepr(strings.TrimPrefix(arg, "--clear=")))), true
		}
		if strings.HasPrefix(arg, "--json=") {
			return opts, argparseFail(stderr, fmt.Sprintf(
				"argument --json: ignored explicit argument %s",
				PyRepr(strings.TrimPrefix(arg, "--json=")))), true
		}
		matched := false
		for _, name := range []string{"--tasks-dir", "--goal", "--threshold", "--state-dir", "--now"} {
			if arg != name && !strings.HasPrefix(arg, name+"=") {
				continue
			}
			matched = true
			value, next, ok := flagValue(argv, index, name)
			if !ok {
				return opts, argparseFail(stderr,
					fmt.Sprintf("argument %s: expected one argument", name)), true
			}
			index = next
			switch name {
			case "--tasks-dir":
				opts.tasksDirs = append(opts.tasksDirs, value)
			case "--goal":
				opts.goal = &value
			case "--threshold":
				parsed, err := strconv.Atoi(strings.TrimSpace(value))
				if err != nil {
					return opts, argparseFail(stderr, fmt.Sprintf(
						"argument --threshold: invalid int value: %s", PyRepr(value))), true
				}
				opts.threshold = parsed
			case "--state-dir":
				opts.stateDir = &value
			case "--now":
				opts.now = &value
			}
			break
		}
		if matched {
			continue
		}
		return opts, argparseFail(stderr, "unrecognized arguments: "+arg), true
	}
	return opts, 0, false
}

// argparseFail prints the usage line and the error, returning 2.
func argparseFail(stderr io.Writer, message string) int {
	fmt.Fprintln(stderr,
		"usage: propose-managers.py [-h] [--tasks-dir TASKS_DIR] [--post] [--compare]\n"+
			"                           [--clear] [--goal GOAL] [--json]\n"+
			"                           [--threshold THRESHOLD] [--state-dir STATE_DIR]\n"+
			"                           [--now NOW]")
	fmt.Fprintf(stderr, "propose-managers.py: error: %s\n", message)
	return 2
}

// flagValue returns the value for one flag and the index of that value.
func flagValue(argv []string, index int, name string) (string, int, bool) {
	arg := argv[index]
	if strings.HasPrefix(arg, name+"=") {
		return strings.TrimPrefix(arg, name+"="), index, true
	}
	if index+1 >= len(argv) ||
		(strings.HasPrefix(argv[index+1], "-") && !looksNumeric(argv[index+1])) {
		return "", index, false
	}
	return argv[index+1], index + 1, true
}

// looksNumeric reports whether text parses as a number.
func looksNumeric(text string) bool {
	_, err := strconv.ParseFloat(text, 64)
	return err == nil
}

// printHelp writes the argparse-style help text.
func printHelp(stdout io.Writer) {
	fmt.Fprintln(stdout,
		"usage: propose-managers.py [-h] [--tasks-dir TASKS_DIR] [--post] [--compare]\n"+
			"                           [--clear] [--goal GOAL] [--json]\n"+
			"                           [--threshold THRESHOLD] [--state-dir STATE_DIR]\n"+
			"                           [--now NOW]")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout,
		"Propose a manager for a goal that holds approved work and no live manager.")
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "options:")
	fmt.Fprintln(stdout, "  -h, --help            show this help message and exit")
	fmt.Fprintln(stdout, "  --tasks-dir TASKS_DIR")
	fmt.Fprintln(stdout,
		"                        scan this tasks dir instead of every configured vault's (repeatable; the vault is its parent directory)")
	fmt.Fprintln(stdout, "  --post                post the cards; without it the run is a dry print")
	fmt.Fprintln(stdout, "  --compare             print the declined-ask verdict per candidate and post nothing")
	fmt.Fprintln(stdout, "  --clear               remove the declined-ask state for --goal")
	fmt.Fprintln(stdout, "  --goal GOAL           the goal whose state --clear removes")
	fmt.Fprintln(stdout, "  --json                emit the payload as JSON instead of the printed lines")
	fmt.Fprintln(stdout, "  --threshold THRESHOLD")
	fmt.Fprintln(stdout, "                        approved-task count a goal must reach (default 2)")
	fmt.Fprintln(stdout, "  --state-dir STATE_DIR")
	fmt.Fprintln(stdout, "                        override the declined-ask state directory (tests)")
	fmt.Fprintln(stdout, "  --now NOW             ISO-8601 timestamp override for the snapshot (tests)")
}

// stateDir resolves the declined-ask state directory.
func (in Inputs) stateDir() string {
	if in.StateDir != "" {
		return in.StateDir
	}
	return DefaultStateDir()
}

// resolveCap returns the injected cap resolver's answer.
func (in Inputs) resolveCap() (*Cap, bool) {
	if in.ResolveCap == nil {
		return nil, false
	}
	return in.ResolveCap()
}

// liveManagers returns the injected board read.
func (in Inputs) liveManagers() (*LiveManagers, bool) {
	if in.LiveManagers == nil {
		return nil, false
	}
	return in.LiveManagers()
}

// vaults returns the injected vault list.
func (in Inputs) vaults() ([]Vault, bool) {
	if in.Vaults == nil {
		return nil, false
	}
	return in.Vaults()
}
