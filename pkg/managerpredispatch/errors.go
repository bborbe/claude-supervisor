// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerpredispatch

import (
	"context"

	"github.com/bborbe/errors"
)

func errorsWrapf(ctx context.Context, err error, format string, args ...any) error {
	return errors.Wrapf(ctx, err, format, args...)
}

func errorsErrorf(ctx context.Context, format string, args ...any) error {
	return errors.Errorf(ctx, format, args...)
}
