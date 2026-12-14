// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package handler

import (
	"context"
	"testing"

	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

// The REST answer route derives the answer's kind from the body's shape, which
// made a question park's deny unreachable: a deny is a permission-kind answer, so
// the registry refused the mismatch and the park stayed open while the caller was
// told it was answered. These specs pin the kind to the park.
func TestAnswerFromCarriesTheMessageOnAQuestionDeny(t *testing.T) {
	g := gomega.NewWithT(t)

	answer, err := answerFrom(context.Background(), answerRequest{
		Behavior: "deny",
		Message:  pkg.ManagerPrefix + " option-a",
	}, pkg.AnswerKindQuestion)
	g.Expect(err).To(gomega.Succeed())

	g.Expect(answer.Kind).To(gomega.Equal(pkg.AnswerKindQuestion))
	g.Expect(answer.Behavior).To(gomega.Equal("deny"))
	g.Expect(answer.Message).To(gomega.Equal(pkg.ManagerPrefix + " option-a"))
}

func TestAnswerFromFoldsAnswersIntoTheMessage(t *testing.T) {
	g := gomega.NewWithT(t)

	answer, err := answerFrom(context.Background(), answerRequest{
		Behavior: "deny",
		Answers:  map[string]string{"Which option?": "option-a"},
	}, pkg.AnswerKindQuestion)
	g.Expect(err).To(gomega.Succeed())

	g.Expect(answer.Kind).To(gomega.Equal(pkg.AnswerKindQuestion))
	g.Expect(answer.Message).To(gomega.Equal(pkg.ManagerPrefix + " option-a"))
}

func TestAnswerFromKeepsAPermissionParkAPermissionAnswer(t *testing.T) {
	g := gomega.NewWithT(t)

	// A deny on a permission park must not be promoted to a question kind, or the
	// registry would refuse the mismatch and the gate would stay open.
	answer, err := answerFrom(context.Background(), answerRequest{
		Behavior: "deny",
		Message:  "prod write refused",
	}, pkg.AnswerKindPermission)
	g.Expect(err).To(gomega.Succeed())

	g.Expect(answer.Kind).To(gomega.Equal(pkg.AnswerKindPermission))
	g.Expect(answer.Message).To(gomega.Equal("prod write refused"))
}

func TestAnswerFromStillRefusesAnUnknownVerdict(t *testing.T) {
	g := gomega.NewWithT(t)

	// An omitted or unknown verdict used to default to allow, which made a
	// malformed request an authorisation.
	_, err := answerFrom(context.Background(), answerRequest{Behavior: "maybe"}, "")
	g.Expect(err).To(gomega.HaveOccurred())
}
