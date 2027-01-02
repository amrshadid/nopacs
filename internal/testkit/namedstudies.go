// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"fmt"
	"path/filepath"
	"testing"
)

// NamedStudyFiles returns one file for each name, made as SearchFiles makes
// them: each of a patient, a study and a series of its own, whose Patient's
// Name is the name. They are in the order of their Study Instance UIDs.
func NamedStudyFiles(tb testing.TB, corpusDir string, names []string) []SearchFile {
	tb.Helper()
	out := make([]SearchFile, len(names))
	for i, name := range names {
		study := fmt.Sprintf("1.2.826.0.1.3680043.8.498.55.%d", 1000+i)
		series := study + ".1"
		v := map[string]string{"PatientID": fmt.Sprintf("NAMED-%04d", i), "PatientName": name, "StudyInstanceUID": study, "SeriesInstanceUID": series,
			"SOPInstanceUID": series + ".1", "StudyDate": "20240301", "StudyDescription": fmt.Sprintf("Study %04d", i), "Modality": "MR", "SeriesNumber": "1"}
		out[i] = SearchFile{Bytes: writeSearchFile(tb, filepath.Join(corpusDir, searchBases[0]), v), Study: study, Series: series, SOP: v["SOPInstanceUID"]}
	}
	return out
}
