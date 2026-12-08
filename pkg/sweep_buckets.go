// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// This is a port of claude-supervisor's `scripts/sweep-buckets.py`. It keeps that
// module's observable behaviour — the text line, the `--json` envelope and the three
// exit codes — because `agents/fleet-sweep-reader.md` pastes the line into the digest
// and carries the `--json` form into the hand-back.
//
// The route it reads is the wrapper's `GET /api/1.0/sweep?subject=<name>`: the sweep
// gate's rows already classified, straight from the same `sweepgate.ClassifiedRows`
// the rendered frame uses.
//
// ⚠️ **What this returns is PAGE buckets, not session verdicts.** A page bucket
// answers *what state is this record in* (`waiting`, `hold`, `problem`, `done`, …). A
// session verdict answers *is this session doing anything* (`progressing`, `parked`,
// `stalled`, …). They are different domains and this port does not blur them: it emits
// a `pages=` layer and nothing else.
//
// ⚠️ **An unrecognised bucket is preserved verbatim.** Counting is keyed on the raw
// `bucket` string the wrapper sent, never on a local enum. Folding an unknown value
// into `other` would make the output look identical to a round that had re-derived its
// own classification, which is the one thing this output must be able to prove it did
// not do.

const (
	// SweepBucketsDefaultBaseURL is the daemon the route is read from when neither
	// `--base-url` nor `$SUPERVISOR_WRAPPER_URL` names one.
	SweepBucketsDefaultBaseURL = "http://localhost:18090"
	// SweepBucketsRoute is appended to the resolved ORIGIN.
	SweepBucketsRoute = "/api/1.0/sweep"
	// SweepBucketsTimeout bounds one read, as the Python's default did.
	SweepBucketsTimeout = 10 * time.Second

	// SweepBucketsExitOK is at least one subject answered. A subject that failed is
	// reported in `failed=` and is never silently dropped.
	SweepBucketsExitOK = 0
	// SweepBucketsExitAllFailed is every read failed (the wrapper is down, or the
	// state dir is unpopulated).
	SweepBucketsExitAllFailed = 1
	// SweepBucketsExitUsage is no subject, a subject carrying a path separator or
	// `..`, or a base URL that is not an origin.
	SweepBucketsExitUsage = 2

	// sweepBucketsDetailCap is the Python's 200-character cap on an error body.
	sweepBucketsDetailCap = 200
)

// SweepBucketRow is one classified page row, projected to the six fields the Python
// carried forward. A field the wrapper omitted reads empty.
type SweepBucketRow struct {
	Name    string `json:"name"`
	Session string `json:"session"`
	Bucket  string `json:"bucket"`
	Label   string `json:"label"`
	Status  string `json:"status"`
	Phase   string `json:"phase"`
}

// SweepBucketCount is one bucket's occurrence count.
type SweepBucketCount struct {
	Bucket string
	Count  int
}

// SweepBucketsConfig is one read's inputs.
type SweepBucketsConfig struct {
	// Subjects is the repeatable `--subject`. At least one is required.
	Subjects []string
	// BaseURL is `--base-url`; empty falls through to BaseURLEnv, then
	// SweepBucketsDefaultBaseURL.
	BaseURL string
	// BaseURLEnv is the caller's read of `$SUPERVISOR_WRAPPER_URL`. It is passed in
	// rather than looked up so this package has no process-environment dependency.
	BaseURLEnv string
	// JSON selects the machine-readable envelope instead of the text line.
	JSON bool
	// Client overrides the HTTP client. Empty builds the default one: a 10 s bound
	// and a REFUSED redirect.
	Client *http.Client
}

// sweepBucketsJSONFailure is one failed subject in the `failed` list.
type sweepBucketsJSONFailure struct {
	Reason  string `json:"reason"`
	Subject string `json:"subject"`
}

// sweepBucketsJSONError is a failed subject's `subjects` entry.
type sweepBucketsJSONError struct {
	Error   string `json:"error"`
	Subject string `json:"subject"`
}

// sweepBucketsJSONAnswer is an answered subject's `subjects` entry.
type sweepBucketsJSONAnswer struct {
	Buckets map[string]int   `json:"buckets"`
	Rows    []SweepBucketRow `json:"rows"`
	Subject string           `json:"subject"`
}

// sweepBucketsJSONEnvelope is the `--json` payload. The field order is the Python's
// `sort_keys=True` order, so the two forms compare field for field.
type sweepBucketsJSONEnvelope struct {
	BaseURL  string                    `json:"base_url"`
	Failed   []sweepBucketsJSONFailure `json:"failed"`
	Pages    map[string]int            `json:"pages"`
	Subjects []interface{}             `json:"subjects"`
}

