// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// NodeType is a node's protocol, the contract's oneof member of Node's
// type. Its text is what a store keeps.
type NodeType string

// The node types.
const (
	// NodeDIMSE is a DICOM peer asked by C-FIND, C-MOVE and C-GET (PS3.4
	// Annex C).
	NodeDIMSE NodeType = "dimse"
	// NodeDICOMweb is a DICOMweb service asked by QIDO-RS and WADO-RS
	// (PS3.18 10.4, 10.6).
	NodeDICOMweb NodeType = "dicomweb"
)

// NodeModel is the query/retrieve information model a DIMSE node is asked
// in (PS3.4 C.3), the contract's NodeModel in lowercase without its prefix.
type NodeModel string

// The models.
const (
	// NodeStudyRoot is the Study Root model (PS3.4 C.3.2).
	NodeStudyRoot NodeModel = "study_root"
	// NodePatientRoot is the Patient Root model (PS3.4 C.3.1).
	NodePatientRoot NodeModel = "patient_root"
	// DefaultNodeModel is the model of a DIMSE node that names none.
	DefaultNodeModel = NodeStudyRoot
)

// NodeMethod is how a node's studies are pulled in, the contract's
// NodeRetrieveMethod in lowercase without its prefix.
type NodeMethod string

// The methods.
const (
	// NodeMove is a C-MOVE (PS3.4 C.4.2) to the tenant's DIMSE receiver.
	NodeMove NodeMethod = "move"
	// NodeGet is a C-GET (PS3.4 C.4.3), its files landed through the
	// tenant's receiver of type job.
	NodeGet NodeMethod = "get"
	// NodeWADO is a DICOMweb node's WADO-RS retrieve (PS3.18 10.4), each
	// part landed through the tenant's receiver of type job.
	NodeWADO NodeMethod = "wado"
	// DefaultNodeMethod is the method of a DIMSE node that names none.
	DefaultNodeMethod = NodeMove
)

// The bounds and defaults of a node, the contract's.
const (
	// DefaultNodeAssociations is what a node's max_associations of 0 means.
	DefaultNodeAssociations = 2
	// MaxNodeAssociations is the most a node holds open at once.
	MaxNodeAssociations = 16
)

// Node is one archive a tenant queries and pulls studies in from, and how
// to reach it.
type Node struct {
	// Name names it in its tenant (ValidateName).
	Name string
	// Type is its protocol; the configuration of the other type is zero.
	Type NodeType
	// DIMSE is a DIMSE node's configuration.
	DIMSE DIMSENode
	// Web is a DICOMweb node's configuration.
	Web WebNode
	// Receiver names the tenant's receiver its files come in through: a
	// DIMSE receiver for a C-MOVE, a receiver of type job for a C-GET and a
	// DICOMweb node.
	Receiver string
	// MaxAssociations is how many associations or requests a retrieve holds
	// open to it at once.
	MaxAssociations int
	// ConnectTimeout bounds a connection, a TLS handshake and an
	// association request; ResponseTimeout the wait for one answer.
	ConnectTimeout, ResponseTimeout time.Duration
	// AllowIdentified says the node may land its files through a receiver
	// that archives as received; only the installation's admin sets or
	// clears it, as a sender's AllowIdentified.
	AllowIdentified bool
	// PullWindows are when studies are pulled in from it, none for any time,
	// read in the zone named PullZone (walltime.ParseZone), the server's own
	// when empty. They hold only the retrieves: an echo and a query are
	// answered at any time.
	PullWindows []PullWindow
	PullZone    string
	// MaxBytesPerSecond paces what a WADO-RS retrieve reads, over every
	// retrieve of the node together; MaxStudiesPerHour is how many studies
	// are begun by C-MOVE or C-GET in any hour. Zero is no bound.
	MaxBytesPerSecond int64
	MaxStudiesPerHour int
	// Created and Updated are when it was added and last changed.
	Created, Updated time.Time
	// IfUpdated, in a change given to ApplyNode, when not zero, is the
	// update time its etag named (ETag): the change is made only while the
	// stored node still has it. A field of its own, never Updated, so a
	// caller that changes a node it read is not held to that read unasked.
	IfUpdated time.Time
}

