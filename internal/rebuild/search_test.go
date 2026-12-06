// SPDX-License-Identifier: Apache-2.0

package rebuild

import (
	"database/sql"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// instanceRowText is each instance search row with its Image Type values in
// their places, one line each in order of SOP Instance UID, as one text:
// the expression is the same on both databases but the aggregate.
const instanceRowText = `i.sop_instance_uid || ' ' || coalesce(i.sop_class_uid, '-') || ' ' || coalesce(CAST(i.instance_number AS TEXT), '-') ||
	' ' || coalesce(CAST(i.acquisition_number AS TEXT), '-') || ' ' || coalesce(i.content_date, '-') || ' ' || coalesce(i.content_time, '-') ||
	' ' || coalesce(CAST(i.number_of_frames AS TEXT), '-') || ' ' || coalesce(CAST(i.echo_numbers AS TEXT), '-') ||
	' ' || coalesce(CAST(i.temporal_position_identifier AS TEXT), '-') || ' ' || coalesce((SELECT %s FROM instance_search_image_type AS x
		WHERE x.instance_id = i.instance_id), '-') || ' ' || CAST((SELECT count(*) FROM instances AS c WHERE c.series_id = i.series_id
		AND c.sop_instance_uid = i.sop_instance_uid) AS TEXT)`

// instanceRows returns the tenant's instance search rows as instanceRowText
// gives them, the last part of each line saying whether the row names the
// series the catalog holds its instance in (1) or not (0).
func (r *rig) instanceRows() string {
	r.t.Helper()
	var out sql.NullString
	if r.address != "" {
		q := `SELECT string_agg(` + strings.Replace(instanceRowText, "%s", `string_agg(x.image_type, '\' ORDER BY x.place)`, 1) +
			`, E'\n' ORDER BY i.sop_instance_uid) FROM instance_search AS i`
		testkit.PostgresQueryRow(r.t, r.address, q, &out)
		return out.String
	}
	db, err := sql.Open("sqlite", r.dbPath+"?_pragma=busy_timeout(10000)")
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	q := `SELECT group_concat(` + strings.Replace(instanceRowText, "%s", `group_concat(x.image_type, '\' ORDER BY x.place)`, 1) +
		`, char(10) ORDER BY i.sop_instance_uid) FROM instance_search AS i`
	if err := db.QueryRowContext(r.ctx, q).Scan(&out); err != nil {
		r.t.Fatal(err)
	}
	return out.String
}

// TestRebuildReplaceRemakesInstanceRows guards the instance search rows
// through a replace on the real pipeline's output: each instance of the
// catalog made again from the storage is given the row read from its own
// line of its series' metadata file, equal to the row the archive wrote and
// under the series the new catalog holds it in, whatever the rows held
// before the rebuild.
func TestRebuildReplaceRemakesInstanceRows(t *testing.T) {
	drivers(t, func(t *testing.T, postgres bool) {
		r := newRig(t, postgres)
		r.archive(studyFiles...)
		before := r.instanceRows()
		if strings.Count(before, "\n") < 2 || !strings.Contains(before, " 1.2.840.10008.") || strings.HasSuffix(before, " 0") {
			t.Fatalf("the archive wrote the instance rows\n%s\nwant several, with their SOP Class UIDs, each under its series", before)
		}
		stale := []string{"UPDATE instance_search SET instance_number = 777, sop_class_uid = '2.25.1'"}
		if postgres {
			testkit.PostgresExec(t, r.address, stale...)
		} else {
			sqliteExec(t, r.dbPath, stale...)
		}
		r.forgetCatalog()
		var writes atomic.Int64
		j, _ := r.run(r.config(&writes), tenant.RebuildReplace)
		if j.State != tenant.JobDone || j.Rebuild == nil || !j.Rebuild.Activated {
			t.Fatalf("the replace ended %+v", j)
		}
		if got := r.instanceRows(); got != before {
			t.Errorf("after the replace the instance rows are\n%s\nthe archive wrote\n%s", got, before)
		}
	})
}
