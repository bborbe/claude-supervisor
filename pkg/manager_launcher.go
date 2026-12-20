// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// managerLauncherOwn reads the subject row's `manager_launcher` from the
// vault-api row projection. A nil client is legal and answers empty — the
// launcher chain falls through to the vault default rather than inventing one.
// A read failure is an error, never an empty value: falling back to the vault
// launcher on an outage would start the manager on a different model than its
// page names.
func (o *openTabOpener) managerLauncherOwn(
	ctx context.Context,
	request OpenTabRequest,
) (string, error) {
	if o.vaultAPI == nil {
		return "", nil
	}
	rows, err := o.vaultAPI.ListVault(ctx, request.Kind, request.Vault.Name)
	if err != nil {
		return "", err
	}
	title := strings.TrimSpace(request.Subject)
	for _, row := range rows {
		if strings.TrimSpace(row.Title) == title {
			return strings.TrimSpace(row.ManagerLauncher), nil
		}
	}
	return "", nil
}

// ManagerLauncherResolveOwn ports manager-launcher.py's resolve(): the subject
// row's `manager_launcher:`, else the handed-in launcher; the source is
// `subject`, `manager-default`, `claude-sibling` or `vault`. Returns ("", reason)
// when the result is unsafe or missing.
//
// `own` is the subject page's `manager_launcher:` read from the vault-api row
// projection (VaultAPIRow.ManagerLauncher) — this package parses no frontmatter
// of its own. Provenance is passed in, never inferred from the filename:
// `defaultSource` is the caller's `--default-source` (manager-default or vault),
// so the `-claude` sibling survives only as the compatibility rung for a
// vault-cli older than the `manager_launcher` key.
func ManagerLauncherResolveOwn(launcher, own, defaultSource string) (string, string) {
	name, source := "", ""
	if own != "" {
		if !safeLauncher.MatchString(own) || hasDotDotSegment(own) {
			return "", "manager_launcher " + managerLauncherPythonRepr(own) + " is not a plain script name or path"
		}
		if strings.Contains(own, "/") {
			name = own
		} else {
			name = filepath.Join(filepath.Dir(launcher), own)
		}
		source = "subject"
	} else {
		if !safeLauncher.MatchString(launcher) || hasDotDotSegment(launcher) {
			return "", "manager launcher " + managerLauncherPythonRepr(launcher) + " is not a plain script name or path"
		}
		if defaultSource == "manager-default" {
			name, source = launcher, "manager-default"
		} else {
			sibling := expandHomePath(managerLauncherSibling(launcher))
			if managerLauncherIsFile(sibling) {
				name, source = sibling, "claude-sibling"
			} else {
				name, source = launcher, "vault"
			}
		}
	}
	name = expandHomePath(name)
	if !managerLauncherIsFile(name) {
		return "", "launcher " + name + " (" + source + ") does not exist"
	}
	return name, source
}

// managerLauncherSibling is manager-launcher.py's sibling() compatibility rung.
func managerLauncherSibling(vaultLauncher string) string {
	head, base := filepath.Split(vaultLauncher)
	base = regexp.MustCompile(`-deepseek$`).ReplaceAllString(base, "")
	if strings.HasSuffix(base, "-claude") {
		return vaultLauncher
	}
	return filepath.Join(head, base+"-claude")
}

// managerLauncherPythonRepr formats a string like Python's repr.
func managerLauncherPythonRepr(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, "'", `\'`)
	escaped = strings.ReplaceAll(escaped, "\n", `\n`)
	escaped = strings.ReplaceAll(escaped, "\r", `\r`)
	escaped = strings.ReplaceAll(escaped, "\t", `\t`)
	return "'" + escaped + "'"
}

// managerLauncherIsFile reports whether path is an existing regular file.
func managerLauncherIsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
