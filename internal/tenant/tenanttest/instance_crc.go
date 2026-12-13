// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"math"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testInstanceCRC32 guards the CRC-32 the catalog keeps beside each
// archived checksum: a commit's value is read back whole (and an unknown one
// stays unknown), a fill records the full unsigned range, never replaces a
// known value, and is refused for bytes other than those the caller read.
func testInstanceCRC32(e *penv) {
	e.catalogTenant()
	var all, unknown []tenant.SeriesInstance
	pathOf := map[string]label.Path{}
	seriesList, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{}, master.Page{Limit: master.MaxPageLimit})
	e.ok("ListSeries", err)
	for _, s := range seriesList.Items {
		sp := label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
		ins, _, err := e.p.ListHeldInstances(e.ctx, sp, master.Page{Limit: master.MaxPageLimit})
		e.ok("ListHeldInstances", err)
		for _, in := range ins {
			pathOf[in.SOPInstanceUID] = sp
		}
		all = append(all, ins...)
	}
	uids := make([]string, 0, len(all)+1)
	for _, in := range all {
		uids = append(uids, in.SOPInstanceUID)
		if in.Size%2 != 0 {
			unknown = append(unknown, in)
		}
	}
	if len(unknown) < 3 || len(unknown) == len(all) {
		e.Fatalf("the fixture holds %d instances, %d with an unknown CRC-32; the test needs both kinds", len(all), len(unknown))
	}
	uids = append(uids, "1.2.3.999")

	got, err := e.p.InstanceChecksums(e.ctx, uids)
	e.ok("InstanceChecksums", err)
	if len(got) != len(all) {
		e.Fatalf("InstanceChecksums answered %d instances for %d held and one not held", len(got), len(all))
	}
	for _, in := range all {
		c, ok := got[in.SOPInstanceUID]
		switch {
		case !ok:
			e.Errorf("instance %s is held and not answered", in.SOPInstanceUID)
		case c.ArchivedSHA256 != in.ArchivedSHA256:
			e.Errorf("instance %s answers checksum %s, holds %s", in.SOPInstanceUID, c.ArchivedSHA256, in.ArchivedSHA256)
		case c.CRC32 != fixtureCRC32(tenant.ReceivedFile{Size: in.Size, SHA256: in.ArchivedSHA256}):
			e.Errorf("instance %s answers CRC-32 %+v, committed %+v", in.SOPInstanceUID, c.CRC32,
				fixtureCRC32(tenant.ReceivedFile{Size: in.Size, SHA256: in.ArchivedSHA256}))
		}
	}
	if _, ok := got["1.2.3.999"]; ok {
		e.Errorf("InstanceChecksums answered an instance the catalog does not hold")
	}

	// Each instance is found by its UID alone in the series that holds it, and
	// a UID not held is not answered.
	paths, err := e.p.InstanceSeriesPaths(e.ctx, uids)
	e.ok("InstanceSeriesPaths", err)
	if len(paths) != len(all) {
		e.Errorf("InstanceSeriesPaths answered %d instances for %d held and one not held", len(paths), len(all))
	}
	for uid, want := range pathOf {
		if paths[uid] != want {
			e.Errorf("InstanceSeriesPaths of %s answers %+v, the series is %+v", uid, paths[uid], want)
		}
	}
	_, err = e.p.InstanceSeriesPaths(e.ctx, make([]string, tenant.MaxCRCLookup+1))
	e.wantKind("InstanceSeriesPaths over the bound", err, fault.Invalid)

	// The whole unsigned range round-trips: the top value and zero.
	for i, want := range []uint32{math.MaxUint32, 0} {
		in := unknown[i]
		filled, err := e.p.FillInstanceCRC32(e.ctx, in.SOPInstanceUID, in.ArchivedSHA256, want)
		e.ok("FillInstanceCRC32", err)
		if !filled {
			e.Errorf("a fill of an unknown CRC-32 recorded nothing")
		}
		c, err := e.p.InstanceChecksums(e.ctx, []string{in.SOPInstanceUID})
		e.ok("InstanceChecksums after a fill", err)
		if c[in.SOPInstanceUID].CRC32 != tenant.KnownCRC32(want) {
			e.Errorf("after a fill of %d the catalog answers %+v", want, c[in.SOPInstanceUID].CRC32)
		}
	}

	// A known value is never replaced, by the same value or another.
	in := unknown[0]
	for _, v := range []uint32{math.MaxUint32, 7} {
		filled, err := e.p.FillInstanceCRC32(e.ctx, in.SOPInstanceUID, in.ArchivedSHA256, v)
		e.ok(fmt.Sprintf("FillInstanceCRC32 of a known value with %d", v), err)
		if filled {
			e.Errorf("a fill replaced a known CRC-32 with %d", v)
		}
	}
	c, err := e.p.InstanceChecksums(e.ctx, []string{in.SOPInstanceUID})
	e.ok("InstanceChecksums", err)
	if c[in.SOPInstanceUID].CRC32 != tenant.KnownCRC32(math.MaxUint32) {
		e.Errorf("a known CRC-32 changed to %+v", c[in.SOPInstanceUID].CRC32)
	}

	// Bytes other than those the caller read: refused, still unknown. A
	// known value is checked against the bytes too only where none is known.
	third := unknown[2]
	other := third.ArchivedSHA256
	other[0] ^= 0xff
	filled, err := e.p.FillInstanceCRC32(e.ctx, third.SOPInstanceUID, other, 5)
	e.wantKind("FillInstanceCRC32 against other bytes", err, fault.Precondition)
	if filled {
		e.Errorf("a fill against other bytes recorded a value")
	}
	c, err = e.p.InstanceChecksums(e.ctx, []string{third.SOPInstanceUID})
	e.ok("InstanceChecksums", err)
	if c[third.SOPInstanceUID].CRC32.Known {
		e.Errorf("a refused fill left a CRC-32 %+v", c[third.SOPInstanceUID].CRC32)
	}

	_, err = e.p.FillInstanceCRC32(e.ctx, "1.2.3.999", third.ArchivedSHA256, 5)
	e.wantKind("FillInstanceCRC32 of an instance not held", err, fault.NotFound)
	_, err = e.p.FillInstanceCRC32(e.ctx, third.SOPInstanceUID, tenant.SHA256{}, 5)
	e.wantKind("FillInstanceCRC32 with no checksum", err, fault.Invalid)
	_, err = e.p.FillInstanceCRC32(e.ctx, "not a uid", third.ArchivedSHA256, 5)
	e.wantKind("FillInstanceCRC32 of a bad UID", err, fault.Invalid)
	_, err = e.p.InstanceChecksums(e.ctx, make([]string, tenant.MaxCRCLookup+1))
	e.wantKind("InstanceChecksums over the bound", err, fault.Invalid)
	_, err = e.p.InstanceChecksums(e.ctx, []string{"not a uid"})
	e.wantKind("InstanceChecksums of a bad UID", err, fault.Invalid)
}
