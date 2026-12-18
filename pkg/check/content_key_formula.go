// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	// contentKeyFormulaHome is the file whose clause (1) is the key derivation's prose home.
	contentKeyFormulaHome = "agents/goal-drive.md"
	// contentKeyFormulaClauseOpen is the clause's own opening words.
	contentKeyFormulaClauseOpen = "**The cache — re-audit only what changed.**"
	// contentKeyFormulaAlgorithm and contentKeyFormulaTruncation must appear in one sentence.
	contentKeyFormulaAlgorithm  = "sha256"
	contentKeyFormulaTruncation = "16 hex"
	// contentKeyFormulaExclusionOpens is the sentence anchor for the excluded-field list.
	contentKeyFormulaExclusionOpens = "The excluded fields are"
	// contentKeyFormulaCutIsTheRule states the cut as a rule rather than a list.
	contentKeyFormulaCutIsTheRule = "the fields whose value the audit does not read"
	// contentKeyFormulaPhaseStays keeps status:/phase: in the key.
	contentKeyFormulaPhaseStays = "status:` and `phase:` are NOT excluded"
	// contentKeyFormulaBlockExtent is the multi-line YAML block the deletion must take.
	contentKeyFormulaBlockExtent = "continuation block"
	// contentKeyFormulaMechanism is the raw-byte removal mechanism the clause pins.
	contentKeyFormulaMechanism = "no YAML parse, no re-serialisation, no newline normalisation"
	// contentKeyFormulaSingleHomeCall names the call that computes the key.
	contentKeyFormulaSingleHomeCall = "--content-keys"
	// contentKeyFormulaSingleHomeRule says the derivation is not the reader's to write.
	contentKeyFormulaSingleHomeRule = "never derived by you"
	// contentKeyFormulaScriptHome is the Go implementation holding the derivation.
	contentKeyFormulaScriptHome = "pkg/managerpredispatch/contentkey.go"
	// contentKeyFormulaScriptHex is the truncation the implementation must apply.
	contentKeyFormulaScriptHex = 16
	// contentKeyFormulaReaderTimeout is the constants reader's timeout.
	contentKeyFormulaReaderTimeout = 30 * time.Second
)

var (
	// contentKeyFormulaExcluded are the excluded fields as the clause must name them.
	contentKeyFormulaExcluded = []string{"mode:", "last_auto_resume", "claude_session_id", "metrics_sessions"}
	// contentKeyFormulaScriptExcluded are the excluded fields as the constants reader returns them.
	contentKeyFormulaScriptExcluded = []string{"mode", "last_auto_resume", "claude_session_id", "metrics_sessions"}
	// contentKeyFormulaClauseBound finds the following `**(2)` heading that bounds clause (1).
	contentKeyFormulaClauseBound = regexp.MustCompile(`\n\n\*\*\([0-9]`)
)

// contentKeyFormulaSplitSentences reproduces Python's re.split(r"(?<=\.)\s+", text): split at
// every period followed by whitespace, keeping the period in the preceding sentence and
// consuming the whitespace run.
func contentKeyFormulaSplitSentences(text string) []string {
	runes := []rune(text)
	sentences := make([]string, 0, 4)
	start := 0
	for i := 0; i < len(runes); i++ {
		if runes[i] != '.' {
			continue
		}
		j := i + 1
		for j < len(runes) && unicode.IsSpace(runes[j]) {
			j++
		}
		if j == i+1 {
			continue
		}
		sentences = append(sentences, string(runes[start:i+1]))
		start = j
		i = j - 1
	}
	sentences = append(sentences, string(runes[start:]))
	return sentences
}

// contentKeyFormulaSentencesContaining returns every sentence carrying token.
func contentKeyFormulaSentencesContaining(text, token string) []string {
	out := []string{}
	for _, s := range contentKeyFormulaSplitSentences(text) {
		if strings.Contains(s, token) {
			out = append(out, s)
		}
	}
	return out
}

// contentKeyFormulaExclusionSentences returns every sentence opening with the exclusion anchor.
func contentKeyFormulaExclusionSentences(text string) []string {
	return contentKeyFormulaSentencesContaining(text, contentKeyFormulaExclusionOpens)
}

