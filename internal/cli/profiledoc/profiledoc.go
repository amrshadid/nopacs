// SPDX-License-Identifier: Apache-2.0

// Package profiledoc holds what the command line and the interactive program
// share about a profile's document as a person edits it: the file form it is
// opened in (with a commented template for a profile of bases alone), the
// reading of that form with "//" comments allowed, the wording of a refused
// document, the file the editor works on and its bound, and the line by line
// comparison shown before a version is stored. A profile's document is the
// protobuf JSON of ProfileDocument; its terms may name staff, so the file it
// is edited in is readable by its owner alone.
package profiledoc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// Guide is where a refused document sends a person: the page that says what
// a rule can hold.
const Guide = "docs/use/profiles.md"

// A profile's file form is JSON, which has no comments, so a person writing
// rules has nowhere to say what a field is for. A document is read with its
// comments taken out: a line from "//" to its end, outside a string, is a
// comment. The server never sees one: the document is parsed here and sent
// as the message it is.

// StripComments removes the "//" comments of a document, leaving every
// character inside a string alone, and keeps the line breaks so an error's
// line still points at the line the person wrote.
func StripComments(b []byte) []byte {
	out := make([]byte, 0, len(b))
	inString, escaped, comment := false, false, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case comment:
			if c == '\n' {
				comment = false
				out = append(out, c)
			}
		case inString:
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
		case c == '"':
			inString = true
			out = append(out, c)
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			comment = true
		default:
			out = append(out, c)
		}
	}
	return out
}

// Parse reads a document in its file form, comments allowed.
func Parse(b []byte) (*v1.ProfileDocument, error) {
	return profile.ParseDocument(StripComments(b))
}

// Example is a document to start from, for a profile that has no rules of
// its own: its bases, an empty list of rules, and comments that say what a
// rule holds and show one. The comments are not part of the document.
func Example(bases []string) []byte {
	if len(bases) == 0 {
		bases = []string{"annex-e/basic:2026d"}
	}
	b, _ := json.Marshal(bases)
	return []byte(`{
  // The profiles this one starts from. A rule of its own wins over a rule of a base.
  "bases": ` + string(b) + `,
  "rules": [
    // A rule picks elements (selector), says what happens to them (action) and why (reason).
    // Selectors: {"keyword": "StationName"}, {"tag": "00081010"}, {"group": "0010"}, {"vr": "PN"}.
    // Actions:   {"keep": {}}, {"remove": {}}, {"empty": {}}, {"replace": {"constant": "ANON"}},
    //            {"hash": {}}, {"uid": {}}, {"shift": {}}, {"quarantine": {}}.
    // For example, to keep the study id the site numbers its studies by:
    // {
    //   "name": "keep-study-id",
    //   "selector": {"keyword": "StudyID"},
    //   "action": {"keep": {}},
    //   "reason": "the site's study number"
    // }
  ]
  // More: ` + Guide + ` (the fields of a rule, the conditions, text lists and pixel rules).
}
`)
}

// ForEditing is a version's document as it is opened for editing: before is
// its canonical file form, which an edit is compared with; shown is what the
// editor opens, the commented template for a profile of bases alone (its
// comments are not part of the document, so a template left as it is stores
// nothing) and before otherwise.
func ForEditing(doc *v1.ProfileDocument) (before, shown []byte, err error) {
	before, err = profile.FormatDocument(doc)
	if err != nil {
		return nil, nil, err
	}
	shown = before
	if bare, _ := profile.FormatDocument(&v1.ProfileDocument{Bases: doc.GetBases()}); bytes.Equal(bare, before) {
		shown = Example(doc.GetBases())
	}
	return before, shown, nil
}

// Canonical is an edited text in the file form a version is written in,
// formatted again from what it parses to, so spaces, line breaks and key
// order alone are no change; a text that does not parse is left as it is,
// for the check to word its problem.
func Canonical(text []byte) []byte {
	if doc, err := Parse(text); err == nil {
		if canonical, ferr := profile.FormatDocument(doc); ferr == nil {
			return canonical
		}
	}
	return text
}

