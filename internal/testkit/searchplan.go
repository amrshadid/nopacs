// SPDX-License-Identifier: Apache-2.0

package testkit

import "github.com/amrshadid/nopacs/internal/query"

// SearchHasCase is a search whose "has" or "every" reaches a level above
// the rows it lists, with the catalog's own answer.
type SearchHasCase struct {
	// Cond is the condition, as query.Parse reads it.
	Cond string
	// Level is the level of the rows listed.
	Level query.Level
	// Want is a statement that reads the references of the rows the search
	// keeps through the catalog's tables, by the join a person would
	// write, in SQL both databases read.
	Want string
}

// seriesOfPatients is the join of each series with its study and patient
// the series cases read their answer through.
const seriesOfPatients = `SELECT c.ref FROM series c JOIN studies s ON s.id = c.study_id JOIN patients p ON p.id = s.patient_id WHERE `

// SearchHasCases are the searches of a catalog the drivers' fillCatalog
// writes (patients "pat-000001" on, five studies "stu-0" to "stu-4" each,
// six series a study) whose plan the drivers check and whose answer they
// compare with the catalog's: "has" and "every" of a patient and of a
// study from series, alone, with a condition of the series, in an "or",
// one inside the other, and of a patient from studies.
var SearchHasCases = []SearchHasCase{
	{`has patient (patient.label == "pat-000500")`, query.LevelSeries, seriesOfPatients + `p.label = 'pat-000500'`},
	{`has patient (patient.label prefix "pat-00050")`, query.LevelSeries, seriesOfPatients + `p.label LIKE 'pat-00050%'`},
	{`has patient (patient.label == "pat-000500") and Modality == "MR"`, query.LevelSeries, seriesOfPatients + `p.label = 'pat-000500' AND c.modality = 'MR'`},
	{`has patient (patient.label in ("pat-000007", "pat-000900")) or has study (study.label == "stu-1" and study.date >= 2024-01-01)`, query.LevelSeries,
		seriesOfPatients + `p.label IN ('pat-000007', 'pat-000900') OR (s.label = 'stu-1' AND s.study_date >= '20240101')`},
	{`every patient (patient.label prefix "pat-00090")`, query.LevelSeries, seriesOfPatients + `p.label LIKE 'pat-00090%'`},
	{`has study (study.label == "stu-1" and has patient (patient.label == "pat-000123"))`, query.LevelSeries,
		seriesOfPatients + `s.label = 'stu-1' AND p.label = 'pat-000123'`},
	{`has patient (patient.label == "pat-000500")`, query.LevelStudy,
		`SELECT s.ref FROM studies s JOIN patients p ON p.id = s.patient_id WHERE p.label = 'pat-000500'`},
}

// SearchInstanceCases are searches of the same catalog that reach the
// instance level (the instances' search rows SearchInstanceFill writes):
// "has" of a series, a study and a patient from instances, and "has" and
// "every" of instances from series and studies. SQLite, which does not
// hash, must find each row through an index. Postgres may rightly read the
// instance table, or the series, whole and hash it rather than probe it
// once for each of thousands of rows found; at this size its sampled
// statistics make that choice differently from one run to the next, so
// its plans of these are logged.
var SearchInstanceCases = []SearchHasCase{
	{`has patient (patient.label == "pat-000500")`, query.LevelInstance, instancesOfPatients + `p.label = 'pat-000500'`},
	{`has study (study.label == "stu-1" and has patient (patient.label == "pat-000123"))`, query.LevelInstance,
		instancesOfPatients + `s.label = 'stu-1' AND p.label = 'pat-000123'`},
	{`has series (series.series_uid == "2.25.2.500")`, query.LevelInstance, instancesOfPatients + `c.series_uid = '2.25.2.500'`},
	{`SOPClassUID == "` + SearchSR + `" and has patient (patient.label prefix "pat-00050")`, query.LevelInstance,
		instancesOfPatients + `i.sop_class_uid = '` + SearchSR + `' AND p.label LIKE 'pat-00050%'`},
	{`ImageType == "LOCALIZER" and has study (study.label == "stu-1" and study.date >= 2020-01-01)`, query.LevelInstance,
		instancesOfPatients + `s.label = 'stu-1' AND s.study_date >= '20200101' AND ` + localizer},
	{`Modality == "PT" and has instance (ImageType == "LOCALIZER")`, query.LevelSeries,
		seriesOfPatients + `c.modality = 'PT' AND c.id IN (SELECT i.series_id FROM instance_search i WHERE ` + localizer + `)`},
	{`study.label == "stu-1" and has instance (ImageType == "LOCALIZER" and InstanceNumber == 2)`, query.LevelStudy,
		`SELECT s.ref FROM studies s WHERE s.label = 'stu-1' AND s.id IN (SELECT c.study_id FROM series c JOIN instance_search i ON i.series_id = c.id
		 WHERE i.instance_number = 2 AND ` + localizer + `)`},
	{`Modality == "PT" and every instance (ImageType == "LOCALIZER")`, query.LevelSeries,
		seriesOfPatients + `c.modality = 'PT' AND c.id IN (SELECT series_id FROM instance_search) AND NOT EXISTS (SELECT 1 FROM instance_search i
		 WHERE i.series_id = c.id AND NOT ` + localizer + `)`},
}

