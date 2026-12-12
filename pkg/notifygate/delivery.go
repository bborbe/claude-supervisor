// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/bborbe/errors"
)

// PublishPath is the notification core's command endpoint.
//
// The `?sync=true` is load-bearing: without it the publish returns before the core has decided
// whether it could deliver, so a 200 would mean "accepted", not "sent".
const PublishPath = "/api/1.0/command/core-notification-v1/notification-publish?sync=true"

// DefaultNotificationType is the type the core routes to a human.
//
// `pending-approval` reaches Telegram on both stages and is the type the bot-split classifies as
// "needing a human decision" — which is what a manager gate is. `agent-escalation` is
// deliberately NOT the default: it is classified as machine noise, so it would move to a muted
// bot the day that split is revived.
const DefaultNotificationType = "pending-approval"

// DefaultEnv is the env consulted when the config names none.
const DefaultEnv = "dev"

// CurlMaxTimeSeconds bounds one publish, which is what makes holding the ledger lock safe: an
// unbounded curl would block the other manager layer indefinitely.
const CurlMaxTimeSeconds = "30"

// Notify is one resolved publish target: everything a delivery needs and nothing the caller has
// to re-derive.
type Notify struct {
	// Env is the endpoint's key in the config, echoed in the run's own summary line.
	Env string
	// BaseURL is the core's origin, with the publish path appended at call time.
	BaseURL string
	// TeamvaultKey is the secret holding the publish credentials.
	TeamvaultKey string
	// TeamvaultConfig is the config path handed to `teamvault-cli`, pinned rather than
	// inherited — see TeamvaultConfigPath.
	TeamvaultConfig string
	// Type is the notification type, `notify.type` or DefaultNotificationType.
	Type string
}

// Result is one finished external command.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner runs one external command and returns what it printed.
//
// ⚠️ A function value, not an interface, and the seam is load-bearing rather than tidy: both
// `teamvault_field` and `publish` shell out, so without it the missing-key and unreachable-host
// arms are unreachable in a test — the port would be verified only on a machine that happens to
// have both binaries and a live core. `err` means the process could not be started at all (the
// Python's `OSError`), which is a different thing from a non-zero exit.
//
// Not named `RunFunc`: that suffix is the adapter for an interface `Run`, and there is none here.
// A name asserting a pattern that is not present sends the next reader looking for the interface.
type Runner func(ctx context.Context, name string, args []string, stdin string) (Result, error)

// ConfigPath is where the notify config lives.
//
// `SUPERVISOR_CONFIG` overrides it. Read at call time rather than at package init so a test (and
// a long-lived process whose environment changed) sees the current value.
func ConfigPath() string {
	if override := os.Getenv("SUPERVISOR_CONFIG"); override != "" {
		return override
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "claude-supervisor", "config.json")
}

// TeamvaultConfigPath is the `teamvault-cli` config, pinned rather than taken from
// `${TEAMVAULT_CONFIG:-…}`.
//
// Pinned deliberately: that variable is commonly exported to a different instance in an
// interactive shell, and a `:-` default lets the export win — so a gate published from an
// operator's own shell would authenticate against a different TeamVault than the fleet uses.
func TeamvaultConfigPath() string {
	if override := os.Getenv("SUPERVISOR_TEAMVAULT_CONFIG"); override != "" {
		return override
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "teamvault-cli", "config.json")
}

// RenderMessage names the gate and its owner, with the gate's own text on a line of its own.
//
// The gate text is where a manager puts the command the operator is meant to run, and a phone
// wraps a long line mid-argument — so a line-wise copy of an INLINE command yields an unbalanced
// quote and a command naming something that does not exist. Measured 2026-09-19: copying
// `/vault-cli:complete-goal "The Manager Ranks Work by What It Costs Me"` out of a delivered
// notification produced `/vault-cli:complete-goal "The Manager Ranks` — truncated exactly at the
// wrap. Keeping this side's prefix off that line starts it near column zero, which is most of
// what the sender controls.
func RenderMessage(gate Gate) string {
	return "Manager gate open -- " + Normalise(gate.Owner) + "\n" +
		Normalise(gate.Text) + "\n" +
		"Replies here are not read -- answer it in the owning session."
}

