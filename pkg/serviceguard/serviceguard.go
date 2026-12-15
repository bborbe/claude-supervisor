// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package serviceguard is the standing resource guard for long-running local services:
// it reads each guarded service's footprint and CPU, compares them to the service's bar,
// and on a breach reopens the task row that owns the service — so the next drift is
// caught by the system instead of by the operator reading Activity Monitor.
//
// Three contracts are load-bearing and are why this is a port rather than a rewrite:
//
//   - **Footprint is `footprint -p`'s `phys_footprint`, never `ps -o rss`.** On macOS the
//     two diverge by more than an order of magnitude (measured 2026-11-02: 18 MB RSS
//     against 5,522 MB footprint), and every earlier reading that used RSS was wrong.
//   - **CPU is the MEDIAN of `CPU_SAMPLES` `ps -o pcpu=` readings**, never a point
//     reading. `pcpu` is the kernel's decaying recent average, so one read tracks the
//     last burst: measured 2026-12-12, a daemon swung 0.7 % → 361.7 % in a 20-minute
//     window with a 57.8 % median, and a point reading reopened a healthy row on every
//     burst.
//   - **`unknown` is a third answer, never rounded to `ok`.** A service whose pid or
//     footprint cannot be read prints `UNKNOWN`, because "within bounds" and "I could
//     not measure" must not render the same.
//
// With `--apply`, a breach reopens the owning task: a terminal row is set back to
// `phase: execution`, its `completed_date` cleared, and `status: in_progress` written
// LAST — that write is what ends the retry, so any earlier failure leaves the row
// terminal and the next round repeats the whole reopen.
//
// Exit codes: 0 — every service measured (OK or BREACH) and every reopen succeeded;
// 1 — any UNKNOWN reading, any REOPEN FAILED, or a REFUSED config.
package serviceguard

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// CPUSamples and CPUSampleIntervalSeconds are the statistic's definition, quoted in
	// the output line: an unstated sample count would let a one-sample "median" satisfy
	// the wording while leaving the flap exactly as it was.
	CPUSamples              = 5
	CPUSampleIntervalSecond = 2.0

	// StateOK, StateBreach, StateUnknown and StateOff are the four reading states.
	StateOK      = "OK"
	StateBreach  = "BREACH"
	StateUnknown = "UNKNOWN"
	StateOff     = "OFF"
)

// Runner runs one command and returns its stdout, or an error carrying the exit code.
// It is the seam the parity fixture drives.
type Runner func(cmd []string) (string, error)

// Sleep is injected so the fixture does not wait ten seconds per case.
type Sleep func(seconds float64)

// Instance is one process of a `match` entry, as measured.
type Instance struct {
	PID        int      `json:"pid"`
	Footprint  float64  `json:"footprint_mb"`
	CPUPercent *float64 `json:"cpu_pct"`
}

// Reading is one service's outcome.
type Reading struct {
	Label      string     `json:"label"`
	State      string     `json:"state"`
	PID        *int       `json:"pid"`
	Footprint  *float64   `json:"footprint_mb"`
	CPUPercent *float64   `json:"cpu_pct"`
	Reason     string     `json:"reason"`
	CPUStat    string     `json:"cpu_stat"`
	Instances  []Instance `json:"instances"`
	MaxPID     *int       `json:"max_footprint_pid"`
}

// Line renders the reading's one line.
func (r Reading) Line() string {
	switch r.State {
	case StateOff:
		return fmt.Sprintf("service-guard: %s OFF — %s", r.Label, r.Reason)
	case StateUnknown:
		return fmt.Sprintf("service-guard: %s UNKNOWN — %s", r.Label, r.Reason)
	}
	cpu := ""
	if r.CPUPercent != nil {
		stat := ""
		if r.CPUStat != "" {
			stat = " (" + r.CPUStat + ")"
		}
		cpu = fmt.Sprintf(" · cpu %.1f%%%s", *r.CPUPercent, stat)
	}
	tail := ""
	if r.Reason != "" {
		tail = " — " + r.Reason
	}
	if len(r.Instances) > 0 {
		word := "instances"
		if len(r.Instances) == 1 {
			word = "instance"
		}
		return fmt.Sprintf("service-guard: %s %s · %d %s · max footprint %.0f MB (pid %s)%s%s",
			r.Label, r.State, len(r.Instances), word, deref(r.Footprint), renderPID(r.MaxPID), cpu, tail)
	}
	return fmt.Sprintf("service-guard: %s %s · pid %s · footprint %.0f MB%s%s",
		r.Label, r.State, renderPID(r.PID), deref(r.Footprint), cpu, tail)
}

