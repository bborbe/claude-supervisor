// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package attentionaskpost

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	bberrors "github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg"
	"github.com/bborbe/claude-supervisor/pkg/livenessoracle"
	"github.com/bborbe/claude-supervisor/pkg/sessionrole"
	"github.com/bborbe/claude-supervisor/pkg/sessionscope"
)

// ProducerKindFor is the Python's `producer_kind_for`, wired to the Go
// `pkg/sessionrole` (the `session-role.py` port).
func ProducerKindFor(ctx context.Context, producerID, declared string) string {
	reader := sessionrole.NewReader(sessionrole.Options{})
	return reader.ResolveProducerKind(ctx, producerID, declared)
}

// SubjectLiveFor answers whether subject is live, via the in-process Go liveness
// oracle (`claude-wrapper liveness-oracle --list --json`) — nil means unknown.
func SubjectLiveFor(ctx context.Context, subject string) *bool {
	if strings.TrimSpace(subject) == "" {
		return nil
	}
	var out, errOut bytes.Buffer
	if rc := livenessoracle.Run(ctx, []string{"--list", "--json"}, &out, &errOut); rc != 0 {
		return nil
	}
	rows, ok := ParseLivenessRows(out.String())
	if !ok {
		return nil
	}
	return SubjectLive(subject, rows)
}

// SelfGoals is the Python's `_self_goals`: the goals a session declares, resolved
// in-process through `pkg/sessionscope` (the `session-scope.py --self --json` port).
func SelfGoals(ctx context.Context, producerID string) []string {
	scope := sessionscope.Load(ctx, producerID, nil, sessionscope.LoadOptions{})
	out := make([]string, 0, len(scope.SelfGoals))
	for _, goal := range scope.SelfGoals {
		if goal != "" {
			out = append(out, goal)
		}
	}
	return out
}

// StoreHTTPError is a non-2xx response from the attention store — the Python's
// `urllib.error.HTTPError`.
type StoreHTTPError struct {
	Code int
	Body string
}

func (e StoreHTTPError) Error() string {
	return "store returned " + itoa(e.Code) + " for the push -- " + e.Body
}

// PostQuestionBody is the request body `post_question` sends.
type PostQuestionBody struct {
	ProducerID      string   `json:"producer_id"`
	ProducerKind    string   `json:"producer_kind"`
	LivenessRef     string   `json:"liveness_ref"`
	DedupKey        string   `json:"dedup_key"`
	InterruptClass  string   `json:"interrupt_class"`
	Payload         string   `json:"payload"`
	AnswerMechanism string   `json:"answer_mechanism"`
	OperatorOnly    bool     `json:"operator_only,omitempty"`
	Subject         *Subject `json:"subject,omitempty"`
	Risk            string   `json:"risk,omitempty"`
	Context         string   `json:"context,omitempty"`
	Options         []Option `json:"options,omitempty"`
	ExpiresAt       string   `json:"expires_at,omitempty"`
}

// PostQuestion is the Python's `post_question`: POST one card to
// `{STORE}/api/1.0/attention` and return the decoded reply.
func PostQuestion(ctx context.Context, body PostQuestionBody) (map[string]any, error) {
	timeoutSeconds, err := StoreTimeoutSeconds(ctx)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, bberrors.Wrapf(ctx, err, "encode post body")
	}
	client := &http.Client{Timeout: time.Duration(timeoutSeconds * float64(time.Second))}
	if cfg := TLSConfigFor(os.Getenv("SSL_CERT_FILE"), ""); cfg != nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = cfg
		client.Transport = transport
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		StoreURL()+"/api/1.0/attention", bytes.NewReader(encoded))
	if err != nil {
		return nil, bberrors.Wrapf(ctx, err, "build post request")
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range Headers(nil) {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, bberrors.Wrapf(ctx, err, "post question")
	}
	defer func() { _ = resp.Body.Close() }()
	reply, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, bberrors.Wrapf(ctx, err, "read post reply")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, StoreHTTPError{Code: resp.StatusCode, Body: string(reply)}
	}
	var item map[string]any
	if err := json.Unmarshal(reply, &item); err != nil {
		return nil, bberrors.Wrapf(ctx, err, "decode post reply")
	}
	return item, nil
}

// AsStoreHTTPError extracts a StoreHTTPError from err.
func AsStoreHTTPError(err error) (StoreHTTPError, bool) {
	var httpErr StoreHTTPError
	if stderrors.As(err, &httpErr) {
		return httpErr, true
	}
	return StoreHTTPError{}, false
}

// Keeper is the Python's `_keeper`: `(tier, manager_sid)` from `owner.py --keeper`,
// or `("", "")`. `cannot-tell` maps to `("unknown", "")`.
func Keeper(ctx context.Context, goals []string, vault string) (string, string) {
	if vault == "" || len(goals) == 0 {
		return "", ""
	}
	tier, own, _ := pkg.KeeperDetail(ctx, pkg.OwnershipProbes{}, vault, goals, nil, "", "")
	if own == nil {
		if tier == "fleet" {
			return "fleet", ""
		}
		return "", ""
	}
	if own.IsCannotTell() {
		return "unknown", ""
	}
	if !own.IsOwner() {
		return "", ""
	}
	sid := own.SessionID
	if sid == "" {
		sid = own.Session
	}
	if sid == "NONE" || sid == "-" {
		sid = ""
	}
	if sid == "" {
		if tier == "fleet" {
			return "fleet", ""
		}
		return "", ""
	}
	return tier, sid
}

