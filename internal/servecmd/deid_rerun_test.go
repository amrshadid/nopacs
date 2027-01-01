// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/receive"
)

// described is a corpus file with a study description and a station name of
// its own, in UTF-8.
func described(t *testing.T, name, description string) stowPart {
	t.Helper()
	b, err := receive.RewriteFile(testdata(t, name), 0, func(ds *dataset.Dataset) error {
		for _, e := range []struct {
			at   tag.Tag
			vr   dataelem.VR
			text string
		}{{tag.New(0x0008, 0x0005), "CS", "ISO_IR 192"}, {tag.New(0x0008, 0x1030), "LO", description}, {tag.New(0x0008, 0x1010), "SH", "CT-ROOM-4"}} {
			if err := ds.SetTextValue(e.at, e.vr, e.text); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return stowPart{raw: b}
}

// descriptions are the study descriptions DICOMweb gives of the tenant's
// instances (PS3.18 10.4), read from the files in their storage, and how
// many instances have each.
func (s *stowSite) descriptions() map[string]int {
	s.t.Helper()
	get := func(path string) []map[string]struct{ Value []any } {
		req, _ := http.NewRequestWithContext(s.t.Context(), http.MethodGet, "http://"+s.listen+"/tenants/"+s.tenant+"/dicom-web/"+path, nil)
		req.Header.Set("Accept", "application/dicom+json")
		req.Header.Set("Authorization", "Bearer "+s.key)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			s.t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		body, _ := io.ReadAll(res.Body)
		var out []map[string]struct{ Value []any }
		if err := json.Unmarshal(body, &out); err != nil || res.StatusCode != http.StatusOK {
			s.t.Fatalf("GET %s: %d %v %s", path, res.StatusCode, err, body)
		}
		return out
	}
	out := map[string]int{}
	for _, study := range get("studies") {
		for _, in := range get("studies/" + study["0020000D"].Value[0].(string) + "/metadata") {
			text := ""
			if v := in["00081030"].Value; len(v) > 0 {
				text, _ = v[0].(string)
			}
			out[text]++
		}
	}
	return out
}

// TestAProfileRerunThroughTheServer guards a profile re-run with the server's
// own reviser, catalog and storage: files received under a version are
// unchanged by it, one with text outside the default repertoire among them;
// a version whose text list gained a term is counted by a preview that
// writes nothing, then cuts the term from the files that hold it, the rest of
// their text as it was, as DICOMweb reads them afterwards; and run again it
// changes nothing.
func TestAProfileRerunThroughTheServer(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process, stores over the network and runs jobs; left out under -short")
	}
	s := newSTOWSite(t, 1<<20)
	s.tenant = "deid1"
	post(t, s.hc, "/nopacs.v1.TenantService/CreateTenant", `{"name":"deid1","databaseType":"DATABASE_TYPE_SQLITE"}`)
	post(t, s.hc, "/nopacs.v1.StorageService/CreateStorage", `{"tenant":"deid1","storage":{"name":"main","directory":{"root":"fast","path":"main"}}}`)
	post(t, s.hc, "/nopacs.v1.AccessService/SetGrant", `{"keyId":"`+s.keyID+`","scope":{"tenant":"deid1"},"role":"ROLE_WRITER"}`)
	version := func(terms string) {
		t.Helper()
		post(t, s.hc, "/nopacs.v1.ProfileService/CreateProfileVersion", `{"tenant":"deid1","name":"research","document":{"bases":["annex-e/basic:2026d"],`+
			`"textLists":[{"name":"staff","version":1,"terms":[`+terms+`]}],"rules":[`+
			`{"name":"text","selector":{"keyword":"StudyDescription"},"action":{"clean":{"lists":["staff"]}}},`+
			`{"name":"station","selector":{"keyword":"StationName"},"action":{"hash":{}}}]}}`)
	}
	version(`"Vandersloot"`)
	post(t, s.hc, "/nopacs.v1.ReceiverService/CreateReceiver", `{"tenant":"deid1","receiver":{"name":"web","enabled":true,"storage":"main",`+
		`"quietPeriod":"5s","profile":{"name":"research","version":1},"stow":{"keyIds":["`+s.keyID+`"]}}}`)
	waitWithin(t, "the receiver to be up", 20*time.Second, func() bool {
		return bytes.Contains(post(t, s.hc, "/nopacs.v1.ReceiverService/ListReceivers", `{"tenant":"deid1"}`), []byte(`"RECEIVER_STATE_UP"`))
	})
	if status, body := s.store(s.key, "studies", described(t, "ct5n-2062.dcm", "CHEST Oyelaran"),
		described(t, "ct5n-2392.dcm", "Schädel nativ Oyelaran"), described(t, "ct5n-2693.dcm", "Schädel nativ")); status != http.StatusOK {
		t.Fatalf("the files were answered %d %s", status, body)
	}
	if n := s.waitArchived(); n != 3 {
		t.Fatalf("%d files archived, want 3", n)
	}
	received := map[string]int{"CHEST Oyelaran": 1, "Schädel nativ Oyelaran": 1, "Schädel nativ": 1}
	if got := s.descriptions(); !maps.Equal(got, received) {
		t.Fatalf("archived with %v, want %v", got, received)
	}
	// rerun runs a job of the version to its end and returns its tallies.
	rerun := func(version int, mode string) map[string]string {
		t.Helper()
		var made, now struct {
			Job struct {
				ID      string `json:"id"`
				State   string `json:"state"`
				Tallies []struct {
					Key   string `json:"key"`
					Count string `json:"count"`
				} `json:"tallies"`
			} `json:"job"`
		}
		if err := json.Unmarshal(post(t, s.hc, "/nopacs.v1.JobService/CreateJob", `{"tenant":"deid1","deid":{"mode":"`+mode+
			`","profile":"research","profileVersion":`+strconv.Itoa(version)+`,"reason":"a name to take out"}}`), &made); err != nil {
			t.Fatal(err)
		}
		waitWithin(t, "the re-run to end", 40*time.Second, func() bool {
			if err := json.Unmarshal(post(t, s.hc, "/nopacs.v1.JobService/GetJob", `{"tenant":"deid1","id":"`+made.Job.ID+`"}`), &now); err != nil {
				t.Fatal(err)
			}
			return strings.HasSuffix(now.Job.State, "_DONE") || strings.HasSuffix(now.Job.State, "_PARTIAL") || strings.HasSuffix(now.Job.State, "_FAILED")
		})
		out := map[string]string{}
		for _, tl := range now.Job.Tallies {
			if !strings.HasPrefix(tl.Key, "class|") && !strings.HasPrefix(tl.Key, "rerun|undecidable|") {
				out[tl.Key] = tl.Count
			}
		}
		if now.Job.State != "JOB_STATE_DONE" {
			t.Fatalf("the re-run ended %s with %v", now.Job.State, out)
		}
		return out
	}
	want := func(what string, got, want map[string]string, texts map[string]int) {
		t.Helper()
		if !maps.Equal(got, want) {
			t.Errorf("%s counted %v, want %v", what, got, want)
		}
		if now := s.descriptions(); !maps.Equal(now, texts) {
			t.Errorf("after %s the files read %v, want %v", what, now, texts)
		}
	}
	const run, preview = "DEID_JOB_MODE_RERUN", "DEID_JOB_MODE_RERUN_PREVIEW"
	want("the version that archived them", rerun(1, run), map[string]string{"rerun|unchanged": "3"}, received)
	version(`"Vandersloot","Oyelaran"`)
	want("a preview of the newer", rerun(2, preview), map[string]string{"rerun|would_change": "2", "rerun|element|00081030|clean": "2", "rerun|unchanged": "1"}, received)
	cut := map[string]int{"CHEST": 1, "Schädel nativ": 2}
	want("the newer", rerun(2, run), map[string]string{"rerun|revised": "2", "rerun|element|00081030|clean": "2", "rerun|unchanged": "1"}, cut)
	want("the newer again", rerun(2, run), map[string]string{"rerun|unchanged": "3"}, cut)
}
