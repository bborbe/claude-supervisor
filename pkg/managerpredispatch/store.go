// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bborbe/claude-supervisor/pkg/sweepgate"
)

// encodePythonJSON renders a value exactly as Python's json.dump(..., indent=N)
// does: insertion-ordered objects, two/one-space indent, ensure_ascii escapes.
func encodePythonJSON(value any, indent int) string {
	var builder strings.Builder
	writePythonJSON(&builder, value, indent, 0)
	return builder.String()
}

func writePythonJSON(builder *strings.Builder, value any, indent, level int) {
	switch typed := value.(type) {
	case nil:
		builder.WriteString("null")
	case bool:
		if typed {
			builder.WriteString("true")
		} else {
			builder.WriteString("false")
		}
	case string:
		builder.WriteString(pyJSONString(typed))
	case int:
		builder.WriteString(strconv.Itoa(typed))
	case int64:
		builder.WriteString(strconv.FormatInt(typed, 10))
	case json.Number:
		builder.WriteString(typed.String())
	case float64:
		builder.WriteString(pyJSONFloat(typed))
	case []string:
		items := make([]any, len(typed))
		for i, item := range typed {
			items[i] = item
		}
		writePythonJSONArray(builder, items, indent, level)
	case []any:
		writePythonJSONArray(builder, typed, indent, level)
	case *jsonObject:
		writePythonJSONObject(builder, typed, indent, level)
	default:
		builder.WriteString(pyJSONString(fmt.Sprint(typed)))
	}
}

func writePythonJSONArray(builder *strings.Builder, items []any, indent, level int) {
	if len(items) == 0 {
		builder.WriteString("[]")
		return
	}
	builder.WriteString("[\n")
	pad := strings.Repeat(" ", indent*(level+1))
	for index, item := range items {
		builder.WriteString(pad)
		writePythonJSON(builder, item, indent, level+1)
		if index < len(items)-1 {
			builder.WriteByte(',')
		}
		builder.WriteByte('\n')
	}
	builder.WriteString(strings.Repeat(" ", indent*level))
	builder.WriteByte(']')
}

func writePythonJSONObject(builder *strings.Builder, object *jsonObject, indent, level int) {
	if object.len() == 0 {
		builder.WriteString("{}")
		return
	}
	builder.WriteString("{\n")
	pad := strings.Repeat(" ", indent*(level+1))
	for index, key := range object.keys {
		builder.WriteString(pad)
		builder.WriteString(pyJSONString(key))
		builder.WriteString(": ")
		writePythonJSON(builder, object.vals[key], indent, level+1)
		if index < len(object.keys)-1 {
			builder.WriteByte(',')
		}
		builder.WriteByte('\n')
	}
	builder.WriteString(strings.Repeat(" ", indent*level))
	builder.WriteByte('}')
}

// pyJSONFloat renders a float the way Python's json encoder (float.__repr__)
// does for the magnitudes this store carries.
func pyJSONFloat(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "NaN"
	}
	absolute := math.Abs(value)
	var text string
	if absolute != 0 && (absolute < 1e-4 || absolute >= 1e16) {
		text = strconv.FormatFloat(value, 'e', -1, 64)
	} else {
		text = strconv.FormatFloat(value, 'f', -1, 64)
	}
	if !strings.ContainsAny(text, ".eE") {
		text += ".0"
	}
	return text
}

func parseBusy(object *jsonObject) map[string]busyStamp {
	out := map[string]busyStamp{}
	if object == nil {
		return out
	}
	value, ok := object.get("busy_since")
	if !ok || value == nil {
		return out
	}
	busy, ok := value.(*jsonObject)
	if !ok {
		return out
	}
	for _, name := range busy.keys {
		entry, ok := busy.vals[name].(*jsonObject)
		if !ok {
			continue
		}
		stamp := busyStamp{}
		if sinceValue, ok := entry.get("since"); ok {
			stamp.Since = jsonFloat(sinceValue)
		}
		if progress, ok := entry.get("progress"); ok {
			stamp.Progress = pyString(progress)
		}
		out[name] = stamp
	}
	return out
}

func jsonFloat(value any) float64 {
	switch typed := value.(type) {
	case json.Number:
		number, _ := strconv.ParseFloat(typed.String(), 64)
		return number
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	default:
		return 0
	}
}

