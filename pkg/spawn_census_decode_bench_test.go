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
	"os"
	"path/filepath"
	"testing"

	libtime "github.com/bborbe/time"
)

// ledgerFixturePath is the checked-in live identity body the benchmark decodes.
//
// Provenance (recorded on the task page, not inferred): captured
// 2026-12-13T18:27:01+0100 from
// http://127.0.0.1:18080/api/1.0/session-ledger?fields=session_id,agent_id,role,mode,cwd,label
// against the daemon on pid 71098 / v0.479.1 — 1 824 rows. The body as checked in
// is 467 096 B, sha256
// cac14c0e810e2ea103a863e6adc6d18eb17a7205b4d2fdde534e65af4b6277c0: cwd and
// label are LENGTH-PRESERVING redacted because this repo is public and the raw
// capture carried 1 824 absolute home-directory paths and 1 530 task titles.
// Lengths are preserved so the decode allocates the same bytes; object count is
// not identical, which is why the recorded allocs/op pair is the redacted one.
//
// It is a CAPTURE, never a hand-built fixture: the row shapes exercised have to
// be the ones the fleet emits, or the benchmark measures a population that does
// not exist.
const ledgerFixturePath = "testdata/ledger_identity_live.json"

// fixtureTransport serves the captured body on the identity projection and an
// empty array on every other path.
//
// It sits at the TRANSPORT, not at LedgerIdentityReader, deliberately: a double
// that implemented the reader interface would decode the body itself and the
// benchmark would measure the double instead of (*ledgerClient).IdentityRows.
// Serving bytes keeps the production decode on the measured path.
type fixtureTransport struct {
	body     []byte
	requests int
}

func (f *fixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	f.requests++
	payload := []byte("[]")
	if request.URL.Query().Get("fields") != "" {
		payload = f.body
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(payload)),
		Header:     make(http.Header),
		Request:    request,
	}, nil
}

// staticRegistry reports a fixed set of live sessions and nothing else.
type staticRegistry struct {
	entries []RegistryEntry
}

func (s *staticRegistry) Status(context.Context, string) (*string, error) { return nil, nil }

func (s *staticRegistry) Cwd(context.Context, string) (*string, error) { return nil, nil }

func (s *staticRegistry) Live(context.Context) ([]RegistryEntry, error) { return s.entries, nil }

func (s *staticRegistry) Entries(context.Context) ([]RegistryEntry, error) {
	return s.entries, nil
}

func (s *staticRegistry) Named(context.Context, string) ([]string, error) { return nil, nil }

func (s *staticRegistry) NamesForSession(context.Context, string) ([]string, error) {
	return nil, nil
}

// BenchmarkSpawnCapCheckDecode measures one whole spawn-cap check against the
// captured ledger body.
//
// It drives CheckWorker, NOT census(): a decode hoisted out of the census's own
// frame leaves the check's cost identical, so a whole-path benchmark fails it
// while a census-only benchmark would pass it. The two reported metrics are the
// other half of the same guard — decodes/op must be 1 (a memo returns without
// charging) and fetches/op must be 1 (a body-level memo fetches less).
//
// Run it on two checkouts — the merge-base revision and the change — each with
// -count=5, three invocations a side, and compare B/op with benchstat. Allocate
// nothing outside the timed loop that the check itself does not allocate.
func BenchmarkSpawnCapCheckDecode(b *testing.B) {
	body, err := os.ReadFile(ledgerFixturePath)
	if err != nil {
		b.Fatalf("read fixture %s: %v", ledgerFixturePath, err)
	}
	var fixture []LedgerIdentity
	if err := json.Unmarshal(body, &fixture); err != nil {
		b.Fatalf("parse fixture: %v", err)
	}
	if len(fixture) == 0 {
		b.Fatal("fixture carries no rows")
	}

	dir := b.TempDir()
	configPath := filepath.Join(dir, "config.json")
	// A hard worker cap keeps the count on the hot path: CheckWorker answers
	// before the count when every worker axis is switched off, and a benchmark
	// that never reaches the count measures nothing.
	if err := os.WriteFile(
		configPath,
		// The caps nest: a worker hard cap has to sit under the session hard cap,
		// or ResolveSpawnAxes refuses the config and CheckWorker never counts.
		[]byte(`{"spawn":{"maxWorkerHard":100000,"maxSessionsHard":200000}}`),
		0o600,
	); err != nil {
		b.Fatalf("write config: %v", err)
	}

	transport := &fixtureTransport{body: body}
	ledger := NewLedgerClient(
		"http://127.0.0.1:18080",
		&http.Client{Transport: transport},
		libtime.NewCurrentDateTime(),
	)

	// Every row's session is live, so countWorkersByMode walks the whole set
	// rather than short-circuiting on a session the registry does not list.
	entries := make([]RegistryEntry, 0, len(fixture))
	for _, row := range fixture {
		if row.SessionID != "" {
			entries = append(entries, RegistryEntry{SessionID: row.SessionID, Status: "busy"})
		}
	}

	caps := NewSpawnCaps(
		ledger,
		nil,
		&staticRegistry{entries: entries},
		libtime.NewCurrentDateTime(),
		dir,
		func(key string) string {
			if key == "SUPERVISOR_CONFIG" {
				return configPath
			}
			return ""
		},
	)

	ctx := context.Background()
	decodesBefore := spawnLedgerIdentityDecodes.Value()
	requestsBefore := int64(transport.requests)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// The refusal is the expected outcome on a fleet this size; what is under
		// measurement is the work done to reach it, not its verdict.
		_ = caps.CheckWorker(ctx, "headless", false)
	}
	b.StopTimer()

	checks := int64(b.N)
	decodes := spawnLedgerIdentityDecodes.Value() - decodesBefore
	fetches := int64(transport.requests) - requestsBefore

	if decodes != checks {
		b.Fatalf(
			"the census decoded %d times for %d checks — a decode memo or an early return "+
				"moved the decode out of the measured path; the per-run figure would be a "+
				"false pass",
			decodes,
			checks,
		)
	}
	if fetches != checks {
		b.Fatalf("the census fetched %d bodies for %d checks — the body is being reused", fetches, checks)
	}
	b.ReportMetric(float64(decodes)/float64(checks), "decodes/op")
	b.ReportMetric(float64(fetches)/float64(checks), "fetches/op")
}
