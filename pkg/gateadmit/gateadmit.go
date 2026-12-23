// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package gateadmit is the Go home of the former gate-admit script — the pre-dispatch
// admission for a wake line: `admit`, or `skip | <reason>`.
//
// `commands/steps/attention-watcher.md` tells a manager to dispatch the gate answerer
// on every `attention gate: <token>` line. That token is frequently a SESSION (producer)
// id rather than an item id, and dispatching on a phantom line buys a wasted agent turn
// and a 404. This is the executable the dispatch rule calls FIRST, model-free and cheap.
//
// Verdicts:
//
//	admit                              at least one open item behind the token
//	skip | not a store item            no open item, and not a session
//	skip | session has no open items   a real session with nothing open
//	skip | acknowledgement card        the open item is an ack card no answerer kind accepts
//	skip | registry unreadable         cannot tell a session from junk
//	skip | store unreadable            the store could not be read
//
// Exit status is 0 for `admit` and 1 for every `skip`, so the rule is a plain `&&`
// rather than a parse of stdout.
//
// ⚠️ A session token that DOES resolve to open items must be admitted. Filtering those
// lines out as "not a store item" is the regression that left 231 of 239 woken
// manager-tier gates unevaluated (measured 2026-11-29).
package gateadmit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg"
)

// Verdict values, the Python's own.
const (
	// VerdictAdmit is printed when the token names an open item or a session holding one.
	VerdictAdmit = "admit"
	// SkipNotStoreItem is printed when the token names no open item and no live session.
	SkipNotStoreItem = "skip | not a store item"
	// SkipSessionNoOpenItems is printed for a live session that holds nothing open.
	SkipSessionNoOpenItems = "skip | session has no open items"
	// SkipAcknowledgementCard is printed for an open acknowledgement card — an ack card no
	// gate-answerer kind accepts, so dispatching one buys a turn that can only report
	// "not a permission or pick card".
	SkipAcknowledgementCard = "skip | acknowledgement card"
	// SkipRegistryUnreadable is printed when the session registry cannot be read.
	SkipRegistryUnreadable = "skip | registry unreadable"
	// SkipStoreUnreadable is printed when the attention store cannot be read.
	SkipStoreUnreadable = "skip | store unreadable"
)

// Defaults, identical to the Python's.
const (
	// DefaultStoreURL is where the open items live.
	DefaultStoreURL = "http://localhost:18080"
	// DefaultTimeout is the store read timeout when ATTENTION_STORE_TIMEOUT is unset.
	DefaultTimeout = 3 * time.Second
	// StoreTimeoutEnv overrides the store read timeout, in seconds.
	StoreTimeoutEnv = "ATTENTION_STORE_TIMEOUT"
	// StoreURLEnv overrides the store base URL.
	StoreURLEnv = "ATTENTION_STORE_URL"
)

// sessionTokenRe is a SESSION token: a full session id, or the 8-hex prefix a wake line
// carries. Kept identical to the checker's — the two must agree on what a session-shaped
// token is, or admission and the checker disagree about the same line.
var sessionTokenRe = regexp.MustCompile(`^(?:[0-9a-fA-F]{8}|[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-` +
	`[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})$`)

// storeBase is `ATTENTION_STORE_URL` (default DefaultStoreURL) with trailing slashes trimmed.
func storeBase() string {
	raw := DefaultStoreURL
	if value, ok := os.LookupEnv(StoreURLEnv); ok {
		raw = value
	}
	return strings.TrimRight(raw, "/")
}

// storeTimeout is `ATTENTION_STORE_TIMEOUT` seconds, defaulting to DefaultTimeout.
func storeTimeout() time.Duration {
	raw, ok := os.LookupEnv(StoreTimeoutEnv)
	if !ok {
		return DefaultTimeout
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || seconds < 0 {
		return DefaultTimeout
	}
	return time.Duration(seconds * float64(time.Second))
}

// getJSON returns the parsed body, an empty object on a 404, and ok=false on any other
// failure.
func getJSON(url string) (any, bool) {
	client := &http.Client{Timeout: storeTimeout()}
	resp, err := client.Get(url)
	if err != nil {
		return nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return map[string]any{}, true
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, false
	}
	decoder := json.NewDecoder(resp.Body)
	decoder.UseNumber()
	var body any
	if err := decoder.Decode(&body); err != nil {
		return nil, false
	}
	return body, true
}

// ReadOpenItems returns the OPEN item list, and ok=false when it cannot be read.
//
// `path` reads a fixture of the same shape as `GET /api/1.0/attention` (a bare list, or
// `{"items": [...]}`) — the injectable item set the flip test moves an id into and out
// of, without touching the live store.
func ReadOpenItems(path string) ([]map[string]any, bool) {
	var data any
	if path != "" {
		body, err := os.ReadFile(path)
		if err != nil {
			return nil, false
		}
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.UseNumber()
		if err := decoder.Decode(&data); err != nil {
			return nil, false
		}
	} else {
		got, ok := getJSON(storeBase() + "/api/1.0/attention")
		if !ok {
			return nil, false
		}
		data = got
	}
	if asMap, ok := data.(map[string]any); ok {
		data = asMap["items"]
	}
	list, ok := data.([]any)
	if !ok {
		return nil, false
	}
	out := make([]map[string]any, 0, len(list))
	for _, entry := range list {
		asMap, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if state, _ := asMap["state"].(string); state == "open" {
			out = append(out, asMap)
		}
	}
	return out, true
}

// scalarString mirrors Python's `str(value or "")` for the scalar JSON shapes the store
// emits: strings stay, numbers keep their literal text, booleans lowercase.
func scalarString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	default:
		return ""
	}
}

