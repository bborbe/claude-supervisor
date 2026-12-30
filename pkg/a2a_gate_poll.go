// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/a2a"
)

// gatePollInterval is how often the daemon asks each live worker for a parked
// permission gate. It is deliberately not configurable: the answer path is a
// safety surface, and a slow poll only delays an answer the worker would
// otherwise lose at its own turn deadline.
const gatePollInterval = 5 * time.Second

// gateHTTPTimeout bounds one GET or POST to a worker, so a wedged worker cannot
// hold the tick.
const gateHTTPTimeout = 5 * time.Second

// GatePermissionItem is one pending permission request a worker serves at
// GET /permission.
//
// ⚠️ THE TAG IS `tool_name`, NOT `toolName`. The worker's `interactive` package
// serialises it that way; reading the camelCase spelling decodes an empty tool
// name and every item is then refused as unclassifiable.
type GatePermissionItem struct {
	ID           string `json:"id"`
	ToolName     string `json:"tool_name"`
	Description  string `json:"description"`
	InputPreview string `json:"input_preview"`
}

// gateAnswer is the POST /permission body the worker accepts.
type gateAnswer struct {
	ID      string `json:"id"`
	Allow   bool   `json:"allow"`
	Message string `json:"message"`
}

// GateAnswerPoll answers a parked A2A worker permission gate through the
// daemon's one answer guard.
//
// ⚠️ IT DOES NOT CLASSIFY THE TIER ITSELF. The guard passed to the constructor
// is the same PermissionTierGuard the answer surfaces use; a second
// classification here would be the two-counters defect this repo refuses
// everywhere else. A tool the guard refuses, or cannot classify, is left
// pending: the poll never pre-empts an operator-tier gate.
//
// An operator-tier gate is raised on the local attention board as a `permission`
// card, and the operator's answer on that card is posted back to the worker's
// `/permission` route. Without a store the poll keeps the older behaviour: the
// item is left pending and the worker's own deadline denies it.
type GateAnswerPoll struct {
	manager *a2a.Manager
	guard   PermissionTierGuard
	client  *http.Client
	// listAgents is the roster accessor. It is a field rather than a direct
	// manager call so a test can drive the poll with a fixed roster; production
	// always reads Manager.List.
	listAgents func() []*a2a.Agent
	// store is the local attention board an operator-tier gate is raised on. Nil
	// means no board is wired: nothing is posted and the item stays pending.
	store GateCardStore
	// cards is the operator card posted for each pending gate, keyed by
	// agentID + "/" + gate item id.
	cards map[string]gateCard
	// now is the clock the card's expiry is computed from; nil means time.Now.
	now func() time.Time
}

// gateCard is one posted operator card for a worker's pending gate.
type gateCard struct {
	cardID  string
	agentID string
	gateID  string
	tool    string
	// fingerprint identifies the gate instance (agent, gate id, tool, input) so
	// a reused gate id cannot reuse this card.
	fingerprint string
	// rejected is set once an answer on this card was refused as not the
	// operator's, so the refusal is logged once and the card is not re-raised.
	rejected bool
}

// gateCardTTL is how long an operator card stays answerable — the worker's own
// decision timeout (900 s), so the card and the gate end together.
const gateCardTTL = 900 * time.Second

// gateCardProducerID names the daemon on the cards it raises. One producer keeps
// the board's producer column legible, and the dedup key carries the pair.
const gateCardProducerID = "claude-wrapper-gate-poll"

// NewGateAnswerPoll builds the poll. The manager supplies both the roster and
// the gateAnswerAllowlist; the guard is the one constructed by
// permissionTierGuard() in main.go. store is the local attention board an
// operator-tier gate is raised on; nil leaves such a gate pending.
func NewGateAnswerPoll(
	manager *a2a.Manager,
	guard PermissionTierGuard,
	store GateCardStore,
) *GateAnswerPoll {
	poll := &GateAnswerPoll{
		manager: manager,
		guard:   guard,
		client:  &http.Client{Timeout: gateHTTPTimeout},
		store:   store,
		cards:   map[string]gateCard{},
		now:     time.Now,
	}
	if manager != nil {
		poll.listAgents = manager.List
	}
	return poll
}

// Run polls every live worker until ctx is cancelled.
//
// One goroutine owns the ticker, so a slow tick cannot overlap the next one: the
// next tick is consumed only after the current pass returns.
func (p *GateAnswerPoll) Run(ctx context.Context) error {
	ticker := time.NewTicker(gatePollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			p.pollOnce(ctx)
		}
	}
}

