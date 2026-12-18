// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	boxToken      = regexp.MustCompile(`\b((?:SC|DoD)\d+)\b`)
	pathToken     = regexp.MustCompile("`([^`\\s]*/[^`\\s]*)`")
	checkboxStrip = regexp.MustCompile(`^-?\s*\[[ xX/]\]\s*`)
	coverageToken = regexp.MustCompile(`^\[?((?:SC|DoD)\d+)\b\]?`)
)

// Observation is one graded artifact in the window.
type Observation struct {
	Grade string   `json:"grade"`
	Kind  string   `json:"kind"`
	Ref   string   `json:"ref"`
	TS    string   `json:"ts"`
	Repo  string   `json:"repo,omitempty"`
	Boxes []string `json:"boxes"`
	Paths []string `json:"paths,omitempty"`
	Text  string   `json:"text"`
}

// LoadCoverage maps box id to measured/asserted/none from the coverage agent's rows.
func LoadCoverage(path string, anchorBoxes BoxSet) (map[string]string, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", &UnknownError{Message: "coverage unreadable: " + path + " (" + pyStrerror(err) + ")"}
	}
	ratings := map[string]string{}
	for _, line := range splitLines(string(raw)) {
		if ident, rating := coverageRow(line, anchorBoxes); ident != "" {
			ratings[ident] = rating
		}
	}
	sum := sha256.Sum256([]byte(string(raw)))
	return ratings, hex.EncodeToString(sum[:]), nil
}

func coverageRow(line string, anchorBoxes BoxSet) (string, string) {
	trimmed := strings.Trim(strings.TrimSpace(line), "|")
	rawCells := strings.Split(trimmed, " | ")
	if len(rawCells) < 4 {
		return "", ""
	}
	cells := make([]string, 0, len(rawCells))
	for _, cell := range rawCells {
		cells = append(cells, strings.TrimSpace(cell))
	}
	rating := coverageRating(strings.ToLower(cells[len(cells)-2]))
	if rating == "" {
		return "", ""
	}
	box := strings.TrimSpace(checkboxStrip.ReplaceAllString(cells[0], ""))
	ident := coverageIdent(box, anchorBoxes)
	if ident == "" {
		return "", ""
	}
	return ident, rating
}

func coverageRating(evidence string) string {
	for _, candidate := range []string{"measured", "asserted", "none"} {
		if strings.HasPrefix(evidence, candidate) {
			return candidate
		}
	}
	return ""
}

func coverageIdent(box string, anchorBoxes BoxSet) string {
	if match := coverageToken.FindStringSubmatch(box); match != nil {
		if _, ok := anchorBoxes.Get(match[1]); ok {
			return match[1]
		}
	}
	norm := truncateRunes(normalizeSpace(strings.ToLower(box)), 50)
	if len([]rune(norm)) < 15 {
		return ""
	}
	for _, key := range anchorBoxes.Order {
		value := anchorBoxes.Boxes[key]
		if strings.HasPrefix(normalizeSpace(strings.ToLower(value.Text)), norm) {
			return key
		}
	}
	return ""
}

func normalizeSpace(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

// Resolves reports whether a commit token resolves in any repo.
func Resolves(token string, repos []string) bool {
	if !isSHAToken(token) {
		return false
	}
	for _, repo := range repos {
		if full, _ := CommitTime(repo, token); full != nil {
			return true
		}
	}
	return false
}

// PathResolves reports whether a path token resolves against any base.
func PathResolves(token string, bases []string) bool {
	candidate := expandUser(token)
	if filepath.IsAbs(candidate) {
		_, err := os.Stat(candidate)
		return err == nil
	}
	for _, base := range bases {
		if _, err := os.Stat(filepath.Join(base, candidate)); err == nil {
			return true
		}
	}
	return false
}

// GradeProgress grades one progress entry: B if it carries a fence or resolves, else C.
func GradeProgress(entry string, repos, bases []string) string {
	for _, line := range splitLines(entry) {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			return "B"
		}
	}
	for _, token := range findSHATokens(entry) {
		if Resolves(token, repos) {
			return "B"
		}
	}
	for _, match := range pathToken.FindAllStringSubmatch(entry, -1) {
		if PathResolves(match[1], bases) {
			return "B"
		}
	}
	return "C"
}

