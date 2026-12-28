// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"maps"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/recall"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The details of the entries of a stream of files and of a download.
const (
	detailFiles = "instances"
	detailBytes = "bytes"
	detailEnded = "ended"
	// detailServedBy names the storages that served the reads, comma
	// separated in the order each first served: a replica's name when the
	// primary could not serve an instance.
	detailServedBy = "served_by"
)

// The messages of what ReadFiles finds missing.
const (
	messageNoReadPatient = "the tenant has no patient with this label"
	messageNoReadStudy   = "the tenant has no study with these labels"
)

// dataService is DataService: the archived bytes of a tenant's instances,
// streamed with each instance's place, length and SHA-256 from its series'
// manifest, so a client checks each as it reads it.
type dataService struct{ c *core }

var _ nopacsv1connect.DataServiceHandler = dataService{}

// position is a place in the order of ReadFiles: the folded labels of a
// study and a series, and an instance id, compared in that order, each in
// byte order (data.proto, ReadFiles).
type position struct {
	study, series, instance string
}

// readQuery is a ReadFilesRequest, checked.
type readQuery struct {
	patient, study, series, instance string
	// after is the position to resume after, or nil.
	after *position
	// announceOnly sends the markers and announcements alone.
	announceOnly bool
}

// labelField returns an Invalid error naming field unless s is a label.
func labelField(field, s string) error {
	if label.Check(s) != nil {
		return invalid(field, "is a label: 1 to 128 of A-Z, a-z, 0-9, \".\", \"_\" and \"-\"")
	}
	return nil
}

// readQueryOf checks a request: a patient, each level below given only
// with the levels above it, each label a label, an instance id a UID, and
// a start_after that names a position inside what is asked for.
func readQueryOf(r *v1.ReadFilesRequest) (readQuery, error) {
	q := readQuery{patient: r.GetPatientLabel(), study: r.GetStudyLabel(), series: r.GetSeriesLabel(),
		instance: r.GetInstanceId(), announceOnly: r.GetAnnounceOnly()}
	if q.patient == "" {
		return q, invalid("patient_label", "is required")
	}
	if err := labelField("patient_label", q.patient); err != nil {
		return q, err
	}
	if q.study != "" {
		if err := labelField("study_label", q.study); err != nil {
			return q, err
		}
	}
	if q.series != "" {
		if q.study == "" {
			return q, invalid("series_label", "is given only with study_label")
		}
		if err := labelField("series_label", q.series); err != nil {
			return q, err
		}
	}
	if q.instance != "" {
		if q.series == "" {
			return q, invalid("instance_id", "is given only with series_label")
		}
		if err := tenant.ValidateInstanceUID(q.instance); err != nil {
			return q, fieldOf("instance_id", err)
		}
	}
	if sa := r.GetStartAfter(); sa != nil {
		pos, err := positionOf(q, sa)
		if err != nil {
			return q, err
		}
		q.after = &pos
	}
	return q, nil
}

// positionOf checks start_after against the query q: each label it gives
// is the level q names or, where q names none, a label of its own, which
// it must then give; and an instance id is always given.
func positionOf(q readQuery, sa *v1.ReadPosition) (position, error) {
	level := func(field, got, named string) (string, error) {
		switch {
		case named != "" && got != "" && got != named:
			return "", invalid(field, "is empty or the level the request names")
		case named != "":
			return named, nil
		case got == "":
			return "", invalid(field, "is required when the request names no such level")
		}
		return got, labelField(field, got)
	}
	study, err := level("start_after.study_label", sa.GetStudyLabel(), q.study)
	if err != nil {
		return position{}, err
	}
	series, err := level("start_after.series_label", sa.GetSeriesLabel(), q.series)
	if err != nil {
		return position{}, err
	}
	if sa.GetInstanceId() == "" {
		return position{}, invalid("start_after.instance_id", "is required")
	}
	if err := tenant.ValidateInstanceUID(sa.GetInstanceId()); err != nil {
		return position{}, fieldOf("start_after.instance_id", err)
	}
	return position{study: label.Fold(study), series: label.Fold(series), instance: sa.GetInstanceId()}, nil
}