// RunSweepBuckets reads every subject's page buckets and returns the process exit
// code: 0 when at least one subject answered, 1 when every read failed, 2 on a usage
// error.
//
// ⚠️ **Counting is per READ, not per distinct subject:** `--subject X --subject X` is
// two reads, so two failures report `failed=2` and exit 1. Keying on the subject name
// would collapse the repeat and return 0 on a total failure.
func RunSweepBuckets(
	ctx context.Context,
	cfg SweepBucketsConfig,
	stdout io.Writer,
	stderr io.Writer,
) int {
	if len(cfg.Subjects) == 0 {
		fmt.Fprintln(stderr, "no-subject: pass at least one --subject")
		return SweepBucketsExitUsage
	}
	for _, subject := range cfg.Subjects {
		if problem := SweepBucketsRefuseUnsafeSubject(subject); problem != "" {
			fmt.Fprintf(stderr, "bad-subject: %s ('%s')\n", problem, subject)
			return SweepBucketsExitUsage
		}
	}
	baseURL, problem := SweepBucketsResolveBaseURL(cfg.BaseURL, cfg.BaseURLEnv)
	if problem != "" {
		fmt.Fprintf(stderr, "bad-base-url: %s\n", problem)
		return SweepBucketsExitUsage
	}
	client := cfg.Client
	if client == nil {
		client = SweepBucketsDefaultClient()
	}

	merged := map[string]int{}
	answers := make([]interface{}, 0, len(cfg.Subjects))
	failures := make([]sweepBucketsJSONFailure, 0)
	answered := 0

	for _, subject := range cfg.Subjects {
		rows, reason := SweepBucketsFetchRows(ctx, client, baseURL, subject)
		if reason != "" {
			failures = append(failures, sweepBucketsJSONFailure{Reason: reason, Subject: subject})
			answers = append(answers, sweepBucketsJSONError{Error: reason, Subject: subject})
			continue
		}
		counts := SweepBucketsCount(rows)
		buckets := make(map[string]int, len(counts))
		for _, count := range counts {
			merged[count.Bucket] += count.Count
			buckets[count.Bucket] = count.Count
		}
		answered++
		if rows == nil {
			rows = []SweepBucketRow{}
		}
		answers = append(answers, sweepBucketsJSONAnswer{
			Buckets: buckets,
			Rows:    rows,
			Subject: subject,
		})
	}

	if cfg.JSON {
		payload := sweepBucketsJSONEnvelope{
			BaseURL:  baseURL,
			Failed:   failures,
			Pages:    merged,
			Subjects: answers,
		}
		encoded, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "sweep-buckets: encode failed: %v\n", err)
			return SweepBucketsExitAllFailed
		}
		fmt.Fprintln(stdout, string(encoded))
	} else {
		fmt.Fprintln(stdout, SweepBucketsRenderPagesLine(SweepBucketsSortedCounts(merged)))
		for _, failure := range failures {
			fmt.Fprintf(stdout, "failed=%s reason=%s\n", failure.Subject, failure.Reason)
		}
		if len(failures) > 0 {
			fmt.Fprintf(stdout, "failed=%d\n", len(failures))
		}
	}

	if answered == 0 {
		return SweepBucketsExitAllFailed
	}
	return SweepBucketsExitOK
}

