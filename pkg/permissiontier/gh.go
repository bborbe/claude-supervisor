// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"path"
	"strings"
)

// ghAPIMethods are the HTTP methods that make a `gh api` call a write.
var ghAPIMethods = map[string]bool{"POST": true, "PUT": true, "PATCH": true, "DELETE": true}

// ghAPIFields are the flags that carry a request body.
var ghAPIFields = map[string]bool{
	"-f": true, "-F": true, "--field": true, "--raw-field": true, "--input": true,
}

// GhForm returns the form a `gh` command takes, or "".
//
// ⚠️ `gh pr comment` is NOT `publish`. The written rule exempts a comment on a PR you are
// working on by name, and the classifier parked every comment operator-tier until 2026-12-06.
// A PR comment is reversible, reaches no secret, merges nothing and deploys nothing, so the
// exemption wins. `pr review` stays publish: it submits a verdict on someone else's change.
func GhForm(argv []string) (string, error) {
	if len(argv) == 0 || path.Base(argv[0]) != "gh" {
		return "", nil
	}
	args := argv[1:]
	for len(args) > 0 && (args[0] == "-R" || args[0] == "--repo") {
		if len(args) < 2 {
			args = nil
			break
		}
		args = args[2:]
	}
	filtered := make([]string, 0, len(args))
	for _, arg := range args {
		if !strings.HasPrefix(arg, "--repo=") {
			filtered = append(filtered, arg)
		}
	}
	args = filtered

	if headContainsExpansion(args) {
		return "", unverifiable("gh: an expansion decides the subcommand")
	}
	if headIs(args, "pr", "merge") {
		return "merge-to-protected", nil
	}
	if headIs(args, "workflow", "run") {
		return "publish", nil
	}
	if headIs(args, "release") && len(args) >= 2 &&
		(args[1] == "create" || args[1] == "edit" || args[1] == "delete" || args[1] == "upload") {
		return "publish", nil
	}
	if headIs(args, "issue", "create") || headIs(args, "issue", "comment") ||
		headIs(args, "pr", "review") {
		return "publish", nil
	}
	if headIs(args, "pr", "comment") {
		return "", nil
	}
	if headIs(args, "auth", "token") || headIs(args, "secret") {
		return "secret", nil
	}
	if headIs(args, "repo") && len(args) >= 2 &&
		(args[1] == "delete" || args[1] == "archive" || args[1] == "edit" || args[1] == "rename") {
		return "irreversible-delete", nil
	}
	if headIs(args, "api") {
		method := ""
		for i, arg := range args {
			if (arg == "-X" || arg == "--method") && i+1 < len(args) {
				method = strings.ToUpper(args[i+1])
			} else if strings.HasPrefix(arg, "--method=") {
				method = strings.ToUpper(strings.SplitN(arg, "=", 2)[1])
			}
		}
		fields := false
		for _, arg := range args {
			if ghAPIFields[arg] {
				fields = true
				break
			}
		}
		if ghAPIMethods[method] || (fields && method != "GET") {
			return "publish", nil
		}
	}
	return "", nil
}

// headContainsExpansion reports whether either of the first two arguments carries a shell
// expansion.
func headContainsExpansion(args []string) bool {
	limit := len(args)
	if limit > 2 {
		limit = 2
	}
	for _, arg := range args[:limit] {
		if strings.Contains(arg, "$") {
			return true
		}
	}
	return false
}

// headIs reports whether args starts with the given words.
func headIs(args []string, want ...string) bool {
	if len(args) < len(want) {
		return false
	}
	for i, word := range want {
		if args[i] != word {
			return false
		}
	}
	return true
}
