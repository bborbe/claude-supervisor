// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package nextfocus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg"
)

// HistoryItem is one attention-store history item as this consumer reads it.
type HistoryItem struct {
	ItemID     string         `json:"item_id"`
	State      string         `json:"state"`
	DedupKey   string         `json:"dedup_key"`
	Payload    string         `json:"payload"`
	Answer     *HistoryAnswer `json:"answer"`
	AnsweredAt string         `json:"answered_at"`
}

// HistoryAnswer is the card's answer object.
type HistoryAnswer struct {
	Value string `json:"value"`
}

// HistoryLimitDefault is the history read's default limit.
const HistoryLimitDefault = 50000

// StoreTimeoutDefault is the history read's default timeout in seconds.
const StoreTimeoutDefault = 10.0

// DefaultStore is the attention store when ATTENTION_STORE_URL is unset.
const DefaultStore = "http://localhost:18080"

// DefaultDismissedDir is where dismissals are written when --dismissed-dir is unset.
func DefaultDismissedDir() string {
	return filepath.Join(stateHome(), "claude-supervisor", "next-focus-dismissed")
}

// DefaultConsumedDir is where consumption logs are written when --consumed-dir is unset.
func DefaultConsumedDir() string {
	return filepath.Join(stateHome(), "claude-supervisor", "next-focus-consumed")
}

// LegacyConsumedDir is where consumption logs lived before the move off ~/.claude/state.
func LegacyConsumedDir() string {
	return filepath.Join(homeDir(), ".claude", "state", "next-focus-consumed")
}

func stateHome() string {
	if value := os.Getenv("XDG_STATE_HOME"); value != "" {
		return value
	}
	return filepath.Join(homeDir(), ".local", "state")
}

func homeDir() string {
	if value := os.Getenv("HOME"); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// RefusedError is a transient refusal: the operator's answer is not recorded.
type RefusedError struct{ Message string }

func (e *RefusedError) Error() string { return e.Message }

// UnresolvableError is a permanent refusal: the name can never become a page, so the card
// is recorded as refused and `pending` drains.
type UnresolvableError struct{ Message string }

func (e *UnresolvableError) Error() string { return e.Message }

// Args are the verb's parsed input.
type Args struct {
	Vault        string
	TasksDir     string
	Consume      bool
	DismissedDir string
	ConsumedDir  string
	Store        string
	Timeout      float64
	Limit        int
	Now          string
	JSON         bool
}

// MainDeps are the entry point's seams.
type MainDeps struct {
	Stdout       io.Writer
	Stderr       io.Writer
	IsDir        func(string) bool
	FetchHistory func(store string, timeout float64, limit int) ([]HistoryItem, error)
	// VaultAPI answers the board pages' status and phase from the vault-api task
	// projection. nil answers "" for every page (fail-closed, never a fabricated
	// state).
	VaultAPI pkg.VaultAPIClient
}

// PageState reads a board page's status and phase from its vault-api row by the
// vault root path and the page's vault-relative path (e.g. `25 Tasks/My Task.md`).
// Both values are "" when no row matches or the index could not be read.
type PageState func(vaultPath, relPath string) (status, phase string)

// vaultAPIPageState builds the page-state lookup over the vault-api list
// projections. The rows are read once per process for the three kinds that carry
// status and phase; a read error leaves the lookup empty, so every page answers ""
// — fail-closed, never a fabricated state.
func vaultAPIPageState(client pkg.VaultAPIClient) PageState {
	var once sync.Once
	states := map[string][2]string{}
	load := func() {
		if client == nil {
			return
		}
		ctx := context.Background()
		loaded := map[string][2]string{}
		for _, kind := range []string{"task", "goal", "topic"} {
			start := time.Now()
			rows, err := client.ListFields(ctx, kind, []string{"vault", "path", "status", "phase"})
			if err != nil {
				// One audit line per boundary call — the failure branch.
				glog.Warningf(
					"vault-api list %s rows fields=vault,path,status,phase rows=0 elapsed_ms=%d err=%v",
					kind,
					time.Since(start).Milliseconds(),
					err,
				)
				return
			}
			glog.Infof(
				"vault-api list %s rows fields=vault,path,status,phase rows=%d elapsed_ms=%d",
				kind,
				len(rows),
				time.Since(start).Milliseconds(),
			)
			for _, row := range rows {
				loaded[row.Vault+"|"+row.Path] = [2]string{row.Status, row.Phase}
			}
		}
		states = loaded
	}
	return func(vaultPath, relPath string) (string, string) {
		once.Do(load)
		state, ok := states[filepath.Base(vaultPath)+"|"+relPath]
		if !ok {
			return "", ""
		}
		return state[0], state[1]
	}
}

// DefaultArgs are the defaults the Python argparse defines.
func DefaultArgs() Args {
	return Args{
		TasksDir:     "25 Tasks",
		DismissedDir: DefaultDismissedDir(),
		ConsumedDir:  DefaultConsumedDir(),
		Store:        defaultStore(),
		Timeout:      StoreTimeoutDefault,
		Limit:        defaultLimit(),
	}
}

func defaultStore() string {
	value := os.Getenv("ATTENTION_STORE_URL")
	if value == "" {
		value = DefaultStore
	}
	return strings.TrimRight(value, "/")
}

func defaultLimit() int {
	if value := os.Getenv("ATTENTION_HISTORY_LIMIT"); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil {
			return parsed
		}
	}
	return HistoryLimitDefault
}

