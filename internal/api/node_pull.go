// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strconv"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// setPulling gives n when and how fast a request says studies are pulled in
// from it. field names the request's node. Each window's words are read
// here; the rules of the whole are the port's (tenant.Node.PullFault).
func setPulling(field string, n *tenant.Node, m *v1.Node) error {
	n.PullZone, n.MaxBytesPerSecond, n.MaxStudiesPerHour = m.GetPullTimeZone(), m.GetMaxBytesPerSecond(), int(m.GetMaxStudiesPerHour())
	path := field + "." + string(tenant.FieldNodePullWindows)
	if len(m.GetPullWindows()) > tenant.MaxPullWindows {
		return invalid(path, "names at most "+strconv.Itoa(tenant.MaxPullWindows)+" windows")
	}
	for i, wm := range m.GetPullWindows() {
		at := path + "[" + strconv.Itoa(i) + "]"
		var w tenant.PullWindow
		for _, d := range wm.GetDays() {
			if d < v1.Weekday_WEEKDAY_MONDAY || d > v1.Weekday_WEEKDAY_SUNDAY {
				return invalid(at+".days", "names a day that is none of the week's")
			}
			// The contract counts from Monday, 1, to Sunday, 7.
			w.Days = append(w.Days, time.Weekday(d%7))
		}
		var err error
		if w.Start, err = tenant.ParsePullStart(wm.GetStart()); err != nil {
			return invalid(at+".start", fault.Message(err))
		}
		if w.End, err = tenant.ParsePullEnd(wm.GetEnd()); err != nil {
			return invalid(at+".end", fault.Message(err))
		}
		n.PullWindows = append(n.PullWindows, w)
	}
	return nil
}

// pullFault returns the refusal of when and how fast studies are pulled in
// from n, naming the request's field that breaks its rule, or nil.
func pullFault(field string, n tenant.Node) error {
	if f, why := n.PullFault(); f != "" {
		return invalid(field+"."+string(f), why)
	}
	return nil
}

// nodeFieldOf is fieldOf for a change of a node: a refusal of when or how
// fast studies are pulled in from it begins with the setting's name
// (tenant.Node.Validate), which is said as the request's field, node.<name>.
func nodeFieldOf(err error) error {
	for _, f := range []tenant.NodeField{tenant.FieldNodePullWindows, tenant.FieldNodePullZone, tenant.FieldNodeByteRate, tenant.FieldNodeStudyRate} {
		if why, ok := strings.CutPrefix(fault.Message(err), string(f)+" "); ok && fault.KindOf(err) == fault.Invalid {
			return invalid("node."+string(f), why)
		}
	}
	return fieldOf("node", err)
}

// pullWindowMessages returns windows as the contract writes them.
func pullWindowMessages(windows []tenant.PullWindow) []*v1.PullWindow {
	var out []*v1.PullWindow
	for _, w := range windows {
		m := &v1.PullWindow{Start: w.Start.String(), End: w.End.String()}
		for _, d := range w.Days {
			m.Days = append(m.Days, v1.Weekday((d+6)%7+1)) // #nosec G115 -- a day of the week, 1 to 7
		}
		out = append(out, m)
	}
	return out
}
