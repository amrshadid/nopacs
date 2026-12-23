// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"reflect"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// keptInStatus is every number of a tenant's status that is not a total of
// what the tenant holds, and so stays in a masked key's status while its
// totals are withheld: a setting, a bound, a generation, the configuration,
// a count of the audit log, or a count another rule already answers for a
// masked key (its quarantine, its receptions and jobs in progress). A number added to the status later
// is a total until it is named here.
var keptInStatus = map[protoreflect.FullName]bool{
	"nopacs.v1.TenantStatus.incoming_limit_bytes": true,
	"nopacs.v1.TenantStatus.owner_generation":     true,
	"nopacs.v1.TenantCounts.quarantined_files":    true,
	"nopacs.v1.TenantCounts.quarantined_bytes":    true,
	"nopacs.v1.TenantCounts.incoming_bytes":       true,
	"nopacs.v1.ReceptionStepCount.receptions":     true,
	"nopacs.v1.JobStateCount.jobs":                true,
	"nopacs.v1.StorageStatus.capacity_bytes":      true,
	"nopacs.v1.StorageStatus.switch_generation":   true,
	"nopacs.v1.SenderStatus.open_associations":    true,
	"nopacs.v1.SenderHealth.failed_connections":   true,
	"nopacs.v1.QuarantineWarnings.held_files":     true,
	"nopacs.v1.QuarantineWarnings.held_bytes":     true,
	"nopacs.v1.RetentionStatus.rules":             true,
	"nopacs.v1.RetentionStatus.active_holds":      true,
	"nopacs.v1.RetentionStatus.hold_records_owed": true,
	"nopacs.v1.TenantQuota.bytes_bound":           true,
	"nopacs.v1.TenantQuota.instances_bound":       true,
	"nopacs.v1.TenantQuota.warn_percent":          true,
	"nopacs.v1.AuditSealStatus.last_seq":          true,
	"nopacs.v1.AuditSealStatus.unsealed_entries":  true,
}

// fill sets every number of m to 7, and every message, repeated message and
// time under it, so no part of a status is left empty.
func fill(m protoreflect.Message) {
	fields := m.Descriptor().Fields()
	for i := range fields.Len() {
		f := fields.Get(i)
		switch {
		case f.IsMap():
		case f.IsList() && f.Kind() == protoreflect.MessageKind:
			l := m.Mutable(f).List()
			e := l.NewElement()
			fill(e.Message())
			l.Append(e)
		case f.IsList():
		case f.Kind() == protoreflect.MessageKind && timeMessage(f.Message()):
			m.Mutable(f).Message().Set(f.Message().Fields().ByName("seconds"), protoreflect.ValueOfInt64(7))
		case f.Kind() == protoreflect.MessageKind:
			fill(m.Mutable(f).Message())
		case f.Kind() == protoreflect.FloatKind:
			m.Set(f, protoreflect.ValueOfFloat32(7))
		case f.Kind() == protoreflect.DoubleKind:
			m.Set(f, protoreflect.ValueOfFloat64(7))
		case numberField(f):
			switch f.Kind() {
			case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
				m.Set(f, protoreflect.ValueOfInt32(7))
			case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
				m.Set(f, protoreflect.ValueOfUint32(7))
			case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
				m.Set(f, protoreflect.ValueOfUint64(7))
			default:
				m.Set(f, protoreflect.ValueOfInt64(7))
			}
		}
	}
}

// numbersLeft returns the full names of the numbers of m that are not 0
// and not named in keptInStatus.
func numbersLeft(m protoreflect.Message) []string {
	var out []string
	m.Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case f.IsMap():
		case f.IsList() && f.Kind() == protoreflect.MessageKind:
			for i := range v.List().Len() {
				out = append(out, numbersLeft(v.List().Get(i).Message())...)
			}
		case f.Kind() == protoreflect.MessageKind && timeMessage(f.Message()):
		case f.Kind() == protoreflect.MessageKind:
			out = append(out, numbersLeft(v.Message())...)
		case numberField(f) && !keptInStatus[f.FullName()]:
			out = append(out, string(f.FullName()))
		}
		return true
	})
	return out
}

