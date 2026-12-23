// SPDX-License-Identifier: Apache-2.0

// Package packaging turns what a person asks for (references, a search's
// series, a path template) into the frozen, ordered members of a download
// package, and lays those members out as the archive the link serves. It
// holds plain functions over the narrow reads of the tenant port, and no
// database, storage or clock of its own.
package packaging

import (
	"fmt"
	"strings"

	"github.com/amrshadid/nopacs/internal/pack"
)

// DefaultTemplate is the path of a member when none is asked for: the
// archive's labels down to the instance's id, as a download of a tree
// writes them.
const DefaultTemplate = "{patient}/{study}/{series}/{instance}.dcm"

// MaxTemplate is the longest template, in bytes.
const MaxTemplate = 512

// The names a template's braces may hold. They are archive values: the
// labels and ids the archive gives, and the technical attributes of a
// series. No name gives a value read from a file's identifying attributes,
// and none gives an identifier as received, so a template can never put a
// patient's name or an original identifier into a path.
const (
	VarPatient           = "patient"
	VarStudy             = "study"
	VarSeries            = "series"
	VarModality          = "modality"
	VarSeriesNumber      = "series_number"
	VarSeriesDescription = "series_description"
	VarInstanceNumber    = "instance_number"
	VarInstance          = "instance"
)

// Vocabulary is every name a template may use, in the order it is listed to
// a person.
var Vocabulary = []string{VarPatient, VarStudy, VarSeries, VarModality, VarSeriesNumber, VarSeriesDescription, VarInstanceNumber, VarInstance}

// Values are what a template's names stand for at one member. A value that
// is not known is empty and becomes "_" in its path component.
type Values struct {
	Patient, Study, Series                    string
	Modality, SeriesNumber, SeriesDescription string
	InstanceNumber, Instance                  string
}

// piece is a literal text or a name of the vocabulary.
type piece struct {
	text string
	name string
}

// Template is a parsed path template.
type Template struct {
	text     string
	segments [][]piece
	usesNum  bool
}

// ParseTemplate reads a path template: segments joined by "/", each made of
// literal text and names in braces from Vocabulary. The empty text is
// DefaultTemplate. A brace that does not open a name of the vocabulary, a
// name outside it, an empty segment, a leading or trailing "/" and a text
// past MaxTemplate are refused, the error naming the vocabulary.
func ParseTemplate(text string) (Template, error) {
	if text == "" {
		text = DefaultTemplate
	}
	list := "the names are {" + strings.Join(Vocabulary, "}, {") + "}"
	if len(text) > MaxTemplate {
		return Template{}, fmt.Errorf("is at most %d bytes", MaxTemplate)
	}
	t := Template{text: text}
	for _, seg := range strings.Split(text, "/") {
		if seg == "" {
			return Template{}, fmt.Errorf("has an empty path segment (no leading, trailing or doubled \"/\")")
		}
		var ps []piece
		for rest := seg; rest != ""; {
			open := strings.IndexAny(rest, "{}")
			if open < 0 {
				ps = append(ps, piece{text: rest})
				break
			}
			if open > 0 {
				ps = append(ps, piece{text: rest[:open]})
			}
			if rest[open] == '}' {
				return Template{}, fmt.Errorf("has a \"}\" that closes no name; %s", list)
			}
			end := strings.IndexByte(rest[open:], '}')
			if end < 0 {
				return Template{}, fmt.Errorf("has a \"{\" that is never closed; %s", list)
			}
			name := rest[open+1 : open+end]
			if !known(name) {
				return Template{}, fmt.Errorf("names {%s}, which is not one of the names a path may be made from; %s", clip(name), list)
			}
			if name == VarInstanceNumber {
				t.usesNum = true
			}
			ps = append(ps, piece{name: name})
			rest = rest[open+end+1:]
		}
		t.segments = append(t.segments, ps)
	}
	return t, nil
}

// clip shortens a name taken from a request before it is put in a message.
func clip(s string) string {
	if len(s) > 32 {
		return s[:32] + "..."
	}
	return s
}

// known reports whether name is in the vocabulary.
func known(name string) bool {
	for _, n := range Vocabulary {
		if n == name {
			return true
		}
	}
	return false
}

// String returns the template's text.
func (t Template) String() string { return t.text }

// UsesInstanceNumber reports whether the template names {instance_number},
// which the catalog's lists do not carry, so the caller reads it only when
// it is asked for.
func (t Template) UsesInstanceNumber() bool { return t.usesNum }

// Path returns the member's path: each segment filled, then made safe as a
// path on every system (pack.SafePath). Two members' paths may still collide
// case-insensitively; pack.UniquePaths resolves that over the whole set.
func (t Template) Path(v Values) (string, error) {
	return t.PathUnder(pack.PathRules(pack.SafePathVersion), v)
}

// PathUnder is Path with the path made safe by the given version of the
// rules, the one the package is stored with.
func (t Template) PathUnder(rules pack.PathRules, v Values) (string, error) {
	segs := make([]string, len(t.segments))
	for i, ps := range t.segments {
		var b strings.Builder
		for _, p := range ps {
			if p.name == "" {
				b.WriteString(p.text)
				continue
			}
			b.WriteString(v.value(p.name))
		}
		segs[i] = b.String()
	}
	return rules.Path(segs...)
}

// value returns what name stands for.
func (v Values) value(name string) string {
	switch name {
	case VarPatient:
		return v.Patient
	case VarStudy:
		return v.Study
	case VarSeries:
		return v.Series
	case VarModality:
		return v.Modality
	case VarSeriesNumber:
		return v.SeriesNumber
	case VarSeriesDescription:
		return v.SeriesDescription
	case VarInstanceNumber:
		return v.InstanceNumber
	case VarInstance:
		return v.Instance
	}
	return ""
}
