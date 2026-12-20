// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The cursor names of the lists of dataset snapshots.
const (
	// ListDatasets is the snapshots' list name, the first field of its cursors.
	ListDatasets = "tenant-datasets"
	// ListDatasetMembers is the members' list name.
	ListDatasetMembers = "tenant-dataset-members"
)

// datasetBatch is how many UIDs one lookup names and how many members one
// correction of revisions names.
const datasetBatch = 500

// Datasets is tenant.Datasets on a SQL database. A snapshot's members are
// found by the search's own compiled condition (SearchReader.compiled) and
// written by one INSERT ... SELECT, in a transaction every statement of which
// sees one state of the catalog: SQLite's one writer, or Postgres at
// REPEATABLE READ (Freeze). Nothing is read before that transaction but a
// count, which only refuses.
type Datasets[T any] struct {
	// Search is the tenant's search, which compiles the condition.
	Search SearchReader[T]
	// Sending runs the transactions.
	Sending Sending
	// Freeze are the statements a transaction begins with so that all its
	// statements read one state of the catalog and no other snapshot is made
	// beside it; none where one writer runs at a time.
	Freeze []string
	// InTexts returns the condition that column is one of the texts of the one
	// parameter whose placeholder is p, and Texts a list of texts as that
	// parameter takes it.
	InTexts func(column, p string) string
	Texts   func([]string) (any, error)
	// Step, when a test sets it, runs inside the transaction between its
	// statements, named for what was just done.
	Step func(done string)
}

// txRunner runs the catalog's statements in a transaction, so a search
// compiled and a UID looked up there read what the transaction reads.
type txRunner struct {
	CatalogRunner
	tx SendingTx
}

// Rows implements CatalogRunner.
func (r txRunner) Rows(ctx context.Context, _ string, q CatalogRead, scan func(Row) error) error {
	return r.tx.Query(ctx, q.SQL, q.Args, scan)
}

// step runs the test's step.
func (s Datasets[T]) step(done string) {
	if s.Step != nil {
		s.Step(done)
	}
}

// datasetSource is the FROM and WHERE of the instances a snapshot is made of,
// over instances AS i joined to its series AS s, with its parameters.
type datasetSource struct {
	text string
	args []any
}

