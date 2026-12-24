// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package fleetboard

import (
	"sync"
	"testing"
)

// TestTaskTitleForConcurrent drives the lazy normalized-title initializer from
// many goroutines on one shared index — the way the answer-tier resolver calls
// it on a VaultIndexCache entry. Run with -race: an unsynchronized lazy build is
// a data race (and a concurrent map write) that can crash the daemon.
func TestTaskTitleForConcurrent(t *testing.T) {
	idx := NewVaultIndex(VaultIndexInput{
		TaskTitles: []string{"Task One", "Task Two", "Task Three"},
		TaskPaths:  map[string]string{"task one": "25 Tasks/Task One.md"},
	})

	const callers = 32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, _, ok := idx.TaskTitleFor("Task One"); !ok {
				t.Errorf("TaskTitleFor did not match Task One")
			}
			if !idx.HasTaskFile("Task Two") {
				t.Errorf("HasTaskFile did not match Task Two")
			}
		}()
	}
	close(start)
	wg.Wait()
}
