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
	"strings"
)

// recordingStep constants.
const (
	recordingStepMarker = "**⚠️ Record the resolution — a step to run, not a reference to follow.**"
	recordingStepHome   = "docs/subject-resolution.md"
	recordingStepWrites = "~/.claude/state/worker-manager/<CLAUDE_CODE_SESSION_ID>.json"
)

// recordingStepCommands are the commands that resolve a subject AND can run the block.
var recordingStepCommands = []string{
	"commands/steps/goal-resolve.md",
	"commands/goal-status.md",
}

// recordingStepExcluded maps an excluded command to its reason.
var recordingStepExcluded = map[string]string{
	"commands/goal-verify.md": "read-only re-scope trimmed its allowed-tools; it records nothing",
}

// recordingStepSlot is a command-specific regex and the placeholder it folds to.
type recordingStepSlot struct {
	pattern *regexp.Regexp
	repl    string
}

// recordingStepSlots are the three command-specific slots, folded before comparison.
var recordingStepSlots = []recordingStepSlot{
	{regexp.MustCompile(`before the (sweep|report|gate)\b`), "before the <STEP>"},
	{regexp.MustCompile(`Never (arm|report|drive) quietly\b`), "Never <VERB> quietly"},
	{regexp.MustCompile(`This is the (arm|read)-time signal\b`), "This is the <WHEN>-time signal"},
}

// recordingStepBlock is one carrier's block.
type recordingStepBlock struct {
	rel   string
	block string
}

// runRecordingStep ports check-recording-step.py: every manager command that can run the
// recording block must reach it from its own body, and the blocks match outside three slots.
func runRecordingStep(root string, _ []string, stdout, stderr io.Writer) int {
	var failures []string
	var blocks []recordingStepBlock

	for _, rel := range recordingStepCommands {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: missing", rel))
			continue
		}
		block, ok := recordingStepExtract(string(data))
		if !ok {
			failures = append(failures, fmt.Sprintf(
				"%s: (a) does not carry the recording step — the marker paragraph is absent, "+
					"so this command can resolve a subject and never register it", rel))
			continue
		}
		blocks = append(blocks, recordingStepBlock{rel: rel, block: block})
		if !strings.Contains(block, recordingStepWrites) {
			failures = append(failures, fmt.Sprintf(
				"%s: (a) the step does not name the file it writes (%s) — a step that does not "+
					"say what it writes cannot be read back", rel, recordingStepWrites))
		}
		if !strings.Contains(block, recordingStepHome) {
			failures = append(failures, fmt.Sprintf(
				"%s: (b) the step does not reference its home (%s) — a copy of the rules rather "+
					"than a pointer to them is the defect this check exists to catch", rel, recordingStepHome))
		}
	}

	for rel, reason := range recordingStepExcluded {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err == nil && strings.Contains(string(data), recordingStepMarker) {
			failures = append(failures, fmt.Sprintf(
				"%s: carries the recording step but is excluded by design (%s) — either the "+
					"exclusion or the step is wrong", rel, reason))
		}
	}

	if len(blocks) > 1 {
		firstRel := blocks[0].rel
		firstNorm := recordingStepNormalize(blocks[0].block)
		for _, b := range blocks[1:] {
			if recordingStepNormalize(b.block) != firstNorm {
				failures = append(failures, fmt.Sprintf(
					"%s: (c) its step block differs from %s's outside the three enumerated slots — "+
						"the copies have drifted; edit all three together", b.rel, firstRel))
			}
		}
	}

	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-recording-step: FAIL")
		for _, f := range failures {
			fmt.Fprintf(stderr, "  - %s\n", f)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"recording-step ok: %d command(s) carry the step, all reference %s § Recording, and "+
			"the blocks match outside the three enumerated slots (%d excluded by design)\n",
		len(blocks), recordingStepHome, len(recordingStepExcluded))
	return 0
}

// recordingStepExtract returns the marker paragraph through the next `## ` heading.
func recordingStepExtract(text string) (string, bool) {
	start := strings.Index(text, recordingStepMarker)
	if start == -1 {
		return "", false
	}
	end := strings.Index(text[start:], "\n## ")
	if end == -1 {
		return text[start:], true
	}
	return text[start : start+end], true
}

// recordingStepNormalize folds the three command-specific slots to placeholders.
func recordingStepNormalize(block string) string {
	for _, slot := range recordingStepSlots {
		block = slot.pattern.ReplaceAllString(block, slot.repl)
	}
	return block
}
