// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is a DICOM receiver's Query/Retrieve service (PS3.4 Annex C) on
// its screen and in its edit form: the block it answers by (who may query,
// what, where a C-MOVE may send), the refusals of callers it turned away,
// followed from the tenant's events while the screen is open, and the fields
// that change the block whole, as the server takes it (receiver.proto,
// QueryRetrieve; the path dimse.query_retrieve).

// The labels of the edit form's Query/Retrieve fields.
const (
	lblQRAnswers = "Q/R answers"
	lblQRModels  = "Q/R models"
	lblQRCallers = "Q/R callers"
	lblQRDest    = "Q/R destinations"
	lblQROver    = "Q/R over"
	lblQRIdent   = "Q/R as received"
	lblQRTrans   = "Q/R transcoding"
	lblQRCallAs  = "Q/R C-MOVE calls as"
)

// The words of the Query/Retrieve choices.
var (
	qrServiceWords = []string{"C-FIND", "C-MOVE", "C-GET"}
	qrModelWords   = []string{"patient root", "study root"}
	qrOverWords    = []string{"plain TCP or TLS", "TLS only"}
	qrCallAsWords  = []string{"the sender's calling AE title", "the title the caller called"}
	qrIdentWords   = []string{"left out of every answer", "answered and sent too"}
)

// qrPanel is the panel of a DICOM receiver's Query/Retrieve block, or says
// it has none.
func qrPanel(c *ctx, dm *v1.DimseReceiver, adds string) panelSpec {
	q := dm.GetQueryRetrieve()
	if q == nil {
		// Wide, as with a block: the panels before it keep their pairing.
		p := rowsPanel(c, "Query/Retrieve", []pair{{"Answers", "none: no query or retrieve is negotiated" + adds}})
		p.wide = true
		return p
	}
	callers := make([]string, 0, len(q.GetCallers()))
	for _, r := range q.GetCallers() {
		callers = append(callers, qrCallerWords(r))
	}
	over := "plain TCP or TLS"
	if q.GetRequireTls() {
		over = "TLS only: a caller on plain TCP is refused"
	}
	ident := "left out of every answer and every retrieve"
	if q.GetAllowIdentified() {
		ident = "answered and sent too (allow identified)"
	}
	callAs := qrCallAsWords[0]
	if q.GetMoveAsCalled() {
		callAs = qrCallAsWords[1]
	}
	ps := []pair{
		{"Answers", strings.Join(qrServices(q), ", ")},
		{"Models", strings.Join(qrModels(q), ", ")},
		{"C-MOVE to", orWords(strings.Join(q.GetDestinations(), ", "), "no sender: a C-MOVE is answered A801")},
		{"C-MOVE calls as", callAs},
		{"Over", over},
		{"Transcoding", transcodeWords(q.GetTranscode())},
		{"As received", ident},
	}
	p := rowsPanel(c, "Query/Retrieve", ps, func(inner int) []string {
		if len(callers) == 0 {
			return dotted(c, toneBad, "nobody may query: no caller is listed", inner)
		}
		return listRows(c, num(int64(len(callers)))+" Q/R caller rule(s)", callers, "")(inner)
	})
	p.wide = true
	return p
}

// qrServices are the services a block answers, in words.
func qrServices(q *v1.QueryRetrieve) []string {
	var out []string
	for i, on := range []bool{q.GetFind(), q.GetMove(), q.GetGet()} {
		if on {
			out = append(out, qrServiceWords[i])
		}
	}
	return out
}

// qrModels are the information models a block answers, in words.
func qrModels(q *v1.QueryRetrieve) []string {
	var out []string
	for i, on := range []bool{q.GetPatientRoot(), q.GetStudyRoot()} {
		if on {
			out = append(out, qrModelWords[i])
		}
	}
	return out
}

// qrCallerWords says who a Query/Retrieve caller rule admits: its AE title,
// its address range and the certificate it must present, whichever it names,
// and what it has of its own: where it may move to, and how many associations
// it holds.
func qrCallerWords(r *v1.CallerRule) string {
	who := "any AE title"
	if t := r.GetCallingAeTitle(); t != "" {
		who = "AE " + t
	}
	if a := r.GetAddressRange(); a != "" {
		who += " from " + a
	} else {
		who += " from any address"
	}
	if d := r.GetCertificateSha256(); d != "" {
		who += " with certificate sha256:" + d
	}
	if d := r.GetMoveDestinations(); d != nil {
		who += "; C-MOVE to " + orWords(strings.Join(d.GetSenders(), ", "), "no sender") + " only"
	}
	if r.MaxAssociations != nil {
		who += "; at most " + plural(int(r.GetMaxAssociations()), "association") + " at once"
	}
	return who
}

