// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ForgeCursor returns a cursor of the list and binding of cursor, one a
// SQL driver's list returned, holding fields as its key: what a caller who
// was given a cursor can write, since a cursor ends with a checksum, not a
// signature. It reads the cursor as sqlkit.EncodeCursor writes it: fields
// of "length:text" (the version, the list, the binding, the key) and eight
// bytes of SHA-256.
func ForgeCursor(tb testing.TB, cursor string, fields ...string) string {
	tb.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(raw) < 8 {
		tb.Fatalf("not a cursor: %q", cursor)
	}
	var parts []string
	for s := string(raw[:len(raw)-8]); s != "" && len(parts) < 3; {
		n, rest, ok := strings.Cut(s, ":")
		length, err := strconv.Atoi(n)
		if !ok || err != nil || length > len(rest) {
			tb.Fatalf("not a cursor: %q", cursor)
		}
		parts, s = append(parts, rest[:length]), rest[length:]
	}
	if len(parts) < 3 {
		tb.Fatalf("not a cursor: %q", cursor)
	}
	return sqlkit.EncodeCursor(parts[1], parts[2], fields...)
}

// CheckForgedCatalogCursors guards that every catalog list refuses, as the
// bad page token it is (Invalid, as any cursor it did not make), a cursor
// of its own list and filter whose key is outside the filter or holds what
// no key does: a text before or past a prefix or a range of study dates, a
// time past a range's end or no time a row has, an id that is not
// positive, an empty description, a label that is not folded, bytes that
// are not UTF-8 or a NUL (which Postgres refuses with an error, answered
// as the server's fault), a SOP Instance UID that is not one. Such a key
// would otherwise start the page outside the filter where the statement
// leaves a bound to the cursor. p is a tenant filled by a database
// driver's test catalog of at least thirty patients, five studies each,
// and v drawn from it (CatalogSample).
func CheckForgedCatalogCursors(t *testing.T, p tenant.CatalogReads, v CatalogSample) {
	t.Helper()
	ctx := context.Background()
	micros := func(at time.Time) string { return strconv.FormatInt(at.UnixMicro(), 10) }
	future := micros(time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC))
	end := v.PatientKey.Created
	inRange := micros(end.Add(-time.Second))
	try := func(name string, list func(master.Page) (string, error), forged ...[]string) {
		t.Helper()
		next, err := list(master.Page{Limit: 1})
		if err != nil || next == "" {
			t.Fatalf("%s: the first page of one row gave no cursor (%v)", name, err)
		}
		if _, err := list(master.Page{Limit: 1, Cursor: next}); err != nil {
			t.Fatalf("%s: the cursor the list returned is refused: %v", name, err)
		}
		for _, fields := range forged {
			_, err := list(master.Page{Limit: 10, Cursor: ForgeCursor(t, next, fields...)})
			switch {
			case err == nil:
				t.Errorf("%s, a forged cursor of key %q: a page was answered, want Invalid", name, fields)
			case fault.KindOf(err) != fault.Invalid:
				t.Errorf("%s, a forged cursor of key %q: %v (%v), want Invalid", name, fields, err, fault.KindOf(err))
			}
		}
	}
	patients := func(f tenant.PatientFilter) func(master.Page) (string, error) {
		return func(pg master.Page) (string, error) { got, err := p.ListPatients(ctx, f, pg); return got.Next, err }
	}
	studies := func(f tenant.StudyFilter) func(master.Page) (string, error) {
		return func(pg master.Page) (string, error) { got, err := p.ListStudies(ctx, f, pg); return got.Next, err }
	}
	seriesList := func(f tenant.SeriesFilter) func(master.Page) (string, error) {
		return func(pg master.Page) (string, error) { got, err := p.ListSeries(ctx, f, pg); return got.Next, err }
	}
	patient := label.Fold(v.Patient)

	try("patients by a label prefix", patients(tenant.PatientFilter{Order: tenant.OrderLabel, LabelPrefix: "pat-00001"}),
		[]string{""}, []string{"pat-000001"}, []string{"\xff"}, []string{"pat-00001\x00"}, []string{"PAT-000012"})
	try("patients newest first before a time", patients(tenant.PatientFilter{Range: tenant.TimeRange{End: end}}),
		[]string{future, "1"}, []string{"9223372036854775807", "1"}, []string{"-9223372036854775808", "1"},
		[]string{inRange, "0"}, []string{inRange, "-1"})
	try("studies by label", studies(tenant.StudyFilter{Order: tenant.OrderLabel}),
		[]string{"\xff", "stu-1"}, []string{patient, "STU-1"}, []string{patient, "stu-1\x00"})
	try("a patient's studies by a label prefix",
		studies(tenant.StudyFilter{Order: tenant.OrderLabel, PatientLabel: v.Patient, LabelPrefix: "stu"}),
		[]string{"pat-000001", "stu-1"}, []string{patient, "a"}, []string{patient, "\xff"})
	try("studies by study date before an end", studies(tenant.StudyFilter{Order: tenant.OrderStudyDate, StudyDateEnd: "20200101"}),
		[]string{"20991231", "1"}, []string{"", "1"}, []string{"2015013", "1"}, []string{"20150230", "1"}, []string{"\xff", "1"},
		[]string{"20150101", "0"})
	try("studies by study date after a start", studies(tenant.StudyFilter{Order: tenant.OrderStudyDate, StudyDateStart: "20150101"}),
		[]string{"20100101", "1"})
	try("the studies of a receiver before a time",
		studies(tenant.StudyFilter{Receiver: v.Receiver, Range: tenant.TimeRange{End: end}}),
		[]string{future, "1"}, []string{inRange, "0"})
	try("the studies of a modality before a time",
		studies(tenant.StudyFilter{Modality: v.Modality, Range: tenant.TimeRange{End: end}}),
		[]string{future, "1"})
	try("series by a description prefix", seriesList(tenant.SeriesFilter{Order: tenant.OrderSeriesDescription, DescriptionPrefix: "T1"}),
		[]string{"", "1"}, []string{"a", "1"}, []string{"t1\xff", "1"}, []string{"t1\x00", "1"}, []string{"T1 MPRAGE 5", "1"},
		[]string{"t1 mprage 5", "0"}, []string{"t1 mprage 5 ", "1"})
	try("series by series description", seriesList(tenant.SeriesFilter{Order: tenant.OrderSeriesDescription}),
		[]string{"", "1"}, []string{"\xff", "1"})
	try("a study's series by a label prefix",
		seriesList(tenant.SeriesFilter{Order: tenant.OrderLabel, PatientLabel: v.Study[0], StudyLabel: v.Study[1], LabelPrefix: "ser"}),
		[]string{"pat-000001", label.Fold(v.Study[1]), "ser-1"}, []string{patient, label.Fold(v.Study[1]), "a"},
		[]string{patient, label.Fold(v.Study[1]), "ser-\xff"})
	try("series by label", seriesList(tenant.SeriesFilter{Order: tenant.OrderLabel}),
		[]string{patient, "\xff", "ser-1"}, []string{patient, "stu-1", "ser-1\x00"})
	try("the series of a modality before a time", seriesList(tenant.SeriesFilter{Modality: v.Modality, Range: tenant.TimeRange{End: end}}),
		[]string{future, "1"}, []string{inRange, "0"})

	held := func(pg master.Page) (string, error) {
		_, next, err := p.ListHeldInstances(ctx, v.Series, pg)
		return next, err
	}
	try("a series' instances", held, []string{"\xff"}, []string{"1.2.3\x00"}, []string{"not a uid"})
}
