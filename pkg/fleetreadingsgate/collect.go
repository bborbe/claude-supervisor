// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetreadingsgate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

const (
	marketplaceName = "claude-supervisor"
	pluginName      = "supervisor"
	tickSeconds     = 1800
)

var terminalStatuses = map[string]bool{"completed": true, "aborted": true}

type collectOptions struct {
	pluginRoot     string
	alertsScript   string
	records        []map[string]any
	recordsSet     bool
	entrypoints    map[string]string
	entrypointsSet bool
	serviceProbe   func(context.Context) ([]string, error)
	alertsProbe    func(context.Context) (string, error)
	capacityProbe  func(context.Context) (string, error)
}

// collectInputs mirrors `collect_inputs`: every hashed input, as a list of terms.
func collectInputs(
	ctx context.Context,
	tasksDir, vault string,
	nowDT time.Time,
	opts collectOptions,
) ([]string, error) {
	client := newPredispatchClient()
	defer client.close()
	records, err := collectRecords(ctx, opts)
	if err != nil {
		return nil, err
	}
	alive := aliveSessions(records)
	entrypoints := opts.entrypoints
	if !opts.entrypointsSet {
		entrypoints = identityEntrypoints()
	}
	terms, err := collectFileTerms(ctx, tasksDir, vault, nowDT, records, alive, entrypoints, client)
	if err != nil {
		return nil, err
	}
	serviceProbe, alertsProbe, capacityProbe := resolveProbes(opts, vault)
	serviceList, err := serviceProbe(ctx)
	if err != nil {
		return nil, err
	}
	terms = append(terms, serviceList...)
	alerts, err := alertsProbe(ctx)
	if err != nil {
		return nil, err
	}
	terms = append(terms, alerts)
	capacity, err := capacityProbe(ctx)
	if err != nil {
		return nil, err
	}
	terms = append(terms, capacity)
	terms = append(terms, keeperEpisodeTerm(nowDT))
	terms = append(terms, "day|"+nowDT.Format("2006-01-02"))
	terms = append(terms, "day-local|"+nowDT.Local().Format("2006-01-02"))
	return terms, nil
}

func collectRecords(ctx context.Context, opts collectOptions) ([]map[string]any, error) {
	if opts.recordsSet {
		return opts.records, nil
	}
	return liveRecords(ctx)
}

func aliveSessions(records []map[string]any) map[string]bool {
	alive := map[string]bool{}
	for _, record := range records {
		if sid, ok := record["sessionId"].(string); ok && sid != "" {
			alive[sid] = true
		}
	}
	return alive
}

func resolveProbes(
	opts collectOptions,
	vault string,
) (
	func(context.Context) ([]string, error),
	func(context.Context) (string, error),
	func(context.Context) (string, error),
) {
	serviceProbe := opts.serviceProbe
	if serviceProbe == nil {
		serviceProbe = serviceTerms
	}
	alertsProbe := opts.alertsProbe
	if alertsProbe == nil {
		alertsProbe = func(ctx context.Context) (string, error) {
			return alertsTerm(ctx, vault, opts.alertsScript)
		}
	}
	capacityProbe := opts.capacityProbe
	if capacityProbe == nil {
		capacityProbe = func(ctx context.Context) (string, error) {
			return capacityTerm(ctx, opts.pluginRoot)
		}
	}
	return serviceProbe, alertsProbe, capacityProbe
}

func collectFileTerms(
	ctx context.Context,
	tasksDir, vault string,
	nowDT time.Time,
	records []map[string]any,
	alive map[string]bool,
	entrypoints map[string]string,
	client *predispatchClient,
) ([]string, error) {
	terms := make([]string, 0)
	collectors := []func() ([]string, error){
		func() ([]string, error) { return taskTerms(ctx, tasksDir, client, nowDT, alive) },
		func() ([]string, error) { return pageTerms(vault, client) },
		func() ([]string, error) { return planTerms(ctx, vault, nowDT) },
		func() ([]string, error) { return managerTerms(records, &nowDT) },
		func() ([]string, error) { return managerStateTerms(ctx, vault) },
		func() ([]string, error) { return dismissalTerms(), nil },
		func() ([]string, error) { return pluginTerms(ctx, records) },
		func() ([]string, error) { return membershipTerms(records, entrypoints), nil },
	}
	for _, collect := range collectors {
		list, err := collect()
		if err != nil {
			return nil, err
		}
		terms = append(terms, list...)
	}
	return terms, nil
}