// exists answers NotFound unless the tenant holds the deepest level the
// query names.
func (q readQuery) exists(ctx context.Context, p tenant.Pipeline) error {
	switch {
	case q.instance != "":
		_, err := p.HeldInstance(ctx, label.Path{Patient: q.patient, Study: q.study, Series: q.series}, q.instance)
		if fault.KindOf(err) == fault.NotFound {
			// The series' own absence first, so the message says which.
			if _, serr := lookupSeries(ctx, p, label.Path{Patient: q.patient, Study: q.study, Series: q.series}); serr != nil {
				return serr
			}
			return fault.Wrap(fault.NotFound, err, messageNoInstance)
		}
		return err
	case q.series != "":
		_, err := lookupSeries(ctx, p, label.Path{Patient: q.patient, Study: q.study, Series: q.series})
		return err
	case q.study != "":
		_, err := p.CatalogStudy(ctx, q.patient, q.study)
		if fault.KindOf(err) == fault.NotFound {
			return relabeled(ctx, p, label.Path{Patient: q.patient, Study: q.study}, fault.Wrap(fault.NotFound, err, messageNoReadStudy))
		}
		return err
	}
	_, err := p.CatalogPatient(ctx, q.patient)
	if fault.KindOf(err) == fault.NotFound {
		return relabeled(ctx, p, label.Path{Patient: q.patient}, fault.Wrap(fault.NotFound, err, messageNoReadPatient))
	}
	return err
}

// ReadFiles streams the instances of an instance, a series, a study or a
// patient, as the contract says: each series' marker, then each instance's
// announcement and its bytes, checked against its manifest as they are
// sent; resumed after a position; the caller's key checked again while it
// is open; one audit entry when it opens and one when it ends.
func (s dataService) ReadFiles(ctx context.Context, req *v1.ReadFilesRequest, stream nopacsv1connect.DataServiceReadFilesServerStream) error {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.DataServiceReadFilesProcedure)
	if err != nil {
		return err
	}
	details := markDownload(readFilesDetails(req), downloadMarkOf(ctx))
	p, st, err := c.inTenant(ctx, d, req.GetTenant(), details)
	if err != nil {
		return err
	}
	// named holds what a later failure records of a request by id.
	var named access.Facts
	if id := req.GetId(); id != "" {
		levels := anyLevel
		if req.GetInstanceId() != "" {
			levels = seriesLevel
		}
		req = proto.CloneOf(req)
		if err := fillLabels(ctx, p, "id", &req.Id, &req.PatientLabel, &req.StudyLabel, &req.SeriesLabel, levels...); err != nil {
			return c.failIn(d, st, err)
		}
		named = namedByID(id, details, label.Path{Patient: req.GetPatientLabel(), Study: req.GetStudyLabel()})
		details = named.Details
	}
	q, err := readQueryOf(req)
	if err != nil {
		return c.failWith(d, st, named, err)
	}
	release, err := c.reads.Take(ownerOf(d))
	if err != nil {
		return c.failWith(d, st, named, err)
	}
	defer release()
	if err := q.exists(ctx, p); err != nil {
		return c.failWith(d, st, named, err)
	}
	if err := q.refuseOriginals(ctx, p, d); err != nil {
		return c.failWith(d, st, named, err)
	}
	ctx, stop := c.watchKey(ctx, d)
	defer stop()
	stores := c.newReadStores(p, req.GetTenant())
	defer stores.Close()
	// A masked key's stream holds no instance whose pixels are not known
	// clean (pixelGate). The stream has no way to say an instance is left
	// out, so the whole stream is refused with the first such instance's
	// reason, judged before the first message, as refuseOriginals judges
	// what was archived as received: refused once files were sent, the
	// stream could not be resumed past it.
	gate := c.pixelGateFor(d, st)
	if gate != nil && !q.announceOnly {
		judge := &fileReader{c: c, d: d, p: p, q: q, stores: stores, pixels: gate, judgeOnly: true,
			send: func(*v1.ReadFilesResponse) error { return nil }}
		if err := judge.run(ctx); err != nil {
			return c.failWith(d, st, named, err)
		}
	}

	c.record(d, st, master.OutcomeDone, "", access.Facts{Details: withDetails(details, map[string]string{detailStream: "opened"})})
	fr := &fileReader{c: c, d: d, p: p, q: q, stores: stores, pixels: gate, send: stream.Send}
	if !q.announceOnly {
		fr.bufs = [2][]byte{make([]byte, ChunkSize), make([]byte, ChunkSize)}
	}
	err = fr.run(ctx)
	end := func(how string) access.Facts {
		more := map[string]string{detailStream: "ended", detailEnded: how,
			detailFiles: strconv.FormatInt(fr.files, 10), detailBytes: strconv.FormatInt(fr.bytes, 10)}
		maps.Copy(more, servedDetails(stores))
		return access.Facts{Details: withDetails(details, more)}
	}
	if refusal, ok := refusedWhileOpen(ctx); ok {
		// Confirm recorded the refusal.
		return c.toAPI(d, refusal)
	}
	switch {
	case err == nil:
		c.record(d, st, master.OutcomeDone, "", end("complete"))
		return nil
	case ctx.Err() != nil:
		// The client went away, or the server is stopping: the stream ends
		// as the contract says a stream may, and is resumed by the client.
		c.record(d, st, master.OutcomeFailed, "the stream ended before its last instance: the client went away or the server stopped", end("canceled"))
		return ctx.Err()
	}
	return c.failWith(d, st, end(strings.ReplaceAll(fault.KindOf(err).String(), " ", "_")), err)
}

