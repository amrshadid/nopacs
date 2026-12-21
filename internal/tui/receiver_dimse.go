// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is a DICOM receiver's Modality Worklist and MPPS services (PS3.4
// Annexes K and F) and its Storage Commitment Push Model (Annex J) on its
// screen and in its edit form, beside the Query/Retrieve block: the blocks
// they answer by, each changed whole as the server takes it (receiver.proto,
// ModalityWorklist and StorageCommitment; the paths dimse.worklist and
// dimse.commitment), and the commitment events of the receiver seen while
// its screen is open. Neither block is ever offered to a masked key, which
// the server refuses one: who may read a patient's order, and where a report
// is sent, are a person's choice.

// The labels of the edit form's worklist and commitment fields.
const (
	lblWLAnswers  = "Worklist answers"
	lblWLCallers  = "Worklist callers"
	lblWLOver     = "Worklist over"
	lblCMOn       = "Commitment"
	lblCMCallers  = "Commit callers"
	lblCMDest     = "Commit reports to"
	lblCMWait     = "Commit wait"
	lblCMWhen     = "Commit when"
	lblCMOver     = "Commit over"
	maxCommitWait = 60 * time.Second
)

// The words of the worklist and commitment choices.
var (
	wlServiceWords = []string{"worklist queries", "MPPS"}
	cmOnWords      = []string{"off", "on"}
	cmWhenWords    = []string{"archived", "archived and on every replica"}
)

// wlCallerText writes a worklist caller as the form reads it back: the rule
// as a Query/Retrieve caller is written, then =STATION,STATION when it names
// its stations.
func wlCallerText(c *v1.WorklistCaller) string {
	t := output.QRCallerText(c.GetRule())
	if len(c.GetStations()) > 0 {
		t += "=" + strings.Join(c.GetStations(), ",")
	}
	return t
}

// wlCallerWords says who a worklist caller is and whose steps it sees.
func wlCallerWords(c *v1.WorklistCaller) string {
	who := qrCallerWords(c.GetRule())
	switch {
	case len(c.GetStations()) > 0:
		return who + "; sees " + strings.Join(c.GetStations(), ", ")
	case c.GetRule().GetCallingAeTitle() != "":
		return who + "; sees " + c.GetRule().GetCallingAeTitle()
	}
	return who + "; sees no station: name its stations"
}

// wlServices are the services a worklist block answers, in words.
func wlServices(w *v1.ModalityWorklist) []string {
	var out []string
	for i, on := range []bool{w.GetFind(), w.GetMpps()} {
		if on {
			out = append(out, wlServiceWords[i])
		}
	}
	return out
}

// wlPanel is the panel of a DICOM receiver's worklist block, or says it has
// none.
func wlPanel(c *ctx, dm *v1.DimseReceiver, adds string) panelSpec {
	w := dm.GetWorklist()
	if w == nil {
		p := rowsPanel(c, "Worklist and MPPS", []pair{{"Answers", "none: no worklist query or MPPS is negotiated" + adds}})
		p.wide = true
		return p
	}
	callers := make([]string, 0, len(w.GetCallers()))
	for _, cl := range w.GetCallers() {
		callers = append(callers, wlCallerWords(cl))
	}
	over := "plain TCP or TLS"
	if w.GetRequireTls() {
		over = "TLS only: a caller on plain TCP is refused"
	}
	p := rowsPanel(c, "Worklist and MPPS", []pair{{"Answers", strings.Join(wlServices(w), " and ")}, {"Over", over}}, func(inner int) []string {
		if len(callers) == 0 {
			return dotted(c, toneBad, "nobody may ask: no caller is listed", inner)
		}
		return listRows(c, num(int64(len(callers)))+" worklist caller(s)", callers, "")(inner)
	})
	p.wide = true
	return p
}

// wlFields are the edit form's fields of a worklist block, filled from the
// block held.
func wlFields(w *v1.ModalityWorklist) []formField {
	callers := make([]string, 0, len(w.GetCallers()))
	for _, cl := range w.GetCallers() {
		callers = append(callers, wlCallerText(cl))
	}
	over := 0
	if w.GetRequireTls() {
		over = 1
	}
	return []formField{
		multiOf(lblWLAnswers, "space marks what the receiver answers modalities; none marked removes the worklist block", wlServiceWords, nil, wlServices(w)),
		filled(lblWLCallers, "separated by ';': TITLE@CIDR=ST1,ST2 (the stations whose steps it sees; * for every one), @CIDR=ST1 or TITLE+sha256:DIGEST; none: nobody",
			strings.Join(callers, ";")),
		{label: lblWLOver, choices: qrOverWords, sel: over, hint: "TLS only needs the receiver's TLS"},
	}
}