type taskRow struct {
	entry string
	fm    *string
}

func taskTerms(
	ctx context.Context,
	tasksDir string,
	client *predispatchClient,
	nowDT time.Time,
	alive map[string]bool,
) ([]string, error) {
	rows, err := readTaskRows(tasksDir)
	if err != nil {
		return nil, err
	}
	blocks := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.fm != nil {
			blocks = append(blocks, *row.fm)
		}
	}
	provs, err := flagProvenanceBatch(ctx, blocks)
	if err != nil {
		return nil, err
	}
	items, err := client.fmTerms(blocks)
	if err != nil {
		return nil, err
	}
	itemIndex, provIndex := 0, 0
	terms := make([]string, 0, len(rows))
	for _, row := range rows {
		stem := strings.TrimSuffix(row.entry, ".md")
		if row.fm == nil {
			terms = append(terms, fmt.Sprintf("task|%s|nofm", stem))
			continue
		}
		if itemIndex >= len(items) || provIndex >= len(provs) {
			return nil, &pyError{Class: "StopIteration", Msg: ""}
		}
		item := items[itemIndex]
		prov := provs[provIndex]
		itemIndex++
		provIndex++
		ids := append([]string(nil), item.IDs...)
		sort.Strings(ids)
		terms = append(terms, fmt.Sprintf(
			"task|%s|%s|%s|%s",
			stem,
			sha256Hex(stripChurn(*row.fm, taskChurnKeys)),
			strings.Join(ids, ","),
			approvalBucket(item, prov, nowDT, alive),
		))
	}
	return terms, nil
}

// approvalBucket mirrors `_approval_bucket`: `0` / `1` for an approved, non-terminal,
// not-live row; `-` otherwise.
//
// readTaskRows reads every task page under tasksDir: the live top-folder pages
// first, then the archived pages under tasksDir/archive/, each row carrying the
// page's base name and its split frontmatter. An unreadable top folder keeps the
// Python OSError shape; a vault with no archive folder yields the live rows only.
func readTaskRows(tasksDir string) ([]taskRow, error) {
	if _, err := os.ReadDir(tasksDir); err != nil {
		return nil, pyOSError(err, tasksDir)
	}
	pageEntries := pkg.TaskPageEntries(tasksDir)
	rows := make([]taskRow, 0, len(pageEntries))
	for _, page := range pageEntries {
		text, err := readText(filepath.Join(tasksDir, filepath.FromSlash(page.RelPath)))
		if err != nil {
			return nil, err
		}
		rows = append(rows, taskRow{entry: page.Base, fm: splitFrontmatter(text)})
	}
	return rows, nil
}

func approvalBucket(item fmTermsItem, prov provEntry, nowDT time.Time, alive map[string]bool) string {
	if !prov.approved {
		return "-"
	}
	if terminalStatuses[item.Status] {
		return "-"
	}
	sid := strings.Trim(item.Session, `'"`)
	if sid != "" && alive[sid] {
		return "-"
	}
	instant := prov.approvalInstant
	if instant == "" {
		instant = item.Created
	}
	dt := parseDT(instant)
	if dt == nil {
		return "-"
	}
	age := pythonSeconds(nowDT.Sub(*dt))
	if age < 0 {
		age = 0
	}
	bucket := min(int(math.Floor(age/float64(tickSeconds))), 1)
	return strconv.Itoa(bucket)
}

type pageRow struct {
	dirname string
	entry   *string
	text    string
	fm      string
}