// LoadConfig reads the notify config. A missing file is an empty config, not an error.
//
// ⚠️ **An absent config is not the same failure as an unreadable one.** Absence is the ordinary
// fresh-machine state and is handled by ResolveEndpoint only when a gate is actually due;
// a permission or IO error is a real failure the manager must see as a fix, not as a traceback —
// which is why it is returned rather than folded into the empty case.
func LoadConfig(ctx context.Context, path string) (map[string]any, error) {
	data, readErr := os.ReadFile(path) // #nosec G304 -- the config path is operator config.
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return map[string]any{}, nil
		}
		return nil, errors.Errorf(ctx, "notify-gate: cannot read %s: %v", path, readErr)
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	// UseNumber keeps `7` an int rather than a float64, so the type named in the refusal below
	// is Python's `int` and not `float`.
	decoder.UseNumber()
	var config any
	if unmarshalErr := decoder.Decode(&config); unmarshalErr != nil {
		return nil, errors.Errorf(ctx, "notify-gate: %s is not valid JSON: %v", path, unmarshalErr)
	}
	// The top level is guarded here for the same reason ResolveEndpoint guards `notify`,
	// `endpoints` and `endpoint` one level down: valid JSON that is not an object would
	// otherwise fail at the first lookup.
	object, isObject := config.(map[string]any)
	if !isObject {
		return nil, errors.Errorf(
			ctx,
			"notify-gate: %s must contain a JSON object, got %s -- the shape is in the README.",
			path, pythonTypeName(config),
		)
	}
	return object, nil
}

// ResolveEndpoint picks the endpoint to publish through.
//
// ⚠️ **Absent or incomplete fails loudly, and only when a gate is actually due.** A silent skip
// is the worst failure mode here: the gate is real, the operator is needed, and nothing arrives —
// which reads exactly like a clean sweep.
func ResolveEndpoint(ctx context.Context, configPath string, config map[string]any) (Notify, error) {
	notify, hasNotify := config["notify"]
	if !hasNotify || isFalsy(notify) {
		return Notify{}, errors.Errorf(
			ctx,
			"notify-gate: no `notify` block in %s and a gate is due -- refusing to skip silently. "+
				"Add {\"notify\":{\"env\":\"dev\",\"endpoints\":{\"dev\":{\"baseUrl\":\"...\","+
				"\"teamvaultKey\":\"...\"}}}} and retry.",
			configPath,
		)
	}
	notifyObject, isObject := notify.(map[string]any)
	if !isObject {
		return Notify{}, errors.Errorf(
			ctx,
			"notify-gate: `notify` in %s must be an object, got %s -- the shape is in the README.",
			configPath, pythonTypeName(notify),
		)
	}
	// An isinstance check rather than a falsiness one: an absent `endpoints` names NoneType,
	// which is a different defect from a present-but-wrong one and is what the Python printed.
	endpointsValue, hasEndpoints := notifyObject["endpoints"]
	endpoints, endpointsIsObject := endpointsValue.(map[string]any)
	if !hasEndpoints || !endpointsIsObject {
		return Notify{}, errors.Errorf(
			ctx,
			"notify-gate: `notify.endpoints` in %s must be an object keyed by env, got %s -- "+
				"the shape is in the README.",
			configPath, pythonTypeName(endpointsValue),
		)
	}
	env := DefaultEnv
	if raw, present := notifyObject["env"]; present {
		env = pythonDisplay(raw)
	}
	endpoint, _ := endpoints[env].(map[string]any)
	baseURL := pythonDisplay(endpoint["baseUrl"])
	teamvaultKey := pythonDisplay(endpoint["teamvaultKey"])
	if !isTruthy(endpoint["baseUrl"]) || !isTruthy(endpoint["teamvaultKey"]) {
		return Notify{}, errors.Errorf(
			ctx,
			"notify-gate: config has no complete endpoint for env `%s` in %s -- need both "+
				"baseUrl and teamvaultKey.",
			env, configPath,
		)
	}
	notificationType := DefaultNotificationType
	// `or`, not a default-if-absent: a key present but null must still fall back, or the core
	// receives {"type": null} and rejects the publish.
	if raw, present := notifyObject["type"]; present && isTruthy(raw) {
		notificationType = pythonDisplay(raw)
	}
	return Notify{
		Env:             env,
		BaseURL:         baseURL,
		TeamvaultKey:    teamvaultKey,
		TeamvaultConfig: TeamvaultConfigPath(),
		Type:            notificationType,
	}, nil
}

