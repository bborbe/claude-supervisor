// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

type fakeFlaggedStatesSource struct {
	snapshot  pkg.FlaggedStatesSnapshot
	ticked    bool
	abstained string
	tickedAt  time.Time
}

func (f fakeFlaggedStatesSource) FlaggedStates() (pkg.FlaggedStatesSnapshot, bool) {
	snapshot := f.snapshot
	if !f.tickedAt.IsZero() {
		snapshot.TickedAt = f.tickedAt
	}
	return snapshot, f.ticked
}

func (f fakeFlaggedStatesSource) FlaggedAbstention() string {
	return f.abstained
}

var _ = ginkgo.Describe("NewFlaggedStatesHandler", func() {
	serve := func(method, remote string, sources ...FlaggedStatesSource) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/1.0/flagged-states", nil)
		req.Host = "127.0.0.1:18090"
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		NewFlaggedStatesHandler(sources...).ServeHTTP(rec, req)
		return rec
	}
	const loopback = "127.0.0.1:12345"

	decode := func(rec *httptest.ResponseRecorder) map[string]any {
		var body map[string]any
		gomega.Expect(json.Unmarshal(rec.Body.Bytes(), &body)).To(gomega.Succeed())
		return body
	}

	ticked := func(family string, counts pkg.RowStateCounts, rows ...pkg.RowStateEntry) fakeFlaggedStatesSource {
		return fakeFlaggedStatesSource{ticked: true, snapshot: pkg.FlaggedStatesSnapshot{
			Family:   family,
			TickedAt: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
			Counts:   counts,
			Total:    counts.Total(),
			Rows:     rows,
		}}
	}

	ginkgo.It("answers 503 no-tick-yet before any family has ticked, never an all-zero body", func() {
		rec := serve(http.MethodGet, loopback,
			fakeFlaggedStatesSource{snapshot: pkg.FlaggedStatesSnapshot{Family: "private-personal"}},
		)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusServiceUnavailable))
		body := decode(rec)
		gomega.Expect(body).NotTo(gomega.HaveKey("families"))
		errBody, ok := body["error"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "error is an object")
		gomega.Expect(errBody["code"]).To(gomega.Equal("no-tick-yet"))
	})

	ginkgo.It("serves an abstaining fleet as 200 with its abstentions, never the no-tick-yet 503", func() {
		// A tick that abstained HAS run: it classified rows and withheld a count the
		// served set did not support. Collapsing it into `no-tick-yet` tells a reader
		// "nothing has run" about a fleet that is actively measuring — the same false
		// story the abstention exists to remove, one level up.
		abstainedAt := time.Date(2026, 12, 10, 8, 55, 34, 0, time.UTC)
		rec := serve(http.MethodGet, loopback,
			fakeFlaggedStatesSource{
				snapshot:  pkg.FlaggedStatesSnapshot{Family: "private-personal"},
				abstained: "no-read-since-start", tickedAt: abstainedAt,
			},
			fakeFlaggedStatesSource{
				snapshot:  pkg.FlaggedStatesSnapshot{Family: "seibert-brogrammers"},
				abstained: "no-read-since-start", tickedAt: abstainedAt,
			},
		)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusOK))
		body := decode(rec)
		gomega.Expect(body).NotTo(gomega.HaveKey("error"))
		families, ok := body["families"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "families is a list")
		gomega.Expect(families).To(gomega.HaveLen(2))
		for _, raw := range families {
			family, ok := raw.(map[string]any)
			gomega.Expect(ok).To(gomega.BeTrue())
			gomega.Expect(family["ticked"]).To(gomega.BeFalse())
			gomega.Expect(family["abstained"]).To(gomega.Equal("no-read-since-start"))
			// The abstention's own time, never the zero time: a zero reads as a
			// measurement taken in year 1.
			gomega.Expect(family["ticked_at"]).NotTo(gomega.Equal("0001-01-01T00:00:00Z"))
			for _, key := range []string{"counts", "total", "rows"} {
				gomega.Expect(family).NotTo(gomega.HaveKey(key), "an abstained family carries no %s", key)
			}
		}
	})

	ginkgo.It("serves one entry per family with its own counts, never a merged total", func() {
		rec := serve(http.MethodGet, loopback,
			ticked("private-personal", pkg.RowStateCounts{Running: 3, Broken: 2},
				pkg.RowStateEntry{Kind: "task", Key: "private-personal/task/a", State: pkg.RowStateBroken, Reason: "progress-stalled"}),
			ticked("seibert-brogrammers", pkg.RowStateCounts{Waiting: 4}),
		)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusOK))
		families, ok := decode(rec)["families"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "families is a list")
		gomega.Expect(families).To(gomega.HaveLen(2))

		first, ok := families[0].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(first["family"]).To(gomega.Equal("private-personal"))
		gomega.Expect(first["ticked"]).To(gomega.BeTrue())
		gomega.Expect(first["total"]).To(gomega.BeNumerically("==", 5))
		counts, ok := first["counts"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(counts["broken"]).To(gomega.BeNumerically("==", 2))
		rows, ok := first["rows"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(rows).To(gomega.HaveLen(1))
		// `kind` is additive: one session can serve a task and a goal, so `key` alone
		// does not identify a row. `key` keeps its meaning for existing consumers.
		row, ok := rows[0].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(row["kind"]).To(gomega.Equal("task"))
		gomega.Expect(row["key"]).To(gomega.Equal("private-personal/task/a"))

		second, ok := families[1].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(second["family"]).To(gomega.Equal("seibert-brogrammers"))
		gomega.Expect(second["total"]).To(gomega.BeNumerically("==", 4))
	})

	ginkgo.It("names a family that has not ticked yet, without counts, beside one that has", func() {
		rec := serve(http.MethodGet, loopback,
			ticked("private-personal", pkg.RowStateCounts{Broken: 1}),
			fakeFlaggedStatesSource{snapshot: pkg.FlaggedStatesSnapshot{Family: "seibert-brogrammers"}},
		)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusOK))
		families, ok := decode(rec)["families"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		pending, ok := families[1].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(pending["family"]).To(gomega.Equal("seibert-brogrammers"))
		gomega.Expect(pending["ticked"]).To(gomega.BeFalse())
		// The aggregate keys must be ABSENT, not zero: a `total: 0` a reader cannot
		// tell from a real zero is the defect this endpoint exists to prevent.
		gomega.Expect(pending).NotTo(gomega.HaveKey("total"))
		gomega.Expect(pending).NotTo(gomega.HaveKey("counts"))
		gomega.Expect(pending).NotTo(gomega.HaveKey("rows"))
		gomega.Expect(pending["abstained"]).To(gomega.Equal("no-tick-yet"))
	})

	ginkgo.It("serialises an abstained family with no aggregates and the abstention's own time", func() {
		// Asserted on the DECODED JSON, never on a struct: a zero-valued struct field
		// with `omitempty` still serialises, and that is the trap this spec catches.
		abstainedAt := time.Date(2026, 12, 9, 21, 16, 23, 0, time.UTC)
		rec := serve(http.MethodGet, loopback,
			ticked("private-personal", pkg.RowStateCounts{Broken: 1}),
			fakeFlaggedStatesSource{
				ticked:    false,
				abstained: "no-read-since-start",
				tickedAt:  abstainedAt,
				snapshot:  pkg.FlaggedStatesSnapshot{Family: "seibert-brogrammers"},
			},
		)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusOK))
		families, ok := decode(rec)["families"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		abstained, ok := families[1].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(abstained["family"]).To(gomega.Equal("seibert-brogrammers"))
		gomega.Expect(abstained["ticked"]).To(gomega.BeFalse())
		gomega.Expect(abstained["abstained"]).To(gomega.Equal("no-read-since-start"))
		gomega.Expect(abstained).NotTo(gomega.HaveKey("counts"))
		gomega.Expect(abstained).NotTo(gomega.HaveKey("total"))
		gomega.Expect(abstained).NotTo(gomega.HaveKey("rows"))
		gomega.Expect(abstained["ticked_at"]).To(gomega.Equal(abstainedAt.Format(time.RFC3339Nano)))
	})

	ginkgo.It("drives the real tick through the handler: a disk-seeded tick abstains", func() {
		// The one spec that proves the tick→handler seam, which a fake bypasses: a
		// real FlaggedTick is primed from a persisted row set, runs its first tick,
		// and the real handler serves it.
		dir := ginkgo.GinkgoT().TempDir()
		readAt := time.Now().Add(-time.Minute)
		body, err := json.Marshal(map[string]any{
			"version": pkg.FlaggedRowCacheVersion, "read_at": readAt, "rows": []any{},
		})
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(os.WriteFile(
			filepath.Join(dir, "flagged-rows-cache.json"), body, 0o600,
		)).To(gomega.Succeed())

		ctx, cancel := context.WithCancel(context.Background())
		tick := &pkg.FlaggedTick{
			CacheDir: dir,
			Home:     dir,
			Getenv:   func(string) string { return "" },
			OwnVault: pkg.DaemonVault{Name: "private-personal"},
			Source:   failingRowSource{},
			Logf:     func(string, ...any) {},
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = tick.Run(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()

		gomega.Eventually(tick.FlaggedAbstention, "5s", "10ms").
			Should(gomega.Equal("no-read-since-start"))

		// A second, genuinely ticked family keeps the whole response out of the 503
		// branch — the abstained family is rendered beside a measured one.
		rec := serve(http.MethodGet, loopback,
			ticked("seibert-brogrammers", pkg.RowStateCounts{Broken: 1}), tick)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusOK))
		families, ok := decode(rec)["families"].([]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(families).To(gomega.HaveLen(2))
		family, ok := families[1].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue())
		gomega.Expect(family["ticked"]).To(gomega.BeFalse())
		gomega.Expect(family["abstained"]).To(gomega.Equal("no-read-since-start"))
		gomega.Expect(family).NotTo(gomega.HaveKey("counts"))
		gomega.Expect(family).NotTo(gomega.HaveKey("total"))
		gomega.Expect(family).NotTo(gomega.HaveKey("rows"))
	})

	ginkgo.It("refuses a non-loopback caller before reading anything", func() {
		// The guard (pkg.LoopbackRequest) reads the Host header, the bound local
		// address and Origin — not RemoteAddr — so the request is made non-loopback
		// through the input the guard actually checks.
		req := httptest.NewRequest(http.MethodGet, "/api/1.0/flagged-states", nil)
		req.Host = "wrapper.example.com:18090"
		rec := httptest.NewRecorder()
		NewFlaggedStatesHandler(ticked("private-personal", pkg.RowStateCounts{Broken: 1})).
			ServeHTTP(rec, req)
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusForbidden))
		gomega.Expect(rec.Body.Len()).To(gomega.BeZero())
	})

	ginkgo.It("refuses a non-GET method", func() {
		rec := serve(http.MethodPost, loopback, ticked("private-personal", pkg.RowStateCounts{}))
		gomega.Expect(rec.Code).To(gomega.Equal(http.StatusMethodNotAllowed))
		gomega.Expect(rec.Header().Get("Allow")).To(gomega.Equal("GET"))
	})
})

// failingRowSource stands in for a vault-api that is down: the tick now reads at
// start, so a nil Source would panic, and a failed read keeps the family
// abstaining (no-read-since-start) as the spec expects.
type failingRowSource struct{}

func (failingRowSource) Rows(context.Context) ([]pkg.FlaggedRow, error) {
	return nil, errors.New("vault-api unreachable")
}