func pageTerms(vault string, client *predispatchClient) ([]string, error) {
	topics := map[string]bool{}
	for _, dirname := range topicDirs() {
		topics[dirname] = true
	}
	pages, err := gatherPages(vault)
	if err != nil {
		return nil, err
	}
	blocks := make([]string, 0, len(pages))
	for _, page := range pages {
		if page.entry != nil {
			blocks = append(blocks, page.fm)
		}
	}
	items, err := client.fmTerms(blocks)
	if err != nil {
		return nil, err
	}
	itemIndex := 0
	terms := make([]string, 0, len(pages))
	for _, page := range pages {
		if page.entry == nil {
			terms = append(terms, fmt.Sprintf("dir|%s|absent", page.dirname))
			continue
		}
		if itemIndex >= len(items) {
			return nil, &pyError{Class: "StopIteration", Msg: ""}
		}
		terms = append(terms, pageTerm(page, items[itemIndex], topics[page.dirname]))
		itemIndex++
	}
	return terms, nil
}

func gatherPages(vault string) ([]pageRow, error) {
	dirnames := append(append(append([]string{}, goalDirs()...), topicDirs()...), objectiveDirs()...)
	pages := make([]pageRow, 0)
	for _, dirname := range dirnames {
		directory := filepath.Join(vault, dirname)
		if !isDir(directory) {
			pages = append(pages, pageRow{dirname: dirname})
			continue
		}
		entries, err := os.ReadDir(directory)
		if err != nil {
			return nil, pyOSError(err, directory)
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			name := entry.Name()
			text, err := readText(filepath.Join(directory, name))
			if err != nil {
				return nil, err
			}
			fm := ""
			if block := splitFrontmatter(text); block != nil {
				fm = *block
			}
			pages = append(pages, pageRow{dirname: dirname, entry: &name, text: text, fm: fm})
		}
	}
	return pages, nil
}

func pageTerm(page pageRow, item fmTermsItem, isTopic bool) string {
	ids := append([]string(nil), item.IDs...)
	sort.Strings(ids)
	extra := ""
	if isTopic {
		extra = sha256Hex(section(page.text, "Goals"))
	}
	return fmt.Sprintf(
		"page|%s|%s|%s|%s|%s",
		page.dirname,
		strings.TrimSuffix(*page.entry, ".md"),
		sha256Hex(stripChurn(page.fm, churnFMKeys)),
		strings.Join(ids, ","),
		extra,
	)
}

func planTerms(ctx context.Context, vault string, day time.Time) ([]string, error) {
	payload, err := nextFocusJSON(
		ctx, "--gate-plan-paths", "--vault", vault, "--now", pythonISOFormat(day),
	)
	if err != nil {
		return nil, err
	}
	keys, ok := payload["period_keys"].(map[string]any)
	if !ok {
		return nil, &pyError{Class: "KeyError", Msg: "'period_keys'"}
	}
	paths, ok := payload["plan_paths"].(map[string]any)
	if !ok {
		return nil, &pyError{Class: "KeyError", Msg: "'plan_paths'"}
	}
	terms := make([]string, 0, 4)
	for _, period := range []string{"weekly", "monthly", "quarterly", "yearly"} {
		key, ok := keys[period]
		if !ok {
			return nil, &pyError{Class: "KeyError", Msg: "'" + period + "'"}
		}
		path, ok := paths[period]
		if !ok {
			return nil, &pyError{Class: "KeyError", Msg: "'" + period + "'"}
		}
		hash, err := fileSHAOrAbsent(pythonStr(path))
		if err != nil {
			return nil, err
		}
		terms = append(terms, fmt.Sprintf("plan|%s|%s|%s", period, pythonStr(key), hash))
	}
	return terms, nil
}

type managerRecord struct {
	cadence     bool
	sessionPath string
	stopped     bool
	sleeping    string
}

