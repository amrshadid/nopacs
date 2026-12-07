// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// SearchMaskedPatients is how many patients the catalog of the masked
// search cases holds (the drivers' fillCatalog, five studies a patient and
// six series a study): 200 studies, 1,200 series.
const SearchMaskedPatients = 40

// SearchMaskedFixture marks some of that catalog archived as received, in
// SQL both databases read: the first series of every third study of the
// first 20 patients (so a study holds hidden and seen series, and a
// patient hidden and seen studies, while the other 20 hold none), and
// every series of pat-000002 (a patient with no study left to see); then
// each study holding such a series, as the catalog keeps it.
var SearchMaskedFixture = []string{
	`UPDATE series SET as_received = TRUE WHERE (id % 6 = 1 AND study_id % 3 = 0 AND study_id <= 100) OR study_id BETWEEN 6 AND 10`,
	`UPDATE studies SET as_received = EXISTS (SELECT 1 FROM series c WHERE c.study_id = studies.id AND c.as_received)`,
}

// SearchMaskedExtraAttribute is the statement that writes the tenant's
// extra search attribute the masked cases name: number 1, ContrastBolusAgent,
// text, ready, added at the time added, an expression of the database's
// type for the column (the drivers keep a time in different forms).
func SearchMaskedExtraAttribute(added string) string {
	return `INSERT INTO search_extra_attributes (attr_no, field, kind, state, added, added_by)
	 VALUES (1, 'ContrastBolusAgent', 'text', 'ready', ` + added + `, 'K1234567890a')`
}

// SearchMaskedExtraFixture writes that attribute's values, in SQL both
// databases read, after SearchMaskedFixture: "Hidden" for every series
// archived as received, and for the others "Seen" or "Other" by id, every
// fourth with none; and "Hidden" for every series not archived as received
// under number 3, which no attribute holds, so a search that read another
// number's rows would find them.
var SearchMaskedExtraFixture = []string{
	`INSERT INTO series_search_extra (series_id, attr_no, place, name_group, value, folded)
	 SELECT id, 1, 0, 0, 'Hidden', 'hidden' FROM series WHERE as_received`,
	`INSERT INTO series_search_extra (series_id, attr_no, place, name_group, value, folded)
	 SELECT id, 1, 0, 0, CASE WHEN id % 2 = 0 THEN 'Seen' ELSE 'Other' END, CASE WHEN id % 2 = 0 THEN 'seen' ELSE 'other' END
	 FROM series WHERE NOT as_received AND id % 4 <> 0`,
	`INSERT INTO series_search_extra (series_id, attr_no, place, name_group, value, folded)
	 SELECT id, 3, 0, 0, 'Hidden', 'hidden' FROM series WHERE NOT as_received`,
}

