// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package notifygate_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/notifygate"
)

// deliveryFixture is `testdata/delivery.json`: every case captured by running
// `scripts/notify-gate.py` itself before any change, one list per function. The values here are
// the Python's own output, not hand-written expectations — that is what makes the file a parity
// contract rather than a restatement of the Go.
type deliveryFixture struct {
	RenderMessage []struct {
		Gate struct {
			Owner string `json:"owner"`
			Text  string `json:"text"`
		} `json:"gate"`
		Out string `json:"out"`
	} `json:"render_message"`
	CurlConfigUser []struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Out      string `json:"out"`
	} `json:"curl_config_user"`
	PublishBody []struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Out     string `json:"out"`
	} `json:"publish_body"`
	LoadConfig []struct {
		Label string  `json:"label"`
		Raw   *string `json:"raw"`
		outcome
	} `json:"load_config"`
	ResolveEndpoint []struct {
		Label  string          `json:"label"`
		Config json.RawMessage `json:"config"`
		outcome
	} `json:"resolve_endpoint"`
	TeamvaultField []struct {
		Field string `json:"field"`
		Key   string `json:"key"`
		Calls []call `json:"calls"`
		outcome
	} `json:"teamvault_field"`
	Publish []struct {
		Label string `json:"label"`
		Base  string `json:"base"`
		Calls []call `json:"calls"`
		outcome
	} `json:"publish"`
	PublishUnresolvable struct {
		Label string `json:"label"`
		Calls []call `json:"calls"`
		outcome
	} `json:"publish_unresolvable"`
	MissingBinary outcome `json:"missing_binary"`
}

type call struct {
	Argv  []string `json:"argv"`
	Stdin *string  `json:"stdin"`
}

type outcome struct {
	Kind    string          `json:"kind"`
	Value   json.RawMessage `json:"value"`
	Message string          `json:"message"`
}

// loadDeliveryFixture decodes testdata/delivery.json.
//
// ⚠️ UseNumber, because the fixture's `number` case must name Python's `int` in its refusal and
// a plain decode turns it into a float64.
func loadDeliveryFixture() deliveryFixture {
	path := filepath.Join("testdata", "delivery.json")
	data, err := os.ReadFile(path) // #nosec G304 -- a test fixture in this package.
	gomega.Expect(err).To(gomega.BeNil())
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	var fixture deliveryFixture
	gomega.Expect(decoder.Decode(&fixture)).To(gomega.Succeed())
	return fixture
}

// scriptedRunner replays a captured call sequence and asserts the port issued exactly it.
//
// The recorded `argv` and `stdin` ARE the parity evidence for the shell-outs: a fake that only
// returned canned output would pass while the port passed the credential on argv instead of on
// stdin, which is the one mistake this seam exists to catch.
func scriptedRunner(calls []call, answer func(index int) notifygate.Result) notifygate.Runner {
	index := 0
	return func(_ context.Context, name string, args []string, stdin string) (notifygate.Result, error) {
		gomega.Expect(index).To(gomega.BeNumerically("<", len(calls)), "more calls than captured")
		expected := calls[index]
		index++
		// The Python's argv excludes the binary name; `name` plus `args` must reproduce it.
		gomega.Expect(append([]string{name}, args...)).To(gomega.Equal(expected.Argv))
		if expected.Stdin == nil {
			gomega.Expect(stdin).To(gomega.BeEmpty())
		} else {
			gomega.Expect(stdin).To(gomega.Equal(*expected.Stdin))
		}
		return answer(index - 1), nil
	}
}

