// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
)

const contentKeyHex = 16

// contentKeyExcludedOrder is the Python tuple's order, preserved for the
// `--content-key-constants` reader.
var contentKeyExcludedOrder = []string{"mode", "last_auto_resume", "claude_session_id", "metrics_sessions"}

var contentKeyExcluded = map[string]bool{
	"mode":              true,
	"last_auto_resume":  true,
	"claude_session_id": true,
	"metrics_sessions":  true,
}

const asciiWhitespace = " \t\r\n\v\f"

// contentKey is the verdicts cache's key for one row file.
func contentKey(ctx context.Context, rowPath string) (string, error) {
	raw, err := os.ReadFile(rowPath)
	if err != nil {
		return "", err
	}
	lines := bytes.Split(raw, []byte("\n"))
	kept := make([][]byte, 0, len(lines))
	index := 0
	for index < len(lines) {
		line := lines[index]
		name := ""
		if colon := bytes.IndexByte(line, ':'); colon >= 0 {
			part := bytes.Trim(line[:colon], asciiWhitespace)
			name = strings.ToValidUTF8(string(part), "�")
		}
		if contentKeyExcluded[name] {
			indent := leadingWhitespace(line)
			index++
			for index < len(lines) {
				next := lines[index]
				if len(bytes.Trim(next, asciiWhitespace)) == 0 {
					break
				}
				if leadingWhitespace(next) <= indent {
					break
				}
				index++
			}
			continue
		}
		kept = append(kept, line)
		index++
	}
	joined := bytes.Join(kept, []byte("\n"))
	sum := sha256.Sum256(joined)
	return hex.EncodeToString(sum[:])[:contentKeyHex], nil
}

func leadingWhitespace(line []byte) int {
	count := 0
	for _, b := range line {
		if strings.IndexByte(asciiWhitespace, b) < 0 {
			break
		}
		count++
	}
	return count
}
