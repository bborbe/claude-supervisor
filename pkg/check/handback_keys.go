package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

// Every key a hand-back's consumer tests must actually be emitted by that hand-back.
//
// Two defects, one class: a consumer that tests a key nobody emits. The key is then
// permanently false, and the branch behind it silently never runs.
//
//   - The fleet tick's router gates a step on a hand-back count. A key the sweep reader
//     never emits makes that cell false forever, so the step silently never runs.
//   - The delegated legs. Each step dispatches a reader agent that returns the verdicts
//     the step no longer computes itself. A step reverted to its pre-split text stops
//     dispatching, and a reader that drops one value of a family leaves the caller a
//     cell it cannot evaluate — both silently.
//
// Reads both artifacts directly: no registry, no build, no network.

const (
	handbackRouter = "commands/fleet-drive.md"
	handbackSweep  = "agents/fleet-sweep-reader.md"
)

// handbackCell matches the count-test cell shape.
var handbackCell = regexp.MustCompile("hand-back reports\\s+((?:`[a-z0-9_]+`(?:\\s*,\\s*|\\s+or\\s+)?)+?)\\s*>\\s*0")

// handbackKey matches a single key token.
var handbackKey = regexp.MustCompile("`([a-z0-9_]+)`")

// handbackEmittedKey matches a key as it appears in a hand-back fence. Hyphens are in the
// class on purpose: the readings leg's `inflight-unread` / `external-unread` are single
// keys, and a class of `[a-z0-9_]+` matches only their tail.
var handbackEmittedKey = regexp.MustCompile(`\b([a-z][a-z0-9_-]*)` + "=")

// handbackLeg is one delegated leg: the agent that answers, the step that dispatches it,
// and the key set the leg's contract requires.
type handbackLeg struct {
	agent    string
	sites    []string
	required []string
}

// handbackLegs registers one entry per leg. A leg registered here is guarded in both
// directions: its step must keep dispatching it, and its hand-back must keep emitting
// every required key.
var handbackLegs = map[string]handbackLeg{
	"supervisor:round-readings-reader": {
		agent: "agents/round-readings-reader.md",
		sites: []string{"commands/steps/round-readings.md"},
		required: []string{
			"readings", "rows", "payload",
			"resolution", "tracked", "unresolved",
			"unrecorded",
			"live", "absent", "unknown",
			"inflight", "parked", "quiet", "inflight-unread",
			"gated", "clear", "unread",
			"external", "none", "external-unread",
			"stuck",
		},
	},
	"supervisor:goal-spawn-reader": {
		agent: "agents/goal-spawn-reader.md",
		sites: []string{"commands/steps/goal-spawn.md"},
		required: []string{
			"rows", "open", "resume", "held", "refused", "truncated",
			"workers", "target", "cap", "payload",
			"task",
		},
	},
	"supervisor:fleet-round": {
		agent: "agents/fleet-round.md",
		sites: []string{"commands/steps/round-dispatch.md"},
		required: []string{
			"round", "digest", "parks", "sweep_seconds",
			"progressing", "stalled", "parked", "finished", "held",
			"orphan", "collision", "unmanaged",
			"revived", "blocked", "reaped",
			"legs", "restarted", "resumed", "parked-due", "nudged", "undelivered",
			"managers-reaped", "parks-answered", "parks-routed", "parks-escalated",
			"context70", "self-context",
		},
	},
}

// handbackKeysTested collects every key a count-test cell in text tests.
func handbackKeysTested(text string) map[string]bool {
	found := map[string]bool{}
	for _, m := range handbackCell.FindAllStringSubmatch(text, -1) {
		for _, k := range handbackKey.FindAllStringSubmatch(m[1], -1) {
			found[k[1]] = true
		}
	}
	return found
}

