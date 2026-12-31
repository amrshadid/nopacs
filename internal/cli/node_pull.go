// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strconv"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/pullwindow"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// nodePullFlags are the flags of when and how fast studies are pulled in
// from a node, for create and for update.
type nodePullFlags struct {
	windows        []string
	none           bool
	zone           string
	bytesPerSecond string
	studiesPerHour int64
}

// add registers the flags on a command.
func (f *nodePullFlags) add(cmd *cobra.Command, forUpdate bool) {
	fl := cmd.Flags()
	fl.StringArrayVar(&f.windows, "pull-window", nil, "when studies may be pulled from the node: "+pullwindow.Form+"; an end before the start is the next day's; repeat for more (default at any time)")
	fl.StringVar(&f.zone, "pull-time-zone", "", "the time zone the windows are read in, an IANA name such as Europe/Paris (default the server's own)")
	fl.StringVar(&f.bytesPerSecond, "max-bytes-per-second", "", "dicomweb: the most bytes a second read from the node, over every retrieve together: a number of bytes or one with a unit, such as 10MiB, from 64KiB; 0 for no bound (default 0)")
	fl.Int64Var(&f.studiesPerHour, "max-studies-per-hour", 0, "dimse: the most studies begun from the node in any hour, over every retrieve together, from 1 to 10000; 0 for no bound")
	if forUpdate {
		fl.BoolVar(&f.none, "no-pull-windows", false, "remove every pull window, so studies are pulled at any time")
		cmd.MarkFlagsMutuallyExclusive("pull-window", "no-pull-windows")
	}
}

// set puts what the flags say into n, naming each field given with touch.
// A rate that is not the node's kind is the server's to refuse, which names
// it.
func (f *nodePullFlags) set(n *v1.Node, touch func(flag, path string) bool) error {
	var err error
	if f.none {
		touch("no-pull-windows", string(tenant.FieldNodePullWindows))
	}
	if touch("pull-window", string(tenant.FieldNodePullWindows)) {
		for _, text := range f.windows {
			w, err := pullwindow.Parse(text)
			if err != nil {
				return err
			}
			n.PullWindows = append(n.PullWindows, w)
		}
	}
	if touch("pull-time-zone", string(tenant.FieldNodePullZone)) {
		n.PullTimeZone = f.zone
	}
	if touch("max-bytes-per-second", string(tenant.FieldNodeByteRate)) {
		if n.MaxBytesPerSecond, err = parseSize("max-bytes-per-second", f.bytesPerSecond); err != nil {
			return err
		}
	}
	if touch("max-studies-per-hour", string(tenant.FieldNodeStudyRate)) {
		if n.MaxStudiesPerHour, err = boundedInt32("max-studies-per-hour", f.studiesPerHour, 0, tenant.MaxNodeStudiesPerHour); err != nil {
			return err
		}
	}
	return nil
}

// pullRateText says how fast studies are pulled in from a node.
func pullRateText(n *v1.Node) string {
	switch {
	case n.GetMaxBytesPerSecond() > 0:
		return "at most " + output.Bytes(n.GetMaxBytesPerSecond()) + " a second"
	case n.GetMaxStudiesPerHour() > 0:
		return "at most " + strconv.Itoa(int(n.GetMaxStudiesPerHour())) + " studies in any hour"
	}
	return "no bound"
}