func (e *gateEnv) loadState(subject string) *jsonObject {
	data, err := readFileWithLegacy(e.statePath(subject))
	if err != nil {
		return newJSONObject()
	}
	parsed, err := parseJSONValue(e.ctx, data)
	if err != nil {
		return newJSONObject()
	}
	object, ok := parsed.(*jsonObject)
	if !ok {
		return newJSONObject()
	}
	return object
}

func (e *gateEnv) loadStored(subject string) (*string, string, *string) {
	path := e.statePath(subject)
	if !existsWithLegacy(path) {
		reason := "first run — no state file"
		return nil, "", &reason
	}
	raw, err := readFileWithLegacy(path)
	if err != nil {
		reason := "state unreadable (" + err.Error() + ")"
		return nil, "", &reason
	}
	parsed, err := parseJSONValue(e.ctx, raw)
	if err != nil {
		reason := "state parse error (" + err.Error() + ")"
		return nil, "", &reason
	}
	object, ok := parsed.(*jsonObject)
	if !ok {
		reason := "state parse error (no digest key)"
		return nil, "", &reason
	}
	digestValue, hasDigest := object.get("digest")
	if !hasDigest {
		reason := "state parse error (no digest key)"
		return nil, "", &reason
	}
	tableValue, _ := object.get("table")
	table := ""
	if tableValue != nil {
		if text, ok := tableValue.(string); ok {
			table = text
		}
	}
	if strings.TrimSpace(table) == "" {
		reason := "state has no stored table"
		return nil, "", &reason
	}
	digest := pyString(digestValue)
	return &digest, table, nil
}

