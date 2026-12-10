// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package attentionanswer answers an item on the attention stack and names the session it
// routes back to. A port of `scripts/attention-answer.py`, slice (a): the store client, the
// session-registry target resolution, and the `next` and `dismiss` verbs.
//
// The store records the answer; this package never delivers it. Delivery is a cross-session
// SendMessage, which only a Claude session can send, so the caller does it from the TARGET
// line printed here.
//
// `answer` and `attempt` stay in the Python until their own slices land: they carry the
// Stop-hook mirror branch and the permission-delivery wait, which are not part of this one.
package attentionanswer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

const (
	// defaultStore is the local attention store the fleet runs.
	defaultStore = "http://localhost:18080"
	// defaultTimeout bounds one store call. A hung store must cost a clear failure, never a
	// stalled session.
	defaultTimeout = 3 * time.Second
	// defaultArm is the arm this verb speaks for when `--by` is not given.
	defaultArm = "supervisor:attention-next"
	// payloadWidth truncates the payload column in `next`.
	payloadWidth = 160
)

// Config is the environment the verbs read. Every path and URL is a field so a test can
// point the package at a fixture instead of the operator's machine.
type Config struct {
	// StoreURL is the attention store root, without a trailing slash.
	StoreURL string
	// Timeout bounds one store call.
	Timeout time.Duration
	// SessionsDir holds one `<pid>.json` per live session.
	SessionsDir string
	// StateDir holds the attention event logs the mirror check reads.
	StateDir string
	// Client is the HTTP client; nil means a client with Timeout.
	Client *http.Client
}

// NewConfig reads the environment the way the Python did.
func NewConfig() Config {
	store := strings.TrimRight(envOr("ATTENTION_STORE_URL", defaultStore), "/")
	timeout := defaultTimeout
	if raw := os.Getenv("ATTENTION_STORE_TIMEOUT"); raw != "" {
		if parsed, err := time.ParseDuration(raw + "s"); err == nil {
			timeout = parsed
		}
	}
	home, _ := os.UserHomeDir()
	return Config{
		StoreURL:    store,
		Timeout:     timeout,
		SessionsDir: envOr("CLAUDE_SESSIONS_DIR", filepath.Join(home, ".claude", "sessions")),
		StateDir:    envOr("ATTENTION_STATE_DIR", filepath.Join(home, ".claude", "state", "attention")),
	}
}

// envOr returns the environment value, or fallback when it is unset or empty.
func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// Item is one attention item, modelled to the fields these verbs read.
type Item struct {
	ItemID          string `json:"item_id"`
	State           string `json:"state"`
	CreatedAt       string `json:"created_at"`
	Payload         string `json:"payload"`
	AnswerMechanism string `json:"answer_mechanism"`
	InterruptClass  string `json:"interrupt_class"`
	ProducerID      string `json:"producer_id"`
	// Options are the labels a pick offers, in the card's own order.
	Options []Option `json:"options"`
}

// Option is one selectable label on a card.
type Option struct {
	Label string `json:"label"`
}

// RegistryEntry is one session-registry record, modelled to the fields the join reads.
type RegistryEntry struct {
	SessionID string `json:"sessionId"`
	Name      string `json:"name"`
}

// Run dispatches one verb. argv is the argument list after the subcommand name.
func Run(ctx context.Context, cfg Config, argv []string, out, errOut io.Writer) int {
	if len(argv) == 0 {
		_, _ = fmt.Fprintln(errOut, "usage: attention-answer <next|dismiss> ...")
		return 2
	}
	switch argv[0] {
	case "next":
		return CmdNext(ctx, cfg, LoadRegistry(cfg.SessionsDir), out)
	case "dismiss":
		itemID, by, ok := parseItemAndArm(argv[1:], errOut)
		if !ok {
			return 2
		}
		return CmdDismiss(ctx, cfg, itemID, by, out)
	case "attempt":
		// `--by` is the CARRIER on this verb: it names the arm that attempted the delivery.
		itemID, carrier, ok := parseItemAndArm(argv[1:], errOut)
		if !ok {
			return 2
		}
		return CmdAttempt(ctx, cfg, cfg.StateDir, itemID, carrier, parseOutcome(argv[1:]), out)
	default:
		_, _ = fmt.Fprintf(errOut, "unknown verb %q\n", argv[0])
		return 2
	}
}

