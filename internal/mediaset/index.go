// SPDX-License-Identifier: Apache-2.0

package mediaset

import (
	"crypto/sha256"
	"fmt"
	"math/big"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/fileset"
)

// Index makes the DICOMDIR of a file-set from the headers of its instances,
// through go-dicom's fileset builder: the Patient, Study, Series and leaf
// records of PS3.3 F.5, the leaf's type chosen by the instance's SOP class,
// and each record's Referenced File ID, SOP Class UID and Transfer Syntax UID.
// It keeps only the keys the records need, a few hundred bytes an instance.
type Index struct{ b *fileset.Builder }

// NewIndex starts an empty index. fileSetID is the File-set ID (FileSetID) and
// sopInstanceUID the UID of the DICOMDIR itself (UIDOf makes one that stays
// the same for the same seed; empty has go-dicom make a random one).
func NewIndex(fileSetID, sopInstanceUID string) *Index {
	return &Index{b: fileset.NewBuilder(fileset.DICOMDIROptions{FileSetID: fileSetID, SOPInstanceUID: sopInstanceUID})}
}

// Add indexes the instance whose header is ds under fileID, the path from the
// file-set's root split at its slashes. An error is a File ID PS3.10 8.5 does
// not allow, a header without the UIDs a record needs, or an instance or File
// ID already added; the index is unchanged by it.
func (x *Index) Add(fileID []string, ds *dataset.Dataset) error { return x.b.Add(fileID, ds) }

// Len is how many instances the index holds.
func (x *Index) Len() int { return x.b.Len() }

// Bytes returns the DICOMDIR file (PS3.10 7 and 8.1).
func (x *Index) Bytes() ([]byte, error) { return x.b.Bytes() }

// HeaderFromJSON reads an instance's header from its DICOM JSON (PS3.18 F.2),
// as a series' metadata file keeps it, and records transferSyntax as the
// syntax the instance is served in, which its DICOMDIR record names.
func HeaderFromJSON(js []byte, transferSyntax string) (*dataset.Dataset, error) {
	ds := dataset.NewDataset()
	if err := ds.FromDICOMJSONString(string(js)); err != nil {
		return nil, err
	}
	ds.SetTransferSyntaxUID(transferSyntax)
	return ds, nil
}

// UIDOf returns a UID under the 2.25 root (PS3.5 B.2: a UUID's value in
// decimal) made from seed, the same for the same seed, so a DICOMDIR built
// twice is the same bytes.
func UIDOf(seed string) string {
	sum := sha256.Sum256([]byte("nopacs-dicomdir\n" + seed))
	n := new(big.Int).SetBytes(sum[:16])
	return fmt.Sprintf("2.25.%s", n.String())
}
