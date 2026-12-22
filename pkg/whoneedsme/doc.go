// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package whoneedsme is the `claude-wrapper who-needs-me` subcommand — the port
// of the retired script's argument path.
//
// The only live-caller argument form is `--jump <PANE>`: POST
// /api/1.0/panes/<pane>/activate through the claude-wrapper pane route, with the
// retired script's stdout, stderr and exit codes. The six flags with no live
// caller (--stuck-min, --all, --section, --resolve-owners, --ages, --pane-for)
// and the no-argument feed read are not ported.
package whoneedsme
