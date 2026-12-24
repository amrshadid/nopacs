// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The topics of a tenant's patients, studies and series (tenant.Topics), on
// the tables of each driver's migrations/tenant/0005_topics.sql: one row per
// name and catalog row, keyed by the row's integer id, its stable id (ref)
// kept beside it so an activation of a rebuilt catalog finds the row again
// (RelinkTopicsInTx).

// topicTable is one level's table of topics and the catalog table its rows
// hang from.
type topicTable struct {
	// table is the topics' table; idCol the column of the row's id, refCol
	// that of its stable id.
	table, idCol, refCol string
	// catalog is the catalog's table of the level.
	catalog string
}

// topicTables are the tables of topics by level.
var topicTables = map[string]topicTable{
	tenant.TopicPatient: {table: "patient_topics", idCol: "patient_id", refCol: "patient_ref", catalog: "patients"},
	tenant.TopicStudy:   {table: "study_topics", idCol: "study_id", refCol: "study_ref", catalog: "studies"},
	tenant.TopicSeries:  {table: "series_topics", idCol: "series_id", refCol: "series_ref", catalog: "series"},
}

// TopicTables returns the names of the tables of topics, a patient's, a
// study's and a series', in that order: the tables a delete hides with its
// rows (corrections_hide.go).
func TopicTables() []string {
	return []string{"patient_topics", "study_topics", "series_topics"}
}

// topicTarget is the catalog row a change or read of topics names.
type topicTarget struct {
	level string
	id    int64
	ref   string
	ids   tenant.CatalogIDs
}

// topicTargetIn reads the row p names, exactly as every lookup by label
// reads one, or NotFound; for a masked caller, also NotFound for a row
// archived as received (a series or study whose as_received is set, a
// patient none of whose studies is seen: sqlkit.Hidden's rule), so a masked
// key learns nothing of it.
func topicTargetIn(ctx context.Context, tx SendingTx, p label.Path, masked bool) (topicTarget, error) {
	t := topicTarget{level: tenant.TopicLevelOf(p)}
	fs, fe, fc := label.Fold(p.Patient), label.Fold(p.Study), label.Fold(p.Series)
	var found, received bool
	var err error
	switch t.level {
	case tenant.TopicSeries:
		found, err = tx.QueryRow(ctx, `SELECT id, patient_ref, study_ref, ref, as_received FROM series WHERE patient_folded = ?
			AND study_folded = ? AND folded = ? AND patient_label = ? AND study_label = ? AND label = ?`,
			[]any{fs, fe, fc, p.Patient, p.Study, p.Series}, &t.id, &t.ids.Patient, &t.ids.Study, &t.ids.Series, &received)
		t.ref = t.ids.Series
	case tenant.TopicStudy:
		found, err = tx.QueryRow(ctx, `SELECT id, patient_ref, ref, as_received FROM studies WHERE patient_folded = ? AND folded = ?
			AND patient_label = ? AND label = ?`, []any{fs, fe, p.Patient, p.Study}, &t.id, &t.ids.Patient, &t.ids.Study, &received)
		t.ref = t.ids.Study
	default:
		found, err = tx.QueryRow(ctx, `SELECT id, ref FROM patients WHERE folded = ? AND label = ?`, []any{fs, p.Patient}, &t.id,
			&t.ids.Patient)
		t.ref = t.ids.Patient
		if err == nil && found && masked {
			var seen bool
			seen, err = exists(ctx, tx, `SELECT 1 FROM studies AS xh WHERE xh.patient_id = ? AND NOT xh.as_received`, t.id)
			received = !seen
		}
	}
	if err != nil {
		return topicTarget{}, err
	}
	if !found || (masked && received) {
		return topicTarget{}, tenant.TopicRowNotFound(t.level)
	}
	return t, nil
}

