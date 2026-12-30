// SPDX-License-Identifier: Apache-2.0

package access

import (
	"strconv"

	"github.com/amrshadid/nopacs/internal/secret"
)

// Credential is what a request presents: a key, the local operator, or
// nothing. The zero Credential is a request with no key.
type Credential struct {
	key       string
	localUser string
	local     bool
	// link is the token of a presented download link (LinkToken).
	link string
	// owner is the id of a key whose standing a token the server itself
	// checked vouches for (ForKey).
	owner string
	// study is a presented study link, as the server found it by its token
	// (ForStudyLink).
	study *StudyLink
	// unread marks a link's token that could not be looked up (UnreadLink).
	unread bool
	// accepted is the caller Authenticate found good; nil for a credential
	// that has not been through it. Only Authenticate sets it, so no other
	// package can make a credential that skips the reading of its key.
	accepted *Principal
	// reread makes Check read an accepted key again (Reread).
	reread bool
}

// APIKey is a credential of a presented key, nopacs_<id>_<secret>. The server
// takes it from the Authorization header, strips the "Bearer" scheme and the
// space after it (the scheme compared case-insensitively, RFC 6750 2.1), and
// passes only the key: anything else, such as the scheme left in, is a
// malformed key. The empty string is a request with no key.
func APIKey(presented string) Credential {
	return Credential{key: presented}
}

// LocalOperator is the credential of a request on the installation's local
// socket, made by the operating system user with this id (a uid, or a SID on
// Windows). It makes its holder admin on the installation and on every
// tenant, so only the server may call it, in package internal/server, and
// only after the socket has shown the caller is the user that runs the
// server: whoever that user is can read the installation's files anyway. A
// test of this package fails if any other package calls it. An empty user id,
// or one holding a control character or longer than an audit field, is
// refused as unauthenticated.
func LocalOperator(userID string) Credential {
	return Credential{localUser: userID, local: true}
}

// String prints which sort of credential it is and never the key, so a
// credential that reaches a log by mistake carries no secret.
func (c Credential) String() string {
	switch {
	case c.accepted != nil && c.accepted.isLoc:
		return "access.LocalOperator(" + strconv.QuoteToASCII(c.accepted.local) + ", accepted)"
	case c.accepted != nil && c.accepted.link != nil:
		return "access.Credential(link, accepted)"
	case c.accepted != nil && c.accepted.study != nil:
		return "access.Credential(study link, accepted)"
	case c.accepted != nil:
		return "access.Credential(key, accepted)"
	case c.link != "":
		return "access.Credential(link)"
	case c.study != nil:
		return "access.Credential(study link)"
	case c.unread:
		return "access.Credential(link not read)"
	case c.owner != "":
		return "access.Credential(owner)"
	case c.local:
		return "access.LocalOperator(" + strconv.QuoteToASCII(c.localUser) + ")"
	case c.key == "":
		return "access.Credential(none)"
	}
	return "access.Credential(key)"
}

// Reread returns c marked so that Check, given it, reads the key again and
// refuses it if it has been revoked or removed since Authenticate accepted
// it. The server marks a credential so when time it does not bound has
// passed between the two, such as the reading of the request's message,
// which may take as long as the body's read bound: the decision to allow
// is made on the key as it is then. A credential Authenticate did not
// accept is returned unchanged; its key is read by Check anyway.
func (c Credential) Reread() Credential {
	if c.accepted != nil {
		c.reread = true
	}
	return c
}

// GoString is String, for the %#v verb.
func (c Credential) GoString() string { return c.String() }

// UnreadLink is the credential of a request whose link's token has the form
// of one and could not be looked up: the tenant's database does not answer, or
// another installation holds the tenant. It is refused as a forged token is,
// so the answer says nothing of the tenant, and the audit entry says the token
// was not judged. The server slows the caller as it does for a forged token
// and never blocks its address for it (Unread).
func UnreadLink() Credential { return Credential{unread: true} }

// Unread reports whether c is UnreadLink: a refusal of it says nothing about
// who sent it.
func (c Credential) Unread() bool { return c.unread }

// KeyShaped reports whether c is a presented key of a key's exact form,
// nopacs_, an id and a secret of their lengths in base58
// (secret.ParseAPIKey), judged on its characters alone: no store is read.
// The server lets such a key be checked from an address blocked for failed
// calls, so a flood of malformed values from a shared address cannot lock
// out the good keys behind it, while anything else from that address is
// refused without costing a read.
func (c Credential) KeyShaped() bool {
	if c.local || c.link != "" || c.owner != "" || c.study != nil || c.key == "" {
		return false
	}
	_, _, err := secret.ParseAPIKey(c.key)
	return err == nil
}

// ByLink reports whether Authenticate accepted c for a link (a study link, a
// download package's, one file's) and not for the key itself: the request
// acts for the key, and whoever sent it need not hold the key. The server
// counts such a request, refused for a grant the key lost, against the
// address and never against the key, which its own holder goes on using.
func (c Credential) ByLink() bool {
	return c.accepted != nil && (c.accepted.link != nil || c.accepted.study != nil || c.accepted.vouched)
}

// KeyID returns the id of the key Authenticate accepted in c, or "" for a
// credential it did not accept or the local operator. The server keys its
// count of a key's refused calls by it.
func (c Credential) KeyID() string {
	if c.accepted == nil || !c.accepted.isKey {
		return ""
	}
	return c.accepted.key.ID
}

// LocalUser returns the operating system user id of the local operator
// Authenticate accepted in c, and whether c is one. Like KeyID it only names
// who asked: what the caller may do is Check's to say.
func (c Credential) LocalUser() (string, bool) {
	if c.accepted == nil || !c.accepted.isLoc {
		return "", false
	}
	return c.accepted.local, true
}
