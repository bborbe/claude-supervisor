// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bborbe/errors"
)

// OperatorPrefix is the voice a board answer is delivered in.
//
// ⚠️ It is a provenance claim: a manager answering in its own voice must use
// `Manager answer, via supervisor:` instead, or the worker reads an inference as
// the operator's own words. The board IS the operator, so this is the prefix its
// answers carry.
const OperatorPrefix = "Operator answer, via supervisor:"

// ManagerPrefix is the voice a manager's board answer is delivered in. The
// store marks such an answer `answerer: manager`; it must never reach the
// worker wrapped in OperatorPrefix, which would turn a manager's decision into
// a claimed operator release.
const ManagerPrefix = "Manager answer, via supervisor:"

// ManagerAnswerer is the store's `answer.answerer` value for a manager's answer.
const ManagerAnswerer = "manager"

// GateAnswererAnsweredBy is the store's `answered_by` value the gate-answerer
// writes. It is the discriminator `via` names, so a gate-answerer answer is not
// recorded as the shared `wrapper` constant.
const GateAnswererAnsweredBy = "supervisor:gate-answerer"

// FreshnessSkew is how far an item may predate the park it would settle.
//
// The two timestamps are written by different processes, so an exact ordering
// cannot be asserted. It is small on purpose: the guard exists to stop an answer
// from an EARLIER gate settling a LATER park.
const FreshnessSkew = 5 * time.Second

// BoardItem is one attention-store item, in the shape the delivery arms read.
type BoardItem struct {
	ItemID          string `json:"item_id"`
	State           string `json:"state"`
	AnswerMechanism string `json:"answer_mechanism"`
	// InterruptClass is what the card asks of the operator: `approve` and `pick`
	// ask for a decision, `ack` only informs.
	InterruptClass string `json:"interrupt_class"`
	ProducerID     string `json:"producer_id"`
	// LivenessRef names the session this card's answer belongs to — its subject.
	// A manager that relays a worker's question posts with `owner:<worker>`, so
	// the answer must go to the worker, not the relaying manager. It is read in
	// preference to ProducerID; ProducerID is the fallback for a card that names
	// no session.
	LivenessRef string `json:"liveness_ref"`
	// DedupKey is the caller's fixed slug for a condition card. It is how a
	// producer recognises its OWN card already on the board, so a repeated cycle
	// posts nothing rather than relying on the store's own suppression alone.
	DedupKey   string        `json:"dedup_key"`
	Decision   string        `json:"decision"`
	Answers    []BoardAnswer `json:"answers"`
	Answer     *BoardAnswer  `json:"answer"`
	ResolvedBy string        `json:"resolved_by"`
	// AnsweredBy is the arm that answered the card, as the store records it:
	// `supervisor:gate-answerer` for the gate-answerer, `attention-board` for an
	// operator board click, `manager` for a by-hand answer_permission. It is the
	// only provenance the store exposes, so it is what lets `via` name the arm
	// instead of the shared `wrapper` constant.
	AnsweredBy string `json:"answered_by"`
	// AnsweredAt is set on a card the store holds an answer for, INCLUDING one it
	// has not delivered yet. The store keeps a permission answer `open` with this
	// field set until an arm observes delivery — that is what a HELD card is — so
	// this field, not `state`, is what says the card carries an answer.
	AnsweredAt string `json:"answered_at"`
	CreatedAt  string `json:"created_at"`
	// AskedAt is the gate's own ask time, preferred over CreatedAt as the base of
	// the store's manager-tier grace window. Absent on items pushed before the
	// field existed.
	AskedAt string `json:"asked_at,omitempty"`
	// RequestID is the permission gate this card's answer settled — the wrapper's
	// own request id, not the store's item id. The store stamps it on the
	// open → answered transition from the answer body, so it is absent while the
	// card is open and on every card answered before the route carried it.
	//
	// It is the per-request identity `closeSettledCard` matches on: a producer
	// answers many parks over its life, so a card joined only by producer can be
	// stamped by an answer for a different gate.
	RequestID string `json:"request_id,omitempty"`
	// Payload is the card's operator-facing content. A permission card's payload
	// is `<ToolName>: <detail>`, which is what lets a card that carries no
	// RequestID still be joined to the park it was raised for.
	Payload string `json:"payload"`
	// CanRelease says the store holds a live claim this answer may release by naming
	// its invocation id. An answer that names the session resolver instead is refused
	// 409 claim-mismatch, so a caller that hits that refusal re-reads the item and
	// reposts with InvocationID.
	CanRelease bool `json:"can_release"`
	// InvocationID names that claim. Sent as `invocation_id`, which is mutually
	// exclusive with `resolved_by` — the store refuses a body carrying both unless
	// they name the same binding.
	InvocationID string `json:"invocation_id"`
	// Target is the tier currently responsible for answering the card: `operator`,
	// `fleet`, `topic:<title>` or `goal:<title>`. The store's escalation job moves
	// it one rung per deadline, so the answer path reads it to accept the
	// escalated tier once a card has been re-targeted.
	Target string `json:"target"`
}

// BoardAnswer is one answer unit inside an item.
type BoardAnswer struct {
	Kind   string   `json:"kind"`
	Value  string   `json:"value"`
	Values []string `json:"values"`
	Tab    string   `json:"tab"`
	// Answerer is whose answer this is — `operator` or `manager`. Empty on every
	// answer recorded before the store carried it, which reads as the operator's.
	Answerer string `json:"answerer"`
}