// wlLabels are the labels of the fields wlChange reads.
var wlLabels = []string{lblWLAnswers, lblWLCallers, lblWLOver}

// wlChange reads the worklist block the form describes when one of its
// fields changed, and says whether it differs from the block held. No
// service marked is no block. A caller that names neither a range nor a
// certificate is refused here, in the command line's words.
func wlChange(f formScreen, changed func(string) bool, held *v1.ModalityWorklist) (*v1.ModalityWorklist, bool, error) {
	touched := false
	for _, l := range wlLabels {
		touched = touched || changed(l)
	}
	if !touched {
		return nil, false, nil
	}
	services := f.valueOf(lblWLAnswers)
	if services == "" {
		return nil, held != nil, nil
	}
	has := func(word string) bool { return strings.Contains(","+services+",", ","+word+",") }
	w := &v1.ModalityWorklist{Find: has(wlServiceWords[0]), Mpps: has(wlServiceWords[1]), RequireTls: f.valueOf(lblWLOver) == qrOverWords[1]}
	for _, text := range strings.Split(f.valueOf(lblWLCallers), ";") {
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		who, stations, _ := strings.Cut(text, "=")
		rule, ok := output.ParseQRCaller(who)
		if !ok {
			return nil, false, fault.New(fault.Invalid, clean(text)+": a worklist caller names neither a range nor a certificate; write TITLE@CIDR, @CIDR or TITLE+sha256:DIGEST, then =STATIONS: an AE title alone may be sent by any program")
		}
		w.Callers = append(w.Callers, &v1.WorklistCaller{Rule: rule, Stations: commaList(stations)})
	}
	return w, !proto.Equal(w, held), nil
}

// commitPanel is the panel of a DICOM receiver's storage commitment block, or
// says it has none.
func commitPanel(c *ctx, dm *v1.DimseReceiver, adds string) panelSpec {
	s := dm.GetCommitment()
	if s == nil {
		p := rowsPanel(c, "Storage commitment", []pair{{"Answers", "none: no commitment request is negotiated" + adds}})
		p.wide = true
		return p
	}
	callers := make([]string, 0, len(s.GetCallers()))
	for _, r := range s.GetCallers() {
		callers = append(callers, qrCallerWords(r))
	}
	var reports []string
	if w := s.GetWait().AsDuration(); w > 0 {
		reports = append(reports, "on the association when decided within "+spanWords(w))
	}
	if len(s.GetDestinations()) > 0 {
		reports = append(reports, "else to the sender of the requestor's AE title among "+strings.Join(s.GetDestinations(), ", "))
	}
	when := cmWhenWords[0] + ": its file read back against its SHA-256"
	if s.GetProtected() {
		when = cmWhenWords[1]
	}
	over := "plain TCP or TLS"
	if s.GetRequireTls() {
		over = "TLS only: a caller on plain TCP is refused"
	}
	p := rowsPanel(c, "Storage commitment", []pair{{"Committed once", when}, {"Reports", strings.Join(reports, "; ")}, {"Over", over}}, func(inner int) []string {
		if len(callers) == 0 {
			return dotted(c, toneBad, "nobody may ask: no caller is listed", inner)
		}
		return listRows(c, num(int64(len(callers)))+" commitment caller(s)", callers, "")(inner)
	})
	p.wide = true
	return p
}

// commitFields are the edit form's fields of a storage commitment block,
// filled from the block held; the destinations are the tenant's DIMSE
// senders, each shown with the called AE title a report is matched by.
func commitFields(set choiceSet, s *v1.StorageCommitment) []formField {
	on, protected, over := 0, 0, 0
	if s != nil {
		on = 1
	}
	if s.GetProtected() {
		protected = 1
	}
	if s.GetRequireTls() {
		over = 1
	}
	callers := make([]string, 0, len(s.GetCallers()))
	for _, r := range s.GetCallers() {
		callers = append(callers, output.QRCallerText(r))
	}
	wait := ""
	if w := s.GetWait().AsDuration(); w > 0 {
		wait = strconv.Itoa(int(w/time.Second)) + "s"
	}
	fields := []formField{
		{label: lblCMOn, choices: cmOnWords, sel: on, hint: "off removes the storage commitment block"},
		filled(lblCMCallers, "who may ask, separated by commas: TITLE@CIDR, @CIDR or TITLE+sha256:DIGEST; none: nobody", strings.Join(callers, ",")),
	}
	if len(set.dimseSenders) == 0 && len(s.GetDestinations()) == 0 {
		fields = append(fields, emptyChoice(lblCMDest, "the tenant has no DICOM sender a report could go to: add one (choose nodes on the tenant), or answer on the association only"))
	} else {
		labels := map[string]string{}
		for _, n := range set.dimseSenders {
			labels[n] = n + " (AE " + orWords(set.senderAETs[n], "none") + ")"
		}
		fields = append(fields, multiOf(lblCMDest, "space marks the DICOM senders a report may go to: the one whose called AE title is the requestor's", set.dimseSenders, labels, s.GetDestinations()))
	}
	return append(fields,
		withKind(kindDurationOrZero, filled(lblCMWait, "how long to hold a request to answer on its association, 0s to 60s; 0s or empty: never", wait)),
		formField{label: lblCMWhen, choices: cmWhenWords, sel: protected},
		formField{label: lblCMOver, choices: qrOverWords, sel: over, hint: "TLS only needs the receiver's TLS"},
	)
}

