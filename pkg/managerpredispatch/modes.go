// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

const (
	noChangeMarker   = "NO-CHANGE"
	exitNoChange     = 0
	exitChange       = 10
	exitUsage        = 2
	exitStdinTimeout = 3
	exitDivergent    = 10
	exitCallerFormat = 11
	payloadNameProbe = 20
)

var osc8Re = regexp.MustCompile("\x1b\\]8;[^\x07\x1b]*(?:\x07|\x1b\\\\)")

func stripLinks(text string) string {
	return osc8Re.ReplaceAllString(text, "")
}

func readAllStdin(ctx context.Context, stdin io.Reader) (string, error) {
	data, err := io.ReadAll(stdin)
	if err != nil {
		return "", errorsWrapf(ctx, err, "read stdin")
	}
	return string(data), nil
}

func runContentKeys(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) int {
	data, err := readAllStdin(ctx, stdin)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	code := 0
	for _, raw := range splitLines(data) {
		rowPath := strings.TrimSpace(raw)
		if rowPath == "" {
			continue
		}
		key, err := contentKey(ctx, rowPath)
		if err != nil {
			fmt.Fprintf(stderr, "UNREADABLE: %s: %s\n", rowPath, err.Error())
			code = exitUsage
			continue
		}
		fmt.Fprintf(stdout, "%s\t%s\n", key, rowPath)
	}
	return code
}

type trackedPair struct {
	raw  string
	norm string
}

func runWriteTracked(ctx context.Context, subject string, stdin io.Reader, stdout, stderr io.Writer) int {
	data, err := readAllStdin(ctx, stdin)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	rawNames := []string{}
	for _, line := range splitLines(data) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			rawNames = append(rawNames, trimmed)
		}
	}
	pairs := make([]trackedPair, 0, len(rawNames))
	for _, raw := range rawNames {
		pairs = append(pairs, trackedPair{raw: raw, norm: trackedName(raw)})
	}
	seen := map[string]bool{}
	names := []string{}
	for _, pair := range pairs {
		if pair.norm != "" && !seen[pair.norm] {
			seen[pair.norm] = true
			names = append(names, pair.norm)
		}
	}
	if len(names) == 0 {
		why := "nothing on stdin"
		if len(rawNames) > 0 {
			why = "every name on stdin normalised away"
		}
		fmt.Fprintf(stderr,
			"refusing to write an empty tracked set: %s, so the previous file is left unchanged.\n", why)
		return exitUsage
	}
	rewritten := []trackedPair{}
	for _, pair := range pairs {
		if pair.raw != pair.norm {
			rewritten = append(rewritten, pair)
		}
	}
	if len(rewritten) > 0 {
		shown := make([]string, 0, 10)
		for index, pair := range rewritten {
			if index >= 10 {
				break
			}
			shown = append(shown, pyRepr(pair.raw)+" → "+pyRepr(pair.norm))
		}
		more := ""
		if len(rewritten) > 10 {
			more = fmt.Sprintf(" · … and %d more", len(rewritten)-10)
		}
		fmt.Fprintf(stderr,
			"note: normalised %d tracked-set line(s) to the bare stem: %s%s\n",
			len(rewritten), strings.Join(shown, " · "), more)
	}
	path := trackedPath(subject)
	if err := writeFileAtomic(ctx, path, []byte(strings.Join(names, "\n")+"\n")); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, path)
	return 0
}

func runWriteBuckets(
	ctx context.Context,
	vault, subject, runbook string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) int {
	data, err := readAllStdin(ctx, stdin)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	parsed, err := parseJSONValue(ctx, []byte(data))
	if err != nil {
		fmt.Fprintf(stderr, "bucket sets must be JSON: %s\n", err.Error())
		return exitUsage
	}
	declared, declarationErr := declaredBucketNamesFor(ctx, vault, runbook)
	if declarationErr != "" {
		fmt.Fprintln(stderr, declarationErr)
		return exitUsage
	}
	if shapeErr := bucketShapeError(parsed, declared); shapeErr != "" {
		fmt.Fprintln(stderr, shapeErr)
		return exitUsage
	}
	path := bucketsPath(subject)
	if err := writeFileAtomic(ctx, path, []byte(encodeSortedJSON(parsed))); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, path)
	return 0
}

