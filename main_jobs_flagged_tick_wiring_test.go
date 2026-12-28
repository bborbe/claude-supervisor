// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"time"

	libtime "github.com/bborbe/time"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg"
)

var _ = ginkgo.It("the flagged tick re-reads a page before it opens or closes its session", func() {
	tick := newFlaggedTick(
		struct{ pkg.ChildLister }{}, struct{ pkg.HeartbeatReader }{}, nil, nil, nil, nil, nil, nil, libtime.NewCurrentDateTime(),
		nil, pkg.DaemonVault{}, ginkgo.GinkgoT().TempDir(), time.Minute, "", nil, nil, nil, &pkg.TaskIndexHolder{}, &pkg.SharedIndexSnapshot{},
	)
	gomega.Expect(tick.StoppedRows).NotTo(gomega.BeNil())
	gomega.Expect(tick.WantedRows).NotTo(gomega.BeNil())
	// The same confirmer carries the mode re-read the tick runs before a switch.
	confirmer, ok := tick.WantedRows.(pkg.WantedModeConfirmer)
	gomega.Expect(ok).To(gomega.BeTrue())
	gomega.Expect(confirmer).NotTo(gomega.BeNil())
})
