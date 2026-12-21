// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// maxActivityBatchSessions bounds one GET batch.
//
// GET ids ride in a URL, so this is a length ceiling as much as a sanity one.
// A board rendering 526 sessions cannot express that set as a query string at
// all — measured 2026-12-13: a 19 470-character URL, refused before it reached
// this handler. Such a caller uses the POST form below.
const maxActivityBatchSessions = 500

// maxActivityPostSessions bounds one POST batch.
//
// The body removes the URL-length limit, so the ceiling is only a guard against
// a runaway caller: it comfortably covers a board's whole session set (526
// measured) with room to grow.
const maxActivityPostSessions = 5000

// maxActivityPostBytes bounds the request body read, so a malformed or hostile
// caller cannot make this handler allocate without limit. 5 000 UUIDs are about
// 200 KB; 4 MB leaves an order of magnitude of headroom.
const maxActivityPostBytes = 4 << 20

// activityPostRequest is the body of POST /api/1.0/activity.
type activityPostRequest struct {
	Sessions []string `json:"sessions"`
	// IncludeResumeEvidence opts into the per-session resume evidence object on
	// each returned row. Absent or false keeps the response shape unchanged.
	IncludeResumeEvidence bool `json:"include_resume_evidence,omitempty"`
}

// activityBatchResponse is the body of GET /api/1.0/activity.
type activityBatchResponse struct {
	Activities []sessionActivity `json:"activities"`
}

// sessionActivity is one requested session's activity in a batched read.
//
// Every requested id gets a row, with a nil LastActivity when nothing is known,
// so a caller can tell "asked, nothing there" from "not answered".
type sessionActivity struct {
	SessionID    string     `json:"session_id"`
	LastActivity *time.Time `json:"last_activity"`
	// Resume is present only when the request opted into resume evidence.
	Resume *resumeEvidence `json:"resume,omitempty"`
}

// ActivityBatch serves the board's activity read for MANY sessions in one
// request: `GET /api/1.0/activity?session=<id>&session=<id>…`.
//
// It is the collection sibling of GET /api/1.0/sessions/{id}/activity, and it
// exists because that route answers for exactly one session: a board rendering N
// sessions issued N requests per refresh window. The batched route keeps the
// same definition of activity — the later of the transcript mtime and the
// registry file's mtime — so a caller moving here reads the same number.
//
// ⚠️ It is deliberately NOT an activity field on /api/1.0/liveness. That
// response is unbounded over the daemon's lifetime — every child it ever spawned,
// one not-live row each, measured at 1542 rows on 2026-12-12 and growing with
// uptime — so computing activity for every row would cost hundreds of registry
// resolutions and transcript stats per request to answer a question the caller
// never asked. This route computes activity only for the ids it is handed.
//
// A registry or transcript read failure is a 500, never a short list: a partial
// answer would read as "those sessions have no activity".
func ActivityBatch(extras SessionExtras) http.Handler {
	evidenceCache := newResumeEvidenceCache()
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		if extras.Registry == nil || extras.Transcripts == nil {
			writeError(resp, http.StatusServiceUnavailable,
				errors.Errorf(ctx, "activity route is not configured"))
			return
		}
		// Method first: an unsupported verb is a 405, while a served verb with a
		// malformed body is a 400. Folding both into one branch made a PUT read as
		// a bad request.
		if req.Method != http.MethodGet && req.Method != http.MethodPost {
			writeError(resp, http.StatusMethodNotAllowed,
				errors.Errorf(ctx, "method %q not allowed", req.Method))
			return
		}
		ids, limit, includeResumeEvidence, err := batchSessionIDs(ctx, req)
		if err != nil {
			writeError(resp, http.StatusBadRequest, err)
			return
		}
		if len(ids) == 0 {
			writeError(resp, http.StatusBadRequest,
				errors.Errorf(ctx, "at least one session id is required"))
			return
		}
		if len(ids) > limit {
			writeError(resp, http.StatusBadRequest,
				errors.Errorf(ctx, "%d sessions requested, at most %d allowed",
					len(ids), limit))
			return
		}

		var evidence map[string]resumeEvidence
		if includeResumeEvidence {
			evidence = gatherResumeEvidence(ctx, extras, ids, evidenceCache)
		}

		// One registry listing answers every id when the registry offers the
		// batched resolve; Resolve per id re-lists whenever the registry directory
		// mtime moved, which under a live fleet is almost every call.
		var resolutions map[string]pkg.RegistryResolution
		if resolver, ok := extras.Registry.(pkg.RegistryBatchResolver); ok {
			resolved, resolveErr := resolver.ResolveMany(ctx, ids)
			if resolveErr != nil {
				writeError(resp, http.StatusInternalServerError, resolveErr)
				return
			}
			resolutions = resolved
		}

		activities := make([]sessionActivity, 0, len(ids))
		for _, id := range ids {
			// Up to the batch limit of registry resolutions and transcript stats,
			// so a caller that has gone away must stop the walk rather than be
			// answered into a closed connection.
			if err := ctx.Err(); err != nil {
				writeError(resp, http.StatusRequestTimeout,
					errors.Wrapf(ctx, err, "activity batch cancelled after %d of %d sessions",
						len(activities), len(ids)))
				return
			}
			lastActivity, err := sessionLastActivity(ctx, extras, id, resolutions)
			if err != nil {
				writeError(resp, http.StatusInternalServerError, err)
				return
			}
			row := sessionActivity{
				SessionID:    id,
				LastActivity: lastActivity,
			}
			if includeResumeEvidence {
				ev := evidence[id]
				row.Resume = &ev
			}
			activities = append(activities, row)
		}
		// One line per batched request, and it is the only way to tell a batched
		// read from N per-session reads from outside this process: the daemon
		// keeps no request log and no request counter, so a caller that quietly
		// fell back to the per-session route would otherwise be invisible.
		log.Printf("[activity] batch: served %d session(s) in one request", len(activities))
		writeJSON(resp, http.StatusOK, activityBatchResponse{Activities: activities})
	})
}

