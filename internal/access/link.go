// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/binary"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// MaxLinkLifetime is the longest a download link lives: fifteen minutes,
// long enough for a person to paste it into a browser or for a pipeline's
// node to start its fetch, and short enough that a link copied into a
// ticket, a chat or a proxy's log is dead before anyone reads it there. A
// link needs no row in any database, so it cannot be withdrawn one by one;
// its short life, and the check of its key at every fetch, are what bound
// it.
const MaxLinkLifetime = 15 * time.Minute

// maxLinkToken bounds the token a request may present, in bytes as sent:
// room for the longest target (three labels of 128 bytes, an instance id
// of 64, a tenant's name and a route) in base64, and far less than a URL
// may be, so a stranger's query is never decoded at any length.
const maxLinkToken = 2048

// linkFormat is the first byte of every link's signed bytes: the version of
// their layout, so a later layout is told apart instead of misread.
const linkFormat = 1

// linkParts is how many texts a link's signed bytes hold after its end: the
// key's id and each part of its target.
const linkParts = 6

// linkDomain is prefixed to the signed bytes before the MAC is taken, so a
// MAC made of the same bytes for any other use of the same derived key
// could never pass as a link's.
const linkDomain = "nopacs download link\x00"

// The reasons a refused link's audit entry records, beside those of a key.
const (
	reasonLinkMalformed = "download link not made by this server"
	reasonLinkExpired   = "download link expired"
	reasonLinkScope     = "download link used for something it does not name"
)

// LinkTarget is what a download link lets its holder fetch: one instance of
// one tenant, through one route, and nothing else.
type LinkTarget struct {
	// Tenant is the tenant's name, as the route's path names it.
	Tenant string
	// Path is the series' "<patient>/<study>/<series>" as the route's path
	// carries it, which Check compares with Request.Target whole.
	Path string
	// Instance is the instance's id, the last segment of the route's path,
	// which the route's handler compares (Principal.Link).
	Instance string
	// SHA256 is the instance's archived SHA-256, in lowercase hexadecimal,
	// which the route's handler compares with the instance it finds: a
	// replace or an edit after the link was made gives the instance other
	// bytes, which the link was not made for.
	SHA256 string
	// Method is the route's pattern, the method its requests are checked
	// and audited under.
	Method string
}

// Link is a download link as its token says: its target, the key that made
// it, and when it ends.
type Link struct {
	// Target is what it lets its holder fetch.
	Target LinkTarget
	// KeyID is the id of the key that made it, which every fetch is
	// checked and audited as.
	KeyID string
	// Expires is when it ends: a fetch at or after it is refused.
	Expires time.Time
}

// LinkToken is the credential of a request that presents a download link
// instead of a key: the token the server read from the request's query.
// Authenticate checks the token's MAC and expiry and then reads the key
// that made it, as it reads a presented key, so the request is that key's
// with its state, its rules and its grants as they are at the fetch; Check
// lets it do only what the link names, and only as a reader.
func LinkToken(token string) Credential {
	return Credential{link: token}
}

// Link returns the download link the caller presented, and whether it
// presented one rather than a key.
func (p Principal) Link() (Link, bool) {
	if p.link == nil {
		return Link{}, false
	}
	return *p.link, true
}

// MintLink returns the token of a download link to target that ends at
// expires, made by the key d's caller presented. It is given only to a
// key: a link is ended by revoking or suspending the key that made it, and
// the local operator has no key to revoke (Precondition). A caller
// that presented a link may make none (Denied), so a link never outlives
// its own end through another. expires must be after now and at most
// MaxLinkLifetime from it (Invalid otherwise: the caller's bound is
// checked before this). The installation key's highest version signs it.
func (a *Access) MintLink(d Decision, target LinkTarget, expires time.Time) (string, error) {
	if !d.checked() {
		return "", fault.New(fault.Denied, MessageDenied)
	}
	p := d.principal
	switch {
	case p.link != nil || p.study != nil:
		return "", fault.New(fault.Denied, MessageDenied)
	case !p.isKey:
		return "", fault.New(fault.Precondition, "a download link is made by a key, which revoking ends; the local socket's caller holds none, so it uses a key to make one")
	case a.keys == nil:
		return "", fault.New(fault.Internal, "access: no installation key to sign a download link with")
	}
	now := a.clock()
	if !expires.After(now) || expires.Sub(now) > MaxLinkLifetime {
		return "", fault.New(fault.Invalid, "a download link ends after now and within 15 minutes")
	}
	version := a.keys.SealVersion()
	body := linkBody(version, Link{Target: target, KeyID: p.key.ID, Expires: expires})
	if body == nil {
		return "", fault.New(fault.Invalid, "a download link's target is too long")
	}
	mac, err := a.keys.LinkMAC(version, append([]byte(linkDomain), body...))
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(append(body, mac...)), nil
}

