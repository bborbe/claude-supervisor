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
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	// driveNudgesRound is the step file whose send order must name the unverifiable block.
	driveNudgesRound = "commands/steps/drive.md"

	// driveNudgesOutputShape is the never-omitted rule that must mandate the line.
	driveNudgesOutputShape = "commands/steps/output-shape.md"

	// driveNudgesRefused is the exit code for an input this gate will not measure. Distinct
	// from 1 (a deficit).
	driveNudgesRefused = 2

	// driveNudgesSendOrderAnchor is the line that tells the round what to send. The block
	// name must appear on THIS line: the payload template names it too, and a mention
	// anywhere in the file would let the send order lose it while this stayed green.
	driveNudgesSendOrderAnchor = "Send, from this session"

	// driveNudgesUnverifiableBlock is the block the send order must name.
	driveNudgesUnverifiableBlock = "UNVERIFIABLE NUDGES"

	// driveNudgesSentRecordMarker is the per-round sent record, anchored on the
	// `fleet-handback/<round>.sent` shape rather than on `.sent`.
	driveNudgesSentRecordMarker = "fleet-handback/<round>.sent"

	// driveNudgesCheckName is the command the round must run. It is the Go form now, so the
	// clause tracks what the step actually invokes rather than a deleted script path.
	driveNudgesCheckName = "check drive-nudges-sent"

	// driveNudgesOutputShapeMarker is the line output-shape must mandate. Anchored on the
	// three counts together, because `nudges:` alone is satisfied by any sentence.
	driveNudgesOutputShapeMarker = "nudges: drafted <N> · sent <M> · missing <N-M>"
)

// driveNudgesCountedBlocks are the blocks that draft a `TO:` line. `UNVERIFIABLE NUDGES` is
// here because its own heading instructs "paste each line into NUDGES" -- a block that
// reaches the send step by transcription cannot be left out of the denominator.
var driveNudgesCountedBlocks = map[string]bool{
	"REAPS":               true,
	"NUDGES":              true,
	"UNVERIFIABLE NUDGES": true,
}

// driveNudgesSectionHeads are column-0 section heads, longest first so `UNVERIFIABLE
// NUDGES` is matched before the bare `UNVERIFIABLE` block that contains it.
var driveNudgesSectionHeads = []string{
	"UNVERIFIABLE ESCALATIONS",
	"UNVERIFIABLE NUDGES",
	"UNVERIFIABLE HELD BACK",
	"UNVERIFIABLE",
	"FREEABLE TABS",
	"Waiting on your keystroke",
	"STALE WAITS",
	"ESCALATION",
	"RETAINED",
	"CLOSED",
	"PARKED",
	"AGED",
	"REAPS",
	"NUDGES",
	"LEDGER",
}

// driveNudgesToLine matches `TO: <recipient> | <message>`, optionally indented.
var driveNudgesToLine = regexp.MustCompile(`^\s*TO:\s*(.*?)\s*(?:\||$)`)

// driveNudgesLeadingStrip removes the decoration a registry label carries and a task title
// does not.
var driveNudgesLeadingStrip = regexp.MustCompile(`^[^\p{L}\p{N}_ (]+`)

// driveNudgesSpaceRun collapses runs of whitespace.
var driveNudgesSpaceRun = regexp.MustCompile(`\s+`)

// driveNudgesActions are the outcomes a drafted line can have. `sent` is the only one that
// is a delivery; the other two are deliberate and recorded, so neither is a miss.
var driveNudgesActions = map[string]bool{"sent": true, "closed": true, "skipped": true}

// driveNudgesNormRecipient renders a recipient label for the drafted/recorded join: NFKC
// normalised, decoration-stripped, whitespace-collapsed and casefolded. A registry label
// carries the `⚙ ` marker a task title does not, so a correctly-sent nudge would otherwise
// read as `missing 1` and `unexpected sent 1` at once.
func driveNudgesNormRecipient(name string) string {
	text := strings.TrimSpace(norm.NFKC.String(name))
	text = driveNudgesLeadingStrip.ReplaceAllString(text, "")
	text = driveNudgesSpaceRun.ReplaceAllString(text, " ")
	return cases.Fold().String(strings.TrimSpace(text))
}

