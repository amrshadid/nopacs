// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/matching"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/send"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// RetrieveRequest is one C-MOVE (PS3.4 C.4.2) or C-GET (C.4.3).
type RetrieveRequest struct {
	Request
	// Get says it is a C-GET, sent back on the requestor's association; a
	// C-MOVE otherwise.
	Get bool
	// Destination is a C-MOVE's Move Destination (0000,0600), the AE title
	// of the sender it sends to.
	Destination string
}

// op returns the request's operation as its audit entry names it.
func (r RetrieveRequest) op() string {
	if r.Get {
		return opGet
	}
	return opMove
}

// Item is one instance a retrieve sends: the identity of its C-STORE, in
// the transfer syntax it is stored in, the opener of its stored data set,
// and what to call with how its sub-operation ended.
type Item struct {
	// SOPClassUID, SOPInstanceUID and TransferSyntaxUID are the instance's.
	SOPClassUID, SOPInstanceUID, TransferSyntaxUID string
	// Open opens the data set as stored, after its file meta information,
	// checked as it is read; the reader is always closed. asStored says the
	// association it goes on accepted a context of its class in its stored
	// syntax, so it is sent as stored and streamed; false, that the library
	// decodes or re-encodes it, reading it whole. It is read for a C-GET
	// only: a C-MOVE's destination is seen by the library alone.
	Open func(ctx context.Context, asStored bool) (io.ReadCloser, error)
	// Done records the outcome of the instance's sub-operation, as the DICOM
	// library reports it once for every item it took (RetrieveItem.Done).
	Done func(Outcome)
}

// Outcome is how the sub-operation of one instance ended.
type Outcome struct {
	// NotSent is why the peer gave no status; Answered when it gave one.
	NotSent NotSent
	// Status is the peer's C-STORE status, when it answered.
	Status uint16
	// TransferSyntaxUID is the syntax the instance went out in: its stored
	// one, or the one it was decoded or re-encoded in; empty when nothing
	// was sent.
	TransferSyntaxUID string
}

// NotSent is why an instance's sub-operation has no status of its peer.
type NotSent int

// The reasons.
const (
	// Answered: the peer answered the C-STORE; Outcome.Status says how.
	Answered NotSent = iota
	// NoContext: the peer accepted no presentation context the instance
	// could go on, for its class in its syntax or in one it could be
	// decoded or re-encoded in.
	NoContext
	// Undecodable: its stored syntax is one the library does not decode
	// (a video syntax, or JPEG XL using a coding feature it refuses), and
	// the peer accepted no context of it.
	Undecodable
	// DestinationUnreachable: a C-MOVE's destination could not be
	// associated with.
	DestinationUnreachable
	// Canceled: the requestor's C-CANCEL came before it was sent.
	Canceled
	// RequestorGone: the requestor's association ended before it was sent.
	RequestorGone
	// SendFailed: anything else: its bytes could not be opened, read or
	// re-encoded, or the connection failed.
	SendFailed
)

// The C-STORE statuses an outcome is counted by.
const (
	// storeSuccess is Success.
	storeSuccess uint16 = 0x0000
	// storeWarning is the general warning (PS3.7 C.4); B000 to BFFF are
	// warnings too (PS3.4 B.2.3).
	storeWarning uint16 = 0x0001
)

// warning reports whether a C-STORE status is a warning.
func warning(status uint16) bool { return status == storeWarning || status&0xF000 == 0xB000 }

// Context is a SOP class in one transfer syntax, as stored: a presentation
// context a C-MOVE proposes (PS3.8 9.3.2.2).
type Context struct {
	SOPClassUID, TransferSyntaxUID string
}

// Retrieval is a retrieve planned: what it will send, before anything is.
type Retrieval struct {
	// Contexts is every distinct pair of SOP class and transfer syntax
	// among the instances, in the order met.
	Contexts []Context
	// Destination is a C-MOVE's sender; the zero sender for a C-GET.
	Destination tenant.Sender
	// Transcode lets the DICOM library decode or re-encode an instance for
	// a peer that accepted no context of its stored syntax
	// (RetrievePlan.Transcode); the archive's copy is never changed. Set
	// for every C-GET, whose instance too large for it is refused as it
	// is opened, from the requestor's accepted contexts; and for a C-MOVE
	// only when no instance is past transcode.max-bytes, since which
	// context its destination accepts is not seen before an instance is
	// read.
	Transcode bool

	s     *Service
	r     RetrieveRequest
	p     tenant.Pipeline
	level matching.Level
	items []planned
	bytes int64
	// transcodeMax is transcode.max-bytes as the plan read it.
	transcodeMax int64
}

