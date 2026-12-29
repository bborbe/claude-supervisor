// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package attentionaskpoll is the Go home of `scripts/attention-ask`'s `poll` verb:
// GET one attention-store item and print its terminal (`OPEN`, `ANSWERED: …`, `DECLINED: …`,
// `HIDDEN`, `NOT_OPERATOR_ANSWERED: …`) with the store's attribution rules.
package attentionaskpoll

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	bberrors "github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/answeredattribution"
)

const (
	// defaultStore is the local attention store the fleet runs.
	defaultStore = "http://localhost:18080"
	// defaultTimeout bounds one store call, matching the Python's 10 s default.
	defaultTimeout = 10 * time.Second
	// storeItemIDLen is the length of a store-minted item id: 32 lowercase hex characters.
	storeItemIDLen = 32
	// storeItemIDChars are the only characters a store item id may carry.
	storeItemIDChars = "0123456789abcdef"
)

// Config is the environment the poll verb reads. Every field is injectable so a test can
// point the package at a fixture store instead of the operator's machine.
type Config struct {
	// StoreURL is the attention store root (ATTENTION_STORE_URL, default
	// http://localhost:18080); a trailing slash is ignored.
	StoreURL string
	// Timeout bounds one store call (ATTENTION_STORE_TIMEOUT seconds, default 10).
	Timeout time.Duration
	// Token is the optional bearer token (ATTENTION_STORE_TOKEN).
	Token string
	// Client overrides the HTTP client; nil means a client with Timeout.
	Client *http.Client
}

// ConfigFromEnv reads the environment the way the Python read it at import time.
func ConfigFromEnv() Config {
	return ConfigFromEnvWith(osGetenv)
}

// ConfigFromEnvWith builds a Config from getenv, for tests.
func ConfigFromEnvWith(getenv func(string) string) Config {
	store := strings.TrimRight(getenv("ATTENTION_STORE_URL"), "/")
	if store == "" {
		store = defaultStore
	}
	timeout := defaultTimeout
	if raw := getenv("ATTENTION_STORE_TIMEOUT"); raw != "" {
		if seconds, err := strconv.ParseFloat(raw, 64); err == nil {
			timeout = time.Duration(seconds * float64(time.Second))
		}
	}
	return Config{
		StoreURL: store,
		Timeout:  timeout,
		Token:    strings.TrimSpace(getenv("ATTENTION_STORE_TOKEN")),
	}
}

// Run executes the `poll` verb in-process. argv is the argument list after `poll`
// (the item id and the optional `--answered-at` / `--target` flags). out receives the
// verb's stdout lines; errOut receives argument errors. It returns the process exit code.
func Run(ctx context.Context, cfg Config, argv []string, out, errOut io.Writer) int {
	itemID, answeredAt, target, ok := parseArgs(argv, errOut)
	if !ok {
		return 2
	}
	return Poll(ctx, cfg, itemID, answeredAt, target, out)
}

// parseArgs parses `ITEM_ID [--answered-at] [--target]`. The Python's argparse accepts the
// flags before or after the positional; so does this.
func parseArgs(argv []string, errOut io.Writer) (string, bool, bool, bool) {
	itemID := ""
	hasItem := false
	answeredAt := false
	target := false
	for _, arg := range argv {
		switch arg {
		case "--answered-at":
			answeredAt = true
		case "--target":
			target = true
		default:
			if strings.HasPrefix(arg, "-") && arg != "-" {
				_, _ = fmt.Fprintf(errOut, "attention-ask poll: unrecognized argument: %s\n", arg)
				return "", false, false, false
			}
			if hasItem {
				_, _ = fmt.Fprintln(errOut, "attention-ask poll: unexpected extra argument")
				return "", false, false, false
			}
			itemID = arg
			hasItem = true
		}
	}
	if !hasItem {
		_, _ = fmt.Fprintln(errOut, "attention-ask poll: the following arguments are required: item_id")
		return "", false, false, false
	}
	return itemID, answeredAt, target, true
}

