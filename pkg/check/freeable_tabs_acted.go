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
	"sort"
	"strings"
	"unicode"
)

const (
	// freeableTabsRound is the round step whose contract is checked.
	freeableTabsRound = "commands/steps/drive.md"
	// freeableTabsOutputShape is the never-omitted rule that must mandate the line.
	freeableTabsOutputShape = "commands/steps/output-shape.md"
	// freeableTabsRefused is the exit code for an input this gate will not measure. Distinct
	// from 1 (a deficit).
	freeableTabsRefused = 2
	// freeableTabsCheckName is the command the round step must run. It is the Go form now, so
	// the clause tracks what the step actually invokes rather than a deleted script path.
	freeableTabsCheckName = "check freeable-tabs-acted"
	// freeableTabsRoundLineMarker is the line the round step and the output shape must both
	// carry. Anchored on all four counts together.
	freeableTabsRoundLineMarker = "freeable-tabs: rows <N> · closed <M> · refused <K> · skipped <J>"
	// freeableTabsOutputShapeMarker is the line output-shape must mandate.
	freeableTabsOutputShapeMarker = "freeable-tabs: rows <N> · linkable <L> · acted <M> · missing <L-M> · refused: <token>=<n>"
	// freeableTabsLongWaitClass is the row class the close contract excludes.
	freeableTabsLongWaitClass = "long-wait"
)

// freeableTabsResolvedLinks are the two link forms the renderer emits: a jump URL and the
// literal `/supervisor:jump <N>` fallback.
var freeableTabsResolvedLinks = []string{"http://", "/supervisor:jump "}

// freeableTabsRowRe matches a freeable row: `<name> · <class> · <link or reason>`.
var freeableTabsRowRe = regexp.MustCompile(`^\s*([^·]+?)\s*·`)

// freeableTabsRow is one parsed row under FREEABLE TABS.
type freeableTabsRow struct {
	name     string
	rowClass string
	linked   bool
}

// freeableTabsRowClass locates the class field by value, never by position: a task column
// can sit between the name and the class.
func freeableTabsRowClass(fields []string) string {
	for _, field := range fields[1:] {
		if field == "finished" ||
			strings.HasPrefix(field, "deferred ") ||
			strings.HasPrefix(field, "long-wait ") {
			return field
		}
	}
	return ""
}

// freeableTabsRows returns the rows under `FREEABLE TABS`, in payload order.
func freeableTabsRows(text string) []freeableTabsRow {
	rows := []freeableTabsRow{}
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
		if block != "FREEABLE TABS" {
			continue
		}
		match := freeableTabsRowRe.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		name := strings.TrimSpace(match[1])
		if name == "" {
			continue
		}
		fields := make([]string, 0, 4)
		for _, field := range strings.Split(stripped, "·") {
			fields = append(fields, strings.TrimSpace(field))
		}
		linked := false
		for _, link := range freeableTabsResolvedLinks {
			if strings.Contains(line, link) {
				linked = true
				break
			}
		}
		rows = append(rows, freeableTabsRow{
			name:     name,
			rowClass: freeableTabsRowClass(fields),
			linked:   linked,
		})
	}
	return rows
}

// freeableTabsActedNames returns the normalised names the round closed or refused, the
// refusal-token counts, and ok=false when the record exists but cannot be read. A missing
// file is nothing recorded, not an unknown.
func freeableTabsActedNames(path string) (map[string]bool, map[string]int, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]bool{}, map[string]int{}, true
		}
		return nil, nil, false
	}
	out := map[string]bool{}
	tokens := map[string]int{}
	for _, line := range strings.Split(batch10NormalizeNewlines(string(data)), "\n") {
		entry := strings.TrimSpace(line)
		if entry == "" || strings.HasPrefix(entry, "#") {
			continue
		}
		fields := strings.Split(entry, "\t")
		action := strings.TrimSpace(fields[0])
		if len(fields) < 2 {
			continue
		}
		if action != "closed" && action != "refused" {
			continue
		}
		out[driveNudgesNormRecipient(strings.TrimSpace(fields[1]))] = true
		if action == "refused" && len(fields) > 2 {
			token := strings.TrimSpace(fields[2])
			if token != "" {
				bucket := strings.Fields(token)[0]
				tokens[bucket]++
			}
		}
	}
	return out, tokens, true
}

// freeableTabsRecordPathFor renders `<round>.freeable` beside the payload.
func freeableTabsRecordPathFor(drivePath string) string {
	if filepath.Ext(drivePath) == ".drive" {
		return strings.TrimSuffix(drivePath, ".drive") + ".freeable"
	}
	return drivePath + ".freeable"
}

// freeableTabsStaticFailures checks the static contract and reports refused=true when a
// contract file exists but cannot be read.
func freeableTabsStaticFailures(root string) ([]string, bool) {
	roundPath := filepath.Join(root, filepath.FromSlash(freeableTabsRound))
	shapePath := filepath.Join(root, filepath.FromSlash(freeableTabsOutputShape))
	for _, path := range []string{roundPath, shapePath} {
		if _, err := os.Stat(path); err != nil {
			return []string{fmt.Sprintf("%s does not exist -- there is no body to check", path)}, false
		}
	}
	roundData, err := os.ReadFile(roundPath)
	if err != nil {
		return []string{fmt.Sprintf("contract file unreadable: %v", err)}, true
	}
	shapeData, err := os.ReadFile(shapePath)
	if err != nil {
		return []string{fmt.Sprintf("contract file unreadable: %v", err)}, true
	}
	roundStep := string(roundData)
	outputShape := string(shapeData)

	failures := []string{}
	if !strings.Contains(roundStep, freeableTabsRoundLineMarker) {
		failures = append(failures, fmt.Sprintf(
			"%s no longer requires `%s` -- the step would print nothing and a round that "+
				"skipped it would look complete", roundPath, freeableTabsRoundLineMarker))
	}
	if !strings.Contains(roundStep, freeableTabsCheckName) {
		failures = append(failures, fmt.Sprintf(
			"%s no longer runs `%s` -- the 2026-11-12 round queued a reap for a freeable row "+
				"and nothing would have reported it", roundPath, freeableTabsCheckName))
	}
	if !strings.Contains(outputShape, freeableTabsOutputShapeMarker) {
		failures = append(failures, fmt.Sprintf(
			"%s no longer mandates `%s` -- the round may compute the counts and render "+
				"silence", shapePath, freeableTabsOutputShapeMarker))
	}
	return failures, false
}