// linkBody lays out the signed bytes of a link: the format, the key
// version that signs it, its end in Unix seconds, then the key's id and
// each part of the target, each after its length in two bytes. It returns
// nil when a part is longer than two bytes can count.
func linkBody(version uint32, l Link) []byte {
	b := []byte{linkFormat}
	b = binary.BigEndian.AppendUint32(b, version)
	b = binary.BigEndian.AppendUint64(b, uint64(l.Expires.Unix())) //nolint:gosec // G115: a time after now, never negative.
	for _, s := range []string{l.KeyID, l.Target.Tenant, l.Target.Path, l.Target.Instance, l.Target.SHA256, l.Target.Method} {
		if len(s) > 0xffff {
			return nil
		}
		b = binary.BigEndian.AppendUint16(b, uint16(len(s))) //nolint:gosec // G115: bounded to 0xffff just above.
		b = append(b, s...)
	}
	return b
}

// readLink returns the link token holds, or the reason it is refused: not
// one this installation's key signed (malformed, too long, a key version
// that is not the key file's newest, a MAC that does not match, compared in
// constant time), or ended at now. A link signed under an older version is
// refused though it has time left: whoever saw the old key file can sign one
// in the name of any key. The MAC is checked before anything the
// token says is believed.
func (a *Access) readLink(token string, now time.Time) (Link, string) {
	if a.keys == nil || len(token) > maxLinkToken {
		return Link{}, reasonLinkMalformed
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	const macSize = 32
	if err != nil || len(raw) < 1+4+8+linkParts*2+macSize || raw[0] != linkFormat {
		return Link{}, reasonLinkMalformed
	}
	body, mac := raw[:len(raw)-macSize], raw[len(raw)-macSize:]
	version := binary.BigEndian.Uint32(body[1:5])
	want, err := a.keys.LinkMAC(version, append([]byte(linkDomain), body...))
	if err != nil || !hmac.Equal(mac, want) {
		return Link{}, reasonLinkMalformed
	}
	secs := binary.BigEndian.Uint64(body[5:13])
	rest := body[13:]
	var parts [linkParts]string
	for i := range parts {
		if len(rest) < 2 {
			return Link{}, reasonLinkMalformed
		}
		n := int(binary.BigEndian.Uint16(rest))
		if len(rest) < 2+n {
			return Link{}, reasonLinkMalformed
		}
		parts[i], rest = string(rest[2:2+n]), rest[2+n:]
	}
	if len(rest) != 0 || secs > uint64(now.Add(MaxLinkLifetime).Unix()) { //nolint:gosec // G115: now is after 1970.
		// A link signed to end later than any link may cannot have been made
		// by this server's MintLink at a time it has passed.
		return Link{}, reasonLinkMalformed
	}
	l := Link{KeyID: parts[0], Target: LinkTarget{Tenant: parts[1], Path: parts[2], Instance: parts[3], SHA256: parts[4], Method: parts[5]},
		Expires: time.Unix(int64(secs), 0)} //nolint:gosec // G115: bounded just above.
	if !now.Before(l.Expires) {
		return Link{}, reasonLinkExpired
	}
	return l, ""
}

// authenticateLink is authenticate for a presented link: the token's MAC
// and end first, then the key that made it, read now and refused as a
// presented key is when it is revoked, expired, suspended or gone, or its
// own rules refuse the request. No secret is compared: the MAC proves the
// server made the link for that key.
func (a *Access) authenticateLink(ctx context.Context, token string, facts Request, entry *master.AuditEntry) (Principal, string, error) {
	l, reason := a.readLink(token, entry.Time)
	if reason != "" {
		return Principal{}, reason, nil
	}
	entry.KeyID = l.KeyID
	k, err := a.store.Key(ctx, l.KeyID)
	if fault.KindOf(err) == fault.NotFound {
		return Principal{}, reasonUnknownKey, nil
	}
	if err != nil {
		return Principal{}, "", err
	}
	*entry = markMaskedKey(*entry, k.Masked)
	if reason := keyState(k, entry.Time); reason != "" {
		return Principal{}, reason, nil
	}
	if reason := a.ruleReason(k, facts, *entry); reason != "" {
		return Principal{}, reason, nil
	}
	k.Hash = nil
	return Principal{key: k, isKey: true, link: &l}, "", nil
}

// allows reports whether a request that needs req, with facts, is the one
// the link names: reader on the link's tenant, through its route, for its
// object, and nothing a masked key or a change would add.
func (l Link) allows(req Requirement, facts Request) bool {
	return req.kind == needTenant && req.role == master.RoleReader && req.tenant == l.Target.Tenant &&
		facts.Method == l.Target.Method && facts.Target != "" && facts.Target == l.Target.Path &&
		!req.originals && !req.destination && !req.writes && !req.bulk
}
