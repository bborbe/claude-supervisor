// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package topiccandidates

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// resolveDirectory is the topics directory — the vault's own config, never an
// assumed `23 Topics`.
//
// `resolve-folders.py` prints one `TOPICS|GOALS|TASKS|NAME` line and exits 0, or
// `UNKNOWN <reason>` and exits 1. An empty answer and an `UNKNOWN` answer are the
// same refusal to the caller, and the reason is what it reports.
func resolveDirectory(pythonBin, scriptsDir, vault, explicit string) (string, string) {
	if explicit != "" {
		return explicit, ""
	}
	out := strings.TrimSpace(
		run(pythonBin, scriptsDir, "resolve-folders.py", "--vault", vault, "--require", "topics_dir"))
	switch {
	case out == "":
		return "", "resolve-folders.py printed nothing"
	case strings.HasPrefix(out, "UNKNOWN"):
		return "", out
	}
	return strings.Split(out, "|")[0], ""
}

// verdictOf is one page's ownership reason, from the ONE ownership definition.
//
// `owner.py` prints `<verdict>\t<reason>\t<session>\t<loop>\t<detail>`; field 2 is
// the reason this package compares against RefusedReason. A call that fails prints
// nothing, which is not `loop-stopped`, so the page stays a candidate — the
// fail-open direction for a leg whose job is to recover pages nothing is watching.
func verdictOf(pythonBin, scriptsDir, vault, directory, subject string) string {
	args := []string{"--subject", subject, "--vault", vault, "--branch", "topic"}
	if directory != "" {
		args = append(args, "--dir", directory)
	}
	out := run(pythonBin, scriptsDir, "owner.py", args...)
	fields := strings.Split(firstLine(out), "\t")
	if len(fields) < 2 {
		return ""
	}
	return fields[1]
}

// ladderHead is the ladder's first two lines for one subject, newline-joined (never
// re-derived).
//
// ⚠️ Byte-for-byte the shape the actor's heredoc printed: a third line, if any,
// leaves a trailing tab so the rendered row keeps its field count.
func ladderHead(pythonBin, scriptsDir, vault, directory, subject string) string {
	return headOf(run(pythonBin, scriptsDir, "topic-keepalive.py",
		"--vault", vault, "--subject", subject, "--branch", "topic", "--dir", directory))
}

// headOf is the ladder's first two lines of `out`, newline-joined, with a trailing
// newline kept whenever a third line exists.
//
// ⚠️ The trailing newline is what makes the rendered row keep its field count: the
// caller replaces every newline with a tab, so `a\nb\n` renders as `a\tb\t` and the
// row still carries the ladder's third field, empty.
func headOf(out string) string {
	lines := strings.Split(out, "\n")
	head := strings.Join(lines[:min(2, len(lines))], "\n")
	if len(lines) > 2 {
		head += "\n"
	}
	return head
}

// run execs one sibling script and returns its stdout EXACTLY as printed.
//
// ⚠️ The trailing newline is load-bearing: `headOf` keeps a third field only when the
// ladder's output ends in one, so trimming here silently dropped the trailing tab from
// every rendered row — a divergence the injected-ladder test and the empty `resolvable`
// golden both hid. A caller that wants a trimmed answer trims it itself.
func run(pythonBin, scriptsDir, script string, args ...string) string {
	// ⚠️ The scripts directory is `pkg.SupervisorScriptsDir`, a literal
	// `~/.claude/plugins/marketplaces/claude-supervisor/scripts`, and neither
	// `exec.Command` nor the interpreter expands a leading `~`. Without this every
	// production edge handed python3 a nonexistent path — `resolve-folders.py` failed,
	// so the command exited 2 on every host — while the parity test, which passes an
	// absolute directory, could not see it.
	// #nosec G204 -- the interpreter and scripts directory are build-time constants
	// (`pkg.PythonBin`, `pkg.SupervisorScriptsDir`), and every argument is a vault path
	// or a subject name this process already read off disk. No argument comes from a
	// request, and the script name is a literal in this file.
	command := exec.Command(pythonBin, append([]string{expandDir(scriptsDir) + "/" + script}, args...)...)
	out, err := command.Output()
	if err != nil && len(out) == 0 {
		return ""
	}
	return string(out)
}

// expandDir resolves a leading `~` in a directory path, leaving anything else alone.
//
// It mirrors the repo's other script callers (`pkg.expandedDir`), which every one of
// them applies before handing a path to `exec`.
func expandDir(path string) string {
	if !strings.HasPrefix(path, "~") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[1:])
}

// firstLine is the first line of a script's stdout.
func firstLine(out string) string {
	if index := strings.Index(out, "\n"); index >= 0 {
		return out[:index]
	}
	return out
}