// protoPrefix is the library's own prefix on its messages, which says nothing
// to a person.
var protoPrefix = regexp.MustCompile(`\bproto:[\s\x{00a0}]`)

// unknownField finds the name an "unknown field" error names.
var unknownField = regexp.MustCompile(`unknown field "([^"]+)"`)

// Problem words the refusal of a document's file form for a person: the
// library's prefixes dropped; and for a field the message does not have, the
// place it was written at and the fields that place does have, then where
// the page that explains them is.
func Problem(raw []byte, err error) string {
	msg := protoPrefix.ReplaceAllString(strings.TrimPrefix(err.Error(), "profile: "), "")
	m := unknownField.FindStringSubmatch(msg)
	if m != nil {
		if where, valid := FieldsAtUnknown(StripComments(raw), m[1]); where != "" {
			return fmt.Sprintf("%s; %s has the fields %s (%s)", msg, where, strings.Join(valid, ", "), Guide)
		}
	}
	return msg + " (" + Guide + ")"
}

// FieldsAtUnknown walks the document's JSON beside the message it should be,
// and returns where the first object holding the unknown name is, as a path
// such as rules[1].selector, with the JSON names of the fields it may hold,
// in the order the message declares them.
func FieldsAtUnknown(raw []byte, unknown string) (where string, valid []string) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return "", nil
	}
	var walk func(v any, md protoreflect.MessageDescriptor, path string) (string, []string)
	walk = func(v any, md protoreflect.MessageDescriptor, path string) (string, []string) {
		obj, ok := v.(map[string]any)
		if !ok {
			return "", nil
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fields := md.Fields()
		for _, k := range keys {
			fd := fields.ByJSONName(k)
			if fd == nil {
				fd = fields.ByName(protoreflect.Name(k))
			}
			if fd == nil {
				if k != unknown {
					continue
				}
				names := make([]string, fields.Len())
				for i := range fields.Len() {
					names[i] = fields.Get(i).JSONName()
				}
				if path == "" {
					path = "the document"
				}
				return path, names
			}
			if fd.Message() == nil || fd.IsMap() {
				continue
			}
			child := path
			if child != "" {
				child += "."
			}
			child += fd.JSONName()
			if fd.IsList() {
				list, _ := obj[k].([]any)
				for i, item := range list {
					if w, n := walk(item, fd.Message(), fmt.Sprintf("%s[%d]", child, i)); w != "" {
						return w, n
					}
				}
				continue
			}
			if w, n := walk(obj[k], fd.Message(), child); w != "" {
				return w, n
			}
		}
		return "", nil
	}
	return walk(v, (&v1.ProfileDocument{}).ProtoReflect().Descriptor(), "")
}

// EditorDirPrefix is the fixed start of the name of every file and
// directory a document is edited in, so a program that finds one left by a
// killed run can tell it is its own and remove it.
const EditorDirPrefix = "nopacs-profile-"

// TempFile writes the document to a new file in the temporary directory
// only its owner can read (os.CreateTemp makes it 0600), named for the
// profile so an editor shows which one it is.
func TempFile(name string, text []byte) (string, error) {
	f, err := os.CreateTemp("", EditorDirPrefix+filepath.Base(name)+"-*.json")
	if err != nil {
		return "", fault.Wrap(fault.Internal, err, "cannot make a file to edit the document in: "+err.Error())
	}
	return writeClose(f, text)
}