// contentKeyFormulaPyRepr renders a JSON-decoded value the way Python's repr does, because
// the failure messages carry the tuple/int reprs.
func contentKeyFormulaPyRepr(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return "None"
	case bool:
		if t {
			return "True"
		}
		return "False"
	case json.Number:
		s := t.String()
		if strings.ContainsAny(s, ".eE") {
			if f, err := t.Float64(); err == nil {
				out := fmt.Sprintf("%g", f)
				if !strings.ContainsAny(out, ".eE") {
					out += ".0"
				}
				return out
			}
		}
		return s
	case string:
		return "'" + strings.ReplaceAll(t, "'", `\'`) + "'"
	case []interface{}:
		parts := make([]string, len(t))
		for i, item := range t {
			parts[i] = contentKeyFormulaPyRepr(item)
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)"
		}
		return "(" + strings.Join(parts, ", ") + ")"
	default:
		return fmt.Sprintf("%v", v)
	}
}

// contentKeyFormulaStringTuple renders a []string as a Python tuple repr.
func contentKeyFormulaStringTuple(items []string) string {
	vals := make([]interface{}, len(items))
	for i, s := range items {
		vals[i] = s
	}
	return contentKeyFormulaPyRepr(vals)
}

// contentKeyFormulaCheck returns the failure strings for the tree at root. Empty means pass.
func contentKeyFormulaCheck(root string) []string {
	path := filepath.Join(root, filepath.FromSlash(contentKeyFormulaHome))
	if _, err := os.Stat(path); err != nil {
		return []string{fmt.Sprintf("%s: the key derivation's home is missing", contentKeyFormulaHome)}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return []string{fmt.Sprintf("%s: cannot read the key derivation's home: %v", contentKeyFormulaHome, err)}
	}
	text := batch10NormalizeNewlines(string(data))

	if !strings.Contains(text, contentKeyFormulaClauseOpen) {
		return []string{fmt.Sprintf(
			"%s: clause (1) no longer opens with '%s' — this check is stale, fix it before trusting a pass",
			contentKeyFormulaHome, contentKeyFormulaClauseOpen)}
	}

	start := strings.Index(text, contentKeyFormulaClauseOpen)
	rest := text[start:]
	bound := contentKeyFormulaClauseBound.FindStringIndex(rest)
	if bound == nil {
		return []string{fmt.Sprintf(
			"%s: clause (1) has no following `**(2)` heading to bound it — this check is stale. "+
				"Without the bound the window widens to the rest of the file, so every assertion "+
				"below could be satisfied by a later clause and the check would report green "+
				"against text that is not the clause it guards. Fix the bound before trusting a pass",
			contentKeyFormulaHome)}
	}
	clause := rest[:bound[0]]

	failures := []string{}
	failures = contentKeyFormulaCheckClause(clause, failures)
	failures = contentKeyFormulaCheckConstants(root, failures)
	return failures
}

// contentKeyFormulaClauseRequirement is one literal the clause must carry and the failure
// reported when it is missing.
type contentKeyFormulaClauseRequirement struct {
	token   string
	failure string
}

// contentKeyFormulaClauseRequirements lists the clause's literal assertions in the order the
// Python script reports them.
func contentKeyFormulaClauseRequirements() []contentKeyFormulaClauseRequirement {
	return []contentKeyFormulaClauseRequirement{
		{
			token: contentKeyFormulaCutIsTheRule,
			failure: fmt.Sprintf(
				"%s clause (1): the cut is not stated as *the fields whose value the audit does "+
					"not read* — without the rule the four names read as a sample, and the next "+
					"reader extends them to everything a tick writes", contentKeyFormulaHome),
		},
		{
			token: contentKeyFormulaPhaseStays,
			failure: fmt.Sprintf(
				"%s clause (1): the clause no longer says `status:` / `phase:` are NOT excluded — "+
					"excluding them freezes a row's verdict label across an approval, since a `phase` "+
					"move from `todo` to `planning` is what turns `✅ Ready for approval` into `🚀 Ready`",
				contentKeyFormulaHome),
		},
		{
			token: contentKeyFormulaBlockExtent,
			failure: fmt.Sprintf(
				"%s clause (1): the removal no longer states a *%s* — `metrics_sessions` is a "+
					"multi-line YAML block, so dropping only its key line leaves the indented "+
					"`- session_id:` entries in the key, and those uuids change on every worker run: "+
					"the key churns per tick and the exclusion buys nothing",
				contentKeyFormulaHome, contentKeyFormulaBlockExtent),
		},
		{
			token: contentKeyFormulaMechanism,
			failure: fmt.Sprintf(
				"%s clause (1): the removal no longer pins its *mechanism* — without `%s` a later "+
					"edit can swap raw byte deletion for a YAML parse-and-re-serialise, which "+
					"disagrees on CRLF, on the blank line a deleted entry leaves behind, on quoted "+
					"and multi-line values, and on a trailing newline, while every other assertion "+
					"here stays green", contentKeyFormulaHome, contentKeyFormulaMechanism),
		},
		{
			token: contentKeyFormulaSingleHomeCall,
			failure: fmt.Sprintf(
				"%s clause (1): the clause does not name `%s` — without the call a leg has no "+
					"implementation to reach for and writes its own, which is the per-leg drift "+
					"measured on 2026-10-12 (a `mode:`-only exclusion against this clause's four "+
					"fields) while every other assertion here stayed green",
				contentKeyFormulaHome, contentKeyFormulaSingleHomeCall),
		},
		{
			token: contentKeyFormulaSingleHomeRule,
			failure: fmt.Sprintf(
				"%s clause (1): the clause no longer says the derivation is `%s` — a call that "+
					"reads as an option is one a leg may skip",
				contentKeyFormulaHome, contentKeyFormulaSingleHomeRule),
		},
	}
}