// handbackKeysEmitted returns the keys in the fenced block inside the hand-back section.
//
// Scoped to the fence on purpose. Scanning the whole section accepts any `word=` in the
// surrounding prose; a guard that passes on prose is the false-green this file exists to
// avoid.
func handbackKeysEmitted(text string) map[string]bool {
	const marker = "**Hand-back**"
	idx := indexOf(text, marker)
	if idx < 0 {
		return map[string]bool{}
	}
	rest := text[idx+len(marker):]
	if end := indexOf(rest, "</output_format>"); end >= 0 {
		rest = rest[:end]
	}
	fenced := regexp.MustCompile("(?s)```[a-z]*\n(.*?)```").FindStringSubmatch(rest)
	if fenced == nil {
		return map[string]bool{}
	}
	found := map[string]bool{}
	for _, m := range handbackEmittedKey.FindAllStringSubmatch(fenced[1], -1) {
		found[m[1]] = true
	}
	return found
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// handbackCheckFleet compares the fleet tick's router cells against the sweep reader's
// hand-back.
func handbackCheckFleet(root string) []string {
	routerPath := filepath.Join(root, handbackRouter)
	sweepPath := filepath.Join(root, handbackSweep)
	routerText, err := os.ReadFile(routerPath)
	if err != nil {
		return []string{handbackRouter + ": missing — the fleet router's hand-back cells cannot be read"}
	}
	sweepText, err := os.ReadFile(sweepPath)
	if err != nil {
		return []string{handbackSweep + ": missing — the fleet sweep hand-back cannot be read"}
	}
	tested := handbackKeysTested(string(routerText))
	if len(tested) == 0 {
		return []string{
			"no count-test When cell found in the fleet router — either the cell shape " +
				"changed or the router lost its hand-back cells",
		}
	}
	emitted := handbackKeysEmitted(string(sweepText))
	var missing []string
	for k := range tested {
		if !emitted[k] {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	failures := make([]string, 0, len(missing))
	for _, k := range missing {
		failures = append(failures, fmt.Sprintf(
			"`%s` is tested by a fleet router When cell but never emitted by the sweep "+
				"hand-back, so its cell is false forever", k))
	}
	return failures
}

// handbackCheckLegs verifies each delegated leg: its step still dispatches it, its
// hand-back emits its key set.
func handbackCheckLegs(root string) []string {
	var failures []string
	names := make([]string, 0, len(handbackLegs))
	for name := range handbackLegs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		leg := handbackLegs[name]
		for _, siteRel := range leg.sites {
			siteText, err := os.ReadFile(filepath.Join(root, siteRel))
			if err != nil {
				failures = append(failures, fmt.Sprintf("%s: missing — it is the dispatch site for %s", siteRel, name))
			} else if !containsSubstring(string(siteText), name) {
				failures = append(failures, fmt.Sprintf(
					"%s: no longer dispatches %s — the step reads as its "+
						"pre-split text, and the leg it was split into is never called", siteRel, name))
			}
		}
		agentText, err := os.ReadFile(filepath.Join(root, leg.agent))
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: missing — %s's hand-back cannot be read", leg.agent, name))
			continue
		}
		emitted := handbackKeysEmitted(string(agentText))
		if len(emitted) == 0 {
			failures = append(failures, fmt.Sprintf("%s: no `**Hand-back**` fenced block — nothing to check", leg.agent))
			continue
		}
		var missing []string
		for _, k := range leg.required {
			if !emitted[k] {
				missing = append(missing, k)
			}
		}
		sort.Strings(missing)
		for _, k := range missing {
			failures = append(failures, fmt.Sprintf(
				"%s: `%s=` is required by the leg's contract but never emitted "+
					"in its hand-back, so the caller has a cell it cannot evaluate", leg.agent, k))
		}
	}
	return failures
}

func containsSubstring(s, sub string) bool {
	return indexOf(s, sub) >= 0
}

// runHandbackKeys is the `handback-keys` check.
func runHandbackKeys(root string, _ []string, stdout, stderr io.Writer) int {
	failures := append(handbackCheckFleet(root), handbackCheckLegs(root)...)
	if len(failures) > 0 {
		fmt.Fprintf(stderr, "handback-keys FAILED: %d problem(s)\n", len(failures))
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}

	routerText, _ := os.ReadFile(filepath.Join(root, handbackRouter))
	tested := handbackKeysTested(string(routerText))
	legKeys := 0
	for _, leg := range handbackLegs {
		legKeys += len(leg.required)
	}
	fmt.Fprintf(stdout,
		"handback-keys ok: %d tested fleet key(s), all emitted by the sweep "+
			"hand-back; %d delegated leg(s) dispatch and emit all %d required "+
			"key(s)\n", len(tested), len(handbackLegs), legKeys)
	return 0
}
