// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestReceiverQueryRetrieveFlags guards the flags of a receiver's
// Query/Retrieve block: on add and on set they give the whole block, its
// models both when neither is named, its callers as TITLE@CIDR or @CIDR,
// or by certificate with +sha256:DIGEST; show writes it; --no-qr removes
// it; a block with no service, a caller that names nothing, and one named
// by an AE title alone are refused before anything is sent; a caller named
// by certificate and a block that requires TLS are sent and shown.
func TestReceiverQueryRetrieveFlags(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("storage", "add", "lab1", "main", "--type", "dir", "--root", "fast")
	add := r.run("receiver", "add", "lab1", "scanner1", "--storage", "main", "--port", "11112", "--aet", "NOPACS",
		"--qr-find", "--qr-get", "--qr-caller", "VIEWER@10.20.0.0/24", "--qr-caller", "@192.0.2.0/24", "--qr-caller", "WS1@198.51.100.0/24", "--qr-require-tls=false")
	for _, want := range []string{"Query/Retrieve:    C-FIND, C-GET (patient root, study root)\n",
		"Q/R callers:       VIEWER@10.20.0.0/24, @192.0.2.0/24, WS1@198.51.100.0/24\n", "Q/R destinations:  -\n"} {
		if add.code != 0 || !strings.Contains(add.stdout, want) {
			t.Errorf("add with a block wrote, missing %q:\n%+v", want, add)
		}
	}
	doc := document(t, r.run("receiver", "show", "lab1", "scanner1", "--json"))
	q, _ := doc["receiver"].(map[string]any)["dimse"].(map[string]any)["queryRetrieve"].(map[string]any)
	if q["find"] != true || q["get"] != true || q["move"] == true || q["patientRoot"] != true || q["studyRoot"] != true || len(q["callers"].([]any)) != 3 {
		t.Errorf("show --json: %v", q)
	}

	set := r.run("receiver", "set", "lab1", "scanner1", "--qr-move", "--qr-study-root", "--qr-destination", "viewer", "--qr-allow-identified")
	for _, want := range []string{"Query/Retrieve:    C-MOVE (study root)\n", "Q/R callers:       nobody\n", "Q/R destinations:  viewer\n",
		"Q/R as received:   answered (allow_identified)\n"} {
		if set.code != 0 || !strings.Contains(set.stdout, want) {
			t.Errorf("set of the block wrote, missing %q:\n%+v", want, set)
		}
	}
	off := r.run("receiver", "set", "lab1", "scanner1", "--no-qr")
	if off.code != 0 || strings.Contains(off.stdout, "Query/Retrieve") {
		t.Errorf("--no-qr left the block:\n%+v", off)
	}
	if res := r.run("receiver", "set", "lab1", "scanner1", "--qr-study-root"); res.code == 0 || !strings.Contains(res.stderr, "at least one of --qr-find") {
		t.Errorf("a block with no service: %+v", res)
	}
	if res := r.run("receiver", "set", "lab1", "scanner1", "--qr-find", "--qr-caller", "@"); res.code == 0 || !strings.Contains(res.stderr, "neither a range nor a certificate") {
		t.Errorf("a caller naming nothing: %+v", res)
	}
	if res := r.run("receiver", "set", "lab1", "scanner1", "--qr-find", "--qr-caller", "WS1"); res.code != 2 || !strings.Contains(res.stderr, "an AE title alone") {
		t.Errorf("a caller named by its AE title alone: %+v", res)
	}
	cert := strings.Repeat("ab", 32)
	res := r.run("receiver", "set", "lab1", "scanner1", "--qr-find", "--qr-caller", "WS1+sha256:"+cert, "--qr-require-tls")
	for _, want := range []string{"Q/R callers:       WS1+sha256:" + cert + "\n", "Q/R over:          TLS only\n"} {
		if res.code != 0 || !strings.Contains(res.stdout, want) {
			t.Errorf("a caller named by certificate, TLS required: missing %q:\n%+v", want, res)
		}
	}
}

// TestReceiverQueryRetrieveOwnSettings guards what one caller's rule has of its
// own on the command line: its C-MOVE destinations, one that moves nowhere told
// from one with no list, its associations at once, and the title a C-MOVE calls
// as; each sent as written and shown as it is written, so what show prints can
// be given back; and a setting that cannot be read refused before a call.
func TestReceiverQueryRetrieveOwnSettings(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("storage", "add", "lab1", "main", "--type", "dir", "--root", "fast")
	r.must("receiver", "add", "lab1", "scanner1", "--storage", "main", "--port", "11112", "--aet", "NOPACS")
	callers := []string{"VIEWER@10.20.0.0/24+to:a+to:b+max:2", "WS1@10.20.0.31/32+to:", "@192.0.2.0/24"}
	args := []string{"receiver", "set", "lab1", "scanner1", "--qr-move", "--qr-destination", "a", "--qr-destination", "b", "--qr-move-as-called"}
	for _, c := range callers {
		args = append(args, "--qr-caller", c)
	}
	set := r.run(args...)
	for _, want := range []string{"Q/R callers:", strings.Join(callers, ", ") + "\n", "the title the caller called\n"} {
		if set.code != 0 || !strings.Contains(set.stdout, want) {
			t.Errorf("set wrote, missing %q:\n%+v", want, set)
		}
	}
	doc := document(t, r.run("receiver", "show", "lab1", "scanner1", "--json"))
	q, _ := doc["receiver"].(map[string]any)["dimse"].(map[string]any)["queryRetrieve"].(map[string]any)
	got, _ := json.Marshal(q["callers"])
	const want = `[{"addressRange":"10.20.0.0/24","callingAeTitle":"VIEWER","certificateSha256":"","maxAssociations":2,"moveDestinations":{"senders":["a","b"]}},` +
		`{"addressRange":"10.20.0.31/32","callingAeTitle":"WS1","certificateSha256":"","moveDestinations":{"senders":[]}},` +
		`{"addressRange":"192.0.2.0/24","callingAeTitle":"","certificateSha256":"","moveDestinations":null}]`
	if string(got) != want || q["moveAsCalled"] != true {
		t.Errorf("the block sent has callers\n%s, move as called %v; want\n%s", got, q["moveAsCalled"], want)
	}
	for _, c := range []struct{ caller, says string }{
		{"VIEWER@10.20.0.0/24+max:0", "at least 1"}, {"VIEWER@10.20.0.0/24+max:two", "at least 1"}, {"VIEWER@10.20.0.0/24+max:2+max:3", "twice"},
		{"VIEWER@10.20.0.0/24+to:+to:a", "both no destination"}, {"VIEWER+to:a", "an AE title alone"},
	} {
		if res := r.run("receiver", "set", "lab1", "scanner1", "--qr-move", "--qr-caller", c.caller); res.code != 2 || !strings.Contains(res.stderr, c.says) {
			t.Errorf("--qr-caller %s: %+v, want it refused: %s", c.caller, res, c.says)
		}
	}
}
