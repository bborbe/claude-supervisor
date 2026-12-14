// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/handler"
	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
	"github.com/bborbe/claude-supervisor/pkg/sweepgatetest"
)

// serveSweep runs one request through the handler and returns the recorder.
//
// The 200 path is not asserted here: it needs a real vault, and the rows it
// serves are covered directly by pkg/sweepgate's ClassifiedRows specs. What is
// asserted below is this handler's own logic — method, the required subject, and
// the error path.
func serveSweep(method, target string, cfg sweepgate.Config) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	handler.Sweep(cfg).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("Sweep", func() {
	It("answers 405 for a method other than GET", func() {
		rec := serveSweep(http.MethodPost, "/api/1.0/sweep?subject=S", sweepgate.Config{})

		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})

	// A missing subject is refused rather than defaulted: the gate is configured
	// per subject, and guessing one would silently answer about the wrong set.
	It("answers 400 when the subject is missing", func() {
		rec := serveSweep(http.MethodGet, "/api/1.0/sweep", sweepgate.Config{})

		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	// A traversal attempt is a bad request, refused before it reaches a path
	// join. Regression guard for the defect this route shipped with: the subject
	// went straight into filepath.Join(vault, "24 Goals", subject+".md"), which
	// reads files outside the vault.
	DescribeTable("answers 400 for a subject that would traverse a path",
		func(subject string) {
			rec := serveSweep(http.MethodGet, "/api/1.0/sweep?subject="+subject, sweepgate.Config{})

			Expect(rec.Code).To(Equal(http.StatusBadRequest))
		},
		Entry("parent reference", "../../../etc/passwd"),
		Entry("embedded parent reference", "foo/../../bar"),
		Entry("forward slash", "a/b"),
		Entry("backslash", `a\b`),
	)

	// The handler no longer runs Prepare — it serves the tick's cached rows. No
	// cache means the tick has not run for this subject yet, which is a
	// service-not-ready answer. NOT an empty 200: an empty list reads as
	// "nothing is tracked".
	It("answers 503 when the tick has not written the rows yet", func() {
		rec := serveSweep(http.MethodGet, "/api/1.0/sweep?subject=S", sweepgate.Config{
			StateDir: GinkgoT().TempDir(),
			Interval: time.Minute,
		})

		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
	})

	// A stale verdict presented as fresh is the mislabelling this task exists to
	// remove, so past the bound the answer carries the age instead of the rows.
	It("answers 503 with the age when the cached rows are past the bound", func() {
		dir := GinkgoT().TempDir()
		cfg := sweepgate.Config{StateDir: dir, Interval: time.Minute}
		cfg.Subject = "S"
		rowsPath, err := sweepgate.RowsPath(context.Background(), cfg, "S")
		Expect(err).To(BeNil())
		Expect(os.WriteFile(rowsPath, []byte("[]"), 0o600)).To(Succeed())
		// Age the cache well past 3 x 1m.
		old := time.Now().Add(-10 * time.Minute)
		Expect(os.Chtimes(rowsPath, old, old)).To(Succeed())

		rec := serveSweep(http.MethodGet, "/api/1.0/sweep?subject=S", cfg)

		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(rec.Body.String()).To(ContainSubstring("past the"))
	})

	It("serves the cached rows verbatim when they are fresh", func() {
		dir := GinkgoT().TempDir()
		cfg := sweepgate.Config{StateDir: dir, Interval: time.Minute}
		cfg.Subject = "S"
		rowsPath, err := sweepgate.RowsPath(context.Background(), cfg, "S")
		Expect(err).To(BeNil())
		const body = `[{"name":"A","bucket":"done"}]`
		Expect(os.WriteFile(rowsPath, []byte(body), 0o600)).To(Succeed())

		rec := serveSweep(http.MethodGet, "/api/1.0/sweep?subject=S", cfg)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(Equal(body))
	})

	// The live defect of 2026-12-11: every fresh row lived under vaults/<family>/
	// while a stale flat file shadowed it, so the route answered 503 with a
	// four-day-old age. SC1's probe.
	It("serves per-vault rows and names the family that served them", func() {
		dir := GinkgoT().TempDir()
		cfg := sweepgate.Config{StateDir: dir, Interval: time.Minute}
		cfg.Subject = "S"
		flat, err := sweepgate.RowsPath(context.Background(), cfg, "S")
		Expect(err).To(BeNil())
		Expect(os.MkdirAll(filepath.Dir(flat), 0o700)).To(Succeed())
		Expect(os.WriteFile(flat, []byte("[]"), 0o600)).To(Succeed())
		old := time.Now().Add(-96 * time.Hour)
		Expect(os.Chtimes(flat, old, old)).To(Succeed())
		perVault := filepath.Join(dir, "vaults", "private-personal")
		Expect(os.MkdirAll(perVault, 0o700)).To(Succeed())
		const body = `[{"name":"B","bucket":"open"}]`
		Expect(os.WriteFile(filepath.Join(perVault, "s.rows.json"), []byte(body), 0o600)).To(Succeed())

		rec := serveSweep(http.MethodGet, "/api/1.0/sweep?subject=S", cfg)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(Equal(body))
		Expect(rec.Header().Get("X-Sweep-Vault")).To(Equal("private-personal"))
	})

	// SC3: a slug two families both track must not cross-serve when the caller
	// names its family.
	It("serves the family named by ?vault= when both hold the slug", func() {
		dir := GinkgoT().TempDir()
		cfg := sweepgate.Config{StateDir: dir, Interval: time.Minute}
		cfg.Subject = "S"
		for family, body := range map[string]string{
			"private-personal":    `[{"name":"private","bucket":"open"}]`,
			"seibert-brogrammers": `[{"name":"seibert","bucket":"done"}]`,
		} {
			perVault := filepath.Join(dir, "vaults", family)
			Expect(os.MkdirAll(perVault, 0o700)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(perVault, "s.rows.json"), []byte(body), 0o600)).To(Succeed())
		}

		rec := serveSweep(http.MethodGet, "/api/1.0/sweep?subject=S&vault=seibert-brogrammers", cfg)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring("seibert"))
		Expect(rec.Header().Get("X-Sweep-Vault")).To(Equal("seibert-brogrammers"))
	})

	// SC2's second probe: the two 503 reasons stay distinguishable. An untracked
	// subject names the miss; a stale one names the age. A collapsed single
	// message fails this.
	It("names the miss, not the age, when no rows file exists at all", func() {
		rec := serveSweep(http.MethodGet, "/api/1.0/sweep?subject=S", sweepgate.Config{
			StateDir: GinkgoT().TempDir(),
			Interval: time.Minute,
		})

		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(rec.Body.String()).To(ContainSubstring("no rows file exists"))
		Expect(rec.Body.String()).NotTo(ContainSubstring("past the"))
	})

	It("answers 400 for a family name that would traverse a path", func() {
		rec := serveSweep(http.MethodGet, "/api/1.0/sweep?subject=S&vault=../x", sweepgate.Config{
			StateDir: GinkgoT().TempDir(),
			Interval: time.Minute,
		})

		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})
})