// parseItemAndArm reads `<item_id> [--by ARM]`, the shape both verbs share.
func parseItemAndArm(argv []string, errOut io.Writer) (string, string, bool) {
	itemID := ""
	by := defaultArm
	for i := 0; i < len(argv); i++ {
		switch {
		case argv[i] == "--by" && i+1 < len(argv):
			by = argv[i+1]
			i++
		case strings.HasPrefix(argv[i], "--by="):
			by = strings.TrimPrefix(argv[i], "--by=")
		case itemID == "" && !strings.HasPrefix(argv[i], "-"):
			itemID = argv[i]
		}
	}
	if itemID == "" {
		_, _ = fmt.Fprintln(errOut, "FAILED: an item id is required")
		return "", "", false
	}
	return itemID, by, true
}

// parseOutcome reads `--outcome <delivered|failed>` from argv, or "" when absent.
func parseOutcome(argv []string) string {
	for i := 0; i < len(argv); i++ {
		if argv[i] == "--outcome" && i+1 < len(argv) {
			return argv[i+1]
		}
		if strings.HasPrefix(argv[i], "--outcome=") {
			return strings.TrimPrefix(argv[i], "--outcome=")
		}
	}
	return ""
}

// LoadRegistry returns every readable registry entry. An unreadable file is skipped, not fatal.
func LoadRegistry(dir string) []RegistryEntry {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil
	}
	entries := make([]RegistryEntry, 0, len(paths))
	for _, path := range paths {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		var entry RegistryEntry
		if json.Unmarshal(data, &entry) != nil {
			continue
		}
		entries = append(entries, entry)
	}
	return entries
}

// ResolveTarget returns the delivery name, or a reason it cannot be delivered.
func ResolveTarget(producerID string, registry []RegistryEntry) (string, string) {
	var matches []RegistryEntry
	for _, entry := range registry {
		if entry.SessionID == producerID {
			matches = append(matches, entry)
		}
	}
	if len(matches) == 0 {
		return "", "session exited"
	}
	name := matches[0].Name
	if name == "" {
		return "", "session has no name"
	}
	sharing := 0
	for _, entry := range registry {
		if entry.Name == name {
			sharing++
		}
	}
	if sharing > 1 {
		return "", fmt.Sprintf("name ambiguous (%d sessions named %q)", sharing, name)
	}
	return name, ""
}

// TargetLine is the one-line delivery verdict the caller reads.
func TargetLine(producerID string, registry []RegistryEntry) string {
	if name, reason := ResolveTarget(producerID, registry); name != "" {
		return "TARGET: " + name
	} else {
		return "UNDELIVERABLE: " + reason
	}
}

// FetchOpen returns the open items, oldest first.
func FetchOpen(ctx context.Context, cfg Config) ([]Item, error) {
	var items []Item
	if err := getJSON(ctx, cfg, cfg.StoreURL+"/api/1.0/attention", &items); err != nil {
		return nil, err
	}
	open := make([]Item, 0, len(items))
	for _, item := range items {
		if item.State == "open" {
			open = append(open, item)
		}
	}
	sort.SliceStable(open, func(i, j int) bool { return open[i].CreatedAt < open[j].CreatedAt })
	return open, nil
}

// PostClose closes an item — the dismiss verb's one store call.
//
// `closed` is terminal: the store rejects `closed -> closed` as an illegal transition, so a
// second dismiss exits non-zero rather than reading as a silent no-op.
func PostClose(ctx context.Context, cfg Config, itemID, answeredBy string) error {
	body, err := json.Marshal(map[string]string{"answered_by": answeredBy})
	if err != nil {
		return errors.Wrap(ctx, err, "marshal close body")
	}
	return postJSON(ctx, cfg, cfg.StoreURL+"/api/1.0/attention/"+itemID+"/close", body, nil)
}

