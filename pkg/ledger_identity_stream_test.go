// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"net/http"
	"os"

	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	libtime "github.com/bborbe/time"
)

// legacyReadJSONArray is the PRE-CHANGE decoder, copied verbatim from
// pkg/attention_read.go at the merge-base revision (c9b31fdc9).
//
// It is deliberately self-contained: a copy that called into a helper this
// change touched would make the "old" side new and the comparison vacuous. Its
// only job is to produce the row set the shipped decoder produced, so the
// streaming rewrite can be shown to decide exactly the same fleet.
func legacyReadJSONArray(
	ctx context.Context,
	httpClient *http.Client,
	baseURL string,
	path string,
	out any,
) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return err
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// fixedIdentityLedger serves a fixed identity set through the narrow reader, so
// the census takes the projected path rather than the Rows fallback.
type fixedIdentityLedger struct {
	identities []LedgerIdentity
}

func (f *fixedIdentityLedger) Rows(context.Context) ([]LedgerRow, error) {
	rows := make([]LedgerRow, 0, len(f.identities))
	for _, identity := range f.identities {
		rows = append(rows, LedgerRow{SessionID: identity.SessionID})
	}
	return rows, nil
}

func (f *fixedIdentityLedger) IdentityRows(context.Context) ([]LedgerIdentity, error) {
	return f.identities, nil
}

func (f *fixedIdentityLedger) Post(context.Context, string, LedgerRow) error { return nil }

func (f *fixedIdentityLedger) Patch(context.Context, string, LedgerPatch) error { return nil }

// staticHeartbeats serves a fixed heartbeat set.
type staticHeartbeats struct {
	rows []HeartbeatRow
}

func (s *staticHeartbeats) Rows(context.Context) ([]HeartbeatRow, error) { return s.rows, nil }

