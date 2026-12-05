// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/obs/redact"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The audit details of a change of configuration: what each field it
// replaced held before and holds after. An audit entry answers "what was
// it before", and the hash chain keeps every entry for good, so a secret,
// a value read from a file, or a path of the installation's disks never
// enters one: such a field is recorded as replaced or changed, by name.
const (
	// detailFieldsChanged holds the changed fields, "path: before ->
	// after" each, separated by "; ", when they do not fit one detail per
	// value.
	detailFieldsChanged = "fields_changed"
	// valueReplaced is the value of a secret field a change named: the
	// field is named, its value never.
	valueReplaced = "replaced"
	// detailValueBefore and detailValueAfter hold a setting's value on the
	// scope changed, before and after; absent, with the _set detail
	// "false", when no value was set there.
	detailValueBefore = "value_before"
	detailValueAfter  = "value_after"
	// detailValue is a secret setting's one detail, valueChanged.
	detailValue  = "value"
	valueChanged = "changed"
)

// fieldChange is one field a change of configuration replaced: its path in
// the contract's message (as an update_mask names it), and its value before
// and after, each written by auditValue; or, for a secret, only that it was
// replaced.
type fieldChange struct {
	path, before, after string
	replaced            bool
}

// changesOf returns the fields paths names whose value differs between
// before and after, two messages of one type: the stored configuration and
// the one the change makes. A field marked debug_redact (a credential, a
// secret, a path or value of a file) is told as replaced whenever paths
// names it, and when it lies inside a message paths names whole and req,
// the request's message, sets it; its value is never read.
func changesOf(before, after, req proto.Message, paths []string) []fieldChange {
	var out []fieldChange
	root := before.ProtoReflect().Descriptor()
	for _, path := range paths {
		fds, marked := fieldsOf(root, path)
		if fds == nil {
			continue
		}
		if marked {
			out = append(out, fieldChange{path: path, replaced: true})
			continue
		}
		b, a := valueAt(before.ProtoReflect(), fds), valueAt(after.ProtoReflect(), fds)
		if b != a {
			out = append(out, fieldChange{path: path, before: b, after: a})
		}
		last := fds[len(fds)-1]
		if req == nil || last.Message() == nil || last.IsList() || last.IsMap() {
			continue
		}
		if m, ok := messageAt(req.ProtoReflect(), fds); ok {
			for _, p := range secretsSet(m, path) {
				out = append(out, fieldChange{path: p, replaced: true})
			}
		}
	}
	return out
}

// fieldsOf returns the fields a dotted path walks from root, and whether
// one of them is marked debug_redact; nil when the path names no field.
func fieldsOf(root protoreflect.MessageDescriptor, path string) ([]protoreflect.FieldDescriptor, bool) {
	md := root
	var fds []protoreflect.FieldDescriptor
	for i, seg := range strings.Split(path, ".") {
		if md == nil {
			return nil, false
		}
		fd := md.Fields().ByName(protoreflect.Name(seg))
		if fd == nil {
			return nil, false
		}
		fds = append(fds, fd)
		if redact.Marked(fd) {
			return fds, true
		}
		if i < strings.Count(path, ".") {
			if fd.IsList() || fd.IsMap() {
				return nil, false
			}
			md = fd.Message()
		}
	}
	return fds, false
}

// messageAt returns the message the fields walk to in m, when every one of
// them is set.
func messageAt(m protoreflect.Message, fds []protoreflect.FieldDescriptor) (protoreflect.Message, bool) {
	for _, fd := range fds {
		if !m.Has(fd) {
			return nil, false
		}
		m = m.Get(fd).Message()
	}
	return m, true
}

// secretsSet returns the paths, under prefix, of the fields marked
// debug_redact that m sets, at any depth of its singular messages.
func secretsSet(m protoreflect.Message, prefix string) []string {
	var out []string
	fields := m.Descriptor().Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		if !m.Has(fd) {
			continue
		}
		p := prefix + "." + string(fd.Name())
		switch {
		case redact.Marked(fd):
			out = append(out, p)
		case fd.Message() != nil && !fd.IsList() && !fd.IsMap():
			out = append(out, secretsSet(m.Get(fd).Message(), p)...)
		}
	}
	return out
}