// batchSessionIDs reads the requested ids for the method, the ceiling that
// method may use, and whether the caller opted into resume evidence.
//
// GET takes repeated `session=` parameters and keeps the lower ceiling, because
// its ids ride in a URL. POST takes the ids in a JSON body, where the URL length
// stops being the limit — a board rendering 526 sessions cannot express that set
// as a query string at all (measured: a 19 470-character URL, refused).
func batchSessionIDs(
	ctx context.Context,
	req *http.Request,
) ([]string, int, bool, error) {
	switch req.Method {
	case http.MethodGet:
		return requestedSessionIDs(req), maxActivityBatchSessions, false, nil
	case http.MethodPost:
		ids, includeResumeEvidence, err := postedSessionIDs(ctx, req)
		return ids, maxActivityPostSessions, includeResumeEvidence, err
	default:
		return nil, 0, false, errors.Errorf(ctx, "method %q not allowed", req.Method)
	}
}

// postedSessionIDs decodes the JSON body's id list, in request order, and the
// resume-evidence opt-in.
func postedSessionIDs(ctx context.Context, req *http.Request) ([]string, bool, error) {
	var body activityPostRequest
	if err := json.NewDecoder(io.LimitReader(req.Body, maxActivityPostBytes)).Decode(&body); err != nil {
		return nil, false, errors.Wrapf(ctx, err, "decode activity request body")
	}
	return dedupeIDs(body.Sessions), body.IncludeResumeEvidence, nil
}

// requestedSessionIDs returns the distinct, non-empty `session=` values in
// request order.
//
// Order is preserved so a caller can pair the answer with its own list, and
// duplicates collapse so a caller that repeats an id is charged for it once.
func requestedSessionIDs(req *http.Request) []string {
	return dedupeIDs(req.URL.Query()["session"])
}

// dedupeIDs drops empty ids and collapses duplicates, preserving order so a
// caller can pair the answer with its own list.
func dedupeIDs(raw []string) []string {
	ids := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, id := range raw {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

// sessionLastActivity resolves one session's activity: the later of its
// transcript mtime and its registry file's mtime.
//
// An id nothing can resolve yields nil rather than an error, because a batch
// answers for the whole set and an unknown id is an absence within it, not a
// failure of it. The per-session route 404s on the same input; a caller that
// needs that distinction asks for one session.
func sessionLastActivity(
	ctx context.Context,
	extras SessionExtras,
	id string,
	resolutions map[string]pkg.RegistryResolution,
) (*time.Time, error) {
	var cwd *string
	var location string
	var err error
	if resolutions != nil {
		// A batch resolution is present for every listed id; an absent id is
		// unlisted, matching Resolve's nil-cwd, empty-location answer.
		if resolution, ok := resolutions[id]; ok {
			cwd, location = resolution.Cwd, resolution.Location
		}
	} else {
		cwd, location, err = resolveRegistry(ctx, extras.Registry, id)
		if err != nil {
			return nil, err
		}
	}
	if cwd == nil && extras.Supervisor != nil {
		// A headless child this daemon spawned may not be in the harness
		// registry; its cwd comes from the child table, which is enough to
		// resolve the transcript path.
		if child, getErr := extras.Supervisor.Get(ctx, id); getErr == nil && child.Cwd != "" {
			cwd = &child.Cwd
		}
	}
	var mtime *time.Time
	if reader, ok := extras.Transcripts.(pkg.TranscriptMtimeReader); ok {
		mtime, err = reader.Mtime(ctx, id, cwd)
		if err != nil {
			return nil, err
		}
	}
	return latestTime(mtime, fileMtime(location)), nil
}
