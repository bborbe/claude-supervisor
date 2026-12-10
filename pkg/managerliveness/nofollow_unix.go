// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package managerliveness

import "syscall"

// noFollow refuses to open through a symlink, like Python's `O_NOFOLLOW`.
const noFollow = syscall.O_NOFOLLOW
