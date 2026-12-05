// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/tag"
	"github.com/amrshadid/go-dicom/uid"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/profiledoc"
)

// A tag alone ("00081010") tells a person nothing and a keyword alone hides
// the tag a file holds: wherever an attribute is shown for a person it is
// written StationName (0008,1010), the name PS3.6 gives it and its tag.

// attributeName words an attribute given as a keyword or a tag (PS3.18 F.2.1
// digits, "(gggg,eeee)" or "gggg,eeee") as "Keyword (gggg,eeee)". A name the
// dictionary does not know is returned as given, so a private or unknown
// attribute is never hidden by a guess.
func attributeName(s string) string {
	t := tag.GlobalDictionary().GetByKeyword(s)
	if t == 0 {
		parsed, err := tag.ParseTag(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
		if err != nil {
			parsed, err = tag.ParseTag("(" + strings.Trim(strings.TrimSpace(s), "()") + ")")
		}
		if err != nil {
			return s
		}
		t = parsed
	}
	if kw := tag.GlobalDictionary().GetKeyword(t); kw != "" {
		return kw + " " + t.String()
	}
	return s
}

// bareTag matches eight hexadecimal digits standing alone in a sentence.
var bareTag = regexp.MustCompile(`(^|[^0-9A-Za-z.\-])([0-9A-Fa-f]{8})($|[^0-9A-Za-z.\-])`)

// nameTagsIn words every standard tag written as eight digits in a sentence
// (the server's messages name them so) as its attribute name and tag, and
// leaves any other run of eight digits as it is.
func nameTagsIn(text string) string {
	return bareTag.ReplaceAllStringFunc(text, func(m string) string {
		sub := bareTag.FindStringSubmatch(m)
		t, err := tag.ParseTag(sub[2])
		if err != nil || tag.GlobalDictionary().GetKeyword(t) == "" {
			return m
		}
		return sub[1] + attributeName(sub[2]) + sub[3]
	})
}

// selectorWords words a profile rule's selector for a person: the attribute
// by its name and tag, a group or value representation by what it covers.
func selectorWords(s *v1.ProfileSelector) string {
	switch k := s.GetKind().(type) {
	case *v1.ProfileSelector_Tag:
		return attributeName(k.Tag)
	case *v1.ProfileSelector_Keyword:
		return attributeName(k.Keyword)
	case *v1.ProfileSelector_Group:
		return "every element of group " + k.Group
	case *v1.ProfileSelector_Vr:
		return "every " + k.Vr + " element"
	}
	return output.ProfileOneof(s)
}

// ruleActionWords words a profile rule's action for a person, in the plain
// words describe uses, with the fixed value of a replace or a set.
func ruleActionWords(a *v1.ProfileAction) string {
	od := a.ProtoReflect().WhichOneof(a.ProtoReflect().Descriptor().Oneofs().ByName("kind"))
	if od == nil {
		return "-"
	}
	words := profiledoc.ActionWords[string(od.Name())]
	if words == "" {
		return output.ProfileOneof(a)
	}
	switch k := a.GetKind().(type) {
	case *v1.ProfileAction_Replace:
		words += ": " + valueWords(k.Replace.GetConstant(), k.Replace.GetTemplate())
	case *v1.ProfileAction_Set:
		words += ": " + valueWords(k.Set.GetConstant(), k.Set.GetTemplate())
	}
	return words
}

// valueWords words the value a replace or set action gives.
func valueWords(constant, template string) string {
	if template != "" {
		return "the template " + output.Clean(template)
	}
	return "\"" + output.Clean(constant) + "\""
}

// transferSyntaxName words a transfer syntax by the name PS3.6 registers for
// it, followed by its UID; a UID the registry does not know, or none, is
// returned as it is.
func transferSyntaxName(u string) string {
	if u == "" {
		return "-"
	}
	if info := uid.GetUIDInfo(u); info != nil && info.Name != "" {
		return info.Name + " (" + u + ")"
	}
	return u
}

// maxHeaderValue bounds one value in the header table, so a long text or a
// number list does not wrap the table over the screen; the JSON has it whole.
const maxHeaderValue = 64

// headerRows reads an instance's header in the DICOM JSON model (PS3.18
// F.2) into the rows of a table: keyword, tag, VR and value, in tag order.
// A person name shows its alphabetic form, a sequence the count of its items,
// binary and bulk data what they are; a value longer than maxHeaderValue is
// cut. A header that is not that model is an error: the caller shows it as
// text.
func headerRows(dicomJSON string) ([][]string, error) {
	var header map[string]struct {
		VR         string            `json:"vr"`
		Value      []json.RawMessage `json:"Value"`
		Inline     string            `json:"InlineBinary"`
		BulkDataID string            `json:"BulkDataURI"`
	}
	if err := json.Unmarshal([]byte(dicomJSON), &header); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(header))
	for k := range header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows := make([][]string, 0, len(keys))
	for _, k := range keys {
		e := header[k]
		keyword, shown := "-", k
		if t, err := tag.ParseTag(k); err == nil {
			shown = t.String()
			keyword = headerKeyword(t, func(creatorKey string) string {
				c := header[creatorKey]
				if len(c.Value) == 0 {
					return ""
				}
				return headerValue(c.Value[0])
			})
		}
		var value string
		switch {
		case e.VR == "SQ":
			value = "(" + strconv.Itoa(len(e.Value)) + " items)"
			if len(e.Value) == 1 {
				value = "(1 item)"
			}
		case e.Inline != "":
			value = "(binary)"
		case e.BulkDataID != "":
			value = "(bulk data)"
		case len(e.Value) == 0:
			value = "-"
		default:
			parts := make([]string, len(e.Value))
			for i, raw := range e.Value {
				parts[i] = headerValue(raw)
			}
			value = strings.Join(parts, "\\")
		}
		if r := []rune(value); len(r) > maxHeaderValue {
			value = string(r[:maxHeaderValue-1]) + "…"
		}
		rows = append(rows, []string{keyword, shown, output.Dash(e.VR), output.Clean(value)})
	}
	return rows, nil
}