// instancesOfPatients is the join of each instance's search row with its
// series, study and patient the instance cases read their answer through,
// by the SOP Instance UID an instance's answer is named by.
const instancesOfPatients = `SELECT i.sop_instance_uid FROM instance_search i JOIN series c ON c.id = i.series_id JOIN studies s ON s.id = c.study_id
	JOIN patients p ON p.id = s.patient_id WHERE `

// localizer is the condition that the instance under alias i holds the
// Image Type value LOCALIZER.
const localizer = `EXISTS (SELECT 1 FROM instance_search_image_type v WHERE v.instance_id = i.instance_id AND v.image_type = 'LOCALIZER')`

// SearchTopicFill attaches topics to the catalog of SearchHasCases, each at
// the time added (an expression of the database's type), in SQL both
// databases read: "plan-rare" on every 500th series, every 250th study and
// every 100th patient by id, a few rows an index finds; and "plan-common"
// on every second series and on every study and patient, so a name most
// rows hold sits beside it in the same index and a topic table is never
// small enough to be read whole.
func SearchTopicFill(added string) []string {
	return []string{
		`INSERT INTO series_topics (series_id, topic, series_ref, added, added_by)
		 SELECT id, 'plan-rare', ref, ` + added + `, 'K1234567890a' FROM series WHERE id % 500 = 0`,
		`INSERT INTO series_topics (series_id, topic, series_ref, added, added_by)
		 SELECT id, 'plan-common', ref, ` + added + `, 'K1234567890a' FROM series WHERE id % 2 = 0`,
		`INSERT INTO study_topics (study_id, topic, study_ref, added, added_by)
		 SELECT id, 'plan-rare', ref, ` + added + `, 'K1234567890a' FROM studies WHERE id % 250 = 0`,
		`INSERT INTO patient_topics (patient_id, topic, patient_ref, added, added_by)
		 SELECT id, 'plan-rare', ref, ` + added + `, 'K1234567890a' FROM patients WHERE id % 100 = 0`,
		`INSERT INTO study_topics (study_id, topic, study_ref, added, added_by)
		 SELECT id, 'plan-common', ref, ` + added + `, 'K1234567890a' FROM studies`,
		`INSERT INTO patient_topics (patient_id, topic, patient_ref, added, added_by)
		 SELECT id, 'plan-common', ref, ` + added + `, 'K1234567890a' FROM patients`,
	}
}

// SearchTopicCases are the searches by topic of that catalog whose plan the
// drivers check reads each topic table through its index of (topic, id),
// never whole, and whose answer they compare with the catalog's: each
// operator a topic serves, at each level, and "has" up and down the levels.
var SearchTopicCases = []SearchHasCase{
	{`topic == "plan-rare"`, query.LevelSeries, `SELECT ref FROM series WHERE id % 500 = 0`},
	{`topic = "Plan-Rare"`, query.LevelSeries, `SELECT ref FROM series WHERE id % 500 = 0`},
	{`topic in ("plan-rare", "plan-never")`, query.LevelSeries, `SELECT ref FROM series WHERE id % 500 = 0`},
	{`topic prefix "plan-ra"`, query.LevelSeries, `SELECT ref FROM series WHERE id % 500 = 0`},
	{`topic like "plan-r*e"`, query.LevelSeries, `SELECT ref FROM series WHERE id % 500 = 0`},
	{`topic == "plan-rare" and Modality == "MR"`, query.LevelSeries, `SELECT ref FROM series WHERE id % 500 = 0 AND modality = 'MR'`},
	{`topic == "plan-rare"`, query.LevelStudy, `SELECT ref FROM studies WHERE id % 250 = 0`},
	{`topic == "plan-rare"`, query.LevelPatient, `SELECT ref FROM patients WHERE id % 100 = 0`},
	{`has study (topic == "plan-rare")`, query.LevelSeries, `SELECT ref FROM series WHERE study_id % 250 = 0`},
	{`has patient (topic == "plan-rare")`, query.LevelStudy, `SELECT ref FROM studies WHERE patient_id % 100 = 0`},
	{`has series (topic == "plan-rare")`, query.LevelPatient,
		`SELECT p.ref FROM patients p WHERE EXISTS (SELECT 1 FROM series c JOIN studies s ON s.id = c.study_id WHERE s.patient_id = p.id AND c.id % 500 = 0)`},
	{`has series (topic == "plan-rare")`, query.LevelInstance, `SELECT sop_instance_uid FROM instances WHERE series_id % 500 = 0`},
}
