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
	"log"
	"net/http"
	"os"
	"time"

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

// childTokenRegistrationTimeout bounds the registration call. It is short
// because a slow controller must not delay a spawn: the child is already
// running, and an unregistered token only means its answers read unverified.
const childTokenRegistrationTimeout = 3 * time.Second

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
func (s *supervisor) childTokenEnv(
	ctx context.Context,
	id string,
	overrides map[string]string,
) (map[string]string, string) {
	if s.attentionURL == "" {
		return overrides, ""
	}
	token, err := mintChildToken()
	if err != nil {
		glog.V(2).Infof("child token mint failed: session=%s err=%v", id, err)
		return overrides, ""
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
	go func() {
		if err := registerChildToken(ctx, s.attentionURL, id, token); err != nil {
			glog.V(2).Infof("child token registration failed: session=%s err=%v", id, err)
		}
	}()
	return merged, token
}

// mintChildToken returns a fresh 256-bit token, hex encoded.
func mintChildToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// registerChildToken binds a token to the child session it was minted for.
//
// A failure is logged and returned, never propagated into the spawn: the child
// is already running, and refusing the spawn because the controller was
// unreachable would trade a degraded audit trail for a broken session.
func registerChildToken(ctx context.Context, attentionURL, sessionID, token string) error {
	body, err := json.Marshal(map[string]string{"session_id": sessionID, "token": token})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, childTokenRegistrationTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		attentionURL+"/api/1.0/attention-child-token",
		bytes.NewReader(body),
	)
	if err != nil {
		return err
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
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		// ⚠️ Emitted through stdlib log, not glog. glog's default sink is
		// os.TempDir(), so a V(0) line lands in $TMPDIR/claude-wrapper.*.log.INFO.*
		// that nothing reads and the rejection stays invisible. The wrapper's
		// operational lines go through log, which launchd captures into
		// ~/Library/Logs/claude-wrapper/stderr.log (StandardErrorPath).
		//
		// A rejected registration is a misconfiguration an operator must be able
		// to see, and the consequence — no session record for this child — is
		// invisible everywhere else. It is still NOT returned as a spawn failure:
		// the child is already running, and killing it over an audit degradation
		// would be worse than the degradation. The token is never logged.
		log.Printf(
			"child token registration rejected: status=%d session=%s — answers will read unverified and the session record will be refused",
			resp.StatusCode, sessionID,
		)
	}
	return nil
}
