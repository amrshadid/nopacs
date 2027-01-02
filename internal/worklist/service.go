// SPDX-License-Identifier: Apache-2.0

package worklist

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// probeTime is a time any check of a step's clear columns accepts.
var probeTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// Settings reads the settings the worklist and the MPPS apply on the
// tenant (settingvalue.Tenant is one).
type Settings interface {
	// WorklistMaxMatches is worklist.max-matches.
	WorklistMaxMatches(ctx context.Context) (int, error)
	// WorklistCharset is worklist.charset.
	WorklistCharset(ctx context.Context) (string, error)
	// WorklistKeep is worklist.keep.
	WorklistKeep(ctx context.Context) (time.Duration, error)
	// MPPSKeep is mpps.keep.
	MPPSKeep(ctx context.Context) (time.Duration, error)
	// QRCallerAssociations is qr.caller-associations, which bounds a
	// worklist caller's associations as it bounds a Query/Retrieve
	// caller's.
	QRCallerAssociations(ctx context.Context) (int, error)
	// QRCallerFindsPerMinute is qr.caller-finds-per-minute, which bounds a
	// worklist caller's queries.
	QRCallerFindsPerMinute(ctx context.Context) (int, error)
}

// Config is what a Service is made from.
type Config struct {
	// Tenant names the tenant.
	Tenant string
	// Store returns the tenant's database now; one not ready refuses the
	// request, which its modality asks again.
	Store func() (tenant.Pipeline, error)
	// ArchivedUID returns the UID the receiver named archives a UID as
	// received under: the keyed remapping at a receiver that
	// de-identifies, the UID itself otherwise.
	ArchivedUID func(ctx context.Context, receiver, uid string) (string, error)
	// JoinKey returns the join key of an archived Study Instance UID
	// (JoinKey under the tenant's UID key).
	JoinKey func(ctx context.Context, archivedStudyUID string) (string, error)
	// TenantID returns the tenant's id, which a step's seal is bound to;
	// read once per request.
	TenantID func(ctx context.Context) (string, error)
	// Open opens a step's sealed value, sealed for the tenant of that id.
	Open func(tenantID, step string, sealed []byte) ([]byte, error)
	// Settings reads the tenant's settings.
	Settings func(p tenant.Pipeline) Settings
	// Audit hands an audit entry of a query or a refusal to the server's
	// writer of entries in batches, which never blocks and may drop it
	// under load. The entries of an N-CREATE and an N-SET are written with
	// them.
	Audit func(p tenant.Pipeline, e master.AuditEntry)
	// AuditEmpty is Audit for a query that ended normally and matched
	// nothing, which may be counted with the same one asked just before
	// instead of written; query is the digest that says it is the same
	// (querydigest.Of), to be kept in memory only. Nil writes each through
	// Audit.
	AuditEmpty func(p tenant.Pipeline, e master.AuditEntry, query [sha256.Size]byte)
	// NewID makes ids for MPPS records, audit entries and events.
	NewID func() string
	// Now is the clock.
	Now func() time.Time
	// Logger receives fixed phrases only; nil discards.
	Logger *slog.Logger
}

// Service answers the worklist and MPPS requests of one receiver. It is
// safe for concurrent use.
type Service struct {
	cfg Config
	log *slog.Logger

	mu sync.Mutex
	// open counts each caller's associations admitted to the block, by
	// callerKey.
	open map[string]int
	// finds is each caller's queries of the minute that began at its start.
	finds map[string]*minute
	// refused is, by caller and refusal, the attempts refused since the
	// event that last reported them.
	refused map[refusedKey]*minute
}

// minute is a count since start.
type minute struct {
	start time.Time
	n     int64
}

// refusedKey is a caller's refusals of one kind.
type refusedKey struct {
	caller  string
	refusal tenant.WorklistRefusal
}

// maxRefusedKeys bounds the callers whose refusals are counted apart; past
// it a refusal is audited but not evented, until the window of the others
// passes.
const maxRefusedKeys = 4096

