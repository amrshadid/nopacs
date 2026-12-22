// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The audit details of an extra search attribute's add and removal, beside
// detailAttribute (its keyword) and detailJob.
const (
	// detailTag is the attribute's tag, (gggg,eeee) as PS3.6 writes it.
	detailTag = "tag"
	// detailExtraKind is its kind, as SearchAttribute.kind lists.
	detailExtraKind = "kind"
)

// maxExtraAttributeText bounds the text naming an extra attribute, as the
// store's own check does (tenant.SearchExtraAdd.Validate).
const maxExtraAttributeText = 128

// extraAttributeDetails are what the log keeps of a request naming an
// extra attribute by text: its keyword and tag when the text names one
// public attribute of the data dictionary (PS3.6), its kind when it may be
// an extra attribute (search.CheckExtra), the keyword alone for a sequence
// path; and "invalid" for text that names none, or names a private
// attribute by its creator's free text. The text a caller typed is never
// kept as it is: it is free until checked.
func extraAttributeDetails(text string) map[string]string {
	details := map[string]string{detailAttribute: invalidValue}
	if text == "" || len(text) > maxExtraAttributeText {
		return details
	}
	f, err := query.ParseField(text)
	if err != nil {
		return details
	}
	for _, s := range f.Path {
		if s.Creator != "" {
			return details
		}
	}
	details[detailAttribute] = clip(query.FieldString(f), maxExtraAttributeText)
	if f.Catalog == "" && len(f.Path) == 1 && !f.Indexed {
		details[detailTag] = tag.Tag(f.Path[0].Tag).String()
	}
	if x, err := search.CheckExtra(text); err == nil {
		details[detailExtraKind] = x.Kind
	}
	return details
}

// extraAttributeRequest is what the check records of a request naming an
// extra attribute: the keyword as its object, the details of
// extraAttributeDetails.
func extraAttributeRequest(text string) access.Request {
	r := access.Request{Details: extraAttributeDetails(text)}
	if kw := r.Details[detailAttribute]; kw != invalidValue {
		r.Object = kw
	}
	return r
}

// extraAttributeFacts are the facts of a change naming an extra attribute,
// as extraAttributeRequest records the check's.
func extraAttributeFacts(text string) access.Facts {
	r := extraAttributeRequest(text)
	return access.Facts{Object: r.Object, Details: r.Details}
}

// searchExtras returns the store's extra search attributes, or an Internal
// fault for one that keeps none: a mistake of the code, since every driver
// does.
func searchExtras(st tenant.Store) (tenant.SearchExtras, error) {
	se, ok := st.(tenant.SearchExtras)
	if !ok {
		return nil, fault.New(fault.Internal, "api: the tenant's store keeps no extra search attributes")
	}
	return se, nil
}

// AddSearchAttribute adds an extra attribute to the tenant's search, with
// the search backfill job that fills it for the series archived already.
// The job's runner is the server's.
func (s searchService) AddSearchAttribute(ctx context.Context, req *v1.AddSearchAttributeRequest) (*v1.AddSearchAttributeResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.SearchServiceAddSearchAttributeProcedure)
	if err != nil {
		return nil, err
	}
	facts := extraAttributeFacts(req.GetAttribute())
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), facts.Details)
	if err != nil {
		return nil, err
	}
	se, err := searchExtras(st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	id := c.newID()
	if master.ValidateID("job id", id) != nil {
		return nil, c.failWith(d, st, facts, fault.New(fault.Internal, "api: the id source made a job id that is not valid"))
	}
	// The entry is written with the change, before it is known whether a
	// job is made (only in a tenant that holds series, which the store reads
	// in the same transaction): it names the id the job is given, and the
	// store takes the detail out when it makes none. The entry of a failure,
	// which made none, names no job.
	facts.Details[detailJob] = id
	x, job, err := se.AddSearchExtra(ctx, tenant.SearchExtraAdd{JobID: id, Attribute: req.GetAttribute(), KeyID: callerKeyID(d), Now: c.now(), JobDetail: detailJob},
		changeEntry(d, facts), c.roleGuard(d, master.RoleAdmin))
	if err != nil {
		delete(facts.Details, detailJob)
		return nil, c.failWith(d, st, facts, err)
	}
	out := &v1.AddSearchAttributeResponse{Attribute: extraAttributeMessage(x.Extra)}
	if job.ID != "" {
		c.sendersChanged(req.GetTenant()) // a quiet tenant's job loops start the fill now
		out.Job = c.newJobViews(d, p, req.GetTenant()).message(ctx, job)
	}
	return out, nil
}

