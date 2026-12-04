// SPDX-License-Identifier: Apache-2.0

package output

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// QRCertMark divides a Query/Retrieve caller rule's title and range from the
// digest of the client certificate it names.
const QRCertMark = "+sha256:"

// ParseQRCaller reads a Query/Retrieve caller rule as a person writes it:
// TITLE@CIDR or @CIDR, and +sha256:DIGEST to name a client certificate, with
// or without a title or a range (receiver.proto, CallerRule). ok is false
// for a rule that names neither a range nor a certificate: an AE title alone
// is a label any program may send, and the server refuses it. The rule is
// otherwise as written; the server checks the range and the digest. The
// command line and the interactive program read rules here, so both take
// the same words.
func ParseQRCaller(text string) (rule *v1.CallerRule, ok bool) {
	text = strings.TrimSpace(text)
	head, cert := text, ""
	if i := strings.LastIndex(text, QRCertMark); i >= 0 {
		head, cert = text[:i], text[i+len(QRCertMark):]
	}
	// An AE title may hold "@", a range never does, so the last "@" divides
	// them.
	title, cidr := head, ""
	if at := strings.LastIndex(head, "@"); at >= 0 {
		title, cidr = head[:at], head[at+1:]
	}
	rule = &v1.CallerRule{CallingAeTitle: title, AddressRange: cidr, CertificateSha256: cert}
	return rule, cidr != "" || cert != ""
}

// QRCallerText writes a caller rule as ParseQRCaller reads it: TITLE, @CIDR
// or TITLE@CIDR, and +sha256:DIGEST when it names a certificate.
func QRCallerText(c *v1.CallerRule) string {
	var out string
	switch {
	case c.GetAddressRange() == "":
		out = c.GetCallingAeTitle()
	case c.GetCallingAeTitle() == "":
		out = "@" + c.GetAddressRange()
	default:
		out = c.GetCallingAeTitle() + "@" + c.GetAddressRange()
	}
	if c.GetCertificateSha256() != "" {
		out += QRCertMark + c.GetCertificateSha256()
	}
	return out
}