// ExpandSessionToken returns the open items a SESSION token names — a full session id,
// or its 8-hex prefix.
//
// Same behaviour as the checker's; see the long note in gate-answer-check for why this
// expansion must not be narrowed to an item-id test.
func ExpandSessionToken(token string, items []map[string]any) []map[string]any {
	if token == "" {
		return nil
	}
	want := strings.ToLower(token)
	prefix := len(want) == 8
	var out []map[string]any
	for _, it := range items {
		producer := strings.ToLower(scalarString(it["producer_id"]))
		if producer == "" {
			continue
		}
		if producer == want || (prefix && strings.HasPrefix(producer, want)) {
			out = append(out, it)
		}
	}
	return out
}

// IsAcknowledgementCard reports whether an open item is an acknowledgement card: an
// `answer_mechanism: ack` card, or an `answer_mechanism: message` card whose
// `interrupt_class` is `ack`. Decided from the store item's fields alone, fail-open —
// anything else (including a missing or unknown mechanism) is not an ack card.
func IsAcknowledgementCard(item map[string]any) bool {
	mechanism := scalarString(item["answer_mechanism"])
	if mechanism == "ack" {
		return true
	}
	return mechanism == "message" && scalarString(item["interrupt_class"]) == "ack"
}

// Admit returns the admission verdict for one wake-line token.
//
// ⚠️ An `hst:<item-id>` token carries its prefix, and the prefix is stripped here. The
// dispatch rule names both shapes, so a token arriving with `hst:` still in it is a real
// item id wearing a prefix. Admitting only the bare form would drop every legacy gate.
func Admit(token string, items []map[string]any, sessions map[string]bool) string {
	if strings.TrimSpace(token) == "" {
		return SkipNotStoreItem
	}
	want := strings.ToLower(strings.TrimSpace(token))
	if strings.HasPrefix(want, "hst:") {
		want = strings.TrimSpace(want[len("hst:"):])
	}
	if want == "" {
		return SkipNotStoreItem
	}

	// Filtered here as well as in ReadOpenItems, deliberately: a closed card is not a
	// gate, and a caller that hands this function a raw store response must not get an
	// `admit` for one. A missing `state` is not open either.
	openItems := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if state, _ := it["state"].(string); state == "open" {
			openItems = append(openItems, it)
		}
	}

	for _, it := range openItems {
		if strings.ToLower(scalarString(it["item_id"])) == want {
			if IsAcknowledgementCard(it) {
				return SkipAcknowledgementCard
			}
			return VerdictAdmit
		}
	}
	expanded := ExpandSessionToken(want, openItems)
	if len(expanded) > 0 {
		ackOnly := true
		for _, it := range expanded {
			if !IsAcknowledgementCard(it) {
				ackOnly = false
				break
			}
		}
		if ackOnly {
			return SkipAcknowledgementCard
		}
		return VerdictAdmit
	}
	if !sessionTokenRe.MatchString(want) {
		return SkipNotStoreItem
	}
	if sessions == nil {
		return SkipRegistryUnreadable
	}
	for sid := range sessions {
		if strings.HasPrefix(strings.ToLower(sid), want) {
			return SkipSessionNoOpenItems
		}
	}
	return SkipNotStoreItem
}

type options struct {
	token    string
	items    string
	registry string
}

// parseArgs mirrors the Python argparse contract: one optional positional token, plus
// `--items` and `--registry` in either `--flag value` or `--flag=value` form.
func parseArgs(argv []string) (options, string) {
	var opts options
	var positionals []string
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		switch {
		case arg == "--items" || arg == "--registry":
			if index+1 >= len(argv) {
				return opts, fmt.Sprintf("argument %s: expected one argument", arg)
			}
			index++
			if arg == "--items" {
				opts.items = argv[index]
			} else {
				opts.registry = argv[index]
			}
		case strings.HasPrefix(arg, "--items="):
			opts.items = strings.TrimPrefix(arg, "--items=")
		case strings.HasPrefix(arg, "--registry="):
			opts.registry = strings.TrimPrefix(arg, "--registry=")
		case arg == "-h" || arg == "--help":
			return opts, "help"
		case strings.HasPrefix(arg, "-") && arg != "-":
			return opts, fmt.Sprintf("unrecognized arguments: %s", arg)
		default:
			positionals = append(positionals, arg)
		}
	}
	if len(positionals) > 1 {
		return opts, "unrecognized arguments: " + strings.Join(positionals[1:], " ")
	}
	if len(positionals) == 1 {
		opts.token = positionals[0]
	}
	return opts, ""
}

// Main is `claude-wrapper gate-admit`: the Python's main(argv).
func Main(_ context.Context, argv []string, out, errOut io.Writer) int {
	opts, parseError := parseArgs(argv)
	if parseError == "help" {
		fmt.Fprintln(out, "usage: gate-admit [token] [--items fixture.json] [--registry dir]")
		return 0
	}
	if parseError != "" {
		fmt.Fprintln(errOut, "usage: gate-admit [token] [--items fixture.json] [--registry dir]")
		fmt.Fprintf(errOut, "gate-admit: error: %s\n", parseError)
		return 2
	}
	items, ok := ReadOpenItems(opts.items)
	if !ok {
		fmt.Fprintln(out, SkipStoreUnreadable)
		return 1
	}
	verdict := Admit(opts.token, items, pkg.LiveIDs(opts.registry))
	fmt.Fprintln(out, verdict)
	if verdict == VerdictAdmit {
		return 0
	}
	return 1
}
