// SPDX-License-Identifier: Apache-2.0

package access

import (
	"github.com/amrshadid/nopacs/internal/master"
)

// requirementKind is what a Requirement asks for.
type requirementKind int

const (
	// needInvalid is the zero Requirement, which no caller meets: a
	// handler that forgot to set one fails closed.
	needInvalid requirementKind = iota
	needAuthenticated
	needInstallation
	needTenant
	needTenantRegistration
	needTenantGrants
)

// Requirement is what a request needs of its caller. The zero Requirement is
// met by nobody.
type Requirement struct {
	kind   requirementKind
	role   master.Role
	tenant string
	// originals says the answer holds values that are not in their
	// archived, de-identified form, which a masked key is refused.
	originals bool
	// destination says the request chooses where archived data goes,
	// which a masked key is refused.
	destination bool
	// writes says the request writes values of its own into archived
	// files, which a masked key is refused.
	writes bool
	// bulk says the request deletes many targets at once, which a masked
	// key is refused.
	bulk bool
	// identified says the request decides whether or how identified data
	// enters the archive, which a masked key is refused.
	identified bool
	// person says the request is a decision only a person makes, which a
	// masked key is refused.
	person bool
	// uploader says a key holding master.RoleUploader on the tenant meets the
	// requirement too (OrUploader).
	uploader bool
}

// OrUploader returns r, a requirement of a role on a tenant, met also by a key
// that holds master.RoleUploader on that tenant: the few requests a key that
// can only upload makes (a store through the STOW-RS receiver that lists
// it, a read of that receiver, a read of the receptions its requests made).
// The handler then answers an uploader only what is its own
// (Decision.Uploader). An uploader stands outside the ladder of roles, so no
// requirement without OrUploader is met by one, and a request added later is
// refused to it until it is written so. On a requirement of another kind (the
// role on the installation a malformed tenant name falls back to) it changes
// nothing.
func (r Requirement) OrUploader() Requirement {
	r.uploader = r.kind == needTenant
	return r
}

// AdmitsUploader reports whether r is met by a key that holds
// master.RoleUploader on the tenant it names (OrUploader on a role on a tenant).
func (r Requirement) AdmitsUploader() bool { return r.kind == needTenant && r.uploader }

// KeepsIdentified returns r for a request that decides whether or how
// identified data enters the archive: a receiver that keeps files as
// received or loses its profile, a profile change forced past its trial, a
// held file released through a profile the request names. Check refuses it
// to a masked key, once the key's grant is found to suffice, as Denied with
// MessageMaskedIdentified, and records the refusal: what de-identifies a
// patient's data is a person's decision, never an outside service's. For
// any other caller it is r.
func (r Requirement) KeepsIdentified() Requirement {
	r.identified = true
	return r
}

// PersonsDecision returns r for a request whose loss only the host's
// operator could undo (removing a tenant). Check refuses it to a masked key,
// once the key's grant is found to suffice, as Denied with
// MessageMaskedDecision, and records the refusal; for any other caller it
// is r.
func (r Requirement) PersonsDecision() Requirement {
	r.person = true
	return r
}

// DeletesInBulk returns r for a request that deletes many targets of a
// tenant at once (a batch delete). Check refuses it to a masked key, once
// the key's grant is found to suffice, as Denied with MessageMaskedBulk, and
// records the refusal: a masked key is held by a service outside the site,
// and how much of the archive goes at once is a person's choice, never that
// service's. For any other caller it is r. A resume of a batch delete's job
// is refused so by its handler, as only the job says what a resume does.
func (r Requirement) DeletesInBulk() Requirement {
	r.bulk = true
	return r
}

// WritesValues returns r for a request that writes values the caller
// chooses into archived files (an edit of header values). Check refuses it
// to a masked key, once the key's grant is found to suffice, as Denied
// with MessageMaskedWrite, and records the refusal: the service that holds
// such a key is outside the site, and what the archive's files say is a
// person's choice, never that service's. For any other caller it is r.
func (r Requirement) WritesValues() Requirement {
	r.writes = true
	return r
}

// ChoosesDestination returns r for a request that decides where the
// archive's bytes go or who receives them: a send, a replica, a storage, a
// sender, a receiver's forwarding. Check refuses it to a masked key, once
// the key's grant is found to suffice, as Denied with
// MessageMaskedDestination, and records the refusal: a masked key is held
// by a service outside the site, and where data goes is a person's choice,
// never that service's, whatever the data's form. For any other caller it
// is r.
func (r Requirement) ChoosesDestination() Requirement {
	r.destination = true
	return r
}

// AnswersOriginals returns r for a request whose answer holds values that
// are not in their archived, de-identified form, whatever it names: a held
// header, a value's code, a trial's values. Check refuses it to a masked key
// (master.Key.Masked), once the key's grant is found to suffice, as Denied
// with MessageMasked, and records the refusal; for any other caller it is r.
func (r Requirement) AnswersOriginals() Requirement {
	r.originals = true
	return r
}

// Authenticated requires only a good credential: WhoAmI and ListTenants,
// whose answers the caller's grants then shape.
func Authenticated() Requirement {
	return Requirement{kind: needAuthenticated}
}

// OnInstallation requires at least role on the installation. Only a grant
// on the installation meets it, or the local operator.
func OnInstallation(role master.Role) Requirement {
	return Requirement{kind: needInstallation, role: role}
}

// OnTenant requires at least role on the tenant named tenantName, as the
// request named it. Only a grant on that tenant meets it, or the local
// operator: a role on the installation gives nothing inside a tenant
// (access.proto, Role).
func OnTenant(tenantName string, role master.Role) Requirement {
	return Requirement{kind: needTenant, role: role, tenant: tenantName}
}