// New checks cfg and returns a service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.ArchivedUID == nil || cfg.JoinKey == nil || cfg.TenantID == nil || cfg.Open == nil || cfg.Settings == nil || cfg.NewID == nil {
		return nil, fault.New(fault.Internal, "a worklist service is given no store, remapping, join key, opening, settings or ids")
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
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{cfg: cfg, log: log, open: map[string]int{}, finds: map[string]*minute{}, refused: map[refusedKey]*minute{}}, nil
}

// Caller is who asked: the Calling AE Title, the address and port the
// association came from, whether it runs over TLS and the certificate the
// caller proved itself with.
type Caller struct {
	// CallingAE is the Calling AE Title, without padding.
	CallingAE string
	// CalledAE is the AE title it called.
	CalledAE string
	// Address is the caller's IP address; Port its port.
	Address netip.Addr
	Port    uint16
	// TLS says the association runs over TLS.
	TLS bool
	// CertificateSHA256 is the SHA-256 of the leaf of the chain the
	// receiver verified, in lowercase hexadecimal; empty for none.
	CertificateSHA256 string
}

// addrPort returns the caller's address and port as a row records it.
func (c Caller) addrPort() string {
	if !c.Address.IsValid() {
		return ""
	}
	return netip.AddrPortFrom(c.Address, c.Port).String()
}

// callingAE returns the caller's AE title when it is one a row may keep.
func (c Caller) callingAE() string {
	if tenant.ValidateAETitle(c.CallingAE) != nil {
		return ""
	}
	return c.CallingAE
}

// group returns the caller as an event names one.
func (c Caller) group() tenant.GroupCaller {
	g := tenant.GroupCaller{CallingAETitle: c.callingAE()}
	if tenant.ValidateAETitle(c.CalledAE) == nil {
		g.CalledAETitle = c.CalledAE
	}
	if a := c.Address.Unmap().WithZone(""); a.IsValid() {
		g.Address = a.String()
	}
	return g
}

// key returns the key a caller is bounded by: its certificate's digest, or
// its address, an IPv6 one by its /64, as a Query/Retrieve caller is.
func (c Caller) key() string {
	if c.CertificateSHA256 != "" {
		return "sha256:" + c.CertificateSHA256
	}
	addr := c.Address.Unmap().WithZone("")
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr.String()
}

// Opened counts an association of a caller the block admitted, against
// qr.caller-associations; the listener calls Closed when it ends.
func (s *Service) Opened(c Caller) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.open[c.key()]++
}

// Closed counts one association of a caller as ended.
func (s *Service) Closed(c Caller) {
	k := c.key()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open[k] <= 1 {
		delete(s.open, k)
		return
	}
	s.open[k]--
}

// Refusal is a request refused: the library answers it with Status and the
// Error Comment, and its audit entry and event are written.
type Refusal struct {
	// Status is the DIMSE status.
	Status uint16
	// Comment says why, in fixed words.
	Comment string
	// refusal is the kind the event worklist_refused reports; empty for a
	// refusal of what was asked, not of who asked.
	refusal tenant.WorklistRefusal
}

// Error returns the comment.
func (r *Refusal) Error() string { return r.Comment }

// DIMSEStatus returns the status the response carries.
func (r *Refusal) DIMSEStatus() uint16 { return r.Status }

// The statuses a request is refused with.
const (
	// statusOutOfResources is A700 (PS3.4 K.4.1.1.4): a query past
	// worklist.max-matches, or a caller past its bounds.
	statusOutOfResources uint16 = 0xA700
	// statusUnableToProcess is C000: a caller not permitted, or a query
	// the archive cannot answer now.
	statusUnableToProcess uint16 = 0xC000
	// statusNotAuthorized is 0124 (PS3.7 C.4.2): an N-CREATE or N-SET of a
	// caller not permitted.
	statusNotAuthorized uint16 = 0x0124
	// statusResourceLimitation is 0213 (PS3.7 C.4.2): an N-CREATE or N-SET
	// the tenant cannot keep now, or of a caller past its bounds.
	statusResourceLimitation uint16 = 0x0213
	// statusProcessingFailure is 0110 (PS3.7 C.4.2).
	statusProcessingFailure uint16 = 0x0110
)

