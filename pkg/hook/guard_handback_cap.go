// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// handbackCapBytes is the ≤ 1 KB cap docs/handback-contract.md sets for a leg's
// hand-back. Measured in bytes, as the check measures it.
const handbackCapBytes = 1024

// handbackCapMaxRefusals is how many times one agent run may be refused before
// the guard lets the call through, so that no agent is stuck at its last step.
const handbackCapMaxRefusals = 2

// handbackCapAgents are the agents whose own definition states the ≤ 1 KB cap for
// their hand-back (agents/*.md). A bare name and the plugin-scoped
// "supervisor:<name>" both match.
var handbackCapAgents = map[string]bool{
	"fleet-drive":           true,
	"fleet-round":           true,
	"fleet-sweep-reader":    true,
	"goal-drive":            true,
	"goal-spawn-reader":     true,
	"goal-sweep-reader":     true,
	"round-readings-reader": true,
	"topic-sweep-reader":    true,
	"worker-drive-reader":   true,
}

// HandbackCapGuard refuses a SubagentHandback message over the 1 KB cap for the
// agents whose definition states that cap.
//
// The refusal names the size, the cap and what to do. At most two refusals per
// agent run; the third call is allowed and logged, so no agent is stuck at its
// last step. Every error, an unknown or missing agent type and an unreadable
// input allow the call — this guard is a size guard, not a permission guard.
type HandbackCapGuard struct{}

// NewHandbackCapGuard returns the hand-back size guard.
func NewHandbackCapGuard() *HandbackCapGuard { return &HandbackCapGuard{} }

// Name names the guard.
func (g *HandbackCapGuard) Name() string { return "handback-cap" }

// Applies reports whether this is a PreToolUse call of SubagentHandback.
func (g *HandbackCapGuard) Applies(input Input) bool {
	return input.HookEventName == EventPreToolUse && input.ToolName == "SubagentHandback"
}

// Evaluate refuses an oversized hand-back from a capped agent, up to two
// refusals per agent run.
func (g *HandbackCapGuard) Evaluate(input Input) Decision {
	if !handbackCapAgentType(input.AgentType) {
		return Decision{}
	}
	message, ok := handbackCapMessage(input.ToolInput)
	if !ok {
		return Decision{}
	}
	size := len(message)
	if size <= handbackCapBytes {
		return Decision{}
	}
	key := input.AgentID
	if key == "" {
		key = input.SessionID
	}
	if key == "" {
		return Decision{}
	}
	dir := handbackCapDir()
	refusals, ok := handbackCapRefusals(dir, key)
	if !ok {
		return Decision{}
	}
	if refusals >= handbackCapMaxRefusals {
		handbackCapLogAllowed(dir, key, input.AgentType, size, refusals)
		return Decision{}
	}
	if !handbackCapWriteRefusals(dir, key, refusals+1) {
		return Decision{}
	}
	return DenyDecision(handbackCapReason(size))
}

// handbackCapAgentType reports whether an agent_type is one whose definition
// states the ≤ 1 KB cap. The bare name and the plugin-scoped name both match.
func handbackCapAgentType(agentType string) bool {
	name := agentType
	if i := strings.LastIndex(name, ":"); i >= 0 {
		if name[:i] != "supervisor" {
			return false
		}
		name = name[i+1:]
	}
	return handbackCapAgents[name]
}

// handbackCapMessage reads the message of a SubagentHandback tool input.
func handbackCapMessage(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var payload struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", false
	}
	return payload.Message, true
}

// handbackCapReason is the denial text: the size, the cap and what to do.
func handbackCapReason(size int) string {
	return "Blocked: this SubagentHandback message is " + strconv.Itoa(size) + " bytes; the hand-back cap is " +
		strconv.Itoa(handbackCapBytes) + " bytes.\n\n" +
		"Send the verdict lines only — drop everything else, for example an Artifacts list. " +
		"Artifact paths stay in the payload file, not in the hand-back. " +
		"Retry with a message of at most " + strconv.Itoa(handbackCapBytes) + " bytes."
}

// handbackCapDir is the state directory. HOOK_HANDBACK_CAP_DIR overrides it so a
// test never writes to the operator's real state.
func handbackCapDir() string {
	if dir := os.Getenv("HOOK_HANDBACK_CAP_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(os.Getenv("HOME"), ".claude", "state", "handback-cap")
}

// handbackCapKeyFile is the refusal-count file for one agent run.
func handbackCapKeyFile(dir, key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, hex.EncodeToString(sum[:16])+".count")
}

// handbackCapRefusals reads how many times this agent run was refused, 0 when
// the file does not exist.
func handbackCapRefusals(dir, key string) (int, bool) {
	data, err := os.ReadFile(handbackCapKeyFile(dir, key)) //#nosec G304 -- a hashed name under the state dir
	if err != nil {
		if os.IsNotExist(err) {
			return 0, true
		}
		return 0, false
	}
	n := 0
	for _, c := range strings.TrimSpace(string(data)) {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// handbackCapWriteRefusals stores the refusal count for this agent run.
func handbackCapWriteRefusals(dir, key string, n int) bool {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return false
	}
	return os.WriteFile(handbackCapKeyFile(dir, key), []byte(strconv.Itoa(n)+"\n"), 0o600) == nil
}

// handbackCapLogAllowed records the call let through after the refusal limit,
// so the oversized hand-back is visible even though it was allowed.
func handbackCapLogAllowed(dir, key, agentType string, size, refusals int) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return
	}
	record, err := json.Marshal(map[string]any{
		"ts":         time.Now().UTC().Format(time.RFC3339),
		"agent_key":  key,
		"agent_type": agentType,
		"bytes":      size,
		"cap":        handbackCapBytes,
		"refusals":   refusals,
		"decision":   "allowed-after-cap",
	})
	if err != nil {
		return
	}
	f, err := os.OpenFile( //#nosec G304 G703 -- the state dir's own log
		filepath.Join(dir, "allowed.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.Write(append(record, '\n'))
}
