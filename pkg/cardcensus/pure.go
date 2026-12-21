// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package cardcensus classifies the attention store's cards.
package cardcensus

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/operatorwords"
)

// ParseTS reads a store RFC3339 stamp, or nil when unparseable.
//
// ⚠️ **A stamp with no zone is assumed UTC, never local.** The store writes UTC; reading a
// zone-less value as local time would shift every age by the operator's offset and make a
// fresh card look hours old (or hours younger) depending on where the machine sits.
func ParseTS(value string) *time.Time {
	if value == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, strings.Replace(value, "Z", "+00:00", 1))
	if err == nil {
		return &parsed
	}
	// ⚠️ Python's `fromisoformat` accepts a BARE DATE and a zone-less timestamp; RFC3339
	// requires both a time and an offset. `--start 2026-12-13` is a documented invocation,
	// so the loose forms are tried in turn rather than refusing a valid flag.
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if loose, err := time.Parse(layout, value); err == nil {
			utc := loose.UTC()
			return &utc
		}
	}
	return nil
}

// PayloadText is the card's payload as text, for matching only. Never written to disk.
func PayloadText(item map[string]any) string {
	payload, ok := item["payload"]
	if !ok || payload == nil {
		return ""
	}
	if text, ok := payload.(string); ok {
		return text
	}
	// ⚠️ Python's `json.dumps` default separators are `", "` and `": "`. Go's
	// `json.Marshal` emits neither space, so `{"a":1}` would not match a payload the
	// Python rendered as `{"a": 1}` — and this text exists to be MATCHED against.
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		return ""
	}
	return pythonSeparators(strings.TrimSuffix(buffer.String(), "\n"))
}

// ClassifyText is payload + option labels/descriptions, for matching only.
func ClassifyText(item map[string]any) string {
	parts := []string{PayloadText(item)}
	options, _ := item["options"].([]any)
	for _, raw := range options {
		option, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		parts = append(parts, textOf(option["label"]), textOf(option["description"]))
	}
	return strings.Join(parts, " ")
}

