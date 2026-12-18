// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
)

// The supervisor's spawn ledger — who it opened, in what mode, from which manager.
//
// A faithful port of `scripts/spawn-ledger.py`. Two consumers need it and they must
// not drift: `worker-sessions.py` (the fleet-wide worker counter) and
// `liveness-oracle.py` (whose `unstamped()` guard needs the set of sessions that
// should be stamping). This port is the reader both will share.
//
// ⚠️ The ledger is the attention store's ENDPOINT, not a file. The supervisor
// publishes every row to `POST /api/1.0/session-ledger` beside the file write, and
// the one-time import of the historical file ledger has run, so the endpoint is the
// WHOLE ledger. Reading the file would see only this machine's own spawns.
//
// ⚠️ A 404 is `nil`, and that is the deploy-order hazard made visible. A controller
// older than the route answers 404, and `nil` REFUSES a spawn where `{}` would
// permit one: an empty store is a machine that has never spawned, an absent route is
// an instrument that cannot answer.
//
// ⚠️ The wire row is not the file record: the file's `parent_session` is spelled
// `spawner_session_id` on the wire. A reader still asking for `parent_session` gets
// nothing rather than an error, so both are read where the edge is needed.
const (
	// SpawnLedgerPath is the ledger's endpoint path, named once so readers cannot
	// drift on a path that, resolved differently, reports an empty fleet.
	SpawnLedgerPath = "/api/1.0/session-ledger"
	// SpawnLedgerDefaultEndpoint is the attention store's default base.
	SpawnLedgerDefaultEndpoint = "http://localhost:18080"
	// SpawnLedgerDefaultTimeout is the read budget, kept equal to the sibling
	// readers' — the two halves of one count must give up at the same point.
	SpawnLedgerDefaultTimeout = 15 * time.Second
)

// SpawnLedgerAttempts and SpawnLedgerRetryDelay cover the intermittent failure the
// single retry exists for: two failed attempts still answer nil.
const (
	spawnLedgerAttempts   = 2
	spawnLedgerRetryDelay = 250 * time.Millisecond
)

// SpawnLedgerRow is one wire row, kept verbatim — the consumers need fields beyond
// the label (`resumed_from`, `role`, `spawner_session_id`).
type SpawnLedgerRow map[string]interface{}

// SpawnLedger maps session id to its wire row.
type SpawnLedger map[string]SpawnLedgerRow

// SpawnLedgerEndpointBase is the store's base URL with any trailing slash removed.
// The caller resolves the environment override; a library that reads the
// environment cannot be tested.
func SpawnLedgerEndpointBase(override string) string {
	base := override
	if base == "" {
		base = SpawnLedgerDefaultEndpoint
	}
	return strings.TrimRight(base, "/")
}

// ReadSpawnLedger reads every row the endpoint serves, keyed by session id, or nil.
//
// ⚠️ nil and `{}` are different answers and must stay so: `{}` is "read it, nobody
// is recorded", nil is "could not read it" — an unreachable socket, a timeout, a
// non-200, or a body that is not a JSON array. Collapsing them turns a failure into
// a confident empty fleet, and for a liveness guard into a PASSING precondition.
func ReadSpawnLedger(
	endpoint string,
	timeout time.Duration,
	errOut io.Writer,
	onFailure func(string),
) SpawnLedger {
	return ReadSpawnLedgerContext(context.Background(), endpoint, timeout, errOut, onFailure)
}

// ReadSpawnLedgerContext is ReadSpawnLedger bounded by ctx: a cancelled context
// stops the retry wait and aborts the in-flight request, returning nil without
// writing a failure line after the caller has already given up.
func ReadSpawnLedgerContext(
	ctx context.Context,
	endpoint string,
	timeout time.Duration,
	errOut io.Writer,
	onFailure func(string),
) SpawnLedger {
	url := SpawnLedgerEndpointBase(endpoint) + SpawnLedgerPath
	started := time.Now()
	cause := "the read was never attempted"
	for attempt := 1; attempt <= spawnLedgerAttempts; attempt++ {
		if attempt > 1 {
			if err := sleepContext(ctx, spawnLedgerRetryDelay); err != nil {
				return nil
			}
		}
		payload, readCause := readSpawnLedgerOnce(ctx, url, timeout)
		cause = readCause
		if payload != nil {
			return indexSpawnLedger(payload)
		}
		if ctx.Err() != nil {
			return nil
		}
		if attempt < spawnLedgerAttempts {
			logSpawnLedgerFailure(errOut, onFailure, started,
				fmt.Sprintf("%s (attempt %d of %d, retrying)", cause, attempt, spawnLedgerAttempts))
		}
	}
	logSpawnLedgerFailure(errOut, onFailure, started, cause)
	return nil
}

