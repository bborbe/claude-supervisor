// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package paneclient reaches WezTerm panes through the claude-wrapper HTTP
// routes: GET /api/1.0/panes, POST /api/1.0/panes/{id}/activate,
// POST /api/1.0/panes/{id}/kill and GET/POST /api/1.0/panes/{id}/text.
//
// The wrapper daemon is the single owner of the WezTerm CLI, so every caller
// that lists, activates, kills, reads or types into a pane goes through these
// routes instead of shelling out to WezTerm itself.
package paneclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"
)

const (
	// DefaultBaseURL is the local claude-wrapper daemon when no base URL is
	// configured.
	DefaultBaseURL = "http://localhost:18090"
	// EnvBaseURL names the environment variable that overrides DefaultBaseURL.
	EnvBaseURL = "SUPERVISOR_WRAPPER_URL"
	// DefaultTimeout bounds one request when the caller's context carries no
	// deadline of its own. It matches the wrapper's longest pane-list budget (120 s)
	// so a default-context read never undercuts the wrapper's own subprocess budget.
	DefaultTimeout = 120 * time.Second
)

// ErrPaneNotFound marks a pane id the wrapper does not know as live. It is the
// 404 answer of the activate and text routes.
var ErrPaneNotFound = errors.New(context.Background(), "pane not found")

// ErrPaneReadTimeout marks a pane read the wrapper cut off at its own subprocess
// deadline. The driver kills the wezterm child, so the route answers 500 with a
// "signal: killed" message; a caller that distinguishes a slow mux from a dead one
// retries on this error rather than reporting the socket as unreadable.
var ErrPaneReadTimeout = errors.New(context.Background(), "pane read timed out")

// ErrPaneTransportAbsent marks a wrapper that is not listening at all (the
// connection was refused). A host with no claude-wrapper daemon has no panes —
// the absent-transport case of docs/pane-reads.md, distinct from a daemon that
// answered badly.
var ErrPaneTransportAbsent = errors.New(context.Background(), "pane transport absent")

// Pane is one entry of the wrapper's pane listing.
type Pane struct {
	WindowID int    `json:"window_id"`
	PaneID   int    `json:"pane_id"`
	Title    string `json:"title"`
	TTYName  string `json:"tty_name"`
}

// Client calls the claude-wrapper pane routes.
//
// ⚠️ Every failure is an error, never an empty result. "No panes" and "could
// not ask" are different facts, and only the first licenses a claim about a
// pane.
type Client struct {
	baseURL string
	http    *http.Client
}

// New returns a client for the wrapper at baseURL. An empty baseURL selects
// DefaultBaseURL; a value that is not an http(s) origin yields a client whose
// calls fail rather than driving a pane the caller did not name.
func New(baseURL string) *Client {
	return &Client{baseURL: normalize(baseURL), http: &http.Client{}}
}

// NewFromEnv reads EnvBaseURL from getenv, falling back to DefaultBaseURL.
func NewFromEnv(getenv func(string) string) *Client {
	raw := ""
	if getenv != nil {
		raw = strings.TrimSpace(getenv(EnvBaseURL))
	}
	if raw == "" {
		raw = DefaultBaseURL
	}
	return New(raw)
}

// FromEnv reads EnvBaseURL from the process environment.
func FromEnv() *Client {
	return NewFromEnv(os.Getenv)
}

// BaseURL returns the normalized origin this client calls, or "" when the
// configured base URL was not an http(s) origin.
func (c *Client) BaseURL() string {
	return c.baseURL
}

