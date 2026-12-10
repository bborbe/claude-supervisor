package check

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The hand-back contract's ≤ 1 KB cap, asserted rather than described.
//
// docs/handback-contract.md says a leg returns ≤ 1 KB and the detail goes to the payload.
// This measures the authored shape by default; --transcript / --transcript-dir measure a
// live round. The lines the contract declares variable are never counted against the cap.
//
// ⚠️ An absent hand-back is a FAILURE, not 0 B.

const (
	handbackSizeMaxBytes = 1024
	handbackSizeTool     = "SubagentHandback"
)

// handbackSizeVariable maps a leg name to the line prefixes the contract declares variable.
// Empty: every hand-back must fit its cap whole.
var handbackSizeVariable = map[string][]string{}

var (
	handbackSizeRoundID = regexp.MustCompile(`(?i)\bround[\s=]\d{6,}`)
	handbackSizeFences  = regexp.MustCompile("(?s)```[a-z]*\n(.*?)```")
)

// handbackSizeFence returns every fenced block under `**Hand-back**`, joined, or false when
// there is not one. All fences, not the first: a leg may split its counts and its per-row
// lines across two blocks.
func handbackSizeFence(text string) (string, bool) {
	const marker = "**Hand-back**"
	idx := indexOf(text, marker)
	if idx < 0 {
		return "", false
	}
	rest := text[idx+len(marker):]
	if end := indexOf(rest, "</output_format>"); end >= 0 {
		rest = rest[:end]
	}
	blocks := handbackSizeFences.FindAllStringSubmatch(rest, -1)
	if len(blocks) == 0 {
		return "", false
	}
	parts := make([]string, len(blocks))
	for i, b := range blocks {
		parts[i] = b[1]
	}
	return strings.Join(parts, "\n"), true
}

