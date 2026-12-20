// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package sessionrole resolves a session's declared role into an attention item's
// producer_kind. Ported from `scripts/session-role`.
//
// `manager` is declared, never derived: a non-`session` declared value wins, then
// the session ledger's `role`, then a goal/topic page whose `claude_session_id`
// frontmatter names the session; everything else — including a failed ledger read —
// resolves `session`.
package sessionrole

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	libtime "github.com/bborbe/time"
)

const (
	ledgerPath     = "/api/1.0/session-ledger/"
	cacheLimit     = 4096
	defaultTimeout = 3 * time.Second
	defaultStore   = "http://localhost:18080"
)

var (
	pageStampDirs = []string{"24 Goals", "23 Goals", "23 Topics"}
	// Anchored to the frontmatter field: a page may mention a session id anywhere.
	pageStamp = regexp.MustCompile(`(?m)^claude_session_id:\s*["']?([0-9a-fA-F-]{36})`)
)

// Options configures a Reader. Zero values read the environment defaults.
type Options struct {
	StoreURL    string
	Timeout     time.Duration
	ObsidianDir string
	Client      *http.Client
	Now         libtime.CurrentDateTimeGetter
	// Headers are added to every ledger request (the attention store's
	// Authorization header) and TLSConfig overrides the default roots; both
	// mirror the `headers` and `ssl_context` the Python resolver receives.
	Headers   map[string]string
	TLSConfig *tls.Config
}

// headerRoundTripper adds Headers to every request the resolver sends.
type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (t headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	for key, value := range t.headers {
		clone.Header.Set(key, value)
	}
	return t.base.RoundTrip(clone)
}

type cacheKey struct {
	sessionID string
	store     string
}

// Reader resolves producer kinds with a bounded cache of definitive answers.
type Reader struct {
	mu            sync.Mutex
	storeURL      string
	timeout       time.Duration
	obsidianDir   string
	client        *http.Client
	now           libtime.CurrentDateTimeGetter
	cache         map[cacheKey]string
	knownManagers map[string]bool
	pageIndex     map[string]bool
	pageIndexAt   time.Time
	pageIndexSet  bool
}

// NewReader builds a Reader, defaulting the store, timeout and Obsidian root from
// ATTENTION_STORE_URL, ATTENTION_SESSION_ROLE_TIMEOUT and OBSIDIAN_DIR.
func NewReader(opts Options) *Reader {
	reader := &Reader{
		storeURL:      opts.StoreURL,
		timeout:       opts.Timeout,
		obsidianDir:   opts.ObsidianDir,
		client:        opts.Client,
		now:           opts.Now,
		cache:         map[cacheKey]string{},
		knownManagers: map[string]bool{},
	}
	if reader.storeURL == "" {
		reader.storeURL = os.Getenv("ATTENTION_STORE_URL")
	}
	if reader.storeURL == "" {
		reader.storeURL = defaultStore
	}
	reader.storeURL = strings.TrimRight(reader.storeURL, "/")
	if reader.timeout <= 0 {
		reader.timeout = envTimeout()
	}
	if reader.obsidianDir == "" {
		reader.obsidianDir = os.Getenv("OBSIDIAN_DIR")
	}
	if reader.obsidianDir == "" {
		reader.obsidianDir = "~/Documents/Obsidian"
	}
	if reader.client == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		if opts.TLSConfig != nil {
			transport.TLSClientConfig = opts.TLSConfig
		}
		var roundTripper http.RoundTripper = transport
		if len(opts.Headers) > 0 {
			roundTripper = headerRoundTripper{base: transport, headers: opts.Headers}
		}
		reader.client = &http.Client{Timeout: reader.timeout, Transport: roundTripper}
	}
	if reader.now == nil {
		reader.now = libtime.NewCurrentDateTime()
	}
	return reader
}

func envTimeout() time.Duration {
	raw := os.Getenv("ATTENTION_SESSION_ROLE_TIMEOUT")
	if raw == "" {
		raw = "3"
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || value <= 0 {
		return defaultTimeout
	}
	return time.Duration(value * float64(time.Second))
}

// ResetCache drops the memoized roles and page index.
func (r *Reader) ResetCache() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache = map[cacheKey]string{}
	r.knownManagers = map[string]bool{}
	r.pageIndex = nil
	r.pageIndexSet = false
}