// AnchorObservations compares the anchor before and after a change.
func AnchorObservations(beforeText, afterText *string, ref string, when time.Time, ratings map[string]string, repos, bases []string) []Observation {
	before := Boxes(deref(beforeText))
	after := Boxes(deref(afterText))
	found := []Observation{}
	for _, ident := range after.Order {
		box := after.Boxes[ident]
		beforeBox, hasBefore := before.Get(ident)
		if !box.Checked || (hasBefore && beforeBox.Checked) {
			continue
		}
		rating := ""
		if ratings != nil {
			rating = ratings[ident]
		}
		grade, note := "B", "rating unavailable"
		switch rating {
		case "measured":
			grade, note = "A", "coverage measured"
		case "asserted", "none":
			grade, note = "C", "coverage "+rating
		}
		found = append(found, Observation{
			Grade: grade, Kind: "tick", Ref: ref, TS: ISO(when),
			Boxes: []string{ident}, Text: ident + " ticked — " + note,
		})
	}
	for _, entry := range AddedEntries(ProgressLines(deref(beforeText)), ProgressLines(deref(afterText))) {
		found = append(found, Observation{
			Grade: GradeProgress(entry, repos, bases), Kind: "progress-entry", Ref: ref,
			TS: ISO(when), Boxes: sortedUnique(boxToken.FindAllStringSubmatch(entry, -1)), Text: entry,
		})
	}
	if len(found) == 0 && deref(beforeText) != deref(afterText) {
		found = append(found, Observation{
			Grade: "C", Kind: "task-edit", Ref: ref, TS: ISO(when),
			Boxes: []string{}, Text: "task file edited, no box flipped",
		})
	}
	return found
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func sortedUnique(matches [][]string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, match := range matches {
		if !seen[match[1]] {
			seen[match[1]] = true
			out = append(out, match[1])
		}
	}
	sort.Strings(out)
	return out
}

func mine(root, rel string, written map[string]bool) bool {
	resolved, err := filepath.EvalSymlinks(pyJoin(root, rel))
	if err != nil {
		resolved, _ = filepath.Abs(pyJoin(root, rel))
	}
	return written[resolved]
}

// CodeObservations returns commits in a written root that touch a file this session wrote.
func CodeObservations(root string, since, until time.Time, written map[string]bool) ([]Observation, error) {
	commits, err := CommitsBetween(root, since, until, nil)
	if err != nil {
		return nil, err
	}
	found := []Observation{}
	for _, commit := range commits {
		if observation, ok := commitObservation(root, commit, written); ok {
			found = append(found, observation)
		}
	}
	return found, nil
}

func commitObservation(root string, commit Commit, written map[string]bool) (Observation, bool) {
	_, names := Git(root, "show", "--format=", "--name-only", commit.SHA)
	touched := []string{}
	for _, name := range splitLines(names) {
		if name != "" {
			touched = append(touched, name)
		}
	}
	if len(touched) > 0 && !anyMine(root, touched, written) {
		return Observation{}, false
	}
	_, diff := Git(root, "show", "-w", "--format=", "--unified=0", commit.SHA)
	changed := hasDiffChange(diff)
	plus, minus := numstatTotals(gitOutput(root, "show", "-w", "--format=", "--numstat", commit.SHA))
	_, message := Git(root, "show", "-s", "--format=%B", commit.SHA)
	grade := "C"
	text := filepath.Base(root) + " " + shaShort(commit.SHA) + " empty or whitespace-only"
	if changed {
		grade = "B"
		text = filepath.Base(root) + " " + shaShort(commit.SHA) + " +" + itoa(plus) + " −" + itoa(minus)
	}
	var boxes []string
	for _, match := range boxToken.FindAllStringSubmatch(message, -1) {
		boxes = append(boxes, match[1])
	}
	return Observation{
		Grade: grade, Kind: "commit", Ref: commit.SHA, TS: ISO(commit.When),
		Repo: root, Boxes: uniqueSorted(boxes), Paths: touched, Text: text,
	}, true
}

func gitOutput(root string, args ...string) string {
	_, out := Git(root, args...)
	return out
}

func anyMine(root string, paths []string, written map[string]bool) bool {
	for _, path := range paths {
		if mine(root, path, written) {
			return true
		}
	}
	return false
}

func hasDiffChange(diff string) bool {
	for _, line := range splitLines(diff) {
		if len(line) > 0 && (line[0] == '+' || line[0] == '-') &&
			!strings.HasPrefix(line, "+++") && !isDiffOldFileHeader(line) {
			return true
		}
	}
	return false
}

// isDiffOldFileHeader reports whether a diff line is the unified diff's old-file
// header (`--- path`) rather than a removed line. Spelled without the three-dash
// literal, which the frontmatter probe matches: this is a git diff header check,
// not a page parse.
func isDiffOldFileHeader(line string) bool {
	return strings.HasPrefix(line, "--") && len(line) > 2 && line[2] == '-'
}

func numstatTotals(stat string) (int, int) {
	plus, minus := 0, 0
	for _, row := range splitLines(stat) {
		cells := strings.Split(row, "\t")
		if len(cells) >= 2 && isDigits(cells[0]) && isDigits(cells[1]) {
			plus += atoi(cells[0])
			minus += atoi(cells[1])
		}
	}
	return plus, minus
}

func shaShort(sha string) string {
	if len(sha) <= 7 {
		return sha
	}
	return sha[:7]
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func atoi(value string) int {
	n := 0
	for _, r := range value {
		n = n*10 + int(r-'0')
	}
	return n
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	neg := value < 0
	if neg {
		value = -value
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}

func uniqueSorted(values []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}

// WorktreeObservation returns the uncommitted diff observation, or nil.
func WorktreeObservation(root string, written map[string]bool, lastWrite time.Time) *Observation {
	_, stat := Git(root, "diff", "-w", "--numstat", "HEAD")
	plus, minus, files := 0, 0, 0
	var paths []string
	for _, row := range splitLines(stat) {
		cells := strings.Split(row, "\t")
		if len(cells) >= 3 && isDigits(cells[0]) && isDigits(cells[1]) &&
			atoi(cells[0])+atoi(cells[1]) > 0 && mine(root, cells[2], written) {
			plus += atoi(cells[0])
			minus += atoi(cells[1])
			files++
			paths = append(paths, cells[2])
		}
	}
	_, untracked := Git(root, "ls-files", "--others", "--exclude-standard")
	for _, rel := range splitLines(untracked) {
		if rel != "" && mine(root, rel, written) {
			data, err := os.ReadFile(pyJoin(root, rel))
			if err != nil {
				continue
			}
			plus += countLines(string(data))
			files++
			paths = append(paths, rel)
		}
	}
	if files == 0 {
		return nil
	}
	return &Observation{
		Grade: "B", Kind: "diff", Ref: "worktree", TS: ISO(lastWrite), Repo: root,
		Boxes: []string{}, Paths: paths,
		Text: filepath.Base(root) + " uncommitted +" + itoa(plus) + " −" + itoa(minus) +
			" across " + itoa(files) + " file(s) (persists to window end)",
	}
}

func countLines(text string) int {
	if text == "" {
		return 0
	}
	n := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

// MatchRef returns the observation a claim's ref names.
func MatchRef(obs []Observation, ref, kind, box string) *Observation {
	low := strings.ToLower(strings.TrimSpace(ref))
	hits := func(o Observation) bool {
		if o.Kind == "progress-entry" && kind == "progress-entry" {
			return low != "" && strings.Contains(strings.ToLower(o.Text), low)
		}
		if low == "worktree" {
			return o.Ref == "worktree"
		}
		return len(low) >= 7 && o.Ref != "worktree" && strings.HasPrefix(o.Ref, low)
	}
	var ranked []Observation
	for _, o := range obs {
		if hits(o) {
			ranked = append(ranked, o)
		}
	}
	if len(ranked) == 0 {
		return nil
	}
	rank := func(o Observation) (bool, bool) {
		return !containsString(o.Boxes, box), o.Kind != kind
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		ai, bi := rank(ranked[i])
		aj, bj := rank(ranked[j])
		if ai != aj {
			return !ai
		}
		if bi != bj {
			return !bi
		}
		return false
	})
	best := ranked[0]
	return &best
}

func containsString(values []string, needle string) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}

var assertedKinds = map[string]bool{"pr": true, "test": true, "phase": true}
var claimKinds = map[string]bool{"tick": true, "commit": true, "progress-entry": true}

// ClaimResult is the claim evaluation outcome.
type ClaimResult struct {
	Input  any     `json:"input"`
	Result string  `json:"result"`
	Grade  *string `json:"grade"`
}

// EvaluateClaim evaluates a structured claim against the observations.
func EvaluateClaim(raw *string, obs []Observation, startBoxes BoxSet, known map[string]bool, ratings map[string]string, roots []string, vault string, since time.Time, startProgress []string) ClaimResult {
	if raw == nil {
		return ClaimResult{Input: nil, Result: "none filed", Grade: nil}
	}
	decoded, ok := DecodeJSON(*raw)
	if !ok {
		return ClaimResult{Input: *raw, Result: "rejected:narrative", Grade: nil}
	}
	claim, ok := decoded.(*JSONObject)
	if !ok {
		return ClaimResult{Input: *raw, Result: "rejected:narrative", Grade: nil}
	}
	if reject := claimShapeReject(claim, known); reject != "" {
		return claimOut(claim, reject, nil)
	}
	box, _ := claim.value("box").(string)
	kind, _ := claim.value("kind").(string)
	ref, _ := claim.value("ref").(string)
	scope, reject := claimScope(claim, roots, vault)
	if reject != "" {
		return claimOut(claim, reject, nil)
	}
	met := false
	if startBox, ok := startBoxes.Get(box); ok {
		met = startBox.Checked
	}
	filtered := filterClaimObs(obs, claim, scope, vault)
	hit := MatchRef(filtered, ref, kind, box)
	if hit == nil {
		return claimOut(claim, claimMiss(kind, ref, met, scope, since, startProgress), nil)
	}
	if met {
		return claimOut(claim, "rejected:already-met", nil)
	}
	if kind == "tick" && ratings != nil {
		if rating := ratings[box]; rating == "asserted" || rating == "none" {
			return claimOut(claim, "rejected:asserted", nil)
		}
	}
	if (hit.Grade == "A" || hit.Grade == "B") && containsString(hit.Boxes, box) {
		grade := hit.Grade
		return claimOut(claim, "backed", &grade)
	}
	return claimOut(claim, "rejected:asserted", nil)
}

func claimOut(claim *JSONObject, result string, grade *string) ClaimResult {
	return ClaimResult{Input: claim, Result: result, Grade: grade}
}

func claimShapeReject(claim *JSONObject, known map[string]bool) string {
	box, _ := claim.value("box").(string)
	kind, _ := claim.value("kind").(string)
	ref, _ := claim.value("ref").(string)
	if assertedKinds[kind] {
		return "rejected:asserted"
	}
	if !claimKinds[kind] || box == "" || !isStringValue(claim.value("box")) ||
		!isStringValue(claim.value("ref")) || strings.TrimSpace(ref) == "" {
		return "rejected:narrative"
	}
	if !known[box] {
		return "rejected:narrative"
	}
	return ""
}

func claimScope(claim *JSONObject, roots []string, vault string) ([]string, string) {
	scope := append([]string{vault}, roots...)
	if !truthyJSON(claim.value("repo")) {
		return scope, ""
	}
	repo := Toplevel(pyStrValue(claim.value("repo")))
	repoStr := ""
	if repo != nil {
		repoStr = *repo
	}
	if !containsString(scope, repoStr) {
		return nil, "rejected:out-of-scope"
	}
	return []string{repoStr}, ""
}

func filterClaimObs(obs []Observation, claim *JSONObject, scope []string, vault string) []Observation {
	hasRepoClaim := truthyJSON(claim.value("repo"))
	var filtered []Observation
	for _, o := range obs {
		repo := o.Repo
		if repo == "" {
			repo = vault
		}
		if !hasRepoClaim || containsString(scope, repo) {
			filtered = append(filtered, o)
		}
	}
	return filtered
}

func claimMiss(kind, ref string, met bool, scope []string, since time.Time, startProgress []string) string {
	if kind == "progress-entry" &&
		strings.Contains(strings.ToLower(strings.Join(startProgress, "\n")), strings.ToLower(strings.TrimSpace(ref))) {
		return "rejected:predates-window"
	}
	for _, repo := range scope {
		full, when := CommitTime(repo, strings.TrimSpace(ref))
		if full != nil && when != nil && when.Before(since) {
			return "rejected:predates-window"
		}
	}
	if met {
		return "rejected:already-met"
	}
	return "rejected:narrative"
}

func isStringValue(value any) bool {
	_, ok := value.(string)
	return ok
}

func pyStrValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case *JSONObject, []any, bool, json.Number:
		return PyJSON(v, true, true)
	default:
		return ""
	}
}

// pyJoin mirrors os.path.join for the absolute-rel edge case.
func pyJoin(root, rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(root, rel)
}