// DIMSENode is a DICOM peer asked by C-FIND, C-MOVE and C-GET.
type DIMSENode struct {
	// Host is the peer's DNS name or address; Port its TCP port.
	Host string
	Port int
	// CalledAETitle is the peer's AE title; CallingAETitle the one the
	// server calls with (PS3.8 9.3.2).
	CalledAETitle, CallingAETitle string
	// TLS is how the peer is verified; nil for plain TCP.
	TLS *SenderTLS
	// Model is the information model it is asked in.
	Model NodeModel
	// Method is NodeMove or NodeGet.
	Method NodeMethod
	// StoreAETitle is the AE title the peer calls the tenant's receiver
	// with when it sends a C-MOVE's files; empty for CalledAETitle.
	StoreAETitle string
}

// WebNode is a DICOMweb service asked by QIDO-RS and WADO-RS.
type WebNode struct {
	// URL is the base URL of the service.
	URL string
	// Authentication is how a request proves who sends it; Username and
	// HeaderName name the credential as a stow sender's do.
	Authentication StowAuthentication
	Username       string
	HeaderName     string
	// SealedCredential is the credential sealed by the caller with the
	// installation key, given to an add or a change; a read never answers
	// it (CredentialSet says whether one is held).
	SealedCredential []byte
	// CredentialSet says whether the store holds a credential. Answered by a
	// store.
	CredentialSet bool
	// TLS is how an https peer is verified; nil for the system roots.
	TLS *SenderTLS
}

// Method returns how the node's studies are pulled in: a DICOMweb node's
// WADO-RS, a DIMSE node's own method.
func (n Node) Method() NodeMethod {
	if n.Type == NodeDICOMweb {
		return NodeWADO
	}
	return n.DIMSE.Method
}

// ReceiverType returns the type of receiver the node's method lands its
// files through: a DIMSE receiver for a C-MOVE, which the node opens an
// association to, and a receiver of type job otherwise, which only the
// archive's own jobs feed.
func (n Node) ReceiverType() ReceiverType {
	if n.Method() == NodeMove {
		return ReceiverDIMSE
	}
	return ReceiverJob
}

// StoreAE returns the AE title a C-MOVE node calls the tenant's receiver
// with: the one set, or its own called AE title.
func (n Node) StoreAE() string {
	if n.DIMSE.StoreAETitle != "" {
		return n.DIMSE.StoreAETitle
	}
	return n.DIMSE.CalledAETitle
}

// Normalize returns n as a store keeps it: each zero bound given its
// default, the model and method their defaults, AE titles without their
// leading and trailing spaces (PS3.5 6.2), and a host name in lowercase. It
// does not validate.
func (n Node) Normalize() Node {
	if n.MaxAssociations == 0 {
		n.MaxAssociations = DefaultNodeAssociations
	}
	if n.ConnectTimeout == 0 {
		n.ConnectTimeout = DefaultConnectTimeout
	}
	if n.ResponseTimeout == 0 {
		n.ResponseTimeout = DefaultResponseTimeout
	}
	n.PullWindows = normalizeWindows(n.PullWindows)
	if n.Type == NodeDIMSE {
		d := &n.DIMSE
		d.Host = strings.ToLower(d.Host)
		d.CalledAETitle = strings.Trim(d.CalledAETitle, " ")
		d.CallingAETitle = strings.Trim(d.CallingAETitle, " ")
		d.StoreAETitle = strings.Trim(d.StoreAETitle, " ")
		if d.Model == "" {
			d.Model = DefaultNodeModel
		}
		if d.Method == "" {
			d.Method = DefaultNodeMethod
		}
	}
	return n
}

