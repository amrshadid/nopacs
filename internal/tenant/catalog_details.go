// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/master"
)

// MaxCatalogBatch is the most ids one batched read of the catalog takes: a
// page of a list at its largest.
const MaxCatalogBatch = master.MaxPageLimit

// SeriesAttributes are the attributes of a series' files that its search row
// holds and the catalog's row does not: read from the file the search row was
// read from (the one of the lowest SOP Instance UID), each empty or nil when
// that file held none.
type SeriesAttributes struct {
	ProtocolName, BodyPartExamined, Manufacturer string
	// ImageType holds the values of Image Type (0008,0008) in the order the
	// file writes them (PS3.3 C.7.6.1.1.2).
	ImageType []string
	// The acquisition parameters, nil when the file held no number: tesla,
	// millimeters and milliseconds.
	MagneticFieldStrength, SliceThickness, RepetitionTime, EchoTime *float64
	// AsReceived is the series' own mark at the read of the values, so a
	// caller that may not learn original values judges them by the row they
	// came from.
	AsReceived bool
}

// StudyDescription is a study's Study Description (0008,1030) as the search
// rows of its series hold it: that of the first cataloged series that has
// one.
type StudyDescription struct {
	// Text is the description, empty when no series holds one.
	Text string
	// AsReceived is the study's own mark at the read of the text
	// (SeriesAttributes.AsReceived).
	AsReceived bool
}

// HeaderText returns a text read from a file's header as an answer carries
// it: bytes that are not UTF-8 and control characters removed, spaces at
// either end trimmed. The value is as long as the search row holds it.
func HeaderText(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// ValidateCatalogBatch returns an Invalid error unless ids are at most
// MaxCatalogBatch ids of the level named ("patient", "study" or "series").
func ValidateCatalogBatch(level string, ids []string) error {
	if len(ids) > MaxCatalogBatch {
		return invalid("too many ids are read at once")
	}
	for _, id := range ids {
		if err := ValidateCatalogID(level, id); err != nil {
			return err
		}
	}
	return nil
}
