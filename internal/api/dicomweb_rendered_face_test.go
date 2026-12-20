// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// headSeriesFiles renders the synthetic head series spec lays out as the
// bytes of Part 10 files, slice by slice, as a scanner would send them.
func headSeriesFiles(t *testing.T, spec testkit.HeadSpec) [][]byte {
	t.Helper()
	series, err := testkit.HeadSeries(spec)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	for _, ds := range series {
		path := filepath.Join(t.TempDir(), "slice.dcm")
		if err := testkit.WriteDataset(path, ds); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path) // #nosec G304 -- a file this test just wrote.
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}

// TestDICOMwebPicturesRefuseAMaskedKeyAHeadNotDefaced guards the face rule
// of a masked key's pictures: an MR image whose Body Part Examined is
// absent and a CT image of the HEAD, both archived de-identified and
// recorded as never defaced, are refused 403 by default, the body naming
// why and the two settings that change it, and audited as refused; an MR
// image of a KNEE, and a slice of a head series a receiver defaced, whose
// record holds 113102, are drawn; a plain reader is drawn each. Neither a masked
// admin, even of the installation, told why, nor the tenant's own admin may
// allow such pictures; once the
// installation's admin sets deface.masked-pictures on the tenant, the masked
// key is drawn both.
func TestDICOMwebPicturesRefuseAMaskedKeyAHeadNotDefaced(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	unnamed := corpusFile(t, "MR_small.dcm")
	head := withBodyPart(t, corpusFile(t, "CT_small.dcm"), "HEAD")
	knee := reUID(t, withBodyPart(t, corpusFile(t, "MR_small.dcm"), "KNEE"), '3')
	// The defaced head is a synthetic head series a receiver set to deface
	// removes the face of, which records code 113102 in each archived header
	// (PS3.15 E.3.2); the files of the other receiver are not defaced.
	spec := testkit.DefaultHead()
	spec.Slices = 100
	headSeries := headSeriesFiles(t, spec)
	defaced := headSeries[0]
	deid := f.deidReceiver(t, "deid1", 11121, basicDocument())
	deidFace := f.deidReceiver(t, "deid2", 11122, basicDocument(), func(r *v1.Receiver) { r.Deface = v1.DefaceMode_DEFACE_MODE_ON })
	a := receiveArchiveAt(t, f, deid, [][]byte{unnamed, head, knee})
	a.send(t, deidFace, headSeries...)
	a.settle(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	archivedUnnamed := f.archivedUIDs(t, unnamed)
	paths := map[string]string{
		"the MR without a body part": instancePath(archivedUnnamed) + "/rendered",
		"the CT of the head":         instancePath(f.archivedUIDs(t, head)) + "/thumbnail",
		"the MR's series":            "studies/" + archivedUnnamed.studyUID + "/series/" + archivedUnnamed.seriesUID + "/rendered",
	}
	for name, rest := range paths {
		got := web.get(t, http.MethodGet, webPath(rest), masked)
		if got.status != http.StatusForbidden {
			t.Errorf("%s, masked: %d %q, want 403", name, got.status, clipBody(got.body))
			continue
		}
		for _, s := range []string{"Body Part Examined (0018,0015)", "113102", "can show the face", "setting deface)", "deface.masked-pictures true"} {
			if !strings.Contains(string(got.body), s) {
				t.Errorf("%s, masked: the refusal %q does not say %q", name, clipBody(got.body), s)
			}
		}
		id := got.header.Get(api.RequestIDHeader)
		if en := entriesOf(f.tenantLog("lab1"), id); len(en) != 1 || en[0].Outcome != master.OutcomeRefused || !strings.Contains(en[0].Reason, "the face") {
			t.Errorf("%s, masked: the refusal is audited as %+v, want one refused entry with its reason", name, en)
		}
		if plain := web.get(t, http.MethodGet, webPath(rest), f.lab1Reader); plain.status != http.StatusOK {
			t.Errorf("%s, plain reader: %d %q", name, plain.status, clipBody(plain.body))
		}
	}
	for name, file := range map[string][]byte{"the MR of the knee": knee, "a slice of the head series, defaced": defaced} {
		if got := web.get(t, http.MethodGet, webPath(instancePath(f.archivedUIDs(t, file))+"/rendered"), masked); got.status != http.StatusOK {
			t.Errorf("%s, masked: %d %q, want 200", name, got.status, clipBody(got.body))
		}
	}

	set := func(as caller, scope *v1.Scope) outcome {
		return call(f.as(as).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: settings.DefaceMaskedPictures, Scope: scope, Value: "true"}})
	}
	maskedInstallationAdmin, _ := f.maskedKey(onInstallation(master.RoleAdmin))
	for _, scope := range []*v1.Scope{installation(), tenantScope("lab1")} {
		if o := set(maskedInstallationAdmin, scope); o.code() != connect.CodePermissionDenied || !strings.Contains(o.err.Error(), "pictures of heads not defaced") {
			t.Errorf("a masked admin of the installation set %s on %v: %v", settings.DefaceMaskedPictures, scope, o.err)
		}
	}
	maskedAdmin, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	for name, as := range map[string]caller{"a masked admin of the tenant": maskedAdmin, "the tenant's admin": f.lab1Admin} {
		if o := set(as, tenantScope("lab1")); o.code() != connect.CodePermissionDenied {
			t.Errorf("%s set %s: %v", name, settings.DefaceMaskedPictures, o.err)
		}
	}
	f.setSetting(tenantScope("lab1"), settings.DefaceMaskedPictures, "true")
	for name, rest := range paths {
		if got := web.get(t, http.MethodGet, webPath(rest), masked); got.status != http.StatusOK {
			t.Errorf("%s, masked, with %s true: %d %q, want 200", name, settings.DefaceMaskedPictures, got.status, clipBody(got.body))
		}
	}
}