// SearchMaskedTopics is the statements that attach topics to that catalog,
// after SearchMaskedFixture, each at the time added, an expression of the
// database's type: "hidden-only" on every series and study archived as
// received and on the patient with no study left to see; "seen" on some
// rows of each level a masked key sees; "both" on every fifth series
// whatever it is; and "decoy" on some seen series only, a name no study and
// no patient holds, so a search that read another level's topics would find
// it there.
func SearchMaskedTopics(added string) []string {
	return []string{
		`INSERT INTO series_topics (series_id, topic, series_ref, added, added_by)
		 SELECT id, 'hidden-only', ref, ` + added + `, 'K1234567890a' FROM series WHERE as_received`,
		`INSERT INTO series_topics (series_id, topic, series_ref, added, added_by)
		 SELECT id, 'seen', ref, ` + added + `, 'K1234567890a' FROM series WHERE NOT as_received AND id % 3 = 0`,
		`INSERT INTO series_topics (series_id, topic, series_ref, added, added_by)
		 SELECT id, 'both', ref, ` + added + `, 'K1234567890a' FROM series WHERE id % 5 = 0`,
		`INSERT INTO series_topics (series_id, topic, series_ref, added, added_by)
		 SELECT id, 'decoy', ref, ` + added + `, 'K1234567890a' FROM series WHERE NOT as_received AND id % 7 = 0`,
		`INSERT INTO study_topics (study_id, topic, study_ref, added, added_by)
		 SELECT id, 'hidden-only', ref, ` + added + `, 'K1234567890a' FROM studies WHERE as_received`,
		`INSERT INTO study_topics (study_id, topic, study_ref, added, added_by)
		 SELECT id, 'seen', ref, ` + added + `, 'K1234567890a' FROM studies WHERE NOT as_received AND id % 2 = 0`,
		`INSERT INTO patient_topics (patient_id, topic, patient_ref, added, added_by)
		 SELECT id, 'seen', ref, ` + added + `, 'K1234567890a' FROM patients p
		 WHERE id % 2 = 0 AND EXISTS (SELECT 1 FROM studies s WHERE s.patient_id = p.id AND NOT s.as_received)`,
		`INSERT INTO patient_topics (patient_id, topic, patient_ref, added, added_by)
		 SELECT id, 'hidden-only', ref, ` + added + `, 'K1234567890a' FROM patients p
		 WHERE NOT EXISTS (SELECT 1 FROM studies s WHERE s.patient_id = p.id AND NOT s.as_received)`,
	}
}

// SearchMaskedPerturb changes values read from the files of the rows
// archived as received: their studies' dates, their series' modality in
// the search table and their extra attribute's values, and their
// instances' SOP class and Image Type; and the topics of the hidden rows
// (SearchMaskedTopics), "hidden-only" becoming "seen" at each level. A
// masked search answers the same before and after.
var SearchMaskedPerturb = []string{
	`UPDATE series_topics SET topic = 'seen' WHERE topic = 'hidden-only'`,
	`UPDATE study_topics SET topic = 'seen' WHERE topic = 'hidden-only'`,
	`UPDATE patient_topics SET topic = 'seen' WHERE topic = 'hidden-only'`,
	`UPDATE series_search_extra SET value = 'Seen', folded = 'seen' WHERE attr_no = 1 AND series_id IN (SELECT id FROM series WHERE as_received)`,
	`UPDATE studies SET study_date = '20240101' WHERE as_received`,
	`UPDATE series_search SET modality = 'MR', modality_folded = 'mr' WHERE series_id IN (SELECT id FROM series WHERE as_received)`,
	`UPDATE instance_search SET sop_class_uid = '` + SearchMR + `' WHERE series_id IN (SELECT id FROM series WHERE as_received)`,
	`UPDATE instance_search_image_type SET image_type = 'LOCALIZER', image_type_folded = 'localizer'
	 WHERE place = 1 AND instance_id IN (SELECT i.instance_id FROM instance_search i JOIN series s ON s.id = i.series_id WHERE s.as_received)`,
}

// The SOP classes SearchInstanceFill gives the instances (PS3.4 B.5): MR
// Image, CT Image and Enhanced SR Storage.
const (
	SearchMR = "1.2.840.10008.5.1.4.1.1.4"
	SearchCT = "1.2.840.10008.5.1.4.1.1.2"
	SearchSR = "1.2.840.10008.5.1.4.1.1.88.22"
)