// contentKeyFormulaCheckClause runs assertions (a)-(g) against the clause text.
func contentKeyFormulaCheckClause(clause string, failures []string) []string {
	failures = contentKeyFormulaCheckAlgorithm(clause, failures)
	failures = contentKeyFormulaCheckExclusions(clause, failures)
	for _, req := range contentKeyFormulaClauseRequirements() {
		if !strings.Contains(clause, req.token) {
			failures = append(failures, req.failure)
		}
	}
	return failures
}

// contentKeyFormulaCheckAlgorithm asserts (a)+(b): sha256 and 16 hex in one sentence.
func contentKeyFormulaCheckAlgorithm(clause string, failures []string) []string {
	if contentKeyFormulaAlgorithmInOneSentence(clause) {
		return failures
	}
	return append(failures, fmt.Sprintf(
		"%s clause (1): no single sentence states both `%s` and `%s` — a home without an "+
			"algorithm, or an algorithm without its truncation, is one each leg finishes itself, "+
			"which is the drift this guards (three truncation lengths were measured on disk 2026-10-06)",
		contentKeyFormulaHome, contentKeyFormulaAlgorithm, contentKeyFormulaTruncation))
}

// contentKeyFormulaCheckExclusions asserts (c): every excluded field appears in a sentence
// opening with the exclusion anchor.
func contentKeyFormulaCheckExclusions(clause string, failures []string) []string {
	exclusions := contentKeyFormulaExclusionSentences(clause)
	if len(exclusions) == 0 {
		return append(failures, fmt.Sprintf(
			"%s clause (1): no sentence opens with '%s', so the excluded-field list has been "+
				"reworded or removed — this check is stale, fix it before trusting a pass",
			contentKeyFormulaHome, contentKeyFormulaExclusionOpens))
	}
	for _, field := range contentKeyFormulaExcluded {
		if !contentKeyFormulaAnySentenceContains(exclusions, field) {
			failures = append(failures, fmt.Sprintf(
				"%s clause (1): the exclusion sentence omits `%s` — an excluded field the "+
					"clause does not name is a field the next leg hashes anyway",
				contentKeyFormulaHome, field))
		}
	}
	return failures
}

// contentKeyFormulaAnySentenceContains reports whether any sentence carries token.
func contentKeyFormulaAnySentenceContains(sentences []string, token string) bool {
	for _, s := range sentences {
		if strings.Contains(s, token) {
			return true
		}
	}
	return false
}

// contentKeyFormulaAlgorithmInOneSentence reports whether some sentence carries both the
// algorithm token and the truncation token.
func contentKeyFormulaAlgorithmInOneSentence(clause string) bool {
	for _, s := range contentKeyFormulaSentencesContaining(clause, contentKeyFormulaAlgorithm) {
		if strings.Contains(s, contentKeyFormulaTruncation) {
			return true
		}
	}
	return false
}

