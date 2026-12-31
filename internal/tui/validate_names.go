// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/fault"
	tenantrules "github.com/amrshadid/nopacs/internal/tenant"
)

// valueKind says what a typed field holds when its text has a form the server
// checks: an AE title, a UID, a date, a length of time, a size. A form checks
// such a field in place, with the server's own parser, before any call is
// made, and says what is wrong and what is allowed.
type valueKind uint8

const (
	// kindText is a field with no form to check here.
	kindText valueKind = iota
	// kindAE is an AE title (PS3.5 6.2 AE).
	kindAE
	// kindUIDs is one or more UIDs (PS3.5 9.1) separated by commas, semicolons
	// or spaces.
	kindUIDs
	// kindDayOrTime is a calendar day, or a time with its offset.
	kindDayOrTime
	// kindDuration is a length of time such as 30s, 15m, 2h, 90d or 2w.
	kindDuration
	// kindDurationOrZero is a length of time that may be nothing: 0s as well.
	kindDurationOrZero
	// kindSize is a size such as 256MiB.
	kindSize
	// kindPeriod is a retention period such as 7y, 90d or 2y90d.
	kindPeriod
	// kindFilter is a catalog filter of key=value pairs.
	kindFilter
	// kindName is the name of a storage, receiver or other thing of a tenant,
	// which appears in paths, URLs and keys.
	kindName
	// kindHiddenUID is one UID in a field drawn as stars: what is wrong with
	// it is said without the text.
	kindHiddenUID
)

// withKind marks a field made elsewhere as holding a value of a kind.
func withKind(k valueKind, f formField) formField {
	f.kind = k
	return f
}

// kindAEWords is what an AE title is, as the form says it.
const kindAEWords = "an AE title is 1 to 16 characters of printable ASCII other than backslash, not only spaces (PS3.5 6.2)"

// checkAETitle refuses text that is not an AE title: the server's rule
// (PS3.5 6.2 AE), with the reason in words. Spaces around it are not
// significant and were removed by the field; a field of only spaces is
// refused here, since it would otherwise read as left empty.
func checkAETitle(text string) error {
	if text != "" && strings.TrimSpace(text) == "" {
		return fault.New(fault.Invalid, "an AE title is not only spaces: "+kindAEWords)
	}
	if err := tenantrules.ValidateAETitle(strings.TrimSpace(text)); err != nil {
		return fault.New(fault.Invalid, kindAEWords+"; \""+clean(text)+"\" is not one")
	}
	return nil
}

// checkUIDs refuses a list that holds a text that is not a UID (PS3.5 9.1),
// naming the first one and what is wrong with it.
func checkUIDs(text string) error {
	for _, u := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		if err := uid.Check(u); err != nil {
			return fault.New(fault.Invalid, "\""+clean(u)+"\" is not a UID: "+err.Error()+"; a UID is digits and dots, up to 64 characters, with no empty part and no leading zero in a part (PS3.5 9.1), such as 1.2.840.113619.2.55.3.4")
		}
	}
	return nil
}

// checkDayOrTime refuses text that is neither a calendar day nor a time with
// its offset, the two forms a retention start takes.
func checkDayOrTime(text string) error {
	if _, err := retentionStartTime(text, time.UTC); err != nil {
		return err
	}
	return nil
}

// checkDuration refuses text the server does not take as a length of time:
// the settings' parser, so the form and the server agree.
func checkDuration(text string) error {
	if _, err := settings.ParseDuration(text); err != nil {
		return fault.New(fault.Invalid, "\""+clean(text)+"\" is not a length of time: "+err.Error())
	}
	return nil
}

// checkSize refuses text the server does not take as a size: the settings'
// parser.
func checkSize(text string) error {
	if _, err := settings.ParseSize(text); err != nil {
		return fault.New(fault.Invalid, "\""+clean(text)+"\" is not a size: "+err.Error())
	}
	return nil
}

// checkPeriod refuses text the command line does not take as a retention
// period, or "none" for none.
func checkPeriod(text string) error {
	if strings.EqualFold(text, "none") {
		return nil
	}
	if _, err := output.ParseRetentionPeriod(text); err != nil {
		return fault.New(fault.Invalid, "\""+clean(text)+"\" is not a period: write whole years and days, such as 7y, 90d or 2y90d, or none")
	}
	return nil
}

