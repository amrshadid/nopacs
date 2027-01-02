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

// qrFlags are the flags of a DIMSE receiver's Query/Retrieve block
// (receiver.proto, QueryRetrieve). The block is set whole: any of them
// gives the whole block, the ones left out off or empty, and --no-qr
// removes it.
type qrFlags struct {
	find, move, get          bool
	patientRoot, studyRoot   bool
	callers, destinations    []string
	allowIdentified, removed bool
	requireTLS, moveAsCalled bool
	transcode                string
}

// qrFlagNames are the flags that give the block.
var qrFlagNames = []string{"qr-find", "qr-move", "qr-get", "qr-patient-root", "qr-study-root", "qr-caller", "qr-destination", "qr-allow-identified",
	"qr-require-tls", "qr-transcode", "qr-move-as-called"}

// add registers the flags; --no-qr on set only.
func (f *qrFlags) add(cmd *cobra.Command, forSet bool) {
	fl := cmd.Flags()
	fl.BoolVar(&f.find, "qr-find", false, "answer C-FIND for the callers --qr-caller lists; any --qr-* flag sets the whole Query/Retrieve block, the flags left out off")
	fl.BoolVar(&f.move, "qr-move", false, "answer C-MOVE, to the senders --qr-destination lists")
	fl.BoolVar(&f.get, "qr-get", false, "answer C-GET, sent back on the caller's association as archived, decoded for a caller that does not take the stored syntax")
	fl.BoolVar(&f.patientRoot, "qr-patient-root", false, "answer the Patient Root model (default, with neither model flag: both)")
	fl.BoolVar(&f.studyRoot, "qr-study-root", false, "answer the Study Root model (default, with neither model flag: both)")
	fl.StringArrayVar(&f.callers, "qr-caller", nil, "admit to query and retrieve the caller written TITLE@CIDR or @CIDR, such as VIEWER@10.20.0.0/24, or by client certificate, "+
		"adding +sha256:DIGEST (its SHA-256 in lowercase hexadecimal) with or without a range, such as VIEWER+sha256:3f2a...; an AE title alone is refused; repeat for more; none admits nobody. "+
		"Add +to:SENDER for each C-MOVE destination this caller may name, of those --qr-destination lists (+to: with no name: none; without it: all), and +max:N for how many associations it holds open at once "+
		"(default the receiver's limit), such as VIEWER@10.20.0.0/24+to:viewer+max:2; the first rule that matches a caller decides, whole")
	fl.BoolVar(&f.requireTLS, "qr-require-tls", false, "refuse Query/Retrieve to a caller on plain TCP; needs the receiver's TLS")
	fl.StringArrayVar(&f.destinations, "qr-destination", nil, "the name of one of the tenant's DIMSE senders a C-MOVE may send to, found by its called AE title; repeat for more")
	fl.BoolVar(&f.moveAsCalled, "qr-move-as-called", false, "call a C-MOVE's destination under the AE title the caller called, this receiver's, not the sender's calling AE title")
	fl.BoolVar(&f.allowIdentified, "qr-allow-identified", false, "answer and send what the tenant archived as received too; without it such data is left out of every answer")
	fl.StringVar(&f.transcode, "qr-transcode", "", "whether a C-MOVE or C-GET converts an instance without loss for a destination or caller that does not take its stored syntax (lossless, the default) or sends stored bytes only, an instance of another syntax failing with syntax_not_accepted (never)")
	_ = cmd.RegisterFlagCompletionFunc("qr-transcode", cobra.FixedCompletions([]string{"lossless", "never"}, cobra.ShellCompDirectiveNoFileComp))
	if forSet {
		fl.BoolVar(&f.removed, "no-qr", false, "remove the Query/Retrieve block: the receiver answers no query or retrieve")
		for _, n := range qrFlagNames {
			cmd.MarkFlagsMutuallyExclusive("no-qr", n)
		}
	}
}