// BoardStore is the attention store's read and record surface.
type BoardStore interface {
	// Open lists the items currently open. The list is the render path and
	// carries open items only.
	Open(ctx context.Context) ([]BoardItem, error)
	// Get reads one item in any state — the post-transition read a settlement
	// needs.
	Get(ctx context.Context, itemID string) (BoardItem, error)
	// RecordAttempt records what this process observed about a delivery.
	//
	// targetSession is the session this arm actually typed into. It is stored on
	// the attempt record so a wrong-pane delivery is a store query rather than a
	// daemon-log dig: without it every record reads `delivered` with only a carrier
	// named, and a reader cannot tell a correct delivery from a misroute.
	//
	// reason is the arm's own words for why the attempt ended as it did. ⚠️ It is
	// not decoration: the store REFUSES a `failed` attempt with no reason and the
	// HTTP handler substitutes `carrier <c> reported failed without a reason`,
	// which names the arm but not the cause. A `:park-gone` record therefore read
	// as an unexplained failure on the board (2026-12-11: 3 cards), when the arm
	// knew exactly which condition had fired. Empty is legal and means "this arm
	// has nothing to add" — the honest value where the carrier's own name already
	// explains the failure.
	RecordAttempt(
		ctx context.Context,
		itemID string,
		carrier string,
		outcome string,
		targetSession string,
		reason string,
	) error
	// Answer posts an answer to an open item, closing it out of the open queue. It
	// is how a manager's `answer_permission` closes the card that otherwise stays
	// open for a gate already settled. `decision` is `allow`/`deny` for a
	// permission card and empty for other kinds.
	//
	// requestID names the permission gate the answer settled. It is optional — an
	// empty value is the pre-route call every other card class still makes — and
	// when present the store stamps it on the item, so the card records WHICH gate
	// it settled rather than only that someone answered it.
	//
	// invocationID releases a live claim on the item. When set it is sent instead of
	// resolvedBy (the store refuses a body carrying both unless they name the same
	// binding). A 409 claim-mismatch is returned as an error, never swallowed: the
	// caller re-reads the item and reposts once with its InvocationID.
	Answer(ctx context.Context, itemID string, answeredBy string, resolvedBy string, decision string, requestID string, invocationID string) error
}

// NewBoardStore creates a store client.
func NewBoardStore(baseURL string, client *http.Client) BoardStore {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &boardStore{baseURL: strings.TrimRight(baseURL, "/"), client: client}
}

type boardStore struct {
	baseURL string
	client  *http.Client
}

func (s *boardStore) Open(ctx context.Context) ([]BoardItem, error) {
	var items []BoardItem
	if err := s.getJSON(ctx, "/api/1.0/attention", &items); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *boardStore) Get(ctx context.Context, itemID string) (BoardItem, error) {
	var item BoardItem
	if err := s.getJSON(ctx, "/api/1.0/attention/"+itemID, &item); err != nil {
		return BoardItem{}, err
	}
	return item, nil
}

func (s *boardStore) RecordAttempt(
	ctx context.Context,
	itemID string,
	carrier string,
	outcome string,
	targetSession string,
	reason string,
) error {
	body, err := json.Marshal(map[string]string{
		"carrier":        carrier,
		"outcome":        outcome,
		"target_session": targetSession,
		"reason":         reason,
	})
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal attempt failed")
	}
	url := s.baseURL + "/api/1.0/attention/" + itemID + "/attempt"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(body)))
	if err != nil {
		return errors.Wrapf(ctx, err, "build attempt request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return errors.Wrapf(ctx, err, "record attempt failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= http.StatusMultipleChoices {
		return errors.Errorf(ctx, "attempt record rejected with %d", resp.StatusCode)
	}
	return nil
}

// Answer posts one answer, closing an open item out of the open queue.
//
// A 404 means the card is gone (pruned), and a 409 whose body is the store's
// ALREADY_ANSWERED means it is genuinely terminal — both are a no-op, not an error.
// Any other 409 is a real refusal and is returned: a claim-mismatch 409 (the card is
// held by an invocation that landed after this arm read it) comes back as a
// claimMismatchError so the caller can re-read the item and repost with its
// invocation_id. Swallowing it is the defect that left MCP-answered parks with no
// answer record while the wrapper logged a false success.
func (s *boardStore) Answer(
	ctx context.Context,
	itemID string,
	answeredBy string,
	resolvedBy string,
	decision string,
	requestID string,
	invocationID string,
) error {
	body := map[string]string{"answered_by": answeredBy}
	// `resolved_by` and `invocation_id` are mutually exclusive: the store refuses a
	// body carrying both unless they name the same binding. When a claim exists,
	// `invocation_id` is the only resolver that releases the waiting hook.
	if invocationID != "" {
		body["invocation_id"] = invocationID
	} else if resolvedBy != "" {
		body["resolved_by"] = resolvedBy
	}
	if decision != "" {
		body["decision"] = decision
	}
	// The gate this answer settled. Sent only when known: an absent field is the
	// store's own "no gate recorded" state, which is what every card class that
	// has no permission park behind it leaves it as.
	if requestID != "" {
		body["request_id"] = requestID
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal answer failed")
	}
	url := s.baseURL + "/api/1.0/attention/" + itemID + "/answer"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(encoded))
	if err != nil {
		return errors.Wrapf(ctx, err, "build answer request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return errors.Wrapf(ctx, err, "post answer failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode == http.StatusConflict {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if claimMismatchBody(respBody) {
			return &claimMismatchError{body: respBody}
		}
		if managerTierAnswerGraceBody(respBody) {
			return &managerTierAnswerGraceError{body: respBody}
		}
		if alreadyAnsweredBody(respBody) {
			return nil
		}
		return errors.Errorf(ctx, "answer rejected with %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	if resp.StatusCode >= http.StatusMultipleChoices {
		return errors.Errorf(ctx, "answer rejected with %d", resp.StatusCode)
	}
	return nil
}

// ClaimMismatchReason is the store's own reason for refusing an answer whose resolver
// no longer matches the live claim. It is the retry trigger: the store derived a
// different resolver from a claim that landed after this arm read the item.
const ClaimMismatchReason = "answer resolver does not match the live claim"

// claimMismatchError reports that the store refused an answer with the claim-mismatch
// 409. It is returned rather than swallowed so the caller can re-read the item and
// repost with its invocation_id.
type claimMismatchError struct{ body []byte }

func (e *claimMismatchError) Error() string {
	return "answer refused: " + ClaimMismatchReason
}

// claimMismatchBody reports whether a 409 body is the store's claim-mismatch refusal.
// Keyed on the reason, not the code: VALIDATION_ERROR covers every validation failure,
// and a retry bound to it would repost an answer no re-read can fix. Shape-guarded —
// a body that is not an object with error.details.reason is false.
func claimMismatchBody(body []byte) bool {
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) != nil {
		return false
	}
	errorObject, ok := parsed["error"].(map[string]any)
	if !ok {
		return false
	}
	details, ok := errorObject["details"].(map[string]any)
	if !ok {
		return false
	}
	reason, _ := details["reason"].(string)
	return reason == ClaimMismatchReason
}

// managerTierAnswerGraceError reports that the store refused an answer with the
// MANAGER_TIER_ANSWER_GRACE 409: the item is a manager-tier card answered inside
// its grace window. It is a time-bounded refusal, not a terminal one, so the
// caller may wait out the window and repost once.
type managerTierAnswerGraceError struct{ body []byte }

func (e *managerTierAnswerGraceError) Error() string {
	return "answer refused: manager-tier answer inside the grace window"
}

// managerTierAnswerGraceBody reports whether a 409 body carries the store's
// MANAGER_TIER_ANSWER_GRACE code (bborbe/attention-controller
// ErrorCodeManagerTierAnswerGrace; the CLI path names the same code as
// attentionanswer.StoreCodeManagerTierAnswerGrace) — the one 409 that is
// time-bounded rather than terminal. Keyed on the code, so a VALIDATION_ERROR
// body never gets the retry.
func managerTierAnswerGraceBody(body []byte) bool {
	var parsed struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return false
	}
	return parsed.Error.Code == "MANAGER_TIER_ANSWER_GRACE"
}

// alreadyAnsweredBody reports whether a 409 body carries the store's ALREADY_ANSWERED
// code — the one 409 that means the card is genuinely terminal.
func alreadyAnsweredBody(body []byte) bool {
	var parsed struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return false
	}
	return parsed.Error.Code == "ALREADY_ANSWERED"
}

