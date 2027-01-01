// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// defaceWords is a receiver's defacing mode as a person reads it; empty for
// a receiver that follows its tenant's setting, which the page leaves out.
func defaceWords(m v1.DefaceMode) string {
	switch m {
	case v1.DefaceMode_DEFACE_MODE_OFF:
		return "off: faces are kept"
	case v1.DefaceMode_DEFACE_MODE_ON:
		return "on: a head that cannot be defaced is archived as it came"
	case v1.DefaceMode_DEFACE_MODE_REQUIRED:
		return "required: a head that cannot be defaced is held"
	}
	return ""
}

// lblDeface is the field of a receiver's defacing mode.
const lblDeface = "Deface"

// defaceChoices are the defacing modes a receiver may hold, as the command
// line's --deface names them; follow leaves the choice to the tenant.
var defaceChoices = []string{"follow", "off", "on", "required"}

// defaceField is the choice of a receiver's defacing mode, starting at what
// it holds. A mode below the tenant's required is the installation's choice,
// which the server checks and audits.
func defaceField(held v1.DefaceMode) formField {
	sel := 0
	if held > v1.DefaceMode_DEFACE_MODE_UNSPECIFIED && int(held) < len(defaceChoices) {
		sel = int(held)
	}
	return formField{label: lblDeface, choices: defaceChoices, sel: sel,
		hint: "follow: the tenant's setting; off keeps faces; on removes the face of a head MR or CT and archives one it cannot as it came; required holds it. Off or on where the tenant says required needs an admin of the installation"}
}

// defaceChoiceOf is the word of defaceChoices for a mode: follow for the
// unspecified one and for a value this client does not know.
func defaceChoiceOf(m v1.DefaceMode) string {
	if m <= v1.DefaceMode_DEFACE_MODE_UNSPECIFIED || int(m) >= len(defaceChoices) {
		return defaceChoices[0]
	}
	return defaceChoices[m]
}

// defaceModeOf is the mode a choice of defaceField names.
func defaceModeOf(word string) v1.DefaceMode {
	for i, w := range defaceChoices {
		if w == word {
			return v1.DefaceMode(i)
		}
	}
	return v1.DefaceMode_DEFACE_MODE_UNSPECIFIED
}

// defaceFlags are the command line's flag for a mode; none when the receiver
// follows its tenant.
func defaceFlags(m v1.DefaceMode) []string {
	if m <= v1.DefaceMode_DEFACE_MODE_UNSPECIFIED || int(m) >= len(defaceChoices) {
		return nil
	}
	return []string{"--deface", defaceChoices[m]}
}

// defacedCell is a series' defacing in a list: yes, no with the reason, or a
// dash for no record.
func defacedCell(d *v1.Defacing) string {
	switch {
	case d == nil:
		return "-"
	case d.GetDefaced():
		return "yes"
	}
	return "no: " + clean(d.GetReason())
}

// defacingPairs say what defacing did to a series: whether its face was
// removed, why not, and the measures of the fit; none when the series holds
// no record (defacing was off, an earlier version left it alone, or it is no
// CT or MR).
func defacingPairs(d *v1.Defacing) []pair {
	if d == nil {
		return nil
	}
	if d.GetReason() == tenant.DefaceCausePartly {
		return []pair{{"Face", "removed from some images only: " + d.GetReason()}, {"Method", d.GetMethod()}}
	}
	if !d.GetDefaced() {
		return []pair{{"Face", "kept: " + d.GetReason()}, {"Method", d.GetMethod()}}
	}
	return []pair{{"Face", "removed"}, {"Voxels", num(d.GetVoxelsChanged())},
		{"Head overlap", strconv.FormatFloat(d.GetHeadOverlap(), 'f', 2, 64)},
		{"Face in view", strconv.FormatFloat(100*d.GetMaskInView(), 'f', 0, 64) + "%"}, {"Method", d.GetMethod()}}
}
