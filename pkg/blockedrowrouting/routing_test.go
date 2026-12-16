// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package blockedrowrouting_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/errors"

	"github.com/bborbe/claude-supervisor/pkg/blockedrowrouting"
	"github.com/bborbe/claude-supervisor/pkg/escalationmanager"
)

// goldenPath is the routing parity golden captured from
// `scripts/blocked-row-routing.py` via
// `scripts/tests/testdata/blocked-row-routing/capture.py` over the cases in
// `scripts/tests/test_blocked_row_routing.py`. The Python is the oracle, so the
// Go port must not disagree about a single case.
const goldenPath = "../../scripts/tests/testdata/blocked-row-routing/golden.json"

type goldenResolver struct {
	Manager string `json:"manager"`
	Source  string `json:"source"`
}

type goldenRoute struct {
	Manager string `json:"manager"`
	Source  string `json:"source"`
}

type goldenCase struct {
	Name       string          `json:"name"`
	CloserBody string          `json:"closer_body"`
	RowText    string          `json:"row_text"`
	TaskTitle  string          `json:"task_title"`
	Resolver   *goldenResolver `json:"resolver"`
	Route      *goldenRoute    `json:"route"`
	Error      *string         `json:"error"`
}

func loadGoldenCases() []goldenCase {
	body, err := os.ReadFile(goldenPath)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	var payload struct {
		Cases []goldenCase `json:"cases"`
	}
	gomega.Expect(json.Unmarshal(body, &payload)).To(gomega.Succeed())
	gomega.Expect(payload.Cases).NotTo(gomega.BeEmpty())
	return payload.Cases
}

func TestBlockedRowRouting(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Blocked Row Routing Suite")
}

var _ = ginkgo.Describe("Routing", func() {
	// No Python interpreter is available to any spec in this block: PATH holds only
	// shims whose `python3` exits 127, so a port that shelled out to
	// `scripts/blocked-row-routing.py` could not pass the parity run or the
	// per-branch tests.
	ginkgo.BeforeEach(func() {
		bin := ginkgo.GinkgoT().TempDir()
		for _, name := range []string{"python", "python3"} {
			gomega.Expect(os.WriteFile(filepath.Join(bin, name),
				[]byte("#!/bin/sh\nexit 127\n"), 0o700)).To(gomega.Succeed())
		}
		originalPath, hadPath := os.LookupEnv("PATH")
		gomega.Expect(os.Setenv("PATH", bin)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() {
			if hadPath {
				_ = os.Setenv("PATH", originalPath)
			} else {
				_ = os.Unsetenv("PATH")
			}
		})
	})

	ginkgo.It("answers exactly what the Python answered for every golden case", func() {
		for _, test := range loadGoldenCases() {
			resolver, seenTitle := stubResolverFor(test)
			record, err := blockedrowrouting.Routing(
				context.Background(), test.CloserBody, test.RowText, test.TaskTitle, resolver)

			if test.Error != nil {
				gomega.Expect(err).To(gomega.HaveOccurred(), test.Name)
				gomega.Expect(err.Error()).To(gomega.Equal(*test.Error), test.Name)
				continue
			}
			gomega.Expect(err).NotTo(gomega.HaveOccurred(), test.Name)
			if test.Route == nil {
				gomega.Expect(record).To(gomega.BeNil(), test.Name)
				continue
			}
			gomega.Expect(record).NotTo(gomega.BeNil(), test.Name)
			gomega.Expect(record.Manager).To(gomega.Equal(test.Route.Manager), test.Name)
			gomega.Expect(record.Source).To(gomega.Equal(test.Route.Source), test.Name)
			gomega.Expect(*seenTitle).To(gomega.Equal(test.TaskTitle), test.Name)
		}
	})

	// The branches the fixture set pins, stated explicitly so a fixture edit
	// cannot quietly drop one.
	ginkgo.DescribeTable("per branch",
		func(closerBody, rowText string, wantRouted bool) {
			resolver := func(
				_ context.Context, _ string,
			) (escalationmanager.Result, error) {
				return escalationmanager.Result{
					Manager: "Topic Manager",
					Source:  escalationmanager.SourceChain,
				}, nil
			}
			record, err := blockedrowrouting.Routing(
				context.Background(), closerBody, rowText, "Some Blocked Subject", resolver)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			if wantRouted {
				gomega.Expect(record).NotTo(gomega.BeNil())
				gomega.Expect(record.Manager).To(gomega.Equal("Topic Manager"))
				gomega.Expect(record.Source).To(gomega.Equal("chain"))
				return
			}
			gomega.Expect(record).To(gomega.BeNil())
		},
		ginkgo.Entry("an ownerless closer routes",
			"waiting on the build", "", true),
		ginkgo.Entry("an owner named in the body does not route",
			"the supervisor is handling it", "", false),
		ginkgo.Entry("an owner named in the ⏰ Ends: line does not route",
			"blocked on the release", "blocked on the release\n⏰ Ends: v0.295.0 tagged", false),
		ginkgo.Entry("a hex wait is the known false no-route",
			"waiting on commit 64b708ab", "", false),
		ginkgo.Entry("waiting on someone routes",
			"waiting on someone", "", true),
	)

	ginkgo.It("propagates an unresolvable manager rather than reading as no routing", func() {
		resolver := func(_ context.Context, _ string) (escalationmanager.Result, error) {
			return escalationmanager.Result{},
				errors.New(context.Background(), "the registry could not be read")
		}
		record, err := blockedrowrouting.Routing(
			context.Background(), "waiting on the build", "", "Some Blocked Subject", resolver)
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.Equal("the registry could not be read"))
		gomega.Expect(record).To(gomega.BeNil())
	})

	ginkgo.It("contains no exec.Command in its non-test sources", func() {
		entries, err := os.ReadDir(".")
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		checked := 0
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") ||
				strings.HasSuffix(name, "_test.go") {
				continue
			}
			body, readErr := os.ReadFile(name)
			gomega.Expect(readErr).NotTo(gomega.HaveOccurred())
			gomega.Expect(string(body)).NotTo(gomega.ContainSubstring("os/exec"), name)
			gomega.Expect(string(body)).NotTo(gomega.ContainSubstring("exec.Command"), name)
			checked++
		}
		gomega.Expect(checked).NotTo(gomega.BeZero(), "the package has no source files")
	})
})

// stubResolverFor builds the stub resolver a golden case names and captures the
// task title it is called with.
func stubResolverFor(test goldenCase) (blockedrowrouting.Resolver, *string) {
	var seenTitle string
	if test.Error != nil {
		message := *test.Error
		return func(_ context.Context, _ string) (escalationmanager.Result, error) {
			return escalationmanager.Result{}, errors.New(context.Background(), message)
		}, &seenTitle
	}
	if test.Resolver == nil {
		return nil, &seenTitle
	}
	manager, source := test.Resolver.Manager, test.Resolver.Source
	return func(_ context.Context, title string) (escalationmanager.Result, error) {
		seenTitle = title
		return escalationmanager.Result{
			Manager: manager,
			Source:  escalationmanager.Source(source),
		}, nil
	}, &seenTitle
}
