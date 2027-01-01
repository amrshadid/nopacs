// SPDX-License-Identifier: Apache-2.0

package output

import (
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// The tallies of a re-run that need words: a file with a value the re-run
// left without knowing whose it is, under the kind of value, and a file held
// until the version that archived it has been run over it.
const (
	unjudgedPrefix       = "rerun|undecidable|"
	tallyOwnVersionFirst = "hold|deid_failed|rerun_run_own_version_first"
)

// unjudgedKinds say, by the last word of the tally and in the order they are
// written, what stands in such a file and why it cannot be told.
var unjudgedKinds = [][2]string{
	{"shift", "a date the version shifts, and a shifted date looks like any other date"},
	{"lookup", "a value the version looks up in a table, and a code may look like any text"},
	{"hash", "a word of 16 small letters where the version writes a hash, and a hash may be one too"},
	{"replace", "a value the version makes from hashes by a template, which it cannot make again to compare"},
	{"label", "a Patient ID that is not the patient's label, in a file nothing else changes, which the label holds, as after a rename from pat-1 to pat-12"},
	{"clean", "an overlay's description the version keeps, which reads the same whether the overlay was cleared from the pixels or not"},
}

// RerunNotes are the lines that explain, in plain words, the tallies of a
// re-run a person has to act on or may misread: the values it could not
// judge, by kind, and the files that need their own version run first. None
// for a job without them. A kind this build does not know is named as it is,
// never left out.
func RerunNotes(j *v1.Job) []string {
	counts := map[string]int64{}
	var unknown []string
	var first int64
	for _, t := range j.GetTallies() {
		kind, ok := strings.CutPrefix(t.GetKey(), unjudgedPrefix)
		switch {
		case ok:
			if counts[kind] == 0 && !knownUnjudged(kind) {
				unknown = append(unknown, kind)
			}
			counts[kind] += t.GetCount()
		case t.GetKey() == tallyOwnVersionFirst:
			first = t.GetCount()
		}
	}
	var lines []string
	if first > 0 {
		lines = append(lines, strconv.FormatInt(first, 10)+" file(s) were not rewritten: each holds something its own profile version takes out and this one leaves. "+
			"Run the re-run with the version that archived them first, then this one again (rerun_run_own_version_first). "+
			"A re-run goes over every file in its scope, and changes those other versions archived too: "+
			"name the patient, study or series of the files \"job failures\" lists, and use --preview first.")
	}
	if len(counts) == 0 {
		return lines
	}
	lines = append(lines, "Not judged: some files hold a value that may be the archive's own or one received. Nothing in the value tells, so it was left as archived:")
	for _, k := range unjudgedKinds {
		if n := counts[k[0]]; n > 0 {
			lines = append(lines, "  "+strconv.FormatInt(n, 10)+" file(s), "+k[0]+": "+k[1]+".")
		}
	}
	for _, kind := range unknown {
		lines = append(lines, "  "+strconv.FormatInt(counts[kind], 10)+" file(s), "+kind+".")
	}
	return append(lines, "A file is counted though every such value is the archive's own, which is the usual case. "+
		"If an early build may have left one received, look at a file's header; "+
		"a version that removes or empties the element takes it out of every file.")
}

// knownUnjudged reports whether unjudgedKinds has words for kind.
func knownUnjudged(kind string) bool {
	for _, k := range unjudgedKinds {
		if k[0] == kind {
			return true
		}
	}
	return false
}