// Destination returns where n connects, as an audit entry records it: a
// DIMSE node's host and port, a DICOMweb node's URL host with its port when
// the URL names one; never a credential, since a node's URL holds no user
// information (Validate).
func (n Node) Destination() string {
	s := Sender{Type: SenderDIMSE, DIMSE: DIMSESender{Host: n.DIMSE.Host, Port: n.DIMSE.Port}}
	if n.Type == NodeDICOMweb {
		s = Sender{Type: SenderSTOW, STOW: STOWSender{URL: n.Web.URL}}
	}
	return s.Destination()
}

// Endpoint returns the host and port a node's connections go to: a DIMSE
// node's own, a DICOMweb node's URL host and its port, or the scheme's
// (443 for https, 80 for http) when the URL names none. A URL that does not
// parse is Invalid; a stored node always parses.
func (n Node) Endpoint() (string, int, error) {
	if n.Type == NodeDIMSE {
		return n.DIMSE.Host, n.DIMSE.Port, nil
	}
	u, err := url.Parse(n.Web.URL)
	if err != nil || u.Hostname() == "" {
		return "", 0, invalid("a node's URL does not parse")
	}
	port := 443
	if u.Scheme == "http" {
		port = 80
	}
	if p := u.Port(); p != "" {
		if port, err = strconv.Atoi(p); err != nil {
			return "", 0, invalid("a node's URL port is 1 to 65535")
		}
	}
	return u.Hostname(), port, nil
}

// Validate returns an Invalid error unless n can be stored, by the
// contract's rule of each field. A credential is checked only as sealed
// bytes; whether the installation allows the destination, and whether the
// receiver exists and has the type the method needs, are the caller's and
// the store's to check.
func (n Node) Validate() error {
	if err := ValidateName("node", n.Name); err != nil {
		return err
	}
	if err := ValidateName("receiver", n.Receiver); err != nil {
		return err
	}
	if n.MaxAssociations < 1 || n.MaxAssociations > MaxNodeAssociations {
		return invalid("a node holds 1 to 16 associations at once")
	}
	if n.ConnectTimeout < MinConnectTimeout || n.ConnectTimeout > MaxConnectTimeout || n.ConnectTimeout%time.Second != 0 {
		return invalid("a connect timeout is a whole number of seconds from 1 second to 5 minutes")
	}
	if n.ResponseTimeout < MinResponseTimeout || n.ResponseTimeout > MaxResponseTimeout || n.ResponseTimeout%time.Second != 0 {
		return invalid("a response timeout is a whole number of seconds from 5 seconds to 1 hour")
	}
	switch n.Type {
	case NodeDIMSE:
		if !n.Web.isZero() {
			return invalid("a dimse node has no dicomweb configuration")
		}
		if err := n.DIMSE.validate(); err != nil {
			return err
		}
	case NodeDICOMweb:
		if n.DIMSE != (DIMSENode{}) {
			return invalid("a dicomweb node has no dimse configuration")
		}
		if err := n.Web.validate(); err != nil {
			return err
		}
	default:
		return invalid("a node's type is dimse or dicomweb")
	}
	if field, why := n.PullFault(); field != "" {
		return invalid(string(field) + " " + why)
	}
	return nil
}

func (d DIMSENode) validate() error {
	if err := (DIMSESender{Host: d.Host, Port: d.Port, CalledAETitle: d.CalledAETitle, CallingAETitle: d.CallingAETitle, TLS: d.TLS}).validate(); err != nil {
		return err
	}
	if d.Model != NodeStudyRoot && d.Model != NodePatientRoot {
		return invalid("a dimse node's model is study_root or patient_root")
	}
	switch d.Method {
	case NodeMove:
		if d.StoreAETitle != "" {
			return ValidateAETitle(d.StoreAETitle)
		}
	case NodeGet:
		if d.StoreAETitle != "" {
			return invalid("only a node that retrieves by C-MOVE names the AE title it stores with")
		}
	default:
		return invalid("a dimse node retrieves by move or get")
	}
	return nil
}

func (w WebNode) isZero() bool {
	return w.URL == "" && w.Authentication == "" && w.Username == "" && w.HeaderName == "" && len(w.SealedCredential) == 0 &&
		!w.CredentialSet && w.TLS == nil
}