// textOf renders a value the way Python's `str()` would for a label.
func textOf(value any) string {
	if value == nil {
		return "None"
	}
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// Percentile is the NEAREST-RANK percentile over a non-empty list.
//
// ⚠️ **Nearest-rank, not interpolated.** `p90` of 1..10 is **9**, not 9.1 — an interpolated
// percentile would report a latency no request had, and a p90 that names a real card is what
// makes the number checkable against the store.
func Percentile(values []float64, fraction float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	ordered := append([]float64{}, values...)
	sort.Float64s(ordered)
	index := int(math.RoundToEven(fraction * float64(len(ordered)-1)))
	if index < 0 {
		index = 0
	}
	if index > len(ordered)-1 {
		index = len(ordered) - 1
	}
	result := ordered[index]
	return &result
}

// pythonSeparators inserts the space Python's `json.dumps` puts after `:` and `,` OUTSIDE
// string literals.
//
// ⚠️ **Not a cosmetic difference.** This text is matched against payloads the Python
// rendered, so `{"a":1}` and `{"a": 1}` are different strings and one of them fails to
// match. A blanked-out `strings.ReplaceAll` would corrupt any name containing a colon.
func pythonSeparators(encoded string) string {
	var out strings.Builder
	inString := false
	escaped := false
	for _, char := range encoded {
		if escaped {
			out.WriteRune(char)
			escaped = false
			continue
		}
		if char == '\\' && inString {
			out.WriteRune(char)
			escaped = true
			continue
		}
		if char == '"' {
			inString = !inString
			out.WriteRune(char)
			continue
		}
		if !inString && (char == ':' || char == ',') {
			out.WriteRune(char)
			out.WriteRune(' ')
			continue
		}
		out.WriteRune(char)
	}
	return out.String()
}

// AnswererSurfaces are the bounded surface labels `answered_by` may name.
var AnswererSurfaces = []string{
	"attention-board", "attention-watch-auto", "fleet-manager", "goal-manager",
	"topic-manager", "manager", "supervisor", "operator", "session",
}

// ItemsOf is the item list from a store read, tolerating a bare list or a wrapper.
func ItemsOf(payload any) []map[string]any {
	switch typed := payload.(type) {
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, raw := range typed {
			if item, ok := raw.(map[string]any); ok {
				out = append(out, item)
			}
		}
		return out
	case map[string]any:
		if items, ok := typed["items"].([]any); ok {
			return ItemsOf(items)
		}
	}
	return nil
}

// TSOf is the card's ordering timestamp: asked_at, else created_at, else nil.
func TSOf(item map[string]any) *time.Time {
	if asked := ParseTS(textOf(item["asked_at"])); asked != nil {
		return asked
	}
	return ParseTS(textOf(item["created_at"]))
}

// AnswererSurface is a bounded surface label for `answered_by` — never the raw string.
//
// ⚠️ **A raw string would carry whatever a caller wrote**, including a session id or a
// free-text note, into a report. The prefix match (`goal-manager:abc`) is what lets a
// caller qualify the surface without escaping the bounded set.
func AnswererSurface(item map[string]any) string {
	// ⚠️ `or ""`, not `str()`: Python's `item.get("answered_by") or ""` turns a nil into
	// the empty string, and the empty string is `<unanswered>`. Using `textOf` here would
	// yield the literal "None" and report an unanswered card as `other`.
	raw := strings.ToLower(strings.TrimSpace(rawText(item["answered_by"])))
	if raw == "" {
		return "<unanswered>"
	}
	for _, surface := range AnswererSurfaces {
		if raw == surface || strings.HasPrefix(raw, surface+":") ||
			strings.HasPrefix(raw, surface+" ") {
			return surface
		}
	}
	return "other"
}

// RoutingReasons are the `routing_reason` values the attention store stamps — the
// closed enum `bborbe/attention-controller` `pkg/attention-routing-reason.go`
// declares. Mirrored here so the census reports a bounded split rather than
// whatever text a store response carries.
//
// ⚠️ The census MAY read `routing_reason` where it may not read `answered_by`: a
// stored reason is a CAUSE — the resolver branch that chose the card's target —
// not an outcome, and it is written by the store itself, never by a producer.
var RoutingReasons = []string{
	"operator-only-request", "no-resolver-attached", "no-producer-named",
	"approve-operator-word", "approve-script-file", "approve-no-command",
	"approve-classifier-unavailable", "approve-classifier-operator",
	"operator-tier-form", "permission-tier-not-manager",
	"permission-question-operator-tier",
	"ownership-ledger-error", "fleet-reserved-for-operator",
	"ownership-no-scope", "ownership-resolved-operator",
	"ownership-unreported", "resolved",
}

// RoutingReasonOf is the bounded routing-reason bucket for a card: one of
// RoutingReasons, `<absent>` when the card carries none (every card minted
// before the field existed), or `<other>` for a value outside the enum.
func RoutingReasonOf(item map[string]any) string {
	raw := strings.ToLower(strings.TrimSpace(rawText(item["routing_reason"])))
	if raw == "" {
		return "<absent>"
	}
	for _, reason := range RoutingReasons {
		if raw == reason {
			return reason
		}
	}
	return "<other>"
}

// WaitSeconds is the answered wait in seconds, or nil when unanswered / unparseable.
//
// ⚠️ **Clamped at 0, never negative.** A clock skew between the writer and the reader can
// make `answered_at` precede `asked_at`; a negative wait would drag an average down and
// hide a real slow card.
func WaitSeconds(item map[string]any) *float64 {
	asked := TSOf(item)
	answered := ParseTS(textOf(item["answered_at"]))
	if asked == nil || answered == nil {
		return nil
	}
	seconds := answered.Sub(*asked).Seconds()
	if seconds < 0 {
		seconds = 0
	}
	return &seconds
}

// rawText is a value as a plain string, with nil and absent both "".
func rawText(value any) string {
	text, _ := value.(string)
	return text
}

// uuidPattern is the shape a session id must have to be looked up at all.
var uuidPattern = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IsManagerSession reports whether `sid` is a registered manager session.
//
// ⚠️ **Absence is the signal: a session with no file is a WORKER, and a read failure must
// never promote a worker into the producer class.** The uuid gate runs first so a malformed
// id cannot probe the filesystem at all.
func IsManagerSession(sid string, exists func(path string) bool) bool {
	if !uuidPattern.MatchString(sid) {
		return false
	}
	return exists(sid + ".json")
}

// ProducerClass is `manager-produced` / `cron-produced`, or "" for a worker's card.
//
// ⚠️ **`producer_kind` names `manager` and `cron` directly; a manager SESSION is filed as
// `session`**, so it is resolved through the worker-manager registry by its `producer_id`.
// Never resolve by `target` or by the anchor page — the census's ledger carries no tier, and
// keying role on the anchor **exported the fleet manager as a worker** (measured 2026-11-11).
func ProducerClass(item map[string]any, exists func(path string) bool) string {
	kind := strings.ToLower(strings.TrimSpace(rawText(item["producer_kind"])))
	switch kind {
	case "cron":
		return "cron-produced"
	case "manager":
		return "manager-produced"
	case "session":
		if IsManagerSession(rawText(item["producer_id"]), exists) {
			return "manager-produced"
		}
	}
	return ""
}

// Classes are the census's classification buckets.
var Classes = []string{
	"manager-produced", "cron-produced", "hook-mirror", "operator-only",
	"scope", "routine-permission", "manager-answerable", "noise", "unclear",
}

// irreversible is a verb that makes a card operator-only regardless of interrupt class.
var irreversible = regexp.MustCompile(`(?i)(\bnukeprod\b|\bprod\b|\bproduction\b|--admin|` +
	`docker\s+push|docker\.io|\bregistry\b|\bsecret\b|\bcredential\b|\btrade\b|` +
	`force[- ]push|\bdelete\b|rm\s+-|\bwipe\b|\bdestroy\b|\blaunchd\b|\breboot\b|` +
	`make\s+apply|restart\s+(the\s+)?(live\s+)?(controller|board))`)

// scopeWords is a genuine scope or plan choice.
//
// ⚠️ Deliberately NOT `plan`/`spec` alone — every "add it to the plan" card carries those
// words and is a routine yes/no.
var scopeWords = regexp.MustCompile(`(?i)\b(scope|re-scope|approach|proposal|` +
	`which\s+(option|one|of)|proceed\s+with)\b`)

// toolPrefixes marks a tool-permission prompt.
var toolPrefixes = []string{
	"Bash:", "Write(", "Edit(", "MultiEdit(", "WebFetch", "NotebookEdit(", "Monitor:",
}

// pickish is a payload that itself lists a choice even with no `options`.
var pickish = regexp.MustCompile(`(?i)^(pick\s*[—-]|approve\s*[:—]|review\s*[:—])`)

// Classify is one of Classes: content, producer and provenance — never `answered_by`.
//
// ⚠️ **The order is the instrument, and three steps depend on it:**
//   - Producer and provenance come BEFORE any content rule, because a card its own manager
//     raised has no manager above it, and a Stop-hook mirror is a copy nobody could answer —
//     counting either measured a bar the routing can never reach.
//   - The tool-permission check comes BEFORE the irreversible-verb rule, because the verb
//     inside a permission prompt describes the COMMAND, not the decision's owner.
//   - The operator-word check comes at step 6, not step 3, for the same reason: a `run it`
//     card describes a command too.
func Classify(item map[string]any, exists func(path string) bool) string {
	options, _ := item["options"].([]any)
	interrupt := strings.ToLower(rawText(item["interrupt_class"]))
	stripped := strings.TrimLeft(PayloadText(item), " \t\n\r\f\v")
	text := ClassifyText(item)

	// 0. Producer, then provenance.
	if produced := ProducerClass(item, exists); produced != "" {
		return produced
	}
	if strings.ToLower(strings.TrimSpace(rawText(item["provenance_class"]))) == "hook" {
		return "hook-mirror"
	}

	// 1. A `decision` card or an explicit `you run:` hand-over is the operator's.
	if interrupt == "decision" {
		return "operator-only"
	}
	if strings.HasPrefix(strings.ToLower(stripped), "you run:") {
		return "operator-only"
	}
	// 2. A tool-permission prompt is a routine permission even with no options, and is
	//    checked BEFORE the irreversible-verb rule.
	for _, prefix := range toolPrefixes {
		if strings.HasPrefix(stripped, prefix) {
			return "routine-permission"
		}
	}
	// 3. Production / registry / secrets / live restarts are the operator's.
	if irreversible.MatchString(text) {
		return "operator-only"
	}
	if interrupt == "approve" {
		for _, raw := range options {
			if option, ok := raw.(map[string]any); ok {
				if strings.ToLower(strings.TrimSpace(rawText(option["value"]))) == "run it" {
					return "routine-permission"
				}
			}
		}
	}
	// 4. Nothing to answer and no choice listed -> noise.
	if len(options) == 0 && !pickish.MatchString(stripped) {
		return "noise"
	}
	// 5. A genuine scope/plan choice.
	if scopeWords.MatchString(text) {
		return "scope"
	}
	// 6. An answerable card asking for an operator-only decision.
	if operatorwords.Matches(text) {
		return "operator-only"
	}
	// 7. Everything else answerable is a manager's routine call.
	switch interrupt {
	case "approve", "pick", "routine", "ack":
		return "manager-answerable"
	}
	if len(options) > 0 {
		return "manager-answerable"
	}
	return "unclear"
}

// ResolveTier is `worker` / `goal-manager` / `topic-manager` / `fleet-manager` /
// `unknown`.
//
// ⚠️ **`producer_kind` is {cron, manager, session} — none names a tier.** The spawn ledger
// carries `role` (agent / manager / human) on newer records only; an agent is a worker, and
// a manager's tier is NOT recorded there, so it stays `unknown` **rather than being guessed
// from a label**. A guessed tier would put a fleet manager in a worker bucket and make the
// per-tier numbers fiction.
func ResolveTier(item map[string]any, readRecord func(sid string) (map[string]any, bool)) string {
	sid := rawText(item["producer_id"])
	if !uuidPattern.MatchString(sid) {
		return "unknown"
	}
	record, ok := readRecord(sid)
	if !ok {
		return "unknown"
	}
	if rawText(record["role"]) == "agent" {
		return "worker"
	}
	return "unknown"
}

// ClassRow is one class's stats.
type ClassRow struct {
	Class          string         `json:"class"`
	Count          int            `json:"count"`
	Percent        float64        `json:"percent"`
	Answered       int            `json:"answered"`
	MedianWait     *float64       `json:"median_wait_s"`
	P90Wait        *float64       `json:"p90_wait_s"`
	Answerers      map[string]int `json:"answerers"`
	Tiers          map[string]int `json:"tiers"`
	RoutingReasons map[string]int `json:"routing_reasons"`
}

// AggregateDeps are the reads a per-class aggregation needs.
type AggregateDeps struct {
	Exists     func(path string) bool
	ReadRecord func(sid string) (map[string]any, bool)
}

// Aggregate is per-class stats, in Classes order.
//
// ⚠️ **Every class appears, including the empty ones.** A report that omits a class with
// zero cards reads as "this class does not exist" rather than "none were observed", and the
// difference matters when the question is whether a routing change worked.
//
// ⚠️ **`Percent` divides by `len(items) or 1`** — an empty census reports 0.0 per class
// rather than dividing by zero.
func Aggregate(items []map[string]any, deps AggregateDeps) []ClassRow {
	buckets := map[string][]map[string]any{}
	for _, class := range Classes {
		buckets[class] = nil
	}
	for _, item := range items {
		class := Classify(item, deps.Exists)
		buckets[class] = append(buckets[class], item)
	}
	total := len(items)
	if total == 0 {
		total = 1
	}

	rows := make([]ClassRow, 0, len(Classes))
	for _, class := range Classes {
		group := buckets[class]
		var waits []float64
		answerers := map[string]int{}
		tiers := map[string]int{}
		reasons := map[string]int{}
		for _, item := range group {
			if wait := WaitSeconds(item); wait != nil {
				waits = append(waits, *wait)
			}
			answerers[AnswererSurface(item)]++
			tiers[ResolveTier(item, deps.ReadRecord)]++
			reasons[RoutingReasonOf(item)]++
		}
		rows = append(rows, ClassRow{
			Class:          class,
			Count:          len(group),
			Percent:        round1(100.0 * float64(len(group)) / float64(total)),
			Answered:       len(waits),
			MedianWait:     Percentile(waits, 0.50),
			P90Wait:        Percentile(waits, 0.90),
			Answerers:      answerers,
			Tiers:          tiers,
			RoutingReasons: reasons,
		})
	}
	return rows
}

// Meta is the census's window header.
type Meta struct {
	Since   string `json:"since"`
	Until   string `json:"until"`
	Total   int    `json:"total"`
	Pages   int    `json:"pages"`
	Shifted int    `json:"shifted"`
}

// RenderMarkdown is the census report.
//
// ⚠️ **A nil wait renders as `-`, never `0s`.** An unanswered card has no wait, and `0s`
// would read as "answered instantly" — the same collapse of "no data" into a measurement
// the rest of this package avoids.
func RenderMarkdown(rows []ClassRow, meta Meta) string {
	lines := []string{
		"# Attention card census — " + meta.Since + " → " + meta.Until,
		"",
		"Total: " + itoa(meta.Total) + " cards · pages read: " + itoa(meta.Pages) +
			" · window: " + meta.Since + " → " + meta.Until,
		"",
		"| class | count | % | answered | median wait | p90 wait | answerers | tiers | routing reasons |",
		"|---|---|---|---|---|---|---|---|---|",
	}
	for _, row := range rows {
		median := "-"
		if row.MedianWait != nil {
			median = itoa(int(math.RoundToEven(*row.MedianWait))) + "s"
		}
		p90 := "-"
		if row.P90Wait != nil {
			p90 = itoa(int(math.RoundToEven(*row.P90Wait))) + "s"
		}
		lines = append(lines, "| "+row.Class+" | "+itoa(row.Count)+" | "+
			formatPercent(row.Percent)+"% | "+itoa(row.Answered)+" | "+median+" | "+p90+
			" | "+sortedPairs(row.Answerers)+" | "+sortedPairs(row.Tiers)+
			" | "+sortedPairs(row.RoutingReasons)+" |")
	}
	return strings.Join(lines, "\n") + "\n"
}

// formatPercent renders a percentage the way Python's f-string does for a float.
func formatPercent(value float64) string {
	if value == math.Trunc(value) {
		return itoa(int(value)) + ".0"
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// sortedPairs renders `k=v` pairs in sorted key order.
func sortedPairs(counts map[string]int) string {
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+itoa(counts[key]))
	}
	return strings.Join(parts, ", ")
}

// itoa is strconv.Itoa without the import churn.
func itoa(value int) string {
	return strconv.Itoa(value)
}

// round1 reproduces Python's round(value, 1): round the decimal representation
// (ties-to-even) rather than scaling by 10, which diverges on half-tenth inputs.
func round1(value float64) float64 {
	rounded, err := strconv.ParseFloat(strconv.FormatFloat(value, 'f', 1, 64), 64)
	if err != nil {
		return value
	}
	return rounded
}

// CSVHeader is the CSV's column order.
var CSVHeader = []string{
	"item_id", "class", "asked_at", "answered_at", "wait_seconds",
	"answerer", "producer_tier", "interrupt_class", "provenance_class",
}

// CSVRows is the CSV body — ids, classes, timestamps, answerers, tiers.
//
// ⚠️ **Never a payload.** The CSV is a durable artefact that gets shared; a payload can
// carry an operator's own words or a card's option text, and the census's job is to count
// cards, not to republish what they said.
func CSVRows(items []map[string]any, deps AggregateDeps) [][]string {
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		wait := ""
		if seconds := WaitSeconds(item); seconds != nil {
			// ⚠️ At least one decimal: Python's `round(30.0, 1)` renders `30.0` in the
			// CSV, and a bare `30` would not match a column the Python wrote.
			wait = strconv.FormatFloat(round1(*seconds), 'f', 1, 64)
		}
		rows = append(rows, []string{
			rawText(item["item_id"]),
			Classify(item, deps.Exists),
			rawText(item["asked_at"]),
			rawText(item["answered_at"]),
			wait,
			AnswererSurface(item),
			ResolveTier(item, deps.ReadRecord),
			rawText(item["interrupt_class"]),
			rawText(item["provenance_class"]),
		})
	}
	return rows
}

