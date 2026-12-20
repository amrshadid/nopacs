// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"maps"

	"github.com/amrshadid/nopacs/internal/master"
)

// DetailStudyLink is the detail every audit entry of a request that came by a
// study link carries: the link's id, beside the key that made it, so the log
// tells what the link's holder read from what the key itself did.
const DetailStudyLink = "study_link"

// StudyLinkState is what the server found a presented study link to be.
type StudyLinkState int

// The states of a presented study link.
const (
	// StudyLinkForged is a token no link of the tenant has. It is the zero
	// state, so a credential whose maker forgot to say opens nothing.
	StudyLinkForged StudyLinkState = iota
	// StudyLinkOpen is a link that opens its study now, as far as the link
	// itself goes: its key is judged at every request.
	StudyLinkOpen
	// StudyLinkRevoked is a link that was revoked.
	StudyLinkRevoked
	// StudyLinkExpired is a link past its end.
	StudyLinkExpired
	// StudyLinkOff is a link of a tenant that has study links turned off.
	StudyLinkOff
	// StudyLinkMoved is a link of a tenant that was handed to another
	// installation: nothing here can revoke it any more, so it opens nothing.
	StudyLinkMoved
)

// The reasons a refused study link's audit entry records, beside those of a
// key. The holder is told none of them: a forged, a revoked and an expired
// link, and one whose key is no good, are answered alike.
const (
	reasonStudyLinkForged  = "study link unknown"
	reasonStudyLinkRevoked = "study link revoked"
	reasonStudyLinkExpired = "study link expired"
	reasonStudyLinkScope   = "study link used for something it does not open"
	reasonStudyLinkOff     = "study links are off for the tenant (study-link.enabled)"
	reasonStudyLinkMoved   = "study link of a tenant handed to another installation"
	reasonLinkUnread       = "the link could not be looked up: the operational log says why"
)

// reason returns why a link in the state opens nothing, "" for an open one.
func (s StudyLinkState) reason() string {
	switch s {
	case StudyLinkOpen:
		return ""
	case StudyLinkRevoked:
		return reasonStudyLinkRevoked
	case StudyLinkExpired:
		return reasonStudyLinkExpired
	case StudyLinkOff:
		return reasonStudyLinkOff
	case StudyLinkMoved:
		return reasonStudyLinkMoved
	}
	return reasonStudyLinkForged
}

// StudyLink is a link that opens one study of one tenant over DICOMweb, as
// the server found it by its token.
type StudyLink struct {
	// ID is the link's id, "" for a forged one.
	ID string
	// KeyID is the id of the key that made it, which every request by it is
	// checked and audited as.
	KeyID string
	// Tenant is the name of the tenant the request's path names, in which the
	// link was found.
	Tenant string
	// StudyID and StudyUID name the one study it opens: its stable id, and
	// the Study Instance UID it had when the link was made.
	StudyID, StudyUID string
	// Method is the pattern of the route the token was presented on, the one
	// method the link is good for in this request.
	Method string
	// State is what the link was found to be.
	State StudyLinkState
}

// ForStudyLink is the credential of a request that presents a study link in
// place of a key: the token, which the server looked up in the tenant's
// database. An open link's key is read and judged as ForKey's is, and Check
// then lets the request do only what the link opens, only as a reader; a link
// in any other state is refused as a bad key is, and the audit entry says
// why. Only the server's handler of such a token may call it.
func ForStudyLink(l StudyLink) Credential {
	return Credential{study: &l}
}

// StudyLink returns the study link the request came by, and whether it came
// by one. What serves the request must then answer that one study alone.
func (p Principal) StudyLink() (StudyLink, bool) {
	if p.study == nil {
		return StudyLink{}, false
	}
	return *p.study, true
}

// authenticateStudyLink is authenticate for ForStudyLink: the link's own
// state first, then the key that made it, read now.
func (a *Access) authenticateStudyLink(ctx context.Context, l StudyLink, facts Request, entry *master.AuditEntry) (Principal, string, error) {
	*entry = markStudyLink(*entry, &l)
	if reason := l.State.reason(); reason != "" {
		entry.KeyID = l.KeyID
		return Principal{}, reason, nil
	}
	if l.ID == "" || l.StudyID == "" || l.StudyUID == "" {
		// A link that names no study must never read as one that opens every
		// study.
		return Principal{}, reasonStudyLinkForged, nil
	}
	p, reason, err := a.authenticateOwner(ctx, l.KeyID, facts, entry)
	if err != nil || reason != "" {
		return Principal{}, reason, err
	}
	p.study = &l
	return p, "", nil
}

// allows reports whether a request that needs req, with facts, is one the
// link may make: reader on its tenant, through the route it was presented
// on, and nothing a change or an original value would need. Which study the
// request reads is the route's handler's to hold to the link
// (Principal.StudyLink), since a search names none.
func (l StudyLink) allows(req Requirement, facts Request) bool {
	return req.kind == needTenant && req.role == master.RoleReader && req.tenant == l.Tenant && l.Method != "" && facts.Method == l.Method &&
		!req.originals && !req.destination && !req.writes && !req.bulk && !req.identified && !req.person
}

// markStudyLink returns e with DetailStudyLink naming l, on a copy of its
// details; e as it is for no link, or one that has no id.
func markStudyLink(e master.AuditEntry, l *StudyLink) master.AuditEntry {
	if l == nil || l.ID == "" {
		return e
	}
	d := make(map[string]string, len(e.Details)+1)
	maps.Copy(d, e.Details)
	d[DetailStudyLink] = l.ID
	e.Details = d
	return e
}
