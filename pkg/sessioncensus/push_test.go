// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sessioncensus

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// fixedCredentialSource answers a fixed credential.
type fixedCredentialSource struct {
	credential Credentials
	err        error
}

func (f fixedCredentialSource) Credentials(_ context.Context) (Credentials, error) {
	return f.credential, f.err
}

// recordedRequest is one request the test server saw.
type recordedRequest struct {
	method string
	path   string
	header http.Header
	body   string
}

// pushRecorder serves a fixed status and records the request.
type pushRecorder struct {
	mu       sync.Mutex
	status   int
	requests []recordedRequest
}

func (r *pushRecorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	_ = req.Body.Close()
	r.mu.Lock()
	r.requests = append(r.requests, recordedRequest{
		method: req.Method,
		path:   req.URL.Path,
		header: req.Header.Clone(),
		body:   string(body),
	})
	r.mu.Unlock()
	w.WriteHeader(r.status)
}

func (r *pushRecorder) request(index int) recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests[index]
}

func (r *pushRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

// recordingCommandRunner records every command and answers a per-field output.
type recordingCommandRunner struct {
	mu       sync.Mutex
	commands []Command
	outputs  map[string]string
	err      error
}

func (r *recordingCommandRunner) Run(_ context.Context, cmd Command) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commands = append(r.commands, cmd)
	if r.err != nil {
		return nil, r.err
	}
	return []byte(r.outputs[cmd.Args[0]]), nil
}

func (r *recordingCommandRunner) command(index int) Command {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.commands[index]
}

var _ = ginkgo.Describe("push: the request shape and the credential argv", func() {
	ginkgo.It("PUTs the body to the frozen group with Basic auth", func() {
		recorder := &pushRecorder{status: http.StatusOK}
		server := httptest.NewServer(recorder)
		defer server.Close()
		pusher := PushgatewayPusher{
			URL:         server.URL,
			Credentials: fixedCredentialSource{credential: Credentials{Username: "alice", Password: "secret"}},
			Client:      server.Client(),
		}

		gomega.Expect(pusher.Push(context.Background(), "hello exposition")).To(gomega.Succeed())

		gomega.Expect(recorder.count()).To(gomega.Equal(1))
		request := recorder.request(0)
		gomega.Expect(request.method).To(gomega.Equal(http.MethodPut))
		gomega.Expect(request.path).To(gomega.Equal(PushGroup))
		gomega.Expect(request.header.Get("Content-Type")).
			To(gomega.Equal("text/plain; version=0.0.4"))
		expectedAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:secret"))
		gomega.Expect(request.header.Get("Authorization")).To(gomega.Equal(expectedAuth))
		gomega.Expect(request.body).To(gomega.Equal("hello exposition"))
	})

	ginkgo.It("accepts 202 as well as 200", func() {
		recorder := &pushRecorder{status: http.StatusAccepted}
		server := httptest.NewServer(recorder)
		defer server.Close()
		pusher := PushgatewayPusher{
			URL:         server.URL,
			Credentials: fixedCredentialSource{credential: Credentials{Username: "a", Password: "b"}},
			Client:      server.Client(),
		}
		gomega.Expect(pusher.Push(context.Background(), "body")).To(gomega.Succeed())
	})

	ginkgo.It("names the status code of any other response", func() {
		recorder := &pushRecorder{status: http.StatusInternalServerError}
		server := httptest.NewServer(recorder)
		defer server.Close()
		pusher := PushgatewayPusher{
			URL:         server.URL,
			Credentials: fixedCredentialSource{credential: Credentials{Username: "a", Password: "b"}},
			Client:      server.Client(),
		}
		err := pusher.Push(context.Background(), "body")
		gomega.Expect(err).To(gomega.HaveOccurred())
		gomega.Expect(err.Error()).To(gomega.ContainSubstring("500"))
	})

	ginkgo.It("reads the credential with the frozen argv", func() {
		runner := &recordingCommandRunner{outputs: map[string]string{
			"username": " alice\n",
			"password": "secret \n",
		}}
		reader := TeamVaultCredentials{Runner: runner}

		credential, err := reader.Credentials(context.Background())

		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(credential).To(gomega.Equal(Credentials{Username: "alice", Password: "secret"}))
		gomega.Expect(runner.commands).To(gomega.HaveLen(2))
		gomega.Expect(runner.command(0).Args).To(gomega.Equal(
			[]string{"username", "--teamvault-key", TeamVaultKey},
		))
		gomega.Expect(runner.command(1).Args).To(gomega.Equal(
			[]string{"password", "--teamvault-key", TeamVaultKey},
		))
	})
})