var _ = ginkgo.Describe("the streaming identity decode", func() {
	readBoth := func() ([]LedgerIdentity, []LedgerIdentity) {
		body, err := os.ReadFile(ledgerFixturePath)
		Expect(err).NotTo(HaveOccurred())
		Expect(len(body)).To(BeNumerically(">", 0))

		var legacy []LedgerIdentity
		Expect(legacyReadJSONArray(
			context.Background(),
			&http.Client{Transport: &fixtureTransport{body: body}},
			"http://127.0.0.1:18080",
			LedgerIdentityPath,
			&legacy,
		)).To(Succeed())

		streamed, err := readLedgerIdentities(
			context.Background(),
			&http.Client{Transport: &fixtureTransport{body: body}},
			"http://127.0.0.1:18080",
			LedgerIdentityPath,
		)
		Expect(err).NotTo(HaveOccurred())
		return legacy, streamed
	}

	ginkgo.It("decodes the captured live body to the same rows as the merge-base decoder", func() {
		legacy, streamed := readBoth()

		// The shipped read collapses before returning, and the merge-base one was
		// collapsed by its caller, so both sides are compared collapsed.
		Expect(streamed).To(Equal(collapseLedgerRows(legacy)))

		// A non-zero comparison: an empty body on both sides would also be equal.
		Expect(streamed).NotTo(BeEmpty())
		Expect(len(streamed)).To(Equal(len(collapseLedgerRows(legacy))))
		ginkgo.GinkgoWriter.Printf("rows decoded: %d\n", len(streamed))
	})

	ginkgo.It("leaves the census's admitted and denied counts unchanged, driven through census()", func() {
		legacy, streamed := readBoth()

		// The join is driven for REAL — census() reads registry, ledger,
		// heartbeats and children. A change that dropped one of them from the
		// chain would change this result; a test that filled cen.live from the
		// ledger rows alone could not notice.
		entries := make([]RegistryEntry, 0, len(streamed))
		beats := make([]HeartbeatRow, 0, len(streamed))
		for index, row := range streamed {
			if row.SessionID == "" || index%3 == 0 {
				continue
			}
			entries = append(entries, RegistryEntry{SessionID: row.SessionID, Status: "busy"})
			if index%5 == 0 {
				beats = append(beats, HeartbeatRow{
					SessionID: row.SessionID,
					Live:      true,
					State:     "working",
				})
			}
		}
		Expect(entries).NotTo(BeEmpty())
		Expect(beats).NotTo(BeEmpty())

		home, err := os.MkdirTemp("", "census-join-")
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = os.RemoveAll(home) }()

		run := func(rows []LedgerIdentity) (workerModeCounts, int) {
			caps := NewSpawnCaps(
				&fixedIdentityLedger{identities: collapseLedgerRows(rows)},
				&staticHeartbeats{rows: beats},
				&staticRegistry{entries: entries},
				libtime.NewCurrentDateTime(),
				home,
				func(string) string { return "" },
			)
			inner := caps.(*spawnCaps)
			cen, err := inner.census(context.Background())
			Expect(err).NotTo(HaveOccurred())
			Expect(cen.ledgerOK).To(BeTrue(), "the ledger source must be in the join")
			Expect(cen.registryOK).To(BeTrue(), "the registry source must be in the join")
			Expect(cen.heartbeatOK).To(BeTrue(), "the heartbeat source must be in the join")
			counts, err := inner.countWorkersByMode(context.Background())
			Expect(err).NotTo(HaveOccurred())
			return counts, len(cen.live)
		}

		beforeCounts, beforeLive := run(legacy)
		afterCounts, afterLive := run(streamed)
		Expect(afterCounts).To(Equal(beforeCounts))
		Expect(afterLive).To(Equal(beforeLive))

		// Non-zero on both sides, or "unchanged" would be 0 == 0.
		Expect(beforeCounts.Managers+beforeCounts.total()).To(BeNumerically(">", 0))
		Expect(beforeLive).To(BeNumerically(">", 0))
		ginkgo.GinkgoWriter.Printf(
			"counts before=%+v after=%+v live=%d\n", beforeCounts, afterCounts, beforeLive,
		)
	})

	ginkgo.It("collapses duplicates last-wins and appends an empty-id row, from a body derived from the capture", func() {
		body, err := os.ReadFile(ledgerFixturePath)
		Expect(err).NotTo(HaveOccurred())
		var captured []LedgerIdentity
		Expect(json.Unmarshal(body, &captured)).To(Succeed())
		Expect(len(captured)).To(BeNumerically(">", 3))

		first := captured[0]
		first.Mode = "headless"
		second := captured[1]
		second.Mode = "interactive" // same session id as first, later — must win
		second.SessionID = first.SessionID
		third := captured[2]
		empty := LedgerIdentity{Role: RoleManager, Mode: "interactive"}

		derived, err := json.Marshal([]LedgerIdentity{first, second, third, empty})
		Expect(err).NotTo(HaveOccurred())

		got, err := readLedgerIdentities(
			context.Background(),
			&http.Client{Transport: &fixtureTransport{body: derived}},
			"http://127.0.0.1:18080",
			LedgerIdentityPath,
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(got).To(HaveLen(3))
		Expect(got[0].SessionID).To(Equal(first.SessionID))
		Expect(got[0].Mode).To(Equal("interactive"), "the later row for a session must win")
		Expect(got[1]).To(Equal(third))
		Expect(got[2].SessionID).To(BeEmpty())
		Expect(got[2].Role).To(Equal(RoleManager))

		var legacy []LedgerIdentity
		Expect(legacyReadJSONArray(
			context.Background(),
			&http.Client{Transport: &fixtureTransport{body: derived}},
			"http://127.0.0.1:18080",
			LedgerIdentityPath,
			&legacy,
		)).To(Succeed())
		Expect(got).To(Equal(collapseLedgerRows(legacy)))
	})

	ginkgo.It("rejects a body that is not an array rather than reporting an empty fleet", func() {
		_, err := readLedgerIdentities(
			context.Background(),
			&http.Client{Transport: &fixtureTransport{body: []byte(`{"rows":[]}`)}},
			"http://127.0.0.1:18080",
			LedgerIdentityPath,
		)
		Expect(err).To(HaveOccurred())
	})

	ginkgo.It("rejects a truncated body rather than returning a short list", func() {
		body, err := os.ReadFile(ledgerFixturePath)
		Expect(err).NotTo(HaveOccurred())
		truncated := body[:len(body)/2]
		_, err = readLedgerIdentities(
			context.Background(),
			&http.Client{Transport: &fixtureTransport{body: truncated}},
			"http://127.0.0.1:18080",
			LedgerIdentityPath,
		)
		Expect(err).To(HaveOccurred())
	})
})
