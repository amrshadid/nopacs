// SPDX-License-Identifier: Apache-2.0

package output

import (
	"fmt"
	"strings"
)

// maxDiffCells bounds the table a line comparison builds: past it, the lines
// between the common start and end are shown as all removed, then all added,
// rather than spending the memory of a pair of very long documents.
const maxDiffCells = 4_000_000

// diffContext is how many unchanged lines are shown around a change.
const diffContext = 3

// LineDiff compares two texts line by line and returns the changes for a
// person to read: each removed line after "- ", each added line after "+ ",
// up to three unchanged lines around a change after "  ", and a line "@@ line
// N @@" (N counted in the new text) where a run of changes starts. Equal texts
// give no line.
func LineDiff(before, after string) []string {
	ops := diffOps(splitLines(before), splitLines(after))
	shown := make([]bool, len(ops))
	for i, op := range ops {
		if op.kind == ' ' {
			continue
		}
		for j := max(0, i-diffContext); j <= min(len(ops)-1, i+diffContext); j++ {
			shown[j] = true
		}
	}
	var out []string
	for i, op := range ops {
		if !shown[i] {
			continue
		}
		if i == 0 || !shown[i-1] {
			out = append(out, fmt.Sprintf("@@ line %d @@", op.newLine))
		}
		out = append(out, string(op.kind)+" "+op.text)
	}
	return out
}

// diffOp is one line of a comparison: kept (' '), removed ('-') or added
// ('+'), with its line number in the new text (for a removed line, the line
// it would have been before).
type diffOp struct {
	kind    byte
	text    string
	newLine int
}

// splitLines splits text into lines, without a last empty line for a text
// that ends in a line break.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// diffOps lines up a and b by their longest common run of lines, after
// setting aside what they share at the start and the end.
func diffOps(a, b []string) []diffOp {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var ops []diffOp
	line := 1
	keep := func(s string) { ops = append(ops, diffOp{' ', s, line}); line++ }
	for _, s := range a[:pre] {
		keep(s)
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	if len(ma)*len(mb) > maxDiffCells {
		for _, s := range ma {
			ops = append(ops, diffOp{'-', s, line})
		}
		for _, s := range mb {
			ops = append(ops, diffOp{'+', s, line})
			line++
		}
	} else {
		// lcs[i][j] is the longest common run of ma[i:] and mb[j:].
		lcs := make([][]int32, len(ma)+1)
		for i := range lcs {
			lcs[i] = make([]int32, len(mb)+1)
		}
		for i := len(ma) - 1; i >= 0; i-- {
			for j := len(mb) - 1; j >= 0; j-- {
				if ma[i] == mb[j] {
					lcs[i][j] = lcs[i+1][j+1] + 1
				} else {
					lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
				}
			}
		}
		// On a tie a removal comes first, so a changed line reads as the
		// old line, then the new.
		i, j := 0, 0
		for i < len(ma) || j < len(mb) {
			switch {
			case i < len(ma) && j < len(mb) && ma[i] == mb[j]:
				keep(ma[i])
				i, j = i+1, j+1
			case j < len(mb) && (i == len(ma) || lcs[i][j+1] > lcs[i+1][j]):
				ops = append(ops, diffOp{'+', mb[j], line})
				line++
				j++
			default:
				ops = append(ops, diffOp{'-', ma[i], line})
				i++
			}
		}
	}
	for _, s := range a[len(a)-suf:] {
		keep(s)
	}
	return ops
}
