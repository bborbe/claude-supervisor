// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
)

// RowStateBatchReader answers the actual session state of many rows in one call.
type RowStateBatchReader interface {
	ServeBatch(
		ctx context.Context, request pkg.RowStateBatchRequest,
	) (pkg.RowStateBatchResult, error)
}

// maxRowStatesBodyBytes bounds the POST body of the batch row-state route.
const maxRowStatesBodyBytes = 1 << 20

// RowStates serves POST /api/1.0/row-states: the actual session state of many
// rows in one call, in request order.
//
// POST only, loopback only. The request body is
// `{"rows":[{"vault","kind","name"},...]}`; a malformed body or row is a 400;
// a measurement failure is a 200 carrying `state: unknown` with a detail per
// row. The contract is docs/row-state-endpoint.md.
func RowStates(reader RowStateBatchReader) http.Handler {
	return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		if !pkg.LoopbackRequest(req) {
			resp.WriteHeader(http.StatusForbidden)
			return
		}
		if req.Method != http.MethodPost {
			resp.Header().Set("Allow", "POST")
			writeError(resp, http.StatusMethodNotAllowed,
				errors.Errorf(ctx, "method %q not allowed", req.Method))
			return
		}
		if reader == nil {
			writeError(resp, http.StatusServiceUnavailable,
				errors.Errorf(ctx, "row-states route is not configured"))
			return
		}
		req.Body = http.MaxBytesReader(resp, req.Body, maxRowStatesBodyBytes)
		var request pkg.RowStateBatchRequest
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			writeError(resp, http.StatusBadRequest,
				errors.Wrap(ctx, err, "decode row-states request"))
			return
		}
		result, err := reader.ServeBatch(ctx, request)
		if err != nil {
			if errors.Is(err, pkg.ErrInvalidRowStateRequest) {
				writeError(resp, http.StatusBadRequest, err)
				return
			}
			writeError(resp, http.StatusInternalServerError, err)
			return
		}
		writeJSON(resp, http.StatusOK, result)
	})
}
