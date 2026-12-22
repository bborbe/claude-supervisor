// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"context"
	"time"
)

// backgroundTask is one entry of the CLI's outstanding background-task snapshot
// (`system/background_tasks_changed`).
type backgroundTask struct {
	// taskType is the CLI's `task_type`: `local_agent` for a background
	// subagent, `local_bash` for a background shell. Both are tracked — the
	// snapshot lists them uniformly, and stopping the worker destroys either
	// one's work.
	taskType string
	// startedAt is when the task started, from the snapshot's `start_time`
	// (epoch ms). The keep bound is measured from the oldest outstanding task's
	// start, so it survives a daemon restart and a resume replay.
	startedAt time.Time
}

// backgroundTaskKeepBound is how long an outstanding background task may keep a
// headless worker alive after its turn closes. A background task that never
// reports completion must not pin a worker indefinitely.
const backgroundTaskKeepBound = 60 * time.Minute

// backgroundTaskTerminalStatuses are the `patch.status` values on a
// `system/task_updated` event that mean the task has ended.
var backgroundTaskTerminalStatuses = map[string]struct{}{
	"completed": {},
	"killed":    {},
	"failed":    {},
	"stopped":   {},
}

// applyBackgroundTasksChanged records the CLI's full snapshot of its currently
// running background tasks. An empty `tasks` array clears the set.
//
// The snapshot is processed on replayed events too: an adopted child (daemon
// restart) rebuilds its outstanding set from the event file, and a resumed
// child's replayed non-empty snapshot is cleared by the live
// `task_notification reason=unfinished_at_resume` events that follow it.
func (c *child) applyBackgroundTasksChanged(event map[string]any) {
	raw, ok := event["tasks"].([]any)
	if !ok {
		return
	}
	tasks := make(map[string]backgroundTask, len(raw))
	for _, item := range raw {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, _ := entry["task_id"].(string)
		if id == "" {
			continue
		}
		taskType, _ := entry["task_type"].(string)
		task := backgroundTask{taskType: taskType}
		if previous, ok := c.backgroundTasks[id]; ok {
			task.startedAt = previous.startedAt
		}
		if startedAt, ok := backgroundTaskStart(entry); ok {
			task.startedAt = startedAt
		}
		if task.startedAt.IsZero() {
			task.startedAt = c.clockNow()
		}
		tasks[id] = task
	}
	c.backgroundTasks = tasks
}

// backgroundTaskStart reads a snapshot entry's `start_time` (epoch ms).
func backgroundTaskStart(entry map[string]any) (time.Time, bool) {
	switch value := entry["start_time"].(type) {
	case float64:
		if value <= 0 {
			return time.Time{}, false
		}
		return time.UnixMilli(int64(value)), true
	case int64:
		if value <= 0 {
			return time.Time{}, false
		}
		return time.UnixMilli(value), true
	}
	return time.Time{}, false
}

// applyTaskNotification handles a `system/task_notification`: the named task has
// ended, so it leaves the outstanding set. A live resume-replay notification is
// still handed to applyResumeNotification for its turn bookkeeping.
func (c *child) applyTaskNotification(event map[string]any, replayed bool) {
	c.applyTaskTerminal(event)
	if !replayed {
		c.applyResumeNotification(event)
	}
}

// applyTaskUpdated removes the named task when its `patch.status` is terminal.
func (c *child) applyTaskUpdated(event map[string]any) {
	patch, ok := event["patch"].(map[string]any)
	if !ok {
		return
	}
	status, _ := patch["status"].(string)
	if _, terminal := backgroundTaskTerminalStatuses[status]; !terminal {
		return
	}
	c.applyTaskTerminal(event)
}

// applyTaskTerminal drops the event's task from the outstanding set. A task the
// snapshot never listed is a no-op.
func (c *child) applyTaskTerminal(event map[string]any) {
	if len(c.backgroundTasks) == 0 {
		return
	}
	id, _ := event["task_id"].(string)
	if id == "" {
		return
	}
	delete(c.backgroundTasks, id)
}

// backgroundTasksKeepLocked reports whether an outstanding background task keeps
// the child alive: the set is non-empty and its oldest task has not yet reached
// the bound. The caller must hold c.mutex.
func (c *child) backgroundTasksKeepLocked() bool {
	if len(c.backgroundTasks) == 0 {
		return false
	}
	expired, _ := c.backgroundBoundExpiredLocked()
	return !expired
}

// backgroundBoundExpiredLocked reports whether the keep bound has expired for
// the oldest outstanding background task, and that task's age. The caller must
// hold c.mutex.
func (c *child) backgroundBoundExpiredLocked() (bool, time.Duration) {
	oldest, ok := c.oldestBackgroundTaskStartLocked()
	if !ok {
		return false, 0
	}
	age := c.clockNow().Sub(oldest)
	return age >= backgroundTaskKeepBound, age
}

// oldestBackgroundTaskStartLocked returns the earliest start time among the
// outstanding background tasks. The caller must hold c.mutex.
func (c *child) oldestBackgroundTaskStartLocked() (time.Time, bool) {
	var oldest time.Time
	found := false
	for _, task := range c.backgroundTasks {
		if task.startedAt.IsZero() {
			continue
		}
		if !found || task.startedAt.Before(oldest) {
			oldest = task.startedAt
			found = true
		}
	}
	return oldest, found
}

// clockNow is the child's clock, falling back to the wall clock for a child
// built without one (tests that never touch time).
func (c *child) clockNow() time.Time {
	if c.now != nil {
		return c.now.Now().Time()
	}
	return time.Now()
}

// armBackgroundBoundLocked arms the bound re-evaluation when the child is kept
// for a background task. Without it a task that hangs after the turn closed —
// even one that keeps emitting progress events, which reset the idle reaper's
// silence clock — would never reach another turn end and could pin the worker
// past the bound. The caller must hold c.mutex.
func (c *child) armBackgroundBoundLocked(ctx context.Context) {
	if c.backgroundBoundTimer != nil {
		return
	}
	oldest, ok := c.oldestBackgroundTaskStartLocked()
	if !ok {
		return
	}
	remaining := backgroundTaskKeepBound - c.clockNow().Sub(oldest)
	if remaining <= 0 {
		return
	}
	c.backgroundBoundTimer = time.AfterFunc(remaining, func() { c.fireBackgroundBound(ctx) })
}

// fireBackgroundBound runs one armed bound re-evaluation. It clears the handle
// first so a later keep can arm a fresh one, and it refuses to act on a child
// that has gone.
func (c *child) fireBackgroundBound(ctx context.Context) {
	c.mutex.Lock()
	c.backgroundBoundTimer = nil
	c.mutex.Unlock()
	if c.procGone.Load() || ctx.Err() != nil {
		return
	}
	c.closeHeadlessTurnEnd(ctx)
}

// stopBackgroundBoundLocked cancels an armed bound re-evaluation. The caller
// must hold c.mutex — `reap` calls it from inside its own critical section.
func (c *child) stopBackgroundBoundLocked() {
	if c.backgroundBoundTimer != nil {
		c.backgroundBoundTimer.Stop()
		c.backgroundBoundTimer = nil
	}
}
