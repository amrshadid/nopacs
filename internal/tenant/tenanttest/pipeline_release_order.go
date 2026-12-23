// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testReleasedFilesAreOrdered guards the order a store gives the received
// files a release put back: each one written as released has an order, the
// orders grow in the order the files were given in a batch, are all
// different, and a later batch follows an earlier one, so a start that
// compares them reads the writes in the order they were made.
func testReleasedFilesAreOrdered(e *penv) {
	e.createReceiver("a", "store", 11112)
	r := e.openReception("a", 1, at(1))
	var first, second []tenant.ReceivedFile
	for n := 1; n <= 4; n++ {
		f := file(r, 1, n)
		f.Released, f.Association = n != 2, ""
		first = append(first, f)
	}
	for n := 5; n <= 6; n++ {
		f := file(r, 1, n)
		f.Released, f.Association = true, ""
		second = append(second, f)
	}
	var all []tenant.ReceivedFile
	for _, batch := range [][]tenant.ReceivedFile{first, second} {
		_, err := e.p.AddReceivedFiles(e.ctx, batch, at(2), nil)
		e.ok("AddReceivedFiles", err)
		all = append(all, batch...)
	}
	// Only a failed reception's files are traces of their places.
	cur, _, err := e.p.Reception(e.ctx, r.ID)
	e.ok("Reception", err)
	e.failReception(cur)
	var paths []string
	for _, f := range all {
		paths = append(paths, f.Incoming)
	}
	traces, err := e.p.IncomingTraces(e.ctx, paths)
	e.ok("IncomingTraces", err)
	byPath := map[string][]tenant.IncomingTrace{}
	for _, t := range traces {
		byPath[t.Path] = append(byPath[t.Path], t)
	}
	var last int64
	for _, f := range all {
		if !f.Released {
			continue
		}
		got := byPath[f.Incoming]
		if len(got) != 1 || !got[0].Released || got[0].Order <= last {
			e.Errorf("the released file %s has the traces %+v after the order %d, want one released trace with a greater order", f.Incoming, got, last)
			continue
		}
		last = got[0].Order
	}
}
