// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/core/label"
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
	detailObjectPrefix = "object_prefix"
	detailMethod       = "method"
)

// maxObjectPrefixLength bounds object_prefix: the longest path of labels an
// entry's object holds (labelPath clips there).
const maxObjectPrefixLength = master.MaxAuditFieldLength - 8

// auditObjectPrefix returns an Invalid error naming field unless p is a
// path of one to three labels of the archive joined by "/" (patient,
// study, series) and at most maxObjectPrefixLength bytes: what an entry's
// object records for a request that named labels (labelPath), so a prefix
// that could match no such object, or would read as another range, is
// refused rather than answered empty.
func auditObjectPrefix(field, p string) error {
	if len(p) > maxObjectPrefixLength {
		return invalid(field, "is at most "+strconv.Itoa(maxObjectPrefixLength)+" bytes")
	}
	parts := strings.Split(p, "/")
	if len(parts) > 3 {
		return invalid(field, "is PATIENT, PATIENT/STUDY or PATIENT/STUDY/SERIES: at most three labels")
	}
	for _, l := range parts {
		if l == "" {
			return invalid(field, "is PATIENT, PATIENT/STUDY or PATIENT/STUDY/SERIES, with no empty label")
		}
		if label.Check(l) != nil {
			return invalid(field, "holds labels of the archive only, joined by \"/\"")
		}
	}
	return nil
}

// auditMethod returns the method a filter names as entries record it: the
// full name as given, or a short form "Service/Method" of an API method
// read as "/nopacs.v1.Service/Method". It returns an Invalid error naming
// field for a name past MaxAuditFieldLength or holding a byte that is not
// printable ASCII, which no entry's method holds.
func auditMethod(field, m string) (string, error) {
	if len(m) > master.MaxAuditFieldLength {
		return "", invalid(field, "is at most "+strconv.Itoa(master.MaxAuditFieldLength)+" bytes")
	}
	for i := 0; i < len(m); i++ {
		if m[i] < 0x20 || m[i] > 0x7e {
			return "", invalid(field, "is printable ASCII")
		}
	}
	if m != "" && !strings.HasPrefix(m, "/") && !strings.ContainsAny(m, ". ") && strings.Count(m, "/") == 1 {
		full := "/nopacs.v1." + m
		if len(full) > master.MaxAuditFieldLength {
			return "", invalid(field, "is at most "+strconv.Itoa(master.MaxAuditFieldLength)+" bytes")
		}
		return full, nil
	}
	return m, nil
}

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
var httpReads = []string{DICOMwebPattern, StudyLinkPattern, WADOURIPattern, StudyLinkWADOURIPattern, DownloadPattern, ExportPattern, PackagePattern, "GET /metrics"}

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
	if p := req.GetObjectPrefix(); p != "" {
		if err := auditObjectPrefix("object_prefix", p); err != nil {
			return nil, c.failIn(d, st, err)
		}
		filter.ObjectPrefix = p
	}
	if filter.Method, err = auditMethod("method", req.GetMethod()); err != nil {
		return nil, c.failIn(d, st, err)
	}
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