// pollOnce answers every pending item on every live worker.
func (p *GateAnswerPoll) pollOnce(ctx context.Context) {
	if p.listAgents == nil {
		return
	}
	p.pollAgents(ctx, p.listAgents())
}

// pollAgents answers the pending gates of the given workers.
//
// Every failure is logged and skipped: a worker that is gone, a route that
// errors and an item the guard refuses must not stop the tick or crash the
// daemon.
func (p *GateAnswerPoll) pollAgents(ctx context.Context, agents []*a2a.Agent) {
	live := make(map[string]bool, len(agents))
	for _, agent := range agents {
		if ctx.Err() != nil {
			return
		}
		if agent == nil || agent.State == "stopped" || agent.A2AURL == "" {
			continue
		}
		live[agent.AgentID] = true
		p.pollAgent(ctx, agent)
	}
	p.reconcileGoneAgents(ctx, live)
}

// reconcileGoneAgents withdraws the operator cards of agents that are no longer
// live in the roster (gone, or stopped), so a card for a gate nobody is waiting
// on leaves the board and its tracking entry does not leak.
func (p *GateAnswerPoll) reconcileGoneAgents(ctx context.Context, live map[string]bool) {
	if p.store == nil {
		return
	}
	for key, card := range p.cards {
		if ctx.Err() != nil {
			return
		}
		if live[card.agentID] {
			continue
		}
		p.withdrawCard(ctx, key, card)
	}
}

// pollAgent handles one worker's pending items.
func (p *GateAnswerPoll) pollAgent(ctx context.Context, agent *a2a.Agent) {
	origin, err := gateOrigin(ctx, agent.A2AURL)
	if err != nil {
		log.Printf("gate-poll skipped agent=%s: %v", agent.AgentID, err)
		return
	}
	items, err := p.listPending(ctx, origin, agent.Token)
	if err != nil {
		log.Printf("gate-poll GET %s/permission for agent=%s failed: %v", origin, agent.AgentID, err)
		return
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		p.answerItem(ctx, origin, agent, item)
	}
	p.reconcileCards(ctx, origin, agent, items)
}

// answerItem decides and posts one verdict, or leaves the item pending.
func (p *GateAnswerPoll) answerItem(
	ctx context.Context,
	origin string,
	agent *a2a.Agent,
	item GatePermissionItem,
) {
	// An empty or truncated preview cannot be classified faithfully. It is
	// truncated at 512 bytes, so a cut JSON object fails to unmarshal here and is
	// left pending rather than classified on its tool name alone.
	var input map[string]any
	if err := json.Unmarshal([]byte(item.InputPreview), &input); err != nil || input == nil {
		log.Printf(
			"gate-poll skipped item=%s agent=%s tool=%s: input_preview is not a JSON object",
			item.ID, agent.AgentID, item.ToolName,
		)
		return
	}
	question := &Question{
		Kind:     AnswerKindPermission,
		ToolName: item.ToolName,
		Input:    input,
	}
	if refusal := p.guard.Refusal(ctx, question, ""); refusal != "" {
		log.Printf(
			"gate-poll skipped item=%s agent=%s tool=%s: %s",
			item.ID, agent.AgentID, item.ToolName, refusal,
		)
		// A gate whose tool name is empty cannot be classified at all: there is
		// nothing to ask the operator about, so it stays pending on the worker.
		if strings.TrimSpace(item.ToolName) == "" {
			return
		}
		// The operator-tier gate is raised on the local attention board: the
		// guard refuses a manager answer, and without a card the gate would sit
		// on the worker's route until its own deadline denied it.
		p.raiseOperatorCard(ctx, agent, item)
		return
	}
	allow := p.allowlisted(item.ToolName)
	message := "not on the claude-wrapper gate allowlist"
	if allow {
		message = "allowlisted by claude-wrapper"
	}
	if err := p.postAnswer(ctx, origin, agent.Token, gateAnswer{
		ID:      item.ID,
		Allow:   allow,
		Message: message,
	}); err != nil {
		log.Printf(
			"gate-poll POST %s/permission for item=%s agent=%s failed: %v",
			origin, item.ID, agent.AgentID, err,
		)
		return
	}
	log.Printf(
		"gate-answered item=%s daemon=claude-wrapper-%d tool=%s allow=%t",
		item.ID, os.Getpid(), item.ToolName, allow,
	)
}

