// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"
)

const (
	// ChildTokenEnv carries the token minted for this child. The child's own
	// answer arm presents it, because Claude Code strips CLAUDE_CODE_SESSION_ID
	// from a spawned child and it therefore has no resolved_by to send.
	ChildTokenEnv = "ATTENTION_CHILD_TOKEN"
	// ChildSessionEnv names the session the token was minted for. The controller
	// checks the pair, so a token alone says nothing about which child holds it.
	ChildSessionEnv = "ATTENTION_CHILD_SESSION_ID"

	// SpawnerTokenEnv names the credential the controller requires on a
	// registration.
	//
	// ⚠️ It must hold the SAME value the controller reads from its own
	// `ATTENTION_SPAWNER_TOKEN`. Unset is not a no-op: the controller answers 401
	// and the binding never happens, so the child's answers read unverified AND
	// every session-record write for that child is refused 403.
	SpawnerTokenEnv = "ATTENTION_SPAWNER_TOKEN" //nolint:gosec // an env var NAME, not a value

	// SpawnerTokenHeader carries that credential. The controller compares it in
	// constant time and refuses the registration without it.
	SpawnerTokenHeader = "X-Spawner-Token" //nolint:gosec // a header name, not a credential
)

// childTokenRegistrationTimeout bounds ONE registration attempt. It is short
// because a slow controller must not delay a spawn: the child is already
// running, and an unregistered token only means its answers read unverified.
const childTokenRegistrationTimeout = 3 * time.Second

const (
	// childTokenRegistrationAttempts is how many times a registration is tried
	// before it is reported as failed.
	//
	// ⚠️ One attempt is not enough. The controller's startup gate answers 503
	// `{"status":"starting"}` on every path except /healthz and /metrics until it
	// opens, so a registration that lands inside a controller restart is refused.
	// That refusal used to be returned as nil, which left the token unbound for
	// the session's whole life: every observed write for it was 403 and the
	// exited write was refused with it.
	//
	// 80 attempts with a 500 ms backoff keep the loop alive for 39.5 s when
	// the controller's startup gate answers 503 immediately — more than twice
	// the worst measured startup gate (18.253 s on 2026-12-14, controller
	// pid 60069, 19:31:09.676 → 19:31:27.929 UTC). The per-attempt 3 s timeout
	// is not part of that window: an immediate 503 spends no timeout budget.
	childTokenRegistrationAttempts = 80

	// childTokenRegistrationBackoff is the wait between attempts.
	childTokenRegistrationBackoff = 500 * time.Millisecond
)

// childTokenEnv returns the environment overrides for one spawn, with the child
// token and session added when the controller is configured, plus the token
// itself so the daemon's record writer can authenticate with the SAME one.
//
// ⚠️ **One token per child, shared.** The controller keeps exactly one token per
// session, so minting a second for the record writer would invalidate the one the
// child's answer arm holds. The token is returned rather than re-minted.
//
// It returns the caller's map untouched when there is no attention URL, and a
// copy when there is: the token is minted for this spawn and must not reach the
// session record, which is the caller's own configuration.
//
// The third return is a channel closed when the registration completes. The
// registration runs off the spawn path — a slow or unreachable controller must
// not delay the child — so the record poster awaits this channel before its
// first post. Without that wait the first record post races the registration
// and the controller refuses it 403 `no token matched session` (measured: the
// first post lands ~19 ms after spawn, before the binding is persisted). It is
// nil when no registration was started, which means nothing to await.
func (s *supervisor) childTokenEnv(
	ctx context.Context,
	id string,
	overrides map[string]string,
) (map[string]string, string, <-chan struct{}) {
	if s.attentionURL == "" {
		return overrides, "", nil
	}
	token, err := mintChildToken()
	if err != nil {
		glog.V(2).Infof("child token mint failed: session=%s err=%v", id, err)
		return overrides, "", nil
	}
	merged := make(map[string]string, len(overrides)+2)
	for key, value := range overrides {
		merged[key] = value
	}
	merged[ChildTokenEnv] = token
	merged[ChildSessionEnv] = id
	// Registered off the spawn path: a slow or unreachable controller must not
	// delay the child, and an unregistered token only means its answers read
	// unverified.
	registered := make(chan struct{})
	go func() {
		defer close(registered)
		if err := registerChildToken(ctx, s.attentionURL, id, token); err != nil {
			glog.V(2).Infof("child token registration failed: session=%s err=%v", id, err)
		}
	}()
	return merged, token, registered
}

