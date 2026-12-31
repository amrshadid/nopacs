// SPDX-License-Identifier: Apache-2.0

package prepared_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/prepared"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestNoGivenUIDIsKept guards a given Study Instance UID, an identifier of a
// patient's exam, against the tenant's database: through every change that is
// handed one (a study prepared, refused for its UID, bound to one, and
// removed) neither the UID nor the one it is remapped to is in the bytes of
// the database's files, its log included, nor in a refusal. A label given in
// the same calls is found there, so the search does find what is kept.
func TestNoGivenUIDIsKept(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	opened, err := (driver.SQLiteTenants{DataDir: dir}).Open(ctx, "tenant-1", "lab", "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = opened.Close() }()
	if err := opened.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	st, ok := opened.(tenant.Prepared)
	if !ok {
		t.Fatal("the store keeps no prepared studies")
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	entries := 0
	audit := func() master.AuditEntry {
		entries++
		return master.AuditEntry{ID: fmt.Sprintf("a%03d", entries), Time: now, KeyID: "K1234567890a", RemoteAddress: "192.0.2.10:50000",
			Method: "Test", TenantName: "lab", Outcome: master.OutcomeDone, RequestID: "r1"}
	}
	given := []string{"1.2.840.99999.31.4159265", "1.2.840.99999.27.1828182"}
	var said []string
	create := func(study, uid string, isGiven bool) (tenant.PreparedStudy, error) {
		u, err := prepared.UID(uidKey, uid)
		if err != nil {
			t.Fatal(err)
		}
		s, err := st.CreatePreparedStudy(ctx, tenant.NewPreparedStudy{ID: tenant.NewStudyID(), NewPatientID: tenant.NewPatientID(),
			PatientLabel: "pat-marker", Label: study, UID: u, UIDGiven: isGiven, Source: tenant.PreparedByAPI, Expires: now.Add(24 * time.Hour), Now: now}, audit(), nil)
		if err != nil {
			said = append(said, fmt.Sprintf("%v %+v", err, err))
		}
		return s, err
	}
	first, err := create("study-marker", given[0], true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create("study-other", given[0], true); err == nil {
		t.Fatal("a second study of one UID was taken")
	}
	id := tenant.NewStudyID()
	minted, err := create("study-minted", prepared.Mint(uidKey, id), false)
	if err != nil {
		t.Fatal(err)
	}
	made := func(id string) (tenant.PreparedUID, error) { return prepared.UID(uidKey, prepared.Mint(uidKey, id)) }
	u, err := prepared.UID(uidKey, given[1])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.BindPreparedStudy(ctx, minted.ID, u, made, now, audit(), nil); err != nil {
		t.Fatal(err)
	}
	if u, err = prepared.UID(uidKey, given[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := st.BindPreparedStudy(ctx, minted.ID, u, made, now, audit(), nil); err == nil {
		t.Fatal("a second UID was bound")
	} else {
		said = append(said, fmt.Sprintf("%v %+v", err, err))
	}
	look := func(when string) {
		t.Helper()
		files, err := filepath.Glob(filepath.Join(dir, "tenants", "*"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no database file: %v", err)
		}
		var held []byte
		for _, name := range files {
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, b...)
		}
		if !bytes.Contains(held, []byte("study-marker")) {
			t.Fatalf("%s the files do not hold the label given; the search proves nothing", when)
		}
		for i, uid := range given {
			for form, text := range map[string]string{"as given": uid, "remapped": engine.RemapUID(uidKey, uid)} {
				if bytes.Contains(held, []byte(text)) {
					t.Errorf("%s the database's files hold UID %d %s", when, i, form)
				}
			}
		}
	}
	look("while the studies wait")
	if _, err := st.RemovePreparedStudy(ctx, first.ID, audit(), nil); err != nil {
		t.Fatal(err)
	}
	look("after a removal")
	for _, s := range said {
		for i, uid := range given {
			if strings.Contains(s, uid) || strings.Contains(s, engine.RemapUID(uidKey, uid)) {
				t.Errorf("a refusal names UID %d", i)
			}
		}
	}
}