// Count is how many instances it sends.
func (rv *Retrieval) Count() int { return len(rv.items) }

// planned is one instance of a plan.
type planned struct {
	path          label.Path
	seriesUID     string
	in            tenant.SeriesInstance
	class, syntax string
	// decoded is the size of its pixels decoded, as its metadata line's
	// image attributes give it; zero when they do not.
	decoded int64
}

// held is the memory the instance takes when the library reads it whole
// to decode or re-encode it: the larger of its stored bytes and its pixels
// decoded.
func (pl planned) held() int64 { return max(pl.in.Size, pl.decoded) }

// Plan plans a C-MOVE or C-GET: the instances the identifier names, at the
// level it names, each with the SOP class and transfer syntax it is stored
// in, read from its series' metadata file. It refuses, before anything is
// read, a caller not permitted, an identifier the model does not allow
// (A900), a C-MOVE destination the receiver's block does not list (A801),
// and, once listed, a retrieve of more than qr.max-matches instances
// (A700). A plan refused, or of nothing, is recorded in the audit as a
// read; a plan that is run is recorded with its job (Run).
func (s *Service) Plan(ctx context.Context, r RetrieveRequest) (*Retrieval, error) {
	rv, err := s.plan(ctx, r)
	err = s.commented(ctx, err)
	if err != nil || rv.Count() == 0 {
		level := matching.Level("")
		if rv != nil {
			level = rv.level
		}
		outcome, reason := outcomeOf(err)
		if p, perr := s.cfg.Store(); perr == nil {
			s.cfg.Audit(p, s.entry(r.Request, r.op(), level, outcome, reason, map[string]string{detailInstances: "0"}))
			s.report(p, r.Request, r.op(), err)
		}
	}
	return rv, err
}