// ConsumedResult is one consumed or refused card, carrying every field the log and the
// JSON report expose.
type ConsumedResult struct {
	At      string
	CardKey string
	ItemID  string
	Name    string
	Kind    string
	Action  string
	Weekly  *string
	Block   *int
	Row     *int
	Reason  string
	Record  string
}

// MarshalJSON keeps Python's insertion order for each action.
func (e ConsumedResult) MarshalJSON() ([]byte, error) {
	switch e.Action {
	case "added":
		return json.Marshal(struct {
			At      string  `json:"at"`
			CardKey string  `json:"card_key"`
			ItemID  string  `json:"item_id"`
			Name    string  `json:"name"`
			Kind    string  `json:"kind"`
			Action  string  `json:"action"`
			Weekly  *string `json:"weekly"`
			Block   *int    `json:"block"`
			Row     *int    `json:"row"`
		}{e.At, e.CardKey, e.ItemID, e.Name, e.Kind, e.Action, e.Weekly, e.Block, e.Row})
	case "refused":
		return json.Marshal(struct {
			At      string `json:"at"`
			CardKey string `json:"card_key"`
			ItemID  string `json:"item_id"`
			Name    string `json:"name"`
			Kind    string `json:"kind"`
			Action  string `json:"action"`
			Reason  string `json:"reason"`
		}{e.At, e.CardKey, e.ItemID, e.Name, e.Kind, e.Action, e.Reason})
	default:
		return json.Marshal(struct {
			At      string `json:"at"`
			CardKey string `json:"card_key"`
			ItemID  string `json:"item_id"`
			Name    string `json:"name"`
			Kind    string `json:"kind"`
			Action  string `json:"action"`
			Record  string `json:"record"`
		}{e.At, e.CardKey, e.ItemID, e.Name, e.Kind, e.Action, e.Record})
	}
}

// planDetail is the weekly-note detail one added entry records.
type planDetail struct {
	Weekly *string
	Block  *int
	Row    *int
}

