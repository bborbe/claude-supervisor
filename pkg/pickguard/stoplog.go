// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pickguard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// StopRecord is one line of the stop log: a card the check stopped.
type StopRecord struct {
	TS        string `json:"ts"`
	SessionID string `json:"session_id,omitempty"`
	Site      string `json:"site,omitempty"`
	Class     Class  `json:"class"`
	DedupKey  string `json:"dedup_key,omitempty"`
	Question  string `json:"question"`
}

// secretRe and bearerRe mirror the Stop hook's redaction (`attention-log.py`
// `_SECRET` / `_BEARER`): header-shaped values and bare bearer tokens are
// replaced before the question text reaches the stop log.
var (
	secretRe = regexp.MustCompile(`(?i)\b(authorization|proxy-authorization|cookie|set-cookie|x-api-key|api[-_]?key|access[-_]?token|refresh[-_]?token|bearer|password|passwd|secret|private[-_]?key|client[-_]?secret)\b\s*[:=]\s*(?:Bearer\s+|Basic\s+)?\S+`)
	bearerRe = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}`)
)

// Redact replaces secret-shaped values in a question text with [REDACTED].
func Redact(text string) string {
	out := secretRe.ReplaceAllString(text, "$1: [REDACTED]")
	return bearerRe.ReplaceAllString(out, "Bearer [REDACTED]")
}

// AppendStop appends one stop record as a JSON line to path, creating the
// directory when missing. The caller treats an error as a warning only: a
// failed log write never blocks or changes the verdict.
func AppendStop(path string, record StopRecord) error {
	if record.TS == "" {
		record.TS = time.Now().UTC().Format(time.RFC3339)
	}
	record.Question = Redact(record.Question)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(record)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) // #nosec G304 -- state-dir path from the guard's own resolution
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Write(append(line, '\n')); err != nil {
		return err
	}
	return nil
}