func readStoredVerdicts(ctx context.Context, subject string) *jsonObject {
	data, err := readFileWithLegacy(verdictsPath(subject))
	if err != nil {
		return newJSONObject()
	}
	parsed, err := parseJSONValue(ctx, data)
	if err != nil {
		return newJSONObject()
	}
	if object, ok := parsed.(*jsonObject); ok {
		return object
	}
	return newJSONObject()
}

func runWriteVerdicts(
	ctx context.Context,
	vault, subject string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) int {
	data, err := readAllStdin(ctx, stdin)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	parsed, err := parseJSONValue(ctx, []byte(data))
	if err != nil {
		fmt.Fprintf(stderr, "verdicts must be JSON: %s\n", err.Error())
		return exitUsage
	}
	stored := readStoredVerdicts(ctx, subject)
	if parsedObject, ok := parsed.(*jsonObject); ok {
		index := tasksIndexForWrite(ctx, filepath.Join(vault, tasksDirname), stderr)
		rekeyed, collision, renamed := deriveVerdictNames(parsedObject, index, true, stderr)
		if collision != "" {
			fmt.Fprintf(stderr, "refusing to write these verdicts: %s\n", collision)
			return exitUsage
		}
		rekeyedStored, _, _ := deriveVerdictNames(stored, index, false, stderr)
		if shapeErr := verdictsShapeError(rekeyed, rekeyedStored); shapeErr != "" {
			fmt.Fprintf(stderr, "refusing to write these verdicts: %s\n", shapeErr)
			if len(renamed) > 0 {
				parts := make([]string, 0, len(renamed))
				for _, newKey := range sortedRenamed(renamed) {
					parts = append(parts, pyRepr(newKey)+" ← "+pyRepr(renamed[newKey]))
				}
				fmt.Fprintf(stderr, "  (keys re-keyed onto the task files' own titles: %s)\n",
					strings.Join(parts, ", "))
			}
			return exitUsage
		}
		for _, name := range verdictsGrandfathered(rekeyed, rekeyedStored) {
			fmt.Fprintf(stderr,
				"note: carrying %s forward with no reason — its stored content_key is "+
					"unchanged, so there is no audit to re-derive the auditor's words from\n",
				pyRepr(name))
		}
		parsed = rekeyed
	} else {
		if shapeErr := verdictsShapeError(parsed, stored); shapeErr != "" {
			fmt.Fprintf(stderr, "refusing to write these verdicts: %s\n", shapeErr)
			return exitUsage
		}
	}
	path := verdictsPath(subject)
	if err := writeFileAtomic(ctx, path, []byte(encodeSortedJSON(parsed))); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, path)
	return 0
}

func stagedTrackedNames(subject string) []string {
	data, err := readFileWithLegacy(trackedPath(subject))
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, line := range splitLines(string(data)) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func payloadSharesTrackedName(table string, names []string) bool {
	hay := strings.ToLower(strings.TrimSpace(strings.Join(strings.Fields(stripLinks(table)), " ")))
	if hay == "" {
		return false
	}
	for _, name := range names {
		key := strings.ToLower(strings.TrimSpace(strings.Join(strings.Fields(name), " ")))
		if key == "" {
			continue
		}
		runes := []rune(key)
		probe := key
		if len(runes) > payloadNameProbe {
			probe = string(runes[:payloadNameProbe])
		}
		if probe != "" && strings.Contains(hay, probe) {
			return true
		}
	}
	return false
}

func runWritePayload(ctx context.Context, subject string, stdin io.Reader, stdout, stderr io.Writer) int {
	table, err := readAllStdin(ctx, stdin)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if strings.TrimSpace(table) == "" {
		fmt.Fprintln(stderr,
			"refusing to write an empty payload: nothing on stdin, so the previous file is left unchanged.")
		return exitUsage
	}
	staged := stagedTrackedNames(subject)
	if len(staged) > 0 && !payloadSharesTrackedName(table, staged) {
		fmt.Fprintf(stderr,
			"⛔ refusing to write a payload that shares no name with the staged tracked set "+
				"for %s: the table belongs to another subject. The previous payload is left unchanged.\n",
			pyRepr(subject))
		return exitUsage
	}
	path := payloadPath(subject)
	if err := writeFileAtomic(ctx, path, []byte(stripLinks(table))); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, path)
	return 0
}

