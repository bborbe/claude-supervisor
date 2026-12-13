// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package sweepgate

import "context"

// diskPages is the fixture reader these specs drive: a thin alias over
// NewDiskPageReader, kept so the specs read as `diskPages{vault}`.
//
// The parsing lives in NewDiskPageReader rather than here so the managerfleet
// fixtures use the same one; two copies of the member parser would be two
// answers to "what does this vault declare".
type diskPages struct{ vault string }

func (d diskPages) Page(
	ctx context.Context, kind, id string,
) (PageDocument, error) {
	return NewDiskPageReader(d.vault).Page(ctx, kind, id)
}
