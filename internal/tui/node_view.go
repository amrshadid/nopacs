// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/pullwindow"
	"github.com/amrshadid/nopacs/internal/core/settings"
)

// This file is what the screens of a tenant's query/retrieve nodes (the
// archives it asks and pulls studies in from) say about a node: its address,
// how its studies come in, the result of the last try, and the panels of its
// screen.

// nodeEcho is the result of the last try of a node in this study.
type nodeEcho struct {
	answered bool
	phrase   string
	took     time.Duration
	at       time.Time
}

// echoBook keeps the tries of the nodes made in this study, by tenant and
// node, so the nodes list shows a dot for each. Rows are built beside the
// interface, so it holds its own lock. Nothing is kept past the program.
type echoBook struct {
	mu sync.Mutex
	m  map[string]nodeEcho
}

// set records the result of a try.
func (b *echoBook) set(tenant, name string, e nodeEcho) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[string]nodeEcho{}
	}
	b.m[tenant+"/"+name] = e
}

// get is the last result for a node, and whether it was ever tried.
func (b *echoBook) get(tenant, name string) (nodeEcho, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.m[tenant+"/"+name]
	return e, ok
}

// echoWords says what the last try of a node found as a state word and its
// meaning: "up" when it answered, "down" when it did not (with the server's
// words for why), "not tried" before any try; the first word picks the dot.
func echoWords(e nodeEcho, tried bool) string {
	switch {
	case !tried:
		return "not tried"
	case e.answered:
		return "up, answered in " + e.took.Round(time.Millisecond).String()
	case e.phrase != "":
		return "down, " + e.phrase
	}
	return "down, did not answer"
}

// nodeAddress is where a node is: a DICOM peer's host and port, or a DICOMweb
// service's URL.
func nodeAddress(n *v1.Node) string {
	if d := n.GetDimse(); d != nil {
		return d.GetHost() + ":" + itoa(int64(d.GetPort()))
	}
	return output.PeerURL(n.GetDicomweb().GetUrl(), n.GetDicomweb().GetUrlWithheld())
}

// nodeKindWord is a node's type in a word: DICOM or DICOMweb.
func nodeKindWord(n *v1.Node) string {
	if n.GetDicomweb() != nil {
		return "DICOMweb"
	}
	return "DICOM"
}

// nodeMethodWord is how a node's studies are pulled in: move, get or web (a
// WADO-RS request), in the words of the command line.
func nodeMethodWord(n *v1.Node) string {
	switch {
	case n.GetDicomweb() != nil:
		return "web"
	case n.GetDimse().GetMethod() == v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET:
		return "get"
	}
	return "move"
}

// nodeMethodLong explains a method in a sentence.
func nodeMethodLong(n *v1.Node) string {
	switch nodeMethodWord(n) {
	case "web":
		return "web: WADO-RS, each part landed through the receiver of type job"
	case "get":
		return "get: C-GET, the node sends the files back on the same association, landed through the receiver of type job"
	}
	return "move: C-MOVE, the node opens an association of its own to the receiver and sends the files there"
}

// echoState is the first word of echoWords alone, for the table, where the
// rest would be cut: the pane under the table and the node's screen say it.
func echoState(e nodeEcho, tried bool) string {
	word, _, _ := strings.Cut(echoWords(e, tried), ",")
	return word
}

// nodeCellsFrom are the cells of a node as the nodes table shows them: the way
// it is used ("pull"), its name, its type, its address, the dot of its last try
// and how it pulls and through which receiver. Rows are built beside the
// interface, so it reads the book it is given.
func nodeCellsFrom(book *echoBook, tenant string, n *v1.Node) []string {
	e, tried := book.get(tenant, n.GetName())
	aet := "-"
	if n.GetDimse() != nil {
		aet = n.GetDimse().GetCalledAeTitle()
	}
	return []string{"pull", n.GetName(), aet, nodeAddress(n), echoState(e, tried), nodeKindWord(n) + " " + nodeMethodWord(n) + " via " + n.GetReceiver()}
}

// nodeDestination are the rows of the panel that says where a node is.
func nodeDestination(n *v1.Node) []pair {
	if d := n.GetDimse(); d != nil {
		model := "study root"
		if d.GetModel() == v1.NodeModel_NODE_MODEL_PATIENT_ROOT {
			model = "patient root"
		}
		return []pair{{"Type", "DICOM (DIMSE)"}, {"Host", d.GetHost()}, {"Port", itoa(int64(d.GetPort()))}, {"Called AE", d.GetCalledAeTitle()},
			{"Calling AE", d.GetCallingAeTitle()}, {"TLS", nodeTLSWords(d.GetTls())}, {"Model", model}}
	}
	w := n.GetDicomweb()
	held := "none held"
	if w.GetCredentialSet() {
		held = "held (never shown)"
	}
	return []pair{{"Type", "DICOMweb (QIDO-RS, WADO-RS)"}, {"URL", output.PeerURL(w.GetUrl(), w.GetUrlWithheld())},
		{"Sign-in", strings.ToLower(strings.TrimPrefix(w.GetAuthentication().String(), "STOW_AUTHENTICATION_"))},
		{"User", w.GetUsername()}, {"Header", w.GetHeaderName()}, {"Credential", held}, {"TLS", nodeTLSWords(w.GetTls())}}
}