// source compiles what d names into a condition on the instances, reading
// the search's registry and the UIDs' rows through run; now is what a
// relative date of the search counts from.
func (s Datasets[T]) source(ctx context.Context, run CatalogRunner, d tenant.NewDataset, now time.Time) (datasetSource, error) {
	var out datasetSource
	param := func(v any) string {
		out.args = append(out.args, v)
		return s.Search.Dialect.Placeholder(len(out.args))
	}
	// Each picks SOP Instance UIDs (uids) or is a condition on i itself (cond):
	// one source is a condition, several are the union of what each picks.
	type pick struct{ cond, uids string }
	var picks []pick
	ofSeries := func(in string) pick {
		return pick{cond: `i.series_id IN (` + in + `)`, uids: `SELECT xi.sop_instance_uid FROM instances AS xi WHERE xi.series_id IN (` + in + `)`}
	}
	if d.Level != "" {
		// The search comes first: its text numbers its parameters from 1.
		r := s.Search
		r.Run = run
		sq, _, err := r.compiled(ctx, tenant.SearchQuery{Level: d.Level, Condition: d.Condition, Hide: d.Masked, Now: now})
		if err != nil {
			return out, err
		}
		out.args = append(out.args, sq.Args...)
		t, _ := search.Registry().Table(d.Level)
		from := ` FROM ` + sq.From + ` WHERE ` + sq.Where
		switch d.Level {
		case query.LevelInstance:
			in := `SELECT ` + sq.Alias + `.sop_instance_uid` + from
			picks = append(picks, pick{cond: `i.sop_instance_uid IN (` + in + `)`, uids: in})
		case query.LevelSeries:
			picks = append(picks, ofSeries(`SELECT `+sq.Alias+`.`+t.Key+from))
		case query.LevelStudy:
			picks = append(picks, ofSeries(`SELECT xs.id FROM series AS xs WHERE xs.study_id IN (SELECT `+sq.Alias+`.`+t.Key+from+`)`))
		default:
			picks = append(picks, ofSeries(`SELECT xs.id FROM series AS xs JOIN studies AS xt ON xt.id = xs.study_id WHERE xt.patient_id IN (SELECT `+
				sq.Alias+`.`+t.Key+from+`)`))
		}
	}
	if len(d.UIDs) > 0 {
		found, err := s.lookUIDs(ctx, run, d)
		if err != nil {
			return out, err
		}
		ids := func(column string, of []int64) (string, error) {
			list, err := s.Search.SQL.IDs(of)
			if err != nil {
				return "", err
			}
			return s.Search.SQL.InIDs(column, param(list)), nil
		}
		if len(found.studies) > 0 {
			in, err := ids("xs.study_id", found.studies)
			if err != nil {
				return out, err
			}
			picks = append(picks, ofSeries(`SELECT xs.id FROM series AS xs WHERE `+in))
		}
		if len(found.series) > 0 {
			in, err := ids("xs.id", found.series)
			if err != nil {
				return out, err
			}
			picks = append(picks, ofSeries(`SELECT xs.id FROM series AS xs WHERE `+in))
		}
		if len(found.instances) > 0 {
			list, err := s.Texts(found.instances)
			if err != nil {
				return out, err
			}
			in := s.InTexts("xi.sop_instance_uid", param(list))
			uids := `SELECT xi.sop_instance_uid FROM instances AS xi WHERE ` + in
			picks = append(picks, pick{cond: `i.sop_instance_uid IN (` + uids + `)`, uids: uids})
		}
	}
	where := picks[0].cond
	if len(picks) > 1 {
		parts := make([]string, len(picks))
		for i, p := range picks {
			parts[i] = p.uids
		}
		where = `i.sop_instance_uid IN (` + strings.Join(parts, ` UNION `) + `)`
	}
	if d.Masked {
		where = `(` + where + `) AND ` + datasetSeen
	}
	out.text = ` FROM instances AS i JOIN series AS s ON s.id = i.series_id LEFT JOIN profile_versions AS pv ON pv.id = i.profile_version_id WHERE ` + where
	return out, nil
}

// datasetSeen is the condition, over instances AS i and its series AS s, that
// a masked key reads the instance: a profile version de-identified it, and
// its series holds none archived as received (the rule of Hidden).
const datasetSeen = `i.profile_version_id IS NOT NULL AND NOT s.as_received`

// uidRows are the rows UIDs name.
type uidRows struct {
	studies, series []int64
	instances       []string
}

