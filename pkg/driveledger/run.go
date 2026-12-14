// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package driveledger

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Run is `drive-ledger read | merge`.
func Run(argv []string, stdin io.Reader, out, errOut io.Writer) int {
	usage := func(message string) int {
		fmt.Fprintf(errOut, "usage: drive-ledger [-h] {read,merge} ...\n")
		fmt.Fprintf(errOut, "drive-ledger: error: %s\n", message)
		return 2
	}
	if len(argv) == 0 {
		return usage("the following arguments are required: command")
	}
	if argv[0] == "-h" || argv[0] == "--help" {
		fmt.Fprintln(out, "usage: drive-ledger [-h] {read,merge} ...")
		fmt.Fprintln(out, "Read and merge the fleet-drive ledger.")
		return 0
	}
	switch argv[0] {
	case "read":
		if len(argv) > 1 {
			if argv[1] == "-h" || argv[1] == "--help" {
				fmt.Fprintln(out, "usage: drive-ledger read [-h]")
				return 0
			}
			return usage("unrecognized arguments: " + strings.Join(argv[1:], " "))
		}
		return CmdRead(out, errOut)
	case "merge":
		if len(argv) > 1 {
			if argv[1] == "-h" || argv[1] == "--help" {
				fmt.Fprintln(out, "usage: drive-ledger merge [-h]")
				return 0
			}
			return usage("unrecognized arguments: " + strings.Join(argv[1:], " "))
		}
		return CmdMerge(stdin, out, errOut)
	}
	return usage(fmt.Sprintf("argument command: invalid choice: '%s' (choose from 'read', 'merge')", argv[0]))
}

// pyRepr renders a JSON value the way Python's repr() does — the refusal messages quote
// the offending value and the parity fixture pins that quote.
func pyRepr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return pyReprString(typed)
	case json.Number:
		return typed.String()
	case float64:
		if typed == float64(int64(typed)) {
			return fmt.Sprintf("%d", int64(typed))
		}
		return fmt.Sprintf("%v", typed)
	default:
		return fmt.Sprintf("%v", typed)
	}
}

// pyReprTuple renders a tuple of strings the way Python's repr() does.
func pyReprTuple(values []string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		parts = append(parts, pyReprString(value))
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

func pyReprString(value string) string {
	quote := byte('\'')
	if strings.Contains(value, "'") && !strings.Contains(value, "\"") {
		quote = '"'
	}
	var out strings.Builder
	out.WriteByte(quote)
	for _, char := range value {
		switch char {
		case '\\':
			out.WriteString(`\\`)
		case rune(quote):
			out.WriteByte('\\')
			out.WriteRune(char)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			out.WriteRune(char)
		}
	}
	out.WriteByte(quote)
	return out.String()
}