// commentNotPermitted is the Error Comment of a caller the block does not
// admit: the same whatever the receiver holds.
const commentNotPermitted = "not permitted"

// The operations, as an audit entry's method names them.
const (
	opFind      = "dimse.CFind"
	opCreate    = "dimse.NCreate"
	opSet       = "dimse.NSet"
	opAssociate = "dimse.Associate"
)

// The details of the audit entries of the worklist and the MPPS; never a
// value of a query or of an MPPS's data set.
const (
	detailCallingAE = "calling_ae"
	detailService   = "service"
	detailKeys      = "keys"
	detailMatches   = "matches"
	// detailStationRefused says a query named a station, or several, and the
	// caller may see none of them.
	detailStationRefused = "station_refused"
	// detailStepsUnread is how many steps a query did not show because they
	// could not be opened, so nobody knows whether they matched.
	detailStepsUnread = "steps_unread"
	detailRefusal     = "refusal"
	detailMPPS        = "mpps"
	detailOld         = "old_status"
	detailNew         = "new_status"
	detailStep        = "step"
	detailStatus      = "status"
)

// admit refuses a request of service of the caller unless the receiver's
// block turns the service on, admits the caller, and finds it over TLS
// where the block requires it; for a query, past its bounds too. It
// answers what the caller sees.
func (s *Service) admit(ctx context.Context, p tenant.Pipeline, r tenant.Receiver, c Caller, service tenant.WorklistService) (tenant.WorklistStations, error) {
	block := r.DIMSE.Worklist
	nStatus := service == tenant.WorklistServiceMPPS
	refuse := func(kind tenant.WorklistRefusal, comment string, cStatus, nStat uint16) error {
		st := cStatus
		if nStatus {
			st = nStat
		}
		return &Refusal{Status: st, Comment: comment, refusal: kind}
	}
	stations, ok := block.Admits(c.CallingAE, c.Address, c.CertificateSHA256)
	switch {
	case !ok:
		return stations, refuse(tenant.WorklistRefusedNotListed, commentNotPermitted, statusUnableToProcess, statusNotAuthorized)
	case (service == tenant.WorklistServiceFind && !block.Find) || (service == tenant.WorklistServiceMPPS && !block.MPPS):
		return stations, refuse(tenant.WorklistRefusedService, commentNotPermitted, statusUnableToProcess, statusNotAuthorized)
	case block.RequireTLS && !c.TLS:
		return stations, refuse(tenant.WorklistRefusedTLSRequired, "TLS is required", statusUnableToProcess, statusNotAuthorized)
	}
	st := s.cfg.Settings(p)
	maxOpen, err := st.QRCallerAssociations(ctx)
	if err != nil {
		return stations, err
	}
	perMinute := 0
	if service == tenant.WorklistServiceFind {
		if perMinute, err = st.QRCallerFindsPerMinute(ctx); err != nil {
			return stations, err
		}
	}
	k := c.key()
	now := s.cfg.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open[k] > maxOpen {
		return stations, refuse(tenant.WorklistRefusedAssociations, "too many associations from this caller", statusOutOfResources, statusResourceLimitation)
	}
	if service != tenant.WorklistServiceFind {
		return stations, nil
	}
	m := s.finds[k]
	if m == nil || now.Sub(m.start) >= time.Minute || now.Before(m.start) {
		for a, old := range s.finds {
			if now.Sub(old.start) >= time.Minute {
				delete(s.finds, a)
			}
		}
		m = &minute{start: now}
		s.finds[k] = m
	}
	if m.n >= int64(perMinute) {
		return stations, refuse(tenant.WorklistRefusedFinds, "too many queries a minute from this caller", statusOutOfResources, statusResourceLimitation)
	}
	m.n++
	return stations, nil
}

