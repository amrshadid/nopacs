// SPDX-License-Identifier: Apache-2.0

package mastertest

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// RunAuditObjectFilters runs the contract of the audit listing's object
// prefix and method filters against the stores open makes. The master's
// suite (Run) and the tenant's (tenanttest.Run) both call it, so the two
// logs answer "who read or changed this patient, study or series" by one
// rule.
func RunAuditObjectFilters(t *testing.T, open OpenSealLog) {
	tests := []struct {
		name string
		fn   func(t *testing.T, s SealLog)
	}{
		{"ObjectPrefixWholeSegments", testObjectPrefixWholeSegments},
		{"ObjectPrefixRefusals", testObjectPrefixRefusals},
		{"ObjectPrefixCursorBound", testObjectPrefixCursorBound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.fn(t, open(t))
		})
	}
}

// objectEntries are the objects testObjectPrefixWholeSegments writes: paths
// under a patient at each level, and the objects that begin with the same
// bytes without being under it (a longer label, a label going on with a byte
// below "/", or below "0" after it), which a prefix must never match.
var objectEntries = []string{
	"pat-1", "pat-1/st-1", "pat-1/st-1/se-1", "pat-1/st-1/se-10", "pat-1/st-10", "pat-1/st-10/se-1",
	"pat-1/st-1-b", "pat-1/st-1.c/se-1", "pat-10", "pat-10/st-1", "pat-1-b", "pat-1.c", "pat-1+d/st-1",
	"pat-0", "pat-2/st-1", "", "tenant/lab", "pat-1/st-1/se-1",
}

// appendObjects writes one entry per object, two methods taking turns, at
// times one second apart, and returns them in the order written.
func appendObjects(t *testing.T, s SealLog, methods []string) []master.AuditEntry {
	t.Helper()
	all := make([]master.AuditEntry, 0, 3*len(objectEntries))
	for round := range 3 {
		for i, o := range objectEntries {
			n := round*len(objectEntries) + i
			all = append(all, master.AuditEntry{
				ID: fmt.Sprintf("o%06d", n), Time: T0.Add(time.Duration(n/2) * time.Second), LocalUser: "server", RemoteAddress: "local",
				Method: methods[n%len(methods)], TenantName: "lab", Object: o, Outcome: master.OutcomeDone, Details: map[string]string{},
			})
		}
	}
	if err := s.AppendAudit(context.Background(), all...); err != nil {
		t.Fatalf("AppendAudit: %v", err)
	}
	return all
}

// listAll pages through ListAudit with f, seven entries a page.
func listAll(t *testing.T, s SealLog, f master.AuditFilter) []master.AuditEntry {
	t.Helper()
	var got []master.AuditEntry
	page := master.Page{Limit: 7}
	for {
		entries, next, err := s.ListAudit(context.Background(), f, page)
		if err != nil {
			t.Fatalf("ListAudit %+v: %v", f, err)
		}
		got = append(got, entries...)
		if next == "" {
			return got
		}
		page.Cursor = next
	}
}

