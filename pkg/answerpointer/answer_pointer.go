// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package answerpointer is the `Stop` hook that points at the board answers
// still held for this session.
//
// ⚠️ THE HOOK ONLY POINTS. The harness frames a hook's output as data that
// "carries no message, answer or approval from the user", so an answer label
// in hook text would have no authority — and a session must refuse an approval
// in it. The pointer therefore names only the card id, a shortened single-line
// question and the click time; the session reads the answer itself with
// `attention-ask poll <item id>`, where the store's record is the authority.
//
// ⚠️ FAIL-OPEN, ALWAYS. This runs on every session's Stop. An error must never
// block or delay a turn, so every failure path returns 0 silently.
//
// ⚠️ BOUNDED. The whole run has one 2-second deadline and every request a
// shorter one, so a slow or wedged store cannot hold a turn's Stop for the
// hook's own timeout.
//
// ⚠️ EXIT 2 IS THE DELIVERY. Claude Code feeds a Stop hook's stderr back to the
// model and continues the turn, so the pointer text on stderr IS the delivery.
// Two Stop hooks exiting 2 at the same end both reach the model in the one
// combined feedback message.
package answerpointer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// DefaultStoreURL is the attention store when `ATTENTION_STORE_URL` is unset.
const DefaultStoreURL = "http://localhost:18080"

// QuestionLimit is the longest question text a pointer carries, in runes. It
// is short enough that a card's payload cannot read as a second instruction.
const QuestionLimit = 80

// OverallDeadline bounds one whole run — every request and every claim. It is
// well under the hook's own timeout so a slow store never holds a turn's Stop.
const OverallDeadline = 2 * time.Second

// DefaultRequestTimeout bounds one request inside the run. It is shorter than
// OverallDeadline so a slow first read still leaves room for a claim.
const DefaultRequestTimeout = 800 * time.Millisecond

// itemIDPattern is the shape of a card id the pointer may render: 32 lowercase
// hex characters. Anything else is skipped rather than printed.
var itemIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Answer is the stored answer content the pointer reads only to skip a hidden
// answer. The label is never rendered.
type Answer struct {
	Kind   string   `json:"kind"`
	Value  string   `json:"value"`
	Values []string `json:"values,omitempty"`
}

// Item is one attention item as the store's open read serializes it.
type Item struct {
	ItemID          string  `json:"item_id"`
	ProducerID      string  `json:"producer_id"`
	State           string  `json:"state"`
	AnswerID        string  `json:"answer_id"`
	AnsweredAt      string  `json:"answered_at"`
	Payload         string  `json:"payload"`
	AnswerMechanism string  `json:"answer_mechanism"`
	WorkerMode      string  `json:"worker_mode"`
	DedupKey        string  `json:"dedup_key"`
	InterruptClass  string  `json:"interrupt_class"`
	Answer          *Answer `json:"answer,omitempty"`
	// PointerReady is the attention controller's capability flag on a held
	// answer this route may point at. ⚠️ A controller that does not report it
	// leaves every item false, so the hook is inert until the controller half
	// (keep the card deliverable, settle it only on the poll's ANSWERED result
	// for this answer generation — never on the item id alone, which the
	// pointer text itself carries — and skip a claimed answer on the typed
	// route) is live — an install order alone would let the pointer and the idle
	// typed route both deliver one answer.
	PointerReady bool `json:"pointer_ready,omitempty"`
}

// Pointer is one board answer the session may read.
type Pointer struct {
	ItemID     string
	Question   string
	AnsweredAt string
}

// Pointerer lists the session's held board answers, claims each answer
// generation, and returns the pointers to emit. An answer already claimed (an
// earlier pointer or another route holds it) is skipped, so one answer id is
// pointed at once.
type Pointerer interface {
	Pointers(ctx context.Context, session string) ([]Pointer, error)
}

// HTTPPointerer talks to the attention store's HTTP API.
type HTTPPointerer struct {
	StoreURL string
	// Timeout bounds one request. Zero uses DefaultRequestTimeout.
	Timeout time.Duration
	// Deadline bounds the whole run. Zero uses OverallDeadline.
	Deadline time.Duration
	// Now returns the current time; nil uses time.Now. Seam for tests.
	Now func() time.Time
}

