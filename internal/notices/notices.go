// SPDX-License-Identifier: Apache-2.0

// Package notices holds the third-party notices of the two binaries: the
// license of every module they link and of Go itself, in full. The licenses
// of most of them require the text to travel with a binary, so it is compiled
// in and printed by the licenses command instead of living only in the source
// tree. The file is generated from the linked packages and a check fails when
// it no longer matches them.
package notices

import _ "embed"

//go:embed third_party.txt
var text string

// Text returns the third-party notices, as generated from the modules the
// binaries link.
func Text() string { return text }