// RemoveSearchAttribute makes an extra attribute of the tenant's search
// removing, with the search backfill job that deletes its values and then
// the attribute.
func (s searchService) RemoveSearchAttribute(ctx context.Context, req *v1.RemoveSearchAttributeRequest) (*v1.RemoveSearchAttributeResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.SearchServiceRemoveSearchAttributeProcedure)
	if err != nil {
		return nil, err
	}
	facts := extraAttributeFacts(req.GetAttribute())
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), facts.Details)
	if err != nil {
		return nil, err
	}
	se, err := searchExtras(st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	if facts.Details[detailAttribute] == invalidValue {
		return nil, c.failWith(d, st, facts, invalid("attribute", "is a DICOM keyword or tag of at most 128 bytes"))
	}
	id := c.newID()
	if master.ValidateID("job id", id) != nil {
		return nil, c.failWith(d, st, facts, fault.New(fault.Internal, "api: the id source made a job id that is not valid"))
	}
	facts.Details[detailJob] = id
	job, err := se.RemoveSearchExtra(ctx, tenant.SearchExtraRemove{JobID: id, Attribute: req.GetAttribute(), KeyID: callerKeyID(d), Now: c.now()},
		changeEntry(d, facts), c.roleGuard(d, master.RoleAdmin))
	if err != nil {
		delete(facts.Details, detailJob) // a failure made no job
		return nil, c.failWith(d, st, facts, err)
	}
	c.sendersChanged(req.GetTenant()) // a quiet tenant's job loops start the removal now
	return &v1.RemoveSearchAttributeResponse{Job: c.newJobViews(d, p, req.GetTenant()).message(ctx, job)}, nil
}

// extraAttributeMessage returns an extra attribute as ListSearchAttributes
// lists it: multi-valued (a leaf holds when one value matches), never
// sortable, with no aliases; described by its name in the data dictionary
// (PS3.6) and with an example of its kind.
func extraAttributeMessage(x search.Extra) *v1.SearchAttribute {
	text := "An attribute the tenant added to its search, read from the series' file with the lowest SOP Instance UID."
	if f := x.Field(); len(f.Path) == 1 {
		t := tag.Tag(f.Path[0].Tag)
		if name := t.GetName(); name != "" {
			text = name + " " + t.String() + ": an attribute the tenant added to its search, read from the series' file with the lowest SOP Instance UID."
		}
	}
	return &v1.SearchAttribute{Field: x.Keyword, Ready: x.State == search.ExtraReady, Description: text, Kind: x.Kind,
		Example: extraExample(x.Kind), Multi: true, Extra: true, State: x.State}
}

// extraExample returns an example value of an extra attribute's kind, as a
// condition writes it.
func extraExample(kind string) string {
	switch kind {
	case search.KindNumber:
		return "1.5"
	case search.KindDate:
		return "2024-03-15"
	case search.KindTime:
		return "09:30:00"
	case search.KindDateTime:
		return "2024-03-15T09:30:00"
	case search.KindUID:
		return "1.2.826.0.1.3680043.8.498.1"
	case search.KindPersonName:
		return "Doe^Jane"
	case search.KindCode:
		return "YES"
	}
	return "IODINE"
}