// Pointers reads the session's held answers and claims each one. A claim that
// was already live before this call (the same answer id was already pointed at)
// is skipped, so the pointer is emitted once per answer id.
func (p HTTPPointerer) Pointers(ctx context.Context, session string) ([]Pointer, error) {
	base := strings.TrimRight(p.StoreURL, "/")
	if base == "" {
		base = DefaultStoreURL
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	deadline := p.Deadline
	if deadline <= 0 {
		deadline = OverallDeadline
	}
	runCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	client := &http.Client{Timeout: timeout}
	now := p.Now
	if now == nil {
		now = time.Now
	}
	start := now()

	// ⚠️ The arms' OPEN read is cheaper than the history read: measured on this
	// host, GET /api/1.0/attention answers in ~2 ms (80 open items, 133 KB)
	// while GET /api/1.0/attention/history?producer_id=<session>&limit=1000
	// walks the history index per unseen session key (~0.9 s warm, up to ~6 s
	// under load; only a repeat read is cached). The open read returns every
	// session's open items, so the session filter runs here.
	items, err := p.held(runCtx, client, base, session)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}

	// ⚠️ A headless session has its own delivery route and is left untouched.
	// An unreadable record yields no pointer (fail open): the card stays
	// deliverable and the next turn end or the idle route delivers it.
	sessionType, ok := p.sessionType(runCtx, client, base, session)
	if !ok || sessionType == "headless" {
		return nil, nil
	}

	pointers := make([]Pointer, 0, len(items))
	for _, item := range items {
		if runCtx.Err() != nil {
			break
		}
		if !pointable(item) {
			continue
		}
		itemID, answeredAt, ok := cleanFields(item)
		if !ok {
			continue
		}
		claimedAt, err := p.claim(runCtx, client, base, item, session)
		if err != nil {
			continue
		}
		// ⚠️ ClaimAnswer returns an EXISTING live lease for the same session
		// unchanged, so a lease created before this call means the answer was
		// already pointed at — no second pointer.
		if claimedAt.Before(start.Add(-1 * time.Second)) {
			continue
		}
		pointers = append(pointers, Pointer{
			ItemID:     itemID,
			Question:   ShortQuestion(item.Payload),
			AnsweredAt: answeredAt,
		})
	}
	return pointers, nil
}

// sessionType reads the session record's session_type. ok=false when the
// record is absent or unreadable.
func (p HTTPPointerer) sessionType(
	ctx context.Context,
	client *http.Client,
	base string,
	session string,
) (string, bool) {
	endpoint := base + "/api/1.0/session-record/" + url.PathEscape(session)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var record struct {
		SessionType string `json:"session_type"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&record); err != nil {
		return "", false
	}
	return record.SessionType, true
}

// held reads the store's open set and keeps this session's answers still held
// for delivery: state open with an answer recorded.
func (p HTTPPointerer) held(
	ctx context.Context,
	client *http.Client,
	base string,
	session string,
) ([]Item, error) {
	endpoint := base + "/api/1.0/attention"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.Errorf(ctx, "open read answered %d", resp.StatusCode)
	}
	var items []Item
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return nil, err
	}
	held := make([]Item, 0, len(items))
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		if item.ProducerID != session {
			continue
		}
		if item.State == "open" && item.AnsweredAt != "" && item.AnswerID != "" {
			held = append(held, item)
		}
	}
	return held, nil
}

// pointable reports whether the card is one this route may point at.
//
// ⚠️ The controller's `pointer_ready` capability gates the whole route: a
// controller that does not report it gets no pointer, so the hook is inert
// until the controller half is live.
//
// ⚠️ Permission cards and command-approval cards are left to their own routes
// (a permission prompt is never released by this route; a command-approval
// answer is consumed by the approve-run helper). A hidden answer is "handled
// elsewhere" and carries nothing to read. A headless card is not pointed at.
func pointable(item Item) bool {
	if !item.PointerReady {
		return false
	}
	if item.AnswerMechanism == "permission" {
		return false
	}
	if strings.HasPrefix(item.DedupKey, "command-approval:") &&
		item.InterruptClass == "approve" {
		return false
	}
	if item.WorkerMode == "headless" {
		return false
	}
	if item.Answer != nil && item.Answer.Kind == "hidden" {
		return false
	}
	return true
}

// cleanFields returns the card id and click time only when each has its
// expected shape: a 32-character lowercase hex id and an RFC3339 timestamp
// re-rendered in the same form. Anything else is skipped, so the text the hook
// writes to stderr carries expected characters only.
func cleanFields(item Item) (itemID, answeredAt string, ok bool) {
	if !itemIDPattern.MatchString(item.ItemID) {
		return "", "", false
	}
	parsed, err := time.Parse(time.RFC3339, item.AnsweredAt)
	if err != nil {
		return "", "", false
	}
	return item.ItemID, parsed.Format(time.RFC3339), true
}

// claim POSTs the claim for one item's current answer generation and returns
// its claimed_at. A missing or unreadable claimed_at is an error: the caller
// skips the item rather than risk a second pointer.
func (p HTTPPointerer) claim(
	ctx context.Context,
	client *http.Client,
	base string,
	item Item,
	session string,
) (time.Time, error) {
	body, err := json.Marshal(map[string]string{
		"answer_id":  item.AnswerID,
		"session_id": session,
	})
	if err != nil {
		return time.Time{}, err
	}
	endpoint := base + "/api/1.0/attention/" + url.PathEscape(item.ItemID) + "/claim-answer"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return time.Time{}, errors.Errorf(ctx, "claim answered %d", resp.StatusCode)
	}
	var claim struct {
		ClaimToken string `json:"claim_token"`
		ClaimedAt  string `json:"claimed_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&claim); err != nil {
		return time.Time{}, err
	}
	if claim.ClaimToken == "" {
		return time.Time{}, errors.Errorf(ctx, "claim returned no token")
	}
	if claim.ClaimedAt == "" {
		return time.Time{}, errors.Errorf(ctx, "claim returned no claimed_at")
	}
	parsed, err := time.Parse(time.RFC3339, claim.ClaimedAt)
	if err != nil {
		return time.Time{}, errors.Wrap(ctx, err, "claim claimed_at unreadable")
	}
	return parsed, nil
}