// Poll runs one poll of itemID and prints the terminal to out. It returns the Python's exit
// code: 0 for every terminal the poll reached, 1 for a failed lookup or store call, 2 for an
// id that is not a store item id.
func Poll(ctx context.Context, cfg Config, itemID string, answeredAt, target bool, out io.Writer) int {
	if !isStoreItemID(itemID) {
		// ⚠️ Refused here rather than at the store's 404: a short id and an unknown full id
		// both printed `FAILED: no such item <id>`, so a caller could not tell "you polled
		// the wrong id" from "the card is gone".
		_, _ = fmt.Fprintf(out,
			"REFUSED: %s is not a store item id — one is %d hex characters, and this is %d. "+
				"A store id truncated by hand and the open-items ledger's own display id both "+
				"land here. Neither is pollable and NEITHER MEANS THE ITEM IS GONE: poll the id "+
				"from the post's `ITEM_ID:` line.\n",
			pyRepr(itemID), storeItemIDLen, utf8.RuneCountInString(itemID))
		return 2
	}
	p := newPoller(cfg)
	status, body, err := p.get(ctx, "/api/1.0/attention/"+itemID)
	if err != nil {
		return p.reportTransportFailure(err, out)
	}
	if status == http.StatusNotFound {
		_, _ = fmt.Fprintf(out, "FAILED: no such item %s\n", itemID)
		return 1
	}
	if status < 200 || status >= 300 {
		_, _ = fmt.Fprintf(out, "FAILED: store returned %d for %s -- %s\n", status, itemID, string(body))
		return 1
	}
	var item map[string]any
	if err := json.Unmarshal(body, &item); err != nil {
		_, _ = fmt.Fprintf(out, "FAILED: store returned an unparseable item for %s\n", itemID)
		return 1
	}
	verdict := answeredattribution.Classify(item)
	described := describeAnswer(item)
	state, _ := item["state"].(string)
	if verdict.Verdict == answeredattribution.Nothing && state == "open" {
		_, _ = fmt.Fprintln(out, "OPEN")
		if target {
			_, _ = fmt.Fprintf(out, "CARD_TARGET: %s\n", describeTarget(item))
		}
		// ⚠️ Scoped to target == operator: a goal:/topic: card is withheld by design, and
		// printing ON_BOARD: no for it would fire on every manager card. Printed only when
		// the board read succeeded — nil is "could not read", never "absent".
		if describeTarget(item) == "operator" {
			if boardIDs := p.fetchBoardIDs(ctx); boardIDs != nil && !boardIDs[itemID] {
				_, _ = fmt.Fprintln(out, "ON_BOARD: no")
			}
		}
		return 0
	}
	answeredBy := item["answered_by"]
	answeredClient := describeClient(item)
	decision := item["decision"]
	content := ""
	switch {
	case described != nil:
		content = *described
	case truthy(decision):
		content = "decision: " + pyStr(decision)
	default:
		content = fmt.Sprintf("(no answer content recorded; item is %s)", pyStr(item["state"]))
	}
	printActor := func() {
		if truthy(answeredBy) {
			_, _ = fmt.Fprintf(out, "ANSWERED_BY: %s\n", pyStr(answeredBy))
		}
		if answeredClient != "" {
			_, _ = fmt.Fprintf(out, "ANSWERED_CLIENT: %s\n", answeredClient)
		}
	}
	switch verdict.Verdict {
	case answeredattribution.Attributed:
		_, _ = fmt.Fprintf(out, "ANSWERED: %s\n", content)
		printActor()
		if answeredAt && truthy(item["answered_at"]) {
			_, _ = fmt.Fprintf(out, "ANSWERED_AT: %s\n", pyStr(item["answered_at"]))
		}
		if target {
			_, _ = fmt.Fprintf(out, "CARD_TARGET: %s\n", describeTarget(item))
		}
		return 0
	case answeredattribution.Declined:
		_, _ = fmt.Fprintf(out, "DECLINED: %s\n", content)
		printActor()
		if target {
			_, _ = fmt.Fprintf(out, "CARD_TARGET: %s\n", describeTarget(item))
		}
		return 0
	case answeredattribution.Hidden:
		_, _ = fmt.Fprintln(out, "HIDDEN")
		printActor()
		if target {
			_, _ = fmt.Fprintf(out, "CARD_TARGET: %s\n", describeTarget(item))
		}
		return 0
	default:
		// Not a failed poll — the poll succeeded and the item DID move. It is a refusal to
		// treat that movement as the operator's answer, so a caller reads it as OPEN.
		_, _ = fmt.Fprintf(out, "NOT_OPERATOR_ANSWERED: %s -- %s\n", content, verdict.Reason)
		printActor()
		if target {
			_, _ = fmt.Fprintf(out, "CARD_TARGET: %s\n", describeTarget(item))
		}
		return 0
	}
}

// Answered reports whether anyone acted on a card: answered, declined, hid or dismissed it.
//
// ⚠️ **It is wider than Poll's `ANSWERED:`, on purpose.** Poll releases a gate, so an act it
// cannot attribute to the operator reads as open there. This one closes a path: a card that
// may carry the operator's "no" must not read as never answered. False is only a live card,
// or one that ended without anyone touching it.
func Answered(ctx context.Context, cfg Config, itemID string) (bool, error) {
	if !isStoreItemID(itemID) {
		return false, bberrors.Errorf(ctx, "%s is not a store item id", pyRepr(itemID))
	}
	status, body, err := newPoller(cfg).get(ctx, "/api/1.0/attention/"+itemID)
	if err != nil {
		return false, bberrors.Wrapf(ctx, err, "read %s", itemID)
	}
	if status < 200 || status >= 300 {
		return false, bberrors.Errorf(ctx, "store returned %d for %s", status, itemID)
	}
	var item map[string]any
	if err := json.Unmarshal(body, &item); err != nil {
		return false, bberrors.Wrapf(ctx, err, "store returned an unparseable item for %s", itemID)
	}
	return answeredattribution.Classify(item).Verdict != answeredattribution.Nothing, nil
}

