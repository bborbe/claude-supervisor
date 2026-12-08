// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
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
type GateAnswerPoll struct {
	manager *a2a.Manager
	guard   PermissionTierGuard
	client  *http.Client
	// listAgents is the roster accessor. It is a field rather than a direct
	// manager call so a test can drive the poll with a fixed roster; production
	// always reads Manager.List.
	listAgents func() []*a2a.Agent
}

// NewGateAnswerPoll builds the poll. The manager supplies both the roster and
// the gateAnswerAllowlist; the guard is the one constructed by
// permissionTierGuard() in main.go.
func NewGateAnswerPoll(manager *a2a.Manager, guard PermissionTierGuard) *GateAnswerPoll {
	poll := &GateAnswerPoll{
		manager: manager,
		guard:   guard,
		client:  &http.Client{Timeout: gateHTTPTimeout},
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
	for _, agent := range agents {
		if ctx.Err() != nil {
			return
		}
		if agent == nil || agent.State == "stopped" || agent.A2AURL == "" {
			continue
		}
		p.pollAgent(ctx, agent)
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