func runBlockedVerdicts(ctx context.Context, vault, subject string, stdout, stderr io.Writer) int {
	data, err := readFileWithLegacy(trackedPath(subject))
	if err != nil {
		fmt.Fprintf(stderr, "no staged tracked set to classify (%s)\n", err.Error())
		return exitUsage
	}
	names := []string{}
	for _, line := range splitLines(string(data)) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			names = append(names, trimmed)
		}
	}
	client := vaultAPIClient()
	vaultName := vaultNameOf(vault)
	rows, listErr := client.ListVault(ctx, "task", vaultName)
	if listErr != nil {
		rows = nil
	}
	byName := taskRowsByName(rows)
	byTitle := map[string]pkg.VaultAPIRow{}
	for _, row := range rows {
		byTitle[strings.ToLower(taskNameFromRow(row))] = row
	}
	for _, name := range names {
		row, ok := byName[strings.ToLower(name+".md")]
		if !ok {
			row, ok = byName[strings.ToLower(name)]
		}
		if !ok {
			row, ok = byTitle[strings.ToLower(name)]
		}
		if !ok {
			fmt.Fprintf(stdout, "%s\tunreadable\t\t\n", cell(name))
			continue
		}
		verdict := blockedByVerdictFromRow(row, byName)
		state := "ready"
		if verdict.Blocked {
			state = "blocked"
		}
		fmt.Fprintf(stdout, "%s\t%s\t%s\t%d\n",
			cell(name), state, cell(strings.Join(verdict.Unmet, ", ")), len(verdict.Entries))
	}
	return 0
}

func runStagedDivergence(ctx context.Context, subject string, stdout io.Writer) int {
	divergence, reading := stagedClassificationDivergence(ctx, subject)
	if divergence != "" {
		fmt.Fprintf(stdout, "DIVERGENT %s\n  %s\n", divergence, reading)
		return exitDivergent
	}
	fmt.Fprintf(stdout, "CONSISTENT %s\n", reading)
	return exitNoChange
}

func stagedClassificationDivergence(ctx context.Context, subject string) (string, string) {
	path := statePath(subject)
	if !existsWithLegacy(path) {
		return "", "no store yet — nothing to compare against"
	}
	data, err := readFileWithLegacy(path)
	if err != nil {
		return "", "store unreadable (" + err.Error() + ") — cannot compare"
	}
	parsed, err := parseJSONValue(ctx, data)
	if err != nil {
		return "", "store unreadable (" + err.Error() + ") — cannot compare"
	}
	stored, ok := parsed.(*jsonObject)
	if !ok {
		return "", "store is not an object — cannot compare"
	}
	stagedFrom := bucketsPath(subject)
	if !existsWithLegacy(stagedFrom) {
		return "", "no staged classification this tick"
	}
	stagedData, err := readFileWithLegacy(stagedFrom)
	if err != nil {
		return "staged classification unreadable (" + err.Error() + ")",
			"staged: " + stagedFrom + " (unreadable)"
	}
	stagedParsed, err := parseJSONValue(ctx, stagedData)
	if err != nil {
		return "staged classification unreadable (" + err.Error() + ")",
			"staged: " + stagedFrom + " (unreadable)"
	}
	staged, ok := stagedParsed.(*jsonObject)
	if !ok {
		return "staged classification is not an object", "staged: " + stagedFrom
	}
	recordedAt := "unstated"
	if value, ok := stored.get("recorded_at"); ok && pyTruthy(value) {
		recordedAt = pyString(value)
	}
	storedSetsValue, hasSets := stored.get("bucket_sets")
	storedSets, storedSetsOK := storedSetsValue.(*jsonObject)
	if !hasSets || storedSetsValue == nil || !storedSetsOK {
		return "the store holds no bucket half",
			fmt.Sprintf("staged %d names against a store with none · recorded_at %s",
				countStagedNames(staged), recordedAt)
	}
	if jsonValuesEqual(storedSets, staged) {
		return "", fmt.Sprintf(
			"store and staged classification agree — %d names across %d buckets · recorded_at %s",
			countStagedNames(staged), staged.len(), recordedAt)
	}
	moved := []string{}
	names := map[string]bool{}
	for _, key := range storedSets.keys {
		names[key] = true
	}
	for _, key := range staged.keys {
		names[key] = true
	}
	sortedNames := make([]string, 0, len(names))
	for name := range names {
		sortedNames = append(sortedNames, name)
	}
	sort.Strings(sortedNames)
	for _, name := range sortedNames {
		wasValue, _ := storedSets.get(name)
		nowValue, _ := staged.get(name)
		wasList, wasIsList := wasValue.([]any)
		nowList, nowIsList := nowValue.([]any)
		var wasCount, nowCount *int
		if wasIsList {
			value := len(wasList)
			wasCount = &value
		}
		if nowIsList {
			value := len(nowList)
			nowCount = &value
		}
		differ := (wasCount == nil) != (nowCount == nil) ||
			(wasCount != nil && nowCount != nil && *wasCount != *nowCount) ||
			(wasIsList && nowIsList && !jsonValuesEqual(wasList, nowList))
		if !differ {
			continue
		}
		wasText, nowText := "absent", "absent"
		if wasCount != nil {
			wasText = strconv.Itoa(*wasCount)
		}
		if nowCount != nil {
			nowText = strconv.Itoa(*nowCount)
		}
		moved = append(moved, name+" "+wasText+"→"+nowText)
	}
	return fmt.Sprintf("staged classification differs from the store's in %d bucket(s)", len(moved)),
		strings.Join(moved, " · ") + " · recorded_at " + recordedAt
}

