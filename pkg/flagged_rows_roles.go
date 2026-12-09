// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import "regexp"

// This file is slice 7 of the `scripts/flagged-rows.py` → Go port:
// `template_slug()` and `normalise_role()`.

// flaggedTemplateSlug matches the schedule YAML path a page's `# Source` footer
// names: `bborbe/nuke/task/recurring-schedules/prod/<slug>.yaml`.
var flaggedTemplateSlug = regexp.MustCompile(
	"`bborbe/nuke/task/recurring-schedules/prod/([A-Za-z0-9._-]+)\\.yaml`",
)

// flaggedRoles is `flagged-rows.py`'s `ROLES`.
var flaggedRoles = map[string]bool{"agent": true, "manager": true, "human": true}

// FlaggedTemplateSlug returns the schedule YAML's filename from a page's
// `# Source` footer, or "" — the port of `template_slug()`. The slug is the
// footer's filename, never the instance title (which carries the period).
func FlaggedTemplateSlug(text string) string {
	match := flaggedTemplateSlug.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return match[1]
}

// FlaggedNormaliseRole returns the role and, when it was not a known role, the
// raw value it replaced — the port of `normalise_role()`. A known role returns
// (role, ""); anything else returns ("agent", raw).
func FlaggedNormaliseRole(role string) (normalised string, raw string) {
	if flaggedRoles[role] {
		return role, ""
	}
	return "agent", role
}
