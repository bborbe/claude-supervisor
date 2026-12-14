// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"path/filepath"
	"strconv"
	"strings"
)

// LocalBundleDir is where the operator copies the bundle to.
const LocalBundleDir = "/tmp"

// shellSafe are the characters `shlex.quote` leaves unquoted.
const shellSafe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-"

// ShellQuote is Python's `shlex.quote`.
//
// ⚠️ **Every interpolated value in the push line goes through this.** `branch` comes from the
// PR, and the line is a shell command the operator pastes — an unquoted branch name is command
// injection regardless of where it came from.
func ShellQuote(value string) string {
	if value == "" {
		return "''"
	}
	if strings.Trim(value, shellSafe) == "" {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

// PushLine is the operator's one line — copy the bundle off the reader pod, fetch it, push.
//
// ⚠️ **Three commands chained with `&&`, not three steps:** the operator pastes one line and
// does nothing else, and a copy that succeeded while the fetch failed must stop the push rather
// than leave a stale ref to push.
//
// ⚠️ **`operatorPath` is the Mac's checkout, never the pod's** — that is the defect the transfer
// channel exists to remove.
//
// ⚠️ **The `+` in the fetch refspec is load-bearing:** the Mac's scratch ref survives between
// lines, so a re-sweep fetches a newer commit onto an older ref, which a plain refspec refuses.
func PushLine(env Env, operatorPath, branch, headSHA string, number int, bundle string) string {
	n := strconv.Itoa(number)
	local := ShellQuote(filepath.Join(LocalBundleDir, filepath.Base(bundle)))
	copyCmd := ShellQuote(KubectlCommand(env)) + " cp " +
		ShellQuote(ReaderPod(env)+":"+bundle) + " " + local

	ref := ScratchRef + "/pr/" + n
	fetch := "git -C " + ShellQuote(operatorPath) + " fetch " + local + " " +
		ShellQuote("+"+ref+":"+ref)

	lease := ShellQuote("refs/heads/" + branch + ":" + headSHA)
	refspec := ShellQuote(ref + ":refs/heads/" + branch)
	push := "git -C " + ShellQuote(operatorPath) + " push --force-with-lease=" +
		lease + " origin " + refspec

	return copyCmd + " && " + fetch + " && " + push
}