// lookUIDs finds what each UID of d names, at every level, or answers
// NotFound saying how many name nothing. For a masked key a row archived as
// received is not found, as one the tenant lacks is.
func (s Datasets[T]) lookUIDs(ctx context.Context, run CatalogRunner, d tenant.NewDataset) (uidRows, error) {
	var out uidRows
	found := make(map[string]bool, len(d.UIDs))
	studies, series := ``, ``
	instances := `SELECT i.sop_instance_uid FROM instances AS i WHERE `
	if d.Masked {
		studies, series = ` AND NOT as_received`, ` AND NOT as_received`
		instances = `SELECT i.sop_instance_uid FROM instances AS i JOIN series AS s ON s.id = i.series_id WHERE ` + datasetSeen + ` AND `
	}
	p := s.Search.Dialect.Placeholder(1)
	for start := 0; start < len(d.UIDs); start += datasetBatch {
		list, err := s.Texts(d.UIDs[start:min(start+datasetBatch, len(d.UIDs))])
		if err != nil {
			return out, err
		}
		const message = "the UIDs of the dataset snapshot cannot be looked up"
		rowsOf := func(text string, ids *[]int64) error {
			return run.Rows(ctx, message, CatalogRead{SQL: text, Args: []any{list}}, func(r Row) error {
				var id int64
				var uid string
				err := r.Scan(&id, &uid)
				if !found[uid+"/"+strconv.FormatInt(id, 10)] {
					found[uid+"/"+strconv.FormatInt(id, 10)] = true
					*ids = append(*ids, id)
				}
				found[uid] = true
				return err
			})
		}
		if err := rowsOf(`SELECT id, study_uid FROM studies WHERE `+s.InTexts("study_uid", p)+studies, &out.studies); err != nil {
			return out, err
		}
		if err := rowsOf(`SELECT id, series_uid FROM series WHERE `+s.InTexts("series_uid", p)+series, &out.series); err != nil {
			return out, err
		}
		err = run.Rows(ctx, message, CatalogRead{SQL: instances + s.InTexts("i.sop_instance_uid", p), Args: []any{list}}, func(r Row) error {
			var uid string
			err := r.Scan(&uid)
			if !found["i/"+uid] {
				found["i/"+uid] = true
				out.instances = append(out.instances, uid)
			}
			found[uid] = true
			return err
		})
		if err != nil {
			return out, err
		}
	}
	missing, first, asked := 0, 0, map[string]bool{}
	for i, u := range d.UIDs {
		if asked[u] {
			continue
		}
		asked[u] = true
		if !found[u] {
			if missing++; first == 0 {
				first = i + 1
			}
		}
	}
	if missing > 0 {
		return out, tenant.DatasetUIDsMissing(missing, len(asked), first)
	}
	return out, nil
}

// insertMembers is the statement that writes the members of the snapshot id,
// numbered in byte order of their SOP Instance UIDs, each with revision 1:
// the revision is in the storage key of a row that has one, which addUp
// reads.
func (s Datasets[T]) insertMembers(id string, src datasetSource) (string, []any) {
	p, args := s.Search.Dialect.Placeholder(1), append([]any{id}, src.args...)
	if p != "?" {
		// Numbered parameters keep the numbers the source gave its own; the id
		// takes the next.
		args = append(append([]any(nil), src.args...), id)
		p = s.Search.Dialect.Placeholder(len(args))
	}
	return `INSERT INTO dataset_members (dataset_id, ord, sop_instance_uid, series_uid, study_uid, patient_ref, revision, sha256, size, profile_name, profile_version)
		SELECT ` + p + `, row_number() OVER (ORDER BY i.sop_instance_uid) - 1, i.sop_instance_uid, s.series_uid, s.study_uid, s.patient_ref, 1,
		coalesce(i.archived_sha256, i.sha256), i.byte_length, coalesce(pv.name, ''), coalesce(pv.version, 0)` + src.text, args
}

