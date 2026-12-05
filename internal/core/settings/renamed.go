// SPDX-License-Identifier: Apache-2.0

package settings

// renamed maps a setting's earlier name to its name now: the archive's
// levels took the words DICOM uses (patient, study, series), and a setting
// named for a level was renamed with it. The earlier name is no setting; a
// request that names it is refused with the name now in the message, so a
// script learns the new name instead of failing without a hint.
var renamed = map[string]string{
	"deid.change-trial-sessions": DeidChangeTrialStudies,
}

// RenamedTo returns the name now of a setting that had this earlier name,
// and whether name is such an earlier name.
func RenamedTo(name string) (string, bool) {
	now, ok := renamed[name]
	return now, ok
}