// contentKeyFormulaCheckConstants runs assertion (h): the Go derivation home exists and its
// constants reader reports the expected exclusion set and truncation.
func contentKeyFormulaCheckConstants(root string, failures []string) []string {
	scriptPath := filepath.Join(root, filepath.FromSlash(contentKeyFormulaScriptHome))
	if _, err := os.Stat(scriptPath); err != nil {
		return append(failures, fmt.Sprintf("%s: the derivation's single home is missing", contentKeyFormulaScriptHome))
	}
	wrapper := os.Getenv("CLAUDE_WRAPPER_BIN")
	if wrapper == "" {
		wrapper = "claude-wrapper"
	}
	stdout, stderrText, exitCode, runErr := contentKeyFormulaRunConstantsReader(wrapper)
	if runErr != nil {
		return append(failures, fmt.Sprintf("%s: cannot run the constants reader: %v", contentKeyFormulaScriptHome, runErr))
	}
	if exitCode != 0 {
		detail := strings.TrimSpace(stderrText)
		if detail == "" {
			detail = strings.TrimSpace(stdout)
		}
		return append(failures, fmt.Sprintf(
			"%s: the constants reader exited %d: %s", contentKeyFormulaScriptHome, exitCode, detail))
	}
	payload := map[string]interface{}{}
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		return append(failures, fmt.Sprintf(
			"%s: the constants reader output is not JSON: %v", contentKeyFormulaScriptHome, err))
	}
	return contentKeyFormulaCheckPayload(payload, failures)
}

// contentKeyFormulaRunConstantsReader executes the wrapper's constants query.
func contentKeyFormulaRunConstantsReader(wrapper string) (string, string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), contentKeyFormulaReaderTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, wrapper, "manager-predispatch", "--content-key-constants")
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return outBuf.String(), errBuf.String(), exitErr.ExitCode(), nil
		}
		return outBuf.String(), errBuf.String(), 0, err
	}
	return outBuf.String(), errBuf.String(), 0, nil
}

// contentKeyFormulaCheckPayload compares the reader's JSON constants against the expected pair.
func contentKeyFormulaCheckPayload(payload map[string]interface{}, failures []string) []string {
	excludedVal := interface{}([]interface{}{})
	if v, ok := payload["excluded"]; ok {
		excludedVal = v
	}
	gotList, isList := excludedVal.([]interface{})
	excludedMatches := isList && len(gotList) == len(contentKeyFormulaScriptExcluded)
	if excludedMatches {
		for i, item := range gotList {
			s, ok := item.(string)
			if !ok || s != contentKeyFormulaScriptExcluded[i] {
				excludedMatches = false
				break
			}
		}
	}
	if !excludedMatches {
		failures = append(failures, fmt.Sprintf(
			"%s: CONTENT_KEY_EXCLUDED is %s, not %s — the implementation's exclusion set and "+
				"the clause's list are the two halves of one contract, and a drift between them "+
				"is the 2026-10-12 defect",
			contentKeyFormulaScriptHome,
			contentKeyFormulaPyRepr(excludedVal),
			contentKeyFormulaStringTuple(contentKeyFormulaScriptExcluded)))
	}

	var hexVal interface{}
	if v, ok := payload["hex"]; ok {
		hexVal = v
	}
	hexMatches := false
	if num, ok := hexVal.(json.Number); ok {
		if f, err := num.Float64(); err == nil && f == float64(contentKeyFormulaScriptHex) {
			hexMatches = true
		}
	}
	if !hexMatches {
		failures = append(failures, fmt.Sprintf(
			"%s: CONTENT_KEY_HEX is %s, not %d — a key written at one length can never match "+
				"another, so a drifted subject re-audits every one of its rows",
			contentKeyFormulaScriptHome, contentKeyFormulaPyRepr(hexVal), contentKeyFormulaScriptHex))
	}
	return failures
}

// runContentKeyFormula ports scripts/check-content-key-formula.py: agents/goal-drive.md
// clause (1) must state the content_key derivation, and the Go implementation's constants
// must agree with it.
func runContentKeyFormula(root string, args []string, stdout, stderr io.Writer) int {
	failures := contentKeyFormulaCheck(root)
	if len(failures) > 0 {
		for _, f := range failures {
			fmt.Fprintf(stderr, "  content-key-formula FAIL: %s\n", f)
		}
		return 1
	}
	fmt.Fprintf(stdout,
		"  content-key-formula ok: %s clause (1) states the derivation (sha256[:16]), names "+
			"all %d excluded fields, states the cut as a rule, keeps `status:` / `phase:` in the "+
			"key, and pins the removal to a raw-byte line deletion that takes each key's "+
			"continuation block with it and parses no YAML\n",
		contentKeyFormulaHome, len(contentKeyFormulaExcluded))
	return 0
}
