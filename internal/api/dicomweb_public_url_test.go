// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestDICOMwebNamesThePublicURL guards server.public-url: a study search's
// Retrieve URL and a series' BulkDataURIs name the configured address, with
// its path prefix, when it is set, and the address the request reached when
// it is not, so a server behind a reverse proxy can name the proxy's address.
func TestDICOMwebNamesThePublicURL(t *testing.T) {
	t.Parallel()
	w := newWebFixture(t)
	retrieve := func() string {
		t.Helper()
		got := results(t, w.get(t, "studies"))
		if len(got) == 0 {
			t.Fatal("no study")
		}
		return value(got[0], "00081190")
	}
	if got, want := retrieve(), w.s.url+"/tenants/lab1/dicom-web/studies/"; !strings.HasPrefix(got, want) {
		t.Fatalf("with no public URL, Retrieve URL %q, want under %q", got, want)
	}
	set := func(value string) error {
		_, err := w.f.as(local).settings.SetSetting(context.Background(), &v1.SetSettingRequest{
			Setting: &v1.Setting{Name: "server.public-url", Scope: installation(), Value: value}})
		return err
	}
	for _, bad := range []string{"archive.example.org", "ftp://a.example.org", "https://a.example.org/?x=1", "https://u:p@a.example.org", "https:///x", "https://a.example.org/#f"} {
		if err := set(bad); err == nil {
			t.Errorf("server.public-url %q was accepted", bad)
		}
	}
	if err := set("https://archive.example.org/nopacs/"); err != nil {
		t.Fatal(err)
	}
	// GetTenant answers the address too, for the peer panels of the clients.
	if res, err := w.f.as(local).tenants.GetTenant(context.Background(), &v1.GetTenantRequest{Name: "lab1"}); err != nil || res.GetServerPublicUrl() != "https://archive.example.org/nopacs" {
		t.Errorf("GetTenant names the public URL %q (%v), want the one set", res.GetServerPublicUrl(), err)
	}
	want := "https://archive.example.org/nopacs/tenants/lab1/dicom-web/studies/"
	if got := retrieve(); !strings.HasPrefix(got, want) {
		t.Errorf("Retrieve URL %q, want under %q", got, want)
	}
	bulk := 0
	for st, series := range w.studyUIDs() {
		for se := range series {
			for _, r := range results(t, w.get(t, "studies/"+st+"/series/"+se+"/metadata")) {
				for _, el := range r {
					if uri, ok := el["BulkDataURI"].(string); ok {
						bulk++
						if !strings.HasPrefix(uri, "https://archive.example.org/nopacs/tenants/lab1/dicom-web/") {
							t.Errorf("BulkDataURI %q does not name the public URL", uri)
						}
					}
				}
			}
		}
	}
	if bulk == 0 {
		t.Error("no BulkDataURI checked")
	}
	if status := w.get(t, "studies").status; status != http.StatusOK {
		t.Errorf("search status %d", status)
	}
}