// saveStored mirrors Python `save_stored`.
func (e *gateEnv) saveStored(
	subject, branch, digest, table string,
	tracked []*task,
	busy map[string]busyStamp,
	bucketSets any,
	recordedAt *string,
) error {
	payload := newJSONObject()
	payload.set("subject", subject)
	payload.set("branch", branch)
	payload.set("digest", digest)
	payload.set("table", stripLinks(table))
	payload.set("members", len(tracked))
	busyObject := newJSONObject()
	busyNames := make([]string, 0, len(busy))
	for name := range busy {
		busyNames = append(busyNames, name)
	}
	sort.Strings(busyNames)
	for _, name := range busyNames {
		stamp := busy[name]
		entry := newJSONObject()
		entry.set("since", stamp.Since)
		entry.set("progress", stamp.Progress)
		busyObject.set(name, entry)
	}
	payload.set("busy_since", busyObject)
	payload.set("live_digest", e.liveDigestOf(tracked, time.Now()))
	parked := []any{}
	for _, name := range e.parkedNames(tracked) {
		parked = append(parked, name)
	}
	payload.set("parked", parked)
	deferred := []any{}
	for _, name := range e.deferredNames(tracked, time.Now()) {
		deferred = append(deferred, name)
	}
	payload.set("deferred", deferred)
	payload.set("actionable", e.actionableSignature(tracked, time.Now()))
	if recordedAt != nil {
		payload.set("recorded_at", *recordedAt)
	} else {
		payload.set("recorded_at", pyTimeISO(float64(time.Now().UnixNano())/1e9))
	}
	if bucketSets != nil {
		payload.set("bucket_sets", bucketSets)
	}
	path := e.statePath(subject)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(encodePythonJSON(payload, 2)); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// advanceRecordedAt rewrites only the store's recorded_at stamp, keeping every
// other field as stored. A no-change `--save` uses it: the provenance gate
// (agents/goal-drive.md clause (0)(b)) compares a handed recorded_at with the
// store's own, and a stamp left at the prior tick holds a correct row on a
// mismatch. A full saveStored rewrite would drop a stored bucket_sets when
// this tick staged none, so only the stamp moves.
func (e *gateEnv) advanceRecordedAt(subject string, recordedAt *string) error {
	path := e.statePath(subject)
	data, err := readFileWithLegacy(path)
	if err != nil {
		return err
	}
	parsed, err := parseJSONValue(e.ctx, data)
	if err != nil {
		return err
	}
	object, ok := parsed.(*jsonObject)
	if !ok {
		return errorsErrorf(e.ctx, "state file is not a JSON object")
	}
	stamp := pyTimeISO(nowSeconds())
	if recordedAt != nil {
		stamp = *recordedAt
	}
	object.set("recorded_at", stamp)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(encodePythonJSON(object, 2)); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (e *gateEnv) snapshotTasks(
	tracked []*task,
	buckets map[string]string,
	now time.Time,
	prev map[string]snapshotTaskPrevious,
) *jsonObject {
	tasks := newJSONObject()
	for _, item := range tracked {
		entry := newJSONObject()
		entry.set("status", item.Status)
		entry.set("phase", item.Phase)
		entry.set("session", item.Session)
		liveness := item.Liveness
		if liveness == "" {
			liveness = livenessNone
		}
		entry.set("liveness", liveness)
		entry.set("stuck", item.Stuck)
		entry.set("progress_hash", item.ProgressHash)
		// attention-controller's sweep gate classifier reads this snapshot as
		// its log change clock (`sweepGateApplyLogChangeClock`): it keeps
		// progress_changed_at while the hash is unchanged and resets it to now
		// when the hash moved. A snapshot written without the field resets the
		// clock on every manager round, so a log-backed stuck session would
		// never be reported stuck.
		if item.HasLog {
			entry.set("progress_changed_at", taskProgressChangedAt(prev[item.Name], item, now))
		}
		entry.set("met", item.Met)
		// ⚠️ The sweep gate classifier reads this snapshot too: it emits the
		// `defer due` transition on a row crossing from deferred to due. A
		// snapshot written without the bit would erase the crossing between two
		// gate ticks, so the predispatch snapshot carries the same field. Use
		// sweepgate.IsDeferred itself — the function the gate classifier reads —
		// so the writer and reader agree on every defer_date shape.
		entry.set("deferred", sweepgate.IsDeferred(now, sweepgate.Task{DeferDate: item.DeferDate}))
		// bucket is the bucket KEY this row held at snapshot time, read from
		// this tick's classifier rows. The sweep reader's delta compares it
		// with the next tick's rows so a bucket move driven by a liveness
		// change alone (no task-file write) is named instead of reading
		// `no change`. An empty value means the classifier rows were not
		// available this tick; the delta reports that as uncomputable.
		entry.set("bucket", buckets[item.Name])
		tasks.set(item.Name, entry)
	}
	return tasks
}

// snapshotTaskPrevious is the prior snapshot entry the log change clock reads:
// the progress hash it carried and the change instant it recorded.
type snapshotTaskPrevious struct {
	ProgressHash      string
	ProgressChangedAt string
}

// taskProgressChangedAt is the log file's change clock as the shared snapshot
// carries it, matching attention-controller's sweepGateApplyLogChangeClock:
// the previous snapshot's value while the progress hash is unchanged, now when
// it moved or on first sight. RFC3339Nano — libtime.DateTime.String()'s format,
// which is what the controller writes and parses.
func taskProgressChangedAt(previous snapshotTaskPrevious, item *task, now time.Time) string {
	if previous.ProgressChangedAt != "" && previous.ProgressHash == item.ProgressHash {
		if _, err := time.Parse(time.RFC3339Nano, previous.ProgressChangedAt); err == nil {
			return previous.ProgressChangedAt
		}
	}
	return now.Format(time.RFC3339Nano)
}

// readLoopSnapshotPrevious reads the shared snapshot's per-task entries before
// the snapshot is overwritten. A missing or unreadable snapshot is empty: the
// clock then starts at now, the same answer the controller gives on a first
// sighting.
func (e *gateEnv) readLoopSnapshotPrevious(path string) map[string]snapshotTaskPrevious {
	out := map[string]snapshotTaskPrevious{}
	data, err := readFileWithLegacy(path)
	if err != nil {
		return out
	}
	parsed, err := parseJSONValue(e.ctx, data)
	if err != nil {
		return out
	}
	root, ok := parsed.(*jsonObject)
	if !ok {
		return out
	}
	tasksValue, ok := root.get("tasks")
	if !ok {
		return out
	}
	tasks, ok := tasksValue.(*jsonObject)
	if !ok {
		return out
	}
	for _, name := range tasks.keys {
		entryValue, _ := tasks.get(name)
		entry, ok := entryValue.(*jsonObject)
		if !ok {
			continue
		}
		hashValue, _ := entry.get("progress_hash")
		stampValue, _ := entry.get("progress_changed_at")
		out[name] = snapshotTaskPrevious{
			ProgressHash:      snapshotString(hashValue),
			ProgressChangedAt: snapshotString(stampValue),
		}
	}
	return out
}

// snapshotString reads a decoded JSON scalar as a string; anything that is not
// a string reads as empty.
func snapshotString(value any) string {
	text, _ := value.(string)
	return text
}

// classifierRowBuckets reads this tick's classifier rows and maps each task
// name to its bucket key. A missing or unreadable rows file yields an empty
// map: the snapshot then records no bucket for any row, which the delta reads
// as uncomputable rather than as unchanged.
func (e *gateEnv) classifierRowBuckets(subject string) map[string]string {
	out := map[string]string{}
	raw, err := readFileWithLegacy(classifierRowsPath(subject))
	if err != nil {
		return out
	}
	var artifact classifierRowsArtifact
	if err := json.Unmarshal(raw, &artifact); err != nil {
		return out
	}
	for _, row := range artifact.Rows {
		if row.Name != "" {
			out[row.Name] = row.Bucket
		}
	}
	return out
}

// saveLoopSnapshot mirrors Python `save_loop_snapshot`.
func (e *gateEnv) saveLoopSnapshot(
	vault, subject string,
	tracked []*task,
	buckets map[string]string,
	recordedAt *string,
) (string, error) {
	path := e.loopSnapshotPath(vault, subject)
	prev := e.readLoopSnapshotPrevious(path)
	payload := newJSONObject()
	if recordedAt != nil {
		payload.set("recorded_at", *recordedAt)
	} else {
		payload.set("recorded_at", pyTimeISO(float64(time.Now().UnixNano())/1e9))
	}
	payload.set("writer", "claude-wrapper manager-predispatch")
	payload.set("fail_open", nil)
	payload.set("events", []any{})
	payload.set("tasks", e.snapshotTasks(tracked, buckets, time.Now(), prev))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, err
	}
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return path, err
	}
	if _, err := file.WriteString(encodePythonJSON(payload, 1)); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return path, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return path, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return path, err
	}
	return path, nil
}

