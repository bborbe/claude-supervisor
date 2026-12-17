// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package progresswindow

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

var (
	selfPattern   = regexp.MustCompile(`progress-window\.py\b.*--session`)
	bashSink      = regexp.MustCompile(`\d*>\s*/dev/null|\d*>&\d`)
	bashWrite     = regexp.MustCompile(`(^|[;&|(]\s*|\bthen\s+|\bdo\s+)(git\s+(commit|push|add|mv|rm|merge|rebase|reset|checkout|switch|tag|stash|worktree\s+add)|mv|rm|cp|mkdir|touch|tee|ln|install|npm\s+install|make|vault-cli\s+\S+\s+(set|complete|clear|add|approve))\b|>|\bsed\s+-i|\bperl\s+-\w*i`)
	shaToken      = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`)
	shaTokenFull  = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	boxToken      = regexp.MustCompile(`\b((?:SC|DoD)\d+)\b`)
	pathToken     = regexp.MustCompile("`([^`\\s]*/[^`\\s]*)`")
	checkboxStrip = regexp.MustCompile(`^-?\s*\[[ xX/]\]\s*`)
	coverageToken = regexp.MustCompile(`^\[?((?:SC|DoD)\d+)\b\]?`)
)

// Call is one transcript tool call.
type Call struct {
	ID       string
	Name     string
	Input    map[string]any
	TS       time.Time
	ResultTS *time.Time
	Result   string
}

// Calls preserves the Python dict's insertion order.
type Calls struct {
	Order []string
	ByID  map[string]*Call
}

// Values returns the calls in insertion order.
func (c *Calls) Values() []*Call {
	out := make([]*Call, 0, len(c.Order))
	for _, id := range c.Order {
		if call, ok := c.ByID[id]; ok {
			out = append(out, call)
		}
	}
	return out
}

func pyStrerror(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.ENOENT:
			return "No such file or directory"
		case syscall.EACCES:
			return "Permission denied"
		case syscall.EISDIR:
			return "Is a directory"
		case syscall.ENOTDIR:
			return "Not a directory"
		}
		return errno.Error()
	}
	return err.Error()
}

// FindTranscripts returns every transcript for the id, one per inode.
func FindTranscripts(projects, session string) ([]string, error) {
	pattern := filepath.Join(projects, "*", session+".jsonl")
	paths, _ := filepath.Glob(pattern)
	sort.Strings(paths)
	seen := map[[2]uint64]bool{}
	var kept []string
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return nil, &UnknownError{Message: "transcript unreadable: " + path + " (" + pyStrerror(err) + ")"}
		}
		sys, ok := info.Sys().(*syscall.Stat_t)
		key := [2]uint64{}
		if ok {
			key = [2]uint64{uint64(sys.Dev), uint64(sys.Ino)} //nolint:gosec // G115: identity key, not a size
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			resolved = path
		}
		kept = append(kept, resolved)
	}
	return kept, nil
}

// LoadCalls loads tool calls keyed by id, and the first timestamp any record carries.
func LoadCalls(paths []string) (*Calls, *time.Time, error) {
	calls := &Calls{ByID: map[string]*Call{}}
	var first *time.Time
	for _, path := range paths {
		if err := loadTranscriptFile(path, calls, &first); err != nil {
			return nil, nil, err
		}
	}
	return calls, first, nil
}

func loadTranscriptFile(path string, calls *Calls, first **time.Time) error {
	handle, err := os.Open(path)
	if err != nil {
		return &UnknownError{Message: "transcript unreadable: " + path + " (" + pyStrerror(err) + ")"}
	}
	defer handle.Close()
	scanner := bufio.NewScanner(handle)
	scanner.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	for scanner.Scan() {
		record, ok := DecodeJSON(scanner.Text())
		if !ok {
			continue
		}
		recordObj, ok := record.(*JSONObject)
		if !ok || truthyJSON(recordObj.value("isSidechain")) {
			continue
		}
		stamp, err := ParseTS(recordObj.value("timestamp"))
		if err != nil || stamp == nil {
			continue
		}
		if *first == nil || stamp.Before(**first) {
			copied := *stamp
			*first = &copied
		}
		processRecord(recordObj, stamp, calls)
	}
	return nil
}

func processRecord(record *JSONObject, stamp *time.Time, calls *Calls) {
	kind, _ := record.value("type").(string)
	if kind != "assistant" && kind != "user" {
		return
	}
	contentObj, _ := record.value("message").(*JSONObject)
	if contentObj == nil {
		return
	}
	items, ok := contentObj.value("content").([]any)
	if !ok {
		return
	}
	for _, item := range items {
		itemObj, ok := item.(*JSONObject)
		if !ok {
			continue
		}
		applyContentItem(kind, itemObj, stamp, calls)
	}
}

func applyContentItem(kind string, item *JSONObject, stamp *time.Time, calls *Calls) {
	itemType, _ := item.value("type").(string)
	if kind == "assistant" && itemType == "tool_use" && truthyJSON(item.value("id")) {
		id, _ := item.value("id").(string)
		if _, exists := calls.ByID[id]; exists {
			return
		}
		name, _ := item.value("name").(string)
		input, _ := item.value("input").(*JSONObject)
		calls.Order = append(calls.Order, id)
		calls.ByID[id] = &Call{ID: id, Name: name, Input: objectToMap(input), TS: *stamp}
		return
	}
	if kind == "user" && itemType == "tool_result" {
		id, _ := item.value("tool_use_id").(string)
		call, ok := calls.ByID[id]
		if ok && call.ResultTS == nil {
			call.ResultTS = stamp
			sum := sha256.Sum256([]byte(PyJSON(item.value("content"), true, true)))
			call.Result = hex.EncodeToString(sum[:])
		}
	}
}

func objectToMap(object *JSONObject) map[string]any {
	if object == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(object.Keys))
	for _, key := range object.Keys {
		out[key] = object.Values[key]
	}
	return out
}

// Label normalizes a call for repeat detection.
func Label(call *Call) string {
	if call.Name == "Bash" {
		command, _ := call.Input["command"].(string)
		return strings.Join(strings.Fields(command), " ")
	}
	return call.Name + " " + PyJSON(call.Input, true, true)
}

// IsSelf reports whether the call is the script's own invocation.
func IsSelf(call *Call) bool {
	if call.Name != "Bash" {
		return false
	}
	command, _ := call.Input["command"].(string)
	return selfPattern.MatchString(command)
}

// IsWrite reports whether the call writes.
func IsWrite(call *Call) bool {
	if WriteTools[call.Name] {
		return true
	}
	if call.Name == "Bash" {
		command, _ := call.Input["command"].(string)
		return bashWrite.MatchString(bashSink.ReplaceAllString(command, ""))
	}
	return false
}

// WrittenPaths returns the paths a write call names.
func WrittenPaths(call *Call) []string {
	var paths []string
	for _, key := range []string{"file_path", "notebook_path"} {
		if value, ok := call.Input[key].(string); ok {
			paths = append(paths, value)
		}
	}
	return paths
}

// FindRegistry returns the session registry record, or nil.
func FindRegistry(sessions, session string) *JSONObject {
	paths, _ := filepath.Glob(filepath.Join(sessions, "*.json"))
	sort.Strings(paths)
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		data, ok := DecodeJSON(string(raw))
		if !ok {
			continue
		}
		object, ok := data.(*JSONObject)
		if !ok {
			continue
		}
		if sessionID, _ := object.value("sessionId").(string); sessionID == session {
			return object
		}
	}
	return nil
}

// Git runs git in root and returns exit code and stdout.
func Git(root string, args ...string) (int, string) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = 1
		}
	}
	return code, string(out)
}

var topLevelCache = map[string]*string{}

// Toplevel returns the git toplevel for a path, or nil.
func Toplevel(path string) *string {
	expanded := expandUser(path)
	abs, err := filepath.Abs(expanded)
	if err != nil {
		abs = expanded
	}
	if cached, ok := topLevelCache[abs]; ok {
		return cached
	}
	here := abs
	for {
		if info, err := os.Stat(here); err == nil && info.IsDir() {
			break
		}
		parent := filepath.Dir(here)
		if parent == here {
			topLevelCache[abs] = nil
			return nil
		}
		here = parent
	}
	code, out := Git(here, "rev-parse", "--show-toplevel")
	trimmed := strings.TrimSpace(out)
	var result *string
	if code == 0 && trimmed != "" {
		resolved, err := filepath.EvalSymlinks(trimmed)
		if err != nil {
			resolved = trimmed
		}
		result = &resolved
	}
	topLevelCache[abs] = result
	return result
}

func expandUser(path string) string {
	if strings.HasPrefix(path, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, path[2:])
	}
	return path
}

// Show returns the file content at a revision, or nil.
func Show(root, rev, rel string) *string {
	code, out := Git(root, "show", rev+":"+rel)
	if code != 0 {
		return nil
	}
	return &out
}

// CommitTime returns the full sha and commit time for a rev, or nils.
func CommitTime(root, sha string) (*string, *time.Time) {
	code, out := Git(root, "show", "-s", "--format=%H\t%cI", sha+"^{commit}")
	if code != 0 || !strings.Contains(out, "\t") {
		return nil, nil
	}
	parts := strings.SplitN(strings.TrimSpace(out), "\t", 2)
	stamp, err := ParseTS(parts[1])
	if err != nil || stamp == nil {
		return nil, nil
	}
	full := parts[0]
	return &full, stamp
}

// LastRevBefore returns the last revision before stamp touching rel, or nil.
func LastRevBefore(root string, stamp time.Time, rel string) *string {
	code, out := Git(root, "rev-list", "-1", "--before="+ISO(stamp), "HEAD", "--", rel)
	trimmed := strings.TrimSpace(out)
	if code != 0 || trimmed == "" {
		return nil
	}
	return &trimmed
}

// Commit is one commit inside the window.
type Commit struct {
	SHA  string
	When time.Time
}

// CommitsBetween returns commits in the window, oldest first.
func CommitsBetween(root string, since, until time.Time, rel *string) ([]Commit, error) {
	args := []string{"log", "--no-merges", "--format=%H\t%cI", "--since=" + ISO(since), "--until=" + ISO(until)}
	if rel != nil {
		args = append(args, "--", *rel)
	}
	code, out := Git(root, args...)
	if code != 0 {
		return nil, &UnknownError{Message: "git log failed in " + root}
	}
	var rows []Commit
	for _, line := range splitLines(out) {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		when, err := ParseTS(parts[1])
		if err != nil || when == nil {
			continue
		}
		if !when.Before(since) && !when.After(until) {
			rows = append(rows, Commit{SHA: parts[0], When: *when})
		}
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}

// truthyJSON mirrors Python truthiness for decoded JSON values.
func truthyJSON(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case json.Number:
		f, err := v.Float64()
		return err == nil && f != 0
	case *JSONObject:
		return len(v.Keys) > 0
	case map[string]any:
		return len(v) > 0
	case []any:
		return len(v) > 0
	default:
		return true
	}
}

// pyJoin mirrors os.path.join for the absolute-rel edge case.
func pyJoin(root, rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(root, rel)
}
