// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"regexp"
	"testing"

	"github.com/amrshadid/nopacs/internal/version"
)

// TestOwnImplementationIdentityWithEchoscu guards the identity a receiver
// gives in its A-ASSOCIATE-AC (PS3.7 D.3.3.2), read by dcmtk's echoscu: the
// archive's own implementation class UID and version name, not the DICOM
// library's, so a peer's logs say which program answered.
func TestOwnImplementationIdentityWithEchoscu(t *testing.T) {
	echoscu := tool(t, "echoscu")
	s := listen(t, row(), nopSink{}, nil)
	out, err := command(t, echoscu, "-d", "-aet", "SCANNER", "-aec", "ARCHIVE", s.host, s.port).CombinedOutput()
	if err != nil {
		t.Fatalf("echoscu: %v\n%s", err, out)
	}
	uid := regexp.MustCompile(`Their Implementation Class UID:[ \t]+(\S+)`).FindSubmatch(out)
	name := regexp.MustCompile(`Their Implementation Version Name:[ \t]+(\S+)`).FindSubmatch(out)
	if uid == nil || string(uid[1]) != version.ImplementationClassUID {
		t.Errorf("echoscu read the class UID %q, want %s", uid, version.ImplementationClassUID)
	}
	if name == nil || string(name[1]) != version.ImplementationVersionName() {
		t.Errorf("echoscu read the version name %q, want %s", name, version.ImplementationVersionName())
	}
	if t.Failed() {
		t.Logf("echoscu said:\n%s", out)
	} else {
		t.Logf("echoscu read %s and %s", uid[1], name[1])
	}
}
