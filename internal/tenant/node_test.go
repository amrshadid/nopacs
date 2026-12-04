// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"strings"
	"testing"
	"time"
)

// validNode returns a DIMSE node that passes Validate once normalized.
func validNode() Node {
	return Node{Name: "pacs", Type: NodeDIMSE, Receiver: "scanner",
		DIMSE: DIMSENode{Host: "PACS.example", Port: 104, CalledAETitle: " PACS ", CallingAETitle: "NOPACS"}}.Normalize()
}

// TestNodeValidate guards the rules of a node: a normalized DIMSE node
// passes with its defaults; each field outside its rule is refused, as is a
// node of both types or of none, a C-GET node that names a store AE title,
// and a DICOMweb node's credential rules (one with authentication, none
// without, no user information in the URL).
func TestNodeValidate(t *testing.T) {
	n := validNode()
	if err := n.Validate(); err != nil {
		t.Fatal(err)
	}
	if n.DIMSE.Host != "pacs.example" || n.DIMSE.CalledAETitle != "PACS" || n.DIMSE.Model != NodeStudyRoot || n.DIMSE.Method != NodeMove ||
		n.MaxAssociations != DefaultNodeAssociations || n.ResponseTimeout != DefaultResponseTimeout {
		t.Fatalf("normalized: %+v", n)
	}
	web := Node{Name: "cloud", Type: NodeDICOMweb, Receiver: "pulled", Web: WebNode{URL: "https://dicom.example/dicom-web",
		Authentication: StowAuthBearer, SealedCredential: []byte{1}}}.Normalize()
	if err := web.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*Node){
		"no name":              func(n *Node) { n.Name = "" },
		"no receiver":          func(n *Node) { n.Receiver = "" },
		"17 associations":      func(n *Node) { n.MaxAssociations = 17 },
		"a timeout in parts":   func(n *Node) { n.ConnectTimeout = 1500 * time.Millisecond },
		"port 0":               func(n *Node) { n.DIMSE.Port = 0 },
		"an AE title too long": func(n *Node) { n.DIMSE.CalledAETitle = strings.Repeat("A", 17) },
		"an unknown model":     func(n *Node) { n.DIMSE.Model = "patient_study_only" },
		"wado on dimse":        func(n *Node) { n.DIMSE.Method = NodeWADO },
		"get with a store AE":  func(n *Node) { n.DIMSE.Method, n.DIMSE.StoreAETitle = NodeGet, "PACS" },
		"both types":           func(n *Node) { n.Web.URL = "https://x.example" },
		"no type":              func(n *Node) { n.Type = "" },
		"dimse TLS without CA": func(n *Node) { n.DIMSE.TLS = &SenderTLS{} },
		"a host with a scheme": func(n *Node) { n.DIMSE.Host = "dicom://pacs" },
	}
	for name, change := range bad {
		m := validNode()
		change(&m)
		if err := m.Validate(); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
	webBad := map[string]func(*Node){
		"no credential":      func(n *Node) { n.Web.SealedCredential = nil },
		"a credential, none": func(n *Node) { n.Web.Authentication = StowAuthNone },
		"user information":   func(n *Node) { n.Web.URL = "https://u:p@dicom.example/" },
		"a query":            func(n *Node) { n.Web.URL = "https://dicom.example/?a=b" },
		"ftp":                func(n *Node) { n.Web.URL = "ftp://dicom.example/" },
		"a dimse field":      func(n *Node) { n.DIMSE.Port = 104 },
		"basic with no user": func(n *Node) { n.Web.Authentication = StowAuthBasic },
		"a forbidden header": func(n *Node) { n.Web.Authentication, n.Web.HeaderName = StowAuthHeader, "Authorization" },
		"tls on an http URL": func(n *Node) { n.Web.URL, n.Web.TLS = "http://dicom.example/", &SenderTLS{} },
		"no authentication":  func(n *Node) { n.Web.Authentication = "" },
	}
	for name, change := range webBad {
		m := web
		change(&m)
		if err := m.Validate(); err == nil {
			t.Errorf("dicomweb, %s: passed", name)
		}
	}
}