// qrRefusals are the Query/Retrieve refusals of one receiver seen since its
// screen opened, by caller. The screen shares it with its copies; only the
// program's one update loop writes it.
type qrRefusals struct {
	by    map[string]*qrRefusalSeen
	total int64
}

// qrRefusalSeen is the last refusal of one caller and how many attempts the
// events stood for.
type qrRefusalSeen struct {
	last  *v1.QrRefused
	count int64
	when  time.Time
}

// add counts an event's refusals under its caller.
func (r *qrRefusals) add(ev *v1.QrRefused, when time.Time) {
	if r.by == nil {
		r.by = map[string]*qrRefusalSeen{}
	}
	k := qrCallerKey(ev.GetCaller())
	seen := r.by[k]
	if seen == nil {
		seen = &qrRefusalSeen{}
		r.by[k] = seen
	}
	n := max(ev.GetCount(), 1)
	seen.last, seen.count, seen.when = ev, seen.count+n, when
	r.total += n
}

// qrCallerKey names a caller by its calling AE title and address.
func qrCallerKey(c *v1.Caller) string {
	return orWords(c.GetCallingAeTitle(), "no AE title") + "@" + orWords(c.GetAddress(), "an unknown address")
}

// qrRefusalPanel lists the refusals seen, the caller refused most recently
// first.
func qrRefusalPanel(c *ctx, r *qrRefusals) panelSpec {
	if r == nil || len(r.by) == 0 {
		return rowsPanel(c, "Q/R refusals seen", []pair{{"Refused", "none since this screen opened; every refused attempt is also in the tenant's audit log"}})
	}
	keys := make([]string, 0, len(r.by))
	for k := range r.by {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := r.by[keys[i]], r.by[keys[j]]
		if !a.when.Equal(b.when) {
			return a.when.After(b.when)
		}
		return keys[i] < keys[j]
	})
	ps := []pair{{"Refused", num(r.total) + " attempt(s) of " + plural(len(keys), "caller") + " since this screen opened"}}
	for _, k := range keys {
		s := r.by[k]
		ps = append(ps, pair{k, num(s.count) + " attempt(s); last a " + qrOperationWord(s.last.GetOperation()) + ", " + qrRefusalWord(s.last.GetRefusal()) +
			", " + relTime(s.when, c.now())})
	}
	p := rowsPanel(c, "Q/R refusals seen", ps)
	p.wide = true
	return p
}

// qrRefusalWord says why a Query/Retrieve attempt was refused.
func qrRefusalWord(r v1.QrRefusal) string {
	switch r {
	case v1.QrRefusal_QR_REFUSAL_NOT_LISTED:
		return "not listed in the block (by address or certificate)"
	case v1.QrRefusal_QR_REFUSAL_TLS_REQUIRED:
		return "on plain TCP where the block requires TLS"
	case v1.QrRefusal_QR_REFUSAL_CALLER_ASSOCIATIONS:
		return "past its associations at once (its rule's own limit, or qr.caller-associations)"
	case v1.QrRefusal_QR_REFUSAL_CALLER_FINDS:
		return "past qr.caller-finds-per-minute"
	}
	return "for a reason this program does not know (" + r.String() + ")"
}

// qrOperationWord says what a refused caller asked for.
func qrOperationWord(o v1.QrOperation) string {
	switch o {
	case v1.QrOperation_QR_OPERATION_ASSOCIATE:
		return "association"
	case v1.QrOperation_QR_OPERATION_FIND:
		return "C-FIND"
	case v1.QrOperation_QR_OPERATION_MOVE:
		return "C-MOVE"
	case v1.QrOperation_QR_OPERATION_GET:
		return "C-GET"
	}
	return "request"
}

// qrRefusedMsg is the answer of a stream that saw an event a receiver's
// screen follows: its cursor, which the next stream starts after, and the
// event (a Query/Retrieve refusal or a storage commitment's event).
type qrRefusedMsg struct {
	cursor string
	ev     *v1.Event
}

// qrStreamEndedMsg says the stream of refusals ended without one, with the
// position it had read up to (a keep-alive's), which the next starts after.
type qrStreamEndedMsg struct{ cursor string }

// receiverEvents are the events a DICOM receiver's screen follows: the
// Query/Retrieve refusals and the storage commitments' requests, reports and
// refusals.
var receiverEvents = []v1.EventType{v1.EventType_EVENT_TYPE_QR_REFUSED, v1.EventType_EVENT_TYPE_COMMITMENT_REQUESTED,
	v1.EventType_EVENT_TYPE_COMMITMENT_ANSWERED, v1.EventType_EVENT_TYPE_COMMITMENT_REFUSED}

