// SPDX-License-Identifier: Apache-2.0

// Package querydigest says whether two DICOM queries are the same one, asked
// again. A scanner asks its worklist, and a viewer its study list, every few
// seconds, and the audit log counts those that find nothing instead of writing
// each. Their audit entries cannot tell two queries apart, since they name the
// keys of an identifier and never their values, so a query has a digest of all
// of it.
package querydigest

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/network"
	"github.com/amrshadid/go-dicom/uid"
)

// replaced is the character the DICOM library puts for bytes it cannot read as
// text, U+FFFD, in UTF-8.
var replaced = []byte("\uFFFD")

// Of returns the SHA-256 of a query: every element of its identifier, by tag,
// VR and value, those no service matches too, and asked, whatever else tells
// this query from another (the service and its model, what was agreed, who
// asks). An element two queries give in two transfer syntaxes is one element.
//
// The identifier may hold a patient's name or id, and a digest of so short a
// value can be found by trying values: it is kept in memory only, and no
// entry, log line or answer holds it. Of reports false for an identifier that
// cannot be encoded, and for one with text that is not of the character set it
// names (PS3.3 C.12.1.1.2): each byte that could not be read was replaced by
// one and the same character when it was received, so two names may read alike.
// Such a query is like no other.
func Of(identifier *dataset.Dataset, asked ...string) ([sha256.Size]byte, bool) {
	b, err := network.EncodeDataset(identifier, uid.ExplicitVRLittleEndian().String())
	if err != nil || bytes.Contains(b, replaced) {
		return [sha256.Size]byte{}, false
	}
	// Each part after its length, so no two different lists of parts are the
	// same bytes.
	var all []byte
	for _, s := range asked {
		all = binary.BigEndian.AppendUint64(all, uint64(len(s)))
		all = append(all, s...)
	}
	return sha256.Sum256(append(all, b...)), true
}
