// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerfleet

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
)

// stateKeyTask is one task's contribution to the state key, in hashing order.
type stateKeyTask struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	Phase     string `json:"phase"`
	DeferDate string `json:"defer_date"`
}

// StateKey names the state a manager is waiting in: sha256, hex, over its bucket
// and, for every non-terminal tracked task sorted by name, the task's name,
// status, phase and defer_date.
//
// Two censuses give the same key exactly when the manager is in the same bucket
// over the same open tasks in the same states. That is what "already driven"
// means: a manager that was driven in this state and has not moved is not driven
// again, and any change — a task finishing, a phase moving, a defer date set or
// cleared, a task filed — is a new key.
//
// Terminal tasks are left out on purpose: a subject's finished tasks only grow,
// and a key that moved with them would re-drive a waiting manager for nothing. A
// task BECOMING terminal still moves the key, because it leaves the hashed set.
// Liveness is left out too: a worker coming or going changes the bucket when it
// matters, and the bucket is hashed.
//
// The encoding is JSON, so no field value can run into the next one. It is pure:
// the order the tasks arrive in does not matter.
func StateKey(bucket Bucket, tasks []TaskFacts) string {
	open := make([]stateKeyTask, 0, len(tasks))
	for _, task := range tasks {
		if task.Class == ClassTerminal {
			continue
		}
		open = append(open, stateKeyTask{
			Name:      task.Name,
			Status:    task.Status,
			Phase:     task.Phase,
			DeferDate: task.DeferDate,
		})
	}
	sort.SliceStable(open, func(i, j int) bool { return open[i].Name < open[j].Name })
	// Marshal of a string and a slice of string-only structs cannot fail.
	encoded, _ := json.Marshal(struct {
		Bucket Bucket         `json:"bucket"`
		Tasks  []stateKeyTask `json:"tasks"`
	}{Bucket: bucket, Tasks: open})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
