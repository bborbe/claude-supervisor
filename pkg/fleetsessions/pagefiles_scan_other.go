// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build !darwin

package fleetsessions

import (
	"errors"
	"time"
)

// dirEntryInfo is one direct child of a page directory as the directory scan
// reports it: name, vnode type, and the size and modification time of a regular
// file.
type dirEntryInfo struct {
	name      string
	objType   uint32
	size      int64
	modTime   time.Time
	sizeKnown bool
}

// bulkListPageDir reports that no bulk directory scan exists on this platform;
// scanPageDirEntries then falls back to the per-entry path.
func bulkListPageDir(_ string) ([]dirEntryInfo, error) {
	return nil, errors.New("bulk directory scan unsupported")
}