// FetchMeta is what a paginated read reports about itself.
type FetchMeta struct {
	Pages    int
	Complete bool
	Shifted  int
	Refused  string
}

// FetchUntil is cards down to `stopBefore`, or a REFUSAL in Refused.
//
// ⚠️ **Pages NEWEST-FIRST and stops once a page's oldest card predates `stopBefore`**, so
// the window is fully covered without walking the whole history.
//
// ⚠️ **Refuses rather than returning a partial read when `maxPages` is hit.** *"A truncated
// history renders as a smaller, plausible census and is indistinguishable from a quiet
// window"* — the census would report a quiet fleet when it had simply stopped reading.
//
// ⚠️ **A repeated `item_id` is counted in `Shifted` and de-duplicated, never refused** — a
// live store's index moves under a pager, and that is a normal condition, not a failure.
func FetchUntil(
	stopBefore *time.Time, pageSize, maxPages int,
	fetch func(limit, offset int) ([]map[string]any, error),
) ([]map[string]any, FetchMeta, error) {
	var items []map[string]any
	seen := map[string]bool{}
	offset, shifted := 0, 0
	for pageNo := 0; pageNo < maxPages; pageNo++ {
		page, err := fetch(pageSize, offset)
		if err != nil {
			return nil, FetchMeta{Pages: pageNo + 1, Shifted: shifted}, err
		}
		if len(page) == 0 {
			return items, FetchMeta{Pages: pageNo + 1, Complete: true, Shifted: shifted}, nil
		}
		for _, item := range page {
			id := rawText(item["item_id"])
			if id != "" {
				if seen[id] {
					shifted++
					continue
				}
				seen[id] = true
			}
			items = append(items, item)
		}
		oldest := oldestTS(page)
		if len(page) < pageSize || (oldest != nil && stopBefore != nil && oldest.Before(*stopBefore)) {
			return items, FetchMeta{Pages: pageNo + 1, Complete: true, Shifted: shifted}, nil
		}
		offset += len(page)
	}
	return items, FetchMeta{
		Pages:   maxPages,
		Shifted: shifted,
		Refused: "hit --max-pages " + itoa(maxPages) + " at offset " + itoa(offset) +
			" — the read is truncated",
	}, nil
}