// TenantRegistration requires the right to read one tenant's registration
// and state, as GetTenant does: reader or more on that tenant, or reader or
// more on the installation, or the local operator (tenant.proto,
// GetTenant).
func TenantRegistration(tenantName string) Requirement {
	return Requirement{kind: needTenantRegistration, role: master.RoleReader, tenant: tenantName}
}

// TenantGrants requires the right to hand out grants on one tenant: admin
// on the installation, or admin on that tenant, or the local operator. A
// tenant's admin is then held to what a tenant's admin may do: grants on
// that tenant only, below admin, never its own key's or an admin's
// (master.CheckGrantChange), and a listing of that tenant's keys alone.
// Which keys may use a tenant is the tenant's business, so its admin lets a
// key in; making keys and admins stays with the installation.
func TenantGrants(tenantName string) Requirement {
	return Requirement{kind: needTenantGrants, role: master.RoleAdmin, tenant: tenantName}
}

// namesTenant reports whether r names a tenant the check must look up.
func (r Requirement) namesTenant() bool {
	return r.kind == needTenant || r.kind == needTenantRegistration || r.kind == needTenantGrants
}

// valid reports whether r is one a constructor above made.
func (r Requirement) valid() bool {
	switch r.kind {
	case needAuthenticated:
		return true
	case needInstallation, needTenant, needTenantRegistration, needTenantGrants:
		// A requirement is a role of the ladder; an uploader is admitted only
		// by OrUploader, never as "at least uploader", which nothing includes.
		return r.role.Valid() && r.role != master.RoleUploader
	}
	return false
}

// Request is what the check needs to know of the request for its audit
// entry. The server fills it from the request; none of it is trusted, so each
// text is escaped and cut to what an audit entry holds (see auditText).
// Method is required.
type Request struct {
	// Method is the API method or command, such as
	// "/nopacs.v1.AccessService/CreateKey".
	Method string
	// RemoteAddress is where the request came from: the caller's address,
	// "ip:port" from the connection or "ip" from a trusted proxy's
	// forwarded header; empty on the local socket. The networks of a key and
	// of a tenant are judged against it.
	RemoteAddress string
	// Local reports that the request came on the installation's local
	// socket, which no network rule applies to: its caller is a user of the
	// machine the server runs on.
	Local bool
	// ClientCert is the SHA-256 of the TLS client certificate the request's
	// connection presented, in lowercase hexadecimal; empty for none.
	ClientCert string
	// RequestID is the id the server made for the request.
	RequestID string
	// Object is what the request is about, such as a key's id.
	Object string
	// Target is what a download link must name for the request to be the
	// one it lets through (Link.Target.Path): for a download, its path's
	// patient, study and series as sent, joined by "/". Unlike Object it is
	// never cut, escaped or replaced, so no two paths share one; it is not
	// written to any entry. Empty for a request no link may make.
	Target string
	// Details are what else the entry needs, never a secret. At most
	// MaxRequestDetails pairs, so the master can still add a grant's old and
	// new role, and the audit writer a note that a tenant's log did not
	// answer.
	Details map[string]string
	// RepeatedReads reports that the caller marked the request as one it
	// repeats on a timer (the header Nopacs-Refresh), on a method that may be
	// folded: a read it makes again within RepeatWindow, of the same request
	// (Decision.RepeatOf), is folded into the next entry's count instead of
	// written (Access.Record). It never changes what is checked,
	// nor the entry of a change, a refusal or a failure.
	RepeatedReads bool
}

// MaxRequestDetails bounds Request.Details: the master's bound less the two
// details a change of grant adds (master.AuditEntry.WithRoleChange), the
// one the audit writer adds to an entry it moves to the master's log, and
// the one every entry of a masked key carries (DetailMasked). The detail of a
// study link's entry (DetailStudyLink) fits where the change of grant's would
// be: such a request changes nothing.
const MaxRequestDetails = master.MaxAuditDetails - 4

// DetailLeftOut is the detail of an entry given more details than it holds:
// how many were left out, so a reader never takes a cut entry for a whole one.
const DetailLeftOut = "details_left_out"

// DetailMasked is the detail every audit entry a masked key makes carries,
// "true", so the log shows what an outside service read and was refused,
// and a store tells a masked key's work by it (master.AuditEntry.MaskedCaller).
const DetailMasked = master.DetailMaskedCaller

// The details a masked key's search of a tenant whose mask is on carries
// (DetailMask), so the log tells a search the mask answered from the one
// lookup of a patient's whole identifier it allows and from a search it
// refused for naming a field it withholds (DetailMaskField names it).
const (
	// DetailMask says what the mask did with the search: MaskSearch,
	// MaskExactLookup or MaskHiddenField; or, on a send job, MaskSendTo.
	DetailMask = "mask"
	// DetailMaskField names the field a refused search named.
	DetailMaskField = "mask_field"
	// MaskSearch is a search the mask answered, its rows masked.
	MaskSearch = "search"
	// MaskExactLookup is the lookup of one patient by its whole identifier,
	// answered with labels only.
	MaskExactLookup = "exact-lookup"
	// MaskHiddenField is a search refused for naming a field the mask
	// withholds.
	MaskHiddenField = "hidden-field"
	// MaskSendTo is a send job a masked key made to a sender the tenant
	// lists for it (the setting mask.send-to), or was refused for naming
	// one it does not list; the entry's sender detail names which.
	MaskSendTo = "send-to"
)
