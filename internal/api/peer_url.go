// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/hex"
	"strconv"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A peer's URL (a webhook's, a STOW-RS sender's, a DICOMweb node's) may carry
// a token in its path or query: a chat platform's incoming hook carries it in
// the path, and some archives take an access key as a query parameter.
// Whoever holds such a URL can post to the platform, or reach the archive, as
// this installation. So the whole URL is answered only to whoever may change
// it, and recorded nowhere that is kept for good.

// detailURLDigest is the detail of a change's audit entry that holds the
// keyed digest of the URL it set (auditURLDigest).
const detailURLDigest = "url_digest"

// mayReadPeerURL reports whether the caller of d is answered a peer's whole
// URL: an admin on the installation, or on the request's tenant, whose key
// is not masked. A reader needs to know only where data or events go, and a
// masked key's service is outside the site.
func mayReadPeerURL(d access.Decision) bool {
	if d.Masked() {
		return false
	}
	p := d.Principal()
	if p.Role(master.Installation).Includes(master.RoleAdmin) {
		return true
	}
	ref, ok := d.Tenant()
	return ok && p.Role(master.TenantScope(ref.ID)).Includes(master.RoleAdmin)
}

// peerURLFor returns raw as the caller of d is answered it: whole to whoever
// may read it (mayReadPeerURL), its origin (scheme, host and port) to
// everyone else. withheld is true exactly when a path or a query was left
// out (tenant.URLRest, which counts a bare "/" as none), so a client says
// the URL was shortened rather than show an origin as if it were where data
// goes: a request sent to the origin alone would reach another path of the
// peer. A dropped trailing "/" alone hides nothing and is not marked.
func peerURLFor(d access.Decision, raw string) (answered string, withheld bool) {
	if mayReadPeerURL(d) {
		return raw, false
	}
	_, hidden := tenant.URLRest(raw)
	return tenant.URLOrigin(raw), hidden
}

// auditURL returns raw as an audit entry records it: its origin, then, when
// it has a path or a query, its keyed digest after a space
// (auditURLDigest). The sealed chain keeps every entry for good, and an
// export leaves the server, so the part a token may be in is never written
// as text, and not as a plain hash either, from which a short token would be
// found by trying every value.
func (c *core) auditURL(raw string) string {
	origin := tenant.URLOrigin(raw)
	if dg := c.auditURLDigest(raw); dg != "" {
		return origin + " " + dg
	}
	return origin
}

// urlDigestFacts returns the facts of a change that sets a URL whose keyed
// digest is digest: the detail url_digest, none for "".
func urlDigestFacts(digest string) access.Facts {
	if digest == "" {
		return access.Facts{}
	}
	return access.Facts{Details: map[string]string{detailURLDigest: digest}}
}

// auditURLDigest returns the digest an audit entry records of raw's path and
// query: "hmac-v<version>:" and the hexadecimal HMAC-SHA-256 under the key
// derived from the installation key for audit URLs (secret.AuditURL), whose
// version is named so it can be computed again after a newer one is added.
// Two entries of one URL carry the same digest. It is "" for a URL with
// nothing past its origin, and "unavailable" when no key can be derived,
// which then writes nothing of the URL's rest at all.
func (c *core) auditURLDigest(raw string) string {
	rest, ok := tenant.URLRest(raw)
	if !ok {
		return ""
	}
	if c.keys == nil {
		return "unavailable"
	}
	version := c.keys.SealVersion()
	mac, err := c.keys.URLMAC(version, []byte(rest))
	if err != nil {
		return "unavailable"
	}
	return "hmac-v" + strconv.FormatUint(uint64(version), 10) + ":" + hex.EncodeToString(mac)
}