// ShortQuestion renders a card's payload as one line of at most QuestionLimit
// runes. Every whitespace run — newlines included — collapses to one space and
// control characters are dropped, so a payload cannot add a second line or a
// second instruction.
func ShortQuestion(payload string) string {
	question := strings.Join(strings.Fields(stripControl(payload)), " ")
	if question == "" {
		return "(no question text)"
	}
	runes := []rune(question)
	if len(runes) > QuestionLimit {
		return string(runes[:QuestionLimit-1]) + "…"
	}
	return question
}

// stripControl drops control characters (including newlines and tabs) from s.
func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

// Render renders the pointers, one per line.
func Render(pointers []Pointer) string {
	lines := make([]string, 0, len(pointers))
	for _, pointer := range pointers {
		lines = append(lines, RenderPointer(pointer))
	}
	return strings.Join(lines, "\n")
}

// RenderPointer renders one pointer: the card id, a shortened single-line
// question and the click time — never the answer.
func RenderPointer(pointer Pointer) string {
	return fmt.Sprintf(
		"Board card %s (%s) was answered at %s while you were busy. "+
			"Read the answer with `attention-ask poll %s` and act on it.",
		pointer.ItemID, pointer.Question, pointer.AnsweredAt, pointer.ItemID,
	)
}

// payload is the Stop hook's stdin document.
type payload struct {
	StopHookActive bool   `json:"stop_hook_active"`
	SessionID      string `json:"session_id"`
}

// Run reads the Stop payload from stdin, lists the session's held board
// answers, claims each and writes the pointers to errOut, returning 2 (the
// delivery) — or 0 on every failure path.
func Run(ctx context.Context, stdin io.Reader, pointerer Pointerer, errOut io.Writer) int {
	var p payload
	if err := json.NewDecoder(stdin).Decode(&p); err != nil {
		return 0
	}
	// ⚠️ A hook-continued turn's end does not point: the answer that arrived
	// during it stays deliverable for the next turn end or the idle route.
	if p.StopHookActive {
		return 0
	}
	session := strings.TrimSpace(p.SessionID)
	if session == "" {
		return 0
	}
	pointers, err := pointerer.Pointers(ctx, session)
	if err != nil || len(pointers) == 0 {
		return 0
	}
	fmt.Fprintln(errOut, Render(pointers))
	return 2
}
