// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// callerRuleValue returns who a caller rule of a request names.
func callerRuleValue(m *v1.CallerRule) tenant.CallerRule {
	return tenant.CallerRule{CallingAETitle: trimAE(m.GetCallingAeTitle()), AddressRange: m.GetAddressRange(), CertificateSHA256: m.GetCertificateSha256()}
}

// plainCallerRule returns who the rule at field names, refusing the settings
// only a Query/Retrieve block's caller has: taken and dropped, they would
// leave a person to think a caller is held to them.
func plainCallerRule(field string, m *v1.CallerRule) (tenant.CallerRule, error) {
	const rule = "is a setting of a query_retrieve caller only"
	switch {
	case m.GetMoveDestinations() != nil:
		return tenant.CallerRule{}, invalid(field+".move_destinations", rule)
	case m.MaxAssociations != nil:
		return tenant.CallerRule{}, invalid(field+".max_associations", rule)
	}
	return callerRuleValue(m), nil
}

// plainCallerRules returns the rules of the list at field (plainCallerRule).
func plainCallerRules(field string, list []*v1.CallerRule) ([]tenant.CallerRule, error) {
	var out []tenant.CallerRule
	for i, m := range list {
		r, err := plainCallerRule(field+"["+strconv.Itoa(i)+"]", m)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// qrCallerValues returns the callers of a Query/Retrieve block, each with its
// own settings as far as the request gives them (receiver.proto, CallerRule).
func qrCallerValues(field string, list []*v1.CallerRule) ([]tenant.QRCaller, error) {
	var out []tenant.QRCaller
	for i, m := range list {
		at := field + "[" + strconv.Itoa(i) + "]"
		c := tenant.QRCaller{CallerRule: callerRuleValue(m), MaxAssociations: int(m.GetMaxAssociations())}
		if d := m.GetMoveDestinations(); d != nil {
			if len(d.GetSenders()) > tenant.MaxQRDestinations {
				return nil, invalid(at+".move_destinations.senders", "names at most 64 senders")
			}
			c.Destinations = &tenant.QRCallerDestinations{Senders: d.GetSenders()}
		}
		if m.MaxAssociations != nil && m.GetMaxAssociations() == 0 {
			// A program that means "none at all" and one that means "no
			// limit" would both write it; neither is guessed.
			return nil, invalid(at+".max_associations", "is at least 1 when given; leave it out for no limit of the caller's own, or remove the caller to admit none")
		}
		out = append(out, c)
	}
	return out, nil
}

// callerRuleMessage returns a caller rule as the contract answers it.
func callerRuleMessage(r tenant.CallerRule) *v1.CallerRule {
	return &v1.CallerRule{CallingAeTitle: r.CallingAETitle, AddressRange: r.AddressRange, CertificateSha256: r.CertificateSHA256}
}

// qrCallerMessage returns a Query/Retrieve caller as the contract answers it:
// a list of its own present though empty, and a limit only when it has one.
func qrCallerMessage(c tenant.QRCaller) *v1.CallerRule {
	m := callerRuleMessage(c.CallerRule)
	if c.Destinations != nil {
		m.MoveDestinations = &v1.CallerDestinations{Senders: c.Destinations.Senders}
	}
	if c.MaxAssociations != 0 {
		n := int32(c.MaxAssociations) //nolint:gosec // G115: at most tenant.MaxReceiverAssociations.
		m.MaxAssociations = &n
	}
	return m
}

// qrCallerText returns a Query/Retrieve caller as an audit entry names it:
// TITLE@CIDR, "+sha256:" and its certificate's digest, "+to:" and each
// destination of a list of its own ("+to:" alone for an empty one), and
// "+max:" and its own limit, each only when the rule has it.
func qrCallerText(c tenant.QRCaller) string {
	out := c.CallingAETitle + "@" + c.AddressRange
	if c.CertificateSHA256 != "" {
		out += "+sha256:" + c.CertificateSHA256
	}
	if d := c.Destinations; d != nil {
		if len(d.Senders) == 0 {
			out += "+to:"
		}
		for _, s := range d.Senders {
			out += "+to:" + s
		}
	}
	if c.MaxAssociations != 0 {
		out += "+max:" + strconv.Itoa(c.MaxAssociations)
	}
	return out
}