// CmdNext lists the open items, oldest first, each with its delivery target.
func CmdNext(ctx context.Context, cfg Config, registry []RegistryEntry, out io.Writer) int {
	items, err := FetchOpen(ctx, cfg)
	if err != nil {
		return storeFailure(ctx, cfg, err, out)
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintln(out, "No open items.")
		return 0
	}
	for n, item := range items {
		payload := truncate(strings.Join(strings.Fields(item.Payload), " "), payloadWidth)
		mechanism := item.AnswerMechanism
		if mechanism == "" {
			mechanism = "?"
		}
		class := item.InterruptClass
		if class == "" {
			class = "?"
		}
		var route string
		switch mechanism {
		case "message":
			route = TargetLine(item.ProducerID, registry)
		case "permission":
			// No session to name: the spawning server polls the store for the verdict, so
			// what the operator needs is the way in, not a recipient.
			route = "answerable here with --decision allow|deny (delivered by supervisor poll)"
		default:
			route = fmt.Sprintf("not answerable here (%s)", mechanism)
		}
		_, _ = fmt.Fprintf(out, "%d. [%s] %s -- %s\n", n+1, class, item.ItemID, payload)
		_, _ = fmt.Fprintf(out, "   %s\n", route)
	}
	return 0
}

// CmdDismiss retires a card without answering it: the item leaves the queue, no answer is
// stored, and the record says which arm closed it.
func CmdDismiss(ctx context.Context, cfg Config, itemID, answeredBy string, out io.Writer) int {
	if err := PostClose(ctx, cfg, itemID, answeredBy); err != nil {
		return storeFailure(ctx, cfg, err, out)
	}
	_, _ = fmt.Fprintf(out, "DISMISSED: %s\n", itemID)
	return 0
}

// storeFailure prints the Python's two failure lines and returns 1.
func storeFailure(ctx context.Context, cfg Config, err error, out io.Writer) int {
	var status *StatusError
	if asStatus(err, &status) {
		_, _ = fmt.Fprintf(out, "FAILED: store returned %d\n", status.Code)
		return 1
	}
	_, _ = fmt.Fprintf(out, "FAILED: attention store unreachable at %s (%v)\n", cfg.StoreURL, err)
	return 1
}

// asStatus reports whether err is a non-2xx store response.
func asStatus(err error, target **StatusError) bool {
	status, ok := err.(*StatusError)
	if ok {
		*target = status
	}
	return ok
}

// StatusError is a non-2xx store response.
type StatusError struct {
	Code int
	Body []byte
}

// Error renders the status.
func (e *StatusError) Error() string { return fmt.Sprintf("store returned %d", e.Code) }

// getJSON reads one store endpoint into target.
func getJSON(ctx context.Context, cfg Config, url string, target any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errors.Wrap(ctx, err, "build request")
	}
	response, err := client(cfg).Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &StatusError{Code: response.StatusCode, Body: body}
	}
	if target == nil {
		return nil
	}
	return errors.Wrap(ctx, json.Unmarshal(body, target), "decode store response")
}

// postJSON posts one body to a store endpoint and decodes the answer into target when set.
func postJSON(ctx context.Context, cfg Config, url string, body []byte, target any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(body)))
	if err != nil {
		return errors.Wrap(ctx, err, "build request")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client(cfg).Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &StatusError{Code: response.StatusCode, Body: answer}
	}
	if target == nil {
		return nil
	}
	return errors.Wrap(ctx, json.Unmarshal(answer, target), "decode store response")
}

// newJSONRequest builds a POST request carrying body as JSON.
func newJSONRequest(ctx context.Context, url string, body []byte) (*http.Request, error) {
	request, err := http.NewRequestWithContext(
		ctx, http.MethodPost, url, strings.NewReader(string(body)))
	if err != nil {
		return nil, errors.Wrap(ctx, err, "build request")
	}
	request.Header.Set("Content-Type", "application/json")
	return request, nil
}

// doJSON sends request and decodes the response into target.
func doJSON(cfg Config, request *http.Request, target any) error {
	response, err := client(cfg).Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &StatusError{Code: response.StatusCode, Body: body}
	}
	if target == nil {
		return nil
	}
	return errors.Wrap(request.Context(), json.Unmarshal(body, target), "decode store response")
}

// client returns the configured client, or one bounded by the timeout.
func client(cfg Config) *http.Client {
	if cfg.Client != nil {
		return cfg.Client
	}
	return &http.Client{Timeout: cfg.Timeout}
}

// truncate cuts s to at most n runes.
func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}
