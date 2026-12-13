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

const (
	// driveUnverifiableAgent is the payload template that must carry the block's section.
	driveUnverifiableAgent = "agents/fleet-drive.md"

	// driveUnverifiableRound is the round's print step.
	driveUnverifiableRound = "commands/steps/drive.md"

	// driveUnverifiableScript is the block's producer — the Go package that replaced the
	// script. It is checked for the producer line and the digest mirror rather than for
	// existence alone: the port moved the source of truth, and a check that still looked for
	// the `.py` would fail the moment it was deleted.
	driveUnverifiableScript = "pkg/driveunverifiable/render.go"

	// driveUnverifiableDigestSource is where the digest mirror lives after the port.
	driveUnverifiableDigestSource = "pkg/driveunverifiable/digest.go"

	// driveUnverifiableBlockHeading is the heading the payload template must carry.
	driveUnverifiableBlockHeading = "UNVERIFIABLE —"

	// driveUnverifiableBlockName is the name the round's print step must use.
	driveUnverifiableBlockName = "`UNVERIFIABLE` block"

	// driveUnverifiableTemplateAnchor is the template's own section line. Deliberately NOT a
	// `UNVERIFIABLE —` heading: a placeholder carrying the block's own prefix made the
	// payload extractor start at the placeholder when an agent kept the template line and
	// pasted below it, so a CORRECT round failed the exact comparison against the digest.
	driveUnverifiableTemplateAnchor = "UNVERIFIABLE BLOCK — replace with handle's output, verbatim"

	// driveUnverifiableProducerCall is the step-6b invocation, anchored on `--entries`, which
	// only that invocation carries.
	driveUnverifiableProducerCall = "claude-wrapper drive-unverifiable handle --entries"

	// driveUnverifiableProducerLine is the producer line `render()` builds the escalation
	// half around.
	driveUnverifiableProducerLine = "UNVERIFIABLE ESCALATIONS —"

	// driveUnverifiableDigestBegin and End are the markers the digest mirror is wrapped in.
	driveUnverifiableDigestBegin = "<!-- drive-unverifiable:begin -->"
	driveUnverifiableDigestEnd   = "<!-- drive-unverifiable:end -->"

	// driveUnverifiableCheckName is the command the round must run. It is the Go form, so the
	// clause tracks what the step actually invokes rather than a deleted script path.
	driveUnverifiableCheckName = "check drive-unverifiable-paste"
)

// driveUnverifiableProducerFlags are the flags the invoking line must pass, matched
// independently so a legitimate reorder does not turn the gate red.
var driveUnverifiableProducerFlags = []string{"--json-out", "--digest"}

// driveUnverifiableNextSection matches column-0 headings that end the payload's
// `UNVERIFIABLE` section. The block's own `UNVERIFIABLE NUDGES` / `UNVERIFIABLE
// ESCALATIONS` lines are column-0 too, so they are matched BEFORE this set and never
// terminate it.
var driveUnverifiableNextSection = regexp.MustCompile(
	`^(REAPS|NUDGES|FREEABLE TABS|Waiting on your keystroke|LEDGER|RETAINED —|PARKED —|` +
		`ESCALATION —)`,
)

// driveUnverifiablePlaceholders are tokens marking a line as a paste instruction rather than
// the block itself. An agent that kept one above the pasted block made the extractor start
// there -- a false FAIL on a correct round.
var driveUnverifiablePlaceholders = []string{"pasted verbatim", "replace with handle"}

// driveUnverifiableIsPlaceholder reports whether line is a paste instruction.
func driveUnverifiableIsPlaceholder(line string) bool {
	for _, token := range driveUnverifiablePlaceholders {
		if strings.Contains(line, token) {
			return true
		}
	}
	return false
}