// TestApplyNode guards a partial change of a node: only the fields named
// change; a field of the other type, an unknown field or one named twice
// is refused; a DICOMweb node's URL or authentication changed without its
// credential is refused, so a credential is never sent where it was not
// given for; authentication none clears the held credential.
func TestApplyNode(t *testing.T) {
	stored := validNode()
	out, _, err := ApplyNode(stored, Node{DIMSE: DIMSENode{Port: 11112}, MaxAssociations: 9}, []NodeField{FieldNodePort})
	if err != nil || out.DIMSE.Port != 11112 || out.MaxAssociations != stored.MaxAssociations {
		t.Fatalf("a port change: %+v, %v", out, err)
	}
	for name, fields := range map[string][]NodeField{
		"a dicomweb field": {FieldNodeURL}, "an unknown field": {"dimse.colour"}, "named twice": {FieldNodePort, FieldNodePort}, "none": nil,
	} {
		if _, _, err := ApplyNode(stored, Node{DIMSE: DIMSENode{Port: 1}}, fields); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
	web := Node{Name: "cloud", Type: NodeDICOMweb, Receiver: "pulled", Web: WebNode{URL: "https://dicom.example/dicom-web",
		Authentication: StowAuthBearer, CredentialSet: true}}.Normalize()
	if _, _, err := ApplyNode(web, Node{Web: WebNode{URL: "https://evil.example/"}}, []NodeField{FieldNodeURL}); err == nil {
		t.Error("a URL changed without its credential passed")
	}
	out, _, err = ApplyNode(web, Node{Web: WebNode{URL: "https://dicom2.example/", SealedCredential: []byte{2}}},
		[]NodeField{FieldNodeURL, FieldNodeCredential})
	if err != nil || out.Web.URL != "https://dicom2.example/" || string(out.Web.SealedCredential) != "\x02" {
		t.Fatalf("a URL changed with its credential: %+v, %v", out.Web, err)
	}
	out, cleared, err := ApplyNode(web, Node{Web: WebNode{Authentication: StowAuthNone}}, []NodeField{FieldNodeAuthentication})
	if err != nil || !cleared || out.Web.CredentialSet {
		t.Fatalf("authentication none: %+v, cleared %v, %v", out.Web, cleared, err)
	}
	if out, _, err := ApplyNode(stored, Node{AllowIdentified: true}, []NodeField{FieldNodeAllowIdentified}); err != nil || !out.AllowIdentified {
		t.Fatalf("allow_identified set: %+v, %v", out, err)
	}
}

// TestNodeReceiverRefusal guards where a node may land its files: through
// a receiver that de-identifies always; through one that archives as
// received, which keeps the node's original values, only with
// allow_identified.
func TestNodeReceiverRefusal(t *testing.T) {
	n := validNode()
	asis := Receiver{Name: "scanner", Type: ReceiverDIMSE, Enabled: true}
	if r := NodeReceiverRefusal(n, asis); !strings.Contains(r, "allow_identified") || !strings.Contains(r, "scanner") {
		t.Fatalf("a receiver that archives as received: %q", r)
	}
	deid := asis
	deid.Profile = ProfileRef{Name: "research", Version: 1}
	if r := NodeReceiverRefusal(n, deid); r != "" {
		t.Fatalf("a receiver that de-identifies: %q", r)
	}
	n.AllowIdentified = true
	if r := NodeReceiverRefusal(n, asis); r != "" {
		t.Fatalf("a node with allow_identified: %q", r)
	}
}

// TestNodeWarnings guards what a node's change warns of: a C-MOVE node
// whose receiver's callers do not admit its store AE title, said with why;
// none when they do; a disabled receiver; and nothing for a C-GET node,
// whose files the job lands itself.
func TestNodeWarnings(t *testing.T) {
	n := validNode()
	rcv := Receiver{Name: "scanner", Type: ReceiverDIMSE, Enabled: true, DIMSE: DIMSEReceiver{Callers: []CallerRule{{CallingAETitle: "OTHER"}}}}
	w := NodeWarnings(n, rcv)
	if len(w) != 1 || !strings.Contains(w[0], `"PACS"`) || !strings.Contains(w[0], "host is a name") {
		t.Fatalf("warnings: %q", w)
	}
	n.DIMSE.StoreAETitle = "OTHER"
	if w := NodeWarnings(n, rcv); len(w) != 0 {
		t.Fatalf("a store AE title the receiver admits warned: %q", w)
	}
	rcv.Enabled = false
	if w := NodeWarnings(n, rcv); len(w) != 1 || !strings.Contains(w[0], "disabled") {
		t.Fatalf("a disabled receiver: %q", w)
	}
	get := validNode()
	get.DIMSE.Method = NodeGet
	if w := NodeWarnings(get, Receiver{Name: "pulled", Type: ReceiverJob, Enabled: true}); len(w) != 0 {
		t.Fatalf("a C-GET node warned: %q", w)
	}
}

// TestNodeEndpoint guards where a node connects: a DIMSE node's host and
// port, a DICOMweb URL's port or its scheme's.
func TestNodeEndpoint(t *testing.T) {
	cases := map[string]struct {
		url  string
		host string
		port int
	}{
		"https": {"https://dicom.example/dicom-web", "dicom.example", 443},
		"http":  {"http://dicom.example/", "dicom.example", 80},
		"named": {"https://dicom.example:8443/x", "dicom.example", 8443},
	}
	for name, c := range cases {
		h, p, err := Node{Type: NodeDICOMweb, Web: WebNode{URL: c.url}}.Endpoint()
		if err != nil || h != c.host || p != c.port {
			t.Errorf("%s: %s %d %v", name, h, p, err)
		}
	}
	if h, p, _ := validNode().Endpoint(); h != "pacs.example" || p != 104 {
		t.Errorf("dimse: %s %d", h, p)
	}
}