var _ = ginkgo.Describe("notify-gate delivery", func() {
	var ctx context.Context
	var fixture deliveryFixture

	ginkgo.BeforeEach(func() {
		ctx = context.Background()
		fixture = loadDeliveryFixture()
	})

	ginkgo.Describe("RenderMessage", func() {
		ginkgo.It("names the gate, its normalised text and the reply rule", func() {
			gomega.Expect(fixture.RenderMessage).NotTo(gomega.BeEmpty())
			for _, testCase := range fixture.RenderMessage {
				gate := notifygate.Gate{Owner: testCase.Gate.Owner, Text: testCase.Gate.Text}
				gomega.Expect(notifygate.RenderMessage(gate)).To(gomega.Equal(testCase.Out))
			}
		})
	})

	ginkgo.Describe("CurlConfigUser", func() {
		ginkgo.It("escapes backslash, quote, newline and carriage return", func() {
			gomega.Expect(fixture.CurlConfigUser).NotTo(gomega.BeEmpty())
			for _, testCase := range fixture.CurlConfigUser {
				gomega.Expect(notifygate.CurlConfigUser(testCase.Username, testCase.Password)).
					To(gomega.Equal(testCase.Out))
			}
		})
	})

	ginkgo.Describe("PublishBody", func() {
		ginkgo.It("renders json.dumps' separators, HTML characters and ASCII escapes", func() {
			gomega.Expect(fixture.PublishBody).NotTo(gomega.BeEmpty())
			for _, testCase := range fixture.PublishBody {
				body, err := notifygate.PublishBody(ctx, testCase.Type, testCase.Message)
				gomega.Expect(err).To(gomega.BeNil())
				gomega.Expect(body).To(gomega.Equal(testCase.Out))
			}
		})
	})

	ginkgo.Describe("LoadConfig", func() {
		ginkgo.It("reads an object, defaults a missing file and refuses every other shape", func() {
			gomega.Expect(fixture.LoadConfig).NotTo(gomega.BeEmpty())
			for _, testCase := range fixture.LoadConfig {
				path := filepath.Join(ginkgo.GinkgoT().TempDir(), "config.json")
				if testCase.Raw != nil {
					gomega.Expect(os.WriteFile(path, []byte(*testCase.Raw), 0o600)).
						To(gomega.Succeed())
				}
				config, err := notifygate.LoadConfig(ctx, path)
				if testCase.Label == "broken" {
					// The one arm with no byte parity: the tail of this message is the JSON
					// library's own parse error, and Go's wording is not Python's. The prefix
					// and the exit contract are asserted; the divergence is named in # Progress.
					gomega.Expect(err).NotTo(gomega.BeNil())
					gomega.Expect(err.Error()).To(gomega.HavePrefix(
						"notify-gate: " + path + " is not valid JSON: "))
					continue
				}
				// The captured messages embed the path the Python was pointed at; the case is
				// otherwise byte-identical, so only the path is substituted.
				substituted := strings.ReplaceAll(testCase.Message, "/tmp/ng-config.json", path)
				assertOutcome(withMessage(testCase.outcome, substituted), err, func() any { return config })
			}
		})

		ginkgo.It("keeps an integer an int rather than a float", func() {
			path := filepath.Join(ginkgo.GinkgoT().TempDir(), "config.json")
			gomega.Expect(os.WriteFile(path, []byte("7"), 0o600)).To(gomega.Succeed())
			_, err := notifygate.LoadConfig(ctx, path)
			gomega.Expect(err).NotTo(gomega.BeNil())
			gomega.Expect(err.Error()).To(gomega.ContainSubstring("got int"))
		})
	})

	ginkgo.Describe("ResolveEndpoint", func() {
		ginkgo.It("resolves the endpoint, or refuses naming the defect", func() {
			gomega.Expect(fixture.ResolveEndpoint).NotTo(gomega.BeEmpty())
			configPath := "/tmp/ng-config.json"
			gomega.Expect(os.Setenv("SUPERVISOR_TEAMVAULT_CONFIG", "/tmp/ng-teamvault.json")).
				To(gomega.Succeed())
			defer func() { _ = os.Unsetenv("SUPERVISOR_TEAMVAULT_CONFIG") }()
			for _, testCase := range fixture.ResolveEndpoint {
				ginkgo.By("case " + testCase.Label)
				config := decodeObject(testCase.Config)
				notify, err := notifygate.ResolveEndpoint(ctx, configPath, config)
				if testCase.Kind == "exit" {
					gomega.Expect(err).NotTo(gomega.BeNil())
					gomega.Expect(err.Error()).To(gomega.Equal(testCase.Message))
					continue
				}
				gomega.Expect(err).To(gomega.BeNil())
				var expected []any
				gomega.Expect(json.Unmarshal(testCase.Value, &expected)).To(gomega.Succeed())
				gomega.Expect(notify.Env).To(gomega.Equal(expected[0]))
				endpoint := expected[1].(map[string]any)
				gomega.Expect(notify.BaseURL).To(gomega.Equal(endpoint["baseUrl"]))
				gomega.Expect(notify.TeamvaultKey).To(gomega.Equal(endpoint["teamvaultKey"]))
				gomega.Expect(notify.Type).To(gomega.Equal(expected[2]))
			}
		})
	})

	ginkgo.Describe("TeamvaultField", func() {
		ginkgo.It("passes the config and key on argv and trims the value", func() {
			gomega.Expect(fixture.TeamvaultField).NotTo(gomega.BeEmpty())
			for _, testCase := range fixture.TeamvaultField {
				runner := scriptedRunner(testCase.Calls, func(index int) notifygate.Result {
					if testCase.Kind == "exit" {
						return notifygate.Result{ExitCode: 1, Stderr: "teamvault: key not found: grp/missing\n"}
					}
					if testCase.Field == "username" {
						return notifygate.Result{Stdout: "the-user\n"}
					}
					return notifygate.Result{Stdout: "the-pass\n"}
				})
				value, err := notifygate.TeamvaultField(
					ctx, runner, "/tmp/ng-teamvault.json", testCase.Field, testCase.Key)
				assertOutcome(testCase.outcome, err, func() any { return value })
			}
		})
	})

	ginkgo.Describe("Publish", func() {
		ginkgo.It("posts the rendered body with the credential on stdin", func() {
			gomega.Expect(fixture.Publish).NotTo(gomega.BeEmpty())
			for _, testCase := range fixture.Publish {
				runner := scriptedRunner(testCase.Calls, func(index int) notifygate.Result {
					switch index {
					case 0:
						return notifygate.Result{Stdout: "the-user\n"}
					case 1:
						return notifygate.Result{Stdout: "the-pass\n"}
					}
					return publishAnswer(testCase.Label)
				})
				target := testNotify()
				target.BaseURL = testCase.Base
				value, err := notifygate.Publish(ctx, runner, target, "hello\nworld")
				assertOutcome(testCase.outcome, err, func() any { return value })
			}
		})

		ginkgo.It("propagates a credential that does not resolve", func() {
			testCase := fixture.PublishUnresolvable
			runner := scriptedRunner(testCase.Calls, func(int) notifygate.Result {
				return notifygate.Result{ExitCode: 1, Stderr: "teamvault: key not found: grp/missing\n"}
			})
			// The captured run used a key that resolves to nothing, so the target names it.
			unresolvable := testNotify()
			unresolvable.TeamvaultKey = "grp/missing"
			value, err := notifygate.Publish(ctx, runner, unresolvable, "hello")
			assertOutcome(testCase.outcome, err, func() any { return value })
		})
	})

	ginkgo.Describe("a missing binary", func() {
		ginkgo.It("names the remedy rather than surfacing a spawn error", func() {
			runner := func(context.Context, string, []string, string) (notifygate.Result, error) {
				return notifygate.Result{}, os.ErrNotExist
			}
			_, err := notifygate.TeamvaultField(ctx, runner, "/tmp/ng-teamvault.json", "username", "k")
			gomega.Expect(err).NotTo(gomega.BeNil())
			// The captured text embeds Python's OSError wording, which Go cannot reproduce; the
			// prefix and the remedy are the port's contract, and the divergence is named in
			// # Progress rather than hidden by a looser assertion everywhere.
			gomega.Expect(err.Error()).To(gomega.HavePrefix("notify-gate: cannot run teamvault-cli: "))
			gomega.Expect(err.Error()).To(gomega.HaveSuffix(" -- is it installed and on PATH?"))
			_, publishErr := notifygate.Publish(ctx, runner, testNotify(), "hello")
			gomega.Expect(publishErr).NotTo(gomega.BeNil())
			gomega.Expect(publishErr.Error()).
				To(gomega.HavePrefix("notify-gate: cannot run teamvault-cli: "))
		})
	})
})