// allowlisted reports whether the tool is on the operator's gate answer
// allowlist. An empty list denies every non-operator item.
func (p *GateAnswerPoll) allowlisted(tool string) bool {
	if p.manager == nil {
		return false
	}
	for _, candidate := range p.manager.Config.GateAnswerAllowlist {
		if candidate == tool {
			return true
		}
	}
	return false
}

// raiseOperatorCard posts an operator-tier gate as a `permission` card on the
// local attention board, so the operator is asked instead of the gate timing out.
//
// One card per gate instance (agent, gate id, tool, input fingerprint): a gate
// already tracked is not posted again, and the stable dedup key lets a re-post
// after a daemon restart re-use the still-open card instead of minting a second
// one for the same gate, while a restarted worker that reuses a gate id — even
// for the same tool — gets a fresh card because its input fingerprint differs.
// Without a store the gate stays pending.
func (p *GateAnswerPoll) raiseOperatorCard(
	ctx context.Context,
	agent *a2a.Agent,
	item GatePermissionItem,
) {
	if p.store == nil {
		return
	}
	fingerprint := gateFingerprint(agent.AgentID, item)
	key := gateCardKey(agent.AgentID, item.ID, fingerprint)
	if _, ok := p.cards[key]; ok {
		return
	}
	itemID, err := p.store.Post(ctx, AttentionPostRequest{
		ProducerID:      gateCardProducerID,
		ProducerKind:    "session",
		LivenessRef:     "owner:" + gateCardProducerID,
		DedupKey:        gateCardDedupKey(key),
		InterruptClass:  "approve",
		Payload:         gateCardPayload(item),
		AnswerMechanism: "permission",
		ExpiresAt:       p.now().Add(gateCardTTL).UTC().Format(time.RFC3339),
	})
	if err != nil {
		log.Printf(
			"gate-poll post operator card for item=%s agent=%s failed: %v",
			item.ID, agent.AgentID, err,
		)
		return
	}
	if p.cards == nil {
		p.cards = map[string]gateCard{}
	}
	p.cards[key] = gateCard{
		cardID:      itemID,
		agentID:     agent.AgentID,
		gateID:      item.ID,
		tool:        item.ToolName,
		fingerprint: fingerprint,
	}
	log.Printf(
		"gate-asked item=%s agent=%s tool=%s card=%s",
		item.ID, agent.AgentID, item.ToolName, itemID,
	)
}

