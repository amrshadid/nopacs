// SPDX-License-Identifier: Apache-2.0

package querydigest_test

import (
	"testing"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/network"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"
	"github.com/amrshadid/go-dicom/uid"

	"github.com/amrshadid/nopacs/internal/querydigest"
)

// worklistQuery returns a worklist query by name, with date in its Scheduled
// Procedure Step item (PS3.4 K.6.1.2.2).
func worklistQuery(t *testing.T, name, date string) *dataset.Dataset {
	t.Helper()
	ds, item, items := dataset.NewDataset(), dataset.NewDataset(), sequence.New()
	for _, err := range []error{
		ds.Add(dataelem.NewDataElement(tag.New(0x0010, 0x0010), dataelem.PN, name)),
		item.Add(dataelem.NewDataElement(tag.New(0x0040, 0x0002), dataelem.DA, date)),
		items.Append(item), ds.AddSequence(tag.New(0x0040, 0x0100), items),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return ds
}

// TestOfTellsEveryQueryFromAnother guards that two queries share a digest only
// when they ask the same: another value of a key, at the top or in an item,
// another key, and another or differently parted thing said of who asks, each
// has its own.
func TestOfTellsEveryQueryFromAnother(t *testing.T) {
	more := worklistQuery(t, "DOE", "20261118")
	if err := more.Add(dataelem.NewDataElement(tag.New(0x0008, 0x0050), dataelem.SH, "")); err != nil {
		t.Fatal(err)
	}
	seen := map[[32]byte]string{}
	for what, q := range map[string]struct {
		ds    *dataset.Dataset
		asked []string
	}{
		"the query":               {worklistQuery(t, "DOE", "20261118"), []string{"CT1", ""}},
		"another name":            {worklistQuery(t, "ROE", "20261118"), []string{"CT1", ""}},
		"another date in an item": {worklistQuery(t, "DOE", "20261119"), []string{"CT1", ""}},
		"one more key, empty":     {more, []string{"CT1", ""}},
		"another caller":          {worklistQuery(t, "DOE", "20261118"), []string{"CT2", ""}},
		"parted otherwise":        {worklistQuery(t, "DOE", "20261118"), []string{"", "CT1"}},
		"no identifier":           {nil, []string{"CT1", ""}},
	} {
		got, ok := querydigest.Of(q.ds, q.asked...)
		if !ok {
			t.Errorf("%s has no digest", what)
		}
		if other, same := seen[got]; same {
			t.Errorf("%s and %s have one digest", what, other)
		}
		seen[got] = what
	}
}

// TestOfReadsAQueryAsItCame guards queries as they arrive on the network: the
// same one in Implicit and Explicit VR has one digest, and two names that
// differ in one byte beyond ASCII have two, when the query names the character
// set that byte is of and when it names none. One that names a set the byte is
// not of has none: the byte was replaced as it was received, and another name
// would read the same.
func TestOfReadsAQueryAsItCame(t *testing.T) {
	received := func(syntax, name, charset string) ([32]byte, bool) {
		t.Helper()
		ds := worklistQuery(t, "", "20261118")
		if err := ds.Add(dataelem.NewDataElement(tag.New(0x0010, 0x0010), dataelem.PN, []byte(name))); err != nil {
			t.Fatal(err)
		}
		if charset != "" {
			if err := ds.Add(dataelem.NewDataElement(tag.New(0x0008, 0x0005), dataelem.CS, charset)); err != nil {
				t.Fatal(err)
			}
		}
		b, err := network.EncodeDataset(ds, syntax)
		if err != nil {
			t.Fatal(err)
		}
		if ds, err = network.DecodeDataset(b, syntax); err != nil {
			t.Fatal(err)
		}
		return querydigest.Of(ds)
	}
	explicit, implicit := uid.ExplicitVRLittleEndian().String(), uid.ImplicitVRLittleEndian().String()
	for _, charset := range []string{"ISO_IR 100", ""} {
		first, ok := received(explicit, "M\xfcLLER", charset)
		if again, _ := received(implicit, "M\xfcLLER", charset); !ok || again != first {
			t.Errorf("character set %q: one query in two transfer syntaxes has two digests, or none", charset)
		}
		if other, ok := received(explicit, "M\xf6LLER", charset); !ok || other == first {
			t.Errorf("character set %q: two names have one digest, or none", charset)
		}
	}
	for _, charset := range []string{"ISO_IR 192", "ISO 2022 IR 87", "GB18030"} {
		for _, name := range []string{"M\xff", "M\xfc"} {
			if _, ok := received(explicit, name, charset); ok {
				t.Errorf("character set %q: a name with a byte that is not of it, %q, has a digest", charset, name)
			}
		}
	}
}