// CurlConfigUser renders a curl `-K` fragment carrying the credential.
//
// ⚠️ Escaping is required rather than cosmetic: a raw `"` would end the string, and a raw
// newline would end the `user =` line early so the remainder parsed as further curl directives
// rather than as part of the credential. Order matters — the backslash pass must run first, or
// it would re-escape the backslashes the later passes insert.
func CurlConfigUser(username, password string) string {
	value := username + ":" + password
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	value = strings.ReplaceAll(value, "\n", `\n`)
	value = strings.ReplaceAll(value, "\r", `\r`)
	return `user = "` + value + "\"\n"
}

// TeamvaultField reads one field of a TeamVault secret.
//
// A binary absent from PATH is the ordinary fresh-machine failure, and neither `teamvault-cli`
// nor `curl` is checked for anywhere else — so the spawn is the one place that can name the fix.
// Left unguarded it surfaces as a Go error chain instead of a remedy.
func TeamvaultField(ctx context.Context, runner Runner, configPath, field, key string) (string, error) {
	result, runErr := runner(ctx, "teamvault-cli", []string{
		field,
		"--teamvault-config", configPath,
		"--teamvault-key=" + key,
	}, "")
	if runErr != nil {
		return "", errors.Errorf(
			ctx,
			"notify-gate: cannot run teamvault-cli: %v -- is it installed and on PATH?", runErr,
		)
	}
	if result.ExitCode != 0 {
		return "", errors.Errorf(
			ctx,
			"notify-gate: teamvault-cli %s failed for key %s: %s",
			field, key, strings.TrimSpace(result.Stderr),
		)
	}
	return strings.TrimSpace(result.Stdout), nil
}

// Publish POSTs one notification and returns what the core answered.
//
// ⚠️ **Credentials travel on stdin, never argv.** `-u user:pass` would put the secret in this
// process's argument list, where any process the same user runs can read it back out of `ps`;
// `-K -` keeps it off argv. The body and the URL stay on argv because neither is secret.
//
// ⚠️ **`--fail-with-body` is load-bearing, not decoration.** `-s` alone exits 0 for any
// completed HTTP transaction, so a 4xx/5xx would read as a successful publish and be written to
// the ledger as delivered — and three of those silence the gate for good while every run still
// reports success. That is the worst failure mode this package has.
func Publish(ctx context.Context, runner Runner, notify Notify, message string) (string, error) {
	username, err := TeamvaultField(ctx, runner, notify.TeamvaultConfig, "username", notify.TeamvaultKey)
	if err != nil {
		return "", err
	}
	password, err := TeamvaultField(ctx, runner, notify.TeamvaultConfig, "password", notify.TeamvaultKey)
	if err != nil {
		return "", err
	}
	body, err := PublishBody(ctx, notify.Type, message)
	if err != nil {
		return "", err
	}
	result, runErr := runner(ctx, "curl", []string{
		"-s",
		"--fail-with-body",
		"--max-time", CurlMaxTimeSeconds,
		"-K", "-",
		"-X", "POST",
		"-H", "Content-Type: application/json",
		"-d", body,
		// Concatenated, not trimmed: the Python built `f"{base_url}{PUBLISH_PATH}"` and a
		// baseUrl carrying a trailing slash therefore produces a doubled slash. Normalising it
		// here would be a silent behaviour change in a pure port — and the argv is the contract
		// this package's parity fixture pins.
		notify.BaseURL + PublishPath,
	}, CurlConfigUser(username, password))
	if runErr != nil {
		return "", errors.Errorf(
			ctx, "notify-gate: cannot run curl: %v -- is it installed and on PATH?", runErr,
		)
	}
	if result.ExitCode != 0 {
		// `--fail-with-body` still prints the response body, which is where the core puts its
		// own reason; stderr alone would carry only the status.
		detail := strings.TrimSpace(result.Stdout)
		if detail == "" {
			detail = strings.TrimSpace(result.Stderr)
		}
		return "", errors.Errorf(ctx, "notify-gate: publish failed: %s", detail)
	}
	return strings.TrimSpace(result.Stdout), nil
}