// stow returns the configuration as a stow sender's, whose rules of a URL,
// an authentication and TLS a node's are, with the request bounds a node
// has no use for at their defaults.
func (w WebNode) stow() STOWSender {
	return STOWSender{URL: w.URL, Authentication: w.Authentication, Username: w.Username, HeaderName: w.HeaderName,
		SealedCredential: w.SealedCredential, CredentialSet: w.CredentialSet, TLS: w.TLS,
		MaxInstancesPerRequest: DefaultStowInstances, MaxRequestBytes: DefaultStowRequest}
}

func (w WebNode) validate() error { return w.stow().validate() }

// NodeField names one field of a node a partial change sets, as the API
// contract's update mask names it.
type NodeField string

// The fields of a node a change can name.
const (
	FieldNodeReceiver        NodeField = "receiver"
	FieldNodeAssociations    NodeField = "max_associations"
	FieldNodeConnectTimeout  NodeField = "connect_timeout"
	FieldNodeResponseTimeout NodeField = "response_timeout"
	FieldNodeHost            NodeField = "dimse.host"
	FieldNodePort            NodeField = "dimse.port"
	FieldNodeCalledAETitle   NodeField = "dimse.called_ae_title"
	FieldNodeCallingAETitle  NodeField = "dimse.calling_ae_title"
	FieldNodeDIMSETLS        NodeField = "dimse.tls"
	FieldNodeModel           NodeField = "dimse.model"
	FieldNodeMethod          NodeField = "dimse.method"
	FieldNodeStoreAETitle    NodeField = "dimse.store_ae_title"
	FieldNodeURL             NodeField = "dicomweb.url"
	FieldNodeAuthentication  NodeField = "dicomweb.authentication"
	FieldNodeUsername        NodeField = "dicomweb.username"
	FieldNodeHeaderName      NodeField = "dicomweb.header_name"
	FieldNodeCredential      NodeField = "dicomweb.credential" //nolint:gosec // G101: the name of a mask's path, not a credential.
	FieldNodeWebTLS          NodeField = "dicomweb.tls"
	FieldNodeAllowIdentified NodeField = "allow_identified"
	FieldNodePullWindows     NodeField = "pull_windows"
	FieldNodePullZone        NodeField = "pull_time_zone"
	FieldNodeByteRate        NodeField = "max_bytes_per_second"
	FieldNodeStudyRate       NodeField = "max_studies_per_hour"
)

// nodeFields is every field a change can name.
var nodeFields = []NodeField{FieldNodeReceiver, FieldNodeAssociations, FieldNodeConnectTimeout, FieldNodeResponseTimeout,
	FieldNodeHost, FieldNodePort, FieldNodeCalledAETitle, FieldNodeCallingAETitle, FieldNodeDIMSETLS, FieldNodeModel,
	FieldNodeMethod, FieldNodeStoreAETitle, FieldNodeURL, FieldNodeAuthentication, FieldNodeUsername, FieldNodeHeaderName,
	FieldNodeCredential, FieldNodeWebTLS, FieldNodeAllowIdentified, FieldNodePullWindows, FieldNodePullZone, FieldNodeByteRate,
	FieldNodeStudyRate}

