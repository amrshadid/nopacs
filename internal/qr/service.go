// SPDX-License-Identifier: Apache-2.0

package qr

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The DIMSE statuses a Query/Retrieve operation is refused with (PS3.4
// C.4.1.1.4, C.4.2.1.5, C.4.3.1.4).
const (
	// StatusOutOfResources is A700: a C-FIND past qr.max-matches, or a
	// retrieve that would plan more.
	StatusOutOfResources uint16 = 0xA700
	// StatusOutOfResourcesSubOperations is A702: a retrieve past
	// qr.max-retrieves, or one whose sub-operations cannot be performed.
	StatusOutOfResourcesSubOperations uint16 = 0xA702
	// StatusMoveDestinationUnknown is A801: a C-MOVE destination the
	// receiver's block, or the caller's own rule of it, does not list.
	StatusMoveDestinationUnknown uint16 = 0xA801
	// StatusUnableToProcess is C000: a caller not permitted, or a request
	// the archive cannot answer now.
	StatusUnableToProcess uint16 = 0xC000
	// StatusIdentifierDoesNotMatch is A900: an identifier the model does
	// not allow, or a value its attribute cannot take.
	StatusIdentifierDoesNotMatch uint16 = 0xA900
)

// Refusal is the end of a Query/Retrieve operation with a failure status
// and an Error Comment (0000,0902). The DICOM library finds its status by
// its DIMSEStatus method and sends Error as the comment, cut to 64
// characters of the default repertoire; a comment never holds a value of
// the identifier.
type Refusal struct {
	// Status is the DIMSE status.
	Status uint16
	// Comment says why, in fixed words.
	Comment string
	// refusal is the kind of a refused attempt the event qr_refused
	// reports; empty for a refusal of what was asked, not of who asked.
	refusal tenant.QRRefusal
	// reason is what the operation's audit entry says in place of Comment,
	// when the caller is not told it; empty for the same.
	reason string
}

// audited returns why, as an audit entry records it.
func (r *Refusal) audited() string {
	if r.reason != "" {
		return r.reason
	}
	return r.Comment
}

// Error returns the comment.
func (r *Refusal) Error() string { return r.Comment }

// DIMSEStatus returns the status the final response carries.
func (r *Refusal) DIMSEStatus() uint16 { return r.Status }

// commentNotPermitted is the Error Comment of a caller the block does not
// list: the same whatever the receiver holds, so it learns nothing.
const commentNotPermitted = "not permitted"

// Settings reads the settings a Query/Retrieve operation applies on the
// tenant (settingvalue.Tenant is one).
type Settings interface {
	// QRMaxMatches is qr.max-matches.
	QRMaxMatches(ctx context.Context) (int, error)
	// QRMaxRetrieves is qr.max-retrieves.
	QRMaxRetrieves(ctx context.Context) (int, error)
	// FailuresKept is job.failures-kept.
	FailuresKept(ctx context.Context) (int, error)
	// QRCallerAssociations is qr.caller-associations.
	QRCallerAssociations(ctx context.Context) (int, error)
	// QRCallerFindsPerMinute is qr.caller-finds-per-minute.
	QRCallerFindsPerMinute(ctx context.Context) (int, error)
	// HeaderLimit is receiver.header-limit in bytes: the most one file's
	// header is read at, when an answer needs a value its series' metadata
	// line omitted for its length.
	HeaderLimit(ctx context.Context) (int64, error)
}

// Config is what a Service is made from.
type Config struct {
	// Tenant names the tenant.
	Tenant string
	// Store returns the tenant's database now; one not ready is refused as
	// unavailable.
	Store func() (tenant.Pipeline, error)
	// Stores opens the storages of the tenant's database for a read, each
	// once, turning to a replica in step when a primary cannot serve.
	Stores func(p tenant.Pipeline) *checkedread.Stores
	// Reads is the server's count of reads of archived bytes open.
	Reads *checkedread.Slots
	// Settings reads the tenant's settings.
	Settings func(p tenant.Pipeline) Settings
	// Audit hands a read's audit entry to the server's writer of entries
	// in batches, which never blocks and may drop it under load.
	Audit func(p tenant.Pipeline, e master.AuditEntry)
	// AuditEmpty is Audit for a C-FIND that ended normally and matched
	// nothing, which may be counted with the same one asked just before
	// instead of written; query is the digest that says it is the same
	// (querydigest.Of), to be kept in memory only. Nil writes each through
	// Audit.
	AuditEmpty func(p tenant.Pipeline, e master.AuditEntry, query [sha256.Size]byte)
	// NewID makes ids for jobs and audit entries.
	NewID func() string
	// Now is the clock.
	Now func() time.Time
	// Stopping reports whether the receiver's listener is stopping, so a
	// retrieve cut short then is recorded as stopped, not canceled.
	Stopping func() bool
	// Logger receives fixed phrases only; nil discards.
	Logger *slog.Logger
}

// Service answers the Query/Retrieve requests of one receiver. It is safe
// for concurrent use.
type Service struct {
	cfg Config
	log *slog.Logger

	mu sync.Mutex
	// running counts the retrieves running now, against qr.max-retrieves.
	running int
	// callers are the per-caller counts (callers.go).
	callers callers
	// queue holds the events of refusals waiting for writeEvents; writing
	// says it runs; dropped counts those the full queue turned away.
	queue   chan queued
	writing bool
	dropped int64

	seams seams
}

// seams are what a test changes (export_test.go).
type seams struct {
	// closeWait bounds how long a retrieve waits after its last item for
	// the library's outcome of each item it took; zero is closeWait.
	closeWait time.Duration
	// decodeWait bounds the wait for a place among the server's transcodes;
	// zero is decodeWait.
	decodeWait time.Duration
	// sweepEvery, when not zero, is how often refusals waiting are swept.
	sweepEvery time.Duration
}

// New checks cfg and returns a service.
func New(cfg Config) (*Service, error) {
	switch {
	case cfg.Store == nil, cfg.Stores == nil, cfg.Settings == nil, cfg.NewID == nil:
		return nil, fault.New(fault.Internal, "a Query/Retrieve service is given no store, storages, settings or ids")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Audit == nil {
		cfg.Audit = func(tenant.Pipeline, master.AuditEntry) {}
	}
	if cfg.AuditEmpty == nil {
		audit := cfg.Audit
		cfg.AuditEmpty = func(p tenant.Pipeline, e master.AuditEntry, _ [sha256.Size]byte) { audit(p, e) }
	}
	if cfg.Stopping == nil {
		cfg.Stopping = func() bool { return false }
	}
	if cfg.Reads == nil {
		cfg.Reads = &checkedread.Slots{}
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{cfg: cfg, log: log, queue: make(chan queued, eventQueue)}, nil
}

// Caller is who asked: the Calling AE Title, the address the association
// came from, and over TLS the certificate it proved itself with.
type Caller struct {
	// CallingAE is the Calling AE Title, without padding.
	CallingAE string
	// Address is the caller's IP address; Port its port.
	Address netip.Addr
	Port    uint16
	// TLS says the association runs over TLS.
	TLS bool
	// CertificateSHA256 is the SHA-256 of the leaf of the certificate
	// chain the receiver verified, in lowercase hexadecimal; empty for
	// none.
	CertificateSHA256 string
}

// addrPort returns the caller's address and port as an entry records it.
func (c Caller) addrPort() string {
	if !c.Address.IsValid() {
		return ""
	}
	return netip.AddrPortFrom(c.Address, c.Port).String()
}

// Request is one C-FIND, or the query of a C-MOVE or C-GET.
type Request struct {
	// Receiver is the receiver as its listener runs it.
	Receiver tenant.Receiver
	// Model is the information model the request's SOP class names.
	Model matching.Model
	// Identifier is the request's identifier.
	Identifier *dataset.Dataset
	// Agreed is what a C-FIND's association agreed to by Extended
	// Negotiation; a retrieve has none.
	Agreed Agreed
	// Caller is who asked.
	Caller Caller
}

// block returns the receiver's Query/Retrieve block and the rule of it that
// decides for the caller (tenant.QueryRetrieve.Rule), or the refusal of a
// caller it does not admit, of a model it does not answer, or of a receiver
// with none.
func (r Request) block(op string) (*tenant.QueryRetrieve, tenant.QRCaller, error) {
	var none tenant.QRCaller
	q := r.Receiver.DIMSE.QueryRetrieve
	notPermitted := &Refusal{Status: StatusUnableToProcess, Comment: commentNotPermitted, refusal: tenant.QRRefusedNotListed}
	rule, admitted := q.Rule(r.Caller.CallingAE, r.Caller.Address, r.Caller.CertificateSHA256)
	if !admitted {
		return nil, none, notPermitted
	}
	if q.RequireTLS && !r.Caller.TLS {
		return nil, none, &Refusal{Status: StatusUnableToProcess, Comment: "TLS is required", refusal: tenant.QRRefusedTLSRequired}
	}
	switch {
	case op == opFind && !q.Find, op == opMove && !q.Move, op == opGet && !q.Get:
		return nil, none, notPermitted
	case r.Model == matching.PatientRoot && !q.PatientRoot, r.Model == matching.StudyRoot && !q.StudyRoot:
		return nil, none, notPermitted
	}
	return q, q.Callers[rule], nil
}

// The operations, as an audit entry's method names them.
const (
	opFind = "dimse.CFind"
	opMove = "dimse.CMove"
	opGet  = "dimse.CGet"
	// opAssociate is an association refused before any request.
	opAssociate = "dimse.Associate"
)

// The details of an audit entry of a Query/Retrieve operation.
const (
	detailCallingAE = "calling_ae"
	detailLevel     = "level"
	detailModel     = "model"
	detailKeys      = "keys"
	detailMatches   = "matches"
	detailInstances = "instances"
	// detailSent counts the instances the peer accepted, its C-STORE
	// status Success (PS3.4 C.4.2.3.1); detailWarned those it accepted with
	// a warning (0001, Bxxx); detailRefused those that failed, the ones
	// the requestor's Failed SOP Instance UID List (0008,0058) names.
	detailSent    = "sent"
	detailWarned  = "warned"
	detailRefused = "refused"
	// detailTranscoded counts the instances that went out in a transfer
	// syntax other than the one they are stored in, by that syntax, as
	// "syntax=count" joined by commas: UIDs of the standard, no value.
	detailTranscoded  = "transcoded"
	detailDestination = "destination"
	// detailCallingAs is the title a C-MOVE called its destination under when
	// the block has it call as the title its requestor called, which is not
	// the sender's own; the entry of any other C-MOVE has none.
	detailCallingAs = "calling_as"
	detailJob       = "job"
	// detailStudies names the studies a retrieve planned by the archive's
	// labels, "patient/study" joined by commas in the order planned, as many
	// as one detail holds; detailStudiesTotal counts them all. The DICOM
	// audit message of the retrieve names each as a Study participant
	// (PS3.15 A.5.3.7): labels, never an original UID.
	detailStudies      = "studies"
	detailStudiesTotal = "studies_total"
)

// entry returns the audit entry of an operation of r: the receiver as its
// object, the caller's AE title and address, the level, model and the tags
// of the identifier's keys, never their values, and details. The method
// names the service; the entry carries no key, since a DIMSE caller holds
// none.
func (s *Service) entry(r Request, op string, level matching.Level, outcome master.Outcome, reason string, details map[string]string) master.AuditEntry {
	d := map[string]string{detailCallingAE: r.Caller.CallingAE, detailKeys: keyTags(r.Identifier)}
	if level != "" {
		d[detailLevel] = string(level)
	}
	switch {
	case op == opAssociate:
		// An association refused asked for no model yet.
	case r.Model == matching.PatientRoot:
		d[detailModel] = "patient_root"
	default:
		d[detailModel] = "study_root"
	}
	for k, v := range details {
		d[k] = v
	}
	return master.AuditEntry{ID: s.cfg.NewID(), Time: s.cfg.Now().UTC().Truncate(time.Microsecond), RemoteAddress: r.Caller.addrPort(),
		Method: op, TenantName: s.cfg.Tenant, Object: r.Receiver.Name, Outcome: outcome, Reason: clip(reason, master.MaxAuditFieldLength),
		Details: d}
}

// keyTags returns the tags of the identifier's elements as eight
// hexadecimal digits joined by commas, in order: what a request asked for,
// without what it asked.
func keyTags(ds *dataset.Dataset) string {
	if ds == nil {
		return ""
	}
	var tags []string
	for _, e := range ds.GetAll() {
		t, ok := e.Tag()
		if !ok {
			continue
		}
		tags = append(tags, strings.ToUpper(strconv.FormatUint(uint64(uint32(t))|1<<32, 16)[1:]))
	}
	sort.Strings(tags)
	return clip(strings.Join(tags, ","), master.MaxAuditDetailValueLength)
}

// clip cuts s to at most n bytes.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// outcomeOf returns the audit outcome and reason of an operation that
// ended in err: done for nil, refused for a Refusal, failed otherwise.
func outcomeOf(err error) (master.Outcome, string) {
	if err == nil {
		return master.OutcomeDone, ""
	}
	var r *Refusal
	if errors.As(err, &r) {
		return master.OutcomeRefused, r.audited()
	}
	var h *matching.HierarchyError
	if errors.As(err, &h) {
		return master.OutcomeRefused, h.Message
	}
	var rel *matching.RelationalQueryError
	if errors.As(err, &rel) {
		return master.OutcomeRefused, rel.Message
	}
	return master.OutcomeFailed, fault.Message(err)
}

// store returns the tenant's database, or the refusal of a tenant not
// ready, which the caller may try again.
func (s *Service) store() (tenant.Pipeline, error) {
	p, err := s.cfg.Store()
	if err != nil {
		return nil, &Refusal{Status: StatusUnableToProcess, Comment: "the archive is not ready; try again later"}
	}
	return p, nil
}