func countStagedNames(object *jsonObject) int {
	total := 0
	for _, value := range object.vals {
		if list, ok := value.([]any); ok {
			total += len(list)
		}
	}
	return total
}

func jsonValuesEqual(left, right any) bool {
	switch leftTyped := left.(type) {
	case nil:
		return right == nil
	case string:
		rightTyped, ok := right.(string)
		return ok && leftTyped == rightTyped
	case bool:
		rightTyped, ok := right.(bool)
		return ok && leftTyped == rightTyped
	case []any:
		rightTyped, ok := right.([]any)
		if !ok || len(leftTyped) != len(rightTyped) {
			return false
		}
		for index := range leftTyped {
			if !jsonValuesEqual(leftTyped[index], rightTyped[index]) {
				return false
			}
		}
		return true
	case *jsonObject:
		rightTyped, ok := right.(*jsonObject)
		if !ok || leftTyped.len() != rightTyped.len() {
			return false
		}
		for _, key := range leftTyped.keys {
			rightValue, has := rightTyped.get(key)
			if !has {
				return false
			}
			if !jsonValuesEqual(leftTyped.vals[key], rightValue) {
				return false
			}
		}
		return true
	default:
		leftText, leftOK := left.(interface{ String() string })
		rightText, rightOK := right.(interface{ String() string })
		if leftOK && rightOK {
			if leftText.String() == rightText.String() {
				return true
			}
			leftNumber, leftErr := strconv.ParseFloat(leftText.String(), 64)
			rightNumber, rightErr := strconv.ParseFloat(rightText.String(), 64)
			return leftErr == nil && rightErr == nil && leftNumber == rightNumber
		}
		return false
	}
}

// classifyDivergence returns the cause label and sentence for a disagreeing pair.
func classifyDivergence(mine, gate map[string]bool, members []string, membersKnown bool) (string, string) {
	onlyMine := map[string]bool{}
	for name := range mine {
		if !gate[name] {
			onlyMine[name] = true
		}
	}
	onlyGate := map[string]bool{}
	for name := range gate {
		if !mine[name] {
			onlyGate[name] = true
		}
	}
	if !membersKnown {
		return "unclassified",
			"the page's declared membership could not be read, so the shape is " +
				"unclassified and neither side is exonerated"
	}
	memberSet := map[string]bool{}
	for _, member := range members {
		memberSet[member] = true
	}
	onlyMineWithinMembers := true
	for name := range onlyMine {
		if !memberSet[name] {
			onlyMineWithinMembers = false
			break
		}
	}
	if len(onlyGate) == 0 && onlyMineWithinMembers {
		return "healthy", fmt.Sprintf(
			"caller-only is within the %d declared member(s) and gate-only is empty — "+
				"the known healthy asymmetry, not a divergence", len(memberSet))
	}
	if len(mine) > 0 && len(gate) > 0 && !intersectsSet(mine, gate) {
		return "caller-format",
			"the two sets share no name at all — two independently-derived memberships " +
				"cannot each hold every name the other lacks, so this is a caller-side format " +
				"error (suffixes, casing, or an extractor that kept a description tail), not a " +
				"membership disagreement"
	}
	if len(onlyGate) > 0 && onlyMineWithinMembers {
		return "caller-scan-suspect",
			"the caller carries nothing beyond the declared membership while the gate " +
				"carries names it lacks — the caller's scan is the side more likely wrong: it " +
				"dropped something"
	}
	if len(onlyGate) == 0 {
		return "caller-overshoot",
			"the caller carries names the gate does not, beyond the declared membership — " +
				"the caller's scan is too large, or the gate's snapshot is a refresh behind"
	}
	return "both-sides-moved",
		"the caller carries names beyond the declared membership and the gate carries " +
			"names the caller lacks — neither side is exonerated"
}