// cmLabels are the labels of the fields commitChange reads.
var cmLabels = []string{lblCMOn, lblCMCallers, lblCMDest, lblCMWait, lblCMWhen, lblCMOver}

// commitWait reads the wait field: a length of time from 0s to 60 seconds,
// written as every other length of time is (settings.ParseDurationOrZero).
func commitWait(text string) (time.Duration, error) {
	if text == "" {
		return 0, nil
	}
	d, err := settings.ParseDurationOrZero(text)
	if err != nil || d > maxCommitWait {
		return 0, fault.New(fault.Invalid, "the commitment wait is whole seconds from 0s to 60s, such as 10s")
	}
	return d, nil
}

// commitChange reads the storage commitment block the form describes when one
// of its fields changed, and says whether it differs from the block held. Off
// is no block. A block with neither a wait nor a destination, and a caller of
// an AE title alone, are refused here in the command line's words.
func commitChange(f formScreen, changed func(string) bool, held *v1.StorageCommitment) (*v1.StorageCommitment, bool, error) {
	touched := false
	for _, l := range cmLabels {
		touched = touched || changed(l)
	}
	if !touched {
		return nil, false, nil
	}
	if f.valueOf(lblCMOn) != cmOnWords[1] {
		return nil, held != nil, nil
	}
	wait, err := commitWait(f.valueOf(lblCMWait))
	if err != nil {
		return nil, false, err
	}
	s := &v1.StorageCommitment{Destinations: commaList(f.valueOf(lblCMDest)), RequireTls: f.valueOf(lblCMOver) == qrOverWords[1],
		Protected: f.valueOf(lblCMWhen) == cmWhenWords[1]}
	if wait > 0 {
		s.Wait = durationpb.New(wait)
	}
	if wait == 0 && len(s.Destinations) == 0 {
		return nil, false, fault.New(fault.Invalid, "a storage commitment block answers on the association (a wait) or to a listed sender (a destination), or both; off removes it")
	}
	for _, text := range commaList(f.valueOf(lblCMCallers)) {
		rule, ok := output.ParseQRCaller(text)
		if !ok {
			return nil, false, fault.New(fault.Invalid, clean(text)+": a commitment caller names neither a range nor a certificate; write TITLE@CIDR, @CIDR or TITLE+sha256:DIGEST: an AE title alone may be sent by any program")
		}
		s.Callers = append(s.Callers, rule)
	}
	return s, !proto.Equal(s, held), nil
}

// unreachableCallers are the commitment callers of a block whose AE title is
// no destination's called AE title while the block never answers on the
// association: a report to them could go nowhere. A caller of no AE title is
// left out, since any title may come from its range.
func unreachableCallers(s *v1.StorageCommitment, aets map[string]string) []string {
	if s == nil || s.GetWait().AsDuration() > 0 {
		return nil
	}
	reach := map[string]bool{}
	for _, d := range s.GetDestinations() {
		reach[aets[d]] = true
	}
	var out []string
	for _, r := range s.GetCallers() {
		if t := r.GetCallingAeTitle(); t != "" && !reach[t] {
			out = append(out, t)
		}
	}
	return out
}

// commitWarning is the warning a block whose callers' reports could go
// nowhere earns before it is saved, empty when every caller is reachable.
func commitWarning(s *v1.StorageCommitment, aets map[string]string) string {
	lost := unreachableCallers(s, aets)
	if len(lost) == 0 {
		return ""
	}
	return "warning: the wait is 0 and no destination's called AE title is " + strings.Join(lost, ", ") +
		", so a report to it could go nowhere; enter again saves it as it is, or add a destination or a wait"
}