// driveNudgesDrafted returns the distinct `TO:` recipients the payload drafts, in
// first-seen order. Deduplicated by the recipient string, not by the line: the
// `UNVERIFIABLE NUDGES` block names a session the `NUDGES` block may already carry, and
// counting lines would report a deficit the round does not have.
func driveNudgesDrafted(text string) []string {
	var seen []string
	block := ""

	for _, line := range strings.Split(text, "\n") {
		stripped := strings.TrimSpace(line)

		head := ""
		if len(line) > 0 && !unicode.IsSpace(rune(line[0])) {
			for _, name := range driveNudgesSectionHeads {
				if strings.HasPrefix(stripped, name) {
					head = name
					break
				}
			}
		}
		if head != "" {
			block = head
			continue
		}
		if !driveNudgesCountedBlocks[block] {
			continue
		}
		match := driveNudgesToLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		recipient := strings.TrimSpace(match[1])
		if recipient == "" {
			continue
		}
		duplicate := false
		for _, existing := range seen {
			if existing == recipient {
				duplicate = true
				break
			}
		}
		if !duplicate {
			seen = append(seen, recipient)
		}
	}
	return seen
}

// driveNudgesRecordedActions reads the round's action record. A missing file is nothing
// recorded, not an unknown -- the record is per-round by design, so its absence is a
// statement about this round. A file that exists and cannot be read is a refusal.
func driveNudgesRecordedActions(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}

	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		entry := strings.TrimSpace(line)
		if entry == "" || strings.HasPrefix(entry, "#") {
			continue
		}
		action, recipient, found := strings.Cut(entry, "\t")
		if found && driveNudgesActions[strings.TrimSpace(action)] {
			out[strings.TrimSpace(recipient)] = strings.TrimSpace(action)
		} else {
			out[entry] = "sent"
		}
	}
	return out, nil
}

// driveNudgesSentPathFor renders `<round>.sent` beside the payload.
func driveNudgesSentPathFor(drivePath string) string {
	if filepath.Ext(drivePath) == ".drive" {
		return strings.TrimSuffix(drivePath, ".drive") + ".sent"
	}
	return drivePath + ".sent"
}

// driveNudgesStaticFailures checks the four static clauses.
func driveNudgesStaticFailures(root string) []string {
	var failures []string

	roundPath := filepath.Join(root, driveNudgesRound)
	shapePath := filepath.Join(root, driveNudgesOutputShape)

	roundData, err := os.ReadFile(roundPath)
	if err != nil {
		return []string{fmt.Sprintf("%s does not exist -- the round's send order has no body to check", driveNudgesRound)}
	}
	shapeData, err := os.ReadFile(shapePath)
	if err != nil {
		return []string{fmt.Sprintf("%s does not exist -- the never-omitted rule has no body to check", driveNudgesOutputShape)}
	}

	roundStep := string(roundData)
	outputShape := string(shapeData)

	// (a) the send order names the unverifiable block, on the send-order line itself.
	var sendLines []string
	for _, line := range strings.Split(roundStep, "\n") {
		if strings.Contains(line, driveNudgesSendOrderAnchor) {
			sendLines = append(sendLines, line)
		}
	}
	named := false
	for _, line := range sendLines {
		if strings.Contains(line, driveNudgesUnverifiableBlock) {
			named = true
			break
		}
	}
	if len(sendLines) == 0 {
		failures = append(failures, fmt.Sprintf(
			"%s no longer carries a `%s` line -- the send order is gone, so nothing tells "+
				"the round what to send", driveNudgesRound, driveNudgesSendOrderAnchor))
	} else if !named {
		failures = append(failures, fmt.Sprintf(
			"%s's send order no longer names the `%s` block -- the gate counts those lines "+
				"and the send step is not told to send them, so a transcribed line is counted "+
				"but never delivered", driveNudgesRound, driveNudgesUnverifiableBlock))
	}

	// (b) the round writes the per-round sent record this gate reads.
	if !strings.Contains(roundStep, driveNudgesSentRecordMarker) {
		failures = append(failures, fmt.Sprintf(
			"%s no longer writes `%s` -- the gate would read no record and report every "+
				"drafted line missing", driveNudgesRound, driveNudgesSentRecordMarker))
	}

	// (c) the round runs this check and prints its line.
	if !strings.Contains(roundStep, driveNudgesCheckName) {
		failures = append(failures, fmt.Sprintf(
			"%s no longer runs `%s` -- a round that drafted and sent nothing would pass "+
				"unnoticed, which is the 2026-11-11 round", driveNudgesRound, driveNudgesCheckName))
	}

	// (d) the never-omitted rule mandates the line.
	if !strings.Contains(outputShape, driveNudgesOutputShapeMarker) {
		failures = append(failures, fmt.Sprintf(
			"%s no longer mandates `%s` -- the round may compute the counts and render "+
				"silence", driveNudgesOutputShape, driveNudgesOutputShapeMarker))
	}
	return failures
}