// fileReader walks what a ReadFiles request names, in the contract's order,
// and sends each message.
type fileReader struct {
	c *core
	// d is the request's decision, which an instance archived as received
	// is judged by before anything of it is sent (refuseAsReceived).
	d      access.Decision
	p      tenant.Pipeline
	q      readQuery
	stores *checkedread.Stores
	send   func(*v1.ReadFilesResponse) error
	// bufs are the two buffers of checkedread.CopyChecked; nil with announce_only.
	bufs [2][]byte
	// pixels judges each instance's pixels for a masked key, nil for a key
	// that is not masked; judgeOnly makes a pass that sends nothing and
	// only judges, which the stream makes before its first message.
	pixels    *pixelGate
	judgeOnly bool
	// files and bytes count the instances sent whole and their bytes.
	files, bytes int64
}

// run sends the patient's studies, or the one study named, in order of
// their folded labels.
func (r *fileReader) run(ctx context.Context) error {
	if r.q.study != "" {
		return r.study(ctx, r.q.study)
	}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		got, err := r.p.ListStudies(ctx, tenant.StudyFilter{PatientLabel: r.q.patient, Order: tenant.OrderLabel}, page)
		if err != nil {
			return err
		}
		for _, se := range got.Items {
			if r.q.after != nil && label.Fold(se.Label) < r.q.after.study {
				continue
			}
			if err := r.study(ctx, se.Label); err != nil {
				return err
			}
		}
		if got.Next == "" {
			return nil
		}
		page.Cursor = got.Next
	}
}

// study sends a study's series, or the one series named, in order of
// their folded labels.
func (r *fileReader) study(ctx context.Context, study string) error {
	if r.q.series != "" {
		series, err := lookupSeries(ctx, r.p, label.Path{Patient: r.q.patient, Study: study, Series: r.q.series})
		if err != nil {
			return err
		}
		return r.series(ctx, series)
	}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		got, err := r.p.ListSeries(ctx, tenant.SeriesFilter{PatientLabel: r.q.patient, StudyLabel: study, Order: tenant.OrderLabel}, page)
		if err != nil {
			return err
		}
		for _, sc := range got.Items {
			if a := r.q.after; a != nil && label.Fold(sc.StudyLabel) == a.study && label.Fold(sc.Label) < a.series {
				continue
			}
			if err := r.series(ctx, sc); err != nil {
				return err
			}
		}
		if got.Next == "" {
			return nil
		}
		page.Cursor = got.Next
	}
}

