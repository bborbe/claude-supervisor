// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package attentionaskbin resolves the attention-ask client binary that replaced
// claude-supervisor's scripts/attention-ask.py — attention-controller's
// cmd/attention-ask.
package attentionaskbin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Name is the installed binary name.
const Name = "attention-ask"

// DefaultPath is the installed location used when the binary is not on PATH.
const DefaultPath = "~/.local/bin/attention-ask"

// Bin returns the attention-ask binary path: $ATTENTION_ASK_BIN, then
// exec.LookPath, then ~/.local/bin/attention-ask.
func Bin() string {
	if override := strings.TrimSpace(os.Getenv("ATTENTION_ASK_BIN")); override != "" {
		return override
	}
	if path, err := exec.LookPath(Name); err == nil {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Name
	}
	return filepath.Join(home, ".local", "bin", Name)
}
