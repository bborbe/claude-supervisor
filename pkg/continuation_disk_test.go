// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// progressReadingFor returns the page's progress fingerprint — the same pair the
// stall clock and the resume cap key on, so all three agree about what "progress"
// means.
//
// Test-only: production reads the same fingerprint from the vault-api body
// (`VaultAPIAnchoredTaskResolver`), so the disk read lives in a test file and
// `pkg/continuation.go` carries no frontmatter parse outside tests.
func progressReadingFor(path string) string {
	body, err := readPageBody(path)
	if err != nil {
		return ""
	}
	return sweepgate.ProgressHash(body) + "|" + sweepgate.CheckboxCount(body, "")
}

// readPageBody returns the file's text after its frontmatter block.
func readPageBody(path string) (string, error) {
	content, err := os.ReadFile(path) // #nosec G304 -- path comes from the task resolver
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(content), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return string(content), nil
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return strings.Join(lines[i+1:], "\n"), nil
		}
	}
	return string(content), nil
}
