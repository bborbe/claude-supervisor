// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package senddeliverydrill_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
	"github.com/bborbe/claude-supervisor/pkg/senddeliverydrill"
)

func TestSendDeliveryDrill(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Send Delivery Drill Suite")
}

// fakePanes simulates the claude-wrapper pane routes for one pane, keyed on the
// drill's own labels.
type fakePanes struct {
	composer   string
	panes      []paneclient.Pane
	listErr    error
	readErr    error
	typeErr    error
	scrollback []int
	typed      []string
}

func (f *fakePanes) List(context.Context) ([]paneclient.Pane, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.panes, nil
}

func (f *fakePanes) ReadTextScrollback(_ context.Context, _ int, scrollback int) (string, error) {
	f.scrollback = append(f.scrollback, scrollback)
	if f.readErr != nil {
		return "", f.readErr
	}
	return "some output\n❯ " + f.composer + "\n", nil
}

func (f *fakePanes) TypeText(_ context.Context, _ int, text string) error {
	f.typed = append(f.typed, text)
	if f.typeErr != nil {
		return f.typeErr
	}
	switch {
	case strings.Contains(text, "SEND-DELIVERY-DRILL busy"):
		f.composer = "SEND-DELIVERY-DRILL busy" // stranded
	case strings.Contains(text, "SEND-DELIVERY-DRILL idle"):
		f.composer = "" // submitted
	}
	return nil
}

func fakePane() *fakePanes {
	return &fakePanes{panes: []paneclient.Pane{{PaneID: 42}}}
}

var _ = ginkgo.Describe("Run", func() {
	ginkgo.It("refuses without --i-spawned-this-pane", func() {
		out := &bytes.Buffer{}
		drill := &senddeliverydrill.Drill{Panes: fakePane(), Sleep: func(time.Duration) {}, Out: out, Err: out}
		gomega.Expect(drill.Run([]string{"--pane-id", "42"})).To(gomega.Equal(2))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("REFUSED"))
	})

	ginkgo.It("fails when the pane does not exist", func() {
		out := &bytes.Buffer{}
		drill := &senddeliverydrill.Drill{
			Panes: &fakePanes{listErr: os.ErrNotExist},
			Sleep: func(time.Duration) {},
			Out:   out,
			Err:   out,
		}
		gomega.Expect(drill.Run([]string{"--pane-id", "42", "--i-spawned-this-pane"})).To(gomega.Equal(2))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("does not exist"))
	})

	ginkgo.It("reads the pane through the scrollback route and types with a carriage return", func() {
		out := &bytes.Buffer{}
		panes := fakePane()
		drill := &senddeliverydrill.Drill{Panes: panes, Sleep: func(time.Duration) {}, Out: out, Err: out}
		gomega.Expect(drill.Run([]string{"--pane-id", "42", "--i-spawned-this-pane"})).To(gomega.Equal(0))
		gomega.Expect(panes.scrollback).NotTo(gomega.BeEmpty())
		for _, scrollback := range panes.scrollback {
			gomega.Expect(scrollback).To(gomega.Equal(200))
		}
		gomega.Expect(panes.typed).To(gomega.ContainElement("SEND-DELIVERY-DRILL busy\r"))
		gomega.Expect(panes.typed).To(gomega.ContainElement("SEND-DELIVERY-DRILL idle\r"))
	})

	ginkgo.It("reports REPRODUCED when the busy run strands and the idle run submits", func() {
		out := &bytes.Buffer{}
		drill := &senddeliverydrill.Drill{Panes: fakePane(), Sleep: func(time.Duration) {}, Out: out, Err: out}
		code := drill.Run([]string{"--pane-id", "42", "--i-spawned-this-pane"})
		gomega.Expect(code).To(gomega.Equal(0))
		gomega.Expect(out.String()).To(gomega.ContainSubstring("RESULT: REPRODUCED"))
	})
})

var _ = ginkgo.Describe("wrapper base", func() {
	ginkgo.It("accepts a loopback SUPERVISOR_WRAPPER_URL and rejects remote or malformed values", func() {
		previous, hadPrevious := os.LookupEnv("SUPERVISOR_WRAPPER_URL")
		defer func() {
			if hadPrevious {
				_ = os.Setenv("SUPERVISOR_WRAPPER_URL", previous)
			} else {
				_ = os.Unsetenv("SUPERVISOR_WRAPPER_URL")
			}
		}()

		_ = os.Setenv("SUPERVISOR_WRAPPER_URL", "http://127.0.0.1:19999")
		gomega.Expect(senddeliverydrill.New().Panes.(*paneclient.Client).BaseURL()).
			To(gomega.Equal("http://127.0.0.1:19999"))

		_ = os.Setenv("SUPERVISOR_WRAPPER_URL", "http://evil.example:18090")
		gomega.Expect(senddeliverydrill.New().Panes.(*paneclient.Client).BaseURL()).
			To(gomega.Equal("http://localhost:18090"))

		_ = os.Setenv("SUPERVISOR_WRAPPER_URL", "not-a-url")
		gomega.Expect(senddeliverydrill.New().Panes.(*paneclient.Client).BaseURL()).
			To(gomega.Equal("http://localhost:18090"))
	})
})
