// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
)

type apiRequest struct {
	Op       string            `json:"op"`
	FM       string            `json:"fm"`
	Key      string            `json:"key"`
	Text     string            `json:"text"`
	TasksDir string            `json:"tasks_dir"`
	Index    map[string]string `json:"index"`
	Vault    string            `json:"vault"`
	Subject  string            `json:"subject"`
	Members  []string          `json:"members"`
	Path     string            `json:"path"`

	StateDir     string `json:"state_dir"`
	RegistryDir  string `json:"registry_dir"`
	FeedDir      string `json:"feed_dir"`
	HeartbeatDir string `json:"heartbeat_dir"`
	OpenItemsDir string `json:"open_items_dir"`
	HoldsPath    string `json:"holds_path"`
	RoleMapPath  string `json:"role_map_path"`
	LoopBaseDir  string `json:"loop_base_dir"`

	Registry map[string]map[string]any `json:"registry"`
	Feed     map[string]map[string]any `json:"feed"`
	Rows     []map[string]any          `json:"rows"`
	// Fms is the `frontmatter_terms` batch: every page's frontmatter block, in
	// the caller's order.
	Fms []string `json:"fms"`
}

// fmTermsItem is one page's `frontmatter_terms` answer: the session-id
// set and the three scalars the fleet readings gate hashes.
type fmTermsItem struct {
	IDs     []string `json:"ids"`
	Status  string   `json:"status"`
	Session string   `json:"claude_session_id"`
	Created string   `json:"created_date"`
}

// fmTerms answers a whole directory's frontmatter in one request.
//
// The fleet readings gate used to send split_frontmatter(text) + session_id_set +
// three fm_scalar calls per page — 50,659 requests and 249 MB of page text over
// the NDJSON pipe for one 16,786-file pass (measured 2026-12-21: 2.58–3.41 s CPU
// of the `manager-predispatch --api` child). The caller now splits the frontmatter
// locally and sends every block once; this answers the id set and the scalars in
// a single pass.
func fmTerms(fms []string) []fmTermsItem {
	items := make([]fmTermsItem, len(fms))
	for index, fm := range fms {
		items[index] = fmTermsItem{
			IDs:     sessionIDSet(fm),
			Status:  fmScalar(fm, "status"),
			Session: fmScalar(fm, "claude_session_id"),
			Created: fmScalar(fm, "created_date"),
		}
	}
	return items
}

// runAPI is the Go-only `--api` mode: newline-delimited JSON requests on stdin,
// one JSON response line per request. It is the transport the Python scripts use
// to reach the module API functions that used to live in the deleted script.
func runAPI(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) int {
	scanner := bufio.NewScanner(stdin)
	// A `frontmatter_terms` batch carries every page's frontmatter in one line
	// (~12 MB for a 16,786-file vault); 64 MB leaves headroom over the 16 MB a
	// single text carried before.
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	writer := bufio.NewWriter(stdout)
	defer func() { _ = writer.Flush() }()
	code := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var request apiRequest
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			fmt.Fprintf(stderr, "manager-predispatch api: %s\n", err.Error())
			writeAPIError(writer, err)
			code = exitUsage
			continue
		}
		response := handleAPIRequest(ctx, request)
		encoded, err := json.Marshal(response)
		if err != nil {
			fmt.Fprintf(stderr, "manager-predispatch api: %s\n", err.Error())
			writeAPIError(writer, err)
			code = exitUsage
			continue
		}
		_, _ = writer.Write(encoded)
		_ = writer.WriteByte('\n')
		_ = writer.Flush()
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintf(stderr, "manager-predispatch api: %s\n", err.Error())
		return exitUsage
	}
	return code
}

// writeAPIError writes one error response line so a client waiting for a reply
// to its request never hangs.
func writeAPIError(writer *bufio.Writer, err error) {
	encoded, marshalErr := json.Marshal(map[string]any{"error": err.Error()})
	if marshalErr != nil {
		encoded = []byte(`{"error":"internal"}`)
	}
	_, _ = writer.Write(encoded)
	_ = writer.WriteByte('\n')
	_ = writer.Flush()
}

