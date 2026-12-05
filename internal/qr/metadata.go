// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// instanceLine is what an instance's line of its series' metadata file says
// that the catalog's row does not: its SOP class and Instance Number, as
// its archived header holds them, the transfer syntax its file is stored
// in, and the size of its pixels decoded.
type instanceLine struct {
	sopClass, instanceNumber, syntax string
	// decoded is Rows × Columns × Number of Frames × Samples per Pixel ×
	// the bytes of Bits Allocated (PS3.3 C.7.6.3, C.7.6.6), the bytes its
	// pixels take decoded; zero for a line without them.
	decoded int64
}

// errNoMetadata is a series whose metadata file is missing or not in its
// form: data loss, which the image level and a retrieve plan answer as an
// archive that cannot answer now.
var errNoMetadata = errors.New("qr: the series' metadata file cannot be read")

// seriesLines reads a series' metadata file once, from its storage or a
// replica in step, and returns each instance's line by SOP Instance UID.
func seriesLines(ctx context.Context, stores *checkedread.Stores, sc tenant.CatalogSeries) (map[string]instanceLine, error) {
	path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
	key, err := layout.MetadataKey(path)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "qr: the series' metadata key cannot be made")
	}
	src := stores.Source(checkedread.Object{Storage: sc.Storage, Key: key, SeriesUID: sc.SeriesUID, Path: path, SHA256: sc.SidecarSHA256})
	rc, err := src.Read(ctx, 0, -1)
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			return nil, errNoMetadata
		}
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	out := map[string]instanceLine{}
	rd := sidecar.NewReader(rc)
	for {
		in, _, err := rd.Next()
		switch {
		case errors.Is(err, io.EOF):
			return out, nil
		case errors.Is(err, sidecar.ErrFormat), errors.Is(err, sidecar.ErrOrder):
			return nil, errNoMetadata
		case err != nil:
			return nil, err
		}
		out[in.SOPInstanceUID] = lineOf(in)
	}
}

// InstanceClass is the SOP Class UID and Instance Number of an instance as
// its series' metadata file holds them, each empty when absent.
type InstanceClass struct {
	// SOPClassUID is its SOP Class UID (0008,0016).
	SOPClassUID string
	// InstanceNumber is its Instance Number (0020,0013), as text.
	InstanceNumber string
}

// SeriesInstanceClasses returns each instance's class and number by SOP
// Instance UID, from one read of the series' metadata file, as the image
// level reads them. found is false for a metadata file that is missing or
// not in its form; an error is a failure to read now.
func SeriesInstanceClasses(ctx context.Context, stores *checkedread.Stores, sc tenant.CatalogSeries) (classes map[string]InstanceClass, found bool, err error) {
	lines, err := seriesLines(ctx, stores, sc)
	if errors.Is(err, errNoMetadata) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	out := make(map[string]InstanceClass, len(lines))
	for uid, l := range lines {
		out[uid] = InstanceClass{SOPClassUID: l.sopClass, InstanceNumber: l.instanceNumber}
	}
	return out, true, nil
}

// lineOf reads an instance's line: the SOP Class UID (0008,0016) and
// Instance Number (0020,0013) of its data set, written as DICOM JSON
// (PS3.18 F.2), and its file's transfer syntax. A line without its data
// set, or a value not in its form, leaves that value empty.
func lineOf(in sidecar.Instance) instanceLine {
	l := instanceLine{syntax: in.TransferSyntax}
	if len(in.Dataset) == 0 {
		return l
	}
	var members map[string]struct {
		Value []json.RawMessage `json:"Value"`
	}
	if json.Unmarshal(in.Dataset, &members) != nil {
		return l
	}
	l.sopClass = firstText(members["00080016"].Value)
	l.instanceNumber = firstText(members["00200013"].Value)
	number := func(key string, absent int64) int64 {
		n, err := strconv.ParseInt(firstText(members[key].Value), 10, 64)
		if err != nil {
			return absent
		}
		return n
	}
	l.decoded = decodedSize(number("00280010", 0), number("00280011", 0), number("00280008", 1),
		number("00280002", 1), number("00280100", 0))
	return l
}

// decodedSize returns the bytes of pixels of the given rows, columns,
// frames, samples per pixel and bits allocated, decoded: zero when one is
// not positive, and the largest int64 when the product passes it, so a
// header that claims too much is taken at its word, never wrapped.
func decodedSize(rows, columns, frames, samples, bits int64) int64 {
	factors := []int64{rows, columns, frames, samples, (bits + 7) / 8}
	n := int64(1)
	for _, f := range factors {
		if f <= 0 {
			return 0
		}
		if n > math.MaxInt64/f {
			return math.MaxInt64
		}
		n *= f
	}
	return n
}

// personNames reads the first line of a series' metadata file and returns
// the values of the person-name attributes tags as the archived header
// holds them: each value's component groups joined by "=" (PS3.5 6.2,
// PS3.18 F.2.2), several values by "\". The search tables keep each group
// apart, without their order, so an answer of a name is read here. An
// attribute the line lacks is left out.
func personNames(ctx context.Context, stores *checkedread.Stores, sc tenant.CatalogSeries, tags []uint32) (map[uint32]string, error) {
	path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
	key, err := layout.MetadataKey(path)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "qr: the series' metadata key cannot be made")
	}
	rc, err := stores.Source(checkedread.Object{Storage: sc.Storage, Key: key, SeriesUID: sc.SeriesUID, Path: path, SHA256: sc.SidecarSHA256}).Read(ctx, 0, -1)
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			return nil, errNoMetadata
		}
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	in, _, err := sidecar.NewReader(rc).Next()
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, sidecar.ErrFormat), errors.Is(err, sidecar.ErrOrder):
		return nil, errNoMetadata
	case err != nil:
		return nil, err
	}
	out := map[uint32]string{}
	if len(in.Dataset) == 0 {
		return out, nil
	}
	var members map[string]json.RawMessage
	if json.Unmarshal(in.Dataset, &members) != nil {
		return out, nil
	}
	for _, t := range tags {
		raw, ok := members[strings.ToUpper(strconv.FormatUint(uint64(t)|1<<32, 16)[1:])]
		if !ok {
			continue
		}
		var m struct {
			Value []map[string]string `json:"Value"`
		}
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		var values []string
		for _, v := range m.Value {
			groups := []string{v["Alphabetic"], v["Ideographic"], v["Phonetic"]}
			for len(groups) > 0 && groups[len(groups)-1] == "" {
				groups = groups[:len(groups)-1]
			}
			values = append(values, strings.Join(groups, "="))
		}
		if len(values) > 0 {
			out[t] = strings.Join(values, `\`)
		}
	}
	return out, nil
}

// firstText returns the first value of a DICOM JSON member as text: a
// string as it is, a number in its shortest form (PS3.18 F.2.3, IS as a
// number).
func firstText(vs []json.RawMessage) string {
	if len(vs) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(vs[0], &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(vs[0], &n) == nil {
		if i, err := n.Int64(); err == nil {
			return strconv.FormatInt(i, 10)
		}
		return n.String()
	}
	return ""
}