// reconcileCards settles the operator cards posted for this worker: an answered
// card's verdict is posted to the worker's /permission route, and a card whose
// gate has left the worker's pending list is withdrawn.
func (p *GateAnswerPoll) reconcileCards(
	ctx context.Context,
	origin string,
	agent *a2a.Agent,
	items []GatePermissionItem,
) {
	if p.store == nil {
		return
	}
	pending := make(map[string]string, len(items))
	for _, item := range items {
		pending[item.ID] = gateFingerprint(agent.AgentID, item)
	}
	for key, card := range p.cards {
		if card.agentID != agent.AgentID {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		// A gate id the worker no longer lists, or one whose gate instance
		// changed (a restarted worker reusing a gate id), makes the card stale: it
		// is withdrawn so it cannot release a gate it was not asked about.
		if fingerprint, ok := pending[card.gateID]; !ok || fingerprint != card.fingerprint {
			p.withdrawCard(ctx, key, card)
			continue
		}
		p.settleCard(ctx, origin, agent, key, card)
	}
}

// settleCard reads one posted card and posts its verdict, or forgets a card the
// store has already closed without one.
func (p *GateAnswerPoll) settleCard(
	ctx context.Context,
	origin string,
	agent *a2a.Agent,
	key string,
	card gateCard,
) {
	item, err := p.store.Fetch(ctx, card.cardID)
	if err != nil {
		// A pruned card (404) is gone for good: forget the entry so the next
		// tick re-raises a card for the still-pending gate instead of retrying a
		// dead card id every tick forever. Any other error is a store fault and
		// the entry is kept for the next tick.
		var storeErr *AttentionStoreError
		if errors.As(err, &storeErr) && storeErr.Code == http.StatusNotFound {
			delete(p.cards, key)
			log.Printf(
				"gate-poll operator card=%s item=%s agent=%s was pruned — forgotten",
				card.cardID, card.gateID, agent.AgentID,
			)
			return
		}
		log.Printf(
			"gate-poll fetch operator card=%s item=%s agent=%s failed: %v",
			card.cardID, card.gateID, agent.AgentID, err,
		)
		return
	}
	decision, ok := gateCardDecision(item)
	if !ok {
		if item.State == "open" {
			return
		}
		// An answer that is not the operator's (a non-operator arm, a session's
		// resolved_by, an automated client) does not release the gate, and the card
		// stays tracked so the next tick does not mint a fresh one for the same
		// gate. A card closed with no answer at all is forgotten, so the gate is
		// raised again.
		if item.Decision == "" {
			delete(p.cards, key)
			return
		}
		if !card.rejected {
			p.cards[key] = gateCard{
				cardID: card.cardID, agentID: card.agentID, gateID: card.gateID,
				tool: card.tool, fingerprint: card.fingerprint, rejected: true,
			}
			log.Printf(
				"gate-poll rejected operator card=%s item=%s agent=%s: the answer is not the operator's (arm=%q resolved_by=%q)",
				card.cardID, card.gateID, agent.AgentID, item.AnsweredBy, item.ResolvedBy,
			)
		}
		return
	}
	allow := decision == "allow"
	if err := p.postAnswer(ctx, origin, agent.Token, gateAnswer{
		ID:      card.gateID,
		Allow:   allow,
		Message: "answered on the attention board",
	}); err != nil {
		log.Printf(
			"gate-poll POST %s/permission for item=%s agent=%s failed: %v",
			origin, card.gateID, agent.AgentID, err,
		)
		return
	}
	delete(p.cards, key)
	// The verdict has reached the worker; retire the card so the board does not
	// keep an answered card for a gate that is already settled. A close failure
	// is logged only — the release has already happened.
	if err := p.store.Close(ctx, card.cardID); err != nil {
		log.Printf(
			"gate-poll close operator card=%s item=%s agent=%s after verdict failed: %v",
			card.cardID, card.gateID, agent.AgentID, err,
		)
	}
	log.Printf(
		"gate-answered item=%s daemon=claude-wrapper-%d tool=%s allow=%t board=%s",
		card.gateID, os.Getpid(), card.tool, allow, card.cardID,
	)
}

// withdrawCard closes a card whose gate is no longer pending on the worker.
//
// A 4xx close answer will not change on a retry — the card is already gone, or
// it holds an answer the store refuses to close arm-lessly — so the tracking
// entry is forgotten rather than retried every tick forever (the card still
// expires on its own TTL). A transient fault keeps the entry for the next tick.
func (p *GateAnswerPoll) withdrawCard(ctx context.Context, key string, card gateCard) {
	if err := p.store.Close(ctx, card.cardID); err != nil {
		var storeErr *AttentionStoreError
		if errors.As(err, &storeErr) && storeErr.Code >= 400 && storeErr.Code < 500 {
			delete(p.cards, key)
			log.Printf(
				"gate-poll close operator card=%s item=%s agent=%s refused %d — forgotten",
				card.cardID, card.gateID, card.agentID, storeErr.Code,
			)
			return
		}
		log.Printf(
			"gate-poll close operator card=%s item=%s agent=%s failed: %v",
			card.cardID, card.gateID, card.agentID, err,
		)
		return
	}
	delete(p.cards, key)
	log.Printf(
		"gate-withdrew card=%s item=%s agent=%s",
		card.cardID, card.gateID, card.agentID,
	)
}

// gateCardDecision reads the operator's verdict off a permission card.
//
// It applies the repo's operator-answer model (pkg/open_authority.go): the arm
// is an operator arm, `resolved_by` is EMPTY — a non-empty value is a session's
// resolution, never operator consent, and the board's JavaScript never sends it
// — and the store-written client passes operatorClient (a browser user agent, a
// loopback remote address and no automation flag). Requiring resolved_by would
// refuse the operator's own board click and let any arm release an
// operator-tier gate.
//
// The answer may be settled (`state: answered`) or HELD: the store keeps an
// answered permission card open with `answered_at` set until a delivery arm
// observes delivery, and this poll is the card's consumer, not a delivery arm
// (pkg/answeredattribution/pure.go treats the held shape as an answer too). A
// card reopened after a failed delivery (`answer_delivery: failed_returned`) is
// a live gate again.
func gateCardDecision(item AttentionItem) (string, bool) {
	if !cardCarriesAnswer(item) {
		return "", false
	}
	if item.Decision != "allow" && item.Decision != "deny" {
		return "", false
	}
	if strings.TrimSpace(item.ResolvedBy) != "" {
		return "", false
	}
	if !operatorArm(item.AnsweredBy) {
		return "", false
	}
	if !operatorClient(item.AnsweredClient) {
		return "", false
	}
	return item.Decision, true
}

// cardCarriesAnswer reports whether the card carries a recorded answer: settled
// `answered`, HELD — `state: open` with `answered_at` set and not reopened by a
// failed delivery — or answered and later CLOSED (a close with `answered_at`
// set still carries its answer; a close with no answer is a clear, not an
// answer).
func cardCarriesAnswer(item AttentionItem) bool {
	switch item.State {
	case "answered":
		return true
	case "closed":
		return strings.TrimSpace(item.AnsweredAt) != ""
	case "open":
		if item.AnswerDelivery == "failed_returned" {
			return false
		}
		return strings.TrimSpace(item.AnsweredAt) != ""
	default:
		return false
	}
}

// gateFingerprint identifies one gate instance: the agent, the gate id, the
// tool and a hash of the request's input preview. A daemon restart sees the
// same pending gate and gets the same fingerprint (so the still-open card is
// reused), while a restarted worker that reuses a gate id — even for the same
// tool — is a different instance and cannot inherit the older card or a stale
// operator answer. Only the hash is stored; the preview itself is never
// published.
func gateFingerprint(agentID string, item GatePermissionItem) string {
	sum := sha256.Sum256([]byte(
		agentID + "\x00" + item.ID + "\x00" + item.ToolName + "\x00" + item.InputPreview,
	))
	return hex.EncodeToString(sum[:])[:16]
}

// gateCardKey is the one key a posted card is tracked under: the gate instance
// fingerprint, so a reused gate id is a different entry and cannot reuse the
// older card.
func gateCardKey(agentID, gateID, fingerprint string) string {
	return agentID + "/" + gateID + "/" + fingerprint
}

// gateCardDedupKey names the card for one gate instance: stable across a daemon
// restart (the same pending gate re-uses the still-open card) and instance-
// bound, so a restarted worker that reuses a gate id cannot inherit the older
// card.
func gateCardDedupKey(key string) string {
	return "a2a-gate-" + key
}

// gateCardPayload names the tool the operator is asked about and nothing else.
// It never carries the request's input preview or the worker-supplied
// description: the item is readable by anything holding the store token, and
// the tool's input is not ours to publish.
func gateCardPayload(item GatePermissionItem) string {
	return fmt.Sprintf("Permission requested for tool %q", item.ToolName)
}

// listPending reads GET {origin}/permission.
func (p *GateAnswerPoll) listPending(
	ctx context.Context,
	origin string,
	token string,
) ([]GatePermissionItem, error) {
	req, err := http.NewRequestWithContext(
		ctx, http.MethodGet, origin+"/permission", nil,
	)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "build GET %s/permission failed", origin)
	}
	req.Header.Set("accept", "application/json")
	if token != "" {
		req.Header.Set("authorization", "Bearer "+token)
	}
	res, err := p.client.Do(req)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "GET %s/permission failed", origin)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, errors.Errorf(
			ctx, "GET %s/permission answered HTTP %d", origin, res.StatusCode,
		)
	}
	var items []GatePermissionItem
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&items); err != nil {
		return nil, errors.Wrapf(ctx, err, "decode GET %s/permission failed", origin)
	}
	return items, nil
}

