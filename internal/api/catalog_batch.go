// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The reads of many patients or studies by stable id: each row answered as
// its single Get answers it, read in one batched read.

// maxBatchGet is the most ids one batched get takes.
const maxBatchGet = 100

// The details of a batched get's audit entry, which has no object: the ids
// asked, and their number under detailCount.
const detailIDs = "ids"

// invalidID stands in a batched get's entry for a value that is not an id of
// its level: what a caller typed there may be identifying, and the entry is
// kept for good.
const invalidID = "invalid"

// batchDetails returns the details of a batched get's audit entry: the ids
// of the level named, each once in their order, and how many they are, so
// the entry says which rows were read. A request past the bound is refused
// and records its count alone.
func batchDetails(level string, ids []string) map[string]string {
	if len(ids) > maxBatchGet {
		return map[string]string{detailCount: strconv.Itoa(len(ids))}
	}
	asked := make([]string, 0, len(ids))
	for _, id := range ids {
		if tenant.ValidateCatalogID(level, id) != nil {
			id = invalidID
		}
		if !slices.Contains(asked, id) {
			asked = append(asked, id)
		}
	}
	out := access.WithLists(map[string]string{detailCount: strconv.Itoa(len(asked))},
		access.DetailList{Key: detailIDs, Items: asked})
	// The list's own count would repeat ours, and its place is one an entry
	// has few of.
	delete(out, detailIDs+"_count")
	return out
}

// batchIDs checks the ids of a batched get, each of the level named, and
// returns them each once, in their order.
func batchIDs(level string, ids []string) ([]string, error) {
	if len(ids) > maxBatchGet {
		return nil, invalid("ids", "holds at most "+strconv.Itoa(maxBatchGet)+" ids")
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if err := tenant.ValidateCatalogID(level, id); err != nil {
			return nil, fieldOf("ids", err)
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

// BatchGetPatients answers the patients of many stable ids.
func (s catalogService) BatchGetPatients(ctx context.Context, req *v1.BatchGetPatientsRequest) (*v1.BatchGetPatientsResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.CatalogServiceBatchGetPatientsProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), batchDetails("patient", req.GetIds()))
	if err != nil {
		return nil, err
	}
	ids, err := batchIDs("patient", req.GetIds())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	got, err := p.CatalogPatientsByID(ctx, ids)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	m, err := c.maskFor(ctx, d, st, req.GetTenant())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	// Read after the rows, as the single get reads it: a patient that cannot
	// be read any more counts as holding originals.
	var clean map[string]bool
	if m == nil && d.Masked() {
		if clean, err = p.PatientsWithoutOriginals(ctx, ids); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	byID := make(map[string]tenant.CatalogPatient, len(got))
	for _, r := range got {
		byID[r.ID] = r
	}
	out := &v1.BatchGetPatientsResponse{}
	for _, id := range ids {
		r, ok := byID[id]
		if !ok {
			continue
		}
		out.Patients = append(out.Patients, patientMessageHeld(d.Masked(), m, r, !clean[id]))
	}
	if m != nil {
		out.MaskNotice = m.notice()
	}
	c.done(d, st)
	return out, nil
}

// BatchGetStudies answers the studies of many stable ids.
func (s catalogService) BatchGetStudies(ctx context.Context, req *v1.BatchGetStudiesRequest) (*v1.BatchGetStudiesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.CatalogServiceBatchGetStudiesProcedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), batchDetails("study", req.GetIds()))
	if err != nil {
		return nil, err
	}
	ids, err := batchIDs("study", req.GetIds())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	got, err := p.CatalogStudiesByID(ctx, ids)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := describeStudies(ctx, p, got); err != nil {
		return nil, c.failIn(d, st, err)
	}
	m, err := c.maskFor(ctx, d, st, req.GetTenant())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	byID := make(map[string]tenant.CatalogStudy, len(got))
	for _, r := range got {
		byID[r.ID] = r
	}
	out := &v1.BatchGetStudiesResponse{}
	for _, id := range ids {
		r, ok := byID[id]
		if !ok {
			continue
		}
		out.Studies = append(out.Studies, studyMessageFor(d.Masked(), m, r))
	}
	if m != nil {
		out.MaskNotice = m.notice()
	}
	c.done(d, st)
	return out, nil
}
