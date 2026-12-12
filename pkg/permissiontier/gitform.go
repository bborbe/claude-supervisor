// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"regexp"
	"strings"
)

var (
	// protectedRef matches a push target that lands on master or main.
	protectedRef = regexp.MustCompile(`^(?:[^:]*:)?(refs/heads/)?(master|main)$`)
	// deleteFlag matches a short flag carrying d or D (a branch delete accepts both).
	deleteFlag = regexp.MustCompile(`^-[A-Za-z]*[dD][A-Za-z]*$`)
	// tagDeleteFlag matches a short flag carrying d. `git tag` accepts only lowercase `-d`; a
	// capital `-D` is not a tag delete, and reading it as one would classify a create as a delete.
	tagDeleteFlag = regexp.MustCompile(`^-[A-Za-z]*d[A-Za-z]*$`)
	// forceFlag matches a short flag carrying f or d.
	forceFlag = regexp.MustCompile(`^-[A-Za-z]*[fd][A-Za-z]*$`)
	// tagName matches a version-shaped tag name.
	tagName = regexp.MustCompile(`^v[0-9]`)
)

// expansionSubcommands are the git subcommands whose ARGUMENTS decide what runs.
var expansionSubcommands = map[string]bool{
	"push": true, "branch": true, "reset": true, "clean": true,
	"update-ref": true, "stash": true,
}

// GitForm returns the form a git command takes, or "".
//
// An expansion where the decision is made raises ErrUnverifiable: `git $SUB` or
// `git push $FLAGS origin x` can be any subcommand or flag at run time, so the shape cannot be
// judged.
func GitForm(argv []string) (string, error) {
	sub, args, ok := GitSub(argv)
	if !ok {
		return "", nil
	}

	if sub == "tag" {
		// Delete first: a delete flag can never be a listing, whatever else is present.
		for _, arg := range args {
			if tagDeleteFlag.MatchString(arg) || arg == "--delete" {
				return "ref-delete", nil
			}
		}
		if TagReadOnly(args) {
			// A listing or verify: an expansion here can only be its pattern or value.
			return "", nil
		}
		for _, arg := range args {
			if strings.Contains(arg, "$") {
				return "", unverifiable("git tag: an expansion decides what runs")
			}
		}
		for _, arg := range args {
			if !strings.HasPrefix(arg, "-") {
				// `git tag <name>` creates a ref a later push publishes.
				return "ref-create", nil
			}
		}
		return "", nil
	}

	if strings.Contains(sub, "$") {
		return "", unverifiable("git %s: an expansion decides what runs", sub)
	}
	if expansionSubcommands[sub] {
		for _, arg := range args {
			if strings.Contains(arg, "$") {
				return "", unverifiable("git %s: an expansion decides what runs", sub)
			}
		}
	}

	switch sub {
	case "push":
		flags := make([]string, 0, len(args))
		refs := make([]string, 0, len(args))
		for _, arg := range args {
			if strings.HasPrefix(arg, "-") {
				flags = append(flags, arg)
			} else {
				refs = append(refs, arg)
			}
		}
		for _, flag := range flags {
			if forceFlag.MatchString(flag) || flag == "--mirror" || flag == "--prune" ||
				flag == "--all" || strings.HasPrefix(flag, "--force") ||
				strings.HasPrefix(flag, "--delete") {
				return "force-push/ref-delete", nil
			}
		}
		for _, flag := range flags {
			if flag == "--tags" || flag == "--follow-tags" {
				return "publish", nil
			}
		}
		refspecs := refs
		if len(refspecs) > 0 {
			refspecs = refspecs[1:]
		}
		if len(refspecs) == 0 {
			// A bare push: the target is whatever upstream is set.
			return "push-unverifiable-target", nil
		}
		for _, refspec := range refspecs {
			if strings.HasPrefix(refspec, "+") || strings.HasPrefix(refspec, ":") {
				return "force-push/ref-delete", nil
			}
			if protectedRef.MatchString(refspec) || refspec == "HEAD" {
				return "merge-to-protected", nil
			}
			last := refspec
			if idx := strings.LastIndex(refspec, ":"); idx >= 0 {
				last = refspec[idx+1:]
			}
			if strings.HasPrefix(refspec, "refs/tags/") || tagName.MatchString(last) {
				return "publish", nil
			}
		}
		return "", nil

	case "branch":
		for _, arg := range args {
			if deleteFlag.MatchString(arg) || arg == "--delete" {
				return "ref-delete", nil
			}
		}
		return "", nil

	case "update-ref":
		for _, arg := range args {
			if arg == "-d" {
				return "ref-delete", nil
			}
		}
		return "", nil

	case "reset":
		for _, arg := range args {
			if arg == "--hard" {
				return "irreversible-delete", nil
			}
		}
		return "", nil

	case "clean", "filter-branch", "filter-repo":
		return "irreversible-delete", nil

	case "stash":
		if len(args) > 0 && (args[0] == "drop" || args[0] == "clear") {
			return "irreversible-delete", nil
		}
		return "", nil

	case "worktree":
		if len(args) > 0 && args[0] == "remove" {
			for _, arg := range args {
				if arg == "--force" || arg == "-f" {
					return "irreversible-delete", nil
				}
			}
		}
		return "", nil

	case "config":
		for _, arg := range args {
			if arg == "--global" || arg == "--system" {
				return "permission-grant", nil
			}
		}
		return "", nil
	}
	return "", nil
}