// handbackSizeFixedBytes is the byte length of fence minus its declared variable lines.
func handbackSizeFixedBytes(fence string, variable []string) int {
	lines := strings.Split(fence, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var kept []string
	for _, ln := range lines {
		trimmed := strings.TrimLeft(ln, " \t\r")
		skip := false
		for _, p := range variable {
			if strings.HasPrefix(trimmed, p) {
				skip = true
				break
			}
		}
		if !skip {
			kept = append(kept, ln)
		}
	}
	joined := strings.TrimRight(strings.Join(kept, "\n"), "\n")
	return len([]byte(joined))
}

// handbackSizeAssistantBlocks yields every content block of every assistant record, in order.
func handbackSizeAssistantBlocks(path string) ([]map[string]interface{}, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var blocks []map[string]interface{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var record map[string]interface{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		if record["type"] != "assistant" {
			continue
		}
		message, ok := record["message"].(map[string]interface{})
		if !ok {
			continue
		}
		content, ok := message["content"].([]interface{})
		if !ok {
			continue
		}
		for _, block := range content {
			if m, ok := block.(map[string]interface{}); ok {
				blocks = append(blocks, m)
			}
		}
	}
	return blocks, scanner.Err()
}

// handbackSizeAssistantTexts keeps the non-empty text blocks.
func handbackSizeAssistantTexts(blocks []map[string]interface{}) []string {
	var texts []string
	for _, block := range blocks {
		if block["type"] != "text" {
			continue
		}
		text, _ := block["text"].(string)
		if strings.TrimSpace(text) != "" {
			texts = append(texts, text)
		}
	}
	return texts
}

// handbackSizeToolMessages keeps the non-empty `SubagentHandback` message inputs.
func handbackSizeToolMessages(blocks []map[string]interface{}) []string {
	var messages []string
	for _, block := range blocks {
		if block["type"] != "tool_use" || block["name"] != handbackSizeTool {
			continue
		}
		input, ok := block["input"].(map[string]interface{})
		if !ok {
			continue
		}
		message, ok := input["message"].(string)
		if ok && strings.TrimSpace(message) != "" {
			messages = append(messages, message)
		}
	}
	return messages
}

// handbackSizeEmittedReading returns the emitted hand-back's byte size, or false and the
// reason there is none.
func handbackSizeEmittedReading(path string, variable []string) (int, bool, string, error) {
	blocks, err := handbackSizeAssistantBlocks(path)
	if err != nil {
		return 0, false, "", err
	}
	texts := handbackSizeAssistantTexts(blocks)
	toolMessages := handbackSizeToolMessages(blocks)
	if len(texts) == 0 && len(toolMessages) == 0 {
		return 0, false, "no assistant text block and no SubagentHandback call", nil
	}
	var sizes []int
	for _, text := range texts {
		if _, ok := handbackSizeFence(text); ok || handbackSizeRoundID.MatchString(text) {
			sizes = append(sizes, handbackSizeFixedBytes(text, variable))
		}
	}
	for _, message := range toolMessages {
		sizes = append(sizes, handbackSizeFixedBytes(message, variable))
	}
	if len(sizes) > 0 {
		max := sizes[0]
		for _, size := range sizes[1:] {
			if size > max {
				max = size
			}
		}
		return max, true, "emitted hand-back found", nil
	}
	return 0, false, fmt.Sprintf(
		"no `**Hand-back**` fence and no round-id block in %d assistant text block(s), "+
			"and no %s call", len(texts), handbackSizeTool), nil
}

// handbackSizeTranscriptReadings measures every delegate transcript under directory.
func handbackSizeTranscriptReadings(directory, agentType string) ([]string, []string) {
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return nil, []string{fmt.Sprintf("%s: not a directory — nothing was measured", directory)}
	}
	variable := handbackSizeVariable[agentType]
	var readings, failures []string
	matched := 0
	entries, _ := filepath.Glob(filepath.Join(directory, "*.jsonl"))
	sort.Strings(entries)
	for _, transcript := range entries {
		meta := strings.TrimSuffix(transcript, ".jsonl") + ".meta.json"
		if _, statErr := os.Stat(meta); statErr == nil {
			declared := ""
			if data, readErr := os.ReadFile(meta); readErr == nil {
				var m map[string]interface{}
				if json.Unmarshal(data, &m) == nil {
					if s, ok := m["agentType"].(string); ok {
						declared = s
					}
				}
			}
			if declared != "" && declared != agentType {
				continue
			}
		}
		matched++
		size, ok, reason, readErr := handbackSizeEmittedReading(transcript, variable)
		if readErr != nil {
			failures = append(failures, fmt.Sprintf("%s: unreadable (%T)", filepath.Base(transcript), readErr))
			continue
		}
		if !ok {
			failures = append(failures, fmt.Sprintf(
				"%s: %s — an absent hand-back is a failure, not 0 B", filepath.Base(transcript), reason))
			continue
		}
		readings = append(readings, fmt.Sprintf("%s=%dB", filepath.Base(transcript), size))
		if size > handbackSizeMaxBytes {
			failures = append(failures, fmt.Sprintf(
				"%s: emitted hand-back is %d B over its %d B cap",
				filepath.Base(transcript), size, handbackSizeMaxBytes))
		}
	}
	if matched == 0 {
		failures = append(failures, fmt.Sprintf(
			"%s: no transcript matched agent type %q — an empty set is a failure, not a clean zero",
			directory, agentType))
	}
	return readings, failures
}

// handbackSizeOptions holds the parsed flags.
type handbackSizeOptions struct {
	transcript     string
	transcriptDir  string
	agentType      string
	haveTranscript bool
	haveDir        bool
}

// parseHandbackSizeArgs parses --transcript / --transcript-dir / --agent-type.
func parseHandbackSizeArgs(args []string) (handbackSizeOptions, bool) {
	opts := handbackSizeOptions{agentType: "supervisor:fleet-round"}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--transcript":
			if i+1 >= len(args) {
				return opts, false
			}
			i++
			opts.transcript = args[i]
			opts.haveTranscript = true
		case "--transcript-dir":
			if i+1 >= len(args) {
				return opts, false
			}
			i++
			opts.transcriptDir = args[i]
			opts.haveDir = true
		case "--agent-type":
			if i+1 >= len(args) {
				return opts, false
			}
			i++
			opts.agentType = args[i]
		default:
			return opts, false
		}
	}
	if opts.haveTranscript && opts.haveDir {
		return opts, false
	}
	return opts, true
}

