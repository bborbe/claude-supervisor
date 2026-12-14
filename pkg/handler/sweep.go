// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// staleRowsFactor bounds how old the cached rows may be, as a multiple of the
// tick interval.
//
// Three intervals tolerates two missed ticks before the endpoint refuses: one
// missed tick is ordinary, two is a hiccup, three means the gate has stopped and
// the rows no longer describe the fleet. Past the bound the answer is 503 WITH
// THE AGE, never the stale rows — a stale verdict presented as fresh is the
// mislabelling this whole task exists to remove.
const staleRowsFactor = 3

// Sweep serves the sweep gate's classified rows for one subject.
//
// GET only, with the subject as `?subject=<name>`. It answers DATA, not the
// rendered frame: before this the only way to read a bucket out of the gate was
// to render the table and parse it, so no consumer did — and the fleet round kept
// re-deriving the classification from the same inputs, which is the defect this
// route removes.
//
// The rows come from `sweepgate.ClassifiedRows`, which classifies through the
// same `Bucket` function the frame uses, so a consumer here and an operator
// reading the rendered table cannot disagree about a row.
//
// A missing subject is a 400 rather than a default: the gate is configured per
// subject, and guessing one would silently answer about the wrong tracked set.
func Sweep(base sweepgate.Config) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		if req.Method != http.MethodGet {
			writeError(resp, http.StatusMethodNotAllowed,
				errors.Errorf(ctx, "method %q not allowed", req.Method))
			return
		}
		subject := req.URL.Query().Get("subject")
		if subject == "" {
			writeError(resp, http.StatusBadRequest,
				errors.Errorf(ctx, "query parameter %q is required", "subject"))
			return
		}
		// Refuse a traversal at the BOUNDARY, before it reaches a path join. The
		// gate also refuses it internally, but a client sending `../../x` is
		// making a bad request, not triggering a server fault — and answering 400
		// here keeps the reason legible instead of surfacing as a 500.
		if err := sweepgate.RefuseUnsafeSubject(ctx, subject); err != nil {
			writeError(resp, http.StatusBadRequest, err)
			return
		}
		// Resolve defaults HERE rather than trusting the caller's config: the
		// clock is one of them, and Prepare dereferences it. A config that skipped
		// WithDefaults (the flag builder returns its unresolved value when that
		// step fails) would otherwise panic this handler instead of answering.
		cfg, err := base.WithDefaults(ctx)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		cfg.Subject = subject
		// An optional `?vault=<family>` scopes the read to one family's output
		// directory. Without it the newest candidate wins
		// (sweepgate.RowsPathForRead), which is deterministic but can serve another
		// family's copy of a slug two vaults both track; naming the family is how a
		// caller that cares pins it.
		if family := req.URL.Query().Get("vault"); family != "" {
			cfg, err = sweepgate.WithFamilyOutput(ctx, cfg, family)
			if err != nil {
				writeError(resp, http.StatusBadRequest, err)
				return
			}
		}
		// Serve the TICK'S CACHED ROWS rather than re-running Prepare. That scan
		// is minutes (measured 3m12s across three roots), so a per-request scan
		// timed out before answering — and a round that times out falls back to
		// re-deriving the classification, the defect this endpoint exists to
		// remove. The tick writes these rows on every tick.
		rowsPath, err := sweepgate.RowsPathForRead(ctx, cfg, subject)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		// gosec's taint analysis cannot see through RowsPath -> Slug, which
		// refuses `..` and separators before any join; the subject was also
		// checked at the boundary above. Two independent refusals, one path.
		info, err := os.Stat(rowsPath) //nolint:gosec // subject validated by RefuseUnsafeSubject + Slug
		if err != nil {
			// Nothing has ever written this subject: not "stale", which the branch
			// below answers with its age. The two are different diagnoses — no gate
			// covers the subject versus a gate that stopped — and collapsing them
			// into one message leaves a reader unable to tell which it has.
			writeError(resp, http.StatusServiceUnavailable,
				errors.Errorf(ctx,
					"no rows file exists for subject %q under %s or %s/*/ — no gate covers it, or its tick has never run",
					subject, cfg.StateDir, filepath.Join(cfg.StateDir, "vaults")))
			return
		}
		limit := time.Duration(staleRowsFactor) * cfg.Interval
		if age := cfg.Now.Now().Time().Sub(info.ModTime()); age > limit {
			// A stale verdict is the mislabelling this whole task removes, so it is
			// refused WITH its age rather than served as though it were fresh.
			writeError(resp, http.StatusServiceUnavailable,
				errors.Errorf(ctx, "cached rows for %q are %s old, past the %s bound (newest file: %s)",
					subject, age.Round(time.Second), limit, rowsPath))
			return
		}
		data, err := os.ReadFile(rowsPath) //nolint:gosec // path is derived from a validated subject
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		resp.Header().Set("Content-Type", "application/json")
		// Name the family that served this answer. The newest-wins rule is
		// deterministic, but a caller that did not pin `?vault=` must not have to
		// infer the winner from a path it never sees.
		if family := sweepgate.FamilyFromPath(cfg, rowsPath); family != "" {
			resp.Header().Set("X-Sweep-Vault", family)
		}
		resp.WriteHeader(http.StatusOK)
		if _, err := resp.Write(data); err != nil { //nolint:gosec // served as application/json, not HTML
			_ = err // the client went away; nothing useful to do with it
		}
	})
}