// checkFilter refuses a catalog filter that names an unknown key, repeats one
// or holds a date that is not one.
func checkFilter(text string) error {
	_, err := parseSeriesFilter(text, time.UTC)
	return err
}

// checkName refuses a name the server would: the tenant's own rule for the
// names of its storages and receivers, with the reason in words.
func checkName(text string) error {
	if err := tenantrules.ValidateName("name", text); err != nil {
		return fault.New(fault.Invalid, "\""+clean(text)+"\" is not a name: it is 1 to 63 of a-z, 0-9 and -, starting with a letter, and not a device name Windows reserves")
	}
	return nil
}

// check says why text is not a value of the kind, or nil. An empty text is
// left to the form: whether the field is optional is its own rule.
func (k valueKind) check(text string) error {
	if text == "" {
		return nil
	}
	switch k {
	case kindAE:
		return checkAETitle(text)
	case kindUIDs:
		return checkUIDs(text)
	case kindDayOrTime:
		return checkDayOrTime(text)
	case kindDuration:
		return checkDuration(text)
	case kindDurationOrZero:
		if _, err := settings.ParseDurationOrZero(text); err != nil {
			return fault.New(fault.Invalid, "\""+clean(text)+"\" is not a length of time: "+err.Error())
		}
	case kindSize:
		return checkSize(text)
	case kindPeriod:
		return checkPeriod(text)
	case kindFilter:
		return checkFilter(text)
	case kindName:
		return checkName(text)
	case kindHiddenUID:
		if uid.Check(text) != nil {
			return fault.New(fault.Invalid, "what was typed is not a UID: a UID is digits and dots, up to 64 characters, with no empty part and no leading zero in a part (PS3.5 9.1)")
		}
	case kindText:
	}
	return nil
}

// checkKinds checks every typed field of the form that holds a value of a
// kind, in the order shown, and returns the index of the first that is wrong
// with the reason, prefixed by the field's label. A field a picker or a
// choice fills is not text and is not checked here.
func (f formScreen) checkKinds() (int, error) {
	for i, fld := range f.fields {
		if fld.kind == kindText || len(fld.choices) > 0 || fld.pick != nil || fld.multi {
			continue
		}
		text := fld.in.value()
		if fld.kind == kindAE {
			// The raw text, so a field of only spaces is told apart from one
			// left empty.
			if err := checkAETitle(text); text != "" && err != nil {
				return i, fault.New(fault.Invalid, fld.label+": "+fault.Message(err))
			}
			continue
		}
		if err := fld.kind.check(strings.TrimSpace(text)); err != nil {
			return i, fault.New(fault.Invalid, fld.label+": "+fault.Message(err))
		}
	}
	return -1, nil
}

// aePicker makes the field of an AE title: a picker of the titles the program
// knows (a receiver's, a node's), where a title that is none of them may be
// typed and is checked as an AE title; a text field checked the same way when
// the program knows none.
func aePicker(label, hint string, items []pickItem, current string) formField {
	if len(items) == 0 {
		return withKind(kindAE, filled(label, hint, current))
	}
	if current != "" && !slices.ContainsFunc(items, func(it pickItem) bool { return it.word == current }) {
		items = append(slices.Clone(items), pickItem{word: current, desc: "held now"})
	}
	f := pickerField(label, hint+"; pick one, or type another", "AE title", items, current)
	if current == "" {
		// Nothing is chosen for a person: an empty title is a answer of its own.
		f.sel = -1
	}
	f.pick.typed = checkAETitle
	f.kind = kindAE
	return f
}

// receiverAETItems are the AE titles of the tenant's DICOM receivers, each
// once, with the receivers that answer to it: the titles a peer may be told to
// call, or a node may be told to send to.
func receiverAETItems(set choiceSet) []pickItem {
	var items []pickItem
	for _, r := range set.dimseReceivers {
		if r.aet == "" {
			continue
		}
		if i := slices.IndexFunc(items, func(it pickItem) bool { return it.word == r.aet }); i >= 0 {
			items[i].desc += ", " + r.name
			continue
		}
		items = append(items, pickItem{word: r.aet, desc: "AE title of receiver " + r.name})
	}
	return items
}
