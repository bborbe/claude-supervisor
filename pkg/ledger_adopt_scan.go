// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"unicode/utf8"

	"github.com/bborbe/errors"
)

// scanLedgerAdoptRows decodes the ledger array into the narrow adopt rows.
//
// It replaces encoding/json's Decoder for this read for the same reason the
// tick read did: the body is ~8.6 MB and ~90 % of it is the `result` payload
// this read never uses, so the decoder spends its time validating and copying
// strings the adopt decision does not read. The scanner skips unknown values
// without validating or copying them. The error discipline is the decoder's: a
// body that is not a complete JSON array is an error, never a short list.
func scanLedgerAdoptRows(ctx context.Context, body []byte) ([]LedgerAdoptRow, error) {
	i := skipJSONSpace(body, 0)
	if i >= len(body) || body[i] != '[' {
		return nil, errors.Errorf(ctx, "ledger did not answer an array")
	}
	rows := make([]LedgerAdoptRow, 0, ledgerAdoptPrealloc)
	i = skipJSONSpace(body, i+1)
	if i < len(body) && body[i] == ']' {
		return rows, nil
	}
	for {
		if i >= len(body) {
			return nil, errors.Errorf(ctx, "ledger array is truncated")
		}
		row, next, err := scanLedgerAdoptElement(ctx, body, i)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
		i = skipJSONSpace(body, next)
		if i >= len(body) {
			return nil, errors.Errorf(ctx, "ledger array is truncated")
		}
		if body[i] == ']' {
			return rows, nil
		}
		if body[i] != ',' {
			return nil, errors.Errorf(ctx, "ledger array has unexpected byte %q", body[i])
		}
		i = skipJSONSpace(body, i+1)
	}
}

// scanLedgerAdoptElement decodes one array element: an object, or a JSON null
// which encoding/json decodes into a zero row without error.
func scanLedgerAdoptElement(
	ctx context.Context,
	body []byte,
	i int,
) (LedgerAdoptRow, int, error) {
	if body[i] == 'n' {
		next, ok := skipJSONNull(body, i)
		if !ok {
			return LedgerAdoptRow{}, i, errors.Errorf(ctx, "ledger array element is not an object")
		}
		return LedgerAdoptRow{}, next, nil
	}
	if body[i] != '{' {
		return LedgerAdoptRow{}, i, errors.Errorf(ctx, "ledger array element is not an object")
	}
	return scanLedgerAdoptRow(ctx, body, i)
}

// scanLedgerAdoptRow decodes one ledger row object into the narrow adopt shape.
func scanLedgerAdoptRow(
	ctx context.Context,
	body []byte,
	start int,
) (LedgerAdoptRow, int, error) {
	var row LedgerAdoptRow
	i := skipJSONSpace(body, start+1)
	if i < len(body) && body[i] == '}' {
		return row, i + 1, nil
	}
	for {
		key, next, err := scanJSONKey(ctx, body, i)
		if err != nil {
			return row, start, err
		}
		i = skipJSONSpace(body, next)
		if i >= len(body) || body[i] != ':' {
			return row, start, errors.Errorf(ctx, "ledger row field %q has no value", key)
		}
		i = skipJSONSpace(body, i+1)
		i, err = applyLedgerAdoptField(ctx, body, i, key, &row)
		if err != nil {
			return row, start, err
		}
		i = skipJSONSpace(body, i)
		if i >= len(body) {
			return row, start, errors.Errorf(ctx, "ledger row is truncated")
		}
		if body[i] == '}' {
			return row, i + 1, nil
		}
		if body[i] != ',' {
			return row, start, errors.Errorf(ctx, "ledger row has unexpected byte %q", body[i])
		}
		i = skipJSONSpace(body, i+1)
	}
}

// applyLedgerAdoptField reads one row field: the adopt fields are decoded into
// row, every other field is skipped without validation or copying.
func applyLedgerAdoptField(
	ctx context.Context,
	body []byte,
	i int,
	key string,
	row *LedgerAdoptRow,
) (int, error) {
	if !isLedgerAdoptField(key) {
		return skipJSONValue(ctx, body, i)
	}
	if i < len(body) && body[i] == 'n' {
		next, ok := skipJSONNull(body, i)
		if !ok {
			return i, errors.Errorf(ctx, "ledger row field %q is not a string", key)
		}
		return next, nil
	}
	if i >= len(body) || body[i] != '"' {
		return i, errors.Errorf(ctx, "ledger row field %q is not a string", key)
	}
	raw, next, ok := scanJSONStringRaw(body, i)
	if !ok {
		return i, errors.Errorf(ctx, "ledger row field %q is unterminated", key)
	}
	if bytes.IndexByte(raw, '\\') >= 0 || !utf8.Valid(raw) {
		var decoded string
		if err := json.Unmarshal(body[i:next], &decoded); err != nil {
			return i, errors.Wrapf(ctx, err, "decode ledger row field %q failed", key)
		}
		assignLedgerAdoptField(row, key, decoded)
		return next, nil
	}
	assignLedgerAdoptField(row, key, string(raw))
	return next, nil
}

// isLedgerAdoptField reports whether key is one of the fields the adopt read
// decodes.
func isLedgerAdoptField(key string) bool {
	switch key {
	case "session_id", "agent_id", "label", "cwd", "spawned_at", "role",
		"spawner_session_id", "parent_session", "status", "mode":
		return true
	}
	return false
}

// assignLedgerAdoptField stores one decoded string field on row.
func assignLedgerAdoptField(row *LedgerAdoptRow, key, value string) {
	switch key {
	case "session_id":
		row.SessionID = value
	case "agent_id":
		row.AgentID = value
	case "label":
		row.Label = value
	case "cwd":
		row.Cwd = value
	case "spawned_at":
		row.SpawnedAt = value
	case "role":
		row.Role = value
	case "spawner_session_id":
		row.SpawnerSessionID = value
	case "parent_session":
		row.ParentSessionID = value
	case "status":
		row.Status = value
	case "mode":
		row.Mode = value
	}
}