// followQRRefusals follows a tenant's Query/Retrieve refusals and commitment
// events after cursor (from now when empty) until one comes, in a call the
// screen does not wait for: leaving the screen stops it.
func followQRRefusals(c *ctx, owner int, tenant, cursor string) tea.Cmd {
	cl := c.client
	return c.follow(owner, func(ctx context.Context) tea.Msg {
		var seen *qrRefusedMsg
		at := cursor
		_ = cl.Watch(ctx, &v1.WatchRequest{Scope: tenantScope(tenant), Cursor: cursor, Types: receiverEvents},
			func(m *v1.WatchResponse) bool {
				if k := m.GetKeepAlive(); k != nil {
					if k.GetCursor() != "" {
						at = k.GetCursor()
					}
					return true
				}
				e := m.GetEvent()
				if e == nil {
					return true
				}
				seen = &qrRefusedMsg{cursor: e.GetCursor(), ev: e}
				return false
			})
		if seen != nil {
			return *seen
		}
		return qrStreamEndedMsg{cursor: at}
	})
}

// receiverScreen is a receiver's screen; a DICOM receiver's also follows the
// tenant's Query/Retrieve refusals and commitment events, and keeps those of
// this receiver.
type receiverScreen struct {
	detailScreen
	tenant, name string
	seen         *qrRefusals
	recent       *recentEvents
	beside       *receiversMsg
	cursor       string
	following    bool
}

// update keeps a refusal or a commitment event of this receiver and follows
// on, follows again after a wait when the stream ended, and reads who shares
// the port again with the receiver; the rest is the detail screen's.
func (s receiverScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case qrRefusedMsg:
		if msg.cursor != "" {
			s.cursor = msg.cursor
		}
		if q := msg.ev.GetQrRefused(); q != nil && q.GetReceiver() == s.name {
			s.seen.add(q, c.now())
		}
		if commitmentReceiver(msg.ev) == s.name && s.recent != nil {
			s.recent.add(msg.ev, c.now())
		}
		if c.holdsFeed(s.id, feedBurst) {
			// Paused, or slow and not its turn: what came is shown, and the
			// timer opens the next stream once it may.
			s.following = false
			return s, tickAfter(c, s.id, followAgainAfter)
		}
		return s, followQRRefusals(c, s.id, s.tenant, s.cursor)
	case qrStreamEndedMsg:
		s.following = false
		if msg.cursor != "" {
			s.cursor = msg.cursor
		}
		if c.refresh <= 0 {
			// Screens do not refresh themselves (Options.NoRefresh).
			return s, nil
		}
		return s, tickAfter(c, s.id, followAgainAfter)
	case receiversMsg:
		*s.beside = msg
		return s, nil
	case tickMsg:
		if s.following {
			return s, nil
		}
		if c.holdsFeed(s.id, feedBurst) {
			return s, tickAfter(c, s.id, followAgainAfter)
		}
		s.following = true
		return s, followQRRefusals(c, s.id, s.tenant, s.cursor)
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		if _, again := msg.(detailMsg); again {
			cmd = tea.Batch(cmd, readBeside(c, s.id, s.tenant))
		}
		return s, cmd
	}
	return next, cmd
}