// printProvenance mirrors Python `print_provenance`.
func (e *gateEnv) printProvenance(subject, vault string, bucketsStaged bool, stdout io.Writer) {
	carries := "no bucket sets staged this tick"
	if bucketsStaged {
		carries = "bucket_sets"
	}
	fmt.Fprintf(stdout, "  store:    %s  (recorded_at source, %s)\n", e.statePath(subject), carries)
	fmt.Fprintf(stdout, "  snapshot: %s  (row source)\n", e.loopSnapshotPath(vault, subject))
}

const stdinWaitSeconds = 5

// readStdinBounded mirrors Python `read_stdin_bounded`: nil means no EOF within
// the timeout.
func readStdinBounded(ctx context.Context, stdin io.Reader, timeout time.Duration) *string {
	type result struct {
		text string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		data, err := io.ReadAll(stdin)
		ch <- result{text: string(data), err: err}
	}()
	select {
	case out := <-ch:
		if out.err != nil {
			empty := ""
			return &empty
		}
		return &out.text
	case <-time.After(timeout):
		return nil
	case <-ctx.Done():
		return nil
	}
}

// openAskedOfYou mirrors Python `open_asked_of_you`.
func (e *gateEnv) openAskedOfYou() []*jsonObject {
	sid := envOr("CLAUDE_CODE_SESSION_ID", "")
	if sid == "" {
		return []*jsonObject{}
	}
	data, err := readFirstExisting(
		filepath.Join(e.openItemsDir, sid+".json"),
		legacyJoin(e.legacyOpenItemsDir, sid+".json"),
	)
	if err != nil {
		return []*jsonObject{}
	}
	parsed, err := parseJSONValue(e.ctx, data)
	if err != nil {
		return []*jsonObject{}
	}
	root, ok := parsed.(*jsonObject)
	if !ok {
		return []*jsonObject{}
	}
	itemsValue, ok := root.get("items")
	if !ok || itemsValue == nil {
		return []*jsonObject{}
	}
	items, ok := itemsValue.([]any)
	if !ok {
		return []*jsonObject{}
	}
	out := []*jsonObject{}
	for _, raw := range items {
		item, ok := raw.(*jsonObject)
		if !ok {
			continue
		}
		if jsonStringField(item, "kind") == "asked-of-you" && jsonStringField(item, "state") == "open" {
			out = append(out, item)
		}
	}
	return out
}

// renderPostdates mirrors Python `render_postdates`.
func renderPostdates(recordedAt string, newestMtime *float64) bool {
	if newestMtime == nil {
		return true
	}
	if recordedAt == "" {
		return false
	}
	stamp, ok := parseISOInstant(recordedAt)
	if !ok {
		return false
	}
	return float64(stamp.UnixNano())/1e9 >= *newestMtime
}

func parseISOInstant(text string) (time.Time, bool) {
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if parsed, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func legacyJoin(dir, name string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, name)
}