// ManagerFirstInputs is the Python's `manager_first_inputs`.
func ManagerFirstInputs(
	ctx context.Context,
	producerID, dedupKey, explicitVault string,
	operatorOnly, managerDeclined bool,
	now time.Time,
) (bool, string, string, int, string) {
	if !IsWorkerPoster(producerID) {
		return true, "not-a-worker", "", DefaultRoundSeconds, ""
	}
	goals := SelfGoals(ctx, producerID)
	vault := ResolveVault(producerID, goals, explicitVault)
	tier, managerSID := "", ""
	if len(goals) > 0 && vault != "" {
		tier, managerSID = Keeper(ctx, goals, vault)
	}
	if tier == "" && vault != "" {
		tier = "fleet"
	}
	fleetState := ""
	if tier == "fleet" {
		fleetState = FleetState(ctx)
	}
	asked := ReadCarrier(producerID, AskedSuffix)
	var entry map[string]any
	if asked != nil {
		if questions, ok := asked["questions"].(map[string]any); ok {
			entry, _ = questions[dedupKey].(map[string]any)
		}
	}
	answerRecord := ReadCarrier(producerID, AnswerSuffix)
	var answer map[string]any
	if answerRecord != nil {
		if answers, ok := answerRecord["answers"].(map[string]any); ok {
			answer, _ = answers[dedupKey].(map[string]any)
		}
	}
	answerMatches := answer != nil
	roundSeconds := DefaultRoundSeconds
	var askedAt *float64
	if entry != nil {
		if rs, ok := entry["round_seconds"].(float64); ok && rs > 0 {
			roundSeconds = int(rs)
		}
		if at, ok := entry["asked_at"].(float64); ok {
			askedAt = &at
		}
	}
	declined := managerDeclined
	if answerMatches {
		if verdict, _ := answer["verdict"].(string); verdict == "declined" {
			declined = true
		}
	}
	accept, reason := ManagerFirstVerdict(ManagerFirstVerdictInput{
		IsWorker:     true,
		OperatorOnly: operatorOnly,
		Declined:     declined,
		Answered:     answerMatches || managerDeclined,
		AskedAt:      askedAt,
		RoundSeconds: float64(roundSeconds),
		Now:          float64(now.UnixNano()) / 1e9,
		Tier:         tier,
		ManagerSID:   managerSID,
		FleetState:   fleetState,
	})
	return accept, reason, managerSID, roundSeconds, KeeperTag(tier, managerSID, fleetState)
}

// PostArgs are the parsed `attention-ask post` arguments the orchestration reads.
type PostArgs struct {
	ProducerID      string
	ProducerKind    string
	LivenessRef     string
	DedupKey        string
	InterruptClass  string
	Risk            string
	Payload         string
	Context         string
	Closer          string
	Option          []string
	Recommend       string
	Subject         string
	SubjectPage     string
	ExpiresAt       string
	Mechanism       string
	Force           bool
	Vault           string
	ManagerDeclined string
	SessionID       string
	DecisionClient  VaultAPIClient
	Now             time.Time
}

