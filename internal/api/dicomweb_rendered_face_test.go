// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestDICOMwebPicturesRefuseAMaskedKeyAHeadNotDefaced guards the face rule
// of a masked key's pictures: an MR image whose Body Part Examined is
// absent and a CT image of the HEAD, both archived de-identified and
// recorded as never defaced, are refused 403 by default, the body naming
// why and the two settings that change it, and audited as refused; an MR
// image of a KNEE, and the CT of the HEAD whose record holds 113102, are
// drawn; a plain reader is drawn each. Neither a masked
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
	defaced := reUID(t, withDefacedRecord(t, head), '5')
	a := receiveArchive(t, f, [][]byte{unnamed, head, knee, defaced})
	a.settle(t)
	db, err := sql.Open("sqlite", filepath.Join(f.data, "tenants", "lab1.db")+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, q := range []string{
		`INSERT INTO profile_versions (id, name, version, checksum, note, created_by_key, created, source, expanded) VALUES (1, 'plain', 1, '` + strings.Repeat("0", 64) + `', 'n', 'k', 0, x'01', x'01')`,
		`UPDATE instances SET profile_version_id = 1`,
		`UPDATE series SET as_received = 0`,
		`UPDATE studies SET as_received = 0`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	paths := map[string]string{
		"the MR without a body part": instancePath(uidsOfFile(t, unnamed)) + "/rendered",
		"the CT of the head":         instancePath(uidsOfFile(t, head)) + "/thumbnail",
		"the MR's series":            "studies/" + uidsOfFile(t, unnamed).studyUID + "/series/" + uidsOfFile(t, unnamed).seriesUID + "/rendered",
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
	for name, file := range map[string][]byte{"the MR of the knee": knee, "the CT of the head, defaced": defaced} {
		if got := web.get(t, http.MethodGet, webPath(instancePath(uidsOfFile(t, file))+"/rendered"), masked); got.status != http.StatusOK {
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

// withDefacedRecord returns MR_small or CT_small with a De-identification
// Method Code Sequence (0012,0064) of one item, code 113102 of DCM (PS3.16
// CID 7050), as defacing records it, written before Contrast/Bolus Agent
// (0018,0010): neither file has an element between them.
func withDefacedRecord(t *testing.T, file []byte) []byte {
	t.Helper()
	at := bytes.Index(file, []byte{0x18, 0x00, 0x10, 0x00, 'L', 'O'})
	if at < 0 {
		t.Fatal("the file has no Contrast/Bolus Agent in explicit VR")
	}
	var code []byte
	code = append(code, explicitShort(0x0008, 0x0100, "SH", []byte("113102"))...)
	code = append(code, explicitShort(0x0008, 0x0102, "SH", []byte("DCM "))...)
	code = append(code, explicitShort(0x0008, 0x0104, "LO", []byte("Clean Recognizable Visual Features"))...)
	item := binary.LittleEndian.AppendUint16(nil, 0xFFFE)
	item = binary.LittleEndian.AppendUint16(item, 0xE000)
	item = binary.LittleEndian.AppendUint32(item, uint32(len(code))) // #nosec G115 -- a test's small value.
	item = append(item, code...)
	out := append([]byte{}, file[:at]...)
	out = append(out, explicitLong(0x0012, 0x0064, "SQ", item)...)
	return append(out, file[at:]...)
}
