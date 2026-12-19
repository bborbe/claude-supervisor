// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"
	"os"
	"time"

	bberrors "github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sessionscope"
)

// SelfGoals is the Python's `_self_goals`: the goals a session declares, resolved
// in-process through `pkg/sessionscope` (the `session-scope.py --self --json` port).
func SelfGoals(ctx context.Context, producerID string) []string {
	scope := sessionscope.Load(ctx, producerID, nil, sessionscope.LoadOptions{})
	out := make([]string, 0, len(scope.SelfGoals))
	for _, goal := range scope.SelfGoals {
		if goal != "" {
			out = append(out, goal)
		}
	}
	return out
}

// StoreHTTPError is a non-2xx response from the attention store — the Python's
// `urllib.error.HTTPError`.
type StoreHTTPError struct {
	Code int
	Body string
}

func (e StoreHTTPError) Error() string {
	return "store returned " + itoa(e.Code) + " for the push -- " + e.Body
}

// PostQuestionBody is the request body `post_question` sends.
type PostQuestionBody struct {
	ProducerID      string   `json:"producer_id"`
	ProducerKind    string   `json:"producer_kind"`
	LivenessRef     string   `json:"liveness_ref"`
	DedupKey        string   `json:"dedup_key"`
	InterruptClass  string   `json:"interrupt_class"`
	Payload         string   `json:"payload"`
	AnswerMechanism string   `json:"answer_mechanism"`
	OperatorOnly    bool     `json:"operator_only,omitempty"`
	Subject         any      `json:"subject,omitempty"`
	Risk            string   `json:"risk,omitempty"`
	Context         string   `json:"context,omitempty"`
	Options         []Option `json:"options,omitempty"`
	ExpiresAt       string   `json:"expires_at,omitempty"`
}

// PostQuestion is the Python's `post_question`: POST one card to
// `{STORE}/api/1.0/attention` and return the decoded reply.
func PostQuestion(ctx context.Context, body PostQuestionBody) (map[string]any, error) {
	timeoutSeconds, err := StoreTimeoutSeconds(ctx)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, bberrors.Wrapf(ctx, err, "encode post body")
	}
	client := &http.Client{Timeout: time.Duration(timeoutSeconds * float64(time.Second))}
	if cfg := TLSConfigFor(os.Getenv("SSL_CERT_FILE"), ""); cfg != nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = cfg
		client.Transport = transport
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		StoreURL()+"/api/1.0/attention", bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range Headers(nil) {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	reply, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, StoreHTTPError{Code: resp.StatusCode, Body: string(reply)}
	}
	var item map[string]any
	if err := json.Unmarshal(reply, &item); err != nil {
		return nil, bberrors.Wrapf(ctx, err, "decode post reply")
	}
	return item, nil
}

// AsStoreHTTPError extracts a StoreHTTPError from err.
func AsStoreHTTPError(err error) (StoreHTTPError, bool) {
	var httpErr StoreHTTPError
	if stderrors.As(err, &httpErr) {
		return httpErr, true
	}
	return StoreHTTPError{}, false
}