// driveNudgesArtifactFailures measures one round's payload against its action record.
// refused is true when the round cannot be measured -- an unreadable payload or record --
// which is deliberately distinct from a deficit.
func driveNudgesArtifactFailures(drivePath, sentPath string) ([]string, string, bool) {
	data, err := os.ReadFile(drivePath)
	if err != nil {
		return []string{fmt.Sprintf("payload unreadable: %v", err)}, "", true
	}

	drafted := driveNudgesDrafted(string(data))
	actions, err := driveNudgesRecordedActions(sentPath)
	if err != nil {
		return []string{fmt.Sprintf("action record unreadable: %s", sentPath)}, "", true
	}

	// Only a drafted recipient can be actioned. A recorded name outside the drafted set is
	// an over-send -- reported, never counted, because it would mask a deficit.
	draftedKeys := map[string]bool{}
	for _, name := range drafted {
		draftedKeys[driveNudgesNormRecipient(name)] = true
	}
	actionKeys := map[string]bool{}
	for name := range actions {
		actionKeys[driveNudgesNormRecipient(name)] = true
	}
	// Distinct normalised recipients, not record lines: two differently-decorated entries
	// for one recipient are one send.
	sentKeys := map[string]bool{}
	for name, action := range actions {
		key := driveNudgesNormRecipient(name)
		if action == "sent" && draftedKeys[key] {
			sentKeys[key] = true
		}
	}
	actioned := 0
	for _, name := range drafted {
		if actionKeys[driveNudgesNormRecipient(name)] {
			actioned++
		}
	}
	unexpected := 0
	for name := range actions {
		if !draftedKeys[driveNudgesNormRecipient(name)] {
			unexpected++
		}
	}

	missing := len(drafted) - actioned
	line := fmt.Sprintf("nudges: drafted %d · sent %d · missing %d", len(drafted), len(sentKeys), missing)
	if unexpected > 0 {
		line += fmt.Sprintf(" · unexpected sent %d", unexpected)
	}
	if missing > 0 {
		return []string{fmt.Sprintf(
			"%d of %d drafted nudge(s) have no sent, closed or skipped entry -- the "+
				"ledger stamps them as nudged, so the next round suppresses them and step "+
				"5b closes the row", missing, len(drafted))}, line, false
	}
	return nil, line, false
}

// driveNudgesParse accepts `--flag <path>` and `--flag=<path>`. An unknown flag or a
// positional argument is an error rather than an absence: skipping it silently would fall
// through to the static-only run and exit 0 over an unchecked round.
func driveNudgesParse(args []string) (string, string, string) {
	values := map[string]string{"--drive": "", "--sent": ""}
	seen := map[string]bool{}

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
				"unexpected argument %q -- artifact paths must be given as --drive/--sent", token)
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
		seen[name] = true
	}
	return values["--drive"], values["--sent"], ""
}

// runDriveNudgesSent reports how many nudges a drive round drafted against how many it
// sent. Exit 0 clean, 1 deficit, 2 refused -- a refusal says nothing about whether the
// nudges went out, so it must never render as a missing send.
func runDriveNudgesSent(root string, args []string, stdout, stderr io.Writer) int {
	drivePath, sentPath, parseError := driveNudgesParse(args)

	failures := driveNudgesStaticFailures(root)
	if parseError != "" {
		fmt.Fprintf(stderr, "check-drive-nudges-sent: refused -- %s\n", parseError)
		return driveNudgesRefused
	}
	if sentPath != "" && drivePath == "" {
		// `--sent` alone would fall through to the static-only run and exit 0 with the
		// round unmeasured.
		fmt.Fprint(stderr,
			"check-drive-nudges-sent: refused -- --sent requires --drive: a sent record "+
				"cannot be measured against a payload it was not given\n")
		return driveNudgesRefused
	}

	line := ""
	refused := false
	if drivePath != "" {
		record := sentPath
		if record == "" {
			record = driveNudgesSentPathFor(drivePath)
		}
		var artifactFailures []string
		artifactFailures, line, refused = driveNudgesArtifactFailures(drivePath, record)
		failures = append(failures, artifactFailures...)
		if line != "" {
			fmt.Fprintln(stdout, line)
		} else if refused {
			fmt.Fprintln(stdout, "nudges: refused -- see the failures below")
		}
	}

	if refused {
		fmt.Fprintln(stderr, "check-drive-nudges-sent: REFUSED")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return driveNudgesRefused
	}

	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-drive-nudges-sent: FAIL")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}

	scope := "static contract"
	if drivePath != "" {
		scope += " + payload " + drivePath
	}
	fmt.Fprintf(stdout,
		"drive-nudges-sent ok: the send order names the unverifiable block, the round writes "+
			"its sent record and runs this check, and output-shape mandates the line (%s)\n", scope)
	return 0
}
