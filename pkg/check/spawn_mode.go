// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// spawnMode constants.
const (
	spawnModeHome   = "docs/fleet-surface.md"
	spawnModeAnchor = "Spawn a worker item 6"
)

// spawnModeSites are the files that document opening a NEW worker.
var spawnModeSites = []string{
	"commands/open-a2a.md",
	"commands/steps/goal-spawn.md",
	"commands/goal-spawn.md",
	"commands/goal-drive.md",
	"agents/goal-drive.md",
}

// spawnModeResumeOnly are resume-only sites, excluded on purpose.
var spawnModeResumeOnly = []string{"commands/fleet-loop.md"}

// spawnModeGrantTools are the frontmatter grants that permit opening a worker.
var spawnModeGrantTools = []string{"mcp__supervisor__spawn_agent", "Bash(wezterm cli spawn:*)"}

// spawnModeHomeDefines are the phrases the home must still carry.
var spawnModeHomeDefines = []string{
	"`role: agent` is `headless` always",
	"no longer a mode input",
	"no sixth, no `etc.`",
}

// spawnModeFrontmatter matches a leading YAML frontmatter block.
var spawnModeFrontmatter = regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n`)

// spawnModeCall matches a spawn_agent( call.
var spawnModeCall = regexp.MustCompile(`spawn_agent\(`)

// spawnModeHeadless matches a `mode: headless` condition either side.
var spawnModeHeadless = regexp.MustCompile("`?mode:`?[^\\n]{0,40}headless|headless[^\\n]{0,40}`?mode:`?")

// runSpawnMode ports check-spawn-mode.py: every new-worker spawn site must reach the mode
// decision, and the rule itself must have exactly one home.
func runSpawnMode(root string, _ []string, stdout, stderr io.Writer) int {
	failures, sitesWithCalls := spawnModeCheck(root)
	if len(failures) > 0 {
		for _, f := range failures {
			fmt.Fprintf(stderr, "  spawn-mode FAIL: %s\n", f)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"  spawn-mode ok: %d sites reference %s item 6 and bind the mode both ways "+
			"(`headless`→false, `interactive`→true); %d new-worker call site(s) accounted for\n",
		len(spawnModeSites), spawnModeHome, len(sitesWithCalls))
	return 0
}

// spawnModeCheck returns the failure list and the set of files carrying a new-worker call.
func spawnModeCheck(root string) ([]string, map[string]struct{}) {
	var failures []string
	sitesWithCalls := make(map[string]struct{})

	for _, sub := range []string{"commands", "agents", "docs"} {
		dir := filepath.Join(root, sub)
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		var paths []string
		_ = filepath.Walk(dir, func(p string, fi os.FileInfo, walkErr error) error {
			if walkErr != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", p, walkErr))
				return nil
			}
			if !fi.IsDir() && strings.HasSuffix(p, ".md") {
				paths = append(paths, p)
			}
			return nil
		})
		sort.Strings(paths)
		for _, path := range paths {
			rel := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", rel, readErr))
				continue
			}
			text := string(data)

			fm := spawnModeFrontmatter.FindStringSubmatch(text)
			var granted []string
			if fm != nil {
				for _, g := range spawnModeGrantTools {
					if strings.Contains(fm[1], g) {
						granted = append(granted, g)
					}
				}
			}
			if len(granted) > 0 && !slices.Contains(spawnModeSites, rel) && !strings.Contains(text, spawnModeAnchor) {
				failures = append(failures, fmt.Sprintf(
					"%s: its frontmatter grants `%s` — which permits opening a worker — but it "+
						"carries no reference to the rule's home (%s), so a reader following this "+
						"file has no route to the mode rule",
					rel, granted[0], pyRepr(spawnModeAnchor)))
			}

			if !spawnModeHasNewWorkerCall(text) {
				continue
			}
			sitesWithCalls[rel] = struct{}{}
			if slices.Contains(spawnModeResumeOnly, rel) {
				failures = append(failures, fmt.Sprintf(
					"%s: carries a new-worker `spawn_agent(` call but is listed RESUME_ONLY — "+
						"one of the two is wrong", rel))
			}
			if slices.Contains(spawnModeSites, rel) || rel == spawnModeHome {
				continue
			}
			failures = append(failures, fmt.Sprintf(
				"%s: documents a new-worker `spawn_agent(` call but is not a known spawn site — "+
					"add it to SPAWN_SITES and wire it, or to RESUME_ONLY", rel))
		}
	}

	for _, rel := range spawnModeSites {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: listed as a spawn site but does not exist", rel))
			continue
		}
		text := string(data)
		if !strings.Contains(text, spawnModeAnchor) {
			failures = append(failures, fmt.Sprintf("%s: no reference to the rule's home (%s)", rel, pyRepr(spawnModeAnchor)))
		}
		if !spawnModeHeadless.MatchString(text) {
			failures = append(failures, fmt.Sprintf("%s: no `mode: headless` condition — the binding is missing", rel))
		}
		if !strings.Contains(text, "interactive=false") {
			failures = append(failures, fmt.Sprintf("%s: never passes `interactive=false` — the binding is inert", rel))
		}
		if !strings.Contains(text, "interactive=true") {
			failures = append(failures, fmt.Sprintf(
				"%s: never passes `interactive=true` — `mode: interactive` is unhonoured, so it "+
					"flips with the fleet default and reports `mode_source=config`", rel))
		}
	}

	home, err := os.ReadFile(filepath.Join(root, spawnModeHome))
	if err != nil {
		failures = append(failures, fmt.Sprintf("%s: the rule's home is missing", spawnModeHome))
		return failures, sitesWithCalls
	}
	for _, phrase := range spawnModeHomeDefines {
		if !strings.Contains(string(home), phrase) {
			failures = append(failures, fmt.Sprintf("%s: the rule's home no longer defines it (%s missing)", spawnModeHome, pyRepr(phrase)))
		}
	}
	return failures, sitesWithCalls
}

// spawnModeHasNewWorkerCall reports whether text carries a spawn_agent(prompt=...) call with
// no resume= key (a new-worker spawn, not a resume).
func spawnModeHasNewWorkerCall(text string) bool {
	for _, span := range spawnModeCallSpans(text) {
		if strings.Contains(span, "prompt=") && !strings.Contains(span, "resume=") {
			return true
		}
	}
	return false
}

// spawnModeCallSpans yields each `spawn_agent(...)` call, paren-balanced.
func spawnModeCallSpans(text string) []string {
	var spans []string
	for _, loc := range spawnModeCall.FindAllStringIndex(text, -1) {
		depth, i := 1, loc[1]
		for i < len(text) && depth > 0 {
			switch text[i] {
			case '(':
				depth++
			case ')':
				depth--
			}
			i++
		}
		spans = append(spans, text[loc[0]:i])
	}
	return spans
}
