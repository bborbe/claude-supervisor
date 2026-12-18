// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"strings"
)

// WrapperURLEnv is the environment variable a session's clients read for the
// wrapper base URL.
const WrapperURLEnv = "SUPERVISOR_WRAPPER_URL"

// resolvedWrapperURL is the wrapper base URL a spawned session is launched
// with: a per-spawn env override wins, else the daemon's own
// SUPERVISOR_WRAPPER_URL, else the daemon's base URL (the one its MCP config
// hands the child). inheritedEnv is the daemon's os.Environ().
func resolvedWrapperURL(options SpawnOptions, inheritedEnv []string, selfURL string) string {
	if value := strings.TrimSpace(options.Env[WrapperURLEnv]); value != "" {
		return value
	}
	if value := strings.TrimSpace(envValue(inheritedEnv, WrapperURLEnv)); value != "" {
		return value
	}
	return selfURL
}

// envValue returns the value of key in an os.Environ() slice, or "" when it is
// unset.
func envValue(env []string, key string) string {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix)
		}
	}
	return ""
}
