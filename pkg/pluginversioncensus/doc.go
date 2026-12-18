// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package pluginversioncensus is the Go home of the plugin-version-census
// script — which supervisor plugin version each live session is serving.
//
// The census itself is read-only: it reads the installed version, the live
// sessions from the liveness oracle, and each session's newest `.in_use`
// marker. `--reload` is the lever: it types `/reload-plugins` into every stale
// session's pane and re-reads the markers.
package pluginversioncensus
