// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// StudyLinkPattern is the DICOMweb root of a study link that takes no
// header: the tenant, the link's token, then the resource, as under
// DICOMwebPattern. It is also what the request's audit entry and log line
// name as the method: never the path, which holds the token (RFC 6750 2.3
// advises against a token in a query; a path is kept out of every log by the
// server for the same reason).
const StudyLinkPattern = "GET /study-links/{tenant}/{token}/dicom-web/{rest...}"

// StudyLinkPath returns the path of the DICOMweb root of a link of the tenant
// named, by its token.
func StudyLinkPath(tenantName, token string) string {
	return "/study-links/" + tenantName + "/" + token + "/dicom-web"
}

// tenantWebPath returns the path of the DICOMweb root of the tenant named.
func tenantWebPath(tenantName string) string { return "/tenants/" + tenantName + "/dicom-web" }

// TenantWebPath returns the path of a tenant's DICOMweb root, which a webhook
// names as the study's access endpoint.
func TenantWebPath(tenantName string) string { return tenantWebPath(tenantName) }

// newStudyLinkToken returns a link's token and the SHA-256 the tenant keeps
// of it.
func newStudyLinkToken() (string, tenant.SHA256) {
	return newToken(secret.StudyLinkPrefix)
}

// StudyLinkShaped reports whether s has the exact form of a study link's
// token, judged on its characters alone.
func StudyLinkShaped(s string) bool {
	rest, ok := strings.CutPrefix(s, secret.StudyLinkPrefix)
	return ok && secret.LinkSecretShaped(rest)
}

// StudyLinkToken is the Token of StudyLinkPattern's route: the credential of
// the link the path's token names, found in the tenant's database at every
// request. It is found for every token: one that names nothing is refused by
// the check as an unknown key is, not answered as a missing page, so a
// forged, an expired and a revoked one are answered alike.
func (h Handlers) StudyLinkToken(ctx context.Context, r *http.Request) (access.Credential, bool, error) {
	cred, err := h.c.studyLinkCredential(ctx, r.PathValue("tenant"), r.PathValue("token"), StudyLinkPattern)
	return cred, err == nil, err
}

// StudyLinkBearer is the Bearer of DICOMwebPattern's route: StudyLinkToken
// for a token presented in the Authorization header (RFC 6750 2.1).
func (h Handlers) StudyLinkBearer(ctx context.Context, r *http.Request, token string) (access.Credential, error) {
	return h.c.studyLinkCredential(ctx, r.PathValue("tenant"), token, DICOMwebPattern)
}

// studyLinkCredential returns the credential of the link of the tenant named
// whose token is token, presented on the route method. The state of the link
// is in the credential, judged now and never remembered, and the refusal is
// the check's. A tenant that is not there is a forged link: the answer is
// the same, and a token that has not a token's form is judged without a read
// of any database. The token is hashed here and is never kept, logged or put
// into an error.
func (c *core) studyLinkCredential(ctx context.Context, tenantName, token, method string) (access.Credential, error) {
	l := access.StudyLink{Tenant: tenantName, Method: method}
	if !StudyLinkShaped(token) {
		return access.ForStudyLink(l), nil
	}
	st, err := c.reg.DataReader(tenantName)
	if fault.KindOf(err) == fault.NotFound || fault.KindOf(err) == fault.Invalid {
		return access.ForStudyLink(l), nil
	}
	if err != nil {
		return access.Credential{}, err
	}
	links, ok := st.(tenant.StudyLinks)
	if !ok {
		return access.Credential{}, fault.New(fault.Internal, "api: the tenant's store keeps no study links")
	}
	got, err := links.StudyLinkByToken(ctx, tokenHash(token))
	if fault.KindOf(err) == fault.NotFound {
		return access.ForStudyLink(l), nil
	}
	if err != nil {
		return access.Credential{}, err
	}
	l.ID, l.KeyID, l.StudyID, l.StudyUID = got.ID, got.OwnerKey, got.StudyID, got.StudyUID
	if l.State, err = c.studyLinkState(ctx, tenantName, st, got); err != nil {
		return access.Credential{}, err
	}
	return access.ForStudyLink(l), nil
}

// studyLinkState returns what the link l of the tenant named, whose store is
// st, is now: its own state, then whether the tenant still serves links. A
// tenant handed to another installation serves its keys' reads until it is
// taken over there, but no link: a link can no longer be revoked here, and
// one that cannot be ended must not answer.
func (c *core) studyLinkState(ctx context.Context, tenantName string, st tenant.Store, l tenant.StudyLink) (access.StudyLinkState, error) {
	switch {
	case !l.Revoked.IsZero():
		return access.StudyLinkRevoked, nil
	case !l.Open(c.now()):
		return access.StudyLinkExpired, nil
	}
	if s, ok := c.reg.State(tenantName); !ok || s.State.ReadOnly() {
		return access.StudyLinkMoved, nil
	}
	on, err := c.values().OnTenant(st).StudyLinksEnabled(ctx)
	if err != nil {
		return access.StudyLinkForged, err
	}
	if !on {
		return access.StudyLinkOff, nil
	}
	return access.StudyLinkOpen, nil
}
