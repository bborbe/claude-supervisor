// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package clusterheartbeat reads the cluster heartbeat store — the cluster half of
// `session-liveness`.
//
// A cluster worker runs as a pod on another machine: no local registry entry, no local
// process, so every local probe finds the same nothing for a worker mid-turn and for one
// that finished an hour ago. It publishes into a ConfigMap instead; this is that store's
// single reader.
//
// ⚠️ **UNKNOWN is a third answer, not a flavour of STALE.** A cluster that cannot be
// reached means the probe could not run, and folding that into "not live" turns a network
// fault into permission to start a second writer. Exit 2 is distinct from exit 1.
//
// ⚠️ **An ABSENT ConfigMap is not an unreachable cluster.** The read uses
// `--ignore-not-found`, so a missing ConfigMap exits 0 with empty output. A non-zero exit
// is the cluster failing to answer at all, and only that is UNKNOWN.
//
// ⚠️ **The verdict is the stamp's age, never the key's existence** — a pod killed with no
// chance to clean up leaves its entry behind. The age comes from the record's
// `refreshedAt`, because a ConfigMap has no mtime.
package clusterheartbeat

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Exit codes: LIVE 0, STALE 1, UNKNOWN 2.
const (
	ExitLive    = 0
	ExitStale   = 1
	ExitUnknown = 2
)

// TTLSeconds mirrors HEARTBEAT_TTL_MS in server/heartbeat.mjs.
const TTLSeconds = 60

// Defaults for the house cluster wrapper.
const (
	DefaultCmd       = "kubectlnukedev"
	DefaultNamespace = "dev"
	DefaultConfigMap = "claude-worker-heartbeats"
)

// Stamp is one fresh cluster worker.
type Stamp struct {
	SessionID  string  `json:"session_id"`
	AgeSeconds float64 `json:"age_seconds"`
	Refreshed  string  `json:"refreshed_at"`
}

// ClusterCmd is the wrapper name: SUPERVISOR_CLUSTER_CMD or the dev default.
func ClusterCmd() string {
	if value := os.Getenv("SUPERVISOR_CLUSTER_CMD"); value != "" {
		return value
	}
	return DefaultCmd
}

// ClusterNamespace is the namespace: SUPERVISOR_CLUSTER_NAMESPACE or the dev default.
func ClusterNamespace() string {
	if value := os.Getenv("SUPERVISOR_CLUSTER_NAMESPACE"); value != "" {
		return value
	}
	return DefaultNamespace
}

// ClusterConfigMap is the ConfigMap name: SUPERVISOR_CLUSTER_CONFIGMAP or the default.
func ClusterConfigMap() string {
	if value := os.Getenv("SUPERVISOR_CLUSTER_CONFIGMAP"); value != "" {
		return value
	}
	return DefaultConfigMap
}

// Runner runs one external command and returns stdout, stderr and exit code.
type Runner func(argv []string) (string, string, int, error)

func defaultRunner(argv []string) (string, string, int, error) {
	command := exec.Command(argv[0], argv[1:]...)
	var stdout, stderr strings.Builder
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		return "", "", 0, err
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	select {
	case err := <-done:
		code := 0
		if err != nil {
			if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
				code = exitErr.ExitCode()
			} else {
				return stdout.String(), stderr.String(), 0, err
			}
		}
		return stdout.String(), stderr.String(), code, nil
	case <-time.After(15 * time.Second):
		_ = command.Process.Kill()
		return "", "", 0, errors.New("timeout")
	}
}

// ReadStore returns fresh cluster stamps, or (nil, false) when the cluster did not answer.
// `[]` and `nil` are different answers and must stay so: `[]` is "the cluster answered, no
// worker is registered", `nil` is "the cluster did not answer".
func ReadStore(cmd, namespace, configmap string, ttl int, now time.Time, runner Runner) ([]Stamp, bool) {
	exe := cmd
	if exe == "" {
		exe = ClusterCmd()
	}
	if runner == nil {
		if _, err := exec.LookPath(exe); err != nil {
			return nil, false
		}
		runner = defaultRunner
	}
	cm := configmap
	if cm == "" {
		cm = ClusterConfigMap()
	}
	ns := namespace
	if ns == "" {
		ns = ClusterNamespace()
	}
	argv := []string{
		exe, "get", "configmap", cm, "-n", ns, "-o", "json", "--ignore-not-found",
	}
	stdout, _, code, err := runner(argv)
	if err != nil || code != 0 {
		return nil, false
	}
	body := strings.TrimSpace(stdout)
	if body == "" {
		return []Stamp{}, true
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(body), &obj); err != nil {
		return nil, false
	}
	data, _ := obj["data"].(map[string]any)

	out := []Stamp{}
	for sessionID, rawValue := range data {
		raw, ok := rawValue.(string)
		if !ok {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			continue
		}
		refreshed, ok := record["refreshedAt"].(string)
		if !ok {
			continue
		}
		at, err := parseRFC3339(refreshed)
		if err != nil {
			continue
		}
		age := now.Sub(at).Seconds()
		if age >= float64(ttl) || age < 0 {
			continue
		}
		out = append(out, Stamp{
			SessionID:  sessionID,
			AgeSeconds: math.Round(age*10) / 10,
			Refreshed:  refreshed,
		})
	}
	// ⚠️ Sorted, because Go's map iteration is randomized while Python's dict keeps the
	// JSON document's order. `--json` and the ambiguous-match message would otherwise
	// change between runs, and the parity fixture pins both.
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out, true
}

