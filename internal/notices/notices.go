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

// template is the notice of the head template the server's defacing
// compiles in (data, not a Go module, so the generated file cannot list
// it): its permission holds only while the notice appears in every copy.
//
//go:embed mni_template.txt
var template string

// Text returns the third-party notices: those generated from the modules
// the binaries link, then the head template's.
func Text() string { return text + "\n" + template }