// testNotify is the target the publish fixtures were captured against.
func testNotify() notifygate.Notify {
	return notifygate.Notify{
		Env:             "dev",
		BaseURL:         "http://core",
		TeamvaultKey:    "grp/key/field",
		TeamvaultConfig: "/tmp/ng-teamvault.json",
		Type:            "pending-approval",
	}
}

// publishAnswer is what the captured curl printed for this case.
func publishAnswer(label string) notifygate.Result {
	switch label {
	case "delivered", "trailing-slash":
		return notifygate.Result{Stdout: "{\"ok\": true}\n"}
	case "http-400":
		return notifygate.Result{ExitCode: 22, Stdout: "{\"reason\": \"bad payload\"}\n"}
	case "http-500-bodyless":
		return notifygate.Result{ExitCode: 22, Stderr: "curl: (22) The requested URL returned error: 500"}
	default:
		return notifygate.Result{ExitCode: 7, Stderr: "curl: (7) Failed to connect to core port 80"}
	}
}

// assertOutcome compares one call against its captured arm: a `kind: exit` case must produce an
// error carrying the Python's own message, and an `ok` case must produce its value.
func assertOutcome(captured outcome, err error, value func() any) {
	if captured.Kind == "exit" {
		gomega.Expect(err).NotTo(gomega.BeNil())
		gomega.Expect(err.Error()).To(gomega.Equal(captured.Message))
		return
	}
	gomega.Expect(err).To(gomega.BeNil())
	var expected any
	gomega.Expect(json.Unmarshal(captured.Value, &expected)).To(gomega.Succeed())
	if expected == nil {
		return
	}
	actual, marshalErr := json.Marshal(value())
	gomega.Expect(marshalErr).To(gomega.BeNil())
	rendered, marshalErr := json.Marshal(expected)
	gomega.Expect(marshalErr).To(gomega.BeNil())
	gomega.Expect(string(actual)).To(gomega.Equal(string(rendered)))
}

// withMessage returns the captured arm with its message replaced, for the cases whose text
// embeds a path the test chose.
func withMessage(captured outcome, message string) outcome {
	captured.Message = message
	return captured
}

// decodeObject decodes a fixture's config into the map shape the port takes.
func decodeObject(raw json.RawMessage) map[string]any {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var object map[string]any
	gomega.Expect(decoder.Decode(&object)).To(gomega.Succeed())
	return object
}