// readSpawnLedgerOnce is `(rows, cause)`: the rows on success, the failure cause
// otherwise. A nil slice with a nil cause is impossible by construction.
func readSpawnLedgerOnce(ctx context.Context, url string, timeout time.Duration) ([]interface{}, string) {
	status, payload, err := getSpawnLedgerJSON(ctx, url, timeout)
	if err != nil {
		return nil, describeSpawnLedgerFailure(err)
	}
	if status != http.StatusOK {
		return nil, fmt.Sprintf("HTTP %d", status)
	}
	rows, ok := payload.([]interface{})
	if !ok {
		return nil, fmt.Sprintf("unparseable body: expected a JSON array, got %s", pyTypeName(payload))
	}
	return rows, ""
}

// getSpawnLedgerJSON is `(status, payload)` for one GET — the status whatever it is.
// A non-JSON body is a nil payload rather than an error, as in the Python.
func getSpawnLedgerJSON(ctx context.Context, url string, timeout time.Duration) (int, interface{}, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: timeout}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, readErr := io.ReadAll(response.Body)
	if readErr != nil {
		return response.StatusCode, nil, readErr
	}
	var payload interface{}
	if len(bytes.TrimSpace(body)) == 0 {
		return response.StatusCode, nil, nil
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return response.StatusCode, nil, nil
	}
	return response.StatusCode, payload, nil
}

// indexSpawnLedger maps each row's `session_id` to the row, skipping non-objects and
// rows with no id.
func indexSpawnLedger(payload []interface{}) SpawnLedger {
	known := SpawnLedger{}
	for _, entry := range payload {
		row, ok := entry.(map[string]interface{})
		if !ok {
			continue
		}
		if sessionID, ok := row["session_id"].(string); ok && sessionID != "" {
			known[sessionID] = SpawnLedgerRow(row)
		}
	}
	return known
}

// describeSpawnLedgerFailure names a failed read in the operator's terms.
func describeSpawnLedgerFailure(err error) string {
	if isTimeout(err) {
		return "timeout"
	}
	return fmt.Sprintf("%s: %s", pyTypeName(err), err)
}

// logSpawnLedgerFailure prints one stderr line naming what failed, why and how long
// it waited.
func logSpawnLedgerFailure(errOut io.Writer, onFailure func(string), started time.Time, cause string) {
	message := fmt.Sprintf("session-ledger read failed after %d ms: %s",
		time.Since(started).Milliseconds(), cause)
	fmt.Fprintln(errOut, message)
	if onFailure != nil {
		onFailure(message)
	}
}

// PyJSONDumps renders v the way Python's `json.dumps(v, sort_keys=True)` does:
// sorted object keys, `", "` and `": "` separators, no indentation.
//
// The CLI's stdout is read by an agent, so the shape is pinned by the parity
// fixture. Non-ASCII is emitted as UTF-8 rather than `\uXXXX` — the one documented
// deviation.
func PyJSONDumps(value interface{}) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	compact := bytes.TrimRight(buffer.Bytes(), "\n")
	return pySpaceJSON(compact), nil
}

// pySpaceJSON inserts Python's default separators outside string literals.
func pySpaceJSON(compact []byte) []byte {
	out := make([]byte, 0, len(compact)+len(compact)/8)
	inString := false
	escaped := false
	for _, char := range compact {
		if inString {
			out = append(out, char)
			switch {
			case escaped:
				escaped = false
			case char == '\\':
				escaped = true
			case char == '"':
				inString = false
			}
			continue
		}
		switch char {
		case '"':
			inString = true
			out = append(out, char)
		case ':', ',':
			out = append(out, char, ' ')
		default:
			out = append(out, char)
		}
	}
	return out
}

// isTimeout reports whether a read failed by timing out rather than by a refusal.
func isTimeout(err error) bool {
	var netErr net.Error
	if stderrors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return stderrors.Is(err, context.DeadlineExceeded)
}

// pyTypeName names a JSON value's type as Python's `type(x).__name__` would.
func pyTypeName(value interface{}) string {
	switch value.(type) {
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case float64:
		return "float"
	case string:
		return "str"
	case []interface{}:
		return "list"
	case map[string]interface{}:
		return "dict"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// SortedSpawnLedgerKeys returns the ledger's session ids, sorted.
func SortedSpawnLedgerKeys(ledger SpawnLedger) []string {
	keys := make([]string, 0, len(ledger))
	for key := range ledger {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
