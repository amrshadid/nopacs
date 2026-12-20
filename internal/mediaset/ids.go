// SPDX-License-Identifier: Apache-2.0

// Package mediaset holds what the program that downloads a DICOM file-set
// and the server that serves one as a download package both need: the File
// IDs (PS3.10 8.2 and 8.5) given to the instances, the File-set ID, and the
// DICOMDIR (PS3.10 8.1, its records PS3.3 F.5) made from the instances'
// headers.
package mediaset

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Root is the directory a file-set's files are under (PS3.10 8.2: File IDs of
// an application profile keep to one root directory).
const Root = "DICOM"

// DICOMDIRName is the file-set's index at its root (PS3.10 8.1).
const DICOMDIRName = "DICOMDIR"

// SyntaxExplicitLE is the transfer syntax PS3.11's uncompressed profiles
// allow (PS3.5 A.2).
const SyntaxExplicitLE = "1.2.840.10008.1.2.1"

// Entry is one instance's File ID: the reference of the instance and its path
// under the file-set's root.
type Entry struct {
	// Ref is the instance as patient/study/series/instance.
	Ref string `json:"ref"`
	// FileID is its path from the root: DICOM/P0000001/S0000001/R0000001/I0000001.
	FileID string `json:"fileId"`
}

// IDs gives each instance of a file-set its File ID, the first time the
// instance is met, numbering patients, studies, series and instances in the
// order they are met (each from 1, under its parent). The numbers can be kept
// and taken up again (List, Restore), so a run continued after the catalog
// changed puts each file where the first run put it.
type IDs struct {
	ids       map[string]string
	patients  map[string]int
	studies   map[string]int
	series    map[string]int
	instances map[string]int
	// next is the last number given at each level, by the parent's key
	// ("" for the patients).
	next map[string]int
}

// NewIDs returns an empty numbering.
func NewIDs() *IDs {
	return &IDs{ids: map[string]string{}, patients: map[string]int{}, studies: map[string]int{}, series: map[string]int{},
		instances: map[string]int{}, next: map[string]int{}}
}

// RefText joins the four labels of an instance as its reference.
func RefText(ref [4]string) string { return strings.Join(ref[:], "/") }

// Restore takes up the File IDs an earlier run kept, so no number is given
// twice. An entry that does not read as a File ID of this layout is an error.
func (m *IDs) Restore(entries []Entry) error {
	bad := fmt.Errorf("the selection file holds a File ID that is not one of this layout")
	for _, e := range entries {
		ref := strings.Split(e.Ref, "/")
		if len(ref) != 4 {
			return bad
		}
		parts := strings.Split(e.FileID, "/")
		if len(parts) != 5 || parts[0] != Root {
			return bad
		}
		var n [4]int
		for i, letter := range []string{"P", "S", "R", "I"} {
			v, ok := strings.CutPrefix(parts[i+1], letter)
			c, err := strconv.Atoi(v)
			if !ok || err != nil || c < 1 || len(parts[i+1]) != 8 {
				return bad
			}
			n[i] = c
		}
		m.ids[e.Ref] = e.FileID
		for i, l := range []struct {
			level          map[string]int
			parent, letter string
			key            string
		}{
			{m.patients, "", "P", ref[0]},
			{m.studies, ref[0], "S", ref[0] + "/" + ref[1]},
			{m.series, ref[0] + "/" + ref[1], "R", ref[0] + "/" + ref[1] + "/" + ref[2]},
			{m.instances, ref[0] + "/" + ref[1] + "/" + ref[2], "I", e.Ref},
		} {
			l.level[l.key] = n[i]
			if c := l.parent + "\x00" + l.letter; n[i] > m.next[c] {
				m.next[c] = n[i]
			}
		}
	}
	return nil
}

// Assign returns the File ID of the instance ref (four labels), giving it one
// when it has none, and whether it was given now.
func (m *IDs) Assign(ref [4]string) (string, bool) {
	key := RefText(ref)
	if id, ok := m.ids[key]; ok {
		return id, false
	}
	p := m.number(m.patients, "", ref[0], "P")
	s := m.number(m.studies, ref[0], ref[0]+"/"+ref[1], "S")
	r := m.number(m.series, ref[0]+"/"+ref[1], ref[0]+"/"+ref[1]+"/"+ref[2], "R")
	i := m.number(m.instances, ref[0]+"/"+ref[1]+"/"+ref[2], key, "I")
	id := Root + "/" + FileIDPart("P", p) + "/" + FileIDPart("S", s) + "/" + FileIDPart("R", r) + "/" + FileIDPart("I", i)
	m.ids[key] = id
	return id, true
}

// number returns the number key has under parent at its level, giving the
// next one when it has none.
func (m *IDs) number(level map[string]int, parent, key, letter string) int {
	if n, ok := level[key]; ok {
		return n
	}
	c := parent + "\x00" + letter
	m.next[c]++
	level[key] = m.next[c]
	return m.next[c]
}

// FileIDPart is a File ID component: the level's letter and a seven-digit
// number, 8 characters of A-Z and 0-9 (PS3.10 8.2).
func FileIDPart(letter string, n int) string {
	return letter + fmt.Sprintf("%07d", n)
}

// List returns the File IDs given, in File ID order.
func (m *IDs) List() []Entry {
	out := make([]Entry, 0, len(m.ids))
	for ref, id := range m.ids {
		out = append(out, Entry{Ref: ref, FileID: id})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FileID < out[j].FileID })
	return out
}

// FileSetID makes the File-set ID of a file-set from a name (PS3.10 8.4: at
// most 16 characters of A-Z, 0-9 and "_"): the name in upper case, every other
// character an underscore, cut to 16; NOPACS when nothing is left.
func FileSetID(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		case b.Len() > 0:
			b.WriteByte('_')
		}
		if b.Len() == 16 {
			break
		}
	}
	if id := strings.Trim(b.String(), "_"); id != "" {
		return id
	}
	return "NOPACS"
}
