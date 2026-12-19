// SPDX-License-Identifier: Apache-2.0

package secret_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/secret"
)

// TestHoldsCredential guards the look at a text before it is written down: a
// key or a link's token is found wherever it stands, in any case, and however
// many times it was percent-encoded, with a malformed escape before it too;
// a text that stays encoded is held to hide one; and what the server's own
// paths and a person's words hold is not taken for one.
func TestHoldsCredential(t *testing.T) {
	t.Parallel()
	tail := strings.Repeat("aB3-", 11)[:secret.LinkTokenLength]
	encoded := func(s string, times int) string {
		for range times {
			s = strings.ReplaceAll(url.PathEscape(s), "n", "%6e")
		}
		return s
	}
	for name, s := range map[string]string{
		"a key": "nopacs_id_" + tail, "a study link": "/x/" + secret.StudyLinkPrefix + tail + "/y", "a package link": secret.PackageLinkPrefix + tail,
		"in capitals": strings.ToUpper(secret.StudyLinkPrefix) + tail, "cut short": secret.StudyLinkPrefix + "a",
		"encoded once": encoded(secret.StudyLinkPrefix+tail, 1), "encoded twice": encoded(secret.StudyLinkPrefix+tail, 2),
		"twice, as a viewer sends it": "%256eopacslink_" + tail, "encoded five times": encoded(secret.PackageLinkPrefix+tail, 5),
		"encoded without end": encoded("nothing", 20), "after a malformed escape": "%zz%" + encoded(secret.StudyLinkPrefix+tail, 1),
	} {
		if !secret.HoldsCredential(s) || !secret.MayHoldCredential(s) {
			t.Errorf("%s is not seen in %q", name, s)
		}
	}
	for _, s := range []string{"", "/", "/nopacs.v1.StudyLinkService/CreateStudyLink", "100%", "%zz", "a%20b", "PatientName", "1.2.826.0.1.3680043.8.498.99.12345678901234567890123456789012",
		"a-description-of-some-length-with-dashes-"} {
		if secret.HoldsCredential(s) || secret.MayHoldCredential(s) {
			t.Errorf("%q is taken for a credential", s)
		}
	}
	// A package's token made before it had a prefix: only a text the server
	// gives no meaning to is judged by it.
	for name, s := range map[string]string{"whole": tail, "in a path": "/a.b/" + tail, "encoded": "%61" + tail[1:], "with more": tail + "x"} {
		if !secret.MayHoldCredential(s) || secret.HoldsCredential(s) {
			t.Errorf("a token without a prefix, %s: %v and %v, want it seen by the wider look alone", name, secret.MayHoldCredential(s), secret.HoldsCredential(s))
		}
	}
}

// TestLinkSecretShaped guards the form of a link's secret, which alone lets a
// token be looked up from a blocked address.
func TestLinkSecretShaped(t *testing.T) {
	t.Parallel()
	good := strings.Repeat("aZ9-_", 9)[:secret.LinkTokenLength]
	if !secret.LinkSecretShaped(good) {
		t.Errorf("%q is refused", good)
	}
	for _, s := range []string{"", good[1:], good + "a", good[:42] + "=", good[:42] + "/", good[:42] + " ", strings.Repeat("\xc3\xa9", 21) + "a"} {
		if secret.LinkSecretShaped(s) {
			t.Errorf("%q passes", s)
		}
	}
}
