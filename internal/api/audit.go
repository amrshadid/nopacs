// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/master"
)

// auditService is AuditService: the installation's log from the master, a
// tenant's from its own store.
type auditService struct{ c *core }

var _ nopacsv1connect.AuditServiceHandler = auditService{}

// filterTime returns a filter's time, the zero time for an absent one, or an
// Invalid error naming field for a timestamp that is not valid or that the
// logs cannot hold (master.ValidateTime: the years 1970 to 9999).
func filterTime(field string, ts *timestamppb.Timestamp) (time.Time, error) {
	if ts == nil {
		return time.Time{}, nil
	}
	if ts.CheckValid() != nil || master.ValidateTime(field, ts.AsTime()) != nil {
		return time.Time{}, invalid(field, "is a time between the years 1970 and 9999")
	}
	return ts.AsTime(), nil
}

// The details a listing of the log records of its two filters beside key,
// outcome and time.
const (
	detailExcludeReads = "exclude_reads"
	detailRequestID    = "request_id"
)

// readMethods returns the procedures the contract marks NO_SIDE_EFFECTS and
// the HTTP routes that read (httpReads), sorted: the done entries of these
// are the reads exclude_reads leaves out (AuditEntry.read). The list is read from the contract's descriptors, so
// a method added with that mark is a read without a list of its own here.
var readMethods = sync.OnceValue(func() []string {
	var out []string
	protoregistry.GlobalFiles.RangeFilesByPackage("nopacs.v1", func(fd protoreflect.FileDescriptor) bool {
		services := fd.Services()
		for i := range services.Len() {
			sd := services.Get(i)
			methods := sd.Methods()
			for j := range methods.Len() {
				if proc := "/" + string(sd.FullName()) + "/" + string(methods.Get(j).Name()); noSideEffects(proc) {
					out = append(out, proc)
				}
			}
		}
		return true
	})
	out = append(out, httpReads...)
	slices.Sort(out)
	return out
})

// httpReads are the server's HTTP routes that read, by the pattern their
// entries name as the method: GET is safe (RFC 9110 9.2.1), so a viewer's
// DICOMweb reads, a download, an export and a scrape of the metrics are
// reads as the contract's NO_SIDE_EFFECTS methods are.
var httpReads = []string{DICOMwebPattern, DownloadPattern, ExportPattern, "GET /metrics"}

// isRead reports whether e is the entry of a read that succeeded.
func isRead(e master.AuditEntry) bool {
	return e.Outcome == master.OutcomeDone && (noSideEffects(e.Method) || slices.Contains(httpReads, e.Method))
}

// ListAuditEntries answers a page of one log, newest first, filtered by key,
// outcome, time and request, without the reads that succeeded when asked.
// The listing records itself in the log it read.
func (s auditService) ListAuditEntries(ctx context.Context, req *v1.ListAuditEntriesRequest) (*v1.ListAuditEntriesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.AuditServiceListAuditEntriesProcedure)
	if err != nil {
		return nil, err
	}
	scope, err := scopeOf("scope", req.GetScope())
	if err != nil {
		return nil, c.fail(d, err)
	}
	// Every record of the request from here on goes to the log of its scope.
	st, err := c.sinkFor(ctx, d, scope, auditFilterDetails(req))
	if err != nil {
		return nil, err
	}
	var filter master.AuditFilter
	if req.GetKeyId() != "" {
		if err := keyID("key_id", req.GetKeyId()); err != nil {
			return nil, c.failIn(d, st, err)
		}
		filter.KeyID = req.GetKeyId()
	}
	outcome, ok := masterOutcome(req.GetOutcome())
	if !ok {
		return nil, c.failIn(d, st, invalid("outcome", "is done, refused, failed or unspecified for every outcome"))
	}
	filter.Outcome = outcome
	if filter.Since, err = filterTime("start_time", req.GetStartTime()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if filter.Until, err = filterTime("end_time", req.GetEndTime()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if !filter.Since.IsZero() && !filter.Until.IsZero() && !filter.Until.After(filter.Since) {
		return nil, c.failIn(d, st, invalid("end_time", "is after start_time"))
	}
	if err := text("request_id", req.GetRequestId(), 0, master.MaxAuditFieldLength); err != nil {
		return nil, c.failIn(d, st, err)
	}
	filter.RequestID = req.GetRequestId()
	if req.GetExcludeReads() {
		filter.ExcludeDoneMethods = readMethods()
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}

	var entries []master.AuditEntry
	var next string
	if st == nil {
		entries, next, err = c.master.ListAudit(ctx, filter, page)
		if err != nil {
			return nil, c.fail(d, listError(err, page.Cursor))
		}
	} else {
		entries, next, err = st.ListAudit(ctx, filter, page)
		if err != nil {
			return nil, c.failIn(d, st, listError(err, page.Cursor))
		}
	}
	c.done(d, st)
	out := &v1.ListAuditEntriesResponse{Entries: make([]*v1.AuditEntry, 0, len(entries)), NextPageToken: next}
	for _, e := range entries {
		out.Entries = append(out.Entries, entryMessage(e))
	}
	return out, nil
}