// ApplyNode returns stored with the fields named set to their values in
// change, checked by the contract's rules of a partial change and then as a
// whole. The sealed credential of the result is the one change gives when
// its field is named, and none otherwise: the store keeps the one it holds
// unless the change names it. cleared says the held credential is to be
// removed, which a change that makes the authentication none does. A driver
// calls it inside its transaction with the row it read.
func ApplyNode(stored, change Node, fields []NodeField) (out Node, cleared bool, err error) {
	if len(fields) == 0 {
		return stored, false, invalid("a change of a node names at least one field")
	}
	if err := CheckUpdated("node", change.IfUpdated, stored.Updated); err != nil {
		return stored, false, err
	}
	seen := map[NodeField]bool{}
	out = stored
	out.PullWindows = normalizeWindows(stored.PullWindows)
	out.Web.SealedCredential = nil
	copyTLS := func(t *SenderTLS) *SenderTLS {
		if t == nil {
			return nil
		}
		c := *t
		return &c
	}
	out.DIMSE.TLS, out.Web.TLS = copyTLS(stored.DIMSE.TLS), copyTLS(stored.Web.TLS)
	for _, f := range fields {
		if seen[f] {
			return stored, false, invalid("a change of a node names each field once")
		}
		seen[f] = true
		if !slices.Contains(nodeFields, f) {
			return stored, false, invalid("a change of a node names a field it does not have: " + strconv.Quote(string(f)))
		}
		if typ, _, typed := strings.Cut(string(f), "."); typed && NodeType(typ) != stored.Type {
			return stored, false, invalid("a change of a " + string(stored.Type) + " node names a field of another type: " + strconv.Quote(string(f)))
		}
		switch f {
		case FieldNodeReceiver:
			out.Receiver = change.Receiver
		case FieldNodeAssociations:
			out.MaxAssociations = change.MaxAssociations
		case FieldNodeConnectTimeout:
			out.ConnectTimeout = change.ConnectTimeout
		case FieldNodeResponseTimeout:
			out.ResponseTimeout = change.ResponseTimeout
		case FieldNodeHost:
			out.DIMSE.Host = strings.ToLower(change.DIMSE.Host)
		case FieldNodePort:
			out.DIMSE.Port = change.DIMSE.Port
		case FieldNodeCalledAETitle:
			out.DIMSE.CalledAETitle = strings.Trim(change.DIMSE.CalledAETitle, " ")
		case FieldNodeCallingAETitle:
			out.DIMSE.CallingAETitle = strings.Trim(change.DIMSE.CallingAETitle, " ")
		case FieldNodeDIMSETLS:
			out.DIMSE.TLS = copyTLS(change.DIMSE.TLS)
		case FieldNodeModel:
			out.DIMSE.Model = change.DIMSE.Model
		case FieldNodeMethod:
			out.DIMSE.Method = change.DIMSE.Method
		case FieldNodeStoreAETitle:
			out.DIMSE.StoreAETitle = strings.Trim(change.DIMSE.StoreAETitle, " ")
		case FieldNodeURL:
			out.Web.URL = change.Web.URL
		case FieldNodeAuthentication:
			out.Web.Authentication = change.Web.Authentication
		case FieldNodeUsername:
			out.Web.Username = change.Web.Username
		case FieldNodeHeaderName:
			out.Web.HeaderName = change.Web.HeaderName
		case FieldNodeCredential:
			out.Web.SealedCredential = change.Web.SealedCredential
		case FieldNodeWebTLS:
			out.Web.TLS = copyTLS(change.Web.TLS)
		case FieldNodeAllowIdentified:
			out.AllowIdentified = change.AllowIdentified
		case FieldNodePullWindows:
			out.PullWindows = normalizeWindows(change.PullWindows)
		case FieldNodePullZone:
			out.PullZone = change.PullZone
		case FieldNodeByteRate:
			out.MaxBytesPerSecond = change.MaxBytesPerSecond
		case FieldNodeStudyRate:
			out.MaxStudiesPerHour = change.MaxStudiesPerHour
		}
	}
	if stored.Type == NodeDICOMweb {
		credential := seen[FieldNodeCredential]
		moved := seen[FieldNodeURL] || seen[FieldNodeAuthentication]
		if out.Web.Authentication == StowAuthNone {
			cleared = stored.Web.CredentialSet
			out.Web.CredentialSet = false
		} else {
			if moved && !credential {
				return stored, false, invalid("a change of a dicomweb node's URL or authentication names its credential too, so a credential is never sent where it was not given for")
			}
			if credential && len(change.Web.SealedCredential) == 0 {
				return stored, false, invalid("a credential that is changed is not empty while the authentication needs one")
			}
		}
	}
	if err := out.Validate(); err != nil {
		return stored, false, err
	}
	return out, cleared, nil
}