// qrFields are the edit form's fields of a DICOM receiver's Query/Retrieve
// block, filled from the block held. They are never offered to a masked key,
// which the server refuses a block (who may read the archive and where a
// C-MOVE sends it are a person's choice); the choice of answering what was
// archived as received is offered only to who may make it, an admin of the
// installation who is not a masked key, as the server asks.
func qrFields(c *ctx, set choiceSet, q *v1.QueryRetrieve) []formField {
	if q.GetAllowIdentified() && !mayMark(c) {
		// A block that answers what was archived as received is changed
		// only by who may make that choice; any other caller sees it and
		// sends nothing of it.
		return []formField{{label: lblQRAnswers, hint: "read only: this block answers and sends what was archived as received (allow identified); " +
			"only an admin on the installation whose key is not masked changes it", empty: true}}
	}
	var services, models []string
	if q != nil {
		services, models = qrServices(q), qrModels(q)
	}
	callers := make([]string, 0, len(q.GetCallers()))
	for _, r := range q.GetCallers() {
		callers = append(callers, output.QRCallerText(r))
	}
	over := 0
	if q.GetRequireTls() {
		over = 1
	}
	callAs := 0
	if q.GetMoveAsCalled() {
		callAs = 1
	}
	fields := []formField{
		multiOf(lblQRAnswers, "space marks what the receiver answers; none marked removes the Query/Retrieve service", qrServiceWords, nil, services),
		multiOf(lblQRModels, "space marks the information models; none marked answers both", qrModelWords, nil, models),
		filled(lblQRCallers, "who may query and retrieve, separated by commas: TITLE@CIDR, @CIDR, or TITLE+sha256:DIGEST for a client certificate; an AE title alone is refused; none: nobody; "+
			"add +to:SENDER for each C-MOVE destination of its own (+to: alone: none) and +max:N for its associations at once; the first rule that matches decides", strings.Join(callers, ",")),
	}
	if len(set.dimseSenders) == 0 && len(q.GetDestinations()) == 0 {
		fields = append(fields, emptyChoice(lblQRDest, "the tenant has no DICOM sender a C-MOVE could send to: add one first (choose nodes on the tenant)"))
	} else {
		fields = append(fields, multiOf(lblQRDest, "space marks the DICOM senders a C-MOVE may send to, found by their called AE title", set.dimseSenders, nil, q.GetDestinations()))
	}
	fields = append(fields, formField{label: lblQROver, choices: qrOverWords, sel: over, hint: "TLS only needs the receiver's TLS"},
		transcodeField(lblQRTrans, q.GetTranscode(), "the destination or caller"),
		formField{label: lblQRCallAs, choices: qrCallAsWords, sel: callAs, hint: "the calling AE title a C-MOVE's destination sees"})
	if mayMark(c) {
		ident := 0
		if q.GetAllowIdentified() {
			ident = 1
		}
		fields = append(fields, formField{label: lblQRIdent, choices: qrIdentWords, sel: ident,
			hint: "what the tenant archived as received: its callers then read it and C-MOVE sends it, only to senders marked allow identified"})
	}
	return fields
}

// mayMark says whether the caller may choose that data archived as received
// is answered or sent: an admin of the installation who is not a masked key.
func mayMark(c *ctx) bool {
	return !c.acc.maskedKey() && c.acc.onInstallation(v1.Role_ROLE_ADMIN)
}

// qrLabels are the labels of the fields qrChange reads.
var qrLabels = []string{lblQRAnswers, lblQRModels, lblQRCallers, lblQRDest, lblQROver, lblQRIdent, lblQRTrans, lblQRCallAs}

// qrChange reads the block the form describes when one of its fields
// changed, and says whether it differs from the block held: the block is
// changed whole, so the path dimse.query_retrieve is named only then. No
// service marked is no block. A caller rule that cannot be read, or names
// neither a range nor a certificate, is refused here; the rest is the server's
// to check.
func qrChange(f formScreen, changed func(string) bool, held *v1.QueryRetrieve) (*v1.QueryRetrieve, bool, error) {
	touched := false
	for _, l := range qrLabels {
		touched = touched || changed(l)
	}
	if !touched {
		return nil, false, nil
	}
	services := f.valueOf(lblQRAnswers)
	if services == "" {
		return nil, held != nil, nil
	}
	has := func(label, word string) bool {
		return strings.Contains(","+f.valueOf(label)+",", ","+word+",")
	}
	q := &v1.QueryRetrieve{Find: has(lblQRAnswers, "C-FIND"), Move: has(lblQRAnswers, "C-MOVE"), Get: has(lblQRAnswers, "C-GET"),
		PatientRoot: has(lblQRModels, "patient root"), StudyRoot: has(lblQRModels, "study root"),
		Destinations: commaList(f.valueOf(lblQRDest)), RequireTls: f.valueOf(lblQROver) == qrOverWords[1],
		AllowIdentified: held.GetAllowIdentified(), MoveAsCalled: f.valueOf(lblQRCallAs) == qrCallAsWords[1]}
	if i := f.index(lblQRTrans); i >= 0 {
		q.Transcode = transcodeModes[f.fields[i].sel]
	}
	if !q.PatientRoot && !q.StudyRoot {
		q.PatientRoot, q.StudyRoot = true, true
	}
	if f.index(lblQRIdent) >= 0 {
		q.AllowIdentified = f.valueOf(lblQRIdent) == qrIdentWords[1]
	}
	for _, text := range commaList(f.valueOf(lblQRCallers)) {
		rule, err := output.ParseQRRule(text)
		if err != nil {
			return nil, false, fault.New(fault.Invalid, clean(text)+": "+err.Error())
		}
		q.Callers = append(q.Callers, rule)
	}
	return q, !proto.Equal(q, held), nil
}
