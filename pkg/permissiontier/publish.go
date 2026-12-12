// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"path"
	"regexp"
	"strings"
)

var (
	// localhostURL matches a URL aimed at this machine.
	localhostURL = regexp.MustCompile(`^https?://(localhost|127\.0\.0\.1)(:\d+)?(/|$)`)
	// inlineMethod matches `-XPOST`, `--request=PUT`, `--method=delete`.
	inlineMethod = regexp.MustCompile(`(?i)^(-X|--request=|--method=)(POST|PUT|PATCH|DELETE)$`)
)

// writeMethods are the HTTP methods that make a request a write.
var writeMethods = map[string]bool{"POST": true, "PUT": true, "PATCH": true, "DELETE": true}

// PublishForm returns the form a publishing command takes, or "".
//
// It reports `irreversible-delete` for a container prune, `remote-host` for a file transfer, and
// raises ErrUnverifiable for a curl whose method or body may come from an expansion.
func PublishForm(argv []string) (string, error) {
	if len(argv) == 0 {
		return "", nil
	}
	name := path.Base(argv[0])
	args := argv[1:]

	switch name {
	case "gog":
		for _, arg := range args {
			if arg == "send" || arg == "reply" || arg == "react" {
				return "publish", nil
			}
		}
		if len(args) >= 2 && args[0] == "auth" && args[1] == "tokens" {
			return "secret", nil
		}
		return "", nil

	case "npm", "pnpm", "yarn", "cargo", "twine":
		for _, arg := range args {
			if arg == "publish" {
				return "publish", nil
			}
		}
		return "", nil

	case "goreleaser":
		return "publish", nil

	case "docker":
		for _, arg := range args {
			if arg == "push" || arg == "login" {
				// The verb may follow a global flag (`docker --context prod push`).
				return "publish", nil
			}
		}
		if len(args) >= 1 && (args[0] == "rm" || args[0] == "rmi" || args[0] == "prune") {
			return "irreversible-delete", nil
		}
		// `docker volume rm`, `docker system prune`.
		if len(args) >= 2 && (args[1] == "rm" || args[1] == "prune") {
			return "irreversible-delete", nil
		}
		return "", nil

	case "curl", "http", "wget":
		for _, arg := range args {
			if strings.HasPrefix(arg, "$") {
				return "", unverifiable("%s: an expansion may carry the method or body", name)
			}
		}
		for _, arg := range args {
			if localhostURL.MatchString(arg) {
				return "", nil
			}
		}
		for i, arg := range args {
			if (arg == "-X" || arg == "--request" || arg == "--method") &&
				i+1 < len(args) && writeMethods[strings.ToUpper(args[i+1])] {
				return "publish", nil
			}
			if inlineMethod.MatchString(arg) {
				return "publish", nil
			}
			// Any body-carrying flag makes the call a write: `-d`, every `--data*`, `-F`/`--form*`,
			// `--json`, `-T`/`--upload-file`, wget's `--post-data` / `--post-file` / `--body-*`.
			if arg == "-d" || arg == "-F" || arg == "-T" {
				return "publish", nil
			}
			for _, prefix := range []string{
				"--data", "--form", "--json", "--upload-file", "--post-", "--body-",
			} {
				if strings.HasPrefix(arg, prefix) {
					return "publish", nil
				}
			}
		}
		return "", nil

	case "ssh", "scp", "rsync", "sftp":
		return "remote-host", nil
	}
	return "", nil
}
