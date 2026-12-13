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

var _ = ginkgo.Describe("the streaming identity decode", func() {
	ginkgo.It("decodes the captured live body to the same rows as the merge-base decoder", func() {
		body, err := os.ReadFile(ledgerFixturePath)
		Expect(err).NotTo(HaveOccurred())
		Expect(len(body)).To(BeNumerically(">", 0))

		var want []LedgerIdentity
		legacyTransport := &fixtureTransport{body: body}
		Expect(legacyReadJSONArray(
			context.Background(),
			&http.Client{Transport: legacyTransport},
			"http://127.0.0.1:18080",
			LedgerIdentityPath,
			&want,
		)).To(Succeed())

		got, err := readLedgerIdentities(
			context.Background(),
			&http.Client{Transport: &fixtureTransport{body: body}},
			"http://127.0.0.1:18080",
			LedgerIdentityPath,
		)
		Expect(err).NotTo(HaveOccurred())

		// The shipped read collapses before returning, and the merge-base one was
		// collapsed by its caller, so both sides are compared collapsed.
		Expect(got).To(Equal(collapseLedgerRows(want)))

		// A non-zero comparison: an empty body on both sides would also be equal.
		Expect(got).NotTo(BeEmpty())
		Expect(len(got)).To(Equal(len(collapseLedgerRows(want))))
		ginkgo.GinkgoWriter.Printf("rows decoded: %d (captured body %d bytes)\n", len(got), len(body))
	})

	ginkgo.It("leaves the census's admitted and denied counts unchanged", func() {
		body, err := os.ReadFile(ledgerFixturePath)
		Expect(err).NotTo(HaveOccurred())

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

		// Every session is live, so the count walks the whole ledger rather than
		// short-circuiting on sessions the registry does not list.
		entries := make([]RegistryEntry, 0, len(streamed))
		for _, row := range streamed {
			if row.SessionID != "" {
				entries = append(entries, RegistryEntry{SessionID: row.SessionID, Status: "busy"})
			}
		}
		Expect(entries).NotTo(BeEmpty())

		counts := func(rows []LedgerIdentity) workerModeCounts {
			cen := liveCensus{live: map[string]struct{}{}}
			for _, entry := range entries {
				cen.live[entry.SessionID] = struct{}{}
			}
			cen.ledgerOK = true
			cen.rows = collapseLedgerRows(rows)
			var out workerModeCounts
			for _, row := range cen.rows {
				if row.SessionID == "" {
					continue
				}
				if _, ok := cen.live[row.SessionID]; !ok {
					continue
				}
				if row.Role == RoleManager {
					out.Managers++
					continue
				}
				out.addMode(row.Mode)
			}
			return out
		}

		before := counts(legacy)
		after := counts(streamed)
		Expect(after).To(Equal(before))
		// Non-zero on both sides, or "unchanged" would be 0 == 0.
		Expect(before.Managers + before.total()).To(BeNumerically(">", 0))
		ginkgo.GinkgoWriter.Printf("counts before=%+v after=%+v\n", before, after)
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
