// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package blockedrowrouting

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/escalationmanager"
)

// These specs live in the internal package so they can swap the seams
// (ownerNamed, defaultResolver). They register into the global Ginkgo suite
// that routing_test.go starts.

var _ = ginkgo.Describe("composition seams", func() {
	ginkgo.It("obeys the lint's owner_named predicate", func() {
		originalOwnerNamed := ownerNamed
		originalResolver := defaultResolver
		defer func() {
			ownerNamed = originalOwnerNamed
			defaultResolver = originalResolver
		}()

		called := false
		ownerNamed = func(string, string) bool { return true }
		defaultResolver = func(
			_ context.Context, _ string,
		) (escalationmanager.Result, error) {
			called = true
			return escalationmanager.Result{Manager: "Topic Manager", Source: "chain"}, nil
		}

		record, err := Routing(context.Background(), "waiting on the build", "", "T", nil)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(record).To(gomega.BeNil())
		gomega.Expect(called).To(gomega.BeFalse(), "an owner-named closer must not resolve")
	})

	ginkgo.It("routes when the lint's owner_named says no owner", func() {
		// The fixture is a body a private copy of OWNER_RE WOULD match (`the manager is on
		// it`). A Routing that ORed in a private regex would return nil here and fail —
		// the direction that catches an ADDED copy, not only a replaced one.
		originalOwnerNamed := ownerNamed
		originalResolver := defaultResolver
		defer func() {
			ownerNamed = originalOwnerNamed
			defaultResolver = originalResolver
		}()

		ownerNamed = func(string, string) bool { return false }
		defaultResolver = func(
			_ context.Context, _ string,
		) (escalationmanager.Result, error) {
			return escalationmanager.Result{Manager: "Topic Manager", Source: "chain"}, nil
		}

		record, err := Routing(context.Background(), "the manager is on it", "", "T", nil)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(record).NotTo(gomega.BeNil())
		gomega.Expect(record.Manager).To(gomega.Equal("Topic Manager"))
	})

	ginkgo.It("calls the default escalation-manager resolver with the task title", func() {
		originalOwnerNamed := ownerNamed
		originalResolver := defaultResolver
		defer func() {
			ownerNamed = originalOwnerNamed
			defaultResolver = originalResolver
		}()

		ownerNamed = func(string, string) bool { return false }
		seenTitle := ""
		defaultResolver = func(
			_ context.Context, title string,
		) (escalationmanager.Result, error) {
			seenTitle = title
			return escalationmanager.Result{Manager: "fleet", Source: "fleet"}, nil
		}

		record, err := Routing(
			context.Background(), "waiting on the build", "", "Some Blocked Subject", nil)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(seenTitle).To(gomega.Equal("Some Blocked Subject"))
		gomega.Expect(record).NotTo(gomega.BeNil())
		gomega.Expect(record.Manager).To(gomega.Equal("fleet"))
		gomega.Expect(record.Source).To(gomega.Equal("fleet"))
	})
})