func intersectsSet(left, right map[string]bool) bool {
	for name := range left {
		if right[name] {
			return true
		}
	}
	return false
}

func runCompareTracked(
	ctx context.Context,
	vault, subject string,
	heal bool,
	stdout, stderr io.Writer,
) int {
	mine, ok := loadCompareTracked(subject, stderr)
	if !ok {
		return exitUsage
	}
	snap := loopSnapshotPath(vault, subject)
	snapObject, gate, code, ok := loadCompareSnapshot(ctx, snap, mine, stdout)
	if !ok {
		return code
	}
	onlyMine := sortedSetDifference(mine, gate)
	onlyGate := sortedSetDifference(gate, mine)
	fmt.Fprintf(stdout, "COMPARE caller %d names · gate %d names\n", len(mine), len(gate))
	if len(onlyMine) == 0 && len(onlyGate) == 0 {
		fmt.Fprintln(stdout, "  memberships identical")
		if heal {
			fmt.Fprintf(stdout, "✅ TRACKED complete — %d names, missing 0, extra 0\n", len(gate))
		}
		return exitNoChange
	}
	members, membersKnown := resolveSubjectMembers(ctx, vault, subject, stderr)
	kind, sentence := classifyDivergence(mine, gate, members, membersKnown)
	scannedAt := compareScannedAt(trackedPath(subject))
	recordedAt := compareRecordedAt(snapObject)
	fmt.Fprintf(stdout,
		"  reading: caller-only %d · gate-only %d · gate snapshot last digest change %s · "+
			"caller scan written %s\n",
		len(onlyMine), len(onlyGate), recordedAt, scannedAt)
	if heal {
		extra := compareExtra(onlyMine, members, membersKnown)
		fmt.Fprintf(stdout,
			"  TRACKED missing %d · extra %d — missing is against the gate's %d-name membership\n",
			len(onlyGate), extra, len(gate))
	}
	return renderCompareVerdict(
		ctx, trackedPath(subject), heal, kind, sentence,
		mine, gate, onlyMine, onlyGate, stdout, stderr)
}

func loadCompareTracked(subject string, stderr io.Writer) (map[string]bool, bool) {
	data, err := readFileWithLegacy(trackedPath(subject))
	if err != nil {
		fmt.Fprintf(stderr, "no staged tracked set to compare (%s)\n", err.Error())
		return nil, false
	}
	mine := map[string]bool{}
	for _, line := range splitLines(string(data)) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			mine[trimmed] = true
		}
	}
	return mine, true
}

func loadCompareSnapshot(
	ctx context.Context,
	snap string,
	mine map[string]bool,
	stdout io.Writer,
) (*jsonObject, map[string]bool, int, bool) {
	snapData, err := os.ReadFile(snap)
	if err != nil {
		fmt.Fprintf(stdout, "COMPARE unavailable — %s unreadable (%s)\n", snap, err.Error())
		fmt.Fprintf(stdout, "  caller %d names · gate unknown — NOT compared\n", len(mine))
		return nil, nil, exitDivergent, false
	}
	snapParsed, err := parseJSONValue(ctx, snapData)
	if err != nil {
		fmt.Fprintf(stdout, "COMPARE unavailable — %s unreadable (%s)\n", snap, err.Error())
		fmt.Fprintf(stdout, "  caller %d names · gate unknown — NOT compared\n", len(mine))
		return nil, nil, exitDivergent, false
	}
	snapObject, ok := snapParsed.(*jsonObject)
	if !ok {
		fmt.Fprintf(stdout, "COMPARE unavailable — %s unreadable (snapshot is not an object)\n", snap)
		fmt.Fprintf(stdout, "  caller %d names · gate unknown — NOT compared\n", len(mine))
		return nil, nil, exitDivergent, false
	}
	gate := snapshotMembership(snapObject)
	if len(gate) == 0 {
		fmt.Fprintf(stdout, "COMPARE unavailable — %s carries no `tasks` membership\n", snap)
		fmt.Fprintf(stdout, "  caller %d names · gate 0 — NOT compared\n", len(mine))
		return nil, nil, exitDivergent, false
	}
	return snapObject, gate, 0, true
}