// runHandbackSize is the `handback-size` check.
func runHandbackSize(root string, args []string, stdout, stderr io.Writer) int {
	opts, ok := parseHandbackSizeArgs(args)
	if !ok {
		fmt.Fprintln(stderr, "usage: check-handback-size [--transcript PATH | --transcript-dir DIR] [--agent-type TYPE]")
		return 2
	}

	if opts.haveTranscript {
		if info, err := os.Stat(opts.transcript); err != nil || info.IsDir() {
			fmt.Fprintf(stderr, "handback-size FAILED: %s: not a file\n", opts.transcript)
			return 1
		}
		size, found, reason, err := handbackSizeEmittedReading(opts.transcript, handbackSizeVariable[opts.agentType])
		if err != nil {
			fmt.Fprintf(stderr, "handback-size FAILED: %s: %v\n", opts.transcript, err)
			return 1
		}
		if !found {
			fmt.Fprintf(stderr,
				"handback-size FAILED: %s: %s — an absent hand-back is a failure, not 0 B\n",
				filepath.Base(opts.transcript), reason)
			return 1
		}
		if size > handbackSizeMaxBytes {
			fmt.Fprintf(stderr,
				"handback-size FAILED: %s: emitted hand-back is %d B over its %d B cap\n",
				filepath.Base(opts.transcript), size, handbackSizeMaxBytes)
			return 1
		}
		fmt.Fprintf(stdout, "handback-size ok: %s=%dB (emitted)\n", filepath.Base(opts.transcript), size)
		return 0
	}

	if opts.haveDir {
		readings, failures := handbackSizeTranscriptReadings(opts.transcriptDir, opts.agentType)
		if len(failures) > 0 {
			fmt.Fprintf(stderr, "handback-size FAILED: %d transcript problem(s)\n", len(failures))
			for _, failure := range failures {
				fmt.Fprintf(stderr, "  - %s\n", failure)
			}
			return 1
		}
		fmt.Fprintf(stdout, "handback-size ok: %d emitted hand-back(s) under %d B — %s\n",
			len(readings), handbackSizeMaxBytes, strings.Join(readings, ", "))
		return 0
	}

	names := make([]string, 0, len(handbackLegs))
	for name := range handbackLegs {
		names = append(names, name)
	}
	sort.Strings(names)
	var failures, readings []string
	for _, name := range names {
		leg := handbackLegs[name]
		agentPath := filepath.Join(root, leg.agent)
		data, err := os.ReadFile(agentPath)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: missing — %s's hand-back cannot be measured", leg.agent, name))
			continue
		}
		fence, ok := handbackSizeFence(string(data))
		if !ok {
			failures = append(failures, fmt.Sprintf("%s: no `**Hand-back**` fenced block — nothing to measure", leg.agent))
			continue
		}
		size := handbackSizeFixedBytes(fence, handbackSizeVariable[name])
		readings = append(readings, fmt.Sprintf("%s=%dB", name, size))
		if size > handbackSizeMaxBytes {
			failures = append(failures, fmt.Sprintf(
				"%s: hand-back is %d B over its %d B cap (fixed lines only) — move detail to the "+
					"payload, or declare the variable lines in this script's VARIABLE map",
				leg.agent, size, handbackSizeMaxBytes))
		}
	}
	if len(failures) > 0 {
		fmt.Fprintf(stderr, "handback-size FAILED: %d problem(s)\n", len(failures))
		for _, failure := range failures {
			fmt.Fprintf(stderr, "  - %s\n", failure)
		}
		return 1
	}
	fmt.Fprintf(stdout, "handback-size ok: %d leg(s) under %d B — %s\n",
		len(readings), handbackSizeMaxBytes, strings.Join(readings, ", "))
	return 0
}
