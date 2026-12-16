// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerreceipt

import (
	_ "embed"
	"fmt"
	"io"
)

//go:embed help.txt
var helpText string

// hasHelp reports whether argv asks argparse for the help action.
func hasHelp(args []string) bool {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			return true
		}
	}
	return false
}

// printHelp writes the argparse help page and returns exit 0.
func printHelp(out io.Writer) int {
	fmt.Fprint(out, helpText)
	return ExitOK
}
