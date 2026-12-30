// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

// AttentionPath is attention-controller's create-card route.
const AttentionPath = "/api/1.0/attention"

// AttentionPostRequest is one condition card the watchdog posts.
//
// It carries the fields the store's schema requires of a producer that asks
// nothing: `producer_kind: cron` and `answer_mechanism: ack` say "this is a
// report, not a question", and `liveness_ref` names the owner so the store's
// prune rule does not treat the card as an abandoned ask.
type AttentionPostRequest struct {
	ProducerID      string
	ProducerKind    string
	LivenessRef     string
	DedupKey        string
	InterruptClass  string
	Payload         string
	AnswerMechanism string
	// Context is what the card is blocked on and why it matters. Omitted when empty.
	Context string
	// Risk is the declared risk, or empty for "declared nothing". Omitted when empty.
	Risk string
	// Options are the selectable labels on a `pick` card.
	//
	// ⚠️ **A pick card without them cannot be answered**: the answer names one of these
	// labels, so a card posted bare leaves the asker with nothing to adopt. Omitted when nil.
	Options []AttentionOption
	// ExpiresAt is the card's deadline as an RFC3339 stamp. Omitted when empty.
	//
	// ⚠️ **Without a bound a card nobody answers lives on the board forever**, which is why
	// every question poster sets one.
	ExpiresAt string
}

// AttentionOption is one selectable label on a pick card.
//
// At most one may be Recommended: the store enforces the same rule, and a card with several
// recommendations is a nudge the question never carried.
type AttentionOption struct {
	Label       string `json:"label"`
	Recommended bool   `json:"recommended"`
}

// AttentionPoster posts a condition card and returns the store's item id.
type AttentionPoster interface {
	Post(ctx context.Context, request AttentionPostRequest) (string, error)
}

// NewAttentionPoster creates a poster over the attention store.
func NewAttentionPoster(baseURL string, client *http.Client) AttentionPoster {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &attentionPoster{baseURL: strings.TrimRight(baseURL, "/"), client: client}
}

// NewAttentionCloser creates a closer over the attention store — the same client
// NewAttentionPoster builds, exposed through the Close-only interface so a
// caller that only withdraws cards does not hold the Post surface.
func NewAttentionCloser(baseURL string, client *http.Client) AttentionCloser {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &attentionPoster{baseURL: strings.TrimRight(baseURL, "/"), client: client}
}

// NewAttentionReasonCloser creates a closer that can also name a close reason.
// It returns the same client as NewAttentionCloser, widened so the exited-worker
// close path sends `worker_exited` while every other closer keeps the empty
// close.
func NewAttentionReasonCloser(baseURL string, client *http.Client) AttentionReasonCloser {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &attentionPoster{baseURL: strings.TrimRight(baseURL, "/"), client: client}
}

type attentionPoster struct {
	baseURL string
	client  *http.Client
}

