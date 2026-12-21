// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package collisioncandidates_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/collisioncandidates"
)

func TestCollisionCandidates(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Collision Candidates Suite")
}

func writeTask(dir, name, frontmatter, body string) string {
	path := filepath.Join(dir, name+".md")
	content := "---\n" + frontmatter + "\n---\n" + body + "\n"
	gomega.Expect(os.WriteFile(path, []byte(content), 0o600)).To(gomega.Succeed())
	return path
}

func candidatesFor(tasks []struct{ name, frontmatter, body string }) []collisioncandidates.Candidate {
	dir, err := os.MkdirTemp("", "collision-candidates-*")
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	ginkgo.DeferCleanup(func() { _ = os.RemoveAll(dir) })
	sessions := make([]collisioncandidates.Session, 0, len(tasks))
	for _, task := range tasks {
		path := writeTask(dir, task.name, task.frontmatter, task.body)
		sessions = append(sessions, collisioncandidates.Session{Name: task.name, Path: path})
	}
	found, err := collisioncandidates.FindCandidates(context.Background(), sessions)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return found
}

var _ = ginkgo.Describe("Comparison", func() {
	ginkgo.It("ignores a name-token-only pair", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Update-Go Alpha", "", "Bump the update-go module for alpha."},
			{"Update-Go Beta", "", "Bump the update-go module for beta."},
		})
		gomega.Expect(found).To(gomega.BeEmpty())
	})

	ginkgo.It("ignores a shared parent goal alone", func() {
		goal := "goals:\n    - '[[Leverage Autonomous Agents]]'"
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", goal, "No artifact named here."},
			{"Beta Task", goal, "No artifact named here either."},
		})
		gomega.Expect(found).To(gomega.BeEmpty())
	})

	ginkgo.It("ignores the same repo with different PRs", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "`bborbe/attention-controller` PR #588 changes pkg/attention-item.go."},
			{"Beta Task", "", "`bborbe/attention-controller` PR #589 changes pkg/pane-carrier.go."},
		})
		gomega.Expect(found).To(gomega.BeEmpty())
	})

	ginkgo.It("reports the same repo and same PR number", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "`bborbe/attention-controller` PR #588 changes pkg/attention-item.go."},
			{"Beta Task", "", "Follow-up on `bborbe/attention-controller` PR #588 in the board view."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].A).To(gomega.Equal("Alpha Task"))
		gomega.Expect(found[0].B).To(gomega.Equal("Beta Task"))
		gomega.Expect(found[0].Artifacts).To(gomega.Equal([]string{"bborbe/attention-controller#588"}))
	})

	ginkgo.It("reads a GitHub pull URL as the same artifact", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "See [PR #588](https://github.com/bborbe/attention-controller/pull/588)."},
			{"Beta Task", "", "bborbe/attention-controller#588 is the PR under review."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].Artifacts).To(gomega.Equal([]string{"bborbe/attention-controller#588"}))
	})

	ginkgo.It("reports the same Deployment", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "Restart Deployment attention-controller on nuke."},
			{"Beta Task", "", "Deployment attention-controller logs show the error."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].Artifacts).To(gomega.ContainElement("Deployment attention-controller"))
	})

	ginkgo.It("reports the same StatefulSet", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "Scale StatefulSet kafka-broker to three replicas."},
			{"Beta Task", "", "StatefulSet kafka-broker is crash-looping."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].Artifacts).To(gomega.ContainElement("StatefulSet kafka-broker"))
	})

	ginkgo.It("runs the paired negative and positive control in one input", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Update-Go Alpha", "", "Bump the update-go module for alpha."},
			{"Update-Go Beta", "", "Bump the update-go module for beta."},
			{"Alpha Task", "", "`bborbe/attention-controller` PR #588 changes pkg/attention-item.go."},
			{"Beta Task", "", "Follow-up on `bborbe/attention-controller` PR #588 in the board view."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].Artifacts).To(gomega.Equal([]string{"bborbe/attention-controller#588"}))
	})

	ginkgo.It("ignores a branch prefix as a repo", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "Branch fix/board-arrival-order. PR #588."},
			{"Beta Task", "", "Branch fix/board-arrival-order. PR #588."},
		})
		gomega.Expect(found).To(gomega.BeEmpty())
	})

	ginkgo.It("ignores an artifact stopword", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "Deployment is broken after the restart."},
			{"Beta Task", "", "Deployment is broken again."},
		})
		gomega.Expect(found).To(gomega.BeEmpty())
	})

	ginkgo.It("strips a trailing period from an artifact name", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "Deployment attention-controller is down."},
			{"Beta Task", "", "Restart Deployment attention-controller."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].Artifacts).To(gomega.ContainElement("Deployment attention-controller"))
	})

	ginkgo.It("ignores a trailing period on a repo token", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "PR #588 in bborbe/attention-controller."},
			{"Beta Task", "", "`bborbe/attention-controller` PR #588."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].Artifacts).To(gomega.Equal([]string{"bborbe/attention-controller#588"}))
	})

	ginkgo.It("does not re-pair a GitHub pull URL with another repo on the line", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "`bborbe/vault-ui` see https://github.com/bborbe/attention-controller/pull/588"},
			{"Beta Task", "", "`bborbe/vault-ui` PR #588 is a different change."},
		})
		gomega.Expect(found).To(gomega.BeEmpty())
	})

	ginkgo.It("pairs each PR with its nearest preceding repo on a multi-repo line", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "`bborbe/vault-ui` PR #401 vs `bborbe/attention-controller` PR #589."},
			{"Beta Task", "", "`bborbe/attention-controller` PR #401 is unrelated."},
		})
		gomega.Expect(found).To(gomega.BeEmpty())
	})

	ginkgo.It("pairs a repeated repo token with its own occurrence position", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "`bborbe/vault-ui` PR #401 vs `bborbe/attention-controller` PR #589 and `bborbe/vault-ui` PR #402."},
			{"Beta Task", "", "`bborbe/vault-ui` PR #402 is reviewed."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].Artifacts).To(gomega.Equal([]string{"bborbe/vault-ui#402"}))
	})

	ginkgo.It("accepts a dotted repo from a GitHub pull URL", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "See https://github.com/bborbe/foo.py/pull/588."},
			{"Beta Task", "", "bborbe/foo.py#588 is the PR under review."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].Artifacts).To(gomega.Equal([]string{"bborbe/foo.py#588"}))
	})

	ginkgo.It("does not attach a rejected-URL pull number to the sole repo", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "`bborbe/attention-controller` is the repo. See https://github.com/scripts/foo/pull/588."},
			{"Beta Task", "", "`bborbe/attention-controller` PR #588 is reviewed."},
		})
		gomega.Expect(found).To(gomega.BeEmpty())
	})

	ginkgo.It("reports a single-word lowercase artifact", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "The topic alerts is lagging."},
			{"Beta Task", "", "topic alerts needs a partition bump."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].Artifacts).To(gomega.ContainElement("topic alerts"))
	})

	ginkgo.It("reports a lowercase topic artifact when identifier-shaped", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "The topic alerts-fire is lagging."},
			{"Beta Task", "", "topic alerts-fire needs a partition bump."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].Artifacts).To(gomega.ContainElement("topic alerts-fire"))
	})

	ginkgo.It("ignores a lowercase prose word like topic page", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "The topic page exists under the vault."},
			{"Beta Task", "", "The topic page is absent."},
		})
		gomega.Expect(found).To(gomega.BeEmpty())
	})

	ginkgo.It("attaches a bare PR to the sole repo in the document", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "`bborbe/attention-controller` is the repo. PR #588 adds the view."},
			{"Beta Task", "", "PR #588 in `bborbe/attention-controller` is reviewed."},
		})
		gomega.Expect(found).To(gomega.HaveLen(1))
		gomega.Expect(found[0].Artifacts).To(gomega.Equal([]string{"bborbe/attention-controller#588"}))
	})

	ginkgo.It("does not attach a bare PR when two repos are named", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "`bborbe/vault-ui` and `bborbe/attention-controller`. PR #588."},
			{"Beta Task", "", "PR #588."},
		})
		gomega.Expect(found).To(gomega.BeEmpty())
	})

	ginkgo.It("yields no candidates for empty input", func() {
		found, err := collisioncandidates.FindCandidates(context.Background(), nil)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(found).To(gomega.BeEmpty())
	})

	ginkgo.It("yields no candidates for a single session", func() {
		found := candidatesFor([]struct{ name, frontmatter, body string }{
			{"Alpha Task", "", "`bborbe/attention-controller` PR #588."},
		})
		gomega.Expect(found).To(gomega.BeEmpty())
	})
})

var _ = ginkgo.Describe("Parsing", func() {
	ginkgo.It("drops common words from distinctive tokens", func() {
		tokens := collisioncandidates.DistinctiveTokens("Fix the Build for the Project")
		gomega.Expect(tokens).NotTo(gomega.HaveKey("the"))
		gomega.Expect(tokens).NotTo(gomega.HaveKey("for"))
	})

	ginkgo.It("keeps a distinctive token", func() {
		tokens := collisioncandidates.DistinctiveTokens("Update-Go Module Bump")
		gomega.Expect(tokens).To(gomega.HaveKey("update-go"))
	})

	ginkgo.It("reads parent goals from frontmatter", func() {
		block := "goals:\n    - '[[Goal One]]'\n    - '[[Goal Two]]'"
		goals := collisioncandidates.ParentGoals(block)
		gomega.Expect(goals).To(gomega.HaveKey("Goal One"))
		gomega.Expect(goals).To(gomega.HaveKey("Goal Two"))
	})
})