// FetchHistory reads the proposal card history from the attention store.
func FetchHistory(store string, timeout float64, limit int) ([]HistoryItem, error) {
	query := "?limit=" + strconv.Itoa(limit) + "&dedup_key_prefix=" + url.QueryEscape(ProposalPrefix)
	client := &http.Client{Timeout: time.Duration(timeout * float64(time.Second))}
	resp, err := client.Get(strings.TrimRight(store, "/") + "/api/1.0/attention/history" + query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("HTTP Error %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return itemsOf(body)
}

func itemsOf(body []byte) ([]HistoryItem, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var items []HistoryItem
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, err
		}
		return items, nil
	}
	var envelope struct {
		Items []HistoryItem `json:"items"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return nil, err
	}
	return envelope.Items, nil
}

var answeredStates = map[string]bool{"answered": true, "closed": true}

func parseTS(value string) *time.Time {
	if value == "" {
		return nil
	}
	text := strings.Replace(value, "Z", "+00:00", 1)
	if parsed, err := time.Parse(time.RFC3339Nano, text); err == nil {
		return &parsed
	}
	for _, layout := range []string{
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
	} {
		if parsed, err := time.ParseInLocation(layout, value, time.UTC); err == nil {
			return &parsed
		}
	}
	return nil
}

func answeredAt(item HistoryItem) *time.Time {
	return parseTS(item.AnsweredAt)
}

// selectLatest returns the max-answered_at answered card, or a refusal.
func selectLatest(cards []HistoryItem) (*HistoryItem, error) {
	type candidate struct {
		item HistoryItem
		at   time.Time
	}
	var answered []candidate
	for _, card := range cards {
		at := answeredAt(card)
		if !answeredStates[card.State] || at == nil {
			continue
		}
		answered = append(answered, candidate{item: card, at: *at})
	}
	if len(answered) == 0 {
		return nil, nil
	}
	top := answered[0].at
	for _, c := range answered[1:] {
		if c.at.After(top) {
			top = c.at
		}
	}
	var leaders []HistoryItem
	for _, c := range answered {
		if c.at.Equal(top) {
			leaders = append(leaders, c.item)
		}
	}
	if len(leaders) > 1 {
		ids := make([]string, 0, len(leaders))
		for _, item := range leaders {
			id := item.ItemID
			if len(id) > 8 {
				id = id[:8]
			}
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return nil, fmt.Errorf("%d cards share the maximum answered_at (%s) — %s. The latest-answered card is undecidable, so no card id is quoted.",
			len(leaders), pythonISO(top), strings.Join(ids, ", "))
	}
	return &leaders[0], nil
}

func pythonISO(t time.Time) string {
	return t.Format("2006-01-02T15:04:05.999999-07:00")
}

func pythonRepr(value string) string {
	if !strings.Contains(value, "'") {
		return "'" + value + "'"
	}
	if !strings.Contains(value, `"`) {
		return `"` + value + `"`
	}
	return "'" + strings.ReplaceAll(value, "'", `\'`) + "'"
}

var payloadPathPattern = regexp.MustCompile(`(?s)^(.*)\.md:(\d+)$`)

func nameFromPayload(payload string, board Board, kind string) (string, string) {
	parts := strings.Split(payload, " — ")
	first := strings.TrimSpace(parts[0])
	if kind == "alert" {
		tail := rsplit(payload, " — ", 2)
		why := ""
		if len(tail) > 1 {
			why = strings.TrimSpace(tail[1])
		}
		return strings.TrimSpace(tail[0]), why
	}
	if len(parts) > 1 {
		if match := payloadPathPattern.FindStringSubmatch(payload); match != nil {
			base := filepath.Base(match[1])
			stem := strings.TrimSuffix(base, ".md")
			if stem != "" && board.PagePath(stem) != "" {
				k := strings.Count(stem, " — ") + 1
				why := ""
				if k < len(parts) {
					why = strings.TrimSpace(parts[k])
				}
				return stem, why
			}
		}
	}
	for i := len(parts) - 1; i > 0; i-- {
		candidate := strings.TrimSpace(strings.Join(parts[:i], " — "))
		if candidate != "" && board.PagePath(candidate) != "" {
			why := ""
			if i < len(parts) {
				why = strings.TrimSpace(parts[i])
			}
			return candidate, why
		}
	}
	why := ""
	if len(parts) > 1 {
		why = strings.TrimSpace(parts[1])
	}
	return first, why
}

func rsplit(text, sep string, count int) []string {
	parts := strings.Split(text, sep)
	if len(parts) <= count {
		return parts
	}
	splitAt := len(parts) - count
	out := make([]string, 0, count+1)
	out = append(out, strings.Join(parts[:splitAt], sep))
	out = append(out, parts[splitAt:]...)
	return out
}

