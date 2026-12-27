// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package main

import (
	"embed"
	"io/fs"
	"log"
)

// frontendDist carries the built session page into the binary. `make frontend`
// builds it; only .gitkeep is committed, which keeps this directive compiling on a
// fresh clone. A binary built without it answers 503 on `/` and works otherwise.
//
//go:embed all:frontend/dist
var frontendDist embed.FS

// sessionPageFiles returns the root of the embedded frontend.
func sessionPageFiles() fs.FS {
	dist, err := fs.Sub(frontendDist, "frontend/dist")
	if err != nil {
		log.Fatalf("open embedded frontend failed: %v", err)
	}
	return dist
}
