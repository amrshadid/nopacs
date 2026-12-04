// SPDX-License-Identifier: Apache-2.0

package download

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

const (
	// MaxRefs bounds how many references one list names, so a mistaken input
	// (a whole disk piped in) is refused rather than listed.
	MaxRefs = 1_000_000
	// maxRefLine bounds one line of a list of references: three labels and an
	// instance id of 64 bytes each, their slashes and a leading "!" fit with
	// room.
	maxRefLine = 1024
	// maxInstanceID is the longest instance id: the archive names an instance
	// by its archived SOP Instance UID, at most 64 bytes (PS3.5 9.1).
	maxInstanceID = 64
	// excludeMark, before a reference in a list, takes what it names out of
	// the set the other references make. It is a byte no label and no
	// instance id may hold, so no reference is ever read as an exclusion: a
	// "-" would be, since a label may start with one ("-p1").
	excludeMark = "!"
)

// refForm is how a reference is written, for messages.
const refForm = "<patient>[/<study>[/<series>[/<instance>]]]"

// ParseRef reads one reference, patient[/study[/series[/instance]]], and
// checks that every part is a label and an instance id at most 64 bytes.
func ParseRef(s string) ([]string, error) {
	parts := strings.Split(strings.TrimSpace(s), "/")
	if len(parts) > 4 {
		return nil, fault.New(fault.Invalid, fmt.Sprintf("%q is not a patient, study, series or instance: use %s", output.Clean(s), refForm))
	}
	for i, p := range parts {
		if p == "" {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%q is not a patient, study, series or instance: a part is empty", output.Clean(s)))
		}
		if err := label.Check(p); err != nil {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%q is not a label: %s", output.Clean(p), err))
		}
		if i == 3 && len(p) > maxInstanceID {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%q is not an instance id: it is longer than %d bytes", output.Clean(p), maxInstanceID))
		}
	}
	return parts, nil
}

// ReadRefs reads a list of references, one per line:
// patient[/study[/series[/instance]]]. A line that starts with "!" names what
// to take out of the set the other lines make ("!pat-a/stu-2" leaves out one
// study of a patient named whole). A blank line and a line that starts with
// "#" are ignored, and so is whitespace around a reference. Any other line
// that is not a reference is an error that names its line number; nothing is
// guessed. This is the one form every way of choosing a set produces: a
// person's list, an earlier command's output, or a search's result.
func ReadRefs(r io.Reader) (refs, excludes [][]string, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), maxRefLine)
	for line := 1; sc.Scan(); line++ {
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		out := &refs
		if rest, ok := strings.CutPrefix(text, excludeMark); ok {
			text, out = rest, &excludes
		}
		ref, err := ParseRef(text)
		if err != nil {
			return nil, nil, fault.Wrap(fault.Invalid, err, fmt.Sprintf("line %d: %s", line, fault.Message(err)))
		}
		if len(refs)+len(excludes) >= MaxRefs {
			return nil, nil, fault.New(fault.Invalid, fmt.Sprintf("the list names more than %d references", MaxRefs))
		}
		*out = append(*out, ref)
	}
	if err := sc.Err(); err != nil {
		return nil, nil, fault.Wrap(fault.Invalid, err, "cannot read the list of references: "+err.Error())
	}
	return refs, excludes, nil
}

// covers says whether ref names the file whose patient, study, series and
// instance are parts: every part ref names is the file's.
func covers(ref []string, parts [4]string) bool {
	for i, p := range ref {
		if parts[i] != p {
			return false
		}
	}
	return true
}