// AddToPlan writes both weekly-note artifacts, idempotent by task name.
func AddToPlan(vault, tasksDir, name string, day time.Time, whyText string, state PageState, automatic bool) (planDetail, []string, error) {
	board := Board{Vault: vault, TasksDir: tasksDir}
	weekly := PlanPath(vault, "weekly", IsoWeek(day))
	text, reason := ReadText(weekly)
	if reason != "" {
		return planDetail{}, nil, &RefusedError{Message: fmt.Sprintf("weekly note unreadable: %s (%s)", weekly, reason)}
	}
	if board.PagePath(name) == "" {
		return planDetail{}, nil, &UnresolvableError{Message: fmt.Sprintf(
			"no page for %s on the task/goal/objective/topic board — refusing to write a plan row that can never resolve",
			pythonRepr(name))}
	}
	lines := splitLines(text)
	alreadyBlock := false
	for _, row := range ParseWeekly(text) {
		for _, rowName := range row.Names {
			if rowName == name {
				alreadyBlock = true
			}
		}
	}
	alreadyRow := false
	for _, picked := range PickedItemNames(lines) {
		if picked == name {
			alreadyRow = true
		}
	}
	weeklyPath := weekly
	if alreadyBlock && alreadyRow {
		return planDetail{Weekly: &weeklyPath}, []string{"already present"}, nil
	}
	var notes []string
	var block *int
	if !alreadyBlock {
		number := BlockNumber(lines)
		updated, err := InsertBlock(lines, number, name)
		if err != nil {
			if errors.Is(err, ErrNoBlock) {
				return planDetail{}, nil, &RefusedError{Message: err.Error()}
			}
			return planDetail{}, nil, err
		}
		lines = updated
		block = &number
	} else {
		notes = append(notes, "block already present")
	}
	status, phase := taskState(board, name, state)
	why := fmt.Sprintf("Added %s on the operator's answer — %s.", day.Format("2006-01-02"),
		orDefault(whyText, "in no current plan"))
	if automatic {
		why = fmt.Sprintf("Added %s automatically — %s.", day.Format("2006-01-02"),
			orDefault(whyText, "in no current plan"))
	}
	if status != "" || phase != "" {
		var parts []string
		if status != "" {
			parts = append(parts, status)
		}
		if phase != "" {
			parts = append(parts, phase)
		}
		why += " `" + strings.Join(parts, " / ") + "`."
	}
	var row *int
	if !alreadyRow {
		updated, number, ok := InsertPickedRow(lines, name, why)
		if !ok {
			notes = append(notes, "no `## ✅ Picked` table — row not written")
		} else {
			lines = BumpPickedCount(updated, number)
			row = &number
		}
	} else {
		notes = append(notes, "picked row already present")
	}
	if err := writeAtomic(weekly, joinLines(lines)+"\n"); err != nil {
		return planDetail{}, nil, err
	}
	return planDetail{Weekly: &weeklyPath, Block: block, Row: row}, notes, nil
}

func orDefault(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func taskState(board Board, name string, state PageState) (string, string) {
	if state == nil {
		return "", ""
	}
	_, path := board.Find(name)
	if path == "" {
		return "", ""
	}
	rel, err := filepath.Rel(board.Vault, path)
	if err != nil {
		return "", ""
	}
	return state(board.Vault, filepath.ToSlash(rel))
}

func writeAtomic(path, text string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// WriteDismissal writes the durable `leave it out` record and returns its path.
func WriteDismissal(stateDir, cardKey, name, kind, itemID string, now time.Time) (string, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(cardKey))
	path := filepath.Join(stateDir, hex.EncodeToString(sum[:])[:16]+".json")
	record := struct {
		CardKey     string `json:"card_key"`
		DismissedAt string `json:"dismissed_at"`
		ItemID      string `json:"item_id"`
		Kind        string `json:"kind"`
		Name        string `json:"name"`
	}{
		CardKey:     cardKey,
		DismissedAt: pythonISO(now),
		ItemID:      itemID,
		Kind:        kind,
		Name:        name,
	}
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return "", err
	}
	if err := writeAtomic(path, string(raw)+"\n"); err != nil {
		return "", err
	}
	return path, nil
}

func appendConsumed(path string, entry ConsumedResult) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	handle, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()
	_, err = handle.Write(append(raw, '\n'))
	return err
}

type consumedKey struct {
	cardKey string
	itemID  string
}

