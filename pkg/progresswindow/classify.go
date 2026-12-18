// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/golang/glog"
)

// Thresholds.
const (
	loopMin          = 3
	readLoopMin      = 10
	runningFloor     = 120
	runningNoHistory = 600
	waitSlack        = 2.0
)

// GroupKey identifies one normalized call + result pair.
type GroupKey struct {
	Label  string
	Result string
}

// ClassifyBusy names the no-move subtype for a busy window.
func ClassifyBusy(groups map[GroupKey][]*Call, window, wrote []*Call) string {
	for _, calls := range groups {
		if len(calls) >= loopMin {
			return "LOOP"
		}
	}
	var edits []*Call
	for _, call := range window {
		if call.Name == "Edit" {
			edits = append(edits, call)
		}
	}
	for i, later := range edits {
		for _, earlier := range edits[:i] {
			a, b := earlier.Input, later.Input
			if inputEqual(a, "file_path", b, "file_path") &&
				inputEqual(a, "old_string", b, "new_string") &&
				inputEqual(a, "new_string", b, "old_string") {
				return "OSCILLATE"
			}
		}
	}
	if len(wrote) == 0 && len(window) >= readLoopMin {
		return "READ-LOOP"
	}
	return ""
}

func inputEqual(a map[string]any, aKey string, b map[string]any, bKey string) bool {
	av, aok := a[aKey]
	bv, bok := b[bKey]
	if !aok || !bok {
		return !aok && !bok
	}
	return fmt.Sprint(av) == fmt.Sprint(bv) && fmt.Sprintf("%T", av) == fmt.Sprintf("%T", bv)
}

func claudeWrapper() string {
	if value := os.Getenv("CLAUDE_WRAPPER_BIN"); value != "" {
		return value
	}
	return "/opt/homebrew/bin/claude-wrapper"
}

// Wait is the session's declared wait graded for the waiting verdicts.
type Wait struct {
	State     string  `json:"state"`
	Mechanism any     `json:"mechanism"`
	Ends      any     `json:"ends"`
	ExpectedS *int    `json:"expected_s"`
	Began     *string `json:"began"`
}

func runWrapper(args ...string) (int, string, string, error) {
	cmd := exec.Command(claudeWrapper(), args...) //nolint:gosec // G204: the installed wrapper and caller-supplied args
	var out, errBuf strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		return 0, "", "", err
	}
	timer := time.AfterFunc(60*time.Second, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	timer.Stop()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			glog.V(2).Infof("claude-wrapper %v failed: %v", args, err)
			return 0, out.String(), errBuf.String(), err
		}
	}
	glog.V(2).Infof("claude-wrapper %v exit=%d", args, code)
	return code, out.String(), errBuf.String(), nil
}

func latestClock(text string) *float64 {
	code, stdout, _, err := runWrapper("declared-wait", "--latest-clock", text)
	if err != nil || code != 0 || strings.TrimSpace(stdout) == "" {
		return nil
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(stdout), 64)
	if err != nil {
		return nil
	}
	return &value
}

func declaredWaitRecord(sid string, now float64) (any, error) {
	code, stdout, stderr, err := runWrapper("declared-wait", "--check", sid, "--now", pyFloatStr(now))
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, &UnknownError{Message: "declared-wait refused: " + strings.TrimSpace(stderr)}
	}
	text := stdout
	if strings.TrimSpace(text) == "" {
		text = "null"
	}
	decoded, ok := DecodeJSON(text)
	if !ok {
		return nil, &UnknownError{Message: "invalid declared-wait output"}
	}
	return decoded, nil
}

func pyFloatStr(value float64) string {
	if value == math.Trunc(value) {
		return strconv.FormatFloat(value, 'f', 1, 64)
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// WaitState grades the session's declared wait, or returns nil.
func WaitState(sid string, now time.Time) *Wait {
	record, err := declaredWaitRecord(sid, float64(now.UnixNano())/1e9)
	if err != nil {
		return nil
	}
	object, ok := record.(*JSONObject)
	if !ok || object == nil {
		return nil
	}
	state := "WAITING-STALE"
	if verdict, _ := object.value("verdict").(string); verdict == "declared" {
		state = "WAITING-OK"
	}
	began, hasBegan := numericValue(object.value("ts"))
	var expected *int
	endsText := ""
	if ends, ok := object.value("ends").(string); ok {
		endsText = ends
	}
	if clock := latestClock(endsText); clock != nil && hasBegan && *clock > began {
		value := int(*clock - began)
		expected = &value
		if state == "WAITING-OK" && float64(now.UnixNano())/1e9-began > waitSlack*float64(value) {
			state = "WAITING-STALE"
		}
	}
	var beganISO *string
	if hasBegan {
		formatted := ISO(time.Unix(int64(began), 0).UTC())
		beganISO = &formatted
	}
	return &Wait{
		State:     state,
		Mechanism: object.value("mechanism"),
		Ends:      object.value("ends"),
		ExpectedS: expected,
		Began:     beganISO,
	}
}

func numericValue(value any) (float64, bool) {
	switch v := value.(type) {
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}
