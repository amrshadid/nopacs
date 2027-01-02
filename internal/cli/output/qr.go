// SPDX-License-Identifier: Apache-2.0

package output

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// QRCertMark divides a Query/Retrieve caller rule's title and range from the
// digest of the client certificate it names.
const QRCertMark = "+sha256:"

// QRToMark and QRMaxMark begin the settings a Query/Retrieve caller's rule may
// have of its own: a C-MOVE destination, and its limit of associations.
const (
	QRToMark  = "+to:"
	QRMaxMark = "+max:"
)

// ParseQRRule reads a caller of a Query/Retrieve block as a person writes it:
// who it is (ParseQRCaller), then its own settings in any order, +to:SENDER
// for each C-MOVE destination it may name and +max:N for how many
// associations it holds at once. +to: with no name gives it no destination,
// which no +to: at all does not: that gives it all of the block's.
func ParseQRRule(text string) (*v1.CallerRule, error) {
	who := strings.TrimSpace(text)
	var to []string
	none, limit := false, (*int32)(nil)
	for {
		// Settings are read from the end, each up to the "+" before it. A
		// part that holds an "@" is of the title, which may hold any mark.
		i := strings.LastIndex(who, "+")
		if i < 0 || strings.Contains(who[i:], "@") {
			break
		}
		part := who[i:]
		if name, ok := strings.CutPrefix(part, QRToMark); ok {
			if name == "" {
				none = true
			} else {
				to = append([]string{name}, to...)
			}
		} else if n, ok := strings.CutPrefix(part, QRMaxMark); ok {
			if limit != nil {
				return nil, fmt.Errorf("gives %s twice", QRMaxMark)
			}
			v, err := strconv.ParseInt(n, 10, 32)
			if err != nil || v < 1 {
				return nil, fmt.Errorf("gives a limit of associations that is not a whole number of at least 1: %s%s", QRMaxMark, Clean(n))
			}
			max := int32(v)
			limit = &max
		} else {
			break
		}
		who = who[:i]
	}
	if none && len(to) > 0 {
		return nil, errors.New("gives both no destination (" + QRToMark + " with no name) and some")
	}
	rule, ok := ParseQRCaller(who)
	if !ok {
		return nil, errors.New("names neither a range nor a certificate; write TITLE@CIDR, @CIDR or TITLE+sha256:DIGEST: " +
			"an AE title alone may be sent by any program")
	}
	if none || len(to) > 0 {
		rule.MoveDestinations = &v1.CallerDestinations{Senders: to}
	}
	rule.MaxAssociations = limit
	return rule, nil
}

// ParseQRCaller reads who a caller rule names, as a person writes it:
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

// QRCallerText writes a caller rule as ParseQRRule reads it: TITLE, @CIDR or
// TITLE@CIDR, +sha256:DIGEST when it names a certificate, and the settings of
// its own it has.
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
	if d := c.GetMoveDestinations(); d != nil {
		if len(d.GetSenders()) == 0 {
			out += QRToMark
		}
		for _, s := range d.GetSenders() {
			out += QRToMark + s
		}
	}
	if c.MaxAssociations != nil {
		out += QRMaxMark + strconv.Itoa(int(c.GetMaxAssociations()))
	}
	return out
}
