// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	bberrors "github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/delivermessage"
)

// StoreURL is the Python's `STORE` — `ATTENTION_STORE_URL`, default
// `http://localhost:18080`, trailing slash stripped.
func StoreURL() string {
	value := os.Getenv("ATTENTION_STORE_URL")
	if value == "" {
		value = "http://localhost:18080"
	}
	return strings.TrimRight(value, "/")
}

// StoreTimeoutSeconds is the Python's `STORE_TIMEOUT` — `ATTENTION_STORE_TIMEOUT`,
// default 10. A malformed value is an error (Python's bare `float()` fails loudly).
func StoreTimeoutSeconds(ctx context.Context) (float64, error) {
	raw := strings.TrimSpace(os.Getenv("ATTENTION_STORE_TIMEOUT"))
	if raw == "" {
		return 10, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, bberrors.Wrapf(ctx, err, "parse ATTENTION_STORE_TIMEOUT %q", raw)
	}
	return value, nil
}

// CA bundle paths — the Python's `CA_BUNDLE_PATHS`.
var CABundlePaths = []string{
	"/etc/ssl/cert.pem",
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
}

// CABundleCandidates is the Python's `_ca_bundle_candidates`: `SSL_CERT_FILE`, then
// certifi's bundle when known, then the platform paths.
func CABundleCandidates(sslCertFile, certifiWhere string) []string {
	var out []string
	if sslCertFile != "" {
		out = append(out, sslCertFile)
	}
	if certifiWhere != "" {
		out = append(out, certifiWhere)
	}
	return append(out, CABundlePaths...)
}

// DefaultContextLoadsRoots is the Python's `_default_context_loads_roots`: whether the
// default trust store actually loads any certificate.
//
// ⚠️ `SystemCertPool().Subjects()` excludes system roots on some platforms (Go docs);
// fall back to the platform bundle files when it reports none.
func DefaultContextLoadsRoots() bool {
	if pool, err := x509.SystemCertPool(); err == nil && pool != nil && len(pool.Subjects()) > 0 {
		return true
	}
	for _, path := range CABundlePaths {
		body, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if pool := x509.NewCertPool(); pool.AppendCertsFromPEM(body) {
			return true
		}
	}
	return false
}

// SSLContext is the Python's `_ssl_context`: nil keeps the default context when it
// loads roots or no usable bundle is found; otherwise a pool built from the first
// candidate bundle that parses to at least one certificate.
func SSLContext(sslCertFile, certifiWhere string) *x509.CertPool {
	if DefaultContextLoadsRoots() {
		return nil
	}
	for _, cafile := range CABundleCandidates(sslCertFile, certifiWhere) {
		if _, err := os.Stat(cafile); err != nil {
			continue
		}
		body, err := os.ReadFile(cafile)
		if err != nil {
			continue
		}
		pool := x509.NewCertPool()
		if pool.AppendCertsFromPEM(body) {
			return pool
		}
	}
	return nil
}

// TLSConfigFor returns the tls.Config carrying the fallback pool, or nil when the
// default is to be kept.
func TLSConfigFor(sslCertFile, certifiWhere string) *tls.Config {
	pool := SSLContext(sslCertFile, certifiWhere)
	if pool == nil {
		return nil
	}
	return &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
}

// IsTimeoutError reports whether err is a timeout (the Python's `isinstance(reason,
// TimeoutError)` — a socket timeout, not a refused connection).
func IsTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// ReportTransportFailure is the Python's `_report_transport_failure`: prints the
// failure, naming a timeout as a timeout, and returns 1.
func ReportTransportFailure(err error, itemMayExist bool, store string, timeoutSeconds float64, out io.Writer) int {
	if IsTimeoutError(err) {
		fmt.Fprintf(out, "FAILED: attention store at %s did not answer within %gs (timed out — which is NOT proof the store is unreachable).\n",
			store, timeoutSeconds)
		if itemMayExist {
			fmt.Fprint(out, "  ⚠️ The item's existence is UNKNOWN: the store may have created the card before this client gave up waiting. Re-post the SAME --dedup-key to retry — the store suppresses a duplicate push on the same producer_id + dedup_key, so the retry cannot post twice.\n")
		}
		return 1
	}
	fmt.Fprintf(out, "FAILED: attention store unreachable at %s (%v)\n", store, err)
	return 1
}

// DeliverFunc delivers one text to a session id and returns the process-style exit
// code (0 delivered, 2 unknown, anything else refused).
type DeliverFunc func(ctx context.Context, sessionID, text string) int

func deliverViaGo(ctx context.Context, sessionID, text string) int {
	var out, errOut bytes.Buffer
	return delivermessage.RunWithDeps(ctx,
		[]string{"--session-id", sessionID, "--text", text}, &out, &errOut,
		delivermessage.DefaultDeps())
}

// DeliverToManager is the Python's `_deliver_to_manager`: `"delivered"` / `"refused"` /
// `"unknown"` / `"no-address"`. Delivery runs in-process through
// `pkg/delivermessage` — no Python hop.
func DeliverToManager(ctx context.Context, managerSID, payload, reason, tag, worker, dedupKey string) string {
	return DeliverToManagerWith(ctx, deliverViaGo, managerSID, payload, reason, tag, worker, dedupKey)
}

