// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package podattention_test

import (
	"encoding/json"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/podattention"
)

// storeDoc is testdata/store_client.json — captured by replacing the Python's
// `urllib.request.urlopen` with a recorder, so the URL, method, headers, body and timeout
// of every call are the Python's own, not a guess.
type storeDoc struct {
	Constants struct {
		ProducerKind  string   `json:"producer_kind"`
		LivenessModel string   `json:"liveness_model"`
		LocalHosts    []string `json:"local_hosts"`
		StoreTimeout  float64  `json:"store_timeout"`
	} `json:"constants"`
	IsLocal []struct {
		Label    string `json:"label"`
		Store    string `json:"store"`
		Expected bool   `json:"expected"`
	} `json:"is_local"`
	AuthRefusal []struct {
		Label    string  `json:"label"`
		Store    string  `json:"store"`
		Token    string  `json:"token"`
		Expected *string `json:"expected"`
	} `json:"auth_refusal"`
	Headers []struct {
		Label    string            `json:"label"`
		Token    string            `json:"token"`
		Expected map[string]string `json:"expected"`
	} `json:"headers"`
	PostItem []struct {
		Label   string            `json:"label"`
		URL     string            `json:"url"`
		Method  string            `json:"method"`
		Headers map[string]string `json:"headers"`
		Body    map[string]any    `json:"body"`
		Timeout float64           `json:"timeout"`
	} `json:"post_item"`
	FetchItem struct {
		URL     string            `json:"url"`
		Method  string            `json:"method"`
		Headers map[string]string `json:"headers"`
		Timeout float64           `json:"timeout"`
	} `json:"fetch_item"`
}

func loadStoreDoc() storeDoc {
	raw, err := os.ReadFile("testdata/store_client.json")
	Expect(err).To(BeNil())
	var doc storeDoc
	Expect(json.Unmarshal(raw, &doc)).To(BeNil())
	return doc
}

// lower maps a header set to lowercase keys, because HTTP header names are
// case-insensitive and the Python's spelling (`Content-type`) is not Go's.
func lower(headers map[string]string) map[string]string {
	out := make(map[string]string, len(headers))
	for key, value := range headers {
		out[strings.ToLower(key)] = value
	}
	return out
}

// recorder captures one transport call.
type recorder struct {
	method  string
	target  string
	headers map[string]string
	body    []byte
	timeout float64
}

func (r *recorder) do(method, target string, headers map[string]string, body []byte, timeout float64) ([]byte, error) {
	r.method, r.target, r.headers, r.body, r.timeout = method, target, headers, body, timeout
	return []byte(`{"id":"item-1","state":"open"}`), nil
}

var _ = Describe("pod-attention store client parity", func() {
	It("carries the Python's constants", func() {
		doc := loadStoreDoc()
		Expect(podattention.ProducerKind).To(Equal(doc.Constants.ProducerKind))
		Expect(podattention.LivenessModel).To(Equal(doc.Constants.LivenessModel))
		Expect(podattention.LocalHosts).To(Equal(doc.Constants.LocalHosts))
	})

	It("agrees on is_local for every captured store", func() {
		cases := loadStoreDoc().IsLocal
		Expect(cases).NotTo(BeEmpty())
		truthy := 0
		for _, c := range cases {
			if c.Expected {
				truthy++
			}
		}
		Expect(truthy).To(BeNumerically(">=", 2), "the fixture needs loopback arms")
		Expect(len(cases)-truthy).To(BeNumerically(">=", 2), "and non-loopback arms")
		for _, c := range cases {
			Expect(podattention.IsLocal(c.Store)).To(Equal(c.Expected), c.Label)
		}
	})

	It("agrees on auth_refusal for every captured case", func() {
		cases := loadStoreDoc().AuthRefusal
		Expect(cases).NotTo(BeEmpty())
		for _, c := range cases {
			got := podattention.AuthRefusal(c.Store, c.Token)
			if c.Expected == nil {
				Expect(got).To(BeNil(), c.Label)
				continue
			}
			Expect(got).NotTo(BeNil(), c.Label)
			Expect(*got).To(Equal(*c.Expected), c.Label)
		}
	})

	It("agrees on headers, with and without a token", func() {
		cases := loadStoreDoc().Headers
		Expect(cases).NotTo(BeEmpty())
		for _, c := range cases {
			Expect(lower(podattention.Headers(c.Token))).To(Equal(lower(c.Expected)), c.Label)
		}
	})

	It("posts the Python's exact URL, method, headers, body and timeout", func() {
		doc := loadStoreDoc()
		Expect(doc.PostItem).NotTo(BeEmpty())
		requests := []podattention.PostRequest{
			{Mechanism: "pick", ProducerID: "p1", DedupKey: "k1", Payload: "hello", InterruptClass: "pick"},
			{Mechanism: "permission", ProducerID: "p2", DedupKey: "k2", Payload: "x",
				Options:        []podattention.Option{{Label: "a", Recommended: true}},
				InterruptClass: "gate", LivenessRef: "owner:custom", ExpiresAt: "2026-12-15T00:00:00Z"},
			{Mechanism: "pick", ProducerID: "p3", DedupKey: "k3", Payload: "y", InterruptClass: "pick"},
		}
		Expect(len(requests)).To(Equal(len(doc.PostItem)))
		tokens := []string{"", "tok", ""}
		for i, c := range doc.PostItem {
			rec := &recorder{}
			deps := podattention.StoreDeps{
				Store: "http://127.0.0.1:8080", Token: tokens[i],
				Timeout: doc.Constants.StoreTimeout, Do: rec.do,
			}
			_, err := podattention.PostItem(deps, requests[i])
			Expect(err).To(BeNil(), c.Label)
			Expect(rec.target).To(Equal(c.URL), c.Label)
			Expect(rec.method).To(Equal(c.Method), c.Label)
			Expect(rec.timeout).To(Equal(c.Timeout), c.Label)
			Expect(lower(rec.headers)).To(Equal(lower(c.Headers)), c.Label)
			var body map[string]any
			Expect(json.Unmarshal(rec.body, &body)).To(Succeed(), c.Label)
			Expect(body).To(Equal(c.Body), c.Label)
		}
	})

	It("fetches with the Python's exact URL, method, headers and timeout", func() {
		c := loadStoreDoc().FetchItem
		rec := &recorder{}
		deps := podattention.StoreDeps{
			Store: "http://127.0.0.1:8080", Token: "tok",
			Timeout: loadStoreDoc().Constants.StoreTimeout, Do: rec.do,
		}
		_, err := podattention.FetchItem(deps, "item-9")
		Expect(err).To(BeNil())
		Expect(rec.target).To(Equal(c.URL))
		Expect(rec.method).To(Equal(c.Method))
		Expect(rec.timeout).To(Equal(c.Timeout))
		Expect(lower(rec.headers)).To(Equal(lower(c.Headers)))
	})
})