// normalize returns scheme://host for an http(s) URL, or "" when raw is not one.
func normalize(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = DefaultBaseURL
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

// List returns the live panes in listing order.
func (c *Client) List(ctx context.Context) ([]Pane, error) {
	body, err := c.request(ctx, http.MethodGet, "/api/1.0/panes", nil)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Panes []Pane `json:"panes"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, errors.Wrap(ctx, err, "parse pane listing failed")
	}
	if envelope.Panes == nil {
		envelope.Panes = []Pane{}
	}
	return envelope.Panes, nil
}

// Activate brings the pane forward.
func (c *Client) Activate(ctx context.Context, paneID int) error {
	path := "/api/1.0/panes/" + strconv.Itoa(paneID) + "/activate"
	if _, err := c.request(ctx, http.MethodPost, path, nil); err != nil {
		return err
	}
	return nil
}

// Kill closes the pane through the wrapper's kill route.
func (c *Client) Kill(ctx context.Context, paneID int) error {
	path := "/api/1.0/panes/" + strconv.Itoa(paneID) + "/kill"
	if _, err := c.request(ctx, http.MethodPost, path, nil); err != nil {
		return err
	}
	return nil
}

// ReadText returns the pane's visible text, with its SGR/OSC escapes when
// escapes is set.
func (c *Client) ReadText(ctx context.Context, paneID int, escapes bool) (string, error) {
	path := "/api/1.0/panes/" + strconv.Itoa(paneID) + "/text"
	if escapes {
		path += "?escapes=1"
	}
	body, err := c.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return "", err
	}
	var envelope struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return "", errors.Wrap(ctx, err, "parse pane text failed")
	}
	return envelope.Text, nil
}

// ReadTextScrollback returns the pane's text including scrollback lines above
// the visible screen — the `?scrollback=N` form of the text route.
func (c *Client) ReadTextScrollback(ctx context.Context, paneID int, scrollback int) (string, error) {
	path := "/api/1.0/panes/" + strconv.Itoa(paneID) + "/text?scrollback=" + strconv.Itoa(scrollback)
	body, err := c.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return "", err
	}
	var envelope struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return "", errors.Wrap(ctx, err, "parse pane text failed")
	}
	return envelope.Text, nil
}

// TypeText writes text into the pane WITHOUT submitting it. The caller sends
// Enter separately, once the text is drawn.
func (c *Client) TypeText(ctx context.Context, paneID int, text string) error {
	payload, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return errors.Wrapf(ctx, err, "encode text for pane %d failed", paneID)
	}
	path := "/api/1.0/panes/" + strconv.Itoa(paneID) + "/text"
	if _, err := c.request(ctx, http.MethodPost, path, payload); err != nil {
		return err
	}
	return nil
}

// DtachReadText returns the dtach session's text through the wrapper's dtach
// route — the transcript tail, since a detached session has no pane to read.
func (c *Client) DtachReadText(ctx context.Context, socket string) (string, error) {
	path := "/api/1.0/dtach/text?socket=" + url.QueryEscape(socket)
	body, err := c.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return "", err
	}
	var envelope struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return "", errors.Wrap(ctx, err, "parse dtach text failed")
	}
	return envelope.Text, nil
}

// DtachSend copies text into the dtach session at socket (`dtach -p`).
func (c *Client) DtachSend(ctx context.Context, socket, text string) error {
	payload, err := json.Marshal(map[string]string{"socket": socket, "text": text})
	if err != nil {
		return errors.Wrapf(ctx, err, "encode dtach text failed")
	}
	path := "/api/1.0/dtach/text"
	if _, err := c.request(ctx, http.MethodPost, path, payload); err != nil {
		return err
	}
	return nil
}

// request performs one route call and returns the 2xx body. A 404 is reported
// as ErrPaneNotFound; any other non-2xx is an error.
func (c *Client) request(
	ctx context.Context,
	method string,
	path string,
	body []byte,
) ([]byte, error) {
	if c.baseURL == "" {
		return nil, errors.New(ctx, "claude-wrapper base URL is not an http(s) origin")
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultTimeout)
		defer cancel()
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, errors.Wrapf(ctx, err, "build pane request %s %s failed", method, path)
	}
	if body != nil {
		req.Header.Set("content-type", "application/json")
	}
	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		glog.V(2).Infof("pane route %s %s elapsed_ms=%d err=%v",
			method, path, time.Since(start).Milliseconds(), err)
		if errors.Is(err, syscall.ECONNREFUSED) {
			return nil, errors.Wrapf(ctx, ErrPaneTransportAbsent,
				"pane request %s %s failed: %v", method, path, err)
		}
		return nil, errors.Wrapf(ctx, err, "pane request %s %s failed", method, path)
	}
	defer func() { _ = resp.Body.Close() }()
	glog.V(2).Infof("pane route %s %s status=%d elapsed_ms=%d",
		method, path, resp.StatusCode, time.Since(start).Milliseconds())
	payload, readErr := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return nil, errors.Wrapf(ctx, ErrPaneNotFound, "pane route %s answered 404", path)
	}
	if resp.StatusCode == http.StatusInternalServerError &&
		strings.Contains(string(payload), "signal: killed") {
		return nil, errors.Wrapf(ctx, ErrPaneReadTimeout,
			"pane route %s answered %d: %s",
			path, resp.StatusCode, strings.TrimSpace(string(payload)))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.Errorf(ctx, "pane route %s answered %d: %s",
			path, resp.StatusCode, strings.TrimSpace(string(payload)))
	}
	if readErr != nil {
		return nil, errors.Wrapf(ctx, readErr, "read pane route %s response failed", path)
	}
	return payload, nil
}