// headerKeyword names a header element. A standard one takes its keyword
// from PS3.6. A private one (odd group, PS3.5 7.8) has no keyword there: its
// meaning is set by the private creator that reserved its block, the value of
// (gggg,00xx) where xx is the element's high byte (PS3.5 7.8.1). So a creator
// element is named PrivateCreator, and a private data element takes its name
// from the private dictionary under that creator, written "private" with the
// creator when the dictionary does not know it, so a reader still sees whose
// it is. creator returns the value of a header element by its JSON key, or ""
// when the header lacks it. "-" means no name could be found.
func headerKeyword(t tag.Tag, creator func(key string) string) string {
	if !t.IsPrivate() {
		if kw := tag.GlobalDictionary().GetKeyword(t); kw != "" {
			return kw
		}
		return "-"
	}
	el := t.Element()
	switch {
	case t.IsPrivateCreator():
		return "PrivateCreator"
	case el < 0x0100:
		// (gggg,0000) to (gggg,000F): a group length or reserved, owned by no
		// creator.
		if kw := tag.GlobalDictionary().GetKeyword(t); kw != "" {
			return kw
		}
		return "-"
	}
	name := strings.TrimSpace(creator(fmt.Sprintf("%04X00%02X", t.Group(), el>>8)))
	if name == "" {
		return "private"
	}
	// The private dictionary keys each element as if its creator had
	// reserved block 0x10, so the block a file used is folded to it.
	if info := tag.New(t.Group(), 0x1000|el&0x00FF).GetPrivateTagInfo(name); info != nil &&
		info.Keyword != "" && info.Keyword != "Unknown" {
		return info.Keyword
	}
	return "private (" + output.Clean(name) + ")"
}

// headerValue words one value of a header element: a string or number as
// written, a person name by its alphabetic form.
func headerValue(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var pn struct {
		Alphabetic string `json:"Alphabetic"`
	}
	if json.Unmarshal(raw, &pn) == nil && pn.Alphabetic != "" {
		return pn.Alphabetic
	}
	return string(raw)
}
