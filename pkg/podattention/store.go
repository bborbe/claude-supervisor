// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// ProducerKind is the producer class every card this pod posts carries.
const ProducerKind = "session"

// LivenessModel is the liveness prefix a card defaults to.
const LivenessModel = "owner"

// LocalHosts are the hosts a store may name and still count as loopback.
var LocalHosts = []string{"localhost", "127.0.0.1", "::1"}

// StoreDeps is the store's configuration and its transport.
//
// ⚠️ **The transport is a seam, not `net/http` inline.** The Python's calls are
// `urllib.request.urlopen(...)` and the parity fixture compares the URL, the method, the
// headers, the body and the timeout of each call — none of which is observable through a
// real socket, and all of which are what a wrong port gets wrong.
type StoreDeps struct {
	// Store is the base URL, e.g. `http://127.0.0.1:8080`.
	Store string
	// Token is the bearer token, or "" when none is injected.
	Token string
	// Timeout is the per-request timeout in seconds, matching the Python's float.
	Timeout float64
	// Do performs the request and returns the response body.
	Do func(method, target string, headers map[string]string, body []byte, timeout float64) ([]byte, error)
}

// IsLocal reports whether the store URL names a loopback host.
func IsLocal(store string) bool {
	parsed, err := url.Parse(store)
	if err != nil {
		return false
	}
	host := strings.Trim(parsed.Hostname(), "[]")
	return contains(LocalHosts, host)
}

// AuthRefusal returns a refusal reason for an unauthenticated remote store, or nil to
// proceed.
//
// ⚠️ **This is the guard the seam exists for:** not that a token is always required, but
// that *absent* and *safe* must coincide. A remote store with no token is the state that
// must never be reachable by default — it lets anything that can reach the port read every
// card and release every gate.
func AuthRefusal(store, token string) *string {
	if token != "" || IsLocal(store) {
		return nil
	}
	reason := fmt.Sprintf("REFUSED: store %s is not loopback and no POD_ATTENTION_TOKEN is set. "+
		"An unauthenticated remote store lets anything that can reach the port read every "+
		"card and release every gate. Inject the token as a runtime-only secret.", store)
	return &reason
}

// Headers are the request headers, carrying the bearer token only when one is injected.
func Headers(token string) map[string]string {
	headers := map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
	}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	return headers
}

// PostRequest is one card to post.
type PostRequest struct {
	// Mechanism is this arm's own argument rather than a constant: the pod raises both
	// classes, and the class is the whole difference in how the answer comes back.
	Mechanism      string
	ProducerID     string
	DedupKey       string
	Payload        string
	Options        []Option
	InterruptClass string
	LivenessRef    string
	ExpiresAt      string
}

// PostItem posts one item and returns the store's response.
//
// ⚠️ **`LivenessRef` decides whether the card SURVIVES, not merely how it is tagged.** The
// store prunes an open item whose producer is not live and that *asked* rather than
// reported, so a card posted by a producer the store cannot see live is created with a 201
// and removed on the very first board read — it never reaches the operator. That is why the
// default is `owner:`.
//
// ⚠️ **`ExpiresAt` is the other half of that choice, and it is not optional.** `owner:` is
// exempt from the liveness prune, so `ExpiresAt` is the ONLY thing that ever removes the
// card. An absent field means no deadline and the store's expiry check never fires — the
// card is permanent. Every caller passes `ExpiresAtOrDefault`; a caller that passes nothing
// gets an unbounded card, which is the state the pairing exists to prevent.
func PostItem(deps StoreDeps, req PostRequest) (map[string]any, error) {
	livenessRef := req.LivenessRef
	if livenessRef == "" {
		livenessRef = LivenessModel + ":" + req.ProducerID
	}
	body := map[string]any{
		"producer_id":      req.ProducerID,
		"producer_kind":    ProducerKind,
		"liveness_ref":     livenessRef,
		"dedup_key":        req.DedupKey,
		"interrupt_class":  req.InterruptClass,
		"payload":          req.Payload,
		"answer_mechanism": req.Mechanism,
	}
	if req.ExpiresAt != "" {
		body["expires_at"] = req.ExpiresAt
	}
	if len(req.Options) > 0 {
		body["options"] = req.Options
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	raw, err := deps.Do("POST", deps.Store+"/api/1.0/attention",
		Headers(deps.Token), encoded, deps.Timeout)
	if err != nil {
		return nil, err
	}
	return decodeItem(raw)
}

// FetchItem reads one item by id.
func FetchItem(deps StoreDeps, itemID string) (map[string]any, error) {
	raw, err := deps.Do("GET", deps.Store+"/api/1.0/attention/"+itemID,
		Headers(deps.Token), nil, deps.Timeout)
	if err != nil {
		return nil, err
	}
	return decodeItem(raw)
}

// decodeItem unmarshals one store response.
func decodeItem(raw []byte) (map[string]any, error) {
	var item map[string]any
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, err
	}
	return item, nil
}