// SearchInstanceFill writes the instance search row of each instance the
// drivers' fillCatalog writes (two a series, the n-th's SOP Instance UID
// 2.25.3.n), in SQL both databases read: its SOP class by n (MR, CT and SR
// in turn), its Instance Number its place in its series (1 or 2), and two
// Image Type values: ORIGINAL for the first of its series and DERIVED for
// the second, then LOCALIZER for both instances of every 250th series (rows
// 499 and 500 of each 500) and AXIAL otherwise, so a search of localizers is
// a few rows an index finds, and "every instance" of them holds for some
// series.
var SearchInstanceFill = []string{
	`INSERT INTO instance_search (series_id, sop_instance_uid, sop_class_uid, instance_number)
	 SELECT series_id, sop_instance_uid,
	   CASE CAST(substr(sop_instance_uid, 8) AS INTEGER) % 3 WHEN 0 THEN '` + SearchMR + `' WHEN 1 THEN '` + SearchCT + `' ELSE '` + SearchSR + `' END,
	   2 - CAST(substr(sop_instance_uid, 8) AS INTEGER) % 2
	 FROM instances ORDER BY series_id, sop_instance_uid`,
	`INSERT INTO instance_search_image_type (instance_id, place, name_group, image_type, image_type_folded)
	 SELECT instance_id, 0, 0, CASE WHEN instance_number = 1 THEN 'ORIGINAL' ELSE 'DERIVED' END,
	   CASE WHEN instance_number = 1 THEN 'original' ELSE 'derived' END FROM instance_search`,
	`INSERT INTO instance_search_image_type (instance_id, place, name_group, image_type, image_type_folded)
	 SELECT instance_id, 1, 0, CASE WHEN instance_id % 500 IN (0, 499) THEN 'LOCALIZER' ELSE 'AXIAL' END,
	   CASE WHEN instance_id % 500 IN (0, 499) THEN 'localizer' ELSE 'axial' END FROM instance_search`,
}

// searchMaskedHidden reads the references of the rows a masked key may not
// see: the series and studies archived as received, the patients with no
// other study, and every instance of such a series (by its SOP Instance
// UID, the reference an instance's answer has).
var searchMaskedHidden = []string{
	`SELECT ref FROM series WHERE as_received`,
	`SELECT ref FROM studies WHERE as_received`,
	`SELECT p.ref FROM patients p WHERE NOT EXISTS (SELECT 1 FROM studies s WHERE s.patient_id = p.id AND NOT s.as_received)`,
	`SELECT i.sop_instance_uid FROM instance_search i JOIN series s ON s.id = i.series_id WHERE s.as_received`,
}

// SearchMaskedCase is a search a masked key makes over that catalog.
type SearchMaskedCase struct {
	// Cond is the condition, as query.Parse reads it.
	Cond string
	// Level is the level of the rows listed.
	Level query.Level
	// Some says the masked answer holds a row, None that it holds none
	// (a condition that depends on whether a patient holds rows it may not
	// see); neither, that it may hold rows or none.
	Some, None bool
	// Facet, when set, is a single-valued field of the level whose facet
	// the masked search is asked too: its counts add up to the masked
	// answer's rows (none at all for an answer of none), and it is the same
	// whatever the hidden rows' values.
	Facet string
}