// TestWithheldStatusHoldsNoTotal guards withholdStatusCounts over a status
// with every part and every number filled: once it ran for a key the
// totals are withheld from, no number is left but those keptInStatus
// names, every part that carries a counts_withheld says so, and the time
// the next study becomes due is gone. A total added to the status later,
// and not cleared, fails it.
func TestWithheldStatusHoldsNoTotal(t *testing.T) {
	ts := &v1.TenantStatus{}
	fill(ts.ProtoReflect())
	// A tenant with no store to read its mask from withholds the totals.
	(&core{}).withholdStatusCounts(context.Background(), nil, ts)
	for _, name := range numbersLeft(ts.ProtoReflect()) {
		t.Errorf("a withheld status still answers %s", name)
	}
	flagged := map[string]bool{
		"the status": ts.GetCountsWithheld(), "the counts": ts.GetCounts().GetCountsWithheld(),
		"the throughput": ts.GetThroughput().GetCountsWithheld(), "the storage": ts.GetStorages()[0].GetCountsWithheld(),
		"the replica": ts.GetReplicas()[0].GetCountsWithheld(), "the recalls": ts.GetRecalls().GetCountsWithheld(),
		"the retention": ts.GetRetention().GetCountsWithheld(), "the quota": ts.GetQuota().GetCountsWithheld(),
	}
	for what, ok := range flagged {
		if !ok {
			t.Errorf("%s of a withheld status is not marked counts_withheld", what)
		}
	}
	if ts.GetRetention().GetNextDueTime() != nil || ts.GetStorages()[0].FreeBytes != nil {
		t.Errorf("a withheld status answers the next due time %v or the free bytes %v",
			ts.GetRetention().GetNextDueTime(), ts.GetStorages()[0].FreeBytes)
	}
}

// keptInEvent is every number of an event whose totals a masked key may not
// read (maskedTotals) that is not such a total, and so stays in the copy
// told to that key: a time a replica lags or a switch paused, the
// associations a switch turned away, a generation, a bound of the quota.
// A number added to such a payload later is a total until it is named
// here.
var keptInEvent = map[string]bool{
	"ReplicaBehind.LagMicros":             true,
	"StorageSwitched.AssociationsRefused": true,
	"StorageSwitched.PauseMicros":         true,
	"StorageSwitched.SwitchGeneration":    true,
	"QuotaChanged.BytesBound":             true,
	"QuotaChanged.InstancesBound":         true,
}

// TestEveryTotalOfAnEventIsWithheld guards withholdTotals over the payload
// of every event type whose totals a masked key may not read, its numbers
// filled: the copy it returns holds no number but those keptInEvent names,
// is marked CountsWithheld, and is written by the contract with
// counts_withheld set. A type given that rule later without a case, or a
// total added to such a payload and not cleared, fails it.
func TestEveryTotalOfAnEventIsWithheld(t *testing.T) {
	for typ, rule := range maskedRules {
		if rule != maskedTotals {
			continue
		}
		p := tenant.NewEventPayload(typ)
		v := reflect.ValueOf(p).Elem()
		seven := int64(7)
		for i := range v.NumField() {
			switch f := v.Field(i); {
			case !f.CanSet():
			case f.Kind() == reflect.Int64:
				f.SetInt(7)
			case f.Type() == reflect.TypeFor[*int64]():
				f.Set(reflect.ValueOf(&seven))
			}
		}
		got, ok := withholdTotals(p)
		if !ok {
			t.Errorf("the totals of a %s event are not withheld", typ)
			continue
		}
		w := reflect.ValueOf(got).Elem()
		name := w.Type().Name()
		for i := range w.NumField() {
			f, field := w.Field(i), w.Type().Field(i)
			switch {
			case keptInEvent[name+"."+field.Name]:
			case f.Kind() == reflect.Int64 && f.Int() != 0, f.Kind() == reflect.Pointer && !f.IsNil():
				t.Errorf("a withheld %s event still holds %s.%s", typ, name, field.Name)
			}
		}
		if !w.FieldByName("CountsWithheld").Bool() {
			t.Errorf("a withheld %s event is not marked CountsWithheld", typ)
		}
		if reflect.ValueOf(p).Elem().FieldByName("CountsWithheld").Bool() {
			t.Errorf("withholding a %s event marked the payload it was given, not a copy", typ)
		}
		m := eventMessage("lab1", tenant.Event{Type: typ, Payload: got})
		if !flaggedIn(m.ProtoReflect()) {
			t.Errorf("the contract writes a withheld %s event without counts_withheld: %v", typ, m)
		}
	}
}

// flaggedIn reports whether a counts_withheld of m, or of a message under
// it, is set.
func flaggedIn(m protoreflect.Message) bool {
	found := false
	m.Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case f.Name() == "counts_withheld" && v.Bool():
			found = true
		case f.Kind() == protoreflect.MessageKind && !f.IsList() && !f.IsMap():
			found = flaggedIn(v.Message())
		}
		return !found
	})
	return found
}