// DeliverToManagerWith is DeliverToManager with an injected delivery function.
func DeliverToManagerWith(ctx context.Context, deliver DeliverFunc, managerSID, payload, reason, tag, worker, dedupKey string) string {
	address := managerSID
	if address == "" {
		address = FleetManagerSIDLive(ctx)
	}
	if address == "" {
		return "no-address"
	}
	text := "[manager-first] " + reason + ": " + payload
	if tag != "" {
		text += " (" + tag + ")"
	}
	if worker != "" {
		text += " worker=" + worker + " dedup=" + dedupKey +
			" — answer with: attention-ask decline --worker " + worker +
			" --dedup-key " + dedupKey + " [--declined] --reason '...'"
	}
	code := deliver(ctx, address, text)
	switch code {
	case 0:
		return "delivered"
	case 2:
		return "unknown"
	default:
		return "refused"
	}
}

// RefuseAndRoute is the Python's `_refuse_and_route`: print the refusal, deliver the
// question (with one retry through the fleet registration), stamp asked-at only after a
// successful delivery. Returns (exitCode, refused): refused=false means the caller must
// post the card instead so the question is not lost.
func RefuseAndRoute(
	ctx context.Context,
	deliver DeliverFunc,
	fleetSID func() string,
	recordAsked func(producerID, dedupKey, managerSID string, roundSeconds int),
	producerID, dedupKey, reason, managerSID string,
	roundSeconds int,
	payload, tag string,
	out io.Writer,
) (int, bool) {
	address := managerSID
	if address == "" {
		address = fleetSID()
	}
	delivery := DeliverToManagerWith(ctx, deliver, address, payload, reason, tag, producerID, dedupKey)
	if delivery != "delivered" {
		fleet := fleetSID()
		if fleet != "" && fleet != address {
			delivery = DeliverToManagerWith(ctx, deliver, fleet, payload, reason, tag, producerID, dedupKey)
		}
	}
	if delivery != "delivered" {
		fmt.Fprintf(out, "WARNING: refused (%s) but no manager accepted delivery (%s) — posting the card instead so the question is not lost.\n",
			reason, delivery)
		return 0, false
	}
	if recordAsked != nil {
		recordAsked(producerID, dedupKey, address, roundSeconds)
	}
	fmt.Fprintf(out, "REFUSED: %s — the question was delivered to the manager. Post again once it answers or one round (%ds) has elapsed.\n",
		reason, roundSeconds)
	return 2, true
}

// StoreItemIDLen is the Python's `STORE_ITEM_ID_LEN`.
const StoreItemIDLen = 32

// Carrier suffixes — the Python's `ASKED_SUFFIX` / `ANSWER_SUFFIX` / `DECLINE_SUFFIX`.
const (
	AskedSuffix   = ".asked.json"
	AnswerSuffix  = ".answer.json"
	DeclineSuffix = ".decline.json"
	PostedSuffix  = ".posted.json"
)

// IsStoreItemID reports whether candidate has the shape the store mints for an item
// id — 32 lowercase hex digits. Shape only: it never asks whether the store holds it.
func IsStoreItemID(candidate string) bool {
	if len(candidate) != StoreItemIDLen {
		return false
	}
	for _, c := range candidate {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// KeeperTag is the Python's `keeper_tag`: the `context` stamp
// `keeper=<tier>/<sid>/<loop> tier=<operator|manager>`.
func KeeperTag(tier, managerSID, fleetState string) string {
	if tier == "" {
		tier = "unknown"
	}
	sid := managerSID
	if sid == "" {
		sid = "-"
	}
	loop := fleetState
	if loop == "" {
		loop = "-"
	}
	tierLabel := "tier=operator"
	if tier == "goal" || tier == "topic" || tier == "fleet" {
		tierLabel = "tier=manager"
	}
	return "keeper=" + tier + "/" + sid + "/" + loop + " " + tierLabel
}

// Headers is the Python's `_headers`: the request headers, carrying the bearer token
// from `ATTENTION_STORE_TOKEN` when one is configured.
func Headers(extra map[string]string) map[string]string {
	headers := make(map[string]string, len(extra)+1)
	for k, v := range extra {
		headers[k] = v
	}
	if token := strings.TrimSpace(os.Getenv("ATTENTION_STORE_TOKEN")); token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	return headers
}

// StateDir is the Python's `STATE_DIR` — `ATTENTION_STATE_DIR`, else
// `~/.claude/state/attention`.
func StateDir() string {
	if value := os.Getenv("ATTENTION_STATE_DIR"); value != "" {
		return value
	}
	return expandHome("~/.claude/state/attention")
}

// CarrierPath is the Python's `_carrier_path`.
func CarrierPath(producerID, suffix string) string {
	return filepath.Join(StateDir(), producerID+suffix)
}

// WriteCarrier writes one carrier atomically. Best-effort: returns false, never panics.
func WriteCarrier(producerID, suffix string, record any) bool {
	if producerID == "" {
		return false
	}
	path := CarrierPath(producerID, suffix)
	tmp := path + "." + itoa(os.Getpid()) + ".tmp"
	if err := os.MkdirAll(StateDir(), 0o700); err != nil {
		return false
	}
	body, err := json.Marshal(record)
	if err != nil {
		return false
	}
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		_ = os.Remove(tmp)
		return false
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return false
	}
	return true
}

// ReadCarrier returns the carrier's record, or nil when absent, unreadable, or not a
// JSON object — the Python's `read_carrier`.
func ReadCarrier(producerID, suffix string) map[string]any {
	if producerID == "" {
		return nil
	}
	body, err := os.ReadFile(CarrierPath(producerID, suffix))
	if err != nil {
		return nil
	}
	var record map[string]any
	if err := json.Unmarshal(body, &record); err != nil {
		return nil
	}
	return record
}
