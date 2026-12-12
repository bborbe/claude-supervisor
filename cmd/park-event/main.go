// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command park-event is the producer for the park-event port: it runs the verbs
// the plugin command files and the wrapper tick call (`threshold`, `register`,
// `list`, `due`, `release`) with the Python's arguments, stdout and exit codes.
//
// The plugin's command files call a binary, not the tick's internal package, so
// this entry point is what makes the port observable from outside the daemon.
package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/parkevent"
)

func main() {
	deps, err := parkevent.DefaultDeps(context.Background())
	if err != nil {
		_, _ = os.Stderr.WriteString("REFUSED\t" + err.Error() + "\n")
		os.Exit(parkevent.ExitUsage)
	}
	os.Exit(parkevent.RunCLI(context.Background(), deps, os.Args[1:], os.Stdout, os.Stderr))
}