// oldestTS is the earliest timestamp on a page, or nil when none parses.
func oldestTS(page []map[string]any) *time.Time {
	var oldest *time.Time
	for _, item := range page {
		ts := TSOf(item)
		if ts == nil {
			continue
		}
		if oldest == nil || ts.Before(*oldest) {
			oldest = ts
		}
	}
	return oldest
}

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stdout     io.Writer
	Stderr     io.Writer
	Exists     func(path string) bool
	ReadRecord func(sid string) (map[string]any, bool)
	// Fetch pages the store; a nil slice means the page was empty.
	Fetch func(store string, limit, offset int) ([]map[string]any, error)
	// WriteCSV and WriteMarkdown persist the report under outDir.
	WriteCSV      func(outDir, name string, rows [][]string) error
	WriteMarkdown func(outDir, name, body string) error
	// Store, Out, PageSize and MaxPages are the env-resolved flag defaults.
	Store    string
	Out      string
	PageSize int
	MaxPages int
}

// Main classifies every attention card in a window and reports by class.
//
// ⚠️ **Exit codes are three distinct states:** 2 = REFUSED (a bad flag or a truncated
// read), 1 = FAILED (the store is unreachable or unparseable), 0 = a real census. A caller
// that checked only "non-zero" could not tell "your flag is wrong" from "the store is down",
// and a truncated read must never render as a smaller-but-plausible report.
func Main(argv []string, deps MainDeps) int {
	fs := flag.NewFlagSet("attention-card-census", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	start := fs.String("start", "", "window start, ISO date or datetime")
	days := fs.Int("days", 7, "window length in days")
	storeDefault := deps.Store
	if storeDefault == "" {
		storeDefault = "http://localhost:18080"
	}
	pageSizeDefault := deps.PageSize
	if pageSizeDefault == 0 {
		pageSizeDefault = 10000
	}
	maxPagesDefault := deps.MaxPages
	if maxPagesDefault == 0 {
		maxPagesDefault = 40
	}
	store := fs.String("store", storeDefault, "attention store base URL")
	out := fs.String("out", deps.Out, "output directory")
	pageSize := fs.Int("page-size", pageSizeDefault, "page size")
	maxPages := fs.Int("max-pages", maxPagesDefault, "max pages")
	asJSON := fs.Bool("json", false, "print the aggregate as JSON")
	if err := fs.Parse(argv); err != nil {
		return 2
	}

	since := ParseTS(*start)
	if since == nil {
		// ⚠️ Python's `!r` renders a string with SINGLE quotes; Go's %q uses double. The
		// message is compared byte-for-byte by SC2, so the quoting is part of the contract.
		fmt.Fprintf(deps.Stderr, "REFUSED: unparseable --start '%s'\n", *start)
		return 2
	}
	if *days <= 0 {
		fmt.Fprintf(deps.Stderr, "REFUSED: --days must be positive, got %d\n", *days)
		return 2
	}
	until := since.Add(time.Duration(*days) * 24 * time.Hour)

	items, meta, fetchErr := FetchUntil(since, *pageSize, *maxPages,
		func(limit, offset int) ([]map[string]any, error) {
			return deps.Fetch(*store, limit, offset)
		})
	if fetchErr != nil {
		fmt.Fprintf(deps.Stderr, "FAILED: attention store unreachable at %s (%v)\n", *store, fetchErr)
		return 1
	}
	if meta.Refused != "" {
		fmt.Fprintf(deps.Stderr, "REFUSED: %s\n", meta.Refused)
		return 2
	}

	var window []map[string]any
	for _, item := range items {
		ts := TSOf(item)
		if ts != nil && !ts.Before(*since) && ts.Before(until) {
			window = append(window, item)
		}
	}

	rows := Aggregate(window, AggregateDeps{Exists: deps.Exists, ReadRecord: deps.ReadRecord})
	reportMeta := Meta{
		Since: since.Format("2006-01-02T15:04:05-07:00"), Until: until.Format("2006-01-02T15:04:05-07:00"),
		Total: len(window), Pages: meta.Pages, Shifted: meta.Shifted,
	}
	stem := "census-" + since.Format("2006-01-02") + "-" + itoa(*days) + "d"
	if deps.WriteCSV != nil {
		if err := deps.WriteCSV(*out, stem+".csv",
			append([][]string{CSVHeader}, CSVRows(window, AggregateDeps{
				Exists: deps.Exists, ReadRecord: deps.ReadRecord,
			})...)); err != nil {
			fmt.Fprintf(deps.Stderr, "FAILED: %v\n", err)
			return 1
		}
	}
	markdown := RenderMarkdown(rows, reportMeta)
	if deps.WriteMarkdown != nil {
		if err := deps.WriteMarkdown(*out, stem+".md", markdown); err != nil {
			fmt.Fprintf(deps.Stderr, "FAILED: %v\n", err)
			return 1
		}
	}

	if *asJSON {
		encoded, _ := json.MarshalIndent(map[string]any{
			"meta": reportMeta, "rows": rows,
		}, "", "  ")
		fmt.Fprintln(deps.Stdout, string(encoded))
		return 0
	}
	fmt.Fprint(deps.Stdout, markdown)
	return 0
}