// valueAt returns the value the fields walk to in m as auditValue writes
// it; a message not set on the way reads as its fields' defaults, and a
// message field not set as "none".
func valueAt(m protoreflect.Message, fds []protoreflect.FieldDescriptor) string {
	for _, fd := range fds[:len(fds)-1] {
		m = m.Get(fd).Message()
	}
	last := fds[len(fds)-1]
	if last.Message() != nil && !last.IsList() && !last.IsMap() && !m.Has(last) {
		return "none"
	}
	return auditValue(last, m.Get(last), false)
}

// auditValue writes a field's value for an audit entry: a list's items
// joined by "," (in brackets inside a message), a map as key=value pairs in
// key order, an enum by its name, bytes by their SHA-256 (never their
// content), a duration and a time as a person reads them, and another
// message as {name=value ...} with its fields marked debug_redact left out.
func auditValue(fd protoreflect.FieldDescriptor, v protoreflect.Value, nested bool) string {
	switch {
	case fd.IsList():
		l := v.List()
		items := make([]string, l.Len())
		for i := range l.Len() {
			items[i] = scalarValue(fd, l.Get(i))
		}
		if nested {
			return "[" + strings.Join(items, ",") + "]"
		}
		return strings.Join(items, ",")
	case fd.IsMap():
		var items []string
		v.Map().Range(func(k protoreflect.MapKey, mv protoreflect.Value) bool {
			items = append(items, k.String()+"="+scalarValue(fd.MapValue(), mv))
			return true
		})
		slices.Sort(items)
		return "{" + strings.Join(items, ",") + "}"
	}
	return scalarValue(fd, v)
}

// scalarValue writes one value of fd's kind (an item of a list, a map's
// value, or a singular field).
func scalarValue(fd protoreflect.FieldDescriptor, v protoreflect.Value) string {
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return messageValue(v.Message())
	case protoreflect.EnumKind:
		if ev := fd.Enum().Values().ByNumber(v.Enum()); ev != nil {
			return string(ev.Name())
		}
		return strconv.Itoa(int(v.Enum()))
	case protoreflect.BytesKind:
		sum := sha256.Sum256(v.Bytes())
		return "sha256:" + hex.EncodeToString(sum[:])
	case protoreflect.StringKind:
		return v.String()
	}
	return v.String()
}

// messageValue writes a message: a duration and a time as a person reads
// them, any other as its set fields in the contract's order.
func messageValue(m protoreflect.Message) string {
	switch m.Descriptor().FullName() {
	case "google.protobuf.Duration":
		f := m.Descriptor().Fields()
		return (time.Duration(m.Get(f.ByName("seconds")).Int())*time.Second + time.Duration(m.Get(f.ByName("nanos")).Int())).String()
	case "google.protobuf.Timestamp":
		f := m.Descriptor().Fields()
		return time.Unix(m.Get(f.ByName("seconds")).Int(), m.Get(f.ByName("nanos")).Int()).UTC().Format(time.RFC3339Nano)
	}
	var parts []string
	fields := m.Descriptor().Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		if redact.Marked(fd) || !m.Has(fd) {
			continue
		}
		parts = append(parts, string(fd.Name())+"="+auditValue(fd, m.Get(fd), true))
	}
	return "{" + strings.Join(parts, " ") + "}"
}

// withChanges returns a copy of details with changes added. While they fit
// the entry's bound, each field is two details, path_before and
// path_after, and a secret one detail, path, reading "replaced"; when they
// do not, all of them go into one list, detailFieldsChanged, as access.WithLists
// writes a long list: its count, its SHA-256 and numbered pieces, so the
// entry names as many as its room allows and the digest stands for the
// rest. No change adds nothing.
func withChanges(details map[string]string, changes []fieldChange) map[string]string {
	out, lists := changeLists(details, changes, 0)
	return access.WithLists(out, lists...)
}