// freeableTabsTally renders the refusal-token counts, sorted by count desc then bucket, or
// `(none)`.
func freeableTabsTally(tokens map[string]int) string {
	buckets := make([]string, 0, len(tokens))
	for bucket := range tokens {
		buckets = append(buckets, bucket)
	}
	sort.Slice(buckets, func(i, j int) bool {
		if tokens[buckets[i]] != tokens[buckets[j]] {
			return tokens[buckets[i]] > tokens[buckets[j]]
		}
		return buckets[i] < buckets[j]
	})
	if len(buckets) == 0 {
		return "(none)"
	}
	parts := make([]string, 0, len(buckets))
	for _, bucket := range buckets {
		parts = append(parts, fmt.Sprintf("%s=%d", bucket, tokens[bucket]))
	}
	return strings.Join(parts, " · ")
}

// freeableTabsArtifactFailures measures one round's payload against its action record.
func freeableTabsArtifactFailures(drivePath, sentPath string) ([]string, string, bool) {
	data, err := os.ReadFile(drivePath)
	if err != nil {
		return []string{fmt.Sprintf("payload unreadable: %v", err)}, "", true
	}
	rows := freeableTabsRows(batch10NormalizeNewlines(string(data)))
	acted, tokens, ok := freeableTabsActedNames(sentPath)
	if !ok {
		return []string{fmt.Sprintf("action record unreadable: %s", sentPath)}, "", true
	}

	actionable := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.linked && !strings.HasPrefix(row.rowClass, freeableTabsLongWaitClass) {
			actionable = append(actionable, row.name)
		}
	}
	missing := make([]string, 0, len(actionable))
	for _, name := range actionable {
		if !acted[driveNudgesNormRecipient(name)] {
			missing = append(missing, name)
		}
	}
	line := fmt.Sprintf("freeable-tabs: rows %d · linkable %d · acted %d · missing %d · refused: %s",
		len(rows), len(actionable), len(actionable)-len(missing), len(missing),
		freeableTabsTally(tokens))
	if len(missing) > 0 {
		shown := missing
		if len(shown) > 3 {
			shown = shown[:3]
		}
		return []string{fmt.Sprintf(
			"%d freeable row(s) carried a resolved link and no `closed` or `refused` entry: "+
				"%s -- the round listed them and neither closed nor refused them, which is "+
				"the 2026-11-12 defect", len(missing), strings.Join(shown, "; "))}, line, false
	}
	return nil, line, false
}

// freeableTabsParse accepts `--flag <path>` and `--flag=<path>`. An unknown flag or a
// positional argument is an error rather than an absence.
func freeableTabsParse(args []string) (string, string, string) {
	values := map[string]string{"--drive": "", "--record": ""}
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
				"unexpected argument '%s' -- artifact paths must be given as --drive/--record", token)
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
	return values["--drive"], values["--record"], ""
}

// runFreeableTabsActed ports scripts/check-freeable-tabs-acted.py: a drive round must close
// the `FREEABLE TABS` rows it lists, not merely reap them. Exit 0 clean, 1 deficit,
// 2 refused.
func runFreeableTabsActed(root string, args []string, stdout, stderr io.Writer) int {
	drivePath, sentPath, parseError := freeableTabsParse(args)
	failures, staticRefused := freeableTabsStaticFailures(root)
	if parseError != "" {
		fmt.Fprintf(stderr, "check-freeable-tabs-acted: refused -- %s\n", parseError)
		return freeableTabsRefused
	}
	if staticRefused {
		fmt.Fprintln(stderr, "check-freeable-tabs-acted: REFUSED")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return freeableTabsRefused
	}
	if sentPath != "" && drivePath == "" {
		fmt.Fprintln(stderr,
			"check-freeable-tabs-acted: refused -- --record requires --drive: an action record "+
				"cannot be measured against a payload it was not given")
		return freeableTabsRefused
	}

	line := ""
	refused := false
	if drivePath != "" {
		record := sentPath
		if record == "" {
			record = freeableTabsRecordPathFor(drivePath)
		}
		var artifactFailure []string
		artifactFailure, line, refused = freeableTabsArtifactFailures(drivePath, record)
		failures = append(failures, artifactFailure...)
		if line != "" {
			fmt.Fprintln(stdout, line)
		} else if refused {
			fmt.Fprintln(stdout, "freeable-tabs: refused -- see the failures below")
		}
	}

	if refused {
		fmt.Fprintln(stderr, "check-freeable-tabs-acted: REFUSED")
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return freeableTabsRefused
	}

	if len(failures) > 0 {
		fmt.Fprintln(stderr, "check-freeable-tabs-acted: FAIL")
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
		"freeable-tabs-acted ok: the round step names this check and its line, output-shape "+
			"mandates the line, and no freeable row with a resolved link is unclosed (%s)\n", scope)
	return 0
}
