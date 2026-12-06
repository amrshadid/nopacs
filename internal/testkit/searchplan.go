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
