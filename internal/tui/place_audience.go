// SPDX-License-Identifier: Apache-2.0

package tui

// Audience says in words who is offered the place, for the reference page of
// the screens. The server checks every call whatever is offered, so this is
// what the program shows, not what it enforces.
func (p Place) Audience() string {
	n := p.need
	var who string
	switch {
	case n.anyone:
		return "anyone, with or without a key"
	case n.local:
		return "the local operator only"
	case n.holder:
		return "a key, for itself"
	case n.installation:
		who = "an admin of the installation"
	case n.role != 0:
		who = "at least " + roleWord(n) + " on the tenant"
	default:
		who = "any key that holds a grant"
	}
	if n.plain {
		who += ", not a masked key"
	}
	return who
}

// roleWord names the least role a need asks for.
func roleWord(n need) string {
	switch n.role.String() {
	case "ROLE_READER":
		return "reader"
	case "ROLE_WRITER":
		return "writer"
	case "ROLE_OPERATOR":
		return "operator"
	case "ROLE_ADMIN":
		return "admin"
	case "ROLE_UPLOADER":
		return "uploader"
	}
	return "a role"
}