// RefusedAssociation records an association the listener turned away
// although the receiver answers the worklist: a caller neither its storing
// callers nor any of its blocks admit. It is audited as a refusal and
// reported by the event worklist_refused.
func (s *Service) RefusedAssociation(r tenant.Receiver, c Caller) {
	p, err := s.cfg.Store()
	if err != nil {
		return
	}
	_ = s.refuseIn(p, r, c, opAssociate, tenant.WorklistServiceAssociate,
		&Refusal{Status: statusUnableToProcess, Comment: commentNotPermitted, refusal: tenant.WorklistRefusedNotListed}, nil)
}

// eventWrite bounds the write of a refusal's event.
const eventWrite = 5 * time.Second

// refuseIn records a refusal in p: its audit entry, in batches, and, at
// most once a minute per caller and kind, its event worklist_refused
// counting the refusals since the last. It returns the refusal.
func (s *Service) refuseIn(p tenant.Pipeline, r tenant.Receiver, c Caller, op string, service tenant.WorklistService, rf *Refusal,
	details map[string]string) error {
	if details == nil {
		details = map[string]string{}
	}
	details[detailCallingAE] = c.callingAE()
	details[detailService] = string(service)
	if rf.refusal != "" {
		details[detailRefusal] = string(rf.refusal)
	}
	s.cfg.Audit(p, s.entry(r.Name, c.addrPort(), op, master.OutcomeRefused, rf.Comment, details))
	if rf.refusal == "" {
		return rf
	}
	now := s.cfg.Now()
	key := refusedKey{caller: c.key(), refusal: rf.refusal}
	s.mu.Lock()
	e := s.refused[key]
	if e == nil && len(s.refused) < maxRefusedKeys {
		e = &minute{}
		s.refused[key] = e
	}
	count := int64(0)
	if e != nil {
		e.n++
		if e.start.IsZero() || now.Sub(e.start) >= time.Minute || now.Before(e.start) {
			count, e.start, e.n = e.n, now, 0
		}
	}
	for k, old := range s.refused {
		if old.n == 0 && now.Sub(old.start) >= time.Minute {
			delete(s.refused, k)
		}
	}
	s.mu.Unlock()
	if count == 0 {
		return rf
	}
	ev, err := tenant.NewEvent(&tenant.WorklistRefused{Receiver: r.Name, Caller: c.group(), Service: service, Refusal: rf.refusal, Count: count}, now.UTC())
	if events, ok := p.(tenant.Events); ok && err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), eventWrite)
		_, err = events.AppendEvents(ctx, []tenant.EventAppend{{Key: s.cfg.NewID(), Event: ev}})
		cancel()
	}
	if err != nil {
		s.log.Warn("worklist: a refusal's event could not be written", "kind", fault.KindOf(err).String())
	}
	return rf
}

// now returns the time as rows keep it.
func (s *Service) now() time.Time { return s.cfg.Now().UTC().Truncate(time.Microsecond) }

// entry returns an audit entry of the receiver's worklist block: the
// receiver as its object, no key (a DIMSE caller holds none).
func (s *Service) entry(receiver, address, op string, outcome master.Outcome, reason string, details map[string]string) master.AuditEntry {
	if len(reason) > master.MaxAuditFieldLength {
		reason = reason[:master.MaxAuditFieldLength]
	}
	return master.AuditEntry{ID: s.cfg.NewID(), Time: s.now(), RemoteAddress: address, Method: op, TenantName: s.cfg.Tenant,
		Object: receiver, Outcome: outcome, Reason: reason, Details: details}
}

// itoa writes a count for an audit entry's details.
func itoa(n int) string { return strconv.Itoa(n) }