// SweepSubjects serves the subjects the gate ticks: the configured list, then
// every subject a live manager has armed when the config enables that.
//
// The per-subject route answers one tracked set at a time, and a consumer that
// wants the whole fleet has no way to learn which sets exist — so it either
// guesses names or falls back to deriving the classification itself, which is
// the defect the per-subject route removes. This is that enumeration.
//
// It answers the set a pass COVERS, not the subjects that happen to have fresh
// rows. A consumer needs to know what to ask about; whether each one has a
// usable cache is the per-subject route's answer to give, and conflating the
// two would make a subject whose tick is late look unconfigured.
//
// The armed half is read per request through sweepgate.TickSubjects, the same
// enumeration a pass uses, so the list cannot name a set the tick does not
// cover. A subject armed since the last pass is listed before its first rows
// exist; the per-subject route answers that with its own "no cached rows".
//
// An empty list is a real answer: nothing is configured and nothing is armed,
// so a pass ticks nothing (startSweepGate announces the configured half). It is a 200 because
// the question was answered, not refused.
func SweepSubjects(base sweepgate.Config) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			writeError(resp, http.StatusMethodNotAllowed,
				errors.Errorf(req.Context(), "method %q not allowed", req.Method))
			return
		}
		subjects, _ := sweepgate.TickSubjects(req.Context(), base)
		if subjects == nil {
			subjects = []string{}
		}
		body, err := json.Marshal(struct {
			Subjects []string `json:"subjects"`
		}{Subjects: subjects})
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		resp.Header().Set("Content-Type", "application/json")
		resp.WriteHeader(http.StatusOK)
		if _, err := resp.Write(body); err != nil { //nolint:gosec // served as application/json, not HTML
			_ = err // the client went away; nothing useful to do with it
		}
	})
}