// The labels and words of the edit form's choices of what a DICOM receiver
// takes beyond the SOP classes and transfer syntaxes the server knows (a
// vendor's private class or syntax, a later edition's class): refused at
// negotiation by default (PS3.8 9.3.3.2), taken as sent when a person says
// so.
const (
	lblUnknownClasses  = "Unknown classes"
	lblUnknownSyntaxes = "Unknown syntaxes"
)

// unknownWords are the two choices of each, refusing first.
var unknownWords = []string{"refuse (the default)", "take, kept as sent"}

// unknownFields are the edit form's two choices, set from what the receiver
// holds.
func unknownFields(dm *v1.DimseReceiver) []formField {
	sel := func(on bool) int {
		if on {
			return 1
		}
		return 0
	}
	return []formField{
		{label: lblUnknownClasses, choices: unknownWords, sel: sel(dm.GetAcceptUnknownClasses()),
			hint: "a SOP class the server does not know, such as a vendor's private one; a store on its context only"},
		{label: lblUnknownSyntaxes, choices: unknownWords, sel: sel(dm.GetAcceptUnknownSyntaxes()),
			hint: "a transfer syntax the server does not know; such a file is never de-identified, and a receiver that de-identifies holds one it cannot read"},
	}
}

// unknownChange sets on dm the choices the form changed, with their paths.
func unknownChange(f formScreen, changed func(string) bool, dm *v1.DimseReceiver, paths []string) []string {
	if changed(lblUnknownClasses) {
		dm.AcceptUnknownClasses, paths = f.valueOf(lblUnknownClasses) == unknownWords[1], append(paths, "dimse.accept_unknown_classes")
	}
	if changed(lblUnknownSyntaxes) {
		dm.AcceptUnknownSyntaxes, paths = f.valueOf(lblUnknownSyntaxes) == unknownWords[1], append(paths, "dimse.accept_unknown_syntaxes")
	}
	return paths
}

// unknownPairs are the lines of a receiver's limits that say what it takes
// beyond what the server knows; none when it takes neither.
func unknownPairs(dm *v1.DimseReceiver) []pair {
	var out []pair
	if dm.GetAcceptUnknownClasses() {
		out = append(out, pair{lblUnknownClasses, "taken, kept as sent"})
	}
	if dm.GetAcceptUnknownSyntaxes() {
		out = append(out, pair{lblUnknownSyntaxes, "taken, kept as sent and never de-identified"})
	}
	return out
}

// maxRecent is how many commitment events a receiver's screen keeps.
const maxRecent = 6

// recentEvents are the latest commitment events of one receiver seen since
// its screen opened, newest first. The screen shares it with its copies; only
// the program's one update loop writes it.
type recentEvents struct {
	lines []recentLine
}

// recentLine is one event seen: when, its type's word and its line.
type recentLine struct {
	when       time.Time
	kind, text string
}

// add keeps an event's line, the oldest dropped past maxRecent.
func (r *recentEvents) add(e *v1.Event, when time.Time) {
	kind := eventWord(e.GetType())
	if a := e.GetCommitmentAnswered(); a != nil && a.GetOutcome() == v1.CommitmentOutcome_COMMITMENT_OUTCOME_UNDELIVERED {
		kind = "commitment-undelivered"
	}
	r.lines = append([]recentLine{{when: when, kind: kind, text: output.CommitmentEventLine(e)}}, r.lines...)
	if len(r.lines) > maxRecent {
		r.lines = r.lines[:maxRecent]
	}
}

// recentPanel lists the commitment events seen, newest first.
func recentPanel(c *ctx, r *recentEvents) panelSpec {
	if r == nil || len(r.lines) == 0 {
		return rowsPanel(c, "Commitment events seen", []pair{{"Seen", "none since this screen opened; every request and report is in the tenant's audit log"}})
	}
	p := rowsPanel(c, "Commitment events seen", nil, func(inner int) []string {
		var out []string
		for _, l := range r.lines {
			out = append(out, c.st.bold(trunc(l.kind+" · "+relTime(l.when, c.now()), inner)))
			out = append(out, hangLines("  ", clean(l.text), inner)...)
		}
		return out
	})
	p.wide = true
	return p
}

// commitmentReceiver names the receiver a commitment event is of, "" for
// another event.
func commitmentReceiver(e *v1.Event) string {
	switch p := e.GetPayload().(type) {
	case *v1.Event_CommitmentRequested:
		return p.CommitmentRequested.GetReceiver()
	case *v1.Event_CommitmentAnswered:
		return p.CommitmentAnswered.GetReceiver()
	case *v1.Event_CommitmentRefused:
		return p.CommitmentRefused.GetReceiver()
	}
	return ""
}