// plan does Plan's work.
func (s *Service) plan(ctx context.Context, r RetrieveRequest) (*Retrieval, error) {
	q, err := r.block(r.op())
	if err != nil {
		return nil, err
	}
	id, err := prepare(r.Identifier, r.Model, matching.OperationRetrieve)
	if err != nil {
		return nil, err
	}
	level := id.level
	p, err := s.store()
	if err != nil {
		return nil, err
	}
	if err := s.checkCaller(ctx, p, r.Caller, r.op()); err != nil {
		return nil, err
	}
	rv := &Retrieval{s: s, r: r, p: p, level: level}
	if !r.Get {
		if rv.Destination, err = destination(ctx, p, q, r.Destination); err != nil {
			return rv, err
		}
	}
	keys, _, err := keysOf(id.ds)
	if err != nil {
		return rv, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: "the identifier cannot be read"}
	}
	if err := retrieveKeys(keys); err != nil {
		return rv, err
	}
	max, err := s.cfg.Settings(p).QRMaxMatches(ctx)
	if err != nil {
		return rv, err
	}
	hide := !q.AllowIdentified
	tooMany := &Refusal{Status: StatusOutOfResources, Comment: "more than " + strconv.Itoa(max) + " instances; retrieve a narrower level"}
	seriesList, err := seriesOf(ctx, p, hide, keys, s.cfg.Now(), max, tooMany)
	if err != nil {
		return rv, err
	}
	// A Patient ID in a Study Root retrieve (Slicer sends one) is no key of
	// the model there: it is checked against the patient of what the
	// identifier names, and a mismatch refused, never ignored.
	if id.patientID != "" {
		for _, sc := range seriesList {
			if sc.series.PatientLabel != id.patientID {
				return rv, &Refusal{Status: StatusIdentifierDoesNotMatch, Comment: "Patient ID (0010,0020) is not the patient of what the identifier names"}
			}
		}
	}
	// At the image level the identifier names the instances by their SOP
	// Instance UIDs, one or a list (C.4.2.1.4.1).
	var only map[string]bool
	if level == matching.LevelImage {
		only = map[string]bool{}
		for _, k := range keys {
			if uint32(k.Tag()) == tagSOPInstanceUID {
				for _, v := range k.Values() {
					for _, u := range strings.Split(v.Text, `\`) {
						only[strings.TrimSpace(u)] = true
					}
				}
			}
		}
	}
	rv.transcodeMax, _ = s.cfg.Reads.DecodeBounds()
	stores := s.cfg.Stores(p)
	defer stores.Close()
	seen := map[Context]bool{}
	for _, sc := range seriesList {
		lines, err := s.readLines(ctx, stores, sc.series)
		if err != nil {
			return rv, err
		}
		path := label.Path{Patient: sc.series.PatientLabel, Study: sc.series.StudyLabel, Series: sc.series.Label}
		err = eachInstance(ctx, p, sc.series, func(in tenant.SeriesInstance) error {
			if (hide && in.Profile.IsZero()) || (only != nil && !only[in.SOPInstanceUID]) {
				return nil
			}
			if len(rv.items) >= max {
				return tooMany
			}
			line := lines[in.SOPInstanceUID]
			it := planned{path: path, seriesUID: sc.series.SeriesUID, in: in, class: line.sopClass, syntax: line.syntax, decoded: line.decoded}
			if it.class == "" || it.syntax == "" {
				// A line written without its data set, or before the
				// transfer syntax was recorded: the file's own meta
				// information says what it is.
				if it.class, it.syntax, err = s.metaOf(ctx, stores, it); err != nil {
					return err
				}
			}
			if it.decoded == 0 && compress.IsEncapsulated(it.syntax) {
				// A compressed instance's stored size says nothing of its
				// pixels decoded, which a line written without its data set
				// does not record: its header says.
				it.decoded = s.decodedOf(ctx, stores, in)
			}
			c := Context{SOPClassUID: it.class, TransferSyntaxUID: it.syntax}
			if c.SOPClassUID != "" && !seen[c] {
				seen[c] = true
				rv.Contexts = append(rv.Contexts, c)
			}
			rv.items = append(rv.items, it)
			rv.bytes += in.Size
			return nil
		})
		if err != nil {
			return rv, err
		}
	}
	rv.Transcode = !q.TranscodeNever && transcodes(r.Get, rv.items, rv.transcodeMax)
	return rv, nil
}

// transcodes reports whether a retrieve may have the library decode or
// re-encode its instances: a C-GET always, each instance too large for it
// refused as it is opened (Item.Open); a C-MOVE only when none is larger
// than most, since the destination's accepted contexts are the library's
// alone and an instance's open cannot tell whether it will be read whole.
// A move with a larger instance sends each as stored, or fails it, as
// before transcoding was possible.
func transcodes(get bool, items []planned, most int64) bool {
	if get {
		return true
	}
	for _, it := range items {
		if it.held() > most {
			return false
		}
	}
	return true
}

// retrieveKeys refuses a retrieve identifier whose unique keys do not each
// name exact values: a C-MOVE or C-GET names what it retrieves by the unique
// keys of its level and those above, each one value, the key of its level a
// list of UIDs at most, and Patient ID always one value (PS3.4 C.2.2.1.1,
// C.4.2.1.4.1); no wildcard, range or universal key, which would let one
// request name every patient of the tenant. It is the status of an
// identifier its information model does not allow, A900 (C.4.2.1.5).
func retrieveKeys(keys []matching.Key) error {
	for _, k := range keys {
		t := uint32(k.Tag())
		var ok bool
		switch t {
		case tagPatientID:
			ok = k.Kind() == matching.KeySingle
		case tagStudyInstanceUID, tagSeriesInstanceUID, tagSOPInstanceUID:
			ok = k.Kind() == matching.KeySingle || k.Kind() == matching.KeyUIDList
			for _, v := range k.Values() {
				ok = ok && !strings.ContainsAny(v.Text, "*?")
			}
		default:
			continue
		}
		if !ok {
			return &Refusal{Status: StatusIdentifierDoesNotMatch,
				Comment: keywordOf(t) + " of a retrieval is an exact value or a list of UIDs, not a pattern or universal"}
		}
	}
	return nil
}

// keywordOf names one of the unique keys.
func keywordOf(t uint32) string {
	switch t {
	case tagPatientID:
		return "PatientID"
	case tagStudyInstanceUID:
		return "StudyInstanceUID"
	case tagSeriesInstanceUID:
		return "SeriesInstanceUID"
	}
	return "SOPInstanceUID"
}

// metaOf reads an instance's SOP class and transfer syntax from its file's
// meta information, under a read slot. An instance that cannot be read is
// planned with neither: its sub-operation fails alone when it is sent.
func (s *Service) metaOf(ctx context.Context, stores send.Storages, it planned) (string, string, error) {
	release, err := s.cfg.Reads.Take(s.owner())
	if err != nil {
		return "", "", &Refusal{Status: StatusOutOfResources, Comment: "too many reads open; try again later"}
	}
	defer release()
	st, err := send.OpenStored(ctx, stores, it.path, it.in, s.log)
	if err != nil {
		return "", "", nil
	}
	defer func() { _ = st.Close() }()
	return st.SOPClassUID, st.TransferSyntaxUID, nil
}

// destination returns the sender of the receiver's block whose called AE
// title is the Move Destination, or the refusal A801: a C-MOVE goes only to
// a sender a person listed, never to an address the caller names.
func destination(ctx context.Context, p tenant.Pipeline, q *tenant.QueryRetrieve, ae string) (tenant.Sender, error) {
	ae = strings.TrimSpace(ae)
	for _, name := range q.Destinations {
		s, err := p.Sender(ctx, name)
		switch {
		case fault.KindOf(err) == fault.NotFound:
			continue
		case err != nil:
			return tenant.Sender{}, err
		}
		if s.Type == tenant.SenderDIMSE && s.DIMSE.CalledAETitle == ae {
			// Checked again at each move: a sender's mark cleared after the
			// block was set leaves data archived as received nowhere to go.
			if q.AllowIdentified && !s.AllowIdentified {
				return tenant.Sender{}, &Refusal{Status: StatusMoveDestinationUnknown, Comment: "the move destination may not receive data archived as received"}
			}
			if !s.Enabled {
				return tenant.Sender{}, &Refusal{Status: StatusOutOfResourcesSubOperations, Comment: "the move destination is disabled"}
			}
			return s, nil
		}
	}
	return tenant.Sender{}, &Refusal{Status: StatusMoveDestinationUnknown, Comment: "move destination unknown"}
}

// Destination returns the sender a C-MOVE of the caller to the receiver
// sends to: the one of the block whose called AE title is ae, or the
// refusal of a caller or a destination the block does not list. The
// DICOM library asks it for the association it opens (PS3.4 C.4.2.1.3).
func (s *Service) Destination(ctx context.Context, receiver tenant.Receiver, caller Caller, ae string) (tenant.Sender, error) {
	q := receiver.DIMSE.QueryRetrieve
	if q == nil || !q.Move || !q.Admits(caller.CallingAE, caller.Address, caller.CertificateSHA256) || (q.RequireTLS && !caller.TLS) {
		return tenant.Sender{}, &Refusal{Status: StatusUnableToProcess, Comment: commentNotPermitted}
	}
	p, err := s.store()
	if err != nil {
		return tenant.Sender{}, err
	}
	return destination(ctx, p, q, ae)
}

// FailStale fails every retrieve of the receiver its database still holds
// as running, with their events and audit entries: the receiver's listener
// is starting and runs none, so each was cut short by a stop. A database
// not ready is left for the next start.
func (s *Service) FailStale(ctx context.Context, receiver string) {
	p, err := s.cfg.Store()
	if err != nil {
		return
	}
	s.failStale(ctx, p, receiver)
}

// failStale fails the receiver's running retrieves in p, logging the
// outcome.
func (s *Service) failStale(ctx context.Context, p tenant.Pipeline, receiver string) {
	n, err := p.FailQRJobs(ctx, receiver, tenant.JobReasonQRStopped, s.cfg.Now(), s.staleEntry)
	switch {
	case err != nil:
		s.log.Warn("qr: the retrieves a stop cut short could not be failed", "kind", fault.KindOf(err).String())
	case n > 0:
		s.log.Info("qr: retrieves a stop cut short were failed", "jobs", n)
	}
}

// FailOrphaned fails the running retrieves of every receiver of the tenant
// that cannot be running one: removed, disabled, or no longer answering a
// C-MOVE or C-GET. Such a receiver's listener never starts again to fail
// them (FailStale), so the server does it as the tenant's reception starts.
// A receiver that still answers retrieves is left to its own listener,
// which may be running one now.
func (s *Service) FailOrphaned(ctx context.Context) {
	p, err := s.cfg.Store()
	if err != nil {
		return
	}
	names, err := p.QRJobReceivers(ctx)
	if err != nil {
		s.log.Warn("qr: the receivers of running retrieves could not be read", "kind", fault.KindOf(err).String())
		return
	}
	for _, name := range names {
		r, err := p.Receiver(ctx, name)
		switch {
		case err != nil && fault.KindOf(err) != fault.NotFound:
			s.log.Warn("qr: a receiver of running retrieves could not be read", "kind", fault.KindOf(err).String())
			continue
		case err == nil && servesRetrieves(r):
			continue
		}
		s.failStale(ctx, p, name)
	}
}

// servesRetrieves reports whether r runs a listener that may be answering
// a C-MOVE or C-GET now.
func servesRetrieves(r tenant.Receiver) bool {
	q := r.DIMSE.QueryRetrieve
	return r.Enabled && r.Type == tenant.ReceiverDIMSE && q != nil && (q.Move || q.Get)
}

// staleEntry is the audit entry of a retrieve ended failed because its
// receiver stopped under it: the entry its own run never wrote, with what
// its job recorded (the caller, the destination, the level and the counts;
// the identifier's keys are not kept).
func (s *Service) staleEntry(j tenant.QRJob) master.AuditEntry {
	op := opMove
	if j.Job.Kind == tenant.JobQRGet {
		op = opGet
	}
	d := map[string]string{detailCallingAE: j.CallingAE, detailJob: j.Job.ID, detailInstances: strconv.FormatInt(j.Job.Counts.Instances, 10),
		detailSent: strconv.FormatInt(j.Job.Counts.InstancesSent, 10), detailWarned: strconv.FormatInt(j.Job.Counts.InstancesWarned, 10),
		detailRefused: strconv.FormatInt(j.Job.Counts.InstancesRefused, 10)}
	if j.Level != "" {
		d[detailLevel] = j.Level
	}
	if j.Destination != "" {
		d[detailDestination] = j.Destination
	}
	return master.AuditEntry{ID: s.cfg.NewID(), Time: s.cfg.Now().UTC().Truncate(time.Microsecond), RemoteAddress: j.Address,
		Method: op, TenantName: s.cfg.Tenant, Object: j.Job.Receiver, Outcome: master.OutcomeFailed, Reason: tenant.JobReasonQRStopped,
		Details: d}
}

// stateOf returns how a retrieve that sent (the peer accepted, with a
// warning or not) and refused what it did of planned ends: canceled when
// the requestor canceled it, failed when its receiver stopped or nothing
// was sent, partial when some instances failed or were never sent, done
// when every one was sent.
func stateOf(planned, sent, refused int64, canceled, stopped bool) (tenant.JobState, string) {
	switch {
	case stopped:
		return tenant.JobFailed, tenant.JobReasonQRStopped
	case canceled:
		return tenant.JobCanceled, tenant.JobReasonCanceled
	case sent == planned:
		return tenant.JobDone, ""
	case sent == 0:
		return tenant.JobFailed, tenant.JobReasonQRNotSent
	case sent+refused < planned:
		return tenant.JobPartial, tenant.JobReasonQRNotSent
	}
	return tenant.JobPartial, ""
}

// auditOf returns the audit outcome of a retrieve's job that ended in
// state.
func auditOf(state tenant.JobState) master.Outcome {
	if state == tenant.JobFailed {
		return master.OutcomeFailed
	}
	return master.OutcomeDone
}