// topicsIn returns the topics of a row, in order of name.
func topicsIn(ctx context.Context, tx SendingTx, t topicTarget) ([]tenant.Topic, error) {
	tt := topicTables[t.level]
	var out []tenant.Topic
	// #nosec G202 -- the table and column are constants of topicTables.
	err := tx.Query(ctx, `SELECT topic, added, added_by FROM `+tt.table+` WHERE `+tt.idCol+` = ? ORDER BY topic`, []any{t.id},
		func(r Row) error {
			var x tenant.Topic
			var added DBTime
			err := r.Scan(&x.Name, &added, &x.AddedBy)
			x.Added = added.T
			out = append(out, x)
			return err
		})
	return out, err
}

// ChangeTopics implements tenant.Topics: under the tenant's configuration
// lock, which every correction takes before it touches a row of the
// catalog, so a delete, a merge or an activation never runs between the
// read of the row and the write of its topics.
func (k Sending) ChangeTopics(ctx context.Context, c tenant.TopicChange, audit master.AuditEntry, guard tenant.Guard) (tenant.TopicChanged, error) {
	if err := c.Validate(); err != nil {
		return tenant.TopicChanged{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.TopicChanged{}, err
	}
	var out tenant.TopicChanged
	err := k.Host.Write(ctx, "the topics cannot be changed", func(tx SendingTx) error {
		out = tenant.TopicChanged{}
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		t, err := topicTargetIn(ctx, tx, c.Path, c.Masked)
		if err != nil {
			return err
		}
		if out, err = k.changeTopicsIn(ctx, tx, t, c); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, guard)
	})
	if err != nil {
		return tenant.TopicChanged{}, err
	}
	return out, nil
}

// changeTopicsIn adds and removes c's names on the row t, in the caller's
// transaction, which holds the configuration lock: the names it held are
// read, those to add that it lacks are added and those to remove that it
// holds removed, refused with nothing changed when the row would pass
// tenant.MaxTopicsPerRow, and a topics_changed event written when it changed
// any. A change of one row (ChangeTopics) and a step of a change by search
// (RunTopicsBatch) are both this, so they follow one rule.
func (k Sending) changeTopicsIn(ctx context.Context, tx SendingTx, t topicTarget, c tenant.TopicChange) (tenant.TopicChanged, error) {
	var out tenant.TopicChanged
	held, err := topicsIn(ctx, tx, t)
	if err != nil {
		return out, err
	}
	has := func(name string) bool {
		return slices.ContainsFunc(held, func(x tenant.Topic) bool { return x.Name == name })
	}
	for _, n := range c.Add {
		if !has(n) {
			out.Added = append(out.Added, n)
		}
	}
	for _, n := range c.Remove {
		if has(n) {
			out.Removed = append(out.Removed, n)
		}
	}
	slices.Sort(out.Added)
	slices.Sort(out.Removed)
	if after := len(held) + len(out.Added) - len(out.Removed); len(out.Added) > 0 && after > tenant.MaxTopicsPerRow {
		return tenant.TopicChanged{}, tenant.TopicsFull(t.level, after)
	}
	tt := topicTables[t.level]
	for _, n := range out.Added {
		// #nosec G202 -- the table and columns are constants of topicTables.
		if _, err := tx.Exec(ctx, `INSERT INTO `+tt.table+` (`+tt.idCol+`, topic, `+tt.refCol+`, added, added_by) VALUES (?, ?, ?, ?, ?)`,
			t.id, n, t.ref, k.D.Time(c.Now), c.By); err != nil {
			return tenant.TopicChanged{}, err
		}
	}
	for _, n := range out.Removed {
		// #nosec G202 -- as above.
		if _, err := tx.Exec(ctx, `DELETE FROM `+tt.table+` WHERE `+tt.idCol+` = ? AND topic = ?`, t.id, n); err != nil {
			return tenant.TopicChanged{}, err
		}
	}
	out.Row = tenant.TopicRow{Path: c.Path, IDs: t.ids}
	if out.Row.Topics, err = topicsIn(ctx, tx, t); err != nil {
		return tenant.TopicChanged{}, err
	}
	if len(out.Added) > 0 || len(out.Removed) > 0 {
		e, err := tenant.TopicsChangedEvent(out, c.Now)
		if err != nil {
			return tenant.TopicChanged{}, err
		}
		if err := tx.WriteEvents(ctx, e); err != nil {
			return tenant.TopicChanged{}, err
		}
	}
	return out, nil
}