// driveUnverifiableDriveBlock returns the payload's `UNVERIFIABLE` section, or "".
func driveUnverifiableDriveBlock(text string) string {
	lines := strings.Split(text, "\n")

	start := -1
	for i, line := range lines {
		if strings.HasPrefix(line, driveUnverifiableBlockHeading) && !driveUnverifiableIsPlaceholder(line) {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}

	out := []string{lines[start]}
	for _, line := range lines[start+1:] {
		if strings.HasPrefix(line, "UNVERIFIABLE ") {
			out = append(out, line)
			continue
		}
		if driveUnverifiableNextSection.MatchString(line) {
			break
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// driveUnverifiableDigestBlock returns the mirrored block between the markers, or "".
func driveUnverifiableDigestBlock(text string) string {
	head, rest, found := strings.Cut(text, driveUnverifiableDigestBegin)
	_ = head
	if !found {
		return ""
	}
	block, _, ended := strings.Cut(rest, driveUnverifiableDigestEnd)
	if !ended {
		return ""
	}
	return strings.TrimSpace(block)
}

// driveUnverifiableLabel renders path relative to root when it sits inside it.
func driveUnverifiableLabel(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

// driveUnverifiableStaticFailures checks the four static clauses.
func driveUnverifiableStaticFailures(root string) []string {
	var failures []string

	agentPath := filepath.Join(root, driveUnverifiableAgent)
	roundPath := filepath.Join(root, driveUnverifiableRound)
	scriptPath := filepath.Join(root, driveUnverifiableScript)

	agentData, err := os.ReadFile(agentPath)
	if err != nil {
		return []string{fmt.Sprintf("%s does not exist -- the payload template has no body to check", driveUnverifiableAgent)}
	}
	roundData, err := os.ReadFile(roundPath)
	if err != nil {
		return []string{fmt.Sprintf("%s does not exist -- the round's print step has no body to check", driveUnverifiableRound)}
	}
	scriptData, err := os.ReadFile(scriptPath)
	if err != nil {
		return []string{fmt.Sprintf("%s does not exist -- the block's producer is missing", driveUnverifiableScript)}
	}
	digestPath := filepath.Join(root, driveUnverifiableDigestSource)
	digestData, err := os.ReadFile(digestPath)
	if err != nil {
		return []string{fmt.Sprintf("%s does not exist -- the digest mirror is missing", driveUnverifiableDigestSource)}
	}

	agent := string(agentData)
	roundStep := string(roundData)
	script := string(scriptData)

	// (a) the payload template has a section for the block.
	if !strings.Contains(agent, driveUnverifiableTemplateAnchor) {
		failures = append(failures, fmt.Sprintf(
			"%s carries no `%s` section in its payload template -- the agent has nowhere "+
				"to paste the block, which is exactly the 2026-10-29 round-T1358 defect",
			driveUnverifiableLabel(root, agentPath), driveUnverifiableBlockHeading))
	}

	// (b) the producer is invoked with the digest mirror. Read the invoking line itself: a
	// mention of `--digest` anywhere in the file would let the step lose the flag while this
	// stayed green.
	var callLines []string
	for _, line := range strings.Split(agent, "\n") {
		if strings.Contains(line, driveUnverifiableProducerCall) {
			callLines = append(callLines, line)
		}
	}
	if len(callLines) == 0 {
		failures = append(failures, fmt.Sprintf(
			"%s no longer invokes `%s` at all",
			driveUnverifiableLabel(root, agentPath), driveUnverifiableProducerCall))
	} else {
		complete := false
		for _, line := range callLines {
			all := true
			for _, flag := range driveUnverifiableProducerFlags {
				if !strings.Contains(line, flag) {
					all = false
					break
				}
			}
			if all {
				complete = true
				break
			}
		}
		if !complete {
			failures = append(failures, fmt.Sprintf(
				"%s step 6b no longer passes %s to drive-unverifiable.py -- the round's "+
					"digest stops carrying the block, and only the .drive does",
				driveUnverifiableLabel(root, agentPath),
				strings.Join(driveUnverifiableProducerFlags, " and ")))
		}
	}

	// (c) the round prints the block and names this gate.
	if !strings.Contains(roundStep, driveUnverifiableBlockName) {
		failures = append(failures, fmt.Sprintf(
			"%s no longer names the %s in its print step -- the payload may carry it while "+
				"the round renders silence", driveUnverifiableLabel(root, roundPath), driveUnverifiableBlockName))
	}
	if !strings.Contains(roundStep, driveUnverifiableCheckName) {
		failures = append(failures, fmt.Sprintf(
			"%s no longer runs this check -- a round that lost the block would pass "+
				"unnoticed", driveUnverifiableLabel(root, roundPath)))
	}

	// (d) the producer line and the digest flag survive in the script.
	if !strings.Contains(script, driveUnverifiableProducerLine) {
		failures = append(failures, fmt.Sprintf(
			"%s no longer emits `%s` -- the block the paste sites carry has no producer",
			driveUnverifiableLabel(root, scriptPath), driveUnverifiableProducerLine))
	}
	// The flag alone is not the wiring: the round could keep passing --digest while the code
	// that writes the mirror is deleted, leaving the static half green and the mirror never
	// written. Require the flag in the round AND the writer in the Go package.
	if !strings.Contains(roundStep, "--digest") || !strings.Contains(string(digestData), "func WriteDigest(") {
		failures = append(failures, fmt.Sprintf(
			"%s no longer declares `--digest` AND wires it (`write_digest(args.digest, ...)`) "+
				"-- the mirror cannot be written", driveUnverifiableLabel(root, scriptPath)))
	}
	return failures
}

// driveUnverifiableArtifactFailures reports failures for the round's artifact PAIR.
func driveUnverifiableArtifactFailures(digestPath, drivePath string) []string {
	var failures []string
	texts := map[string]string{}

	type artifact struct {
		path    string
		extract func(string) string
		label   string
	}
	for _, a := range []artifact{
		{digestPath, driveUnverifiableDigestBlock, "digest"},
		{drivePath, driveUnverifiableDriveBlock, "drive"},
	} {
		data, err := os.ReadFile(a.path)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s artifact unreadable: %v", a.label, err))
			continue
		}
		texts[a.label] = string(data)
		if a.extract(string(data)) == "" {
			failures = append(failures, fmt.Sprintf(
				"%s artifact carries no UNVERIFIABLE block: %s -- a round that lost the "+
					"block and a round where nothing was unverifiable must never read the same",
				a.label, a.path))
		}
	}
	if len(failures) > 0 {
		return failures
	}
	if driveUnverifiableDigestBlock(texts["digest"]) != driveUnverifiableDriveBlock(texts["drive"]) {
		failures = append(failures, fmt.Sprintf(
			"the two artifacts' UNVERIFIABLE blocks disagree -- digest %s, drive %s",
			digestPath, drivePath))
	}
	return failures
}

// driveUnverifiableParse accepts `--flag <path>` and `--flag=<path>`. A flag present with no
// value, an unknown flag or a positional argument is an error rather than an absence:
// falling through to the static-only run would exit 0 over an unchecked pair.
func driveUnverifiableParse(args []string) (string, string, string) {
	values := map[string]string{"--digest": "", "--drive": ""}

	i := 0
	for i < len(args) {
		token := args[i]
		name := token
		inline := ""
		hasInline := false
		if before, after, found := strings.Cut(token, "="); found {
			name, inline, hasInline = before, after, true
		}
		if _, known := values[name]; !known {
			if strings.HasPrefix(token, "-") {
				return "", "", fmt.Sprintf("unknown flag %s", name)
			}
			return "", "", fmt.Sprintf(
				"unexpected argument %q -- artifact paths must be given as --digest/--drive", token)
		}

		var value string
		if hasInline {
			value = inline
			i++
		} else if i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
			value = args[i+1]
			i += 2
		} else {
			return "", "", fmt.Sprintf("%s given with no value", name)
		}
		if value == "" {
			return "", "", fmt.Sprintf("%s given with an empty value", name)
		}
		values[name] = value
	}
	return values["--digest"], values["--drive"], ""
}

// runDriveUnverifiablePaste checks that the round's `UNVERIFIABLE` block reaches BOTH of the
// round's artifacts.
func runDriveUnverifiablePaste(root string, args []string, stdout, stderr io.Writer) int {
	digestPath, drivePath, parseError := driveUnverifiableParse(args)

	failures := driveUnverifiableStaticFailures(root)
	if parseError != "" {
		failures = append(failures, parseError)
	} else if (digestPath != "") != (drivePath != "") {
		failures = append(failures, "--digest and --drive must be given together: this check "+
			"verifies the round's PAIR, and a single file cannot show that both agree")
	}
	if digestPath != "" && drivePath != "" {
		failures = append(failures, driveUnverifiableArtifactFailures(digestPath, drivePath)...)
	}

	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-drive-unverifiable-paste: FAIL")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}

	scope := "static contract"
	if digestPath != "" {
		scope += fmt.Sprintf(" + artifacts %s / %s", digestPath, drivePath)
	}
	fmt.Fprintf(stdout,
		"drive-unverifiable-paste ok: payload template, step 6b's --digest, the round's "+
			"print step, the producer line and the script's --digest all present (%s)\n", scope)
	return 0
}