// series sends a series' marker and its instances in order of instance id,
// after the position to resume after when it lies in this series.
func (r *fileReader) series(ctx context.Context, sc tenant.CatalogSeries) error {
	path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
	after := ""
	if a := r.q.after; a != nil && label.Fold(sc.StudyLabel) == a.study && label.Fold(sc.Label) == a.series {
		after = a.instance
	}
	if err := r.send(&v1.ReadFilesResponse{Part: &v1.ReadFilesResponse_Series{Series: &v1.SeriesMarker{
		PatientLabel: sc.PatientLabel, StudyLabel: sc.StudyLabel, SeriesLabel: sc.Label,
		ManifestSha256: sc.ManifestSHA256.String(), InstanceCount: sc.Instances,
		SeriesId: sc.ID, StudyId: sc.StudyID, PatientId: sc.PatientID,
	}}}); err != nil {
		return err
	}
	if r.q.instance != "" {
		in, err := r.p.HeldInstance(ctx, path, r.q.instance)
		switch {
		case fault.KindOf(err) == fault.NotFound:
			// No longer held since the stream opened: nothing to send.
			return nil
		case err != nil:
			return err
		case in.SOPInstanceUID <= after:
			return nil
		}
		return r.instance(ctx, path, sc.SeriesUID, in)
	}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		held, next, err := r.p.ListHeldInstances(ctx, path, page)
		if err != nil {
			return err
		}
		for _, in := range held {
			if in.SOPInstanceUID <= after {
				continue
			}
			if err := r.instance(ctx, path, sc.SeriesUID, in); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}

// instance sends an instance's announcement and, unless only
// announcements are asked for, its bytes, read from its storage and
// checked against its manifest as they are sent. An instance a scrub
// marked is announced, and the stream then ends as data loss before any
// of its bytes: the announcement gives the client the instance's place,
// so a new call with start_after at it goes on past it, rather than
// stopping at it again. Unless a replica in step serves it: an instance
// whose primary cannot serve its bytes (marked, missing, not online, or a
// storage that does not answer) is read from the replica, checked as the
// primary's would be.
func (r *fileReader) instance(ctx context.Context, path label.Path, seriesUID string, in tenant.SeriesInstance) error {
	if err := refuseAsReceived(r.d, in); err != nil {
		// Before its announcement, whose SOP Instance UID is the sender's.
		return err
	}
	obj := checkedread.InstanceObject(in, seriesUID, path)
	marked := r.stores.Readable(ctx, obj)
	// An instance a scrub marked sends none of its bytes, so its pixels
	// need no judgment, and its header may not be readable.
	if r.pixels != nil && !r.q.announceOnly && marked == nil {
		if err := r.pixels.denied(ctx, r.stores.Source(obj).Store(), in); err != nil {
			return err
		}
	}
	if r.judgeOnly {
		return nil
	}
	if err := r.send(&v1.ReadFilesResponse{Part: &v1.ReadFilesResponse_File{File: &v1.ArchivedFile{
		InstanceId: in.SOPInstanceUID, SopInstanceUid: in.SOPInstanceUID,
		PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series,
		Key: in.Key, Offset: in.Offset, Length: in.Length, Sha256: in.ArchivedSHA256.String(),
	}}}); err != nil {
		return err
	}
	if r.q.announceOnly {
		r.files++
		return nil
	}
	if marked != nil {
		series := path.Patient + "/" + path.Study + "/" + path.Series
		return fault.Wrap(fault.DataLoss, marked, "an instance of the series "+series+
			" was found missing or damaged on its storage by a scrub or a read; it is announced and none of its bytes is sent: resume after it")
	}
	o, err := r.stores.Open(ctx, obj, in.Offset, in.Length)
	if err != nil {
		return instanceFailure(err, path)
	}
	defer func() { _ = o.Body.Close() }() // Only read from.
	var offset int64
	sum := in.ArchivedSHA256
	n, err := checkedread.CopyChecked(o.Body, in.Length, &sum, r.bufs, func(b []byte) error {
		err := r.send(&v1.ReadFilesResponse{Part: &v1.ReadFilesResponse_Chunk{Chunk: &v1.FileChunk{Offset: offset, Data: b}}})
		offset += int64(len(b))
		return err
	})
	r.bytes += n
	if err != nil {
		r.c.mismatched(ctx, func(ctx context.Context, err error) error { return r.stores.Mismatch(ctx, o, err) }, err)
		return instanceFailure(err, path)
	}
	r.files++
	return nil
}

// instanceFailure returns the error of reading an instance's bytes: one
// missing from its storage, or whose bytes are not what its manifest
// records, is data loss, and its message names the series, never the
// instance, whose id is an identifier as received; a storage that fails
// otherwise is the storage not answering, and the client resumes. An error
// of the stream itself (the client went away) passes as it is.
func instanceFailure(err error, path label.Path) error {
	series := path.Patient + "/" + path.Study + "/" + path.Series
	switch {
	case errors.Is(err, blob.ErrNotOnline):
		return notOnline(err, "an instance of the series "+series+" cannot be read")
	case fault.KindOf(err) == fault.NotFound:
		return fault.Wrap(fault.DataLoss, err, "an instance of the series "+series+" is missing from its storage")
	case errors.Is(err, checkedread.ErrMarked):
		return fault.Wrap(fault.DataLoss, err, "an instance of the series "+series+" was found damaged on its storage by a scrub or a read; none of its bytes is sent")
	case checkedread.Mismatched(err):
		return fault.Wrap(fault.DataLoss, err, "an instance of the series "+series+" does not match the series' manifest; the bytes of it already sent are not to be kept")
	case isFault(err):
		return storageFailure(err, "an instance of the series "+series+" cannot be read; resume after the last instance received whole")
	}
	return err
}

// reasonNotOnline is the reason of an object its storage holds in a tier
// it cannot read at once (access.proto, the unavailable kind): the
// message starts with it, so a client that reads only the message, a
// plain HTTP download's among them, can tell it from a storage that does
// not answer. fault's table of reasons holds the word.
const reasonNotOnline = fault.ReasonNotOnline

// notOnline is a read of an object its storage cannot read at once (an S3
// object in an archive storage class, blob.ErrNotOnline): unavailable,
// never not found or data loss, since the bytes are neither missing nor
// damaged. "not_online" is the word the scrub's tally and a job's failure
// use for the same case.
//
// When the read learned the object's recall (checkedread.NotOnline), the
// answer carries it as the reason's metadata "recall_state" (none,
// requested, in_progress, failed), and a retry delay of the recall
// worker's poll only while a recall is requested or in progress: waiting
// then brings the bytes back, and otherwise it brings nothing, so the
// message says so rather than asking for a retry (access.proto). A read
// that could not learn it is marked by the reason alone.
func notOnline(err error, message string) error {
	var no *checkedread.NotOnline
	if !errors.As(err, &no) {
		return fault.Wrap(fault.Unavailable, err, reasonNotOnline+": "+message+
			": its storage holds it in a tier it cannot read at once (not_online); it is neither missing nor damaged, and reads again once it is back online")
	}
	meta := map[string]string{"recall_state": no.RecallState}
	if no.Waiting() {
		return codes.WithReason(fault.Wrap(fault.Unavailable, err, reasonNotOnline+": "+message+
			": its storage holds it in a tier it cannot read at once (not_online); a recall of it runs, so it reads again once the recall brings it back online"),
			reasonNotOnline, meta, recall.DefaultPoll)
	}
	return codes.WithReason(fault.Wrap(fault.Unavailable, err, reasonNotOnline+": "+message+
		": its storage holds it in a tier it cannot read at once (not_online); it is neither missing nor damaged, and reads again once it is back online, after a recall"),
		reasonNotOnline, meta, 0)
}

// isFault reports whether err carries a fault kind: an error of this
// server's packages, a storage's among them, as opposed to one of the RPC
// library's stream.
func isFault(err error) bool {
	var f *fault.Error
	return errors.As(err, &f)
}