// PostAndReport is the Python's `_post_and_report`: POST one item and print its id
// and poll line. Returns the exit code.
func PostAndReport(
	ctx context.Context,
	args PostArgs,
	producerID, livenessRef, payload string,
	options []Option,
	mechanism string,
	out io.Writer,
) int {
	if args.Now.IsZero() {
		args.Now = time.Now()
	}
	expiresAt, err := ExpiresAtOrDefault(args.ExpiresAt, args.Now)
	if err != nil {
		if refused, ok := err.(ConfigRefusedError); ok {
			fmt.Fprintf(out, "REFUSED: %s\n", refused.Message)
		} else {
			fmt.Fprintf(out, "REFUSED: %s\n", err)
		}
		return 2
	}
	managerDeclined := false
	cited := strings.TrimSpace(args.ManagerDeclined)
	if cited != "" {
		if !IsStoreItemID(cited) {
			fmt.Fprintf(out, "REFUSED: --manager-declined %s is not a store item id\n", pythonRepr(cited))
			return 2
		}
		card, fetchErr := FetchItem(ctx, cited)
		if fetchErr != nil {
			if httpErr, ok := AsStoreHTTPError(fetchErr); ok {
				fmt.Fprintf(out, "REFUSED: --manager-declined %s: the store answered %d; a decline must be verifiable\n", cited, httpErr.Code)
				return 2
			}
			fmt.Fprintf(out, "REFUSED: --manager-declined %s: the store could not be read (%v); a decline must be verifiable\n", cited, fetchErr)
			return 2
		}
		declined, refusal := ManagerDeclineVerdict(card, producerID, args.DedupKey)
		if !declined {
			fmt.Fprintf(out, "REFUSED: %s\n", refusal)
			return 2
		}
		managerDeclined = true
	}
	accept, reason, managerSID, roundSeconds, tag := ManagerFirstInputs(
		ctx, producerID, args.DedupKey, args.Vault,
		OperatorOnlyByForm(args.Closer, payload), managerDeclined, args.Now)
	if !accept {
		code, refused := RefuseAndRoute(ctx,
			deliverViaGo,
			FleetManagerSID,
			func(producerID, dedupKey, managerSID string, roundSeconds int) {
				RecordAsked(producerID, dedupKey, managerSID, roundSeconds, args.Now)
			},
			producerID, args.DedupKey, reason, managerSID, roundSeconds, payload, tag, out)
		if refused {
			return code
		}
	}
	contextText := args.Context
	if tag != "" {
		if contextText != "" {
			contextText = contextText + " | " + tag
		} else {
			contextText = tag
		}
	}
	subject, err := SubjectOf(args.SubjectPage)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	body := PostQuestionBody{
		ProducerID:      producerID,
		ProducerKind:    ProducerKindFor(ctx, producerID, args.ProducerKind),
		LivenessRef:     livenessRef,
		DedupKey:        args.DedupKey,
		InterruptClass:  args.InterruptClass,
		Payload:         payload,
		AnswerMechanism: mechanism,
		OperatorOnly:    managerDeclined,
		Subject:         subject,
		Risk:            args.Risk,
		Context:         contextText,
		Options:         options,
		ExpiresAt:       expiresAt,
	}
	item, postErr := PostQuestion(ctx, body)
	if postErr != nil {
		if httpErr, ok := AsStoreHTTPError(postErr); ok {
			fmt.Fprintf(out, "FAILED: store returned %d for the push -- %s\n", httpErr.Code, httpErr.Body)
			return 1
		}
		timeoutSeconds, _ := StoreTimeoutSeconds(ctx)
		return ReportTransportFailure(postErr, true, StoreURL(), timeoutSeconds, out)
	}
	itemID, _ := item["item_id"].(string)
	RecordPostedCloser(producerID, args.Closer, args.DedupKey, itemID, args.Now)
	fmt.Fprintf(out, "ITEM_ID: %s\n", itemID)
	fmt.Fprintf(out, "POLL: claude-wrapper attention-ask poll %s\n", itemID)
	return 0
}

// CmdPost is the Python's `cmd_post`: validate every input, run the refusal gates,
// then post. Returns the exit code.
func CmdPost(ctx context.Context, args PostArgs, out io.Writer) int {
	producerID, livenessRef, refusal := ProducerOrRefuse(args.ProducerID, args.LivenessRef, args.SessionID)
	if refusal != nil {
		fmt.Fprintln(out, *refusal)
		return 2
	}
	mechanism := args.Mechanism
	if mechanism == "" {
		mechanism = "message"
	}
	if mechanism != "message" && mechanism != "ack" {
		fmt.Fprintf(out, "REFUSED: --mechanism %s is not one of message, ack\n", pythonRepr(mechanism))
		return 2
	}
	if mechanism == "ack" && (len(args.Option) > 0 || args.Recommend != "") {
		fmt.Fprintln(out, "REFUSED: --mechanism ack asks nothing, so --option and --recommend are not allowed — post the card with no choices, or drop the --mechanism flag to ask a message question.")
		return 2
	}
	options, err := BuildOptions(args.Option, args.Recommend)
	if err != nil {
		fmt.Fprintf(out, "REFUSED: %s\n", err)
		return 2
	}
	routeRefusal, routeNote := ReloadRouteVerdict(options, args.Payload, args.Subject, SubjectLiveFor(ctx, args.Subject))
	if routeRefusal != nil && !args.Force {
		fmt.Fprintf(out, "REFUSED: %s\n", *routeRefusal)
		return 2
	}
	if routeNote != nil {
		fmt.Fprintln(out, *routeNote)
	}
	if !args.Force && ManagerSettleableOnly(options, producerID) {
		fmt.Fprintln(out, "REFUSED: every --option names a manager-owned action, so this card asks the operator to ratify a decision the asking session could have taken itself. Take the action; if you need the operator to CHOOSE between manager-owned actions (a priority call), post it with no --option and let the answer be free text; or re-run with --force if the card is deliberate.")
		return 2
	}
	if paneRefusal := PaneAskRefusal(args.Payload, args.Context); paneRefusal != nil {
		fmt.Fprintf(out, "REFUSED: %s\n", *paneRefusal)
		return 2
	}
	var wideReach *string
	if args.DecisionClient != nil {
		wideReach = WideReachRefusal(options, ResolveForSession(ctx, args.DecisionClient, producerID, ""), true)
	} else {
		wideReach = WideReachRefusal(options, ResolverResult{}, false)
	}
	if wideReach != nil && !args.Force {
		fmt.Fprintf(out, "REFUSED: %s\n", *wideReach)
		return 2
	}
	return PostAndReport(ctx, args, producerID, livenessRef, args.Payload, options, mechanism, out)
}
