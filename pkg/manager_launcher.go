// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ManagerLauncherResolve ports manager-launcher.py's resolve(): the subject
// page's `manager_launcher:`, else the handed-in launcher; the source is
// `subject`, `manager-default`, `claude-sibling` or `vault`. Returns ("", reason)
// when the result is unsafe or missing.
//
// Provenance is passed in, never inferred from the filename: `defaultSource` is
// the caller's `--default-source` (manager-default or vault), so the `-claude`
// sibling survives only as the compatibility rung for a vault-cli older than the
// `manager_launcher` key.
func ManagerLauncherResolve(launcher, page, defaultSource string) (string, string) {
	own := ""
	if page != "" {
		own = managerLauncherPageField(page, "manager_launcher")
	}
	return ManagerLauncherResolveOwn(launcher, own, defaultSource)
}

// ManagerLauncherResolveOwn is ManagerLauncherResolve with the page's
// `manager_launcher:` value already read (the typed-row callers pass the
// projection's ManagerLauncher field instead of a page path).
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

// managerLauncherPageField reads one frontmatter scalar from a page, or "" when
// absent — manager-launcher.py's field().
func managerLauncherPageField(path, key string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	fm := ""
	if end := strings.Index(text[3:], "\n---"); end != -1 {
		fm = text[3 : 3+end]
	}
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]*['"]?([^'"\n]*?)['"]?[ \t]*$`)
	match := pattern.FindStringSubmatch(fm)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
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