func (s *boardStore) getJSON(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+path, nil)
	if err != nil {
		return errors.Wrapf(ctx, err, "build request failed")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return errors.Wrapf(ctx, err, "request %s failed", path)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= http.StatusMultipleChoices {
		return errors.Errorf(ctx, "store returned %d for %s", resp.StatusCode, path)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
		return errors.Wrapf(ctx, err, "decode %s failed", path)
	}
	return nil
}

// BoardDelivery carries a board answer to the park it settles.
//
// It runs in the DAEMON, once, rather than in every session's own supervisor:
// the wrapper is the process that holds the parks, so one poller reaches every
// child on this machine. That is the whole point of the slice — it is what lets
// the per-session node supervisor go away for the headless path.
type BoardDelivery struct {
	Supervisor Supervisor
	Store      BoardStore
	Decider    *PermissionDecider
	// AnswerTier resolves the manager that must answer a question-kind park.
	//
	// ⚠️ The zero value DELIVERS rather than defers — an unwired resolver, a read
	// failure and a cannot-tell verdict all settle the card. "Deliver when unsure"
	// costs one settle; "defer when unsure" costs a 15-minute auto-deny and a
	// worker that exits having done nothing.
	AnswerTier AnswerTierResolver
	// async runs the question-kind resolution off the tick path; nil means `go`.
	// The probe's timeout is 10 s against a 2 s interval, so a resolution must
	// never block the loop. Tests inject a synchronous runner.
	async func(func())
	// Interval is the fast cadence, used while anything is parked.
	Interval time.Duration
	// IdleInterval is the slow cadence, used with nothing parked. It is not zero:
	// a server holding no park still reads occasionally so the delivery trail
	// keeps its `failed` record.
	IdleInterval time.Duration
	// IdleCheck is how often the park set is re-examined without an HTTP read.
	IdleCheck time.Duration
	Carrier   string
	// SessionDir resolves a session id to its state directory under THIS daemon's
	// own root. Nil disables the exited-worker close: without it the arm cannot
	// tell an exited own worker from a foreign daemon's park, and guessing would
	// close another daemon's card — the defect this close exists to remove.
	SessionDir func(id string) string
	// CardCloser withdraws a card whose worker exited with the park unanswered.
	// It can name the close reason so a permission card closes with
	// `worker_exited`; other card classes keep the empty close.
	// Nil disables the exited-worker close.
	CardCloser AttentionReasonCloser
	// mu guards refusals and terminal. tick runs on one goroutine, but the
	// question-park path reaches deliver through runAsync, so the maps are shared.
	mu sync.Mutex
	// refusals counts, per item id, the deliveries this process refused because
	// the card names a gate that is not the current park.
	refusals map[string]int
	// terminal marks item ids whose refusal budget is spent. tick rebuilds its
	// watch set from the store's open list on every tick, so a card the store
	// keeps serving has to be excluded there — dropping it once is not enough.
	terminal map[string]bool
}

// MaxParkRefusals bounds how many times one card may record a terminal attempt
// — a refusal for naming a gate that is not the current park, or a park-gone
// record for an exited owner — before the arm marks it terminal.
//
// The mismatch is permanent — a card's gate never becomes the current park
// again, and an exited owner's park never comes back — so re-delivering it can
// only repeat the same log line and the same store write. Measured 2026-12-11:
// two stale cards were re-delivered every ~2 s, 68 lines in 5 s, and
// ~/Library/Logs/claude-wrapper/stderr.log reached 1 GB. Five attempts bounded
// the log, but every retry is a separate attention-controller bbolt commit +
// fdatasync: the 2026-12-24 post-fix 180 s profile measured 3 stale cards × 5
// attempts = 15 fsyncs at 7.0% of one core, and a 21-card park-gone burst
// re-posted on every tick. One attempt keeps the store's attempt trail (the
// evidence the arm tried) while bounding both the log growth and the store
// cost. The budget is per process: a restart resets it, which is bounded again
// by the same cap rather than an unbounded retry.
const MaxParkRefusals = 1

// noteRefusal counts one terminal attempt for itemID and marks the item
// terminal once the budget is spent. It returns the attempt number this call
// recorded; a call whose number exceeds MaxParkRefusals records nothing.
func (d *BoardDelivery) noteRefusal(itemID string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refusals == nil {
		d.refusals = map[string]int{}
	}
	if d.terminal == nil {
		d.terminal = map[string]bool{}
	}
	d.refusals[itemID]++
	n := d.refusals[itemID]
	if n == MaxParkRefusals {
		d.terminal[itemID] = true
		log.Printf(
			"board delivery: item %s recorded its terminal attempt (cap %d) — marked terminal, no longer re-delivered",
			itemID, MaxParkRefusals,
		)
	}
	return n
}

