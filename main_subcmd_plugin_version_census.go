// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"os"

	"github.com/bborbe/claude-supervisor/pkg/pluginversioncensus"
)

func init() {
	registerSubcommand("plugin-version-census", runPluginVersionCensus)
}

// Ported from the former `plugin-version-census` script: `claude-wrapper
// plugin-version-census` reports which supervisor plugin version each live
// session is serving (`installed: <ver> · live: N · stale: S`), the same rows
// as JSON with `--json`, and `--reload` types `/reload-plugins` into every
// stale session's pane and re-reads the markers.
func runPluginVersionCensus(argv []string) int {
	return pluginversioncensus.Run(context.Background(), argv, os.Stdout, os.Stderr)
}