// Fetch reads one store item and returns its decoded record. found is false when the store
// does not hold it (a 404): the store removes an unanswered card whose expires_at has
// passed, so a missing item is an expired one.
func Fetch(ctx context.Context, cfg Config, itemID string) (map[string]any, bool, error) {
	if !isStoreItemID(itemID) {
		return nil, false, bberrors.Errorf(ctx, "%s is not a store item id", pyRepr(itemID))
	}
	status, body, err := newPoller(cfg).get(ctx, "/api/1.0/attention/"+itemID)
	if err != nil {
		return nil, false, bberrors.Wrapf(ctx, err, "read %s", itemID)
	}
	if status == http.StatusNotFound {
		return nil, false, nil
	}
	if status < 200 || status >= 300 {
		return nil, false, bberrors.Errorf(ctx, "store returned %d for %s", status, itemID)
	}
	var item map[string]any
	if err := json.Unmarshal(body, &item); err != nil {
		return nil, false, bberrors.Wrapf(ctx, err, "store returned an unparseable item for %s", itemID)
	}
	return item, true, nil
}

// isStoreItemID reports whether candidate has the shape the store mints for an item id.
func isStoreItemID(candidate string) bool {
	if utf8.RuneCountInString(candidate) != storeItemIDLen {
		return false
	}
	for _, char := range candidate {
		if !strings.ContainsRune(storeItemIDChars, char) {
			return false
		}
	}
	return true
}

// poller is one configured store client.
type poller struct {
	store   string
	timeout time.Duration
	token   string
	client  *http.Client
}

func newPoller(cfg Config) poller {
	store := strings.TrimRight(cfg.StoreURL, "/")
	if store == "" {
		store = defaultStore
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	return poller{store: store, timeout: timeout, token: cfg.Token, client: client}
}

// get performs one authenticated GET against the store and returns the status and body.
func (p poller) get(ctx context.Context, path string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.store+path, nil)
	if err != nil {
		return 0, nil, err
	}
	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

// reportTransportFailure prints the transport-failure line, naming a timeout as a timeout.
func (p poller) reportTransportFailure(err error, out io.Writer) int {
	if isTimeout(err) {
		_, _ = fmt.Fprintf(out,
			"FAILED: attention store at %s did not answer within %ss (timed out — which is "+
				"NOT proof the store is unreachable).\n",
			p.store, strconv.FormatFloat(p.timeout.Seconds(), 'g', -1, 64))
		return 1
	}
	_, _ = fmt.Fprintf(out, "FAILED: attention store unreachable at %s (%s)\n", p.store, transportReason(err))
	return 1
}

// isTimeout reports whether err is a deadline or socket timeout.
func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}

// transportReason renders the underlying cause without the request wrapper's URL echo.
func transportReason(err error) string {
	var urlErr interface{ Unwrap() error }
	if errors.As(err, &urlErr) {
		if inner := urlErr.Unwrap(); inner != nil {
			return inner.Error()
		}
	}
	return err.Error()
}

// fetchBoardIDs returns the item ids the board's read renders, or nil when it could not be
// read. nil and an empty set are different facts and never render the same.
func (p poller) fetchBoardIDs(ctx context.Context) map[string]bool {
	status, body, err := p.get(ctx, "/api/1.0/attention/board")
	if err != nil || status != http.StatusOK {
		return nil
	}
	var raw any
	if json.Unmarshal(body, &raw) != nil {
		return nil
	}
	rows, ok := raw.([]any)
	if !ok {
		return nil
	}
	ids := map[string]bool{}
	for _, row := range rows {
		entry, ok := row.(map[string]any)
		if !ok {
			continue
		}
		if value := entry["item_id"]; truthy(value) {
			ids[pyStr(value)] = true
		}
	}
	return ids
}

// truthy mirrors Python truthiness for the JSON-decoded value shapes.
func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		return typed != ""
	case bool:
		return typed
	case float64:
		return typed != 0
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	}
	return true
}

// pyStr renders a value the way Python's str() does for the types this package sees.
func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return typed
	case float64:
		if typed == math.Trunc(typed) && math.Abs(typed) < 1e16 {
			return strconv.FormatFloat(typed, 'f', -1, 64)
		}
		return strconv.FormatFloat(typed, 'g', -1, 64)
	}
	return fmt.Sprint(value)
}

// pyRepr renders a string the way Python's repr() does for the ids this package refuses.
func pyRepr(value string) string {
	quote := byte('\'')
	if strings.Contains(value, "'") && !strings.Contains(value, "\"") {
		quote = '"'
	}
	var b strings.Builder
	b.WriteByte(quote)
	for _, char := range value {
		switch char {
		case '\\':
			b.WriteString(`\\`)
		case rune(quote):
			b.WriteByte('\\')
			b.WriteRune(char)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(char)
		}
	}
	b.WriteByte(quote)
	return b.String()
}
