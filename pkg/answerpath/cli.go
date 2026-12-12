// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package answerpath

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// checkFn lets a test drive the CLI without a registration or a subprocess.
var checkFn = Check

// Main is the `answer-path-check` CLI. It prints one line and returns the exit
// code the Python returns: 0 for an answer path, 1 for a refusal, 2 for a usage
// error.
//
// The JSON envelope reproduces Python's `json.dumps(..., ensure_ascii=True)`
// separators and key order (`ok`, `subject`, `branch`, `detail`), so a caller
// that parsed the Python can parse this unchanged.
func Main(stdout io.Writer, args []string) int {
	sessionID := os.Getenv("CLAUDE_CODE_SESSION_ID")
	jsonOut := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			jsonOut = true
		case arg == "--session-id":
			if i+1 >= len(args) {
				return 2
			}
			sessionID = args[i+1]
			i++
		case strings.HasPrefix(arg, "--session-id="):
			sessionID = strings.TrimPrefix(arg, "--session-id=")
		case arg == "-h" || arg == "--help":
			return 0
		default:
			// argparse rejects an unknown flag with a usage error on stderr.
			return 2
		}
	}

	if sessionID == "" {
		// The JSON envelope is emitted here too, so a caller that passed --json can
		// read every refusal the same way.
		detail := "no session id (pass --session-id or set $CLAUDE_CODE_SESSION_ID)"
		if jsonOut {
			fmt.Fprintln(stdout, jsonEnvelope(false, nil, nil, detail))
			return 1
		}
		fmt.Fprintf(stdout, "REFUSED\t%s\n", detail)
		return 1
	}

	ok, subject, branch, detail := checkFn(sessionID)
	if jsonOut {
		var subj, br *string
		if subject != "" {
			subj = &subject
		}
		if branch != "" {
			br = &branch
		}
		fmt.Fprintln(stdout, jsonEnvelope(ok, subj, br, detail))
		if ok {
			return 0
		}
		return 1
	}
	if ok {
		fmt.Fprintf(stdout, "OK\t%s\n", detail)
		return 0
	}
	fmt.Fprintf(stdout, "REFUSED\t%s\n", detail)
	return 1
}

// jsonEnvelope renders the JSON line in Python's dumps layout: `, ` and `: `
// separators, keys in the order ok, subject, branch, detail, null for a nil
// subject/branch.
func jsonEnvelope(ok bool, subject, branch *string, detail string) string {
	s := "null"
	if subject != nil {
		s = jsonString(*subject)
	}
	b := "null"
	if branch != nil {
		b = jsonString(*branch)
	}
	return fmt.Sprintf(`{"ok": %t, "subject": %s, "branch": %s, "detail": %s}`,
		ok, s, b, jsonString(detail))
}

// jsonString quotes a string the way Python's json.dumps(ensure_ascii=True) does:
// `"` and `\` escaped, control characters as \u00XX, and every non-ASCII rune as
// \uXXXX (a surrogate pair above the BMP).
func jsonString(v string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range v {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r > 0x7e {
				if r > 0xffff {
					r -= 0x10000
					hi := 0xd800 + (r >> 10)
					lo := 0xdc00 + (r & 0x3ff)
					fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
				} else {
					fmt.Fprintf(&b, `\u%04x`, r)
				}
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
