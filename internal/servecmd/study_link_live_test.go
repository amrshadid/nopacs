// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"
)

// bigStudyUID is the Study Instance UID of CT_small.dcm.
const bigStudyUID = "1.3.6.1.4.1.5962.1.2.1.20040119072730.12322"

// bigStudy returns n instances of one study, copies of CT_small.dcm that
// differ in their SOP Instance UIDs: more bytes than a server, a connection
// and a client hold back between them.
func bigStudy(t *testing.T, n int) []stowPart {
	t.Helper()
	const instance = "1.3.6.1.4.1.5962.1.1.1.1.1.20040119072730.12322"
	b := testdata(t, "CT_small.dcm")
	if !bytes.Contains(b, []byte(instance)) || !bytes.Contains(b, []byte(bigStudyUID)) {
		t.Fatal("CT_small.dcm is not the file this test knows")
	}
	parts := make([]stowPart, 0, n)
	for i := range n {
		parts = append(parts, stowPart{raw: bytes.ReplaceAll(b, []byte(instance), fmt.Appendf(nil, "%s%03d", instance[:len(instance)-3], 400+i))})
	}
	return parts
}

// TestARevokedLinkEndsARunningHTTP2Stream guards, on a real server, a study
// on its way over HTTP/2 when its link is revoked: the stream is ended short
// within the 15 seconds between two looks at the link, as an error of the
// stream and not as an answer that looks whole, while another stream of the
// same connection, by a link that is open, runs to its end.
func TestARevokedLinkEndsARunningHTTP2Stream(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and waits for its next look at a link; left out under -short")
	}
	s := newStudyLinkSite(t)
	parts := bigStudy(t, 40)
	if status, body := s.store(s.key, "studies", parts...); status != http.StatusOK {
		t.Fatalf("storing the study: %d %s", status, body)
	}
	if n := s.waitArchived(); n != len(parts)+len(ctStudy)+1 {
		t.Fatalf("%d instances archived", n)
	}
	link := func() madeStudyLink {
		t.Helper()
		status, b := s.asKey("/nopacs.v1.StudyLinkService/CreateStudyLink", `{"tenant":"`+s.tenant+`","studyUid":"`+bigStudyUID+`"}`)
		var made madeStudyLink
		if err := json.Unmarshal(b, &made); status != http.StatusOK || err != nil {
			t.Fatalf("CreateStudyLink: %d %s", status, b)
		}
		return made
	}
	ended, open := link(), link()
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	// A small window, so the server waits for the client between pieces.
	c := &http.Client{Transport: &http.Transport{Protocols: &p, HTTP2: &http.HTTP2Config{MaxReceiveBufferPerStream: 64 << 10, MaxReceiveBufferPerConnection: 1 << 20}}}
	start := func(made madeStudyLink) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+s.listen+made.LinkPath+"/studies/"+bigStudyUID, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", `multipart/related; type="application/dicom"; transfer-syntax=*`)
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK || res.ProtoMajor != 2 {
			t.Fatalf("the study: %s %d", res.Proto, res.StatusCode)
		}
		if _, err := io.ReadFull(res.Body, make([]byte, 1000)); err != nil {
			t.Fatal(err)
		}
		return res
	}
	a, b := start(ended), start(open)
	defer func() { _, _ = a.Body.Close(), b.Body.Close() }()
	if status, body := s.asKey("/nopacs.v1.StudyLinkService/RevokeStudyLink", `{"tenant":"`+s.tenant+`","id":"`+ended.Link.ID+`"}`); status != http.StatusOK {
		t.Fatalf("revoke: %d %s", status, body)
	}
	time.Sleep(16 * time.Second)
	whole, err := io.Copy(io.Discard, b.Body)
	if err != nil || whole < int64(len(parts))*39000-1000 {
		t.Errorf("the open link's stream: %d bytes, %v", whole, err)
	}
	if n, err := io.Copy(io.Discard, a.Body); err == nil || n >= whole {
		t.Errorf("the revoked link's stream: %d of %d bytes, %v; want it ended short, with an error", n, whole, err)
	}
}

// TestPackageLinkFromABlockedAddress guards the holder of a download package
// behind an address others share: once junk blocks the address, the package
// is still downloaded, while a token that is forged, and one that is not a
// token, are refused.
func TestPackageLinkFromABlockedAddress(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process and stores two studies over the network; left out under -short")
	}
	s := newStudyLinkSite(t)
	study := s.link("").Link.Study
	status, b := s.asKey("/nopacs.v1.DownloadService/CreatePackage", `{"tenant":"`+s.tenant+`","references":["`+study+`"]}`)
	var made struct {
		Parts []struct {
			URL string `json:"url"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(b, &made); status != http.StatusOK || err != nil || len(made.Parts) == 0 {
		t.Fatalf("CreatePackage: %d %s", status, b)
	}
	u, err := url.Parse(made.Parts[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	junk := func() siteAnswer {
		return s.send(http.MethodGet, "/packages/"+s.tenant+"/junk/1", "", nil)
	}
	blocked := false
	for range 40 {
		if a := junk(); a.status != http.StatusNotFound {
			blocked = true
			break
		}
	}
	if !blocked {
		t.Fatal("40 junk tokens did not block the address")
	}
	if a := s.send(http.MethodGet, u.Path, "", nil); a.status != http.StatusOK || len(a.body) == 0 {
		t.Errorf("a good package link from a blocked address: %d %.200s", a.status, a.body)
	}
	forged := "/packages/" + s.tenant + "/nopacspkg_" + "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB" + "/1"
	if a := s.send(http.MethodGet, forged, "", nil); a.status != http.StatusNotFound {
		t.Errorf("a forged package link from a blocked address: %d", a.status)
	}
}
