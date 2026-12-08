// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package managerfleet answers one question about every live manager session:
// which lifecycle bucket is it in — working, waiting on the operator, waiting on
// something outside the fleet, ready to close, or unreadable.
//
// It is a census, and only a census. It reads the session registry, the manager
// registrations, the vault pages and the sweep gate's own classification, and it
// writes nothing, wakes nobody and closes nothing.
//
// The reduction (BucketFor) is pure and takes facts, not readers, so a consumer
// that later acts on a bucket decides from the same function the census reports
// from. The per-task classification is the sweep gate's (sweepgate.Bucket); this
// package only folds its bucket keys into four classes and never re-derives a
// task rule.
//
// The contract is docs/manager-census.md.
package managerfleet
