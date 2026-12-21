// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"unicode/utf8"

	"github.com/bborbe/errors"
)

// ledgerTickBodies reuses the response buffer across ticks.
//
// The ledger body is ~8.6 MB (measured 2026-12-21: 1 993 rows, 7.8 MB of it
// `result` payloads the tick never reads). A fresh buffer per tick would be
// allocated, zeroed and handed to the GC every minute. A sync.Pool was tried
// first and dropped its buffer after a couple of GCs — the tick runs once a
// minute, far longer than that — so every tick regrew and zeroed the body
// again (measured 2026-12-21 on the 300 s profile of v0.577.1:
// bytes.Buffer.ReadFrom → grow 0.03 s of the 0.06 s ledgerRows). A one-slot
// free list keeps the buffer alive between ticks.
var ledgerTickBodies struct {
	sync.Mutex
	free []*bytes.Buffer
}

// ledgerTickBodiesKeep bounds the retained buffer's capacity; a larger body is
// read into a fresh buffer and that buffer is not kept.
const ledgerTickBodiesKeep = 16 << 20

// takeLedgerTickBody returns the retained buffer, or a fresh one when the slot
// is empty or another read holds it.
func takeLedgerTickBody() *bytes.Buffer {
	ledgerTickBodies.Lock()
	defer ledgerTickBodies.Unlock()
	if n := len(ledgerTickBodies.free); n > 0 {
		buf := ledgerTickBodies.free[n-1]
		ledgerTickBodies.free = ledgerTickBodies.free[:n-1]
		buf.Reset()
		return buf
	}
	return &bytes.Buffer{}
}

// putLedgerTickBody returns a buffer to the one-slot free list when it fits.
func putLedgerTickBody(buf *bytes.Buffer) {
	buf.Reset()
	if buf.Cap() > ledgerTickBodiesKeep {
		return
	}
	ledgerTickBodies.Lock()
	defer ledgerTickBodies.Unlock()
	if len(ledgerTickBodies.free) == 0 {
		ledgerTickBodies.free = append(ledgerTickBodies.free, buf)
	}
}

