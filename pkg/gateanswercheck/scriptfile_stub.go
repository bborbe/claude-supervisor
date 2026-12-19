// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gateanswercheck

import "github.com/bborbe/claude-supervisor/pkg/permissiontier"

// RunsScriptFile fails closed until the script-file classifier slice lands.
func RunsScriptFile(cmd string, entries []permissiontier.AllowlistEntry) bool {
	return true
}
