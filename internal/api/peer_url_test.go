package api_test

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// entryOf returns the audit entry of lab1's log the request wrote.
func entryOf(t *testing.T, e *env, requestID string) master.AuditEntry {
	t.Helper()
	e.flush()
	for _, en := range e.tenantLog("lab1") {
		if en.RequestID == requestID {
			return en
		}
	}
	t.Fatalf("lab1's log has no entry of the request %s", requestID)
	return master.AuditEntry{}
}

// keyedDigest is the digest an audit entry should record of a URL's path
// and query: the HMAC-SHA-256 under the installation key's audit-URL key.
func keyedDigest(t *testing.T, e *env, rest string) string {
	t.Helper()
	v := e.keys.SealVersion()
	mac, err := e.keys.URLMAC(v, []byte(rest))
	if err != nil {
		t.Fatal(err)
	}
	return "hmac-v" + strconv.FormatUint(uint64(v), 10) + ":" + hex.EncodeToString(mac)
}

// noTextIn fails the test when any detail of en holds text.
func noTextIn(t *testing.T, en master.AuditEntry, text string) {
	t.Helper()
	for k, v := range en.Details {
		if strings.Contains(v, text) {
			t.Errorf("the audit detail %s holds %q: %q", k, text, v)
		}
	}
}

// TestWebhookURLDigestIsKeyed guards that an audit entry records a webhook
// URL's path and query only as an HMAC under a key derived from the
// installation key, never as a plain SHA-256: a short token such as a
// six-digit one would otherwise be found from an exported entry by trying
// every value. The creation records the digest of the URL it set, a change
// the digests before and after, beside the origin.
func TestWebhookURLDigestIsKeyed(t *testing.T) {
	f := newWebhookFixture(t)
	const first, second = "https://hooks.lab.example/hook?token=123456", "https://hooks.lab.example/hook?token=654321"
	made := createWebhook("lab1", "platform", first, v1.EventType_EVENT_TYPE_SESSION_SETTLED)(f.as(f.lab1Admin))
	if made.err != nil {
		t.Fatal(made.err)
	}
	created := entryOf(t, f.env, made.requestID)
	plain := sha256.Sum256([]byte("/hook?token=123456"))
	if got, want := created.Details["url_digest"], keyedDigest(t, f.env, "/hook?token=123456"); got != want {
		t.Errorf("the creation's url_digest is %q, want %q", got, want)
	}
	noTextIn(t, created, hex.EncodeToString(plain[:]))
	noTextIn(t, created, "123456")
	changed := call(f.as(f.lab1Admin).webhooks.UpdateWebhook, &v1.UpdateWebhookRequest{Tenant: "lab1",
		Webhook: &v1.Webhook{Name: "platform", Url: second}, UpdateMask: mask("url")})
	if changed.err != nil {
		t.Fatal(changed.err)
	}
	en := entryOf(t, f.env, changed.requestID)
	if got, want := en.Details["url_after"], "https://hooks.lab.example "+keyedDigest(t, f.env, "/hook?token=654321"); got != want {
		t.Errorf("url_after is %q, want %q", got, want)
	}
	if got, want := en.Details["url_before"], "https://hooks.lab.example "+keyedDigest(t, f.env, "/hook?token=123456"); got != want {
		t.Errorf("url_before is %q, want %q", got, want)
	}
	noTextIn(t, en, "654321")
	noTextIn(t, en, "123456")
}

// TestSenderAndNodeURLsAnsweredByRole guards that a STOW-RS sender's URL and
// a DICOMweb node's, which may carry a token in the path, are answered whole
// only to the tenant's admin whose key is not masked; a reader and a masked
// admin get the scheme, host and port. A change of either URL is audited by
// origin and keyed digest, never with the path.
func TestSenderAndNodeURLsAnsweredByRole(t *testing.T) {
	f := newNodeFixture(t)
	const senderURL = "https://dicom.lab.example/stow/tok-sender-11"
	mustCall[*v1.AddSenderResponse](t, "add the sender", addSender("lab1",
		stowTo("cloudstow", senderURL, v1.StowAuthentication_STOW_AUTHENTICATION_NONE, "", ""))(f.as(local)))
	const nodeURL = "https://dicom.lab.example/web/tok-node-22"
	f.added(t, &v1.Node{Name: "cloud", Receiver: "pulled", Type: &v1.Node_Dicomweb{Dicomweb: &v1.DicomwebNode{Url: nodeURL,
		Authentication: v1.StowAuthentication_STOW_AUTHENTICATION_NONE}}})
	getS := func(as caller) string {
		return mustCall[*v1.GetSenderResponse](t, "get sender", getSender("cloudstow")(f.as(as))).GetSender().GetStow().GetUrl()
	}
	getN := func(as caller) string {
		return mustCall[*v1.GetNodeResponse](t, "get node", call(f.as(as).nodes.GetNode,
			&v1.GetNodeRequest{Tenant: "lab1", Name: "cloud"})).GetNode().GetDicomweb().GetUrl()
	}
	for name, as := range map[string]caller{"reader": f.lab1Reader, "masked admin": f.masked} {
		if got := getS(as); got != "https://dicom.lab.example" {
			t.Errorf("the %s is answered the sender's URL %q", name, got)
		}
		if got := getN(as); got != "https://dicom.lab.example" {
			t.Errorf("the %s is answered the node's URL %q", name, got)
		}
	}
	if got := getS(f.lab1Admin); got != senderURL {
		t.Errorf("the admin is answered the sender's URL %q", got)
	}
	if got := getN(f.lab1Admin); got != nodeURL {
		t.Errorf("the admin is answered the node's URL %q", got)
	}
	setS := call(f.as(f.lab1Admin).senders.SetSender, &v1.SetSenderRequest{Tenant: "lab1", UpdateMask: mask("stow.url"),
		Sender: &v1.Sender{Name: "cloudstow", Type: &v1.Sender_Stow{Stow: &v1.StowSender{Url: "https://dicom.lab.example/stow/tok-sender-33"}}}})
	if setS.err != nil {
		t.Fatal(setS.err)
	}
	en := entryOf(t, f.env, setS.requestID)
	noTextIn(t, en, "tok-sender")
	if got, want := en.Details["stow.url_after"], "https://dicom.lab.example "+keyedDigest(t, f.env, "/stow/tok-sender-33"); got != want {
		t.Errorf("the sender's stow.url_after is %q, want %q", got, want)
	}
	setN := call(f.as(f.lab1Admin).nodes.UpdateNode, &v1.UpdateNodeRequest{Tenant: "lab1", UpdateMask: mask("dicomweb.url"),
		Node: &v1.Node{Name: "cloud", Type: &v1.Node_Dicomweb{Dicomweb: &v1.DicomwebNode{Url: "https://dicom.lab.example/web/tok-node-44"}}}})
	if setN.err != nil {
		t.Fatal(setN.err)
	}
	en = entryOf(t, f.env, setN.requestID)
	noTextIn(t, en, "tok-node")
	if got, want := en.Details["dicomweb.url_after"], "https://dicom.lab.example "+keyedDigest(t, f.env, "/web/tok-node-44"); got != want {
		t.Errorf("the node's dicomweb.url_after is %q, want %q", got, want)
	}
}