// CreateDataset implements tenant.Datasets.
func (s Datasets[T]) CreateDataset(ctx context.Context, d tenant.NewDataset, audit master.AuditEntry) (tenant.Dataset, error) {
	if err := tenant.ValidateNewDataset(d); err != nil {
		return tenant.Dataset{}, err
	}
	if err := audit.Validate(); err != nil {
		return tenant.Dataset{}, err
	}
	// Counted first on its own, so a snapshot past the bound is refused before
	// it holds a writer. The transaction judges again what it wrote.
	src, err := s.source(ctx, s.Search.Run, d, d.Now())
	if err != nil {
		return tenant.Dataset{}, err
	}
	var n int64
	err = s.Search.Run.One(ctx, "the dataset snapshot", "the members of the dataset snapshot cannot be counted",
		CatalogRead{SQL: `SELECT count(*)` + src.text, Args: src.args}, func(r Row) error { return r.Scan(&n) }) // #nosec G202 -- the compiler's text and constants of this file; values are parameters.
	if err != nil {
		return tenant.Dataset{}, err
	}
	if n > d.MaxMembers {
		return tenant.Dataset{}, tenant.DatasetTooLarge(n, d.MaxMembers)
	}
	if n == 0 {
		return tenant.Dataset{}, tenant.DatasetEmpty()
	}
	var out tenant.Dataset
	err = s.Sending.Host.Write(ctx, "the dataset snapshot cannot be stored", func(tx SendingTx) error {
		for _, q := range s.Freeze {
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		// The first read, which fixes what every later statement reads.
		var held int64
		if _, err := tx.QueryRow(ctx, `SELECT count(*) FROM datasets`, nil, &held); err != nil {
			return err
		}
		moment := d.Now().UTC().Truncate(time.Microsecond)
		if err := master.ValidateTime("dataset moment", moment); err != nil {
			return err
		}
		if taken, err := exists(ctx, tx, `SELECT 1 FROM datasets WHERE id = ?`, d.ID); err != nil {
			return err
		} else if taken {
			return tenant.DatasetTaken()
		}
		if held >= d.MaxDatasets {
			return tenant.DatasetsFull(d.MaxDatasets)
		}
		src, err := s.source(ctx, txRunner{CatalogRunner: s.Search.Run, tx: tx}, d, moment)
		if err != nil {
			return err
		}
		s.step("named")
		text, args := s.insertMembers(d.ID, src)
		n, err := tx.Exec(ctx, text, args...)
		if err != nil {
			return err
		}
		if n > d.MaxMembers {
			return tenant.DatasetTooLarge(n, d.MaxMembers)
		}
		if n == 0 {
			return tenant.DatasetEmpty()
		}
		s.step("written")
		out = tenant.Dataset{ID: d.ID, By: d.By, Masked: d.Masked, Description: d.Description, Created: moment, Members: n}
		if err := s.addUp(ctx, tx, &out); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO datasets (`+datasetColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, out.ID, s.Sending.D.Time(out.Created),
			out.By, s.Sending.D.Bool(out.Masked), out.Description, out.Members, out.Bytes, out.Digest[:]); err != nil {
			return err
		}
		return tx.Audited(ctx, tenant.DatasetEntry(audit, out.Members), nil)
	})
	if err != nil {
		return tenant.Dataset{}, err
	}
	return out, nil
}

// addUp reads the members just written with the storage key of each, sets the
// revision a key names, and gives out the sum of their sizes and the digest
// of their lines.
func (s Datasets[T]) addUp(ctx context.Context, tx SendingTx, out *tenant.Dataset) error {
	h := sha256.New()
	var read int64
	revised := map[int][]int64{}
	out.Bytes = 0
	err := tx.Query(ctx, `SELECT `+datasetMemberColumns+`, i.storage_key FROM dataset_members AS m JOIN instances AS i ON i.sop_instance_uid = m.sop_instance_uid
		WHERE m.dataset_id = ? ORDER BY m.ord`, []any{out.ID}, func(r Row) error {
		var key string
		m, err := scanDatasetMember(r, &key)
		if err != nil {
			return err
		}
		if rev := tenant.RevisionOfKey(key); rev != m.Revision {
			m.Revision = rev
			revised[rev] = append(revised[rev], int64(m.Ord))
		}
		read++
		out.Bytes += m.Size
		h.Write([]byte(m.Line()))
		return nil
	})
	if err != nil {
		return err
	}
	if read != out.Members {
		return tenant.Precondition("the catalog changed while the dataset snapshot was made; make it again")
	}
	copy(out.Digest[:], h.Sum(nil))
	for rev, ords := range revised {
		for start := 0; start < len(ords); start += datasetBatch {
			part := ords[start:min(start+datasetBatch, len(ords))]
			args := []any{rev, out.ID}
			for _, o := range part {
				args = append(args, o)
			}
			// #nosec G202 -- the statement is a constant and marks only placeholders; values are parameters.
			if _, err := tx.Exec(ctx, `UPDATE dataset_members SET revision = ? WHERE dataset_id = ? AND ord IN (`+marks(len(part))+`)`, args...); err != nil {
				return err
			}
		}
	}
	return nil
}

// datasetColumns are the columns scanDataset reads, in its order.
const datasetColumns = `id, created, created_by, masked, description, members, bytes, digest`

// scanDataset reads one row of datasetColumns.
func scanDataset(r Row) (tenant.Dataset, error) {
	var d tenant.Dataset
	var created DBTime
	var digest []byte
	err := r.Scan(&d.ID, &created, &d.By, &d.Masked, &d.Description, &d.Members, &d.Bytes, &digest)
	d.Created, d.Digest = created.T, ToSHA256(digest)
	return d, err
}

// datasetMemberColumns are the columns scanDatasetMember reads of
// dataset_members AS m, in its order.
const datasetMemberColumns = `m.ord, m.sop_instance_uid, m.series_uid, m.study_uid, m.patient_ref, m.revision, m.sha256, m.size, m.profile_name, m.profile_version`

// scanDatasetMember reads one row of datasetMemberColumns and what follows
// them into more.
func scanDatasetMember(r Row, more ...any) (tenant.DatasetMember, error) {
	var m tenant.DatasetMember
	var sum []byte
	err := r.Scan(append([]any{&m.Ord, &m.SOPInstanceUID, &m.SeriesUID, &m.StudyUID, &m.PatientID, &m.Revision, &sum, &m.Size, &m.Profile.Name,
		&m.Profile.Version}, more...)...)
	m.SHA256 = ToSHA256(sum)
	return m, err
}

// Dataset implements tenant.Datasets.
func (s Datasets[T]) Dataset(ctx context.Context, id string) (tenant.Dataset, error) {
	if err := tenant.ValidateDatasetID(id); err != nil {
		return tenant.Dataset{}, err
	}
	var out tenant.Dataset
	err := s.Sending.Host.Read(ctx, "the dataset snapshot cannot be read", func(tx SendingTx) error {
		found := false
		err := tx.Query(ctx, `SELECT `+datasetColumns+` FROM datasets WHERE id = ?`, []any{id}, func(r Row) error {
			var err error
			found = true
			out, err = scanDataset(r)
			return err
		})
		if err == nil && !found {
			err = tenant.DatasetNotFound()
		}
		return err
	})
	return out, err
}

// ListDatasets implements tenant.Datasets: newest first by its moment, then
// by id, resumed by a keyset condition on both.
func (s Datasets[T]) ListDatasets(ctx context.Context, page master.Page) ([]tenant.Dataset, string, error) {
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	k := s.Sending
	binding := k.Host.Binding()
	where, args := ``, []any{}
	if page.Cursor != "" {
		fields, err := DecodeCursor(page.Cursor, ListDatasets, binding, 2)
		if err != nil {
			return nil, "", err
		}
		micros, err := DecodeCursorInt(fields[0])
		if err != nil {
			return nil, "", err
		}
		at := k.D.Time(time.UnixMicro(micros).UTC())
		where, args = ` WHERE created < ? OR (created = ? AND id < ?)`, []any{at, at, fields[1]}
	}
	var out []tenant.Dataset
	err := k.Host.Read(ctx, "the dataset snapshots cannot be listed", func(tx SendingTx) error {
		out = nil
		// #nosec G202 -- the columns and where are constants of this file; values are parameters.
		return tx.Query(ctx, `SELECT `+datasetColumns+` FROM datasets`+where+` ORDER BY created DESC, id DESC LIMIT ?`, append(args, page.Limit+1), func(r Row) error {
			d, err := scanDataset(r)
			out = append(out, d)
			return err
		})
	})
	if err != nil {
		return nil, "", err
	}
	out, last, more := Cut(out, page.Limit)
	if !more {
		return out, "", nil
	}
	return out, EncodeCursor(ListDatasets, binding, strconv.FormatInt(last.Created.UnixMicro(), 10), last.ID), nil
}

// datasetNow joins a snapshot's members (AS m) to what the catalog holds of
// each now: one lookup of a unique key a table.
const datasetNow = ` FROM dataset_members AS m LEFT JOIN instances AS i ON i.sop_instance_uid = m.sop_instance_uid
	LEFT JOIN series AS s ON s.id = i.series_id LEFT JOIN studies AS st ON st.id = s.study_id
	LEFT JOIN instance_damage AS dm ON dm.sop_instance_uid = i.sop_instance_uid`

// ListDatasetMembers implements tenant.Datasets: a range of the members'
// primary key and, for a member the catalog no longer serves as the snapshot
// has it, what ResolveInstances says of it, in one read.
func (s Datasets[T]) ListDatasetMembers(ctx context.Context, id string, masked bool, page master.Page) ([]tenant.DatasetMemberNow, string, error) {
	if err := tenant.ValidateDatasetID(id); err != nil {
		return nil, "", err
	}
	if err := page.Validate(); err != nil {
		return nil, "", err
	}
	k := s.Sending
	binding := k.Host.Binding(id, strconv.FormatBool(masked))
	after := int64(-1)
	resume := ""
	if page.Cursor != "" {
		fields, err := DecodeCursor(page.Cursor, ListDatasetMembers, binding, 1)
		if err != nil {
			return nil, "", err
		}
		if masked {
			// A cursor is read by who holds it, and a place counts the members
			// a masked key is not told of: its cursor names the last member it
			// was answered.
			resume = fields[0]
		} else if after, err = DecodeCursorInt(fields[0]); err != nil {
			return nil, "", err
		}
	}
	seen := ``
	if masked {
		seen = ` AND ` + datasetSeen
	}
	var out []tenant.DatasetMemberNow
	err := k.Host.Read(ctx, "the members of the dataset snapshot cannot be read", func(tx SendingTx) error {
		out = nil
		if found, err := exists(ctx, tx, `SELECT 1 FROM datasets WHERE id = ?`, id); err != nil {
			return err
		} else if !found {
			return tenant.DatasetNotFound()
		}
		if resume != "" {
			var err error
			if after, err = placeOfMember(ctx, tx, id, resume); err != nil {
				return err
			}
		}
		// #nosec G202 -- the columns, the joins and seen are constants of this file; values are parameters.
		err := tx.Query(ctx, `SELECT `+datasetMemberColumns+`, i.storage_key, coalesce(i.byte_offset, 0), coalesce(i.byte_length, 0),
			coalesce(i.archived_sha256, i.sha256), coalesce(s.storage, ''), coalesce(s.patient_label, ''), coalesce(s.study_label, ''), coalesce(s.label, ''),
			coalesce(s.series_uid, ''), coalesce(s.study_uid, ''), coalesce(s.patient_ref, ''), coalesce(st.as_received, TRUE), coalesce(dm.finding_id, '')`+datasetNow+`
			WHERE m.dataset_id = ? AND m.ord > ?`+seen+` ORDER BY m.ord LIMIT ?`, []any{id, after, page.Limit + 1}, func(r Row) error {
			m, err := scanMemberNow(r)
			out = append(out, m)
			return err
		})
		if err != nil {
			return err
		}
		for i := range out {
			if out[i].State == tenant.DatasetCurrent {
				continue
			}
			// The correction that replaced or deleted it.
			got, err := resolveOne(ctx, tx, tenant.InstanceRef{UID: out[i].SOPInstanceUID, Revision: out[i].Revision})
			if err != nil {
				return err
			}
			out[i].Correction = got.Correction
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
	if masked {
		return out, EncodeCursor(ListDatasetMembers, binding, last.SOPInstanceUID), nil
	}
	return out, EncodeCursor(ListDatasetMembers, binding, strconv.Itoa(last.Ord)), nil
}

// placeOfMember returns the place of the last member of the snapshot id whose
// SOP Instance UID is not after uid, -1 for none. The members are numbered
// from 0 with none missing in byte order of those UIDs, so it is found by
// halving the places, a lookup of the primary key each.
func placeOfMember(ctx context.Context, tx SendingTx, id, uid string) (int64, error) {
	var low, high int64
	if _, err := tx.QueryRow(ctx, `SELECT members FROM datasets WHERE id = ?`, []any{id}, &high); err != nil {
		return 0, err
	}
	for low < high {
		at, held := low+(high-low)/2, ""
		if _, err := tx.QueryRow(ctx, `SELECT sop_instance_uid FROM dataset_members WHERE dataset_id = ? AND ord = ?`, []any{id, at}, &held); err != nil {
			return 0, err
		}
		if held <= uid {
			low = at + 1
		} else {
			high = at
		}
	}
	return low - 1, nil
}

// scanMemberNow reads a member with the catalog's columns of the statement of
// ListDatasetMembers and judges what became of it: current only while the
// tenant serves the same revision with the same bytes.
func scanMemberNow(r Row) (tenant.DatasetMemberNow, error) {
	var out tenant.DatasetMemberNow
	var key sql.NullString
	var in tenant.SeriesInstance
	var sum []byte
	var finding string
	var p label.Path
	m, err := scanDatasetMember(r, &key, &in.Offset, &in.Length, &sum, &in.Storage, &p.Patient, &p.Study, &p.Series, &out.NowSeriesUID,
		&out.NowStudyUID, &out.NowPatientID, &out.StudyAsReceived, &finding)
	out.DatasetMember = m
	if err != nil {
		return out, err
	}
	if !key.Valid {
		out.State = tenant.DatasetWithdrawn
		return out, nil
	}
	out.CurrentRevision, out.Path = tenant.RevisionOfKey(key.String), p
	in.SOPInstanceUID, in.ArchivedSHA256, in.Size, in.Damaged = m.SOPInstanceUID, ToSHA256(sum), in.Length, finding != ""
	if in.Key, err = tenant.InstanceKey(p, m.SOPInstanceUID, key.String); err != nil {
		return out, err
	}
	out.Instance = in
	out.State = tenant.DatasetSuperseded
	if out.CurrentRevision == m.Revision && in.ArchivedSHA256 == m.SHA256 {
		out.State = tenant.DatasetCurrent
	}
	return out, nil
}

// DatasetWithheld implements tenant.Datasets.
func (s Datasets[T]) DatasetWithheld(ctx context.Context, id string) (bool, error) {
	if err := tenant.ValidateDatasetID(id); err != nil {
		return true, err
	}
	var out bool
	err := s.Sending.Host.Read(ctx, "the dataset snapshot cannot be judged", func(tx SendingTx) error {
		var err error
		out, err = exists(ctx, tx, `SELECT 1`+datasetNow+` WHERE m.dataset_id = ? AND (i.sop_instance_uid IS NULL OR NOT (`+datasetSeen+`) OR st.as_received
			OR coalesce(i.archived_sha256, i.sha256) <> m.sha256 OR s.series_uid <> m.series_uid OR s.study_uid <> m.study_uid
			OR s.patient_ref <> m.patient_ref) LIMIT 1`, id)
		return err
	})
	return out || err != nil, err
}

// DeleteDataset implements tenant.Datasets.
func (s Datasets[T]) DeleteDataset(ctx context.Context, id string, audit master.AuditEntry) error {
	if err := tenant.ValidateDatasetID(id); err != nil {
		return err
	}
	if err := audit.Validate(); err != nil {
		return err
	}
	return s.Sending.Host.Write(ctx, "the dataset snapshot cannot be deleted", func(tx SendingTx) error {
		n, err := tx.Exec(ctx, `DELETE FROM datasets WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return tenant.DatasetNotFound()
		}
		if _, err := tx.Exec(ctx, `DELETE FROM dataset_members WHERE dataset_id = ?`, id); err != nil {
			return err
		}
		return tx.Audited(ctx, audit, nil)
	})
}
