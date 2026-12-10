// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bborbe/errors"
)

const (
	// DefaultPushgatewayURL is the nuke-prod pushgateway the Python pushed to.
	DefaultPushgatewayURL = "https://pushgateway.prod.nuke.benjamin-borbe.de"
	// PushGroup is ONE fixed group. No per-process uuid: prometheus-cm.yaml
	// labeldrops uuid at remote_write, and a frozen dead group then merges with
	// the live one into a duplicate-sample sawtooth.
	PushGroup = "/metrics/job/claude-session-census/instance/burn"
)

// Credentials is the pushgateway's Basic-auth pair.
type Credentials struct {
	Username string
	Password string
}

// CredentialSource reads the credential at runtime.
type CredentialSource interface {
	Credentials(ctx context.Context) (Credentials, error)
}

// PushgatewayPusher PUTs one exposition body.
type PushgatewayPusher struct {
	URL         string
	Credentials CredentialSource
	Client      *http.Client
	Timeout     time.Duration
}

// Push sends one exposition body to the frozen group.
//
// The credential is read first, so a credential failure aborts before any
// request. Neither the URL's credential nor the Basic value is ever part of an
// error string.
func (p PushgatewayPusher) Push(ctx context.Context, body string) error {
	if p.Credentials == nil {
		return errors.Errorf(ctx, "no pushgateway credential source wired")
	}
	credential, err := p.Credentials.Credentials(ctx)
	if err != nil {
		return errors.Wrap(ctx, err, "read pushgateway credential")
	}
	pushCtx, cancel := context.WithTimeout(ctx, p.timeout())
	defer cancel()
	request, err := http.NewRequestWithContext(
		pushCtx, http.MethodPut, p.baseURL()+PushGroup, strings.NewReader(body),
	)
	if err != nil {
		return errors.Wrap(ctx, err, "build pushgateway request")
	}
	request.Header.Set("Content-Type", "text/plain; version=0.0.4")
	request.SetBasicAuth(credential.Username, credential.Password)
	response, err := p.client().Do(request)
	if err != nil {
		return errors.Errorf(ctx, "pushgateway unreachable (%s): %v", p.displayURL(), err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusAccepted {
		return errors.Errorf(ctx, "pushgateway HTTP %d", response.StatusCode)
	}
	return nil
}

// baseURL is the configured base, defaulting to DefaultPushgatewayURL.
func (p PushgatewayPusher) baseURL() string {
	base := p.URL
	if base == "" {
		base = DefaultPushgatewayURL
	}
	return strings.TrimRight(base, "/")
}

// displayURL is the base URL with any userinfo removed, so an embedded
// credential cannot reach an error string.
func (p PushgatewayPusher) displayURL() string {
	raw := p.baseURL()
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	parsed.User = nil
	return parsed.String()
}

// timeout is the push bound, defaulting to DefaultPushTimeout.
func (p PushgatewayPusher) timeout() time.Duration {
	if p.Timeout <= 0 {
		return DefaultPushTimeout
	}
	return p.Timeout
}

// client is the HTTP client, defaulting to one bounded by the push timeout.
func (p PushgatewayPusher) client() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return &http.Client{Timeout: p.timeout()}
}