func handleAPIRequest(ctx context.Context, request apiRequest) map[string]any {
	env := newGateEnv(ctx)
	if request.StateDir != "" {
		env.stateDir = request.StateDir
	}
	if request.RegistryDir != "" {
		env.registryDir = request.RegistryDir
	}
	if request.FeedDir != "" {
		env.feedDir = request.FeedDir
	}
	if request.HeartbeatDir != "" {
		env.heartbeatDir = request.HeartbeatDir
	}
	if request.OpenItemsDir != "" {
		env.openItemsDir = request.OpenItemsDir
		env.legacyOpenItemsDir = ""
		if request.OpenItemsDir == defaultOpenItemsDir() {
			env.legacyOpenItemsDir = legacyOpenItemsDir()
		}
	}
	if request.HoldsPath != "" {
		env.holdsPath = request.HoldsPath
		env.legacyHoldsPath = ""
		if request.HoldsPath == defaultHoldsPath() {
			env.legacyHoldsPath = legacyHoldsPath()
		}
	}
	if request.RoleMapPath != "" {
		env.roleMapPath = request.RoleMapPath
	}
	if request.LoopBaseDir != "" {
		env.loopBaseDir = request.LoopBaseDir
	}
	switch request.Op {
	case "session_id_set":
		ids := sessionIDSet(request.FM)
		if ids == nil {
			ids = []string{}
		}
		return map[string]any{"ids": ids}
	case "frontmatter_terms":
		return map[string]any{"items": fmTerms(request.Fms)}
	case "blocked_by_verdict":
		index := request.Index
		if index == nil {
			index = taskIndex(request.TasksDir)
		}
		verdict := blockedByVerdict(ctx, request.FM, request.TasksDir)
		entries := verdict.Entries
		if entries == nil {
			entries = []string{}
		}
		unmet := verdict.Unmet
		if unmet == nil {
			unmet = []string{}
		}
		return map[string]any{
			"entries": entries,
			"unmet":   unmet,
			"blocked": verdict.Blocked,
		}
	case "task_index":
		return map[string]any{"index": taskIndex(request.TasksDir)}
	case "resolve_tracked":
		tracked, err := resolveTracked(ctx, request.Vault, request.Members)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		tasks := make([]map[string]any, 0, len(tracked))
		for _, item := range tracked {
			goals := item.Goals
			if goals == nil {
				goals = []string{}
			}
			sessions := item.Sessions
			if sessions == nil {
				sessions = []string{}
			}
			tasks = append(tasks, map[string]any{
				"name":          item.Name,
				"status":        item.Status,
				"phase":         item.Phase,
				"defer_date":    item.DeferDate,
				"session":       item.Session,
				"sessions":      sessions,
				"goals":         goals,
				"progress_hash": item.ProgressHash,
				"blocked_by":    item.BlockedBy,
				"met":           item.Met,
				"flag":          item.Flag,
				"flag_set_by":   item.FlagSetBy,
				"approved_at":   item.ApprovedAt,
				"assignee":      item.Assignee,
				"mtime":         item.Mtime,
			})
		}
		return map[string]any{"tasks": tasks}
	case "payload_path":
		return map[string]any{"path": filepath.Join(env.stateDir, slug(request.Subject)+".table")}
	case "tracked_path":
		return map[string]any{"path": filepath.Join(env.stateDir, slug(request.Subject)+".tracked.txt")}
	case "content_key":
		key, err := contentKey(ctx, request.Path)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		return map[string]any{"key": key}
	case "content_key_constants":
		return map[string]any{"excluded": contentKeyExcludedOrder, "hex": contentKeyHex}
	case "split_frontmatter":
		fm, ok := splitFrontmatter(request.Text)
		if !ok {
			return map[string]any{"fm": nil, "ok": false}
		}
		return map[string]any{"fm": fm, "ok": true}
	case "fm_scalar":
		return map[string]any{"value": fmScalar(request.FM, request.Key)}
	case "fm_list_body":
		body := fmListBody(request.FM, request.Key)
		if body == nil {
			return map[string]any{"body": nil}
		}
		return map[string]any{"body": *body}
	case "vault_root_error":
		vaultError := vaultRootError(request.Vault)
		if vaultError == "" {
			return map[string]any{"error": nil}
		}
		return map[string]any{"error": vaultError}
	case "resolve_subject":
		branch, members, err := resolveSubject(ctx, request.Vault, request.Subject)
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		if members == nil {
			members = []string{}
		}
		return map[string]any{"branch": branch, "members": members}
	case "read_registry":
		registry := env.readRegistry()
		out := map[string]any{}
		for sid, rec := range registry {
			entry := map[string]any{
				"pid":    rec.PID,
				"status": rec.Status,
				"name":   rec.Name,
			}
			if rec.Alive == nil {
				entry["alive"] = nil
			} else {
				entry["alive"] = *rec.Alive
			}
			out[sid] = entry
		}
		return map[string]any{"registry": out}
	case "read_feed":
		feed := env.readFeed()
		out := map[string]any{}
		for sid, record := range feed {
			out[sid] = jsonObjectToAny(record)
		}
		return map[string]any{"feed": out}
	case "enrich_liveness":
		return apiEnrichLiveness(env, request)
	default:
		return map[string]any{"error": "unknown op: " + request.Op}
	}
}

func jsonObjectToAny(object *jsonObject) any {
	if object == nil {
		return nil
	}
	out := map[string]any{}
	for _, key := range object.keys {
		out[key] = jsonValueToAny(object.vals[key])
	}
	return out
}

func jsonValueToAny(value any) any {
	switch typed := value.(type) {
	case *jsonObject:
		return jsonObjectToAny(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = jsonValueToAny(item)
		}
		return out
	default:
		return typed
	}
}

func apiEnrichLiveness(env *gateEnv, request apiRequest) map[string]any {
	registry := map[string]registryRecord{}
	if request.Registry != nil {
		for sid, raw := range request.Registry {
			rec := registryRecord{Status: apiString(raw["status"]), Name: apiString(raw["name"])}
			if pid, ok := jsonInt(raw["pid"]); ok {
				rec.PID = pid
			}
			if raw["alive"] != nil {
				alive := pyTruthy(raw["alive"])
				rec.Alive = &alive
			}
			registry[sid] = rec
		}
	} else {
		registry = env.readRegistry()
	}
	feed := map[string]*jsonObject{}
	if request.Feed != nil {
		for sid, raw := range request.Feed {
			feed[sid] = anyToJSONObject(raw)
		}
	} else {
		feed = env.readFeed()
	}
	livenesses := make([]string, 0, len(request.Rows))
	for _, row := range request.Rows {
		session := apiString(row["session"])
		name := apiString(row["name"])
		sessions := []string{}
		if raw, ok := row["sessions"].([]any); ok {
			for _, item := range raw {
				sessions = append(sessions, apiString(item))
			}
		}
		livenesses = append(livenesses, env.livenessOf(session, registry, feed, sessions, name))
	}
	return map[string]any{"livenesses": livenesses}
}

func apiString(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}

func anyToJSONObject(raw map[string]any) *jsonObject {
	object := newJSONObject()
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := raw[key]
		if nested, ok := value.(map[string]any); ok {
			object.set(key, anyToJSONObject(nested))
		} else {
			object.set(key, value)
		}
	}
	return object
}