// PublishBody renders the POST body the way `json.dumps({"type": …, "message": …})` did.
//
// The body is an argument to curl, so its BYTES are part of the port's contract rather than an
// internal detail — a compact `json.Marshal` differs from Python in both separators and HTML
// escaping, and the difference would only show up when someone diffed the two argv lists.
func PublishBody(ctx context.Context, notificationType, message string) (string, error) {
	renderedType, err := pythonJSONString(ctx, notificationType)
	if err != nil {
		return "", err
	}
	renderedMessage, err := pythonJSONString(ctx, message)
	if err != nil {
		return "", err
	}
	return `{"type": ` + renderedType + `, "message": ` + renderedMessage + `}`, nil
}

// pythonJSONString renders one string as `json.dumps(s)` does with ensure_ascii=True: sorted
// nothing, `", "`/`": "` separators, every non-ASCII rune as `\uXXXX`, and **no** HTML escaping.
func pythonJSONString(ctx context.Context, value string) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", errors.Wrap(ctx, err, "marshal the publish field")
	}
	// Drop Go's surrounding quotes; they are re-added below around the rewritten body.
	body := string(encoded[1 : len(encoded)-1])
	var out strings.Builder
	out.WriteByte('"')
	for index := 0; index < len(body); {
		if body[index] != '\\' {
			character, size := utf8.DecodeRuneInString(body[index:])
			if character < utf8.RuneSelf {
				out.WriteByte(body[index])
				index++
				continue
			}
			writeUnicodeEscape(&out, character)
			index += size
			continue
		}
		// A doubled backslash is a literal backslash: copy BOTH bytes and skip, or the second
		// one would be read below as the start of an escape and a payload carrying the six
		// characters `\` `u` `0` `0` `3` `c` as TEXT would be rewritten into a single `<`.
		if index+1 < len(body) && body[index+1] == '\\' {
			out.WriteString(`\\`)
			index += 2
			continue
		}
		if index+5 < len(body) && body[index+1] == 'u' {
			if character, ok := htmlEscapeCharacter(body[index+2 : index+6]); ok {
				out.WriteRune(character)
				index += 6
				continue
			}
		}
		// Any other escape (`\n`, `\"`, a control-char `\u00XX`) is already what Python emits.
		out.WriteString(body[index : index+2])
		index += 2
	}
	out.WriteByte('"')
	return out.String(), nil
}

// htmlEscapeCharacter maps Go's three HTML-safety escapes back to the characters Python leaves
// alone.
func htmlEscapeCharacter(digits string) (rune, bool) {
	switch strings.ToLower(digits) {
	case "003c":
		return '<', true
	case "003e":
		return '>', true
	case "0026":
		return '&', true
	default:
		return 0, false
	}
}

// writeUnicodeEscape emits one rune as `\uXXXX`, using a surrogate pair above the BMP the way
// Python's ensure_ascii=True does.
func writeUnicodeEscape(out *strings.Builder, character rune) {
	if character > 0xFFFF {
		character -= 0x10000
		_, _ = fmt.Fprintf(out, `\u%04x\u%04x`, 0xD800+(character>>10), 0xDC00+(character&0x3FF))
		return
	}
	_, _ = fmt.Fprintf(out, `\u%04x`, character)
}

// pythonTypeName names a decoded JSON value the way `type(v).__name__` does, because the
// refusals above quote it and a Go type name (`map[string]interface {}`) is not what the Python
// printed.
func pythonTypeName(value any) string {
	switch typed := value.(type) {
	case nil:
		return "NoneType"
	case map[string]any:
		return "dict"
	case []any:
		return "list"
	case string:
		return "str"
	case bool:
		return "bool"
	case json.Number:
		if strings.ContainsAny(typed.String(), ".eE") {
			return "float"
		}
		return "int"
	case float64:
		return "float"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// pythonDisplay renders a decoded value the way an f-string would interpolate it.
func pythonDisplay(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case json.Number:
		return typed.String()
	default:
		return fmt.Sprintf("%v", value)
	}
}

// isTruthy is Python's truthiness for the values a JSON config can carry.
func isTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		return typed != ""
	case bool:
		return typed
	case json.Number:
		number, err := typed.Float64()
		return err != nil || number != 0
	case map[string]any:
		return len(typed) > 0
	case []any:
		return len(typed) > 0
	default:
		return true
	}
}

// isFalsy is the same test read the other way, named for the call sites that read the Python's
// `if not value:` directly.
func isFalsy(value any) bool {
	return !isTruthy(value)
}
