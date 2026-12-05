// SPDX-License-Identifier: Apache-2.0

package output

import (
	"fmt"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// EditChanges reads a header edit's changes, each set first, in the order
// given: set holds Tag=Value pairs and remove holds tags. The command line and
// the interactive program both read them here, so one typed change sends the
// same request from either; setName and removeName are what each calls the
// two lists ("--set" and "--remove", or the program's fields), so a refusal
// names the place it came from. A tag is trimmed of the spaces around it. A
// value is trimmed of its trailing spaces only: they are padding in every
// string value representation, but leading spaces are content in a Short,
// Long or Unlimited Text (ST, LT, UT) value (PS3.5 6.2), which the change
// does not know it sets, so they are written as typed.
func EditChanges(set, remove []string, setName, removeName string) ([]*v1.EditChange, error) {
	var out []*v1.EditChange
	for _, s := range set {
		k, v, ok := strings.Cut(s, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, fault.New(fault.Invalid, fmt.Sprintf("%s %q is not Tag=Value", setName, Clean(strings.TrimSpace(s))))
		}
		out = append(out, &v1.EditChange{Attribute: strings.TrimSpace(k), Value: strings.TrimRight(v, " ")})
	}
	for _, k := range remove {
		if strings.TrimSpace(k) == "" {
			return nil, fault.New(fault.Invalid, removeName+" names no attribute")
		}
		out = append(out, &v1.EditChange{Attribute: strings.TrimSpace(k), Remove: true})
	}
	if len(out) == 0 {
		return nil, fault.New(fault.Invalid, fmt.Sprintf("name what to change: %s Tag=Value to set, or %s Tag to remove", setName, removeName))
	}
	return out, nil
}