// SweepVerdict serves one subject's CURRENT digest and the time the daemon last
// recorded it, so a consumer can tell whether the digest moved since it last
// looked without running a tick of its own.
//
// The rows route answers what the classification says NOW; this one answers
// whether it says something NEW. A consumer that only had the rows would have to
// diff them itself and would miss a change that reverted between two reads, so
// the digest is served as the gate's own change key rather than reconstructed.
//
// The digest comes from the tick's state file — the same value `--sweep-gate-mode
// tick` compares to decide exit 10 — so the two paths cannot disagree about what
// "changed" means. Freshness is bounded exactly as the rows route bounds it: a
// stale verdict served as current is the mislabelling this endpoint must not
// repeat.
func SweepVerdict(base sweepgate.Config) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		if req.Method != http.MethodGet {
			writeError(resp, http.StatusMethodNotAllowed,
				errors.Errorf(ctx, "method %q not allowed", req.Method))
			return
		}
		subject := req.URL.Query().Get("subject")
		if subject == "" {
			writeError(resp, http.StatusBadRequest,
				errors.Errorf(ctx, "query parameter %q is required", "subject"))
			return
		}
		if err := sweepgate.RefuseUnsafeSubject(ctx, subject); err != nil {
			writeError(resp, http.StatusBadRequest, err)
			return
		}
		cfg, err := base.WithDefaults(ctx)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		cfg.Subject = subject
		// An optional `?vault=<family>` scopes the read to one family's output
		// directory. Without it the newest candidate wins
		// (sweepgate.RowsPathForRead), which is deterministic but can serve another
		// family's copy of a slug two vaults both track; naming the family is how a
		// caller that cares pins it.
		if family := req.URL.Query().Get("vault"); family != "" {
			cfg, err = sweepgate.WithFamilyOutput(ctx, cfg, family)
			if err != nil {
				writeError(resp, http.StatusBadRequest, err)
				return
			}
		}
		// The rows file is the freshness clock: the tick writes it on every tick,
		// so its mtime says when this subject was last classified.
		rowsPath, err := sweepgate.RowsPathForRead(ctx, cfg, subject)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		info, err := os.Stat(rowsPath) //nolint:gosec // subject validated by RefuseUnsafeSubject + Slug
		if err != nil {
			// Same two diagnoses as the rows route: nothing has ever written this
			// subject is not the same answer as a writer that stopped.
			writeError(resp, http.StatusServiceUnavailable,
				errors.Errorf(ctx,
					"no rows file exists for subject %q under %s or %s/*/ — no gate covers it, or its tick has never run",
					subject, cfg.StateDir, filepath.Join(cfg.StateDir, "vaults")))
			return
		}
		limit := time.Duration(staleRowsFactor) * cfg.Interval
		recordedAt := info.ModTime()
		if age := cfg.Now.Now().Time().Sub(recordedAt); age > limit {
			writeError(resp, http.StatusServiceUnavailable,
				errors.Errorf(ctx, "cached rows for %q are %s old, past the %s bound (newest file: %s)",
					subject, age.Round(time.Second), limit, rowsPath))
			return
		}
		// ⚠️ StatePathForRead, never StatePath: a consolidated daemon writes each
		// gate's state under its own `<StateDir>/vaults/<vault>` root, and this
		// route is built from the flags alone, so the primary path alone answers
		// 503 for every subject on the live fleet.
		//
		// ⚠️ Scope the state read to the family the ROWS came from. Resolving the
		// two independently lets the rows land on one family and the state on
		// another — each picks its own newest file — and the answer then pairs one
		// vault's classification with another vault's digest. That is a verdict
		// about neither.
		if family := sweepgate.FamilyFromPath(cfg, rowsPath); family != "" {
			scoped, scopeErr := sweepgate.WithFamilyOutput(ctx, cfg, family)
			if scopeErr != nil {
				writeError(resp, http.StatusInternalServerError, scopeErr)
				return
			}
			cfg = scoped
		}
		statePath, err := sweepgate.StatePathForRead(ctx, cfg, subject)
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		digest, failReason, _ := sweepgate.LoadStored(ctx, statePath)
		// ⚠️ An unreadable state is a FAILED verdict, not an unchanged one: a
		// consumer told "same digest" would suppress the change the gate itself
		// reports as a change-wake.
		if failReason != "" {
			writeError(resp, http.StatusServiceUnavailable,
				errors.Errorf(ctx, "stored digest for %q is unusable: %s", subject, failReason))
			return
		}
		// ⚠️ The state's OWN recorded_at, never the rows mtime: the rows file is
		// written earlier in the tick, so a failed state save would stamp an old
		// digest with a fresh time — a stale verdict presented as current, which is
		// the mislabelling this route must not repeat. The mtime is the fallback
		// only for a state that predates the field.
		state, _ := sweepgate.LoadState(ctx, statePath)
		recorded := recordedAt.UTC().Format(time.RFC3339)
		if state.RecordedAt != "" {
			recorded = state.RecordedAt
		}
		body, err := json.Marshal(struct {
			Subject    string `json:"subject"`
			Digest     string `json:"digest"`
			RecordedAt string `json:"recorded_at"`
		}{
			Subject:    subject,
			Digest:     digest,
			RecordedAt: recorded,
		})
		if err != nil {
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		resp.Header().Set("Content-Type", "application/json")
		resp.WriteHeader(http.StatusOK)
		if _, err := resp.Write(body); err != nil { //nolint:gosec // served as application/json, not HTML
			_ = err // the client went away; nothing useful to do with it
		}
	})
}