// ConsumeItems applies every answered proposal card not yet consumed.
func ConsumeItems(items []HistoryItem, vault, tasksDir, dismissedDir, consumedDir string, now time.Time, state PageState) ([]ConsumedResult, []string, int, error) {
	board := Board{Vault: vault, TasksDir: tasksDir}
	byKey := map[string][]HistoryItem{}
	for _, item := range items {
		if !strings.HasPrefix(item.DedupKey, ProposalPrefix) {
			continue
		}
		byKey[item.DedupKey] = append(byKey[item.DedupKey], item)
	}
	logPath := ConsumedPath(consumedDir, vault)
	seenEntries, notes, err := LoadConsumed(logPath)
	if err != nil {
		return nil, nil, 0, err
	}
	done := map[consumedKey]bool{}
	for _, entry := range seenEntries {
		done[consumedKey{entry.CardKey, entry.ItemID}] = true
	}
	if consumedDir == DefaultConsumedDir() {
		legacy, legacyNotes, legacyErr := LoadConsumed(ConsumedPath(LegacyConsumedDir(), vault))
		if legacyErr != nil {
			return nil, nil, 0, legacyErr
		}
		for _, entry := range legacy {
			done[consumedKey{entry.CardKey, entry.ItemID}] = true
		}
		notes = append(notes, legacyNotes...)
	}
	if notes == nil {
		notes = []string{}
	}
	consumed := []ConsumedResult{}
	keys := make([]string, 0, len(byKey))
	for key := range byKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, cardKey := range keys {
		card, selectErr := selectLatest(byKey[cardKey])
		if selectErr != nil {
			notes = append(notes, cardKey+": "+selectErr.Error())
			continue
		}
		if card == nil {
			continue
		}
		itemID := card.ItemID
		if done[consumedKey{cardKey, itemID}] {
			continue
		}
		answer := ""
		if card.Answer != nil {
			answer = card.Answer.Value
		}
		payload := UnquotePayload(card.Payload)
		kind := KindOfKey(cardKey)
		name, whyText := nameFromPayload(payload, board, kind)
		if name == "" {
			notes = append(notes, cardKey+": card carries no payload name — not consumed")
			continue
		}
		entry := ConsumedResult{At: pythonISO(now), CardKey: cardKey, ItemID: itemID, Name: name, Kind: kind}
		switch answer {
		case AddAnswer:
			var detail planDetail
			if kind == "alert" {
				if _, err := WriteDismissal(dismissedDir, cardKey, name, kind, itemID, now); err != nil {
					return nil, nil, 0, err
				}
				notes = append(notes, "alert row: no plan block (it can never resolve to a page) — recorded as dismissed so it stops re-proposing")
				detail = planDetail{}
			} else {
				var extra []string
				detail, extra, err = AddToPlan(vault, tasksDir, name, now, whyText, state, false)
				if err != nil {
					var unresolvable *UnresolvableError
					if errors.As(err, &unresolvable) {
						notes = append(notes, cardKey+": refused — "+unresolvable.Error())
						refused := entry
						refused.Action = "refused"
						refused.Reason = unresolvable.Error()
						if appendErr := appendConsumed(logPath, refused); appendErr != nil {
							return nil, nil, 0, appendErr
						}
						done[consumedKey{cardKey, itemID}] = true
						continue
					}
					var refusedErr *RefusedError
					if errors.As(err, &refusedErr) {
						notes = append(notes, cardKey+": refused — "+refusedErr.Error())
						continue
					}
					return nil, nil, 0, err
				}
				notes = append(notes, extra...)
			}
			entry.Action = "added"
			entry.Weekly = detail.Weekly
			entry.Block = detail.Block
			entry.Row = detail.Row
		case LeaveAnswer:
			record, err := WriteDismissal(dismissedDir, cardKey, name, kind, itemID, now)
			if err != nil {
				return nil, nil, 0, err
			}
			entry.Action = "dismissed"
			entry.Record = record
		default:
			notes = append(notes, cardKey+": unhandled answer "+pythonRepr(answer)+" — not consumed")
			continue
		}
		if err := appendConsumed(logPath, entry); err != nil {
			return nil, nil, 0, err
		}
		consumed = append(consumed, entry)
		done[consumedKey{cardKey, itemID}] = true
	}
	pending := 0
	for cardKey, cards := range byKey {
		card, selectErr := selectLatest(cards)
		if selectErr != nil || card == nil {
			continue
		}
		if !done[consumedKey{cardKey, card.ItemID}] {
			pending++
		}
	}
	return consumed, notes, pending, nil
}