// DetailLines renders one line per instance, for a `match` entry's diagnosis.
func (r Reading) DetailLines() []string {
	out := make([]string, 0, len(r.Instances))
	for _, instance := range r.Instances {
		cpu := ""
		if instance.CPUPercent != nil {
			cpu = fmt.Sprintf(" · cpu %.1f%%", *instance.CPUPercent)
		}
		out = append(out, fmt.Sprintf("service-guard: %s · pid %d · footprint %.0f MB%s",
			r.Label, instance.PID, instance.Footprint, cpu))
	}
	return out
}

// deref renders a float the way the Python's `%.0f` does on a nil-safe value.
func deref(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

// renderPID renders an optional pid as the Python's f-string would: a number, or `None`.
func renderPID(pid *int) string {
	if pid == nil {
		return "None"
	}
	return strconv.Itoa(*pid)
}

// footprintPattern pulls `phys_footprint` out of `footprint -p` output.
var footprintPattern = regexp.MustCompile(`phys_footprint:\s*([\d,.]+)\s*(B|KB|MB|GB)\b`)

// pidPattern pulls the PID out of `launchctl list <label>` output.
var pidPattern = regexp.MustCompile(`"PID"\s*=\s*(\d+);`)

// units converts a `footprint` suffix to MB.
var units = map[string]float64{"B": 1.0 / (1024 * 1024), "KB": 1.0 / 1024, "MB": 1, "GB": 1024}

// ParseFootprintMB returns phys_footprint in MB from `footprint -p` output, or ok=false.
func ParseFootprintMB(text string) (float64, bool) {
	match := footprintPattern.FindStringSubmatch(text)
	if match == nil {
		return 0, false
	}
	// A grouped value (`5,522 MB`) must parse, not read UNKNOWN forever.
	value, err := strconv.ParseFloat(strings.ReplaceAll(match[1], ",", ""), 64)
	if err != nil {
		return 0, false
	}
	return value * units[match[2]], true
}

// ParseLaunchctlPID returns the PID from `launchctl list <label>` output.
func ParseLaunchctlPID(text string) (int, bool) {
	match := pidPattern.FindStringSubmatch(text)
	if match == nil {
		return 0, false
	}
	value, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, false
	}
	return value, true
}

// DisplayName is the name an entry is reported under.
func DisplayName(service map[string]any) string {
	if label, ok := service["label"].(string); ok && label != "" {
		return label
	}
	if name, ok := service["name"].(string); ok {
		return name
	}
	return "?"
}

// resolvePIDs returns every pid this entry guards, or none when nothing is running.
func resolvePIDs(service map[string]any, runner Runner) ([]int, error) {
	match, hasMatch := service["match"].(map[string]any)
	if hasMatch {
		pattern, _ := match["pgrep"].(string)
		out, err := runner([]string{"pgrep", "-f", pattern})
		if err != nil {
			// `pgrep` exits 1 when nothing matches; that is the zero-match case, not a
			// broken config. The caller turns an empty list into UNKNOWN, never OK.
			if exitCode(err) == 1 {
				return nil, nil
			}
			return nil, err
		}
		pids := []int{}
		for _, token := range strings.Fields(out) {
			if value, convErr := strconv.Atoi(token); convErr == nil {
				pids = append(pids, value)
			}
		}
		return pids, nil
	}
	label, _ := service["label"].(string)
	out, err := runner([]string{"launchctl", "list", label})
	if err != nil {
		return nil, err
	}
	if pid, ok := ParseLaunchctlPID(out); ok {
		return []int{pid}, nil
	}
	return nil, nil
}

// sampleCPU returns the per-pid medians and the median of the per-round sums.
//
// ⚠️ The bar is written against the AGGREGATE for a pattern entry, so each round's
// sample is the SUM across pids and the compared value is the median of those sums; a
// per-pid median is kept only for the detail lines.
func sampleCPU(pids []int, runner Runner, sleep Sleep) (map[int]float64, float64, error) {
	perPID := map[int][]float64{}
	for _, pid := range pids {
		perPID[pid] = nil
	}
	sums := make([]float64, 0, CPUSamples)
	for round := 0; round < CPUSamples; round++ {
		if round > 0 {
			sleep(CPUSampleIntervalSecond)
		}
		roundSum := 0.0
		for _, pid := range pids {
			out, err := runner([]string{"ps", "-o", "pcpu=", "-p", strconv.Itoa(pid)})
			if err != nil {
				return nil, 0, err
			}
			value, convErr := strconv.ParseFloat(strings.TrimSpace(out), 64)
			if convErr != nil {
				return nil, 0, convErr
			}
			perPID[pid] = append(perPID[pid], value)
			roundSum += value
		}
		sums = append(sums, roundSum)
	}
	medians := map[int]float64{}
	for pid, values := range perPID {
		medians[pid] = median(values)
	}
	return medians, median(sums), nil
}

// median mirrors Python's `statistics.median`: the middle value, or the mean of the two
// middle values for an even count.
func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64{}, values...)
	sort.Float64s(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}

