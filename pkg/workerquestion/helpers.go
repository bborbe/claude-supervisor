// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package workerquestion is the Go port of `scripts/worker-question-router.py`.
package workerquestion

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// SessionIDPattern is the id shape safe to use as a file name: it must start alphanumeric and
// carry only alphanumerics, dot, underscore and hyphen, up to 128 characters.
var SessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// BucketSeconds is the 5-minute window a dedup key falls back to when the payload carries no
// `tool_use_id`.
const BucketSeconds = 300

// ValidSessionID reports whether an id is safe to use as a file name. Never panics.
func ValidSessionID(sessionID string) bool {
	return SessionIDPattern.MatchString(sessionID)
}

// DedupKey is a key unique to ONE tool call, never to a repeated question.
//
// ⚠️ **Keying on `(session, question)` alone made the second occurrence of the same question
// replay the first one's stored answer:** the store returns the answered item for an existing
// dedup key, and the hook would then deny with a stale option. `tool_use_id` is unique per call;
// when the payload carries none, the 5-minute bucket keeps two separate calls from colliding while
// a retry of the same call stays deduped.
//
// `now` is injected rather than read from the clock so the bucket arm is reproducible.
func DedupKey(sessionID, question, toolUseID string, now time.Time) string {
	nonce := strings.TrimSpace(toolUseID)
	if nonce == "" {
		nonce = fmt.Sprintf("bucket:%d", now.Unix()/BucketSeconds)
	}
	sum := sha256.Sum256([]byte(sessionID + "\n" + nonce + "\n" + question))
	return "worker-question:" + hex.EncodeToString(sum[:])[:32]
}