// releaseRefusal clears itemID's terminal mark and gives back its attempt
// number after a failed attempt-record write, so the next tick retries instead
// of dropping the evidence.
func (d *BoardDelivery) releaseRefusal(itemID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.terminal, itemID)
	if d.refusals[itemID] > 0 {
		d.refusals[itemID]--
	}
}

// refusalBudgetSpent reports whether itemID's terminal attempt budget is spent.
func (d *BoardDelivery) refusalBudgetSpent(itemID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.terminal[itemID]
}

// Run polls until the context is cancelled.
func (d *BoardDelivery) Run(ctx context.Context) error {
	interval := d.Interval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	idleInterval := d.IdleInterval
	if idleInterval <= 0 {
		idleInterval = 30 * time.Second
	}
	idleCheck := d.IdleCheck
	if idleCheck <= 0 {
		idleCheck = 250 * time.Millisecond
	}
	// The first read must always happen, so the watch set is populated.
	lastRead := time.Time{}
	watching := map[string]string{}
	for {
		parked := d.hasParkedSessions(ctx)
		due := lastRead.IsZero() || time.Since(lastRead) >= idleInterval
		if parked || due {
			lastRead = time.Now()
			d.tick(ctx, watching)
		}
		wait := idleCheck
		if parked {
			wait = interval
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

// tick reads the open items, then settles every watched item that was answered.
func (d *BoardDelivery) tick(ctx context.Context, watching map[string]string) {
	items, err := d.Store.Open(ctx)
	if err != nil {
		log.Printf("board delivery: the store is unreadable, parks keep their own timeout: %v", err)
		return
	}
	// The open list already carries every open card in full. Reading the watched
	// ids from it instead of a per-item Get avoids one JSON decode per watched
	// card per tick; a card absent from the list (closed) still takes the Get so
	// a closed card carrying an undelivered answer is not dropped.
	openItems := make(map[string]BoardItem, len(items))
	for _, item := range items {
		openItems[item.ItemID] = item
	}
	// A permission park whose worker exited with no answer leaves a card nobody
	// can settle: close it here, on the same tick, so the store stops serving a
	// gate whose session is gone. A decision card outlives its worker and stays.
	d.closeExitedWorkerCards(ctx, items)
	for _, item := range items {
		if item.AnswerMechanism == "permission" || item.AnswerMechanism == "message" {
			// A card that already recorded its terminal attempt names a gate
			// that can never be the current park again (or has a gone park),
			// and the store keeps serving it as open. Re-adding it would
			// re-deliver it forever.
			if d.refusalBudgetSpent(item.ItemID) {
				continue
			}
			watching[item.ItemID] = item.AnswerMechanism
		}
	}
	for itemID, mechanism := range watching {
		item, found := openItems[itemID]
		if !found {
			var readErr error
			item, readErr = d.Store.Get(ctx, itemID)
			if readErr != nil {
				// Guarded per item: one pruned item must not wedge delivery for every
				// later item, and a dropped id must not be re-read forever.
				delete(watching, itemID)
				log.Printf("board delivery: item %s could not be read (%v) — dropped", itemID, readErr)
				continue
			}
		}
		if !answeredCard(item) {
			if item.State != "open" {
				delete(watching, itemID)
			}
			continue
		}
		// ⚠️ Delete only once the item is settled. Deleting first discards the
		// answer permanently on a transient failure — an unreadable session list
		// or a failed Answer — and the park then falls through to its own
		// fail-open timeout.
		if err := d.deliver(ctx, item, mechanism); err != nil {
			log.Printf("board delivery: item %s stays watched for retry: %v", itemID, err)
			continue
		}
		delete(watching, itemID)
	}
}

// WorkerExitedCloseReason names the close path for a permission card whose
// worker exited with the park unanswered. The store accepts it only on an open,
// unanswered permission card whose session reads not live, and lets it through
// the manager-tier close guard's reason exemption.
const WorkerExitedCloseReason = "worker_exited"

// closeExitedWorkerCards closes a card whose subject session this daemon spawned
// and which has since exited, leaving the park unanswered.
//
// A decision card (see decisionCard) is left open: its answer does not depend on
// the exited process, and the store expires it on its own deadline. Measured
// 2026-12-23: 45 of 101 cards closed here in 24 h were unanswered decisions the
// operator could then no longer answer, and none was a permission card.
//
// ⚠️ Only a session with a record under THIS daemon's own session root may be
// closed. A card's subject absent from Supervisor.List is either exited (ours)
// or foreign (another daemon's), and the fleet-wide ledger cannot tell them
// apart. The per-session record dir — written at spawn — is the discriminator; a
// foreign daemon's park has no record here and is left open.
func (d *BoardDelivery) closeExitedWorkerCards(ctx context.Context, items []BoardItem) {
	if d.SessionDir == nil || d.CardCloser == nil || d.Supervisor == nil {
		return
	}
	// ⚠️ The supervisor keeps exited records in its map — "exited records are
	// never removed from s.sessions" (pkg/supervisor.go) — so an exited worker is
	// still returned by Get, with ExitCode set. Absence from the daemon is NOT the
	// test; ExitCode is. A nil ExitCode is a live child. Per-subject Get avoids
	// snapshotting every session on every tick.
	for _, item := range items {
		subject := subjectSessionID(item)
		if subject == "" || answeredCard(item) || decisionCard(item) {
			continue
		}
		session, err := d.Supervisor.Get(ctx, subject)
		if err != nil {
			if !stderrors.Is(err, ErrSessionNotFound) {
				// An unreadable session is "cannot tell", never "exited".
				continue
			}
			// Not in this daemon's list: another daemon's park, or a session it no
			// longer holds. Only a record written at spawn here proves it is ours.
			if _, statErr := os.Stat(filepath.Join(d.SessionDir(subject), "record.json")); statErr != nil {
				continue
			}
		} else if session.ExitCode == nil {
			continue
		}
		var closeErr error
		if item.AnswerMechanism == "permission" {
			// The named reason is what lets the close through the tier-manager
			// guard; a permission card is the only class the store accepts it on.
			closeErr = d.CardCloser.CloseWithReason(ctx, item.ItemID, WorkerExitedCloseReason)
		} else {
			closeErr = d.CardCloser.Close(ctx, item.ItemID)
		}
		if closeErr != nil {
			log.Printf("board delivery: item %s left open — close after worker exit failed: %v", item.ItemID, closeErr)
			continue
		}
		log.Printf("board delivery: item %s closed — worker %s exited with the park open", item.ItemID, subject)
	}
}

// decisionCard reports whether the card asks for a decision that outlives the
// worker that posted it: a `message` card that is not a bare notice.
//
// A `permission` card is bound to a tool call that died with its worker, and an
// `ack` notice (`park:`, `compact`) describes a session that is gone. An
// approve/pick card is neither: its answer reaches the session when it is
// resumed. ⚠️ An absent class is not a decision, so an unknown card keeps the
// close-on-exit behaviour.
func decisionCard(item BoardItem) bool {
	return item.AnswerMechanism == "message" &&
		item.InterruptClass != "" && item.InterruptClass != "ack"
}

// answeredCard reports whether the store holds an answer for this card, in
// either of its two shapes.
//
// ⚠️ The second shape is the one that used to be missed. A card the store has
// answered and NOT yet delivered stays `open` with `answered_at` set — a HELD
// card — because the store keeps a permission answer open until an arm observes
// delivery. Reading `state == "answered"` alone therefore skipped every held
// card forever: the arm watched it, re-read it every tick, and never settled the
// park it belonged to. Measured 2026-12-08 on card `3e325802…`: answered 16:15:16,
// never delivered, its worker's Bash tool call held until the wrapper's 15-minute
// escalation refused it. The controller's own delivery arm cannot fill this gap —
// the answer route it posts to is tier-guarded, and an operator-tier park is
// refused there by design — so this arm is the only channel an operator-tier
// headless park has.
func answeredCard(item BoardItem) bool {
	if item.State == "answered" {
		return true
	}
	if item.AnsweredAt == "" {
		return false
	}
	// ⚠️ A CLOSED card that carries an answer is still undelivered to THIS
	// process. The store closes a permission card once an arm observes the
	// answer, and that arm is often the child-side `PermissionRequest` hook
	// rather than this loop: the hook answers the CHILD, while the wrapper's
	// own pending entry stays unresolved. Dropping the card on the state alone
	// therefore left the wrapper's hold running to its deadline, which recorded
	// `decided_by=timeout decision=deny` on a park the operator had already
	// answered. Measured 2026-12-08 on gate `dnfc19wabg5s`: answered
	// 12:01:30.148878Z on the board, no delivery attempt ever recorded, timeout
	// deny 13:16:06.672 (latency 1020017 ms). The sibling gate `dnfdgn7x2cps`
	// took the delivered path and recorded `decided_by=store` with no timeout —
	// same code, one delivery apart.
	return item.State == "open" || item.State == "closed"
}

// deliver settles the park an answered item belongs to.
// It reports an error only for a transient failure the caller should retry; a
// card that can never settle anything reports nil, so it is dropped rather than
// re-read forever.
func (d *BoardDelivery) deliver(ctx context.Context, item BoardItem, mechanism string) error {
	session, err := d.Supervisor.Get(ctx, subjectSessionID(item))
	if err != nil {
		if stderrors.Is(err, ErrSessionNotFound) {
			// Not this process's session: stay silent so ~N non-owners cannot
			// outvote the owner's real outcome.
			return nil
		}
		return errors.Wrapf(ctx, err, "get session for %s", item.ItemID)
	}
	if session.Question == nil {
		// ⚠️ A LIVE session that holds no park right now is not a gone park: it
		// is between parks (a headless worker running a turn holds no Question).
		// The answer is still deliverable by the headless arm, so record
		// nothing and leave the card to it. Only an EXITED session has no park
		// to come back to — that is the terminal park-gone this record exists
		// for.
		if session.State != StateExited {
			return nil
		}
		// ⚠️ A decision card's answer is not lost with its exited worker: the
		// attention-controller resumes the session to deliver it. A terminal
		// `expired` here would report that pending answer as lost.
		if decisionCard(item) && !settledByWrapper(item) {
			return nil
		}
		// This process owns the session and it holds no park, so the park the
		// card answers is gone. Record a terminal attempt before dropping the
		// card: a silent drop is indistinguishable from an answer no carrier
		// ever tried, which is the gap SC4's probe cannot see.
		//
		// ⚠️ The mismatch is permanent (the owner session EXITED, so the park
		// never comes back) and the store keeps serving the answered card as
		// open, so tick re-adds it on every pass. Record the terminal attempt
		// ONCE and mark the item terminal — without the budget the arm re-posted
		// an attempt record for every such card on every tick: measured
		// 2026-12-24, 21 expired attempt POSTs in 0.1 s at 22:20:36 CET,
		// repeating, each a separate attention-controller bbolt commit/fdatasync.
		if d.Store != nil {
			outcome, reason := "expired", "park gone — owner holds no park"
			if settledByWrapper(item) {
				// The wrapper already settled this card's park through
				// answer_permission — the answer reached the worker, so the
				// gone park is not a delivery loss.
				outcome, reason = "delivered", "park gone — gate already settled by answer_permission"
			}
			if d.noteRefusal(item.ItemID) <= MaxParkRefusals {
				if recordErr := d.Store.RecordAttempt(ctx, item.ItemID, d.carrier()+":park-gone", outcome, session.ID, reason); recordErr != nil {
					log.Printf("board delivery: attempt record for %s failed: %v", item.ItemID, recordErr)
					d.releaseRefusal(item.ItemID)
				}
			}
		}
		return nil
	}
	question := *session.Question
	if d.refusesOtherPark(ctx, item, question, session.ID, mechanism) {
		return nil
	}
	if mechanism == "message" && question.Kind == AnswerKindQuestion {
		// ⚠️ A question park is owned by the manager channel when a manager is
		// resolved for it. Resolve OFF the tick path: the probe's timeout is 10 s
		// against a 2 s interval, so a resolution must never block the loop.
		d.runAsync(func() { d.deliverQuestion(ctx, item, session, question) })
		return nil
	}
	return d.settle(ctx, item, session, question, mechanism)
}

// deliverQuestion settles a question-kind park only when no manager is resolved
// for it.
//
// ⚠️ A manager is resolved at DELIVERY time, not park time: one that died between
// the park and the card answer correctly reads "no manager" and delivers, where a
// park-time read would have deferred and stranded the worker.
//
// A failed settle is logged and not retried: `tick` has already dropped the item,
// and a question park falls through to the manager channel or its own timeout.
func (d *BoardDelivery) deliverQuestion(
	ctx context.Context,
	item BoardItem,
	session *Session,
	question Question,
) {
	if d.managerOwnsPark(ctx, session.ID) {
		log.Printf(
			"board delivery: item %s answers a question park — a manager is resolved; the manager channel owns it; not settling",
			item.ItemID,
		)
		return
	}
	if err := d.settle(ctx, item, session, question, "message"); err != nil {
		log.Printf("board delivery: item %s question delivery failed: %v", item.ItemID, err)
	}
}

// managerOwnsPark reports whether a manager is resolved for the worker's park.
//
// ⚠️ Fail safe on the zero value: an unwired resolver, a read failure and a
// cannot-tell verdict all DELIVER. "Deliver when unsure" costs one settle;
// "defer when unsure" costs a 15-minute auto-deny and a worker that exits having
// done nothing.
func (d *BoardDelivery) managerOwnsPark(ctx context.Context, workerID string) bool {
	if d.AnswerTier == nil {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, answerTierProbeTimeout)
	defer cancel()
	// ⚠️ The answerer must be NON-EMPTY: `answer-tier.py` exits 2 with no JSON
	// when either id is blank, which `Resolve` reports as a read failure and the
	// rule would then always deliver. The board arm is not a session, so it names
	// itself by its carrier; only `Expected`/`Tier` are read, never `Allowed`.
	tier, failure := d.AnswerTier.Resolve(probeCtx, workerID, d.carrier())
	if failure != "" {
		log.Printf(
			"board delivery: answer-tier probe for %q unavailable: %s — delivering",
			workerID, failure,
		)
		return false
	}
	return tier.Expected != "" && tier.Tier != AnswerTierCannotTell
}

// runAsync runs f off the delivery loop. Tests inject a synchronous runner so
// the decision is assertable without racing a goroutine.
func (d *BoardDelivery) runAsync(f func()) {
	if d.async != nil {
		d.async(f)
		return
	}
	go f()
}

// settle delivers one already-built answer and records the attempt.
func (d *BoardDelivery) settle(
	ctx context.Context,
	item BoardItem,
	session *Session,
	question Question,
	mechanism string,
) error {
	answer, ok := answerFor(item, mechanism, question, session)
	if !ok {
		return nil
	}
	if err := d.Supervisor.Answer(ctx, session.ID, question.RequestID, answer); err != nil {
		if d.Store != nil {
			if recordErr := d.Store.RecordAttempt(ctx, item.ItemID, d.carrier(), "failed", session.ID, ""); recordErr != nil {
				log.Printf("board delivery: attempt record for %s failed: %v", item.ItemID, recordErr)
			}
		}
		// ⚠️ Terminal, not retryable. `pending.Resolve` wraps ErrAnswerUnsupported
		// for BOTH "no pending request" and "already answered", and a shape
		// mismatch is a bug rather than a transient fault. `tick` keeps an errored
		// item watched and retries it every tick, so returning an error here would
		// spin forever — and delivering closed cards (see `answeredCard`) is
		// exactly what makes the "already answered" case reachable, since the
		// child-side hook may have settled the park first. The attempt is recorded
		// above; the card is dropped.
		if errors.Is(err, ErrAnswerUnsupported) || errors.Is(err, ErrAnswerShapeMismatch) {
			return nil
		}
		return errors.Wrapf(ctx, err, "settle %s", question.RequestID)
	}
	if d.Decider != nil {
		decider := d.Decider
		if via := viaForAnsweredBy(item.AnsweredBy); via != "" {
			// A per-settle copy, never a mutation of the shared decider: settle is
			// reached from the tick loop and from a question-park goroutine, so
			// setting d.Decider.Via in place would race.
			copied := *d.Decider
			copied.Via = via
			decider = &copied
		}
		decider.RecordSettled(
			ctx, session.ID, PolicyContext{Cwd: session.Cwd}, question,
			answer.Behavior, DecidedByStore, answer.Message, nil,
		)
	}
	if d.Store != nil {
		if err := d.Store.RecordAttempt(ctx, item.ItemID, d.carrier(), "delivered", session.ID, ""); err != nil {
			log.Printf("board delivery: attempt record for %s failed: %v", item.ItemID, err)
		}
	}
	log.Printf("board delivery: %s settled %s (%s)", mechanism, question.RequestID, item.ItemID)
	// The park is settled; close its card too, or the store keeps the gate open
	// and every manager keeps waking on it. Only a permission card has one. This
	// is the board-arm counterpart of closeSettledCard: the answer_permission path
	// closes its own card, and a card answered on the board never reaches that
	// path, so without this it stays open (the stale-mirror defect).
	if item.AnswerMechanism == "permission" && d.Store != nil {
		// No invocation_id here: this arm settles the park through the supervisor, not
		// the store claim. A claim-mismatch 409 now surfaces as an error and is logged
		// as a card left open rather than being swallowed as success.
		if err := d.Store.Answer(
			ctx, item.ItemID, "supervisor", mechanism, answer.Behavior, question.RequestID, "",
		); err != nil {
			log.Printf("board delivery: card %s left open — close after settle failed: %v", item.ItemID, err)
		} else {
			log.Printf("board delivery: card %s closed by the delivery arm (%s, request %s)",
				item.ItemID, answer.Behavior, question.RequestID)
		}
	}
	return nil
}

// viaForAnsweredBy maps the store's `answered_by` provenance to the `via` value
// the permission record carries. Only the gate-answerer is named today; every
// other arm — an operator board click, a by-hand answer_permission — keeps the
// default `wrapper`. A new answering arm extends this map, so `via` stays the
// field that separates arms rather than a constant.
func viaForAnsweredBy(answeredBy string) string {
	if answeredBy == GateAnswererAnsweredBy {
		return "gate-answerer"
	}
	return ""
}

// refusesOtherPark reports whether an item names a gate other than the current
// park, or — when it names no gate at all — whether its displayed call is not
// the current park's. It records a refusal before returning.
//
// ⚠️ A card that names its gate settles only that gate. The session lookup in
// deliver joins by producer, and one producer runs many parks over its life, so
// without this an answer for an EARLIER park would release or block this one. The
// request id is the only per-request identity the store carries, so it decides
// alone when present.
//
// ⚠️ A card with NO request id is not settled on the session match alone. A
// permission card still shows the call it was raised for, so that call is the
// second join: a card from an earlier park displays a different command and is
// refused. A message card carries no command, so the freshness guard in
// `answerFor` remains its only join.
//
// The mismatch is permanent, so the refusal is recorded as a terminal attempt and
// the caller drops the card: returning an error would re-watch it and retry it
// forever. Dropping it once is not enough — tick re-populates its watch set from
// the store's open list every tick and the store keeps serving the card — so each
// refusal counts against MaxParkRefusals and the item is marked terminal when the
// budget is spent.
func (d *BoardDelivery) refusesOtherPark(
	ctx context.Context,
	item BoardItem,
	question Question,
	targetSession string,
	mechanism string,
) bool {
	if item.RequestID != "" {
		if item.RequestID == question.RequestID {
			return false
		}
		n := d.noteRefusal(item.ItemID)
		if n > MaxParkRefusals {
			return true
		}
		log.Printf(
			"board delivery: item %s names gate %s but the current park is %s — refusing to settle (attempt %d of %d)",
			item.ItemID, item.RequestID, question.RequestID, n, MaxParkRefusals,
		)
		outcome, reason := "expired",
			fmt.Sprintf("answer names gate %s but the current park is %s", item.RequestID, question.RequestID)
		if settledByWrapper(item) {
			// The wrapper already settled this card's park through
			// answer_permission — the answer reached the worker, so the later
			// park-gone re-read is not a delivery loss.
			outcome, reason = "delivered",
				fmt.Sprintf("answer names gate %s and the current park is %s, but the gate was already settled by answer_permission",
					item.RequestID, question.RequestID)
		}
		d.recordParkRefusal(ctx, item, targetSession, "park-gone", outcome, reason)
		return true
	}
	if mechanism != "permission" || question.Kind != AnswerKindPermission {
		return false
	}
	if cardSettlesPermissionPark(item, question) {
		return false
	}
	// Never log the commands themselves: the card's copy is redacted but the
	// park's is raw, and a credential must not reach the daemon log.
	n := d.noteRefusal(item.ItemID)
	if n > MaxParkRefusals {
		return true
	}
	log.Printf(
		"board delivery: item %s names no gate and its displayed call is not the current %s park — refusing to settle (attempt %d of %d)",
		item.ItemID, question.ToolName, n, MaxParkRefusals,
	)
	d.recordParkRefusal(ctx, item, targetSession, "park-mismatch", "failed",
		fmt.Sprintf("card names no gate and its displayed call is not the current %s park", question.ToolName))
	return true
}

// recordParkRefusal records a terminal refusal on the card, so a dropped answer
// is distinguishable from one no carrier ever tried.
func (d *BoardDelivery) recordParkRefusal(
	ctx context.Context,
	item BoardItem,
	targetSession string,
	suffix string,
	outcome string,
	attemptReason string,
) {
	if d.Store == nil {
		return
	}
	if recordErr := d.Store.RecordAttempt(ctx, item.ItemID, d.carrier()+":"+suffix, outcome, targetSession, attemptReason); recordErr != nil {
		log.Printf("board delivery: attempt record for %s failed: %v", item.ItemID, recordErr)
		d.releaseRefusal(item.ItemID)
	}
}

// settledByWrapper reports whether the wrapper itself already settled this
// card's park. `answer_permission`'s closeSettledCard and the board arm's own
// settle both write `answered_by: supervisor` only after the wrapper's Answer
// succeeded — so the answer reached the worker, and the gate was resolved.
//
// ⚠️ A card carrying it is NOT a delivery loss even when its park is gone. The
// board arm re-reads a closed card it already had in its watch set, and its
// park join then names a newer park (or no park); recording `park-gone` for
// that card counted an answer that landed through answer_permission as a
// live-asker loss. Measured 2026-12-12 (asker 712a1385): three cards answered
// by supervisor / answer_permission read `failed` / `claude-wrapper:board:park-gone`
// after the arm re-read them while the session was on a newer park.
func settledByWrapper(item BoardItem) bool {
	return item.AnsweredBy == "supervisor"
}

// answerFor builds the answer one answered item settles its park with.
//
// It reports false when the item cannot settle anything, so the caller neither
// answers nor records an attempt for a card that carried no verdict.
func answerFor(item BoardItem, mechanism string, question Question, session *Session) (Answer, bool) {
	switch mechanism {
	case "permission":
		if item.Decision != "allow" && item.Decision != "deny" {
			log.Printf("board delivery: item %s carries no decision", item.ItemID)
			return Answer{}, false
		}
		// The same freshness test the message arm applies. A permission card is
		// joined to a park by producer, so an old `allow` would otherwise release
		// a LATER park of the same worker — the one case where a stale answer
		// executes a command nobody approved.
		if stale(item, question) {
			log.Printf("board delivery: item %s predates its park — refusing to settle", item.ItemID)
			return Answer{}, false
		}
		// ⚠️ The arm guard, ported verbatim: a permission gate releases only on an
		// arm answer, and the sole exception is a board answer on a HEADLESS park.
		// A permission approval EXECUTES a command, so it is the one class a
		// scripted click must not be able to take; a tab worker answers in its own
		// tab, so a board answer for one is a defect rather than an answer.
		if item.ResolvedBy == "" && session.Mode != "headless" {
			log.Printf(
				"board delivery: item %s carries no resolved_by and its producer is not headless — refusing to release a permission gate",
				item.ItemID,
			)
			return Answer{}, false
		}
		return Answer{Kind: question.Kind, Behavior: item.Decision}, true
	case "message":
		return messageAnswer(item, question)
	default:
		return Answer{}, false
	}
}

// messageAnswer turns an answered `message` card into a park settlement.
//
// ⚠️ deny + a message, never allow: an allow runs an AskUserQuestion in a
// tty-less session, where it waits and the worker exits unanswered.
func messageAnswer(item BoardItem, question Question) (Answer, bool) {
	text := messageTextOf(item)
	if text == "" {
		log.Printf("board delivery: item %s carries no answer content", item.ItemID)
		return Answer{}, false
	}
	if stale(item, question) {
		log.Printf("board delivery: item %s predates its park — refusing to settle", item.ItemID)
		return Answer{}, false
	}
	return Answer{
		Kind:     question.Kind,
		Behavior: "deny",
		Message:  voicedMessage(item, text),
	}, true
}

// voicedMessage prefixes the answer text with the voice of the party who gave
// it. A manager's answer carries ManagerPrefix exactly once — the supervisor's
// gate answerer already writes it into the value — and never OperatorPrefix.
func voicedMessage(item BoardItem, text string) string {
	if !managerAnswered(item) {
		return OperatorPrefix + " " + text
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, ManagerPrefix) {
		return trimmed
	}
	return ManagerPrefix + " " + trimmed
}

// managerAnswered reports whether a manager supplied any of the item's answer
// content.
func managerAnswered(item BoardItem) bool {
	if item.Answer != nil && item.Answer.Answerer == ManagerAnswerer {
		return true
	}
	for _, entry := range item.Answers {
		if entry.Answerer == ManagerAnswerer {
			return true
		}
	}
	return false
}

// stale reports whether an item was answered at an earlier gate than the park it
// would settle.
//
// The park is joined by producer, and one producer answers many cards over its
// life, so without this an old answer would settle a new park.
func stale(item BoardItem, question Question) bool {
	if item.CreatedAt == "" || question.RequestedAt.IsZero() {
		return false
	}
	createdAt, err := time.Parse(time.RFC3339, item.CreatedAt)
	if err != nil {
		return false
	}
	return createdAt.Before(question.RequestedAt.Add(-FreshnessSkew))
}

func (d *BoardDelivery) carrier() string {
	if d.Carrier != "" {
		return d.Carrier
	}
	return "claude-wrapper:board"
}

// parkedSessions returns the sessions holding a park right now.
func (d *BoardDelivery) parkedSessions(ctx context.Context) []Session {
	sessions, err := d.Supervisor.List(ctx)
	if err != nil {
		return nil
	}
	parked := make([]Session, 0, len(sessions))
	for _, session := range sessions {
		if session.Question != nil {
			parked = append(parked, session)
		}
	}
	return parked
}

// hasParkedSessions reports whether any session holds an open park. It prefers
// a supervisor's cheap park check over List, which allocates a Session snapshot
// per child on a poll that runs several times a second.
func (d *BoardDelivery) hasParkedSessions(ctx context.Context) bool {
	if checker, ok := d.Supervisor.(interface {
		HasParkedSessions(context.Context) bool
	}); ok {
		return checker.HasParkedSessions(ctx)
	}
	return len(d.parkedSessions(ctx)) > 0
}

// findSession returns the session whose id equals the given id.
func findSession(sessions []Session, id string) *Session {
	if id == "" {
		return nil
	}
	for index := range sessions {
		if sessions[index].ID == id {
			return &sessions[index]
		}
	}
	return nil
}

// subjectSessionID recovers the session a board item's answer belongs to.
//
// LivenessRef is the card's subject and is read first: `session:<id>` names the
// session directly, `owner:<id>` names the session the answer belongs to, and
// `heartbeat:<path>` names a file whose base name is the session id. ProducerID
// is the fallback, so a card with no ref — or one this code cannot parse — keeps
// the producer routing it had before.
//
// Mirrors `sessionIDFromItem` in attention-controller's pkg/provenance.go. The
// two must agree: the store resolves the same card for the operator's pane, and
// this resolves it for delivery, so a disagreement would send the answer and the
// operator to different sessions.
func subjectSessionID(item BoardItem) string {
	if id := sessionFromLivenessRef(strings.TrimSpace(item.LivenessRef)); id != "" {
		return id
	}
	return strings.TrimPrefix(strings.TrimSpace(item.ProducerID), "session:")
}

// sessionFromLivenessRef returns the session id a `liveness_ref` names, or "".
//
// The three legal markers are handled here rather than nested inside
// subjectSessionID so the fallback stays one line: an unparseable ref, an empty
// id after the marker, or no ref at all all yield "", which the caller reads as
// "fall back to the producer".
func sessionFromLivenessRef(ref string) string {
	if id, ok := strings.CutPrefix(ref, "session:"); ok {
		return strings.TrimSpace(id)
	}
	if id, ok := strings.CutPrefix(ref, "owner:"); ok {
		return strings.TrimSpace(id)
	}
	if path, ok := strings.CutPrefix(ref, "heartbeat:"); ok {
		base := filepath.Base(strings.TrimSpace(path))
		if base == "." || base == string(filepath.Separator) {
			return ""
		}
		return base
	}
	return ""
}

// messageTextOf renders an item's answer content as one line of text.
//
// A refusal rather than a default: an item that reads answered with no content is
// not an answer to anything, and settling a park on it would tell the worker it
// had been answered when nobody said anything.
func messageTextOf(item BoardItem) string {
	lines := make([]string, 0, len(item.Answers))
	for _, entry := range item.Answers {
		text := oneAnswerText(entry)
		if text == "" {
			return ""
		}
		if entry.Tab != "" {
			lines = append(lines, fmt.Sprintf("%s: %s", entry.Tab, text))
			continue
		}
		lines = append(lines, text)
	}
	if len(lines) > 0 {
		return strings.Join(lines, "\n")
	}
	if item.Answer != nil {
		return oneAnswerText(*item.Answer)
	}
	return ""
}

// oneAnswerText is one answer unit's text, or empty when it carries none.
//
// `skip` is empty deliberately: it is the operator declining to answer, which is
// not a thing to type at a worker.
func oneAnswerText(answer BoardAnswer) string {
	switch answer.Kind {
	case "text":
		return strings.TrimSpace(answer.Value)
	case "option":
		values := make([]string, 0, len(answer.Values))
		for _, value := range answer.Values {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				values = append(values, trimmed)
			}
		}
		if len(values) > 0 {
			return strings.Join(values, ", ")
		}
		return strings.TrimSpace(answer.Value)
	default:
		return ""
	}
}