// PrivateFile writes the document to a file of its own in a new directory
// only its owner can enter (0700), the file only its owner can read (0600),
// so nobody else on the machine can list or open it while the editor is
// open: a text list may hold the names of staff. remove takes the file and
// its directory away, and is safe to call more than once.
func PrivateFile(name string, text []byte) (path string, remove func(), err error) {
	dir, err := os.MkdirTemp("", EditorDirPrefix)
	if err != nil {
		return "", func() {}, fault.Wrap(fault.Internal, err, "cannot make a directory to edit the document in: "+err.Error())
	}
	remove = func() { _ = os.RemoveAll(dir) }
	// A directory needs its search bit for its owner to reach the file; no
	// one else has any.
	if err := os.Chmod(dir, 0o700); err != nil { // #nosec G302 -- owner only, as above.
		remove()
		return "", func() {}, fault.Wrap(fault.Internal, err, "cannot make a directory to edit the document in: "+err.Error())
	}
	f, err := os.OpenFile(filepath.Join(dir, filepath.Base(name)+".json"), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- a file in the directory just made.
	if err != nil {
		remove()
		return "", func() {}, fault.Wrap(fault.Internal, err, "cannot make a file to edit the document in: "+err.Error())
	}
	if path, err = writeClose(f, text); err != nil {
		remove()
		return "", func() {}, err
	}
	return path, remove, nil
}

// writeClose writes text to f and closes it, removing it when either fails.
func writeClose(f *os.File, text []byte) (string, error) {
	path := f.Name()
	if _, err := f.Write(text); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fault.Wrap(fault.Internal, err, "cannot write the document to "+path)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", fault.Wrap(fault.Internal, err, "cannot write the document to "+path)
	}
	return path, nil
}

// ReadEdited reads the edited document, of at most limit bytes: a file that
// grew past it is refused, never read whole.
func ReadEdited(path string, limit int) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- the file made for the editor.
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read the edited document: "+err.Error())
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot read the edited document: "+err.Error())
	}
	if len(b) > limit {
		return nil, fault.New(fault.Invalid, fmt.Sprintf("the edited document is larger than %d bytes, the most a document may be; it is in %s", limit, path))
	}
	return b, nil
}

// DiffLines are the lines that change from before to after, with a few
// around each change and the line each run starts at, every line cleaned of
// what a terminal would act on.
func DiffLines(before, after []byte) []string {
	lines := output.LineDiff(string(before), string(after))
	for i, l := range lines {
		lines[i] = output.Clean(l)
	}
	return lines
}

// DiffText is the comparison shown before a version is stored: a heading
// naming the version the edit came from, then the lines that change.
func DiffText(name string, from int32, before, after []byte) string {
	var b strings.Builder
	b.WriteString("Changes from " + output.Clean(name) + "@" + strconv.Itoa(int(from)) + ":\n")
	for _, line := range DiffLines(before, after) {
		b.WriteString(line + "\n")
	}
	return b.String()
}

// ClassWords names a class of element for a person.
var ClassWords = map[v1.ProfileElementClass]string{
	v1.ProfileElementClass_PROFILE_ELEMENT_CLASS_NAMES:       "Names of persons",
	v1.ProfileElementClass_PROFILE_ELEMENT_CLASS_IDENTIFIERS: "Identifiers, addresses, telephones",
	v1.ProfileElementClass_PROFILE_ELEMENT_CLASS_DATES:       "Dates, times and ages",
	v1.ProfileElementClass_PROFILE_ELEMENT_CLASS_UIDS:        "UIDs",
	v1.ProfileElementClass_PROFILE_ELEMENT_CLASS_PRIVATE:     "Private elements",
	v1.ProfileElementClass_PROFILE_ELEMENT_CLASS_PIXELS:      "Pixels",
	v1.ProfileElementClass_PROFILE_ELEMENT_CLASS_OTHER:       "Other elements",
}

// ActionWords says what an action does, for a person, by the name
// ProfileAction's field gives it.
var ActionWords = map[string]string{
	"keep": "kept", "remove": "removed", "empty": "emptied", "replace": "replaced by a fixed text",
	"set": "set to a fixed text", "hash": "replaced by a keyed hash", "uid": "remapped", "shift": "shifted",
	"generalize": "generalized", "lookup": "replaced by a lookup table's code", "clean": "cleaned of names and identifiers",
	"quarantine": "hold the whole file", "dummy": "replaced by a dummy value",
	"remove_unless_required": "removed unless required, else a dummy",
	"redact":                 "cut where a pattern matches, or for pixels, rectangles filled",
	"detect":                 "burned-in text detected and filled (unverified)", "accept": "accepted as they are",
}