// serveSweepVerdict runs one request through the digest route.
func serveSweepVerdict(method, target string, cfg sweepgate.Config) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	handler.SweepVerdict(cfg).ServeHTTP(rec, req)
	return rec
}

// writeVerdictFixtures writes one subject's fresh rows file and its stored
// digest, the two artifacts the verdict route reads.
func writeVerdictFixtures(dir, subject, digest string) sweepgate.Config {
	ctx := context.Background()
	cfg := sweepgate.Config{StateDir: dir, Interval: time.Minute}
	cfg.Subject = subject
	rowsPath, err := sweepgate.RowsPath(ctx, cfg, subject)
	Expect(err).To(BeNil())
	Expect(os.WriteFile(rowsPath, []byte("[]"), 0o600)).To(Succeed())
	statePath, err := sweepgate.StatePath(ctx, cfg, subject)
	Expect(err).To(BeNil())
	Expect(sweepgate.SaveStored(ctx, statePath, sweepgate.State{
		Topic:  subject,
		Digest: digest,
	})).To(Succeed())
	return cfg
}

var _ = Describe("SweepVerdict", func() {
	It("answers 405 for a method other than GET", func() {
		rec := serveSweepVerdict(http.MethodPost, "/api/1.0/sweep/verdict?subject=S", sweepgate.Config{})

		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})

	It("answers 400 when the subject is missing", func() {
		rec := serveSweepVerdict(http.MethodGet, "/api/1.0/sweep/verdict", sweepgate.Config{})

		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	It("answers 400 for a subject that would traverse a path", func() {
		rec := serveSweepVerdict(
			http.MethodGet,
			"/api/1.0/sweep/verdict?subject=../../../etc/passwd",
			sweepgate.Config{StateDir: GinkgoT().TempDir(), Interval: time.Minute},
		)

		Expect(rec.Code).To(Equal(http.StatusBadRequest))
	})

	// The route exists to answer "did the digest move", so the value it serves
	// must be the tick's own — the same string `--sweep-gate-mode tick` compares
	// to decide exit 10. Serving anything else would let a consumer suppress a
	// change the gate itself reports.
	It("serves the stored digest and when the tick recorded it", func() {
		cfg := writeVerdictFixtures(GinkgoT().TempDir(), "S", "digest-abc")

		rec := serveSweepVerdict(http.MethodGet, "/api/1.0/sweep/verdict?subject=S", cfg)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(ContainSubstring(`"digest":"digest-abc"`))
		Expect(rec.Body.String()).To(ContainSubstring(`"recorded_at":`))
	})

	// Rows and state must resolve in the SAME family: resolved independently, each
	// picks its own newest file, and the answer pairs one vault's classification
	// with another vault's digest — a verdict about neither. Here the rows are
	// fresh in family A and the only state sits in family B, so the correct answer
	// is a refusal, never B's digest.
	It("never pairs one family's rows with another family's digest", func() {
		dir := GinkgoT().TempDir()
		cfg := sweepgate.Config{StateDir: dir, Interval: time.Minute}
		cfg.Subject = "S"
		ctx := context.Background()
		rowsDir := filepath.Join(dir, "vaults", "private-personal")
		Expect(os.MkdirAll(rowsDir, 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(rowsDir, "s.rows.json"), []byte("[]"), 0o600)).To(Succeed())
		stateDir := filepath.Join(dir, "vaults", "seibert-brogrammers")
		Expect(os.MkdirAll(stateDir, 0o700)).To(Succeed())
		Expect(sweepgate.SaveStored(ctx, filepath.Join(stateDir, "s.json"), sweepgate.State{
			Topic:  "S",
			Digest: "digest-from-b",
		})).To(Succeed())

		rec := serveSweepVerdict(http.MethodGet, "/api/1.0/sweep/verdict?subject=S", cfg)

		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(rec.Body.String()).NotTo(ContainSubstring("digest-from-b"))
	})

	// A stale verdict served as current is the mislabelling the rows route
	// already refuses; this route must not reintroduce it.
	It("answers 503 when the cached rows are past the bound", func() {
		dir := GinkgoT().TempDir()
		cfg := writeVerdictFixtures(dir, "S", "digest-abc")
		rowsPath, err := sweepgate.RowsPath(context.Background(), cfg, "S")
		Expect(err).To(BeNil())
		old := time.Now().Add(-10 * time.Minute)
		Expect(os.Chtimes(rowsPath, old, old)).To(Succeed())

		rec := serveSweepVerdict(http.MethodGet, "/api/1.0/sweep/verdict?subject=S", cfg)

		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(rec.Body.String()).To(ContainSubstring("past the"))
	})

	// An unreadable state is a FAILED verdict, never an unchanged one: a
	// consumer told "same digest" would suppress the change-wake the gate
	// reports for the same subject.
	It("answers 503 rather than a digest when the state file is unreadable", func() {
		dir := GinkgoT().TempDir()
		cfg := writeVerdictFixtures(dir, "S", "digest-abc")
		statePath, err := sweepgate.StatePath(context.Background(), cfg, "S")
		Expect(err).To(BeNil())
		Expect(os.WriteFile(statePath, []byte("not json"), 0o600)).To(Succeed())

		rec := serveSweepVerdict(http.MethodGet, "/api/1.0/sweep/verdict?subject=S", cfg)

		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
	})
})

// serveSweepSubjects runs one request through the enumeration handler.
func serveSweepSubjects(method string, cfg sweepgate.Config) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/1.0/sweep/subjects", nil)
	rec := httptest.NewRecorder()
	handler.SweepSubjects(cfg).ServeHTTP(rec, req)
	return rec
}

var _ = Describe("SweepSubjects", func() {
	It("answers 405 for a method other than GET", func() {
		rec := serveSweepSubjects(http.MethodPost, sweepgate.Config{Subjects: []string{"S"}})
		Expect(rec.Code).To(Equal(http.StatusMethodNotAllowed))
	})

	It("serves the configured subjects in order", func() {
		rec := serveSweepSubjects(http.MethodGet, sweepgate.Config{Subjects: []string{"Deploy", "Fleet"}})
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Header().Get("Content-Type")).To(Equal("application/json"))
		Expect(rec.Body.String()).To(Equal(`{"subjects":["Deploy","Fleet"]}`))
	})

	It("answers an empty list, not an error, when nothing is configured", func() {
		// Empty means the tick is disabled — a real answer, so a consumer can tell
		// "no subjects" from "could not ask".
		rec := serveSweepSubjects(http.MethodGet, sweepgate.Config{})
		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(Equal(`{"subjects":[]}`))
	})

	It("lists an armed goal after the configured subjects", func() {
		// The list must name what a pass covers: an armed goal that no flag
		// configures is ticked, so a consumer has to be able to ask about it.
		dir := GinkgoT().TempDir()
		cfg := sweepgatetest.WithDiskSources(sweepgate.Config{
			Vault:            "../../testdata/sweepgate/vault",
			Subjects:         []string{"Parity Topic"},
			Armed:            true,
			StateDir:         dir,
			WorkerManagerDir: dir + "/worker-manager",
			RegistryDir:      dir + "/sessions",
		})
		const session = "11111111-1111-4111-8111-111111111111"
		Expect(os.MkdirAll(cfg.WorkerManagerDir, 0o700)).To(Succeed())
		Expect(os.MkdirAll(cfg.RegistryDir, 0o700)).To(Succeed())
		Expect(os.WriteFile(cfg.RegistryDir+"/live.json",
			fmt.Appendf(nil, `{"sessionId":%q,"pid":%d}`, session, os.Getpid()), 0o600)).To(Succeed())
		Expect(os.WriteFile(cfg.WorkerManagerDir+"/"+session+".json",
			[]byte(`{"subject":"Parity Goal","branch":"goal","vault":"vault"}`), 0o600)).To(Succeed())
		Expect(os.WriteFile(dir+"/goal--parity-goal.session", []byte(session), 0o600)).To(Succeed())

		rec := serveSweepSubjects(http.MethodGet, cfg)

		Expect(rec.Code).To(Equal(http.StatusOK))
		Expect(rec.Body.String()).To(Equal(`{"subjects":["Parity Topic","Parity Goal"]}`))
	})
})