// nodeTLSWords says a node's TLS settings in a few words.
func nodeTLSWords(t *v1.SenderTls) string {
	if t == nil {
		return "off (plain TCP, or the system's authorities for an https URL)"
	}
	v := "on"
	if t.GetCaFile() != "" {
		v += ", CA file " + t.GetCaFile()
	}
	if t.GetCertificateFile() != "" {
		v += ", certificate " + t.GetCertificateFile()
	}
	if t.GetServerName() != "" {
		v += ", server name " + t.GetServerName()
	}
	return v
}

// nodePanels are the panels of a node: where it is, how its studies are asked
// for, which of the tenant's receivers they come in through, its limits, the
// result of its last try and the warnings the server gave when it was added or
// changed. The warnings are what the server found when the node was written;
// they are not read again, so a screen opened later has none.
func nodePanels(c *ctx, tenant string, n *v1.Node, warnings []string) []panelSpec {
	e, tried := c.echoes.get(tenant, n.GetName())
	ps := []panelSpec{rowsPanel(c, "Destination", nodeDestination(n))}
	by := []pair{{"Method", nodeMethodLong(n)}, {"Asked by", "C-FIND and QIDO-RS (the query screen), original values, never kept"}}
	if n.GetDimse() != nil {
		by = append(by, pair{"Store AE", orWords(n.GetDimse().GetStoreAeTitle(), "the node's own AE title: "+n.GetDimse().GetCalledAeTitle())})
	}
	ps = append(ps, rowsPanel(c, "Retrieve by", by),
		rowsPanel(c, "Lands through", []pair{{"Receiver", n.GetReceiver()}, {"Why", receiverWhy(n)}}),
		rowsPanel(c, "Limits", []pair{
			{"At once", atOnceWords(n.GetMaxAssociations())},
			{"Connect wait", orWords(durationWords(n.GetConnectTimeout()), serverDefault)},
			{"Answer wait", orWords(durationWords(n.GetResponseTimeout()), serverDefault)},
		}),
		rowsPanel(c, "When and how fast", []pair{{"Pulls studies", pullwindow.Describe(n)}, {"Rate", nodeRateWords(n)}}),
		rowsPanel(c, "Last try", append([]pair{{"State", echoWords(e, tried)}},
			pair{"When", whenText(c, tsOf(e.at))})),
		rowsPanel(c, "Made", madePairs(c, n.GetCreateTime(), n.GetUpdateTime())))
	if len(warnings) > 0 {
		w := rowsPanel(c, "Warnings the server gave", nil, listRows(c, plural(len(warnings), "warning"), warnings, ""))
		w.wide = true
		ps = append(ps, w)
	}
	return ps
}

// nodeRateWords says how fast studies are pulled in from the node.
func nodeRateWords(n *v1.Node) string {
	switch {
	case n.GetMaxBytesPerSecond() > 0:
		return "at most " + settings.FormatSize(n.GetMaxBytesPerSecond()) + " a second, over every retrieve together"
	case n.GetMaxStudiesPerHour() > 0:
		return "at most " + itoa(int64(n.GetMaxStudiesPerHour())) + " studies begun in any hour, over every retrieve together"
	}
	return "no bound"
}

// receiverWhy says why the receiver is the kind it is for the node's method.
func receiverWhy(n *v1.Node) string {
	if nodeMethodWord(n) == "move" {
		return "a DIMSE receiver: its AE title is the C-MOVE's destination, which the node's own table must route to the receiver's host and port"
	}
	return "a receiver of type job, which only the archive's own jobs feed, with the same routing, de-identification and quarantine"
}

// echoPanels are the panels of a try of a node.
func echoPanels(c *ctx, n *v1.Node, e *nodeEcho) []panelSpec {
	if e == nil {
		return []panelSpec{rowsPanel(c, "Try", []pair{{"State", "waiting for the node"}})}
	}
	return []panelSpec{rowsPanel(c, "Try of "+n.GetName(), []pair{
		{"State", echoWords(*e, true)},
		{"Asked", echoAsked(n)},
		{"Took", e.took.Round(time.Millisecond).String()},
	})}
}

// echoAsked says what a try sends: a C-ECHO to a DICOM peer, a QIDO-RS search
// for one study to a DICOMweb service.
func echoAsked(n *v1.Node) string {
	if n.GetDicomweb() != nil {
		return "a QIDO-RS search for one study; its matches are read and dropped"
	}
	return "a C-ECHO (PS3.4 A.4) on an association of its own"
}

// echoOf is the answer of EchoNode as the book keeps it.
func echoOf(res *v1.EchoNodeResponse, at time.Time) nodeEcho {
	return nodeEcho{answered: res.GetAnswered(), phrase: output.Clean(res.GetPhrase()), took: res.GetElapsed().AsDuration(), at: at}
}

// tsOf is a time as a timestamp, nil for none, so a row with no time is left
// out of its panel.
func tsOf(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

// atOnceWords says how many studies a retrieve pulls at once from a node.
func atOnceWords(n int32) string {
	if n <= 0 {
		return serverDefault
	}
	return num(int64(n)) + " (one study each)"
}
