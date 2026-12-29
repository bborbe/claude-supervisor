// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"sync"
	"time"

	"github.com/bborbe/errors"
	"github.com/golang/glog"
)

// TypingTurns lets a program that presses keys in a tab session itself, to answer an
// open menu, take the session's lock for that time. The inbox types nothing into the
// session meanwhile.
type TypingTurns interface {
	// Take takes the turn for at most the given time and returns its id.
	// ErrTypingTurnTaken means another writer has it, ErrSessionNotFound that the id
	// is no live tab session.
	Take(ctx context.Context, sessionID string, limit time.Duration) (string, error)
	// Return gives the turn back. It reports false when the turn was over already, so
	// that another writer may have typed since.
	Return(sessionID string, turnID string) bool
}

// NewTypingTurns creates TypingTurns over the lock set the inbox uses.
func NewTypingTurns(registry TabRegistry, locks *SessionLocks) TypingTurns {
	return &typingTurns{registry: registry, locks: locks, held: map[typingTurnKey]*heldTypingTurn{}}
}

type typingTurnKey struct {
	sessionID string
	turnID    string
}

type heldTypingTurn struct {
	release func()
	expiry  *time.Timer
}

type typingTurns struct {
	registry TabRegistry
	locks    *SessionLocks

	mutex sync.Mutex
	held  map[typingTurnKey]*heldTypingTurn
}

func (t *typingTurns) Take(ctx context.Context, sessionID string, limit time.Duration) (string, error) {
	if err := requireLiveTab(ctx, t.registry, sessionID); err != nil {
		return "", err
	}
	release, ok := t.locks.TryAcquire(sessionID)
	if !ok {
		return "", errors.Wrapf(ctx, ErrTypingTurnTaken, "another writer is typing into session %q", sessionID)
	}
	key := typingTurnKey{sessionID: sessionID, turnID: newID()}
	t.mutex.Lock()
	defer t.mutex.Unlock()
	t.held[key] = &heldTypingTurn{
		release: release,
		// The holder may have died. Without a limit the session would get no message
		// until the daemon restarts.
		expiry: time.AfterFunc(limit, func() {
			if t.Return(key.sessionID, key.turnID) {
				glog.Warningf("typing turn of session %s was not returned within %s", key.sessionID, limit)
			}
		}),
	}
	return key.turnID, nil
}

func (t *typingTurns) Return(sessionID string, turnID string) bool {
	key := typingTurnKey{sessionID: sessionID, turnID: turnID}
	t.mutex.Lock()
	turn, ok := t.held[key]
	delete(t.held, key)
	t.mutex.Unlock()
	if !ok {
		return false
	}
	turn.expiry.Stop()
	turn.release()
	return true
}
