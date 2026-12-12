// SPDX-License-Identifier: Apache-2.0

package obs

import "io/fs"

// noFollow is absent on Windows, where opening a link needs privileges the
// server does not have.
const noFollow = 0

// ownedByAnother is never true on Windows, where files carry no user id of
// this form.
func ownedByAnother(fs.FileInfo) (uid int, other bool) { return 0, false }