func parseRFC3339(value string) (time.Time, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return time.Time{}, errors.New("missing refreshedAt")
	}
	if trimmed, found := strings.CutSuffix(text, "Z"); found {
		text = trimmed + "+00:00"
	}
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}, err
	}
	return parsed, nil
}

// pyFloat renders a rounded age the way Python's str(float) does: always at least one
// decimal (`10.0`, not `10`).
func pyFloat(value float64) string {
	text := strconv.FormatFloat(value, 'f', 1, 64)
	return text
}

// Run is `cluster-heartbeat [--list] [--check SESSION_ID] [--ttl N] [--cmd CMD]
// [--namespace NS] [--configmap CM] [--json]`.
func Run(argv []string, out, errOut io.Writer) int {
	return RunWith(argv, out, errOut, nil, time.Now())
}

// RunWith is Run with the runner and clock injectable for tests.
func RunWith(argv []string, out, errOut io.Writer, runner Runner, now time.Time) int {
	list := false
	check := ""
	ttl := TTLSeconds
	cmd, namespace, configmap := "", "", ""
	jsonOut := false

	usage := func(message string) int {
		fmt.Fprintf(errOut, "usage: cluster-heartbeat [-h] [--list] [--check SESSION_ID] [--ttl TTL] [--cmd CMD] [--namespace NAMESPACE] [--configmap CONFIGMAP] [--json]\n")
		fmt.Fprintf(errOut, "cluster-heartbeat: error: %s\n", message)
		return 2
	}
	for index := 0; index < len(argv); index++ {
		name, inline, inlineSet := strings.Cut(argv[index], "=")
		value := func() (string, bool) {
			if inlineSet {
				return inline, true
			}
			if index+1 >= len(argv) {
				return "", false
			}
			index++
			return argv[index], true
		}
		switch name {
		case "--list":
			list = true
		case "--json":
			jsonOut = true
		case "--check":
			read, ok := value()
			if !ok {
				return usage("argument --check: expected one argument")
			}
			check = read
		case "--ttl":
			read, ok := value()
			if !ok {
				return usage("argument --ttl: expected one argument")
			}
			parsed, err := strconv.Atoi(read)
			if err != nil {
				return usage(fmt.Sprintf("argument --ttl: invalid int value: '%s'", read))
			}
			ttl = parsed
		case "--cmd":
			read, ok := value()
			if !ok {
				return usage("argument --cmd: expected one argument")
			}
			cmd = read
		case "--namespace":
			read, ok := value()
			if !ok {
				return usage("argument --namespace: expected one argument")
			}
			namespace = read
		case "--configmap":
			read, ok := value()
			if !ok {
				return usage("argument --configmap: expected one argument")
			}
			configmap = read
		default:
			return usage("unrecognized arguments: " + argv[index])
		}
	}
	_ = list

	stamps, reachable := ReadStore(cmd, namespace, configmap, ttl, now, runner)
	if !reachable {
		shownCmd := cmd
		if shownCmd == "" {
			shownCmd = ClusterCmd()
		}
		shownNS := namespace
		if shownNS == "" {
			shownNS = ClusterNamespace()
		}
		fmt.Fprintf(errOut, "UNKNOWN — cluster store unreadable (%s -n %s)\n", shownCmd, shownNS)
		return ExitUnknown
	}

	if check != "" {
		want := strings.ToLower(strings.TrimSpace(check))
		var matches []Stamp
		for _, stamp := range stamps {
			if strings.HasPrefix(strings.ToLower(stamp.SessionID), want) {
				matches = append(matches, stamp)
			}
		}
		if len(matches) == 0 {
			fmt.Fprintf(errOut, "STALE — no fresh cluster stamp matches %s\n", want)
			return ExitStale
		}
		if len(matches) > 1 {
			names := make([]string, 0, len(matches))
			for _, match := range matches {
				id := match.SessionID
				if len(id) > 12 {
					id = id[:12]
				}
				names = append(names, id)
			}
			fmt.Fprintf(errOut, "STALE — %d cluster stamps match %s, none uniquely: %s\n",
				len(matches), want, strings.Join(names, ", "))
			return ExitStale
		}
		fmt.Fprintf(out, "LIVE — %s  age %ss\n", matches[0].SessionID, pyFloat(matches[0].AgeSeconds))
		return ExitLive
	}

	if jsonOut {
		type jsonStamp struct {
			SessionID  string      `json:"session_id"`
			AgeSeconds json.Number `json:"age_seconds"`
			Refreshed  string      `json:"refreshed_at"`
		}
		payload := make([]jsonStamp, 0, len(stamps))
		for _, stamp := range stamps {
			payload = append(payload, jsonStamp{
				SessionID:  stamp.SessionID,
				AgeSeconds: json.Number(pyFloat(stamp.AgeSeconds)),
				Refreshed:  stamp.Refreshed,
			})
		}
		body, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			fmt.Fprintf(errOut, "cluster-heartbeat: %v\n", err)
			return ExitUnknown
		}
		fmt.Fprintln(out, string(body))
		return ExitLive
	}

	sort.SliceStable(stamps, func(i, j int) bool { return stamps[i].AgeSeconds < stamps[j].AgeSeconds })
	for _, stamp := range stamps {
		fmt.Fprintf(out, "%s  age %ss\n", stamp.SessionID, pyFloat(stamp.AgeSeconds))
	}
	if len(stamps) == 0 {
		shownNS := namespace
		if shownNS == "" {
			shownNS = ClusterNamespace()
		}
		shownCM := configmap
		if shownCM == "" {
			shownCM = ClusterConfigMap()
		}
		fmt.Fprintf(out, "no live cluster workers in %s/%s\n", shownNS, shownCM)
	}
	return ExitLive
}
