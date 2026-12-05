// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"io"
	"strings"
	"unicode/utf8"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// nextWidth is the width a "Next:" step is wrapped to.
const nextWidth = 78

// writeNext writes the last line of "quarantine show": what a person can do
// next with the file, wrapped under its label. The words come from
// output.QuarantineNext, which the interactive program shows too.
func writeNext(w io.Writer, style output.Style, tenant string, f *v1.QuarantinedFile) error {
	label := "Next:"
	indent := strings.Repeat(" ", len(label)+1)
	lines := wrapWords(output.QuarantineNext(tenant, f), nextWidth-len(indent))
	var b strings.Builder
	for i, l := range lines {
		if i == 0 {
			b.WriteString(style.Bold(label) + " " + l + "\n")
			continue
		}
		b.WriteString(indent + l + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// wrapWords breaks text at spaces into lines of at most n characters; a word
// longer than n stands on a line of its own.
func wrapWords(text string, n int) []string {
	var lines []string
	cur := ""
	for _, word := range strings.Fields(text) {
		switch {
		case cur == "":
			cur = word
		case utf8.RuneCountInString(cur)+1+utf8.RuneCountInString(word) <= n:
			cur += " " + word
		default:
			lines = append(lines, cur)
			cur = word
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}