func snapshotMembership(snapObject *jsonObject) map[string]bool {
	gate := map[string]bool{}
	tasksValue, ok := snapObject.get("tasks")
	if !ok || tasksValue == nil {
		return gate
	}
	switch typed := tasksValue.(type) {
	case *jsonObject:
		for _, key := range typed.keys {
			gate[key] = true
		}
	case []any:
		for _, item := range typed {
			if text, ok := item.(string); ok {
				gate[text] = true
			}
		}
	case string:
		for _, r := range typed {
			gate[string(r)] = true
		}
	}
	return gate
}

func compareScannedAt(trackedFile string) string {
	info, err := os.Stat(trackedFile)
	if err != nil {
		if legacy := legacyPathFor(trackedFile); legacy != "" {
			if legacyInfo, legacyErr := os.Stat(legacy); legacyErr == nil {
				info, err = legacyInfo, nil
			}
		}
	}
	if err != nil {
		return "unstated"
	}
	return info.ModTime().In(time.Local).Format("2006-01-02T15:04:05-07:00")
}

func compareRecordedAt(snapObject *jsonObject) string {
	if value, ok := snapObject.get("recorded_at"); ok && pyTruthy(value) {
		return pyString(value)
	}
	return "unstated"
}

func compareExtra(onlyMine []string, members []string, membersKnown bool) int {
	if !membersKnown {
		return len(onlyMine)
	}
	memberSet := map[string]bool{}
	for _, member := range members {
		memberSet[member] = true
	}
	extra := 0
	for _, name := range onlyMine {
		if !memberSet[name] {
			extra++
		}
	}
	return extra
}

func renderCompareVerdict(
	ctx context.Context,
	trackedFile string,
	heal bool,
	kind, sentence string,
	mine, gate map[string]bool,
	onlyMine, onlyGate []string,
	stdout, stderr io.Writer,
) int {
	if kind == "healthy" {
		fmt.Fprintf(stdout, "✅ COMPARE healthy — %s\n", sentence)
		return exitNoChange
	}
	if kind == "caller-scan-suspect" && heal {
		fmt.Fprintf(stdout, "⚠️ DIVERGENCE (%s): %s\n", kind, sentence)
		healedSet := map[string]bool{}
		for name := range mine {
			healedSet[name] = true
		}
		for name := range gate {
			healedSet[name] = true
		}
		healed := make([]string, 0, len(healedSet))
		for name := range healedSet {
			healed = append(healed, name)
		}
		sort.Strings(healed)
		if err := writeFileAtomic(ctx, trackedFile, []byte(strings.Join(healed, "\n")+"\n")); err != nil {
			fmt.Fprintln(stderr, err)
			return exitDivergent
		}
		fmt.Fprintf(stdout, "REFRESHED tracked set %d → %d (+%d): %s\n",
			len(mine), len(healed), len(onlyGate), strings.Join(onlyGate, " · "))
		fmt.Fprintf(stdout, "✅ TRACKED complete — %d names, missing 0, extra 0\n", len(healed))
		return exitNoChange
	}
	if kind == "caller-format" {
		fmt.Fprintf(stdout, "⛔ COMPARE caller-format — %s\n", sentence)
		printDivergenceNames(stdout, "caller-only", onlyMine)
		printDivergenceNames(stdout, "gate-only", onlyGate)
		return exitCallerFormat
	}
	fmt.Fprintf(stdout, "⚠️ DIVERGENCE (%s): %s\n", kind, sentence)
	printDivergenceNames(stdout, "caller-only", onlyMine)
	printDivergenceNames(stdout, "gate-only", onlyGate)
	return exitDivergent
}

func resolveSubjectMembers(ctx context.Context, vault, subject string, stderr io.Writer) ([]string, bool) {
	_, members, err := resolveSubject(ctx, vault, subject)
	if err != nil {
		fmt.Fprintf(stderr, "  declared membership unreadable (%s)\n", err.Error())
		return nil, false
	}
	return members, true
}

func printDivergenceNames(stdout io.Writer, label string, names []string) {
	limit := len(names)
	if limit > 10 {
		limit = 10
	}
	for _, name := range names[:limit] {
		fmt.Fprintf(stdout, "  %s: %s\n", label, name)
	}
	if len(names) > 10 {
		fmt.Fprintf(stdout, "  … and %d more %s\n", len(names)-10, label)
	}
}

func sortedSetDifference(left, right map[string]bool) []string {
	out := []string{}
	for name := range left {
		if !right[name] {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