// Main runs the verb and returns its exit code.
func Main(argv []string, deps MainDeps) int {
	args, err := parseArgs(argv)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "next-focus-answer: REFUSED — %v\n", err)
		return 2
	}
	if !deps.IsDir(args.Vault) {
		_, _ = fmt.Fprintf(deps.Stderr, "next-focus-answer: REFUSED — vault not found: %s\n", args.Vault)
		return 2
	}
	if !args.Consume {
		_, _ = fmt.Fprintln(deps.Stderr, "next-focus-answer: REFUSED — pass --consume to apply answers (nothing was written)")
		return 2
	}
	var nowValue interface{}
	if args.Now != "" {
		nowValue = args.Now
	}
	now, err := pkg.AsNow(context.Background(), nowValue)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "next-focus-answer: REFUSED — bad --now: %s\n", args.Now)
		return 2
	}
	fetch := deps.FetchHistory
	if fetch == nil {
		fetch = FetchHistory
	}
	items, err := fetch(args.Store, args.Timeout, args.Limit)
	if err != nil {
		_, _ = fmt.Fprintf(deps.Stderr, "next-focus-answer: REFUSED — store unreadable: %v\n", err)
		return 2
	}
	consumed, notes, pending, err := ConsumeItems(items, args.Vault, args.TasksDir,
		args.DismissedDir, args.ConsumedDir, now, vaultAPIPageState(deps.VaultAPI))
	if err != nil {
		var refused *RefusedError
		if errors.As(err, &refused) {
			_, _ = fmt.Fprintf(deps.Stderr, "next-focus-answer: REFUSED — %s\n", refused.Error())
			return 2
		}
		_, _ = fmt.Fprintf(deps.Stderr, "next-focus-answer: REFUSED — %v\n", err)
		return 2
	}
	openCards := 0
	for _, item := range items {
		if strings.HasPrefix(item.DedupKey, ProposalPrefix) && !answeredStates[item.State] {
			openCards++
		}
	}
	if args.JSON {
		payload := struct {
			Consumed []ConsumedResult `json:"consumed"`
			Notes    []string         `json:"notes"`
			Open     int              `json:"open"`
			Pending  int              `json:"pending"`
		}{Consumed: consumed, Notes: notes, Open: openCards, Pending: pending}
		raw, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			_, _ = fmt.Fprintf(deps.Stderr, "next-focus-answer: REFUSED — %v\n", err)
			return 2
		}
		_, _ = fmt.Fprintln(deps.Stdout, string(raw))
		return 0
	}
	results := make([]ConsumedEntryResult, 0, len(consumed))
	for _, entry := range consumed {
		result := ConsumedEntryResult{ItemID: entry.ItemID, Action: entry.Action, Name: entry.Name}
		if entry.Block != nil {
			result.Block = *entry.Block
		}
		if entry.Row != nil {
			result.Row = *entry.Row
		}
		results = append(results, result)
	}
	_, _ = fmt.Fprintln(deps.Stdout, Render(results, notes, openCards, pending))
	return 0
}

func parseArgs(argv []string) (Args, error) {
	args := DefaultArgs()
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		switch token {
		case "--consume":
			args.Consume = true
		case "--json":
			args.JSON = true
		case "--vault", "--tasks-dir", "--dismissed-dir", "--consumed-dir", "--store", "--timeout", "--limit", "--now":
			if i+1 >= len(argv) {
				return args, fmt.Errorf("argument %s: expected one argument", token)
			}
			value := argv[i+1]
			i++
			switch token {
			case "--vault":
				args.Vault = value
			case "--tasks-dir":
				args.TasksDir = value
			case "--dismissed-dir":
				args.DismissedDir = value
			case "--consumed-dir":
				args.ConsumedDir = value
			case "--store":
				args.Store = strings.TrimRight(value, "/")
			case "--timeout":
				parsed, err := strconv.ParseFloat(value, 64)
				if err != nil {
					return args, fmt.Errorf("argument --timeout: invalid float value: %s", value)
				}
				args.Timeout = parsed
			case "--limit":
				parsed, err := strconv.Atoi(value)
				if err != nil {
					return args, fmt.Errorf("argument --limit: invalid int value: %s", value)
				}
				args.Limit = parsed
			case "--now":
				args.Now = value
			}
		default:
			return args, fmt.Errorf("unrecognized arguments: %s", token)
		}
	}
	if args.Vault == "" {
		return args, fmt.Errorf("the following arguments are required: --vault")
	}
	return args, nil
}