// given reports whether a flag spoke of the block.
func (f *qrFlags) given(cmd *cobra.Command) bool {
	fl := cmd.Flags()
	if fl.Lookup("no-qr") != nil && fl.Changed("no-qr") {
		return true
	}
	for _, n := range qrFlagNames {
		if fl.Changed(n) {
			return true
		}
	}
	return false
}

// block returns the block the flags give, nil for --no-qr, and false when
// no flag spoke of it.
func (f *qrFlags) block(cmd *cobra.Command) (*v1.QueryRetrieve, bool, error) {
	if !f.given(cmd) {
		return nil, false, nil
	}
	if f.removed {
		return nil, true, nil
	}
	q := &v1.QueryRetrieve{Find: f.find, Move: f.move, Get: f.get, PatientRoot: f.patientRoot, StudyRoot: f.studyRoot,
		Destinations: nonEmpty(f.destinations), AllowIdentified: f.allowIdentified, RequireTls: f.requireTLS, MoveAsCalled: f.moveAsCalled}
	switch f.transcode {
	case "", "lossless":
	case "never":
		q.Transcode = v1.Transcode_TRANSCODE_NEVER
	default:
		return nil, true, fault.New(fault.Invalid, fmt.Sprintf("--qr-transcode %q is not a mode; use lossless or never", output.Clean(f.transcode)))
	}
	if !q.Find && !q.Move && !q.Get {
		return nil, true, fault.New(fault.Invalid, "a Query/Retrieve block answers at least one of --qr-find, --qr-move and --qr-get; --no-qr removes it")
	}
	if !q.PatientRoot && !q.StudyRoot {
		q.PatientRoot, q.StudyRoot = true, true
	}
	for _, c := range f.callers {
		rule, err := output.ParseQRRule(c)
		if err != nil {
			return nil, true, fault.New(fault.Invalid, fmt.Sprintf("--qr-caller %q %v", output.Clean(c), err))
		}
		q.Callers = append(q.Callers, rule)
	}
	return q, true, nil
}

// qrDetails returns a receiver's Query/Retrieve block as labeled values;
// none for a receiver without one, which answers no query.
func qrDetails(q *v1.QueryRetrieve) []output.Pair {
	if q == nil {
		return nil
	}
	var services, models []string
	for _, s := range []struct {
		on   bool
		name string
	}{{q.GetFind(), "C-FIND"}, {q.GetMove(), "C-MOVE"}, {q.GetGet(), "C-GET"}} {
		if s.on {
			services = append(services, s.name)
		}
	}
	if q.GetPatientRoot() {
		models = append(models, "patient root")
	}
	if q.GetStudyRoot() {
		models = append(models, "study root")
	}
	callers := make([]string, 0, len(q.GetCallers()))
	for _, c := range q.GetCallers() {
		callers = append(callers, output.QRCallerText(c))
	}
	callerList := "nobody"
	if len(callers) > 0 {
		callerList = strings.Join(callers, ", ")
	}
	pairs := []output.Pair{
		{Label: "Query/Retrieve", Value: strings.Join(services, ", ") + " (" + strings.Join(models, ", ") + ")"},
		{Label: "Q/R callers", Value: callerList},
		{Label: "Q/R destinations", Value: output.Dash(strings.Join(q.GetDestinations(), ", "))},
	}
	if q.GetRequireTls() {
		pairs = append(pairs, output.Pair{Label: "Q/R over", Value: "TLS only"})
	}
	if q.GetMoveAsCalled() {
		pairs = append(pairs, output.Pair{Label: "Q/R C-MOVE calls as", Value: "the title the caller called"})
	}
	if q.GetTranscode() == v1.Transcode_TRANSCODE_NEVER {
		pairs = append(pairs, output.Pair{Label: "Q/R transcoding", Value: "never (stored bytes only)"})
	}
	if q.GetAllowIdentified() {
		pairs = append(pairs, output.Pair{Label: "Q/R as received", Value: "answered (allow_identified)"})
	}
	return pairs
}