// Measure reads one service.
func Measure(service map[string]any, runner Runner, sleep Sleep) Reading {
	label := DisplayName(service)
	// OFF is a deliberate state, not a failure: a service stopped on purpose must not
	// read UNKNOWN (exit 1) every round — an always-red guard trains the operator to
	// ignore it.
	if enabled, present := service["enabled"].(bool); present && !enabled {
		return Reading{Label: label, State: StateOff, Reason: "disabled in config"}
	}
	pids, err := resolvePIDs(service, runner)
	if err != nil {
		return Reading{Label: label, State: StateUnknown, Reason: "pid lookup failed: " + err.Error()}
	}
	if len(pids) == 0 {
		if match, ok := service["match"].(map[string]any); ok {
			pattern, _ := match["pgrep"].(string)
			return Reading{Label: label, State: StateUnknown,
				Reason: fmt.Sprintf("no process matched '%s'", pattern)}
		}
		return Reading{Label: label, State: StateUnknown, Reason: "not running (no PID)"}
	}
	instances := make([]Instance, 0, len(pids))
	for _, pid := range pids {
		out, runErr := runner([]string{"footprint", "-p", strconv.Itoa(pid)})
		if runErr != nil {
			return Reading{Label: label, State: StateUnknown, PID: intPtr(pid),
				Reason: "footprint failed: " + runErr.Error()}
		}
		footprint, ok := ParseFootprintMB(out)
		if !ok {
			return Reading{Label: label, State: StateUnknown, PID: intPtr(pid),
				Reason: "no phys_footprint line"}
		}
		instances = append(instances, Instance{PID: pid, Footprint: footprint})
	}
	// The footprint limb stays a SINGLE `footprint -p` reading per pid — it is the
	// expensive instrument — so CPU sampling is its own pass afterwards.
	var cpuMedian *float64
	cpuStat := ""
	if _, wantsCPU := service["max_cpu_pct"]; wantsCPU {
		perPID, aggregate, cpuErr := sampleCPU(pids, runner, sleep)
		if cpuErr != nil {
			return Reading{Label: label, State: StateUnknown, PID: intPtr(pids[0]),
				Footprint: floatPtr(instances[0].Footprint),
				Reason:    "ps failed: " + cpuErr.Error()}
		}
		for index := range instances {
			value := perPID[instances[index].PID]
			instances[index].CPUPercent = &value
		}
		cpuMedian = &aggregate
		cpuStat = fmt.Sprintf("median of %d samples @ %gs", CPUSamples, CPUSampleIntervalSecond)
	}
	worst := instances[0]
	for _, instance := range instances {
		if instance.Footprint > worst.Footprint {
			worst = instance
		}
	}
	over := []string{}
	if limit, ok := number(service["max_footprint_mb"]); ok && worst.Footprint > limit {
		over = append(over, fmt.Sprintf("footprint %.0f MB > %s MB", worst.Footprint, trimNumber(limit)))
	}
	if cpuMedian != nil {
		if limit, ok := number(service["max_cpu_pct"]); ok && *cpuMedian > limit {
			over = append(over, fmt.Sprintf("cpu %.1f%% > %s%%", *cpuMedian, trimNumber(limit)))
		}
	}
	state := StateOK
	if len(over) > 0 {
		state = StateBreach
	}
	if _, isMatch := service["match"].(map[string]any); isMatch {
		return Reading{Label: label, State: state, Footprint: floatPtr(worst.Footprint),
			CPUPercent: cpuMedian, CPUStat: cpuStat, Reason: strings.Join(over, "; "),
			Instances: instances, MaxPID: intPtr(worst.PID)}
	}
	only := instances[0]
	return Reading{Label: label, State: state, PID: intPtr(only.PID),
		Footprint: floatPtr(only.Footprint), CPUPercent: only.CPUPercent, CPUStat: cpuStat,
		Reason: strings.Join(over, "; ")}
}

// intPtr and floatPtr keep the JSON nulls the Python's `Optional` fields produce.
func intPtr(value int) *int          { return &value }
func floatPtr(value float64) *float64 { return &value }

// number reads a JSON number, refusing a bool (which is an int in Go's type switch).
func number(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	}
	return 0, false
}

// trimNumber renders a bar the way the Python's f-string does: `150`, not `150.0`.
func trimNumber(value float64) string {
	if value == math.Trunc(value) {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// exitCode extracts a command's exit status from a runner error.
func exitCode(err error) int {
	type coded interface{ ExitCode() int }
	if value, ok := err.(coded); ok {
		return value.ExitCode()
	}
	return -1
}

// errWriter is the small surface Run needs; kept here so the package has no io import
// beyond the signature.
var _ = io.Discard

// asJSON marshals with the Python's separators and no HTML escaping.
func asJSON(payload any) (string, error) {
	var builder strings.Builder
	encoder := json.NewEncoder(&builder)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		return "", err
	}
	return strings.TrimRight(builder.String(), "\n"), nil
}

// osExists reports whether the path exists, for the no-config branch.
func osExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