// Post creates one card and returns its item id.
func (p *attentionPoster) Post(
	ctx context.Context,
	request AttentionPostRequest,
) (string, error) {
	body := map[string]any{
		"producer_id":      request.ProducerID,
		"producer_kind":    request.ProducerKind,
		"liveness_ref":     request.LivenessRef,
		"dedup_key":        request.DedupKey,
		"interrupt_class":  request.InterruptClass,
		"payload":          request.Payload,
		"answer_mechanism": request.AnswerMechanism,
	}
	// ⚠️ **Omitted rather than sent empty.** The schema treats an absent `context` and an absent
	// `expires_at` as pre-change/optional values, while "" would be a *present* field holding
	// nothing — the same distinction attention-answer.py draws for `resolved_by`.
	if request.Risk != "" {
		body["risk"] = request.Risk
	}
	if request.Context != "" {
		body["context"] = request.Context
	}
	if len(request.Options) > 0 {
		body["options"] = request.Options
	}
	if request.ExpiresAt != "" {
		body["expires_at"] = request.ExpiresAt
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "marshal attention card failed")
	}
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, p.baseURL+AttentionPath, bytes.NewReader(encoded),
	)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "build attention card request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", errors.Wrapf(ctx, err, "post attention card failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, resp.Body)
		return "", errors.Errorf(ctx, "attention store answered %d", resp.StatusCode)
	}
	var item struct {
		ItemID string `json:"item_id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&item); err != nil {
		return "", errors.Wrapf(ctx, err, "decode attention card response failed")
	}
	if item.ItemID == "" {
		return "", errors.Errorf(ctx, "attention store returned no item id")
	}
	return item.ItemID, nil
}

// AttentionCloser withdraws a card this process posted.
type AttentionCloser interface {
	Close(ctx context.Context, itemID string) error
}

// AttentionReasonCloser withdraws a card and can name the close reason.
//
// The exited-worker close needs `worker_exited`: an arm-less, reason-less close
// of a tier-manager held permission card is refused 409 by the store, while the
// named reason is exempt. Every other closer keeps AttentionCloser's empty close.
type AttentionReasonCloser interface {
	AttentionCloser
	CloseWithReason(ctx context.Context, itemID, reason string) error
}

// AttentionItem is the slice of a stored card a poller reads.
type AttentionItem struct {
	ItemID string `json:"item_id"`
	// State is the store's own word: `open`, `answered`, or another terminal.
	State string `json:"state"`
	// AnsweredBy names the surface that moved the item, or empty while open.
	AnsweredBy string `json:"answered_by"`
	// Answer is the single-question content: `{kind, value, values}`.
	Answer map[string]any `json:"answer"`
	// Decision is a `permission` card's verdict — `allow` or `deny` — and empty on
	// every other mechanism. It is the store's own field, the one podattention.Judge
	// reads; the gate poll releases on it together with the operator-answer
	// predicate in gateCardDecision.
	Decision string `json:"decision"`
	// ResolvedBy is which session resolved the item: a non-empty value is a
	// session's resolution (or a store-derived `invocation:` resolver), never
	// operator consent. The operator's own board answer carries none.
	ResolvedBy string `json:"resolved_by"`
	// AnsweredAt is when the answer was recorded. A permission card the store
	// HOLDS stays `state: open` with this set until a delivery arm observes
	// delivery, so an answer may exist while the state is still open.
	AnsweredAt string `json:"answered_at"`
	// AnswerDelivery is the store's delivery fate for the answer. `failed_returned`
	// means the card was reopened after a failed delivery — a live gate again.
	AnswerDelivery string `json:"answer_delivery"`
	// AnsweredClient is the store-written evidence of the answering client. It is
	// the field that tells an operator's board click from a scripted one.
	AnsweredClient *AttentionAnsweredClient `json:"answered_client"`
}

// AttentionStoreError is a non-2xx answer from the attention store. The status
// code is carried so a caller can tell a pruned card (404) from a store fault.
type AttentionStoreError struct {
	Code int
	// Op is the trailing phrase the error message carries ("to close"), empty for
	// a plain read or write.
	Op string
}

// Error renders the store's refusal.
func (e *AttentionStoreError) Error() string {
	if e.Op == "" {
		return "attention store answered " + strconv.Itoa(e.Code)
	}
	return "attention store answered " + strconv.Itoa(e.Code) + " " + e.Op
}

// AttentionAnsweredClient is the store-written `answered_client` record. The
// anonymous-struct alias matches the shape `operatorClient` reads, so the
// operator-answer predicate is shared rather than re-derived.
type AttentionAnsweredClient = struct {
	UserAgent  string `json:"user_agent"`
	RemoteAddr string `json:"remote_addr"`
	Automation *bool  `json:"automation"`
}

// AttentionItemReader reads one card.
//
// ⚠️ **This is the poll half the poster never had.** A producer could post a card and withdraw
// it, but nothing could ask what had become of it, so a question poster had no way to learn its
// own answer.
type AttentionItemReader interface {
	Fetch(ctx context.Context, itemID string) (AttentionItem, error)
}

// GateCardStore is the local attention board seen by the A2A gate poll: it posts a
// `permission` card, reads the operator's verdict back and withdraws a card whose
// gate is gone. One value serves all three — the same store client the poster and
// closer already are.
type GateCardStore interface {
	AttentionPoster
	AttentionItemReader
	AttentionCloser
}

// NewGateCardStore returns the local attention store as a GateCardStore.
func NewGateCardStore(baseURL string, client *http.Client) GateCardStore {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &attentionPoster{baseURL: strings.TrimRight(baseURL, "/"), client: client}
}

// Fetch reads one card: GET /api/1.0/attention/{itemID}.
func (p *attentionPoster) Fetch(ctx context.Context, itemID string) (AttentionItem, error) {
	req, err := http.NewRequestWithContext(
		ctx, http.MethodGet, p.baseURL+AttentionPath+"/"+itemID, nil,
	)
	if err != nil {
		return AttentionItem{}, errors.Wrapf(ctx, err, "build attention item request failed")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return AttentionItem{}, errors.Wrapf(ctx, err, "fetch attention item failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, resp.Body)
		return AttentionItem{}, &AttentionStoreError{Code: resp.StatusCode}
	}
	var item AttentionItem
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&item); err != nil {
		return AttentionItem{}, errors.Wrapf(ctx, err, "decode attention item failed")
	}
	return item, nil
}

// DescribeAnswer renders one `answer` entry, or "" when it carries no kind.
//
// The shape is the schema's `answer`: `{kind: option|skip|text, value, values}`. ⚠️ **A `skip`
// carries no value and renders as the bare word** — printing `skip ` with nothing after it reads
// as a truncated option answer. `values` is a multi-select question's several labels.
func DescribeAnswer(answer map[string]any) string {
	kind, _ := answer["kind"].(string)
	if kind == "" {
		return ""
	}
	if values, ok := answer["values"].([]any); ok && len(values) > 0 {
		parts := make([]string, 0, len(values))
		for _, v := range values {
			parts = append(parts, describeValue(v))
		}
		return kind + ": " + strings.Join(parts, ", ")
	}
	if value := describeValue(answer["value"]); value != "" {
		return kind + ": " + value
	}
	return kind
}

// describeValue renders one answer value the way the Python's `str()` did.
func describeValue(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return ""
	}
}

// Close withdraws one card: POST /api/1.0/attention/{itemID}/close with NO body.
//
// The empty body is the store's documented form for "a producer withdrawing its
// own item" — it carries no answering arm, so the close is not recorded as an
// operator answer.
func (p *attentionPoster) Close(ctx context.Context, itemID string) error {
	return p.closeCard(ctx, itemID, nil)
}

// CloseWithReason withdraws one card naming a close reason: POST
// /api/1.0/attention/{itemID}/close with `{"reason":"<reason>"}` and no arm.
//
// The store routes a reason-bearing body through CloseWithReason; an older
// store ignores the unknown field and runs its arm-less Close, so the
// exited-worker close of a tier-manager permission card is still refused 409
// and the card stays open rather than crashing.
func (p *attentionPoster) CloseWithReason(ctx context.Context, itemID, reason string) error {
	body, err := json.Marshal(map[string]string{"reason": reason})
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal close reason failed")
	}
	return p.closeCard(ctx, itemID, body)
}

func (p *attentionPoster) closeCard(ctx context.Context, itemID string, body []byte) error {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost,
		p.baseURL+AttentionPath+"/"+url.PathEscape(itemID)+"/close", reader,
	)
	if err != nil {
		return errors.Wrapf(ctx, err, "build attention close request failed")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return errors.Wrapf(ctx, err, "close attention card failed")
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= http.StatusMultipleChoices {
		return &AttentionStoreError{Code: resp.StatusCode, Op: "to close"}
	}
	return nil
}

// OpenCardReader answers "which sessions have an open attention card naming
// them".
//
// An open card means the session is waiting on the operator, and a wake would
// either answer that question or bury it — so the card is checked BEFORE the
// pane guard, exactly as `pane-wake.py` orders it.
type OpenCardReader interface {
	// OpenSessionIDs returns the producer ids of every open card.
	//
	// An error is a store that could not be read; the caller must fail closed and
	// skip every session rather than assume no card exists.
	OpenSessionIDs(ctx context.Context) (map[string]struct{}, error)
}

// NewBoardOpenCards creates an OpenCardReader over the attention store.
//
// A nil store yields a nil reader: a daemon started without a store has nothing
// to read, and the caller treats nil as "no store configured", never as an
// unreadable one. Returning a non-nil reader over a nil store would make
// OpenSessionIDs panic on the first call.
func NewBoardOpenCards(store BoardStore) OpenCardReader {
	if store == nil {
		return nil
	}
	return &boardOpenCards{store: store}
}

type boardOpenCards struct {
	store BoardStore
}

// excludedOpenCardDedupPrefixes names the card classes that carry no operator
// decision and must not be presented as open.
//
// ⚠️ This is a reader-side STOPGAP, not the structural fix. The cards are
// posted by a producer that should not post them at all; that half is owned by
// the vault row "Stop the Other Manager-Kind Producers Posting Ack-Only
// Cards". Until it lands, a card whose dedup key names one of these classes is
// dropped from the open set so `pending_permissions`, the parked probe, the
// terminal-task read and the fleet pusher do not report a decision that does
// not exist.
//
// Every entry is a dedup-key PREFIX. A report card — `broken-rows`,
// `stalled-row`, `github-actions-usage-meter`, `vault-probe|`,
// `keeper-census-*`, `exit-observer-silent-*` — matches none of them and is
// kept. Under-showing a real report is the failure this list exists to
// prevent, so the list stays explicit and a new producer is kept by default.
//
// ⚠️ `park:` is deliberately ABSENT. A `park:<sid8>` card exists only for a
// session with no other open card, so dropping it would flip `CardProbe` to
// "answered" for a session that is still parked and remove the branch-session
// row `pending_permissions` exists to surface. Its lifecycle is the
// re-registration's own retract/close leg.
var excludedOpenCardDedupPrefixes = []string{
	"topic-rung-probe-",
}

// excludedOpenCard reports whether a card's dedup key names a no-decision
// class. An empty dedup key matches nothing and is kept.
func excludedOpenCard(item BoardItem) bool {
	for _, prefix := range excludedOpenCardDedupPrefixes {
		if strings.HasPrefix(item.DedupKey, prefix) {
			return true
		}
	}
	return false
}

// OpenSessionIDs reads the open items and keeps their producer ids, dropping
// the classes excludedOpenCardDedupPrefixes names.
func (b *boardOpenCards) OpenSessionIDs(ctx context.Context) (map[string]struct{}, error) {
	items, err := b.store.Open(ctx)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]struct{}, len(items))
	for _, item := range items {
		if item.ProducerID == "" {
			continue
		}
		if excludedOpenCard(item) {
			continue
		}
		ids[item.ProducerID] = struct{}{}
	}
	return ids, nil
}

// OpenCards returns the open items themselves, dropping the classes
// excludedOpenCardDedupPrefixes names.
//
// ⚠️ The producer-id set OpenSessionIDs returns collapses two open requests of
// one producer into one row. pending_permissions needs one row per open
// permission request — with its request id and command — so a manager can tell
// which park it is answering when a worker holds two.
func (b *boardOpenCards) OpenCards(ctx context.Context) ([]BoardItem, error) {
	items, err := b.store.Open(ctx)
	if err != nil {
		return nil, err
	}
	kept := make([]BoardItem, 0, len(items))
	for _, item := range items {
		if excludedOpenCard(item) {
			continue
		}
		kept = append(kept, item)
	}
	return kept, nil
}
