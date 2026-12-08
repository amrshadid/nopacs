// SPDX-License-Identifier: Apache-2.0

package settings

import "errors"

// Deface is whether the head MR and CT series a tenant archives have their
// face and ears removed at reception (ParseDeface): DefaceOff, the default,
// archives each series as it comes; DefaceOn defaces each head volume that
// can be and archives one that cannot as it came, with the reason recorded;
// DefaceRequired holds one that cannot be in quarantine, never archiving it
// with a face. A receiver or an archive rule may name its own mode in place
// of it. The tenant's value is set by the installation's admin only, so a
// tenant's own admin cannot lower what the installation requires, and a
// receiver or rule that turns it down below required needs the
// installation's admin too.
const Deface = "deface"

// The values of deface.
const (
	DefaceOff      = "off"
	DefaceOn       = "on"
	DefaceRequired = "required"
)

// DefaceModes are the values of deface, in the order a program offers
// them.
var DefaceModes = []string{DefaceOff, DefaceOn, DefaceRequired}

// ParseDeface reads deface: off, on or required.
func ParseDeface(v string) (string, error) {
	switch v {
	case DefaceOff, DefaceOn, DefaceRequired:
		return v, nil
	}
	return "", errors.New("is off, on or required")
}

// defaceDefinitions are the settings of defacing.
func defaceDefinitions() []Definition {
	return []Definition{{
		// Off: defacing changes the pixels of what is archived, which a site
		// decides for itself; radiotherapy planning CTs lose structures near
		// the face, so it is never turned on unasked.
		Name:                    Deface,
		Default:                 DefaceOff,
		TenantOverride:          true,
		TenantSetByInstallation: true,
		Validate:                func(v string) error { _, err := ParseDeface(v); return err },
	}}
}
