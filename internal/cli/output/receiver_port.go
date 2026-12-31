// SPDX-License-Identifier: Apache-2.0

package output

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// PortSharers names the receivers of all, a tenant's receivers, that listen on
// the port and address of r beside it, each with the AE title that tells it
// apart; "" when r has its port to itself, or has none.
func PortSharers(r *v1.Receiver, all []*v1.Receiver) string {
	d := r.GetDimse()
	if d == nil {
		return ""
	}
	var out []string
	for _, o := range all {
		if od := o.GetDimse(); od != nil && o.GetName() != r.GetName() && od.GetPort() == d.GetPort() && od.GetBindAddress() == d.GetBindAddress() {
			title := "AE title " + od.GetAeTitle()
			if !o.GetEnabled() {
				title += ", disabled"
			}
			out = append(out, Clean(o.GetName()+" ("+title+")"))
		}
	}
	return strings.Join(out, ", ")
}