// TopicsOf implements tenant.Topics.
func (k Sending) TopicsOf(ctx context.Context, p label.Path, masked bool) (tenant.TopicRow, error) {
	if err := tenant.ValidateTopicPath(p); err != nil {
		return tenant.TopicRow{}, err
	}
	var out tenant.TopicRow
	err := k.Host.Read(ctx, "the topics cannot be read", func(tx SendingTx) error {
		t, err := topicTargetIn(ctx, tx, p, masked)
		if err != nil {
			return err
		}
		out = tenant.TopicRow{Path: p, IDs: t.ids}
		out.Topics, err = topicsIn(ctx, tx, t)
		return err
	})
	return out, err
}

// topicNamesSQL returns the statement that counts, at one level, the rows
// holding each name after a given one, for a masked caller only the rows
// it may see (Hidden's rule), a page of names in order.
func topicNamesSQL(level string, masked bool) string {
	tt := topicTables[level]
	from, where := tt.table+` AS t`, `t.topic > ?`
	if masked {
		switch level {
		case tenant.TopicSeries:
			from += ` JOIN series AS s ON s.id = t.series_id`
			where += ` AND NOT s.as_received`
		case tenant.TopicStudy:
			from += ` JOIN studies AS s ON s.id = t.study_id`
			where += ` AND NOT s.as_received`
		default:
			where += ` AND EXISTS (SELECT 1 FROM studies AS xh WHERE xh.patient_id = t.patient_id AND NOT xh.as_received)`
		}
	}
	return `SELECT t.topic, count(*) FROM ` + from + ` WHERE ` + where + ` GROUP BY t.topic ORDER BY t.topic LIMIT ?`
}