// scanLedgerTickRows decodes the ledger array into the narrow tick rows.
//
// It replaces encoding/json's Decoder for this read because the decoder spends
// its time scanning the 7.8 MB of `result` strings the tick never reads:
// measured 2026-12-21 on the live 8.6 MB body, 19-36 ms per decode against 5-8
// ms for this scanner, which skips unknown values without validating or copying
// their contents. The error discipline is the decoder's: a body that is not a
// complete JSON array is an error, never a short list.
func scanLedgerTickRows(ctx context.Context, body []byte) ([]LedgerRow, error) {
	i := skipJSONSpace(body, 0)
	if i >= len(body) || body[i] != '[' {
		return nil, errors.Errorf(ctx, "ledger did not answer an array")
	}
	rows := make([]LedgerRow, 0, ledgerTickPrealloc)
	i = skipJSONSpace(body, i+1)
	if i < len(body) && body[i] == ']' {
		return rows, nil
	}
	for {
		if i >= len(body) {
			return nil, errors.Errorf(ctx, "ledger array is truncated")
		}
		row, next, err := scanLedgerTickElement(ctx, body, i)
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

// scanLedgerTickElement decodes one array element: an object, or a JSON null
// which encoding/json decodes into a zero row without error.
func scanLedgerTickElement(ctx context.Context, body []byte, i int) (LedgerRow, int, error) {
	if body[i] == 'n' {
		next, ok := skipJSONNull(body, i)
		if !ok {
			return LedgerRow{}, i, errors.Errorf(ctx, "ledger array element is not an object")
		}
		return LedgerRow{}, next, nil
	}
	if body[i] != '{' {
		return LedgerRow{}, i, errors.Errorf(ctx, "ledger array element is not an object")
	}
	return scanLedgerTickRow(ctx, body, i)
}

// scanLedgerTickRow decodes one ledger row object into the narrow tick shape.
func scanLedgerTickRow(ctx context.Context, body []byte, start int) (LedgerRow, int, error) {
	var row LedgerRow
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
		i, err = applyLedgerTickField(ctx, body, i, key, &row)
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

// applyLedgerTickField reads one row field: the five the tick uses are decoded
// into row, every other field is skipped without validation or copying.
func applyLedgerTickField(
	ctx context.Context,
	body []byte,
	i int,
	key string,
	row *LedgerRow,
) (int, error) {
	if !isLedgerTickField(key) {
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
		assignLedgerTickField(row, key, decoded)
		return next, nil
	}
	assignLedgerTickField(row, key, string(raw))
	return next, nil
}

// isLedgerTickField reports whether key is one of the fields the tick reads.
func isLedgerTickField(key string) bool {
	switch key {
	case "session_id", "label", "status", "spawned_at", "ended_at":
		return true
	}
	return false
}

// assignLedgerTickField writes one decoded field into row.
func assignLedgerTickField(row *LedgerRow, key, value string) {
	switch key {
	case "session_id":
		row.SessionID = value
	case "label":
		row.Label = value
	case "status":
		row.Status = value
	case "spawned_at":
		row.SpawnedAt = value
	case "ended_at":
		v := value
		row.EndedAt = &v
	}
}

// scanJSONKey scans one object key string.
func scanJSONKey(ctx context.Context, body []byte, i int) (string, int, error) {
	if i >= len(body) || body[i] != '"' {
		return "", i, errors.Errorf(ctx, "ledger row key is not a string")
	}
	raw, next, ok := scanJSONStringRaw(body, i)
	if !ok {
		return "", i, errors.Errorf(ctx, "ledger row key is unterminated")
	}
	if bytes.IndexByte(raw, '\\') < 0 && utf8.Valid(raw) {
		return string(raw), next, nil
	}
	var key string
	if err := json.Unmarshal(body[i:next], &key); err != nil {
		return "", i, errors.Wrap(ctx, err, "decode ledger row key failed")
	}
	return key, next, nil
}

// skipJSONValue skips one JSON value without validating or copying it.
func skipJSONValue(ctx context.Context, body []byte, i int) (int, error) {
	if i >= len(body) {
		return i, errors.Errorf(ctx, "ledger row value is truncated")
	}
	switch body[i] {
	case '"':
		_, next, ok := scanJSONStringRaw(body, i)
		if !ok {
			return i, errors.Errorf(ctx, "ledger row has an unterminated string")
		}
		return next, nil
	case '{', '[':
		return skipJSONContainer(ctx, body, i)
	default:
		return skipJSONLiteral(ctx, body, i)
	}
}

// skipJSONContainer skips one nested object or array, skipping strings so a
// brace inside a string cannot close it and matching each opener against its
// own closer.
func skipJSONContainer(ctx context.Context, body []byte, i int) (int, error) {
	var backing [32]byte
	closers := backing[:0]
	for i < len(body) {
		switch body[i] {
		case '"':
			_, next, ok := scanJSONStringRaw(body, i)
			if !ok {
				return i, errors.Errorf(ctx, "ledger row has an unterminated string")
			}
			i = next
		case '{':
			closers = append(closers, '}')
			i++
		case '[':
			closers = append(closers, ']')
			i++
		case '}', ']':
			if len(closers) == 0 || body[i] != closers[len(closers)-1] {
				return i, errors.Errorf(ctx, "ledger row has an unmatched %q", body[i])
			}
			closers = closers[:len(closers)-1]
			i++
			if len(closers) == 0 {
				return i, nil
			}
		default:
			i++
		}
	}
	return i, errors.Errorf(ctx, "ledger row container is truncated")
}

// skipJSONLiteral skips one number, true, false or null.
func skipJSONLiteral(ctx context.Context, body []byte, i int) (int, error) {
	start := i
	for i < len(body) && !isJSONDelimiter(body[i]) {
		i++
	}
	if i == start {
		return i, errors.Errorf(ctx, "ledger row value is missing")
	}
	return i, nil
}

// skipJSONNull skips a JSON null literal.
func skipJSONNull(body []byte, i int) (int, bool) {
	if !bytes.HasPrefix(body[i:], []byte("null")) {
		return i, false
	}
	next := i + len("null")
	if next < len(body) && !isJSONDelimiter(body[next]) {
		return i, false
	}
	return next, true
}

// skipJSONSpace returns the first index at or after i that is not JSON
// whitespace.
func skipJSONSpace(body []byte, i int) int {
	for i < len(body) {
		switch body[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// isJSONDelimiter reports whether b ends a bare JSON token.
func isJSONDelimiter(b byte) bool {
	switch b {
	case ',', '}', ']', ' ', '\t', '\n', '\r':
		return true
	}
	return false
}

// scanJSONStringRaw scans one JSON string token starting at its opening quote
// and returns the raw bytes between the quotes plus the index just past the
// closing quote. It does not decode escapes: a caller that needs the decoded
// value runs json.Unmarshal on the token when the raw bytes contain a backslash
// or invalid UTF-8.
func scanJSONStringRaw(body []byte, start int) ([]byte, int, bool) {
	j := start + 1
	for j < len(body) {
		quote := bytes.IndexByte(body[j:], '"')
		if quote < 0 {
			return nil, start, false
		}
		slash := bytes.IndexByte(body[j:j+quote], '\\')
		if slash < 0 {
			end := j + quote
			return body[start+1 : end], end + 1, true
		}
		// The quote is escaped: skip the backslash and the byte it escapes.
		j += slash + 2
	}
	return nil, start, false
}