// postAnswer writes POST {origin}/permission.
func (p *GateAnswerPoll) postAnswer(
	ctx context.Context,
	origin string,
	token string,
	answer gateAnswer,
) error {
	encoded, err := json.Marshal(answer)
	if err != nil {
		return errors.Wrapf(ctx, err, "marshal the gate answer failed")
	}
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, origin+"/permission", bytes.NewReader(encoded),
	)
	if err != nil {
		return errors.Wrapf(ctx, err, "build POST %s/permission failed", origin)
	}
	req.Header.Set("content-type", "application/json")
	if token != "" {
		req.Header.Set("authorization", "Bearer "+token)
	}
	res, err := p.client.Do(req)
	if err != nil {
		return errors.Wrapf(ctx, err, "POST %s/permission failed", origin)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return errors.Errorf(
			ctx, "POST %s/permission answered HTTP %d", origin, res.StatusCode,
		)
	}
	return nil
}

// gateOrigin derives scheme://host from a worker's A2A URL.
//
// ⚠️ NOT CardURL: that appends AgentCardPath, and /permission is served on the
// same origin as /a2a, not under the well-known card path.
func gateOrigin(ctx context.Context, endpoint string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", errors.Errorf(ctx, "the A2A URL %q is not a parseable URL", endpoint)
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}
