// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// wlFlags are the flags of a DIMSE receiver's worklist block
// (receiver.proto, ModalityWorklist). The block is set whole: any of them
// gives the whole block, the ones left out off or empty, and --no-wl
// removes it.
type wlFlags struct {
	callers                []string
	find, mpps, requireTLS bool
	removed                bool
}

// wlFlagNames are the flags that give the block.
var wlFlagNames = []string{"wl-caller", "wl-find", "wl-mpps", "wl-require-tls"}

// add registers the flags; --no-wl on set only.
func (f *wlFlags) add(cmd *cobra.Command, forSet bool) {
	fl := cmd.Flags()
	fl.StringArrayVar(&f.callers, "wl-caller", nil, "admit to the worklist and MPPS the caller written TITLE@CIDR, @CIDR or TITLE+sha256:DIGEST, as --qr-caller, "+
		"followed by =STATION,STATION... for the scheduled stations whose steps it sees (* for every station; default the caller's own AE title); "+
		"any --wl-* flag sets the whole worklist block, the flags left out off; repeat for more; none admits nobody")
	fl.BoolVar(&f.find, "wl-find", false, "answer Modality Worklist C-FIND")
	fl.BoolVar(&f.mpps, "wl-mpps", false, "answer N-CREATE and N-SET of Modality Performed Procedure Steps")
	fl.BoolVar(&f.requireTLS, "wl-require-tls", false, "refuse the worklist and MPPS on plain TCP; needs the receiver's TLS")
	if forSet {
		fl.BoolVar(&f.removed, "no-wl", false, "remove the worklist block: the receiver answers neither the worklist nor MPPS")
		for _, n := range wlFlagNames {
			cmd.MarkFlagsMutuallyExclusive("no-wl", n)
		}
	}
}

// given reports whether a flag spoke of the block.
func (f *wlFlags) given(cmd *cobra.Command) bool {
	fl := cmd.Flags()
	if fl.Lookup("no-wl") != nil && fl.Changed("no-wl") {
		return true
	}
	for _, n := range wlFlagNames {
		if fl.Changed(n) {
			return true
		}
	}
	return false
}

// block returns the block the flags give, nil for --no-wl, and false when no
// flag spoke of it.
func (f *wlFlags) block(cmd *cobra.Command) (*v1.ModalityWorklist, bool, error) {
	if !f.given(cmd) {
		return nil, false, nil
	}
	if f.removed {
		return nil, true, nil
	}
	if !f.find && !f.mpps {
		return nil, true, fault.New(fault.Invalid, "a worklist block answers --wl-find, --wl-mpps, or both; --no-wl removes it")
	}
	w := &v1.ModalityWorklist{Find: f.find, Mpps: f.mpps, RequireTls: f.requireTLS}
	for _, s := range f.callers {
		who, stations, _ := strings.Cut(s, "=")
		rule, ok := output.ParseQRCaller(who)
		if !ok {
			return nil, true, fault.New(fault.Invalid, fmt.Sprintf("--wl-caller %q names neither a range nor a certificate; write TITLE@CIDR, @CIDR or TITLE+sha256:DIGEST, "+
				"then =STATIONS: an AE title alone may be sent by any program", output.Clean(s)))
		}
		c := &v1.WorklistCaller{Rule: rule}
		if stations != "" {
			c.Stations = nonEmpty(strings.Split(stations, ","))
		}
		w.Callers = append(w.Callers, c)
	}
	return w, true, nil
}

// wlDetails returns a receiver's worklist block as labeled values; none for
// a receiver without one.
func wlDetails(w *v1.ModalityWorklist) []output.Pair {
	if w == nil {
		return nil
	}
	services := []string{}
	if w.GetFind() {
		services = append(services, "worklist queries")
	}
	if w.GetMpps() {
		services = append(services, "MPPS")
	}
	callers := make([]string, 0, len(w.GetCallers()))
	for _, c := range w.GetCallers() {
		v := output.QRCallerText(c.GetRule())
		switch {
		case len(c.GetStations()) > 0:
			v += " sees " + strings.Join(c.GetStations(), ", ")
		case c.GetRule().GetCallingAeTitle() != "":
			v += " sees " + c.GetRule().GetCallingAeTitle()
		}
		callers = append(callers, v)
	}
	callerList := "nobody"
	if len(callers) > 0 {
		callerList = strings.Join(callers, "; ")
	}
	pairs := []output.Pair{{Label: "Worklist", Value: strings.Join(services, " and ")}, {Label: "Worklist callers", Value: callerList}}
	if w.GetRequireTls() {
		pairs = append(pairs, output.Pair{Label: "Worklist over", Value: "TLS only"})
	}
	return pairs
}