// mintChildToken returns a fresh 256-bit token, hex encoded.
func mintChildToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// registerChildToken binds a token to the child session it was minted for,
// retrying a refused attempt within a bounded window.
//
// ⚠️ A single attempt is not enough. The controller's startup gate answers 503
// `{"status":"starting"}` on every path except /healthz and /metrics until it
// opens, so a registration that lands inside a controller restart is refused —
// and that refusal used to be returned as nil. The token then stayed unbound for
// the session's whole life: every observed write for it was 403, the exited
// write was refused with it, and nothing on the daemon said why.
//
// A failure is still not propagated into the spawn: the child is already
// running, and refusing the spawn because the controller was unreachable would
// trade a degraded audit trail for a broken session. It is RETURNED, so the
// caller can see it and say so once instead of the operator discovering it later
// as a refusal storm.
func registerChildToken(ctx context.Context, attentionURL, sessionID, token string) error {
	var lastStatus int
	var lastErr error
	for attempt := 1; attempt <= childTokenRegistrationAttempts; attempt++ {
		status, err := postChildTokenRegistration(ctx, attentionURL, sessionID, token)
		if err == nil && status == http.StatusOK {
			if attempt > 1 {
				// stdlib log, not glog: glog's default sink is os.TempDir(), so
				// the retry success would not appear in the wrapper's stderr log.
				log.Printf(
					"child token registered on attempt %d: session=%s", attempt, sessionID,
				)
			}
			return nil
		}
		lastStatus, lastErr = status, err
		if attempt == childTokenRegistrationAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return errors.Wrapf(
				ctx, ctx.Err(),
				"child token registration cancelled on attempt %d: session=%s",
				attempt, sessionID,
			)
		case <-time.After(childTokenRegistrationBackoff):
		}
	}
	// ⚠️ Emitted through stdlib log, not glog. glog's default sink is
	// os.TempDir(), so a V(0) line lands in $TMPDIR/claude-wrapper.*.log.INFO.*
	// that nothing reads and the failure stays invisible. The wrapper's
	// operational lines go through log, which launchd captures into
	// ~/Library/Logs/claude-wrapper/stderr.log (StandardErrorPath).
	//
	// A rejected registration is a misconfiguration an operator must be able to
	// see, and the consequence — no session record for this child — is invisible
	// everywhere else. The token is never logged.
	log.Printf(
		"child token registration failed after %d attempts: status=%d session=%s — answers will read unverified and the session record will be refused",
		childTokenRegistrationAttempts, lastStatus, sessionID,
	)
	if lastErr != nil {
		return errors.Wrapf(
			ctx, lastErr,
			"child token registration failed after %d attempts: session=%s",
			childTokenRegistrationAttempts, sessionID,
		)
	}
	return errors.Errorf(
		ctx, "child token registration failed after %d attempts: status=%d session=%s",
		childTokenRegistrationAttempts, lastStatus, sessionID,
	)
}

// postChildTokenRegistration makes ONE registration attempt and reports the
// status it answered.
//
// It is separate from the retry loop so a spec can count attempts at the
// receiver — the server sees exactly one request per call — rather than trusting
// a log line the same code writes.
func postChildTokenRegistration(
	ctx context.Context,
	attentionURL, sessionID, token string,
) (int, error) {
	body, err := json.Marshal(map[string]string{"session_id": sessionID, "token": token})
	if err != nil {
		return 0, errors.Wrap(ctx, err, "marshal child token registration failed")
	}
	reqCtx, cancel := context.WithTimeout(ctx, childTokenRegistrationTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(
		reqCtx,
		http.MethodPost,
		attentionURL+"/api/1.0/attention-child-token",
		bytes.NewReader(body),
	)
	if err != nil {
		return 0, errors.Wrap(ctx, err, "build child token registration request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	// ⚠️ **Without this header the controller answers 401 and the binding never
	// happens.** It was omitted, and the rejection was logged at V(2) and returned
	// as nil, so every registration failed silently: the child's answers read
	// unverified and every session-record write for it was refused 403, with
	// nothing on the daemon saying why.
	if spawnerToken := os.Getenv(SpawnerTokenEnv); spawnerToken != "" {
		req.Header.Set(SpawnerTokenHeader, spawnerToken)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, errors.Wrap(ctx, err, "post child token registration failed")
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}
