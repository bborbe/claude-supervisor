// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

//go:build !darwin

package bulkdir

import (
	"context"
	"errors"
)

// bulkScanDirPlatform reports that no bulk directory scan exists on this
// platform; ScanDir then falls back to the per-entry path.
func bulkScanDirPlatform(_ context.Context, _ string) ([]Entry, error) {
	return nil, errors.New("bulk directory scan unsupported")
}
