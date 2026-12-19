// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// CheckSealedPages checks that sealed, the sealed values of st read two at a
// time, gives each of five worklist steps once, in the order of their ids,
// and replaces each once.
func CheckSealedPages(t *testing.T, st tenant.Worklists, sealed master.SealedStore) {
	t.Helper()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	audit := func(id string) master.AuditEntry {
		return master.AuditEntry{ID: id, Time: at, LocalUser: "tester", Method: "Test", Outcome: master.OutcomeDone}
	}
	var want []string
	for i := range 5 {
		id := fmt.Sprintf("step%d", i)
		want = append(want, id)
		if _, err := st.CreateWorklistStep(t.Context(), tenant.WorklistStep{ID: id, Status: tenant.WorklistScheduled, Modality: "MR", StartDate: "20261201",
			StartTime: "093000", JoinKey: strings.Repeat("a", 63) + fmt.Sprint(i), JoinKeyAsReceived: strings.Repeat("b", 63) + fmt.Sprint(i),
			Sealed: []byte("old " + id), Created: at, RemoveAt: at.Add(time.Hour)}, audit("made"+fmt.Sprint(i)), nil); err != nil {
			t.Fatal(err)
		}
	}
	read := func(prefix string) {
		t.Helper()
		var got []string
		if err := sealed.SealedValues(t.Context(), func(v master.SealedValue) error {
			if v.Kind != master.SealedWorklistStep || string(v.Sealed) != prefix+v.Row[0] {
				t.Errorf("read %s %v holding %q, want %q", v.Kind, v.Row, v.Sealed, prefix+v.Row[0])
			}
			got = append(got, v.Row[0])
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Errorf("read the steps %v, want %v", got, want)
		}
	}
	read("old ")
	n, err := sealed.ResealValues(t.Context(), func(v master.SealedValue) ([]byte, error) { return []byte("new " + v.Row[0]), nil }, audit("reseal"))
	if err != nil || n != int64(len(want)) {
		t.Fatalf("%d values replaced (%v), want %d", n, err, len(want))
	}
	read("new ")
}