// testObjectPrefixWholeSegments guards that an object prefix keeps the
// entries whose object is the prefix or lies under it by whole segments
// ("pat-1" keeps "pat-1/st-1" and never "pat-10", "pat-1-b" or "pat-1.c"),
// at each level, alone and with a method and a time, newest first and paged.
func testObjectPrefixWholeSegments(t *testing.T, s SealLog) {
	methods := []string{"/nopacs.v1.DataService/ReadFiles", "/nopacs.v1.CatalogService/GetSeries"}
	all := appendObjects(t, s, methods)
	filters := []master.AuditFilter{
		{ObjectPrefix: "pat-1"},
		{ObjectPrefix: "pat-1/st-1"},
		{ObjectPrefix: "pat-1/st-1/se-1"},
		{ObjectPrefix: "pat-10"},
		{ObjectPrefix: "pat-1-b"},
		{ObjectPrefix: "pat-3"},
		{ObjectPrefix: "tenant"},
		{Method: methods[0]},
		{Method: "/nopacs.v1.DataService/Read"},
		{ObjectPrefix: "pat-1/st-1", Method: methods[1]},
		{ObjectPrefix: "pat-1", Method: methods[0], Since: T0.Add(10 * time.Second)},
	}
	for _, f := range filters {
		var want []string
		for i := len(all) - 1; i >= 0; i-- {
			a := all[i]
			under := f.ObjectPrefix == "" || a.Object == f.ObjectPrefix || strings.HasPrefix(a.Object, f.ObjectPrefix+"/")
			if under && (f.Method == "" || a.Method == f.Method) && (f.Since.IsZero() || !a.Time.Before(f.Since)) {
				want = append(want, a.ID)
			}
		}
		got := listAll(t, s, f)
		ids := make([]string, 0, len(got))
		for _, a := range got {
			ids = append(ids, a.ID)
		}
		if strings.Join(ids, ",") != strings.Join(want, ",") {
			t.Errorf("filter %+v: entries %v, want %v", f, ids, want)
		}
	}
}

// testObjectPrefixRefusals guards that a prefix with an empty segment (one
// that begins or ends with "/", or holds "//") and a prefix or method past
// the bound of an entry's field are refused as invalid, not read as some
// other range.
func testObjectPrefixRefusals(t *testing.T, s SealLog) {
	long := strings.Repeat("a", master.MaxAuditFieldLength+1)
	for _, c := range []struct {
		name string
		f    master.AuditFilter
	}{
		{"begins with /", master.AuditFilter{ObjectPrefix: "/pat-1"}},
		{"ends with /", master.AuditFilter{ObjectPrefix: "pat-1/"}},
		{"holds //", master.AuditFilter{ObjectPrefix: "pat-1//se-1"}},
		{"only /", master.AuditFilter{ObjectPrefix: "/"}},
		{"a prefix too long", master.AuditFilter{ObjectPrefix: long}},
		{"a method too long", master.AuditFilter{Method: long}},
		{"a NUL byte", master.AuditFilter{ObjectPrefix: "pat\x00"}},
	} {
		_, _, err := s.ListAudit(context.Background(), c.f, master.Page{Limit: 5})
		if fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: %v, want Invalid", c.name, err)
		}
	}
}

// testObjectPrefixCursorBound guards that a page token made with one object
// prefix or method is refused with another, and that a token made with
// neither still reads the next page of a listing with neither.
func testObjectPrefixCursorBound(t *testing.T, s SealLog) {
	appendObjects(t, s, []string{"/nopacs.v1.S/A", "/nopacs.v1.S/B"})
	ctx := context.Background()
	_, next, err := s.ListAudit(ctx, master.AuditFilter{ObjectPrefix: "pat-1"}, master.Page{Limit: 2})
	if err != nil || next == "" {
		t.Fatalf("ListAudit pat-1: next %q, %v", next, err)
	}
	for _, f := range []master.AuditFilter{{ObjectPrefix: "pat-10"}, {}, {ObjectPrefix: "pat-1", Method: "/nopacs.v1.S/A"}} {
		if _, _, err := s.ListAudit(ctx, f, master.Page{Limit: 2, Cursor: next}); fault.KindOf(err) != fault.Invalid {
			t.Errorf("a pat-1 token with %+v: %v, want Invalid", f, err)
		}
	}
	_, plain, err := s.ListAudit(ctx, master.AuditFilter{}, master.Page{Limit: 2})
	if err != nil || plain == "" {
		t.Fatalf("ListAudit: next %q, %v", plain, err)
	}
	if _, _, err := s.ListAudit(ctx, master.AuditFilter{}, master.Page{Limit: 2, Cursor: plain}); err != nil {
		t.Errorf("a token with no filter, read again with none: %v", err)
	}
	if _, _, err := s.ListAudit(ctx, master.AuditFilter{Method: "/nopacs.v1.S/A"}, master.Page{Limit: 2, Cursor: plain}); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a token with no filter, read with a method: %v, want Invalid", err)
	}
}
