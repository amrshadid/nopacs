// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"strings"

	dicomuid "github.com/amrshadid/go-dicom/uid"
)

// storageArc is the arc of the Storage SOP classes under the standard's root.
const storageArc = standardRoot + "5.1.4.1.1."

// UnknownStorageClass reports whether class may be a Storage SOP class the
// standard, as this version knows it (PS3.6 Annex A), does not hold: a
// private one, or one a later edition adds under the arc of the Storage SOP
// classes. A class the registry knows is never unknown, whatever it is for;
// nor is another UID under the standard's root, which names a service this
// version cannot answer. It decides for an unknown class as the DICOM
// library's network.AcceptStorageLike does, which only the packages that
// speak DICOM on the network may call, but that a UID of one component, which
// PS3.5 9.1 does not allow, is refused too.
func UnknownStorageClass(class string) bool {
	if !dicomuid.New(class).IsValid() || dicomuid.GetUIDInfo(class) != nil {
		return false
	}
	return !strings.HasPrefix(class, standardRoot) || strings.HasPrefix(class, storageArc)
}