func isDir(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// managerTerms mirrors `_manager_terms`: manager-liveness state as subject →
// (armed, stopped, sleeping).
func managerTerms(records []map[string]any, nowDT *time.Time) ([]string, error) {
	stateDir := managerStateDir()
	legacyDir := legacyManagerStateDir()
	if !isDir(stateDir) && !isDir(legacyDir) {
		return []string{"manager-state|absent"}, nil
	}
	alive := aliveSessions(records)
	subjects := gatherManagerSubjects(stateDir, legacyDir)
	names := make([]string, 0, len(subjects))
	for name := range subjects {
		names = append(names, name)
	}
	sort.Strings(names)
	terms := make([]string, 0, len(names))
	for _, subject := range names {
		term, err := managerTerm(subject, subjects[subject], alive, nowDT)
		if err != nil {
			return nil, err
		}
		terms = append(terms, term)
	}
	return terms, nil
}

func gatherManagerSubjects(stateDir, legacyDir string) map[string]*managerRecord {
	subjects := map[string]*managerRecord{}
	moved := map[string]bool{}
	dirs := make([]string, 0, 2)
	if isDir(stateDir) {
		dirs = append(dirs, stateDir)
	}
	if isDir(legacyDir) {
		dirs = append(dirs, legacyDir)
	}
	for _, directory := range dirs {
		isLegacy := directory != stateDir
		entries, err := os.ReadDir(directory)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			subject, kind := managerEntryKind(name)
			if kind == "" {
				continue
			}
			if isLegacy && moved[subject] {
				continue
			}
			if !isLegacy {
				moved[subject] = true
			}
			record := subjects[subject]
			if record == nil {
				record = &managerRecord{}
				subjects[subject] = record
			}
			record.merge(kind, filepath.Join(directory, name))
		}
	}
	return subjects
}

func (r *managerRecord) merge(kind, path string) {
	switch kind {
	case "cadence":
		r.cadence = true
	case "session":
		if r.sessionPath == "" {
			r.sessionPath = path
		}
	case "stopped":
		r.stopped = true
	case "sleeping":
		if r.sleeping == "" {
			r.sleeping = path
		}
	}
}

func managerTerm(
	subject string,
	record *managerRecord,
	alive map[string]bool,
	nowDT *time.Time,
) (string, error) {
	live, err := managerLive(record, alive)
	if err != nil {
		return "", err
	}
	sleeping, err := managerSleeping(record, nowDT)
	if err != nil {
		return "", err
	}
	stopped := 0
	if record.stopped {
		stopped = 1
	}
	return fmt.Sprintf(
		"manager|%s|live=%d|stopped=%d|sleeping=%d", subject, live, stopped, sleeping,
	), nil
}

func managerLive(record *managerRecord, alive map[string]bool) (int, error) {
	if !record.cadence || record.sessionPath == "" {
		return 0, nil
	}
	text, err := readText(record.sessionPath)
	if err != nil {
		return 0, err
	}
	sid := strings.Trim(strings.TrimSpace(text), `'"`)
	if sid != "" && alive[sid] {
		return 1, nil
	}
	return 0, nil
}

func managerSleeping(record *managerRecord, nowDT *time.Time) (int, error) {
	if record.sleeping == "" {
		return 0, nil
	}
	text, err := readText(record.sleeping)
	if err != nil {
		return 0, err
	}
	until := parseDT(strings.TrimSpace(text))
	if until == nil || nowDT == nil || nowDT.Before(*until) {
		return 1, nil
	}
	return 0, nil
}

func managerEntryKind(name string) (string, string) {
	for _, suffix := range []string{".cadence", ".session", ".stopped", ".sleeping"} {
		if subject, ok := strings.CutSuffix(name, suffix); ok {
			return subject, suffix[1:]
		}
	}
	return "", ""
}

// dismissalTerms mirrors `_dismissal_terms`. Python's glob excludes dotfiles, so a
// leading-dot entry is skipped.
func dismissalTerms() []string {
	dir := dismissedDir()
	if !isDir(dir) {
		return []string{"dismissals|absent"}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{"dismissals|absent"}
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	terms := make([]string, 0, len(names))
	for _, name := range names {
		path := filepath.Join(dir, name)
		info, statErr := os.Stat(path)
		if statErr != nil || info.IsDir() {
			continue
		}
		hash, err := fileSHAOrAbsent(path)
		if err != nil {
			continue
		}
		terms = append(terms, fmt.Sprintf("dismissal|%s|%s", name, hash))
	}
	return terms
}

// identityEntrypoints mirrors `_identity_entrypoints`: the entrypoint each live
// session registered in the identity registry.
func identityEntrypoints() map[string]string {
	out := map[string]string{}
	dir := sessionsDir()
	if !isDir(dir) {
		return out
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		raw, readErr := os.ReadFile(filepath.Join(dir, name))
		if readErr != nil {
			continue
		}
		var parsed any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			continue
		}
		record, ok := parsed.(map[string]any)
		if !ok {
			continue
		}
		sid, ok := record["sessionId"].(string)
		if !ok || sid == "" {
			continue
		}
		entrypoint := ""
		if value, ok := record["entrypoint"].(string); ok {
			entrypoint = value
		}
		out[sid] = entrypoint
	}
	return out
}

