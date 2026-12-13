// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package mcpversiongap

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ParseLsofListeners is the pids listening, from `lsof -nP -iTCP:<port> -sTCP:LISTEN`, in order.
//
// ⚠️ **The pid is the SECOND field, and the header is skipped by SHAPE, not by position.**
// `awk 'NR==2{print $2}'` works only because a one-pid listener emits exactly one row; a
// dual-stack listener emits two rows for one pid, and a second process sharing the port emits two
// pids. Reading the whole output and requiring a numeric second field keeps both cases
// answerable instead of silently taking whichever row happened to be second.
func ParseLsofListeners(text string) []int {
	var pids []int
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		seen := false
		for _, existing := range pids {
			if existing == pid {
				seen = true
				break
			}
		}
		if !seen {
			pids = append(pids, pid)
		}
	}
	return pids
}

// BuildInfo is the `go version -m` reading.
type BuildInfo struct {
	Go       string
	Module   string
	Version  string
	Revision string
	VCSTime  string
}

// ParseBuildInfo is the `go version -m` reading: module, version, revision.
//
// ⚠️ **`mod` carries a real version when the binary was built from a module version, and
// `(devel)` when it was built from a working tree** — the two are kept distinct, because only the
// first can ever equal a tag. Folding them would make a working-tree build read as a release.
func ParseBuildInfo(text string) BuildInfo {
	var info BuildInfo
	for index, line := range strings.Split(text, "\n") {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if index == 0 {
			if at := strings.LastIndex(line, ": "); at >= 0 {
				info.Go = strings.TrimSpace(line[at+2:])
				continue
			}
		}
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "path":
			info.Module = fields[1]
		case "mod":
			if len(fields) >= 3 {
				info.Module = fields[1]
				info.Version = fields[2]
			}
		case "build":
			key, value, found := strings.Cut(fields[1], "=")
			if !found {
				continue
			}
			switch key {
			case "vcs.revision":
				info.Revision = value
			case "vcs.time":
				info.VCSTime = value
			}
		}
	}
	return info
}

// ResolvePID is the pids listening on `port`, resolved from the port itself.
//
// ⚠️ **The empty answer is an error on BOTH paths.** An injected read that parsed to no pid is
// the same fact as a live `lsof` that answered with nothing: nothing is listening. Only the live
// path can also fail to *run*, and that failure is named separately — "nothing listens" and
// "lsof is missing" send the operator to different places.
func ResolvePID(port int, lsofOutput string, lsofErr error) ([]int, string) {
	if lsofErr != nil {
		return nil, "could not resolve the listener on port " + strconv.Itoa(port) +
			": " + lsofErr.Error()
	}
	pids := ParseLsofListeners(lsofOutput)
	if len(pids) == 0 {
		return nil, "nothing listens on port " + strconv.Itoa(port)
	}
	return pids, ""
}

// ResolveBinary is the executable `pid` is running.
//
// ⚠️ **A relative or truncated `comm` is an error, never a path.** `ps -o comm=` prints the
// command name alone when the full path does not fit its column width (the `claude-wr` shape
// `lsof` shows), and `go version -m claude-wr` would then read a DIFFERENT binary off `$PATH` —
// a reading about some other program, reported as this one. The error names the fix.
func ResolveBinary(pid int, comm string, psErr error) (string, string) {
	if psErr != nil {
		return "", "could not resolve the binary for pid " + strconv.Itoa(pid) + ": " + psErr.Error()
	}
	path := strings.TrimSpace(comm)
	if path == "" {
		return "", "pid " + strconv.Itoa(pid) + " resolved to no command"
	}
	if !strings.HasPrefix(path, "/") {
		return "", "pid " + strconv.Itoa(pid) + " resolved to a truncated command name (" +
			path + "), not a path — re-run with --binary <path>"
	}
	return path, ""
}

// ReadBuildInfo is `go version -m` over the resolved binary, or a recorded dump.
//
// ⚠️ **A dump that parses to no module version is an error, not an empty reading.** A binary
// built without module metadata cannot answer the question this tool asks, and returning an
// empty `BuildInfo` would let the caller compare nothing against the release list and report
// agreement by accident.
func ReadBuildInfo(binary, dump string, run func(binary string) (string, error)) (BuildInfo, string) {
	if dump != "" {
		info := ParseBuildInfo(dump)
		if info.Version == "" {
			return BuildInfo{}, binary + " carries no module version in its build info"
		}
		return info, ""
	}
	out, err := run(binary)
	if err != nil {
		return BuildInfo{}, "could not read build info from " + binary + ": " + err.Error()
	}
	info := ParseBuildInfo(out)
	if info.Version == "" {
		return BuildInfo{}, binary + " carries no module version in its build info"
	}
	return info, ""
}

// ReadReleases is the repo's released tags, or a recorded dump.
//
// ⚠️ **A dump that parses to no tags is an error, not an empty list.** An empty list would make
// the comparison read `unread` and look like "no releases exist" rather than "the recorded
// evidence was empty".
func ReadReleases(repo, dump string, run func(repo string) (string, error)) ([]string, string) {
	if dump != "" {
		tags := ParseReleases(dump)
		if len(tags) == 0 {
			return nil, "the recorded release list carried no tags"
		}
		return tags, ""
	}
	out, err := run(repo)
	if err != nil {
		return nil, "could not read the releases of " + repo + ": " + err.Error()
	}
	tags := ParseReleases(out)
	if len(tags) == 0 {
		return nil, repo + " returned no releases"
	}
	return tags, ""
}

// CmdTimeout bounds one subprocess call.
const CmdTimeout = 30 * time.Second

// RunCmd is `(stdout, "")` or `("", reason)`.
//
// ⚠️ **An OSError or a non-zero exit is an error, NEVER empty output.** Returning `""` for a
// failed command would make "lsof is not installed" and "lsof found no listener" the same answer,
// and the caller would report the wrong one.
//
// ⚠️ **A non-zero exit carries the LAST stderr line**, not the first: a tool that prints a usage
// banner before the real complaint would otherwise report the banner.
func RunCmd(name string, args []string, exitCode int, stdout, stderr string, runErr error) (string, string) {
	if runErr != nil {
		if errors.Is(runErr, exec.ErrNotFound) {
			return "", name + ": not found"
		}
		if errors.Is(runErr, context.DeadlineExceeded) {
			return "", name + ": timed out after " + CmdTimeout.String()
		}
		return "", name + ": " + runErr.Error()
	}
	if exitCode != 0 {
		detail := "(no output)"
		if lines := strings.Split(strings.TrimSpace(stderr), "\n"); len(lines) > 0 && lines[0] != "" {
			detail = lines[len(lines)-1]
		}
		return "", name + " exited " + strconv.Itoa(exitCode) + ": " + detail
	}
	return stdout, ""
}
