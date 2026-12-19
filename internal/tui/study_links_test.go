// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// studyLinksSetup is a tenant with a catalog and two study links: one open
// and one that expired.
func studyLinksSetup(f *fakeserver.Server) {
	catalogSetup(f)
	f.AddStudyLink("t000", &v1.StudyLink{Id: "slink_old", State: v1.StudyLinkState_STUDY_LINK_STATE_EXPIRED, Study: "pat-a/stu-1", StudyUid: "2.25.7",
		CreateTime: timestamp(-30), ExpireTime: timestamp(-2), KeyId: "k1"})
	f.AddStudyLink("t000", &v1.StudyLink{Id: "slink_now", State: v1.StudyLinkState_STUDY_LINK_STATE_OPEN, Study: "pat-a/stu-1", StudyUid: "2.25.7",
		CreateTime: timestamp(-1), ExpireTime: timestamp(24), KeyId: "k1", Description: "second opinion"})
}

// openStudyLinks opens the first tenant at a size as a reader's key, the role
// that makes links, and goes to its study links by their words.
func openStudyLinks(t *testing.T, w, h int) *rig {
	t.Helper()
	r := newKeyRig(t, w, h, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, studyLinksSetup)
	r.key("enter", "enter")
	r.expect("Tenant t000")
	r.key("/")
	r.typeText("t000 study links")
	r.key("enter")
	r.expect("Study links of t000", "slink_now", "open", "slink_old", "expired")
	return r
}

// TestStudyLinkIsMadeForAPickedStudyAndDrawnOnce guards the form of a study
// link: without a study nothing is asked of the server, the study is picked
// from the catalog, the request names it with its lifetime, and the link is
// drawn once on a screen of its own, never in the command shown beside it nor
// on the list it goes back to.
func TestStudyLinkIsMadeForAPickedStudyAndDrawnOnce(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := openStudyLinks(t, w, h)
		r.key("a")
		r.submit()
		r.expectWhole("pick the study the link opens")
		if r.calls("CreateStudyLink") != 0 {
			t.Fatal("the server was asked with no study picked")
		}
		r.focus("Study")
		r.key("enter")
		r.expect("pat-a")
		r.key("right")
		r.expect("Pick a study of t000", "stu-1")
		r.key("enter")
		r.put("Lifetime", "2d")
		r.put("Description", "for a colleague")
		r.submit()
		r.expect("Study link slink0001", "only time the link is shown")
		r.expectWhole("/study-links/t000/nopacslink_fake0001/dicom-web")
		req, _ := r.fake.LastRequest("/nopacs.v1.StudyLinkService/CreateStudyLink").(*v1.CreateStudyLinkRequest)
		if r.calls("CreateStudyLink") != 1 || req.GetStudy() != "pat-a/stu-1" || req.GetLifetime().AsDuration() != 48*time.Hour || req.GetDescription() != "for a colleague" {
			t.Fatalf("the link asked for: %v", req)
		}
		r.expect("$ nopacs study link show t000 slink0001")
		r.key("esc")
		r.expect("Study links of t000", "slink0001")
		r.refuse("nopacslink_")
	})
}

// TestStudyLinkIsRevokedAfterItsIdIsTyped guards the revoke: nothing is sent
// until the id is typed, the link's screen is read again so it shows at once,
// and a link that has ended is not revoked.
func TestStudyLinkIsRevokedAfterItsIdIsTyped(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := openStudyLinks(t, w, h)
		r.key("enter")
		r.expect("Study link slink_now", "$ nopacs study link show t000 slink_now")
		r.expectWhole("second opinion")
		r.key("r")
		r.expect("Revoke study link slink_now", "$ nopacs study link revoke t000 slink_now --yes")
		r.key("enter")
		r.expect("not done: type slink_now exactly")
		if r.calls("RevokeStudyLink") != 0 {
			t.Fatal("a link was revoked with no id typed")
		}
		r.typeText("slink_now")
		r.key("enter")
		if r.calls("RevokeStudyLink") != 1 {
			t.Fatal("the revoke was not sent")
		}
		r.expect("Study link slink_now", "revoked")
		r.key("r")
		r.expect("study link slink_now is revoked already")
		r.key("esc", "down", "r")
		r.expect("study link slink_old is expired already")
		if r.calls("RevokeStudyLink") != 1 {
			t.Fatal("an ended link was revoked")
		}
	})
}

// TestLocalOperatorIsOfferedNoStudyLinkKeys guards the list for the one caller
// that holds no key a link could belong to: it reads the links and is offered
// neither making nor revoking.
func TestLocalOperatorIsOfferedNoStudyLinkKeys(t *testing.T) {
	r := newRig(t, 120, 40, studyLinksSetup)
	r.key("enter", "enter")
	r.key("/")
	r.typeText("t000 study links")
	r.key("enter")
	r.expect("Study links of t000", "slink_now")
	r.refuse("make a link")
	r.key("a")
	r.refuse("Make a study link in t000")
}