// changeLists is withChanges for an entry that records other lists too:
// reserve is the details kept for them. It returns details with the pairs
// added when they fit beside the reserve, else details and the one list
// of every change, for access.WithLists to write with the others.
func changeLists(details map[string]string, changes []fieldChange, reserve int) (map[string]string, []access.DetailList) {
	if len(changes) == 0 {
		return details, nil
	}
	pairs := make(map[string]string, 2*len(changes))
	fits := true
	for _, ch := range changes {
		if ch.replaced {
			pairs[ch.path] = valueReplaced
			fits = fits && len(ch.path) <= master.MaxAuditDetailKeyLength
			continue
		}
		pairs[ch.path+"_before"], pairs[ch.path+"_after"] = ch.before, ch.after
		fits = fits && len(ch.path)+len("_before") <= master.MaxAuditDetailKeyLength &&
			len(ch.before) <= master.MaxAuditDetailValueLength && len(ch.after) <= master.MaxAuditDetailValueLength
	}
	if fits && len(details)+len(pairs)+reserve <= access.MaxRequestDetails {
		out := make(map[string]string, len(details)+len(pairs))
		for k, v := range details {
			out[k] = v
		}
		for k, v := range pairs {
			out[k] = v
		}
		return out, nil
	}
	items := make([]string, len(changes))
	for i, ch := range changes {
		if ch.replaced {
			items[i] = ch.path + ": " + valueReplaced
		} else {
			items[i] = ch.path + ": " + ch.before + " -> " + ch.after
		}
	}
	return details, []access.DetailList{{Key: detailFieldsChanged, Items: items, Sep: "; "}}
}

// changeDetails returns the details of a change of configuration: the
// update_mask the request named, as the check records it, and the fields
// it replaced (withChanges). extra are details the handler adds besides.
func changeDetails(paths []string, extra map[string]string, changes []fieldChange) map[string]string {
	return withChanges(maskWith(paths, extra), changes)
}

// maskWith returns the details of the update_mask paths names, as the
// check records them, with extra added.
func maskWith(paths []string, extra map[string]string) map[string]string {
	base := maskDetails(paths)
	for k, v := range extra {
		base[k] = v
	}
	return base
}

// settingChangeDetails returns the details of a change of a setting on a
// scope: the scope, and the value set there before and after (absent,
// with value_before_set or value_after_set "false", when none was), each
// a list of its lines as access.WithLists writes one, so a long value is
// told by its count of lines, its SHA-256 (of the value itself, its lines
// joined by newlines) and numbered pieces. A secret setting says only
// "changed" (settings.Definition.Secret).
func settingChangeDetails(scope access.Scope, def settings.Definition, before string, wasSet bool, after string, isSet bool) map[string]string {
	details := scopeDetails(scope)
	if def.Secret {
		details[detailValue] = valueChanged
		return details
	}
	var lists []access.DetailList
	for _, side := range []struct {
		key   string
		value string
		set   bool
	}{{detailValueBefore, before, wasSet}, {detailValueAfter, after, isSet}} {
		if !side.set {
			details[side.key+"_set"] = "false"
			continue
		}
		lists = append(lists, access.DetailList{Key: side.key, Items: strings.Split(side.value, "\n"), Sep: "\n"})
	}
	return access.WithLists(details, lists...)
}

// settingOn returns the value of the setting named name set on a scope, st
// for a tenant or nil for the installation, and whether one is set there.
func (c *core) settingOn(ctx context.Context, st tenant.Store, name string) (string, bool, error) {
	var v string
	var err error
	if st == nil {
		v, err = c.master.Setting(ctx, name)
	} else {
		v, err = st.Setting(ctx, name)
	}
	switch {
	case err == nil:
		return v, true, nil
	case fault.KindOf(err) == fault.NotFound:
		return "", false, nil
	}
	return "", false, err
}
