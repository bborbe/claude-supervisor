// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pluginversioncensus

import (
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

// promptGlyph is the TUI composer's prompt glyph; readiness is the composer
// glyph, not a fixed sleep.
const promptGlyph = "❯"

// ComposerLine returns the LAST line whose visible text starts with the prompt
// glyph, or false when no line carries it.
//
// Position — not the glyph alone — is what identifies the composer: every echoed
// submitted prompt above it carries the same glyph, so a substring test matches
// any echoed prompt in scrollback and passes whatever the pane is doing.
func ComposerLine(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		if strings.HasPrefix(pkg.StripANSI(lines[index]), promptGlyph) {
			return lines[index], true
		}
	}
	return "", false
}
