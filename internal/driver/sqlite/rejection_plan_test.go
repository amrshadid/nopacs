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

// TestRejectionPlans guards that the rejections each pass of the runner reads
// are read in order from the index of those applying or applied, never by a
// scan of the table or a sort, among 5,000 ignored, 2,000 applied, 300 of
// them waiting, and 5 applying.
func TestRejectionPlans(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenant.db")
	s, err := OpenTenant(context.Background(), path, "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, stmt := range []string{
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 7005)
		 INSERT INTO rejections (id, title, modifiers, note_instance_uid, note_series_uid, note_study_uid, receiver, reception_id, caller_ae,
		   caller_key, caller_address, scope, pending_until, state, ignored_reason, job_id, note_correction, received, changed)
		 SELECT printf('%026d', i), '113001', '', '2.25.3.' || i, '2.25.2.1', '2.25.1.1', 'recv', 'rc1', '', '', '', 'receiver', 0,
		   CASE WHEN i <= 2000 THEN 'applied' WHEN i <= 7000 THEN 'ignored' ELSE 'applying' END,
		   CASE WHEN i > 2000 AND i <= 7000 THEN 'why' ELSE '' END, '', '', i, i FROM n`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000)
		 INSERT INTO rejection_targets SELECT printf('%026d', i), 1, '2.25.1.1', '2.25.2.1', '2.25.4.' || i,
		   CASE WHEN i <= 300 THEN 'pending' ELSE 'not_found' END, '', '', '', '' FROM n`,
		`ANALYZE`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for name, plan := range map[string][]string{
		"applying": queryPlan(t, db, sqlkit.RejectionsApplyingSQL, 100),
		"waiting":  queryPlan(t, db, sqlkit.RejectionsWaitingSQL, "", 100),
	} {
		text := strings.Join(plan, "\n")
		t.Logf("%s:\n%s", name, text)
		if !strings.Contains(text, "rejections_to_apply") || strings.Contains(text, "TEMP B-TREE") {
			t.Errorf("the rejections %s are not read in order from rejections_to_apply:\n%s", name, text)
		}
	}
}
