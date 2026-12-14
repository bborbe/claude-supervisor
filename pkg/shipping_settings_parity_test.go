// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pkg

import (
	"encoding/json"
	"os/exec"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

// Ported from scripts/tests/test_shipping_settings.py.
//
// SC5 — a shipping worker never needs the permission channel to edit or commit.
//
// The settings live in server/shipping-settings.mjs because the server applies
// them; a Go copy of the allowlist would pass while the module drifted, which is
// the failure this test exists to catch. So it reads the real module through
// `node`, exactly as the Python did.
const shippingSettingsModule = "../server/shipping-settings.mjs"

// shippingSettings invokes `shippingSettings(arg)` from the JS module through
// node and decodes its JSON result. A `null` result decodes to a nil map.
func shippingSettings(arg any) map[string]any {
	payload, err := json.Marshal(arg)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	source := "import(process.argv[1]).then(m => process.stdout.write(" +
		"JSON.stringify(m.shippingSettings(JSON.parse(process.argv[2])))))"
	module, err := filepath.Abs(shippingSettingsModule)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	out, err := exec.Command(
		"node", "--input-type=module", "-e", source, module, string(payload),
	).Output()
	gomega.Expect(err).NotTo(gomega.HaveOccurred(), "node is required to read the JS module")
	var decoded map[string]any
	gomega.Expect(json.Unmarshal(out, &decoded)).To(gomega.Succeed())
	return decoded
}

var _ = ginkgo.Describe("server/shipping-settings.mjs: a shipping worker never needs the permission channel", func() {
	ginkgo.BeforeEach(func() {
		if _, err := exec.LookPath("node"); err != nil {
			ginkgo.Skip("node is required to read the JS module")
		}
	})

	ginkgo.It("grants acceptEdits and the three git allow entries, and nothing for a non-shipping worker", func() {
		settings := shippingSettings(true)
		permissions, ok := settings["permissions"].(map[string]any)
		gomega.Expect(ok).To(gomega.BeTrue(), "shippingSettings(true) carries no permissions object")
		gomega.Expect(permissions["defaultMode"]).To(gomega.Equal("acceptEdits"))
		gomega.Expect(permissions["allow"]).To(gomega.ConsistOf(
			"Bash(git add:*)",
			"Bash(git commit:*)",
			"Bash(git push:*)",
		))

		// The negative control: a non-shipping worker is spawned without them.
		gomega.Expect(shippingSettings(false)).To(gomega.BeNil())
		gomega.Expect(shippingSettings(nil)).To(gomega.BeNil())
	})
})