// ListTopicNames implements tenant.Topics: each level's table read in order
// of its (topic, id) index, grouped by name.
func (k Sending) ListTopicNames(ctx context.Context, f tenant.TopicNameFilter, page master.Page) ([]tenant.TopicName, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	if err := tenant.ValidateTopicNameFilter(f); err != nil {
		return nil, "", err
	}
	// The cursor is bound to the filter, so a masked key's page does not
	// continue an unmasked list.
	binding := k.Host.Binding("level="+f.Level, "masked="+strconv.FormatBool(f.Masked))
	levels := tenant.TopicLevels
	if f.Level != "" {
		levels = []string{f.Level}
	}
	afterLevel, afterName := levels[0], ""
	if page.Cursor != "" {
		fields, err := DecodeCursor(page.Cursor, tenant.ListTopicNames, binding, 2)
		if err != nil {
			return nil, "", err
		}
		if !slices.Contains(levels, fields[0]) {
			return nil, "", errBadCursor()
		}
		afterLevel, afterName = fields[0], fields[1]
	}
	var out []tenant.TopicName
	err := k.Host.Read(ctx, "the topic names cannot be listed", func(tx SendingTx) error {
		out = nil
		for _, level := range levels[slices.Index(levels, afterLevel):] {
			after := ""
			if level == afterLevel {
				after = afterName
			}
			left := page.Limit + 1 - len(out)
			if left <= 0 {
				return nil
			}
			if err := tx.Query(ctx, topicNamesSQL(level, f.Masked), []any{after, left}, func(r Row) error {
				n := tenant.TopicName{Level: level}
				err := r.Scan(&n.Name, &n.Rows)
				out = append(out, n)
				return err
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(tenant.ListTopicNames, binding, last.Level, last.Name), nil
}

// hideTopicRows moves the topics of the rows of one level that where
// selects (a condition on the topics' table's id column, a constant of
// corrections_hide.go) into its hidden table under the correction id.
func (k Sending) hideTopicRows(ctx context.Context, tx SendingTx, id, level, where string, args ...any) error {
	_, err := k.hideRows(ctx, tx, id, topicTables[level].table, where, args...)
	return err
}

// mergeTopicsIn gives the patient a merge keeps every topic of the patient
// it absorbs that it does not hold (a merge keeps both patients' names,
// which may pass tenant.MaxTopicsPerRow), and keeps the absorbed patient's
// own rows under the merge's id, so an undo gives them back to the patient
// it makes again (undoMergeTopicsIn). The patient kept gets topics_changed
// events at now for the names it gained, in the merge's transaction, so a
// platform that mirrors topics from the feed holds what the catalog does;
// the absorbed patient leaves the catalog, which the merge's own event says.
func (k Sending) mergeTopicsIn(ctx context.Context, tx SendingTx, id string, from int64, to moveDest, now time.Time) error {
	gained, err := topicNamesWhere(ctx, tx, `SELECT topic FROM patient_topics WHERE patient_id = ? AND topic NOT IN
		(SELECT topic FROM patient_topics WHERE patient_id = ?) ORDER BY topic`, from, to.id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO patient_topics (patient_id, topic, patient_ref, added, added_by)
		SELECT ?, topic, ?, added, added_by FROM patient_topics WHERE patient_id = ? ON CONFLICT DO NOTHING`, to.id, to.ref, from); err != nil {
		return err
	}
	if err := k.hideTopicRows(ctx, tx, id, tenant.TopicPatient, `patient_id = ?`, from); err != nil {
		return err
	}
	return writeTopicsAdded(ctx, tx, tenant.TopicRow{Path: label.Path{Patient: to.label}, IDs: tenant.CatalogIDs{Patient: to.ref}}, gained, now)
}

// undoMergeTopicsIn gives the patient an undone merge made again the topics
// the merge kept of it, with topics_changed events at now for the names it
// gets back. The patient the merge kept keeps the names it was given: a
// person may have relied on them since, and removing them is a change of
// its own.
func undoMergeTopicsIn(ctx context.Context, tx SendingTx, id string, to moveDest, now time.Time) error {
	back, err := topicNamesWhere(ctx, tx, `SELECT topic FROM hidden_patient_topics WHERE correction_id = ? AND topic NOT IN
		(SELECT topic FROM patient_topics WHERE patient_id = ?) ORDER BY topic`, id, to.id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO patient_topics (patient_id, topic, patient_ref, added, added_by)
		SELECT ?, topic, ?, added, added_by FROM hidden_patient_topics WHERE correction_id = ? ON CONFLICT DO NOTHING`,
		to.id, to.ref, id); err != nil {
		return err
	}
	if err := dropTopicsKeptBy(ctx, tx, id); err != nil {
		return err
	}
	return writeTopicsAdded(ctx, tx, tenant.TopicRow{Path: label.Path{Patient: to.label}, IDs: tenant.CatalogIDs{Patient: to.ref}}, back, now)
}

// topicNamesWhere returns the names a statement selects, one column of
// topic names, in its order and each once.
func topicNamesWhere(ctx context.Context, tx SendingTx, query string, args ...any) ([]string, error) {
	var out []string
	err := tx.Query(ctx, query, args, func(r Row) error {
		var n string
		if err := r.Scan(&n); err != nil {
			return err
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
		return nil
	})
	return out, err
}

// writeTopicsAdded writes the topics_changed events of names added to row
// at now, in the caller's transaction: one event per tenant.MaxTopicsPerChange
// names, the most an event names, and none for no name.
func writeTopicsAdded(ctx context.Context, tx SendingTx, row tenant.TopicRow, added []string, now time.Time) error {
	var events []tenant.EventRecord
	for chunk := range slices.Chunk(added, tenant.MaxTopicsPerChange) {
		e, err := tenant.TopicsChangedEvent(tenant.TopicChanged{Row: row, Added: chunk}, now)
		if err != nil {
			return err
		}
		events = append(events, e)
	}
	if len(events) == 0 {
		return nil
	}
	return tx.WriteEvents(ctx, events...)
}

// CarryTransferTopics implements tenant.TransferTargets: under the
// configuration lock, as a change of topics is made, so a correction never
// runs between the read of a row and the write of its topics.
func (k Sending) CarryTransferTopics(ctx context.Context, rows []tenant.TransferTopics, by string, now time.Time) ([]label.Path, error) {
	if err := tenant.ValidateTransferTopics(rows, by); err != nil {
		return nil, err
	}
	if err := master.ValidateTime("time", now); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	var missing []label.Path
	err := k.Host.Write(ctx, "the transferred topics cannot be recorded", func(tx SendingTx) error {
		missing = missing[:0]
		if err := tx.LockConfig(ctx); err != nil {
			return err
		}
		for _, r := range rows {
			if len(r.Names) == 0 {
				continue
			}
			t, err := topicTargetIn(ctx, tx, r.Path, false)
			if fault.KindOf(err) == fault.NotFound {
				missing = append(missing, r.Path)
				continue
			}
			if err != nil {
				return err
			}
			held, err := topicsIn(ctx, tx, t)
			if err != nil {
				return err
			}
			var added []string
			for _, n := range r.Names {
				if !slices.Contains(added, n) && !slices.ContainsFunc(held, func(x tenant.Topic) bool { return x.Name == n }) {
					added = append(added, n)
				}
			}
			slices.Sort(added)
			tt := topicTables[t.level]
			for _, n := range added {
				// #nosec G202 -- the table and columns are constants of topicTables.
				if _, err := tx.Exec(ctx, `INSERT INTO `+tt.table+` (`+tt.idCol+`, topic, `+tt.refCol+`, added, added_by) VALUES (?, ?, ?, ?, ?)`,
					t.id, n, t.ref, k.D.Time(now), by); err != nil {
					return err
				}
			}
			if err := writeTopicsAdded(ctx, tx, tenant.TopicRow{Path: r.Path, IDs: t.ids}, added, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return missing, nil
}

// dropTopicsKeptBy drops the hidden topics a correction kept: a delete's
// once purged, a merge's once undone or purged.
func dropTopicsKeptBy(ctx context.Context, tx SendingTx, id string) error {
	for _, t := range TopicTables() {
		// #nosec G202 -- t is a constant of TopicTables.
		if _, err := tx.Exec(ctx, `DELETE FROM hidden_`+t+` WHERE correction_id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// RelinkTopicsInTx points each topic of a row at the catalog's row that
// bears the row's stable id, in an activation's transaction once the shadow
// is the catalog in use: an activation keeps the integer id of a row both
// catalogs hold (copyShadow), so this moves only the topics of a row a
// restore or an import rebuilt under a new id, and drops those of a row the
// new catalog does not hold under the same stable id. A row read from
// metadata written before stable ids existed is given a new one by the
// rebuild, so its topics are dropped too: a topic is never moved onto a row
// only by its integer id, which a rebuild may give to another row. The ids moved are first written negative, then
// turned back, so no row passes through an id another still holds.
func RelinkTopicsInTx(ctx context.Context, tx SendingTx) error {
	for _, level := range tenant.TopicLevels {
		tt := topicTables[level]
		stale := `NOT EXISTS (SELECT 1 FROM ` + tt.catalog + ` AS c WHERE c.id = ` + tt.table + `.` + tt.idCol + ` AND c.ref = ` +
			tt.table + `.` + tt.refCol + `)`
		byRef := `(SELECT c.id FROM ` + tt.catalog + ` AS c WHERE c.ref = ` + tt.table + `.` + tt.refCol + `)`
		for _, q := range []string{
			`UPDATE ` + tt.table + ` SET ` + tt.idCol + ` = -` + byRef + ` WHERE ` + tt.idCol + ` > 0 AND ` + stale +
				` AND EXISTS ` + byRef,
			`DELETE FROM ` + tt.table + ` WHERE ` + tt.idCol + ` > 0 AND ` + stale,
			`UPDATE ` + tt.table + ` SET ` + tt.idCol + ` = -` + tt.idCol + ` WHERE ` + tt.idCol + ` < 0`,
		} {
			// #nosec G202 -- the tables and columns are constants of topicTables.
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
	}
	return nil
}
