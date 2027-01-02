// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestServeFoldsOnlyTheSameRead guards on the real server what a caller's
// mark (Nopacs-Refresh) hides: nothing but reads of the very same request.
// Searches for three patients, whose entries are the same because an entry
// leaves the values out, have an entry each, and three of the third more
// have none yet; an instance's header, which is data of a file, has one
// every time it is read.
func TestServeFoldsOnlyTheSameRead(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process; left out under -short")
	}
	s := newSTOWSite(t, 1<<20)
	if status, body := s.store(s.key, "studies/"+ctStudyUID, stowPart{raw: testdata(t, ctStudy[0])}); status != http.StatusOK {
		t.Fatalf("storing: %d %s", status, body)
	}
	if n := s.waitArchived(); n != 1 {
		t.Fatalf("archived %d, want 1", n)
	}
	marked := func(procedure, body string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://local"+procedure, strings.NewReader(body))
		req.Header.Set("Content-Type", jsonType)
		req.Header.Set("Nopacs-Refresh", "1")
		resp, err := s.hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if b, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", procedure, resp.StatusCode, b)
		}
	}
	const search, header = "/nopacs.v1.SearchService/Search", "/nopacs.v1.MetadataService/GetInstanceMetadata"
	for _, name := range []string{"SMITH", "JONES", "DOE", "DOE", "DOE", "DOE"} {
		marked(search, `{"tenant":"`+s.tenant+`","level":"SEARCH_LEVEL_SERIES","query":"PatientID = \"`+name+`\""}`)
	}
	inst := instanceUnder(t, s.storage, s.patientsOf(s.tenant)[0])
	for range 3 {
		marked(header, dataReads(s.tenant, inst)[7][1])
	}
	// The writer takes the entries at its interval.
	count := map[string]int{}
	waitBody(t, "the entries of the reads", func() bool {
		var page struct {
			Entries []struct {
				Method string `json:"method"`
			} `json:"entries"`
		}
		if err := json.Unmarshal(post(t, s.hc, "/nopacs.v1.AuditService/ListAuditEntries", `{"scope":{"tenant":"`+s.tenant+`"},"pageSize":200}`), &page); err != nil {
			t.Fatal(err)
		}
		clear(count)
		for _, e := range page.Entries {
			count[e.Method]++
		}
		return count[header] >= 3
	})
	if count[search] != 3 || count[header] != 3 {
		t.Errorf("%d entries of searches for three patients and %d of three reads of a header, want 3 and 3", count[search], count[header])
	}
}