// ResolveProducerKind returns the producer_kind an item for sessionID should carry.
func (r *Reader) ResolveProducerKind(ctx context.Context, sessionID, declared string) string {
	declared = strings.TrimSpace(declared)
	if declared != "" && declared != "session" {
		return declared
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return "session"
	}
	key := cacheKey{sessionID: sessionID, store: r.storeURL}
	r.mu.Lock()
	if cached, ok := r.cache[key]; ok {
		r.mu.Unlock()
		return cached
	}
	r.mu.Unlock()

	role := r.ledgerRole(ctx, sessionID)
	if role != nil && *role == "manager" {
		return r.remember(key, "manager")
	}
	if r.pageDeclaresManager(sessionID) {
		return r.remember(key, "manager")
	}
	if role == nil {
		return "session"
	}
	return r.remember(key, "session")
}

func (r *Reader) remember(key cacheKey, kind string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.cache) >= cacheLimit {
		r.cache = map[cacheKey]string{}
	}
	r.cache[key] = kind
	return kind
}

// ledgerRole returns the ledger row's role (possibly "") on a successful read, or
// nil when the read failed; failures are never memoized.
func (r *Reader) ledgerRole(ctx context.Context, sessionID string) *string {
	requestCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	endpoint := r.storeURL + ledgerPath + url.PathEscape(sessionID)
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	response, err := r.client.Do(request)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, response.Body)
		return nil
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil
	}
	if len(body) == 0 {
		body = []byte("{}")
	}
	var row map[string]any
	if err := json.Unmarshal(body, &row); err != nil || row == nil {
		return nil
	}
	role := ""
	if value, ok := row["role"]; ok && value != nil {
		role = strings.TrimSpace(fmt.Sprint(value))
	}
	return &role
}

func (r *Reader) pageDeclaresManager(sessionID string) bool {
	key := strings.ToLower(sessionID)
	r.mu.Lock()
	if r.knownManagers[key] {
		r.mu.Unlock()
		return true
	}
	r.mu.Unlock()
	index := r.stampIndex()
	if index[key] {
		r.mu.Lock()
		r.knownManagers[key] = true
		r.mu.Unlock()
		return true
	}
	return false
}

func (r *Reader) stampIndex() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now.Now().Time()
	if r.pageIndexSet && now.Sub(r.pageIndexAt) < 300*time.Second {
		return r.pageIndex
	}
	r.pageIndex = r.scanPages()
	r.pageIndexAt = now
	r.pageIndexSet = true
	return r.pageIndex
}

func (r *Reader) scanPages() map[string]bool {
	ids := map[string]bool{}
	root := expandUser(r.obsidianDir)
	entries, err := os.ReadDir(root)
	if err != nil {
		return ids
	}
	for _, entry := range entries {
		vault := filepath.Join(root, entry.Name())
		if info, statErr := os.Stat(vault); statErr != nil || !info.IsDir() {
			continue
		}
		r.scanVault(vault, ids)
	}
	return ids
}

func (r *Reader) scanVault(vault string, ids map[string]bool) {
	for _, sub := range pageStampDirs {
		directory := filepath.Join(vault, sub)
		if info, err := os.Stat(directory); err != nil || !info.IsDir() {
			continue
		}
		paths, _ := filepath.Glob(filepath.Join(directory, "*.md"))
		for _, path := range paths {
			if stamp := readPageStamp(path); stamp != "" {
				ids[strings.ToLower(stamp)] = true
			}
		}
	}
}

func readPageStamp(path string) string {
	handle, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer handle.Close()
	head := make([]byte, 600)
	n, _ := io.ReadFull(handle, head)
	match := pageStamp.FindSubmatch(head[:n])
	if match == nil {
		return ""
	}
	return string(match[1])
}

func expandUser(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home + path[1:]
		}
	}
	return path
}
