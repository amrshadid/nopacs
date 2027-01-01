// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// defaceFlagHelp explains --deface on receiver create and update.
const defaceFlagHelp = "whether the face and ears of head MR and CT series it archives are removed: off; on, a series that cannot be is archived as it came with the reason; " +
	"required, such a series is held (deface_failed), as are a scout image that may show a face and an RT Structure Set drawn on a defaced series; follow, the default, takes the tenant's setting deface. " +
	"Off or on where the tenant requires defacing is the installation's admin's to set"

// defaceModes are the words --deface takes, by the contract's mode.
var defaceModes = map[string]v1.DefaceMode{
	"follow":   v1.DefaceMode_DEFACE_MODE_UNSPECIFIED,
	"off":      v1.DefaceMode_DEFACE_MODE_OFF,
	"on":       v1.DefaceMode_DEFACE_MODE_ON,
	"required": v1.DefaceMode_DEFACE_MODE_REQUIRED,
}

// parseDeface returns the mode --deface names.
func parseDeface(s string) (v1.DefaceMode, error) {
	if m, ok := defaceModes[s]; ok {
		return m, nil
	}
	return 0, fault.New(fault.Invalid, fmt.Sprintf("--deface %q is not follow, off, on or required", output.Clean(s)))
}

// defaceText is a receiver's defacing mode as a person reads it.
func defaceText(m v1.DefaceMode) string {
	switch m {
	case v1.DefaceMode_DEFACE_MODE_OFF:
		return "off"
	case v1.DefaceMode_DEFACE_MODE_ON:
		return "on"
	case v1.DefaceMode_DEFACE_MODE_REQUIRED:
		return "required"
	}
	return "follows the tenant's setting deface"
}

// ruleDefaceText is an archive rule's defacing mode in a table's cell: the
// mode, or "follows" when the rule leaves the choice to the receiver and the
// tenant.
func ruleDefaceText(m v1.DefaceMode) string {
	if m == v1.DefaceMode_DEFACE_MODE_UNSPECIFIED {
		return "follows"
	}
	return defaceText(m)
}

// defacingPairs is a series' defacing as a labeled value, none when the
// series holds no record (defacing was off, or it is not a head volume).
func defacingPairs(d *v1.Defacing) []output.Pair {
	if d == nil {
		return nil
	}
	return []output.Pair{{Label: "Defacing", Value: defacingText(d)}}
}

// defacedCell is a series' defacing in a table's cell: yes, no with the
// reason, or "-" for no record.
func defacedCell(d *v1.Defacing) string {
	switch {
	case d == nil:
		return "-"
	case d.GetDefaced():
		return "yes"
	}
	return "no (" + output.Clean(d.GetReason()) + ")"
}

// defacingText is what defacing did to a series, as a person reads it: the
// face removed with how many voxels, or the reason it was not; "-" when the
// series holds no record (defacing was off, an earlier version left the
// series alone, or it holds no CT or MR image).
func defacingText(d *v1.Defacing) string {
	switch {
	case d == nil:
		return "-"
	case d.GetDefaced():
		return "face removed (" + strconv.FormatInt(d.GetVoxelsChanged(), 10) + " voxels set to the background; head overlap " +
			strconv.FormatFloat(d.GetHeadOverlap(), 'f', 2, 64) + ")"
	case d.GetReason() == tenant.DefaceCausePartly:
		return "removed from some of its images only (partly_defaced); the others, a scout among them, are archived as they came"
	}
	return "not removed: " + output.Clean(d.GetReason()) + "; archived as it came"
}