// SearchMaskedCases are "has", "every" and their negations of a study and
// a patient from series, of series and a patient from studies, and of
// studies and series from patients, alone, in an "or" with a condition of
// the row, and one inside the other up and down the levels; then the
// instance level, its own conditions and facets, "has" up from it, and
// "has instance" and "every instance" down to it from each level above;
// each beside a condition an index serves.
var SearchMaskedCases = []SearchMaskedCase{
	{Cond: `Modality == "MR" and has study (study.label == "stu-1")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not has study (study.label == "stu-1")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and every study (study.label == "stu-1")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not every study (study.label == "stu-1")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and has study (study.date >= 2020-01-01)`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not has study (study.date >= 2020-01-01)`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and has patient (patient.label == "pat-000002")`, Level: query.LevelSeries, None: true},
	{Cond: `Modality == "MR" and not has patient (patient.label == "pat-000002")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and every patient (patient.label prefix "pat-00000")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not every patient (patient.label prefix "pat-00000")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality in ("MR", "CT") and (not has study (study.label == "stu-1") or Modality == "CT")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not has study (has patient (patient.label prefix "pat-00001"))`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and has study (not has series (Modality == "XA"))`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not has study (has series (Modality == "PT"))`, Level: query.LevelSeries},
	{Cond: `Modality == "MR" and not has study (every series (Modality in ("MR", "CT", "PT", "SR")))`, Level: query.LevelSeries},
	{Cond: `Modality == "MR" and has patient (has study (study.date >= 2020-01-01))`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not has patient (has study (study.label == "stu-3"))`, Level: query.LevelSeries, None: true},
	{Cond: `Modality == "MR" and has patient (not has study (study.label == "stu-9"))`, Level: query.LevelSeries, None: true},
	{Cond: `study.label == "stu-1" and has series (Modality == "MR")`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and not has series (Modality == "XA")`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and every series (Modality in ("MR", "CT", "PT", "SR"))`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and not every series (Modality == "MR")`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and not has patient (patient.label == "pat-000003")`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and has patient (every study (study.date >= 2010-01-01))`, Level: query.LevelStudy, None: true},
	{Cond: `study.label == "stu-1" and has patient (not every study (study.date >= 2020-01-01))`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-2" and (not has patient (patient.label prefix "pat-00001") or study.date >= 2020-01-01)`, Level: query.LevelStudy, Some: true},
	{Cond: `patient.label prefix "pat-0000" and has study (study.label == "stu-2" and study.date >= 2020-01-01)`, Level: query.LevelPatient, Some: true},
	{Cond: `patient.label prefix "pat-0000" and not has study (study.label == "stu-9")`, Level: query.LevelPatient, None: true},
	{Cond: `patient.label prefix "pat-0000" and every study (study.date >= 2010-01-01)`, Level: query.LevelPatient, None: true},
	{Cond: `patient.label prefix "pat-0000" and not every study (study.date >= 2020-01-01)`, Level: query.LevelPatient, Some: true},
	{Cond: `patient.label prefix "pat-0000" and has series (Modality == "MR")`, Level: query.LevelPatient, Some: true},
	{Cond: `patient.label prefix "pat-0000" and not has series (Modality == "XA")`, Level: query.LevelPatient, None: true},
	// The instance level: an instance is hidden with its series. Series
	// 2.25.2.13 is archived as received (its study, stu-2 of pat-000001,
	// holds seen series too, among them 2.25.2.14).
	{Cond: `SOPClassUID == "` + SearchMR + `"`, Level: query.LevelInstance, Some: true, Facet: "SOPClassUID"},
	{Cond: `ImageType == "LOCALIZER"`, Level: query.LevelInstance, Some: true, Facet: "SOPClassUID"},
	{Cond: `has series (series.series_uid == "2.25.2.13")`, Level: query.LevelInstance, None: true, Facet: "SOPClassUID"},
	{Cond: `has series (series.series_uid == "2.25.2.14")`, Level: query.LevelInstance, Some: true, Facet: "InstanceNumber"},
	{Cond: `has series (series.series_uid == "2.25.2.14") and has study (study.label == "stu-2")`, Level: query.LevelInstance, None: true},
	{Cond: `has series (series.series_uid == "2.25.2.14") and not has study (study.label == "stu-2")`, Level: query.LevelInstance, None: true},
	{Cond: `SOPClassUID == "` + SearchMR + `" and has series (Modality == "MR")`, Level: query.LevelInstance, Some: true},
	{Cond: `SOPClassUID == "` + SearchMR + `" and not has series (Modality == "MR")`, Level: query.LevelInstance, Some: true},
	{Cond: `SOPClassUID == "` + SearchMR + `" and not has study (study.label == "stu-1")`, Level: query.LevelInstance, Some: true},
	{Cond: `SOPClassUID == "` + SearchMR + `" and every study (study.label prefix "stu-")`, Level: query.LevelInstance, Some: true},
	{Cond: `SOPClassUID == "` + SearchMR + `" and has patient (patient.label == "pat-000002")`, Level: query.LevelInstance, None: true, Facet: "SOPClassUID"},
	{Cond: `SOPClassUID == "` + SearchMR + `" and not has patient (patient.label == "pat-000002")`, Level: query.LevelInstance, Some: true},
	{Cond: `SOPClassUID == "` + SearchMR + `" and has study (not has series (Modality == "XA"))`, Level: query.LevelInstance, Some: true},
	{Cond: `SOPClassUID == "` + SearchMR + `" and not has patient (has study (study.label == "stu-3"))`, Level: query.LevelInstance, None: true},
	{Cond: `Modality == "MR" and has instance (ImageType == "LOCALIZER")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not has instance (ImageType == "LOCALIZER")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and every instance (SOPClassUID present)`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and not every instance (ImageType == "ORIGINAL")`, Level: query.LevelSeries, Some: true},
	{Cond: `study.label == "stu-1" and has instance (ImageType == "LOCALIZER")`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and not has instance (SOPClassUID == "` + SearchSR + `")`, Level: query.LevelStudy},
	{Cond: `study.label == "stu-1" and every instance (SOPClassUID present)`, Level: query.LevelStudy, Some: true},
	{Cond: `patient.label prefix "pat-0000" and has instance (ImageType == "LOCALIZER")`, Level: query.LevelPatient, Some: true},
	{Cond: `patient.label prefix "pat-0000" and not has instance (ImageType == "XA")`, Level: query.LevelPatient, None: true},
	{Cond: `patient.label prefix "pat-0000" and every instance (SOPClassUID present)`, Level: query.LevelPatient, None: true},
	// The extra attribute (SearchMaskedExtraFixture): "Hidden" is held only
	// by series archived as received under its own number, so a masked
	// search never finds it, alone, negated, or through "has" and "every"
	// from each level.
	{Cond: `ContrastBolusAgent == "Hidden"`, Level: query.LevelSeries, None: true},
	{Cond: `ContrastBolusAgent == "Seen"`, Level: query.LevelSeries, Some: true, Facet: "Modality"},
	{Cond: `Modality == "MR" and ContrastBolusAgent absent`, Level: query.LevelSeries, Some: true, Facet: "Modality"},
	{Cond: `Modality == "MR" and not ContrastBolusAgent == "Hidden"`, Level: query.LevelSeries, Some: true},
	{Cond: `study.label == "stu-1" and has series (ContrastBolusAgent == "Hidden")`, Level: query.LevelStudy, None: true},
	{Cond: `study.label == "stu-1" and not has series (ContrastBolusAgent == "Hidden")`, Level: query.LevelStudy, Some: true},
	{Cond: `study.label == "stu-1" and every series (not ContrastBolusAgent == "Hidden")`, Level: query.LevelStudy, Some: true},
	{Cond: `patient.label prefix "pat-0000" and has series (ContrastBolusAgent == "Hidden")`, Level: query.LevelPatient, None: true},
	{Cond: `patient.label prefix "pat-0000" and not has series (ContrastBolusAgent == "Hidden")`, Level: query.LevelPatient, None: true},
	{Cond: `patient.label prefix "pat-0000" and every series (ContrastBolusAgent present)`, Level: query.LevelPatient, None: true},
	{Cond: `SOPClassUID == "` + SearchMR + `" and has series (ContrastBolusAgent == "Hidden")`, Level: query.LevelInstance, None: true, Facet: "SOPClassUID"},
	{Cond: `SOPClassUID == "` + SearchMR + `" and has series (ContrastBolusAgent == "Seen")`, Level: query.LevelInstance, Some: true},
	{Cond: `SOPClassUID == "` + SearchMR + `" and not has series (ContrastBolusAgent == "Seen")`, Level: query.LevelInstance, Some: true},
	{Cond: `Modality == "MR" and has study (has series (ContrastBolusAgent == "Hidden"))`, Level: query.LevelSeries, None: true},
	{Cond: `Modality == "MR" and has study (not has series (ContrastBolusAgent == "Hidden"))`, Level: query.LevelSeries, Some: true},
	// Topics (SearchMaskedTopics): "hidden-only" is held only by rows a
	// masked key may not see, at each level, so a masked search never finds
	// it, by any operator a topic takes, alone, negated, or through "has"
	// from each level; "decoy" is held by series only, so no study holds it.
	{Cond: `topic == "hidden-only"`, Level: query.LevelSeries, None: true, Facet: "Modality"},
	{Cond: `topic == "hidden-only"`, Level: query.LevelStudy, None: true},
	{Cond: `topic == "hidden-only"`, Level: query.LevelPatient, None: true},
	{Cond: `topic == "seen"`, Level: query.LevelSeries, Some: true, Facet: "Modality"},
	{Cond: `topic == "seen"`, Level: query.LevelStudy, Some: true},
	{Cond: `topic == "seen"`, Level: query.LevelPatient, Some: true},
	{Cond: `topic present`, Level: query.LevelSeries, Some: true, Facet: "Modality"},
	{Cond: `topic in ("seen", "hidden-only")`, Level: query.LevelSeries, Some: true},
	{Cond: `topic prefix "hid"`, Level: query.LevelSeries, None: true},
	{Cond: `topic like "hidden*"`, Level: query.LevelStudy, None: true},
	{Cond: `Modality == "MR" and not topic == "hidden-only"`, Level: query.LevelSeries, Some: true},
	{Cond: `topic == "decoy"`, Level: query.LevelStudy, None: true},
	{Cond: `topic == "decoy"`, Level: query.LevelPatient, None: true},
	{Cond: `study.label == "stu-1" and has series (topic == "hidden-only")`, Level: query.LevelStudy, None: true},
	{Cond: `study.label == "stu-1" and not has series (topic == "hidden-only")`, Level: query.LevelStudy, Some: true},
	{Cond: `Modality == "MR" and has study (topic == "hidden-only")`, Level: query.LevelSeries, None: true},
	{Cond: `Modality == "MR" and has study (topic == "seen")`, Level: query.LevelSeries, Some: true},
	{Cond: `Modality == "MR" and has patient (topic == "hidden-only")`, Level: query.LevelSeries, None: true},
	{Cond: `patient.label prefix "pat-0000" and has series (topic == "hidden-only")`, Level: query.LevelPatient, None: true},
	{Cond: `patient.label prefix "pat-0000" and has study (topic == "hidden-only")`, Level: query.LevelPatient, None: true},
	{Cond: `SOPClassUID == "` + SearchMR + `" and has series (topic == "hidden-only")`, Level: query.LevelInstance, None: true, Facet: "SOPClassUID"},
	{Cond: `SOPClassUID == "` + SearchMR + `" and has study (topic == "seen")`, Level: query.LevelInstance, Some: true},
}

// SearchMaskedPlans are the negations of "has" and "every" a masked key's
// search writes as a probe of the rows that belong with each row found
// (a correlated EXISTS or NOT EXISTS), whose plans the drivers check on the
// catalog of SearchHasCases: from series, studies and patients.
var SearchMaskedPlans = []SearchMaskedCase{
	{Cond: `Modality == "PT" and not has study (study.label == "stu-1")`, Level: query.LevelSeries},
	{Cond: `Modality == "PT" and every study (study.label == "stu-1")`, Level: query.LevelSeries},
	{Cond: `Modality == "PT" and not every study (study.label == "stu-1")`, Level: query.LevelSeries},
	{Cond: `Modality == "PT" and not has patient (patient.label == "pat-000500")`, Level: query.LevelSeries},
	{Cond: `study.label == "stu-1" and not has series (Modality == "XA")`, Level: query.LevelStudy},
	{Cond: `study.label == "stu-1" and not every series (Modality == "XA")`, Level: query.LevelStudy},
	{Cond: `patient.label prefix "pat-00050" and not every study (study.label == "stu-1")`, Level: query.LevelPatient},
	{Cond: `patient.label prefix "pat-00050" and not has study (study.label == "stu-1")`, Level: query.LevelPatient},
	{Cond: `Modality == "PT" and not has instance (ImageType == "LOCALIZER")`, Level: query.LevelSeries},
	{Cond: `Modality == "PT" and every instance (ImageType == "LOCALIZER")`, Level: query.LevelSeries},
	{Cond: `study.label == "stu-1" and not has instance (SOPClassUID == "` + SearchSR + `")`, Level: query.LevelStudy},
	{Cond: `study.label == "stu-1" and has patient (patient.label == "pat-000500") and every instance (SOPClassUID == "` + SearchSR + `")`, Level: query.LevelStudy},
	{Cond: `has series (series.series_uid == "2.25.2.500") and not has study (study.label == "stu-1")`, Level: query.LevelInstance},
	{Cond: `has series (series.series_uid == "2.25.2.500") and every patient (patient.label == "pat-000017")`, Level: query.LevelInstance},
}

// SearchMasked is what CheckSearchMasked runs on a driver: its search, the
// references a statement reads, and statements to run.
type SearchMasked struct {
	// Search is the tenant's search.
	Search func(context.Context, tenant.SearchQuery) (tenant.SearchResult, error)
	// Refs returns the references a statement reads.
	Refs func(tb testing.TB, statement string) []string
	// Exec runs statements, failing tb on an error.
	Exec func(tb testing.TB, statements ...string)
	// Added is the expression of the database's type for the time the
	// extra attribute of the cases was added (SearchMaskedExtraAttribute).
	Added string
}

// CheckSearchMasked marks a catalog of SearchMaskedPatients patients
// (searched already, its series' search rows written) with
// SearchMaskedFixture, gives it the extra attribute and its values
// (SearchMaskedExtraAttribute, SearchMaskedExtraFixture) and its topics
// (SearchMaskedTopics), and runs each of SearchMaskedCases with and without a
// masked key's restriction, paged and counted, before and after
// SearchMaskedPerturb. The masked answer holds no hidden row, no row the
// unrestricted answer lacks, and is the same before and after the hidden
// rows' values change; its count is its rows, and so is the sum of its
// facet's counts where the case asks one. The catalog's instances need
// their search rows (SearchInstanceFill) for the instance cases.
func CheckSearchMasked(t *testing.T, d SearchMasked) {
	t.Helper()
	if d.Added == "" {
		t.Fatal("the driver gives no time for the extra attribute's definition")
	}
	d.Exec(t, SearchMaskedFixture...)
	d.Exec(t, SearchMaskedExtraAttribute(d.Added))
	d.Exec(t, SearchMaskedExtraFixture...)
	d.Exec(t, SearchMaskedTopics(d.Added)...)
	hidden := map[string]bool{}
	for _, s := range searchMaskedHidden {
		refs := d.Refs(t, s)
		if len(refs) == 0 {
			t.Fatalf("%s reads no row: the catalog hides nothing and proves nothing", s)
		}
		for _, r := range refs {
			hidden[r] = true
		}
	}
	before := make([][]string, len(SearchMaskedCases))
	for i, c := range SearchMaskedCases {
		before[i] = checkMaskedCase(t, d, c, hidden)
	}
	d.Exec(t, SearchMaskedPerturb...)
	for i, c := range SearchMaskedCases {
		if got := checkMaskedCase(t, d, c, hidden); !slices.Equal(got, before[i]) {
			t.Errorf("%s at %s: the masked answer changed with the values of rows archived as received: %v, then %v", c.Cond, c.Level, before[i], got)
		}
	}
}

// checkMaskedCase returns the masked answer of c, checked against the
// hidden rows and the unrestricted answer.
func checkMaskedCase(t *testing.T, d SearchMasked, c SearchMaskedCase, hidden map[string]bool) []string {
	t.Helper()
	n, err := query.Parse(c.Cond)
	if err != nil {
		t.Fatal(err)
	}
	open := maskedAnswer(t, d, n, c.Level, false)
	masked := maskedAnswer(t, d, n, c.Level, true)
	opened := map[string]bool{}
	for _, r := range open {
		opened[r] = true
	}
	for _, r := range masked {
		if hidden[r] {
			t.Errorf("%s at %s: the masked answer holds %s, which is archived as received", c.Cond, c.Level, r)
		}
		if !opened[r] {
			t.Errorf("%s at %s: the masked answer holds %s, which the unrestricted answer lacks", c.Cond, c.Level, r)
		}
	}
	if c.Some && len(masked) == 0 {
		t.Errorf("%s at %s: the masked answer holds no row; it proves nothing", c.Cond, c.Level)
	}
	if c.None && len(masked) != 0 {
		t.Errorf("%s at %s: the masked answer holds %v, which depends on rows the key may not learn of", c.Cond, c.Level, masked)
	}
	if c.Facet == "" {
		return masked
	}
	facet := maskedFacet(t, d, n, c)
	total := int64(0)
	for _, f := range facet {
		total += f.Count
	}
	if total != int64(len(masked)) {
		t.Errorf("%s at %s: the masked facet of %s counts %d rows (%v), the masked answer holds %d", c.Cond, c.Level, c.Facet, total, facet, len(masked))
	}
	if c.None && len(facet) != 0 {
		t.Errorf("%s at %s: the masked facet of %s is %v, which counts rows the key may not learn of", c.Cond, c.Level, c.Facet, facet)
	}
	// The facet is compared before and after the hidden rows' values
	// change with the rows themselves.
	out := slices.Clone(masked)
	for _, f := range facet {
		out = append(out, "facet "+f.Value+" "+strconv.FormatInt(f.Count, 10))
	}
	return out
}

// maskedFacet returns the facet of c's field over the masked search of n.
func maskedFacet(t *testing.T, d SearchMasked, n query.Node, c SearchMaskedCase) []tenant.FacetCount {
	t.Helper()
	f, err := query.ParseField(c.Facet)
	if err != nil {
		t.Fatal(err)
	}
	q := tenant.SearchQuery{Level: c.Level, Condition: n, Page: master.Page{Limit: 1}, Facet: &f, CountRows: 100000, Hide: true, Now: time.Now()}
	r, err := d.Search(context.Background(), q)
	if err != nil {
		t.Fatalf("%s at %s (masked), facet of %s: %v", c.Cond, c.Level, c.Facet, err)
	}
	return r.Facet
}

// maskedAnswer returns the references of every row a search keeps, read in
// pages of seven, and checks the pages repeat no row and the count is the
// rows.
func maskedAnswer(t *testing.T, d SearchMasked, n query.Node, level query.Level, hide bool) []string {
	t.Helper()
	q := tenant.SearchQuery{Level: level, Condition: n, Page: master.Page{Limit: 7}, Hide: hide, Now: time.Now()}
	var out []string
	seen := map[string]bool{}
	for range 1000 {
		r, err := d.Search(context.Background(), q)
		if err != nil {
			t.Fatalf("%s at %s (masked %v): %v", query.Print(n), level, hide, err)
		}
		var ids []string
		for _, c := range r.Patients {
			ids = append(ids, c.ID)
		}
		for _, c := range r.Studies {
			ids = append(ids, c.ID)
		}
		for _, c := range r.Series {
			ids = append(ids, c.ID)
		}
		for _, c := range r.Instances {
			ids = append(ids, c.SOPInstanceUID)
		}
		for _, id := range ids {
			if seen[id] {
				t.Errorf("%s at %s (masked %v): %s is on two pages", query.Print(n), level, hide, id)
			}
			seen[id] = true
		}
		out = append(out, ids...)
		if r.Next == "" {
			break
		}
		q.Page.Cursor = r.Next
	}
	q.Page, q.Count, q.CountRows = master.Page{Limit: 1}, true, 100000
	r, err := d.Search(context.Background(), q)
	if err != nil {
		t.Fatalf("%s at %s (masked %v), counted: %v", query.Print(n), level, hide, err)
	}
	if !r.Counted || r.AtLeast || r.Total != int64(len(out)) {
		t.Errorf("%s at %s (masked %v): counted %d (at least %v), paged %d rows", query.Print(n), level, hide, r.Total, r.AtLeast, len(out))
	}
	slices.Sort(out)
	return out
}
