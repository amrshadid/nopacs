// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
)

// TestPreparedPlans guards that the looks for the studies waiting under a
// patient and for the patients a purge left read no table that grows once for
// each record: a row is found by an index, or the table is read once into a
// list the statement looks up. Joined instead, the corrections were read whole
// for each patient left.
func TestPreparedPlans(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tenant.db")
	s, err := OpenTenant(ctx, path, "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	fillPipeline(t, path)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, c := range []struct {
		name, query string
		args        []any
		want        []string
		once        []string
	}{
		{"the studies waiting under a patient", sqlkit.WaitingOfPatientSQL, []any{"pat-5", "pat-5"},
			[]string{"(patient_folded=?", "INDEX prepared_studies_waiting_of "}, nil},
		{"the waiting study of two labels", `SELECT id FROM prepared_studies WHERE ` + sqlkit.WaitingStudyOfSQL, []any{"pat-5", "stu-5", "pat-5", "stu-5"},
			[]string{"INDEX prepared_studies_waiting ", "INDEX prepared_studies_waiting_of "}, nil},
		{"the labels arriving under a patient", sqlkit.ArrivingStudiesSQL, []any{"pat-5"}, []string{"INDEX receptions_arriving_labels "}, nil},
		{"the prepared patients a purge left", `SELECT id FROM prepared_patients WHERE ` + sqlkit.PurgedLeftSQL, []any{"", "pat_9"},
			[]string{"INDEX receptions_of_prepared_patient ", "INDEX prepared_studies_waiting_of ", "INDEX patients_by_ref "}, []string{"h", "c"}},
	} {
		plan := queryPlan(t, db, c.query, c.args...)
		text := strings.Join(plan, "\n")
		t.Logf("%s:\n%s", c.name, text)
		for _, w := range c.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s does not use %s", c.name, w)
			}
		}
		for i, line := range plan {
			if strings.HasPrefix(line, "SCAN prepared_") || strings.HasPrefix(line, "SCAN p") || strings.HasPrefix(line, "SCAN w") || strings.HasPrefix(line, "SCAN receptions") {
				t.Errorf("%s reads a whole table: %q", c.name, line)
			}
			for _, table := range c.once {
				if (strings.HasPrefix(line, "SCAN "+table) || strings.HasPrefix(line, "SEARCH "+table+" USING INDEX corrections_by_state")) &&
					(i == 0 || !strings.HasPrefix(plan[i-1], "LIST SUBQUERY")) {
					t.Errorf("%s reads a table for each record: %q after %q", c.name, line, plan[max(i-1, 0)])
				}
			}
		}
	}
}