// SweepBucketsDefaultClient is the HTTP client the port uses: a 10 s bound and a
// REFUSED redirect.
//
// ⚠️ **A redirect is refused rather than followed.** Go follows a 3xx by default, so
// a proxy or a misrouted port could turn this read into a request to somewhere else
// and still report success. A redirect here means the address is not what the caller
// thinks it is, which is a refusal — the same convention the Python kept.
func SweepBucketsDefaultClient() *http.Client {
	return &http.Client{
		Timeout: SweepBucketsTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// SweepBucketsResolveBaseURL returns the ORIGIN the route is appended to, or a problem
// string when the value is not one.
//
// ⚠️ **An ORIGIN, with no path.** A base URL carrying a path would hit
// `<path>/api/1.0/sweep` and collect a route-level 404 — which a caller cannot tell
// from a gate that is down.
func SweepBucketsResolveBaseURL(cliValue string, envValue string) (string, string) {
	raw := strings.TrimSpace(cliValue)
	if raw == "" {
		raw = strings.TrimSpace(envValue)
	}
	if raw == "" {
		raw = SweepBucketsDefaultBaseURL
	}
	parts, err := url.Parse(raw)
	if err != nil || parts.Scheme == "" || parts.Host == "" {
		return "", fmt.Sprintf("base URL '%s' is not an origin", raw)
	}
	if (parts.Path != "" && parts.Path != "/") || parts.RawQuery != "" || parts.Fragment != "" {
		return "", fmt.Sprintf("base URL '%s' carries a path — the route is appended to an origin", raw)
	}
	return parts.Scheme + "://" + parts.Host, ""
}

// SweepBucketsRefuseUnsafeSubject mirrors the wrapper's own boundary check, so a bad
// subject fails locally. The route answers 400 for these, but a caller reading
// `UNKNOWN (HTTP 400)` cannot tell a bad argument from a gate that is down.
func SweepBucketsRefuseUnsafeSubject(subject string) string {
	if subject == "" {
		return "empty subject"
	}
	if strings.Contains(subject, "..") {
		return "subject carries '..'"
	}
	if strings.ContainsAny(subject, `/\`) {
		return "subject carries a path separator"
	}
	return ""
}

// SweepBucketsFetchRows returns the subject's rows, or a short reason token on
// anything but a 200. It never returns an error: one dead subject must not abort the
// whole read.
func SweepBucketsFetchRows(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	subject string,
) ([]SweepBucketRow, string) {
	route := baseURL + SweepBucketsRoute + "?subject=" + sweepBucketsQuote(subject)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, route, nil)
	if err != nil {
		return nil, "unreachable: " + err.Error()
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, "unreachable: " + err.Error()
	}
	defer func() { _ = response.Body.Close() }()
	body, readErr := io.ReadAll(response.Body)
	if readErr != nil {
		return nil, "unreachable: " + readErr.Error()
	}
	if response.StatusCode != http.StatusOK {
		detail := strings.TrimSpace(string(body))
		if len(detail) > sweepBucketsDetailCap {
			detail = detail[:sweepBucketsDetailCap]
		}
		if detail == "" {
			detail = http.StatusText(response.StatusCode)
		}
		return nil, fmt.Sprintf("HTTP %d: %s", response.StatusCode, detail)
	}

	// ⚠️ Decoded into `interface{}` FIRST, never straight into a slice. Go's
	// `json.Unmarshal([]byte("null"), &[]T{})` succeeds and leaves a nil slice, so a
	// `null` body would read as an empty success — while the Python's
	// `isinstance(parsed, list)` refuses it. An empty bucket set reads as "nothing is
	// tracked", which is the false-quiet this read exists to remove.
	var parsed interface{}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, "unparseable body: " + err.Error()
	}
	list, ok := parsed.([]interface{})
	if !ok {
		return nil, "body is not a row list"
	}
	rows := make([]SweepBucketRow, 0, len(list))
	for _, entry := range list {
		fields, isObject := entry.(map[string]interface{})
		if !isObject {
			return nil, "row is not an object"
		}
		bucket, ok := fields["bucket"].(string)
		if !ok || bucket == "" {
			// A row with no bucket is a row the gate did not classify. Counting it
			// under a made-up key would invent a bucket; refusing names the defect.
			name := sweepBucketsString(fields["name"])
			if name == "" {
				name = "<unnamed>"
			}
			return nil, "row without a bucket: " + name
		}
		rows = append(rows, SweepBucketRow{
			Name:    sweepBucketsString(fields["name"]),
			Session: sweepBucketsString(fields["session"]),
			Bucket:  bucket,
			Label:   sweepBucketsString(fields["label"]),
			Status:  sweepBucketsString(fields["status"]),
			Phase:   sweepBucketsString(fields["phase"]),
		})
	}
	return rows, ""
}

// SweepBucketsCount counts by the RAW bucket string, sorted for a deterministic line.
func SweepBucketsCount(rows []SweepBucketRow) []SweepBucketCount {
	counts := map[string]int{}
	for _, row := range rows {
		counts[row.Bucket]++
	}
	return SweepBucketsSortedCounts(counts)
}

// SweepBucketsSortedCounts orders a count map by bucket name.
func SweepBucketsSortedCounts(counts map[string]int) []SweepBucketCount {
	out := make([]SweepBucketCount, 0, len(counts))
	for bucket, count := range counts {
		out = append(out, SweepBucketCount{Bucket: bucket, Count: count})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bucket < out[j].Bucket })
	return out
}

// SweepBucketsRenderPagesLine renders `pages=<k>=<n> …`, keys sorted — the shape the
// round echoes into `.round`.
func SweepBucketsRenderPagesLine(counts []SweepBucketCount) string {
	if len(counts) == 0 {
		return "pages="
	}
	parts := make([]string, 0, len(counts))
	for _, count := range counts {
		parts = append(parts, fmt.Sprintf("%s=%d", count.Bucket, count.Count))
	}
	return "pages=" + strings.Join(parts, " ")
}

// sweepBucketsQuote percent-encodes a subject the way Python's `quote(s, safe="")`
// does — a space becomes `%20`, never Go's `+`.
func sweepBucketsQuote(subject string) string {
	return strings.ReplaceAll(url.QueryEscape(subject), "+", "%20")
}

// sweepBucketsString reads a JSON field as a string, empty for any other type.
func sweepBucketsString(value interface{}) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}
