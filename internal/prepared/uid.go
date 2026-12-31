// SPDX-License-Identifier: Apache-2.0

package prepared

import (
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// mintPrefix keeps the UID minted from a prepared study's id apart from every
// UID remapped under the same key: a UID holds digits and dots only (PS3.5
// 9.1), so no remapped value starts so.
const mintPrefix = "prepared\x00"

// UID returns the Study Instance UID as the store takes it: the digests a
// worklist step's study is joined by (worklist.JoinKeys), of the UID a
// receiver that de-identifies archives it under and of the UID as received,
// with those two forms to look for in the catalog. A text that is not a UID
// is Invalid; the error does not repeat it.
func UID(uidKey []byte, studyUID string) (tenant.PreparedUID, error) {
	if tenant.ValidateStudyUID(studyUID) != nil {
		return tenant.PreparedUID{}, fault.New(fault.Invalid, "a prepared study's Study Instance UID is a UID: 1 to 64 of digits and dots (PS3.5 9.1)")
	}
	remapped, asReceived := worklist.JoinKeys(uidKey, studyUID)
	return tenant.NewPreparedUID(remapped, asReceived, engine.RemapUID(uidKey, studyUID), studyUID), nil
}

// Mint returns the Study Instance UID of the prepared study of the id, for one
// prepared without a UID: a UUID-derived UID (PS3.5 B.2) from a keyed hash of
// the id. The same id gives the same UID, so it is kept nowhere and answered
// again whenever it is asked for, and nobody without the key can make it.
func Mint(uidKey []byte, id string) string { return engine.RemapUID(uidKey, mintPrefix+id) }