// NodeReceiverRefusal returns why node n may not land its files through
// the receiver rcv, empty when it may: a receiver that archives as received
// keeps every original name and identifier the node sends, so it is taken
// only by a node the installation's admin marked AllowIdentified, as a
// sender's mark lets data leave identified.
func NodeReceiverRefusal(n Node, rcv Receiver) string {
	return NodeReceiverRefusalOf(n, rcv.Name, rcv.Deidentifies())
}

// NodeReceiverRefusalOf is NodeReceiverRefusal of a receiver known by its
// name and whether it de-identifies.
func NodeReceiverRefusalOf(n Node, receiver string, deidentifies bool) string {
	if deidentifies || n.AllowIdentified {
		return ""
	}
	return "the receiver " + receiver + " archives as received; a node lands its files there only with allow_identified, which the installation's admin sets"
}

// NodeWarnings returns what may keep node n from working with the
// receiver rcv it names, in words for a person: a C-MOVE node whose files
// the receiver would refuse because its callers do not admit the node's
// store AE title (and its address, when the host is one; a host name is
// matched by no address range, since the address it calls from is not
// known here). A receiver that is disabled is said too.
func NodeWarnings(n Node, rcv Receiver) []string {
	var out []string
	if !rcv.Enabled {
		out = append(out, "the receiver "+rcv.Name+" is disabled: nothing the node sends is taken until it is enabled")
	}
	if n.Method() != NodeMove || rcv.Type != ReceiverDIMSE {
		return out
	}
	addr, _ := netip.ParseAddr(n.DIMSE.Host)
	if !rcv.DIMSE.Admits(n.StoreAE(), addr) {
		why := "the receiver " + rcv.Name + " does not admit the AE title " + strconv.Quote(n.StoreAE()) + " for C-STORE"
		if !addr.IsValid() {
			why += " (the node's host is a name, so a caller rule with an address range is matched against no address here)"
		}
		out = append(out, why+": the files a C-MOVE sends would be refused")
	}
	return out
}

// DetailNodeType and DetailNodeDestination are the audit details a node's
// change records: its type and where it connects, never a credential.
const (
	DetailNodeType        = "type"
	DetailNodeDestination = "destination"
)

// NodeHostPort joins a node's host and port for a connection.
func NodeHostPort(host string, port int) string { return net.JoinHostPort(host, strconv.Itoa(port)) }

// Nodes is what a tenant's database keeps of its nodes: their
// configuration and a DICOMweb node's sealed credential, which no read
// answers.
type Nodes interface {
	// AddNode adds n, normalized (Node.Normalize), with its audit entry, in
	// one transaction, and answers it as stored. A name taken is a
	// Conflict; a receiver the tenant does not have, or whose type is not
	// the one the node's method lands its files through
	// (Node.ReceiverType), is a precondition failure.
	AddNode(ctx context.Context, n Node, now time.Time, audit master.AuditEntry, guard Guard) (Node, error)
	// Node returns the node of that name, or NotFound.
	Node(ctx context.Context, name string) (Node, error)
	// NodeCredential returns the sealed credential of the node of that
	// name, as stored; NotFound for a node that holds none.
	NodeCredential(ctx context.Context, name string) ([]byte, error)
	// ListNodes returns a page of the nodes in order of name.
	ListNodes(ctx context.Context, page master.Page) ([]Node, string, error)
	// SetNode changes the fields named in fields to their values in n,
	// whose Name names the node (ApplyNode), with AddNode's rules of the
	// receiver; Updated becomes now.
	SetNode(ctx context.Context, n Node, fields []NodeField, now time.Time, audit master.AuditEntry, guard Guard) (Node, error)
	// RemoveNode removes the node and returns it as it was. A retrieve job
	// of it that has not ended is a precondition failure.
	RemoveNode(ctx context.Context, name string, audit master.AuditEntry, guard Guard) (Node, error)
}
