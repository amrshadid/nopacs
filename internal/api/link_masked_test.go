// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestMaskedKeyMakesNoLinkToAnInstanceAsReceived guards MakeLinks for a
// masked key on a series archived as received: refused for the whole series and
// for one instance of it named alone, as the masked key's own download is,
// while a plain reader gets the instance's link.
func TestMaskedKeyMakesNoLinkToAnInstanceAsReceived(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, [][]byte{corpusFile(t, "ct5n-2062.dcm")})
	path := a.seriesList(t)[0]
	held := a.held(t, path)
	if !held[0].Profile.IsZero() {
		t.Fatal("the instance was de-identified; the test needs one archived as received")
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	req := func(instance string) *v1.MakeLinksRequest {
		return &v1.MakeLinksRequest{Tenant: "lab1", PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series, InstanceId: instance}
	}
	for name, r := range map[string]*v1.MakeLinksRequest{"the series": req(""), "one instance": req(held[0].SOPInstanceUID)} {
		o := call(f.as(masked).data.MakeLinks, r)
		if o.code() != connect.CodePermissionDenied || o.message() != access.MessageMasked {
			t.Errorf("%s: %v, want permission denied with %q", name, o.err, access.MessageMasked)
		}
	}
	res := mustCall[*v1.MakeLinksResponse](t, "a reader's link", call(f.as(f.lab1Reader).data.MakeLinks, req(held[0].SOPInstanceUID)))
	if len(res.GetLinks()) != 1 {
		t.Errorf("a plain reader got %d links, want 1", len(res.GetLinks()))
	}
}
