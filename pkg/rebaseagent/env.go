// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package rebaseagent

import (
	"path/filepath"
	"strconv"
	"strings"
)

// The environment variables the rebase leg reads.
const (
	BundleDirEnv          = "REBASE_BUNDLE_DIR"
	KubectlEnv            = "REBASE_KUBECTL"
	ReaderPodEnv          = "REBASE_READER_POD"
	OperatorWorkspacesEnv = "REBASE_OPERATOR_WORKSPACES"
)

// Env reads one environment variable.
type Env func(string) string

// BundleDir is where the scratch clone is built.
func BundleDir(env Env) string { return strings.TrimSpace(env(BundleDirEnv)) }

// KubectlCommand is the operator's kubectl wrapper.
func KubectlCommand(env Env) string { return strings.TrimSpace(env(KubectlEnv)) }

// ReaderPod is the pod that reads the bundle back.
func ReaderPod(env Env) string { return strings.TrimSpace(env(ReaderPodEnv)) }

// OperatorWorkspaces is the operator's checkout root.
func OperatorWorkspaces(env Env) string { return strings.TrimSpace(env(OperatorWorkspacesEnv)) }

// OperatorPath is the operator's checkout for this repo — the path the line is run from.
//
// ⚠️ **Derived from configuration, never from the pod's own clone path.** That path is
// `expanduser`d against a `HOME` the deployment sets to the transfer volume, so reusing it
// would emit `/workspace/...` and re-create the defect this function exists to avoid.
func OperatorPath(env Env, repo string) string {
	name := repo
	if idx := strings.LastIndex(repo, "/"); idx >= 0 {
		name = repo[idx+1:]
	}
	return filepath.Join(OperatorWorkspaces(env), name)
}

// TransferRefusal is why no transfer can be published, or "" when one can.
//
// ⚠️ **A missing deployment fact refuses the row rather than emitting a line that cannot
// work.** The line names the operator's `kubectl` wrapper and a pod that has to exist, and a
// line that fails after it is pasted is indistinguishable from a broken rebase.
func TransferRefusal(env Env) string {
	var missing []string
	for _, pair := range []struct{ name, value string }{
		{BundleDirEnv, BundleDir(env)},
		{KubectlEnv, KubectlCommand(env)},
		{ReaderPodEnv, ReaderPod(env)},
		{OperatorWorkspacesEnv, OperatorWorkspaces(env)},
	} {
		if pair.value == "" {
			missing = append(missing, pair.name)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "transfer is not configured — " + strings.Join(missing, ", ") + " unset"
}

// BundlePath is one file per repo AND PR.
//
// ⚠️ **Keying the name on the PR number alone would let one repo's bundle overwrite another's**
// between a sweep writing it and the operator pasting the line — PR numbers collide across
// repos (521 exists in both), so the wrong commit would be handed over with no error anywhere.
func BundlePath(env Env, repo string, number int) string {
	name := strings.ReplaceAll(repo, "/", "-") + "-pr-" + strconv.Itoa(number) + ".bundle"
	return filepath.Join(BundleDir(env), name)
}