// membershipTerms mirrors `_membership_terms`: the live session ids, each degraded
// row, and each live session's entrypoint.
func membershipTerms(records []map[string]any, entrypoints map[string]string) []string {
	ids := make([]string, 0)
	for _, record := range records {
		if sid, ok := record["sessionId"].(string); ok && sid != "" {
			ids = append(ids, sid)
		}
	}
	sort.Strings(ids)
	terms := make([]string, 0, len(ids))
	for _, sid := range ids {
		terms = append(terms, "live|"+sid)
	}
	degraded := make([]string, 0)
	for _, record := range records {
		if !truthy(record["degraded"]) {
			continue
		}
		if sid, ok := record["sessionId"].(string); ok && sid != "" {
			degraded = append(degraded, sid)
		}
	}
	sort.Strings(degraded)
	for _, sid := range degraded {
		terms = append(terms, "degraded|"+sid)
	}
	for _, sid := range ids {
		if entrypoints == nil {
			continue
		}
		if entrypoint, ok := entrypoints[sid]; ok {
			terms = append(terms, fmt.Sprintf("entry|%s|%s", sid, entrypoint))
		}
	}
	return terms
}

func alertsTerm(ctx context.Context, vault, alertsScript string) (string, error) {
	args := []string{"--gate-alerts", "--vault", vault}
	if alertsScript != "" {
		args = append(args, "--alerts-script", alertsScript)
	}
	payload, err := nextFocusJSON(ctx, args...)
	if err != nil {
		return "", err
	}
	state, ok := payload["state"]
	if !ok {
		return "", &pyError{Class: "KeyError", Msg: "'state'"}
	}
	rawLines, ok := payload["lines"].([]any)
	if !ok {
		return "", &pyError{Class: "KeyError", Msg: "'lines'"}
	}
	lines := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		lines = append(lines, pythonStr(raw))
	}
	sort.Strings(lines)
	return fmt.Sprintf("alerts|%s|%s", pythonStr(state), sha256Hex(strings.Join(lines, "\n"))), nil
}

func capacityTerm(ctx context.Context, pluginRoot string) (string, error) {
	payload, err := nextFocusJSON(ctx, "--gate-capacity", "--plugin", pluginRoot)
	if err != nil {
		return "", err
	}
	live, liveOK := payload["live"]
	target, targetOK := payload["target"]
	source, _ := payload["source"]
	if pythonStr(source) == "unknown" || !liveOK || !targetOK || live == nil || target == nil {
		return "capacity|unknown", nil
	}
	liveValue, liveNum := numberValue(live)
	targetValue, targetNum := numberValue(target)
	below := 0
	if liveNum && targetNum && targetValue > 0 && liveValue < targetValue {
		below = 1
	}
	return fmt.Sprintf("capacity|target=%s|below=%d", pythonStr(target), below), nil
}

func numberValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	default:
		return 0, false
	}
}

// keeperEpisodeTerm mirrors `_keeper_episode_term`: `keeper-census`'s re-ask clock,
// as an episode-day bucket.
func keeperEpisodeTerm(nowDT time.Time) string {
	var episodes any
	paths := []string{keeperEpisodesPath()}
	if legacy := legacyKeeperEpisodesPath(); legacy != "" {
		paths = append(paths, legacy)
	}
	found := false
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if err := json.Unmarshal(raw, &episodes); err != nil {
			continue
		}
		found = true
		break
	}
	if !found {
		return "keeper-episode|unreadable"
	}
	object, ok := episodes.(map[string]any)
	if !ok {
		return "keeper-episode|none"
	}
	red, ok := object["red"].(map[string]any)
	if !ok {
		return "keeper-episode|none"
	}
	since, ok := numberValue(red["since"])
	if !ok {
		return "keeper-episode|none"
	}
	nowSeconds := float64(nowDT.Unix()) + float64(nowDT.Nanosecond())/1e9
	day := int(math.Floor((nowSeconds - since) / 86400))
	return fmt.Sprintf("keeper-episode|day=%d", day)
}

func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
