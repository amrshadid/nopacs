// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"net/netip"
	"slices"
)

// WorklistAllStations is the station a worklist caller rule writes to see
// the steps of every scheduled station.
const WorklistAllStations = "*"

// MaxWorklistStations is the most stations one worklist caller rule names.
const MaxWorklistStations = 64

// Worklist is the Modality Worklist (PS3.4 Annex K) and Modality Performed
// Procedure Step (PS3.4 Annex F) services a DIMSE receiver answers as SCP:
// a modality asks for its scheduled procedure steps by C-FIND and reports
// what it performed by N-CREATE and N-SET. It is a service of the
// receiver's own AE title and port, closed as its Query/Retrieve block is:
// a worklist answer is patients' names and identifiers as the order holds
// them, so a caller admitted to store is not thereby admitted to ask, and
// its own Callers list, empty, admits nobody.
type Worklist struct {
	// Find answers Modality Worklist C-FIND; MPPS answers N-CREATE and
	// N-SET of the Modality Performed Procedure Step SOP Class. At least one
	// is on: a receiver that answers neither has no block.
	Find, MPPS bool
	// Callers are the callers admitted, by the rules of a Query/Retrieve
	// block's callers (an address range or a client certificate, never an
	// AE title alone), each with the stations whose steps it may see.
	Callers []WorklistCaller
	// RequireTLS refuses both services on plain TCP; it needs the
	// receiver's TLS.
	RequireTLS bool
}

// WorklistCaller is one caller rule of a worklist block: who is admitted,
// as a Query/Retrieve caller rule says, and the Scheduled Station AE Titles
// (0040,0001) whose steps a caller it admits is answered.
type WorklistCaller struct {
	// Rule names the caller.
	Rule CallerRule
	// Stations are the scheduled stations whose steps the caller sees:
	// WorklistAllStations for every station (and the steps that name
	// none); empty for the rule's own calling AE title alone. A rule that
	// names no AE title names its stations. At most MaxWorklistStations.
	Stations []string
}

// FieldDIMSEWorklist is the receiver field that sets a DIMSE receiver's
// worklist block whole; absent in the change removes it.
const FieldDIMSEWorklist ReceiverField = "dimse.worklist"

// WorklistStations is what a worklist block lets one caller see: every
// station, or the stations listed.
type WorklistStations struct {
	// All says every station, and the steps that name none.
	All bool
	// Names are the stations, each once, when All is false.
	Names []string
}

// Sees reports whether a step scheduled on stations is answered to a
// caller that sees s: one of its stations is listed, or s sees every
// station. A step that names no station is answered only to a caller that
// sees every one.
func (s WorklistStations) Sees(stations []string) bool {
	if s.All {
		return true
	}
	for _, st := range stations {
		if slices.Contains(s.Names, st) {
			return true
		}
	}
	return false
}

// Admits returns the stations a caller that gives the Calling AE Title
// aeTitle from addr presenting the verified certificate whose SHA-256 is
// cert (empty for none) may see, and whether any rule admits it, by the
// rules of a Query/Retrieve block's callers. A caller several rules admit
// sees the stations of each.
func (w *Worklist) Admits(aeTitle string, addr netip.Addr, cert string) (WorklistStations, bool) {
	var out WorklistStations
	if w == nil {
		return out, false
	}
	admitted := false
	for _, c := range w.Callers {
		if !(&QueryRetrieve{Callers: QRCallers([]CallerRule{c.Rule})}).Admits(aeTitle, addr, cert) {
			continue
		}
		admitted = true
		stations := c.Stations
		if len(stations) == 0 {
			stations = []string{c.Rule.CallingAETitle}
		}
		for _, s := range stations {
			if s == WorklistAllStations {
				out.All = true
			} else if !slices.Contains(out.Names, s) {
				out.Names = append(out.Names, s)
			}
		}
	}
	if out.All {
		out.Names = nil
	}
	return out, admitted
}

// Clone returns a copy of w that shares nothing with it; nil for nil.
func (w *Worklist) Clone() *Worklist {
	if w == nil {
		return nil
	}
	o := *w
	o.Callers = make([]WorklistCaller, len(w.Callers))
	for i, c := range w.Callers {
		o.Callers[i] = WorklistCaller{Rule: c.Rule, Stations: slices.Clone(c.Stations)}
	}
	if w.Callers == nil {
		o.Callers = nil
	}
	return &o
}

// Equal reports whether w and o are the same block, nil for none.
func (w *Worklist) Equal(o *Worklist) bool {
	if w == nil || o == nil {
		return w == o
	}
	return w.Find == o.Find && w.MPPS == o.MPPS && w.RequireTLS == o.RequireTLS &&
		slices.EqualFunc(w.Callers, o.Callers, func(a, b WorklistCaller) bool {
			return a.Rule == b.Rule && slices.Equal(a.Stations, b.Stations)
		})
}

// Rules returns the block's caller rules alone.
func (w *Worklist) Rules() []CallerRule {
	if w == nil {
		return nil
	}
	out := make([]CallerRule, len(w.Callers))
	for i, c := range w.Callers {
		out[i] = c.Rule
	}
	return out
}

// validate returns an Invalid error unless w is a block a receiver can
// keep.
func (w *Worklist) validate() error {
	if !w.Find && !w.MPPS {
		return invalid("a worklist block turns on find, mpps, or both; a receiver that answers neither has no block")
	}
	// The callers follow the Query/Retrieve block's rules: a worklist
	// answer holds patients' names and identifiers as ordered, which an AE
	// title anyone may send must not open.
	if err := (&QueryRetrieve{Find: true, StudyRoot: true, Callers: QRCallers(w.Rules())}).validate(); err != nil {
		return err
	}
	for _, c := range w.Callers {
		if c.Rule.CallingAETitle == "" && len(c.Stations) == 0 {
			return invalid("a worklist caller that names no AE title names the stations whose steps it sees, or * for every station")
		}
		if len(c.Stations) > MaxWorklistStations {
			return invalid("a worklist caller names at most 64 stations")
		}
		for i, s := range c.Stations {
			if s != WorklistAllStations {
				if err := ValidateAETitle(s); err != nil {
					return err
				}
			}
			if slices.Contains(c.Stations[:i], s) {
				return invalid("a worklist caller names each station once")
			}
		}
	}
	return nil
}

// validateOn returns an Invalid error unless the block can be kept on a
// receiver of the TLS tls, by the rules of a Query/Retrieve block.
func (w *Worklist) validateOn(tls *ReceiverTLS) error {
	if w.RequireTLS && tls == nil {
		return invalid("a worklist block that requires TLS is on a receiver with TLS")
	}
	for _, c := range w.Callers {
		if c.Rule.CertificateSHA256 != "" && (tls == nil || tls.ClientCAFile == "") {
			return invalid("a worklist caller named by certificate needs the receiver's TLS with a client CA file, against which its certificate is verified")
		}
	}
	return nil
}
