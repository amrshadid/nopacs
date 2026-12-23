// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestDownloadNeedReadsThePathValues guards the requirement of the plain
// HTTP download as the server computes it per request: reader on the
// tenant the path value names, reader on the installation when the server
// left that value empty (a name that is not a tenant's), the series' path as
// the object with an invalid label written "invalid", and the Range header
// and the window recorded only as given or not, never the instance id.
func TestDownloadNeedReadsThePathValues(t *testing.T) {
	t.Parallel()
	const uid = "1.2.826.0.1.3680043.8.498.1"
	req := func(tenant, patient, query, rng string) (access.Requirement, access.Request) {
		r := httptest.NewRequest("GET", "/x?"+query, nil)
		if rng != "" {
			r.Header.Set("Range", rng)
		}
		for k, v := range map[string]string{"tenant": tenant, "patient": patient, "study": "E01", "series": "T1", "instance": uid} {
			r.SetPathValue(k, v)
		}
		return api.DownloadNeed(r)
	}
	need, f := req("lab1", "S01", "offset=0&length=10", "bytes=0-")
	if need != access.OnTenant("lab1", master.RoleReader) {
		t.Errorf("a download needs %+v, want reader on lab1", need)
	}
	if f.Object != "S01/E01/T1" || f.Details["range"] != "true" || f.Details["window"] != "true" || f.Details["instance"] != "present" {
		t.Errorf("facts %+v", f)
	}
	for k, v := range f.Details {
		if strings.Contains(v, uid) {
			t.Errorf("the detail %s holds the instance id", k)
		}
	}
	need, f = req("", "S%2F01", "", "")
	if need != access.OnInstallation(master.RoleReader) {
		t.Errorf("a download with no valid tenant needs %+v, want reader on the installation", need)
	}
	if f.Object != "invalid/E01/T1" || f.Details["range"] != "false" || f.Details["window"] != "false" {
		t.Errorf("facts of a hostile path %+v", f)
	}
	if !strings.HasPrefix(api.DownloadPattern, "GET /tenants/{tenant}/") {
		t.Errorf("the pattern is %q", api.DownloadPattern)
	}
}

// TestDownloadNeedRecordsTheDownloadThatMadeTheRead guards the audit mark of
// the reads a download of the command line makes: the plain HTTP download and
// the DICOMweb retrieve record the id the Nopacs-Download header carries as
// the detail "download", and a value that is not an id (text of a caller's
// choosing, too long, with a space) is left out of the entry, never refused.
func TestDownloadNeedRecordsTheDownloadThatMadeTheRead(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ header, want string }{
		{"dl-2026.12_ab", "dl-2026.12_ab"},
		{"", ""},
		{"two words", ""},
		{"a<script>", ""},
		{strings.Repeat("a", 65), ""},
	} {
		r := httptest.NewRequest("GET", "/x", nil)
		if c.header != "" {
			r.Header.Set(api.DownloadHeader, c.header)
		}
		for k, v := range map[string]string{"tenant": "lab1", "patient": "S01", "study": "E01", "series": "T1", "instance": "1.2.3", "rest": "studies"} {
			r.SetPathValue(k, v)
		}
		_, plain := api.DownloadNeed(r)
		_, web := api.DICOMwebNeed(r)
		for name, f := range map[string]access.Request{"plain download": plain, "DICOMweb retrieve": web} {
			if got := f.Details["download"]; got != c.want {
				t.Errorf("%s with header %q records %q, want %q", name, c.header, got, c.want)
			}
		}
	}
}
