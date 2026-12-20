// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build !darwin

package fleetsessions

import (
	"context"
	"errors"
)

// bulkListPageDir reports that no bulk directory scan exists on this platform;
// scanPageDirEntries then falls back to the per-entry path.
func bulkListPageDir(_ context.Context, _ string) ([]dirEntryInfo, error) {
	return nil, errors.New("bulk directory scan unsupported")
}
