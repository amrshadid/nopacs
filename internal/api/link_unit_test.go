// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestWithoutLinkReadsTheQueryAsTheServerDoes guards that a link's query is
// read one way: the part whose key is "link" as sent is the link and is
// dropped before the window is read; a key that only decodes to "link", or
// merely holds it, is left for windowOf to refuse.
func TestWithoutLinkReadsTheQueryAsTheServerDoes(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"":                             "",
		"link=T":                       "",
		"offset=0&length=4&link=T":     "offset=0&length=4",
		"link=T&offset=0&length=4":     "offset=0&length=4",
		"link":                         "",
		"%6Cink=T":                     "%6Cink=T",
		"xlink=T&linked=U":             "xlink=T&linked=U",
		"offset=0&link=T&length=4&x=1": "offset=0&length=4&x=1",
	} {
		if got := withoutLink(raw); got != want {
			t.Errorf("withoutLink(%q) = %q, want %q", raw, got, want)
		}
		if got := hasLink(raw); got != (raw != want) {
			t.Errorf("hasLink(%q) = %v", raw, got)
		}
	}
	if _, err := windowOf(withoutLink("%6Cink=T")); fault.KindOf(err) != fault.Invalid {
		t.Errorf("an encoded link key reached the window as %v, want refused", err)
	}
}

// TestLinkInstanceAndBytes guards the handler's two comparisons of a link:
// another instance of its series is refused as the check refuses (Denied),
// and its instance answered with other bytes than it was made for (a
// replace or an edit since) is not found.
func TestLinkInstanceAndBytes(t *testing.T) {
	t.Parallel()
	in := tenant.SeriesInstance{SOPInstanceUID: "1.2.3", ArchivedSHA256: tenant.SHA256{1, 2, 3}}
	l := access.Link{Target: access.LinkTarget{Instance: "1.2.3", SHA256: in.ArchivedSHA256.String()}}
	if err := linkInstance(l, "1.2.3"); err != nil {
		t.Errorf("its own instance: %v", err)
	}
	if err := linkInstance(l, "1.2.4"); fault.KindOf(err) != fault.Denied || fault.Message(err) != access.MessageDenied {
		t.Errorf("another instance: %v, want Denied", err)
	}
	if err := linkBytes(l, in); err != nil {
		t.Errorf("its own bytes: %v", err)
	}
	replaced := in
	replaced.ArchivedSHA256 = tenant.SHA256{9}
	if err := linkBytes(l, replaced); fault.KindOf(err) != fault.NotFound || fault.Message(err) != messageNoDownload {
		t.Errorf("bytes replaced since: %v, want NotFound", err)
	}
}

// TestDirectFallsBackToTheServer guards when a link's fetch may go to the
// storage itself and when it is served through the server instead: only an
// instance archived de-identified, not damaged and whole in its object,
// found online, at its length, on its own storage, with the archive's
// digest whenever the storage keeps one.
func TestDirectFallsBackToTheServer(t *testing.T) {
	t.Parallel()
	sum := tenant.SHA256{7, 7, 7}
	good := tenant.SeriesInstance{Profile: tenant.ProfileRef{Name: "research", Version: 1}, Length: 100, ArchivedSHA256: sum}
	if !directInstance(good) {
		t.Fatal("a de-identified whole instance is refused")
	}
	asReceived := good
	asReceived.Profile = tenant.ProfileRef{}
	damaged := good
	damaged.Damaged = true
	packed := good
	packed.Offset = 10
	for name, in := range map[string]tenant.SeriesInstance{"as received": asReceived, "damaged": damaged, "inside a larger object": packed} {
		if directInstance(in) {
			t.Errorf("%s: may go direct", name)
		}
	}

	info := blob.Info{Size: 100, State: blob.Online}
	primary := checkedread.Opened{Storage: "main"}
	if !directObject(good, info, primary) {
		t.Fatal("the primary's online object of the instance's length is refused")
	}
	withDigest := info
	withDigest.SHA256, withDigest.HasSHA256 = [32]byte(sum), true
	if !directObject(good, withDigest, primary) {
		t.Error("the primary's object with the archive's digest is refused")
	}
	other := info
	other.SHA256, other.HasSHA256 = [32]byte{1}, true
	cold := info
	cold.State = blob.Archived
	short := info
	short.Size = 99
	for name, c := range map[string]struct {
		info   blob.Info
		opened checkedread.Opened
	}{
		"a replica":                     {info, checkedread.Opened{Storage: "copy", Replica: true}},
		"another file than the catalog": {other, primary},
		"a cold tier":                   {cold, primary},
		"another length":                {short, primary},
	} {
		if directObject(good, c.info, c.opened) {
			t.Errorf("%s: may go direct", name)
		}
	}
}

// TestLinkAnswersAreNotCached guards that a link's answer tells every cache
// not to keep it, and an answer to a key does not.
func TestLinkAnswersAreNotCached(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	setLinkCaching(w.Header(), true)
	if got := w.Header().Get("Cache-Control"); !strings.Contains(got, "no-store") || !strings.Contains(got, "private") {
		t.Errorf("a link's answer: Cache-Control %q", got)
	}
	w = httptest.NewRecorder()
	setLinkCaching(w.Header(), false)
	if got := w.Header().Get("Cache-Control"); got != "" {
		t.Errorf("a key's answer: Cache-Control %q", got)
	}
}
