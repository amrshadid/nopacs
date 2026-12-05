// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// templateSetup is tenant t000 with a receiver, a profile that fills by
// template, three files held for want of a template (two of the device ACME
// Imaging Scan One, one of another) and the trial answer of a template that
// fits.
func templateSetup(f *fakeserver.Server) {
	deidSetup(f)
	f.CreateStorage("t000", &v1.Storage{Name: "main"})
	f.CreateReceiver("t000", &v1.Receiver{Name: "scanner1", Storage: "main", Type: &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{AeTitle: "ARCHIVE", Port: 11112}}})
	held := func(id, model string) {
		f.AddQuarantined("t000", &v1.QuarantinedFile{Id: id, Receiver: "scanner1", Reason: v1.QuarantineReason_QUARANTINE_REASON_DEID_FAILED,
			State: v1.QuarantineState_QUARANTINE_STATE_HELD, SizeBytes: 100, ContentKept: true, Details: map[string]string{"cause": causeNoTemplate},
			DeviceManufacturer: "ACME Imaging", DeviceModel: model, DeviceStation: "ST1"}, "")
	}
	held("q1", "Scan One")
	held("q2", "Scan One")
	held("q3", "Scan Two")
	px := &v1.TrialPixels{AtRisk: true, Rows: 480, Columns: 640, Rule: "by-device", Action: "redact_by_template",
		Regions:  []*v1.PixelRectangle{{X: 0, Y: 0, Width: 640, Height: 40}},
		Template: &v1.TrialPixelTemplate{Manufacturer: "ACME Imaging", Model: "Scan One", Rows: 480, Columns: 640}}
	f.SetTrialAnswer(&v1.TryProfileResponse{Results: []*v1.TrialResult{{Pixels: px}, {Pixels: px}}})
}

// withResearch makes the profile the previews run through.
func withResearch(t *testing.T, r *rig) {
	t.Helper()
	if _, err := r.m.c.client.Profiles.CreateProfileVersion(context.Background(), &v1.CreateProfileVersionRequest{Tenant: "t000", Name: "research",
		Document: &v1.ProfileDocument{Bases: []string{"annex-e/basic:2026d"}}}); err != nil {
		t.Fatal(err)
	}
}

// addRectangle types one rectangle into the open rectangle form: the four
// numbers, then the corner left at its first word.
func addRectangle(r *rig, x, y, w, h string) {
	for _, v := range []string{x, y, w, h} {
		r.typeText(v)
		r.key("enter")
	}
	r.key("enter")
}

// TestOutlineDrawsEachRectangleAndNamesTheOnesOutsideTheImage guards the text
// outline and its checks: a rectangle is drawn with its own mark inside a
// frame, two that meet show the meeting, and a rectangle outside the image,
// of no size or past the limit is named, never drawn.
func TestOutlineDrawsEachRectangleAndNamesTheOnesOutsideTheImage(t *testing.T) {
	rects := []*v1.PixelRectangle{{X: 0, Y: 0, Width: 640, Height: 40}, {X: 10, Y: 10, Width: 120, Height: 20}}
	out := strings.Join(templateOutline(rects, 480, 640), "\n")
	if !strings.Contains(out, "*") || strings.Count(out, "\n") < 3 {
		t.Fatalf("the outline of two meeting rectangles has no meeting mark:\n%s", out)
	}
	if p := rectsProblem(rects, 480, 640); p != "" {
		t.Fatalf("two rectangles inside the image: %s", p)
	}
	for name, bad := range map[string][]*v1.PixelRectangle{
		"outside":  {{X: 600, Y: 0, Width: 100, Height: 10}},
		"empty":    {{X: 0, Y: 0, Width: 0, Height: 10}},
		"past max": {{X: 0, Y: 0, Width: 70000, Height: 10}},
		"none":     nil,
	} {
		if rectsProblem(bad, 480, 640) == "" {
			t.Errorf("%s: a rectangle that does not fit was accepted", name)
		}
	}
	right := &v1.PixelRectangle{X: 10, Y: 10, Width: 100, Height: 20, FromRight: true, FromBottom: true}
	if boxOf(right, 480, 640).x0 != 530 || boxOf(right, 480, 640).y0 != 450 {
		t.Errorf("a rectangle measured from the bottom right is placed at %v", boxOf(right, 480, 640))
	}
}

// TestTemplateAddPreviewsOnSamplesBeforeItSaves guards the guided add from a
// held file: the device and size are read from the file and never typed, the
// template is saved only after a preview on samples that carries it as the
// candidate, and the save is followed by the held files of that device, whose
// release is previewed with the cause and the device as its filter.
func TestTemplateAddPreviewsOnSamplesBeforeItSaves(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, templateSetup)
		withResearch(t, r)
		r.key("enter", "enter", "z", "a", "right", "tab", "enter", "enter", "enter", "tab", "tab", "enter", "enter", "enter")
		r.expect("The device and the image size", "Read from held file q1", "ACME Imaging", "Scan One", "480", "640")
		r.key("enter", "enter", "enter", "enter", "enter", "enter")
		r.expect("Rectangles of ACME Imaging Scan One", "a template needs at least one rectangle")
		r.key("n")
		r.expect("not yet")
		r.key("a")
		addRectangle(r, "0", "0", "640", "40")
		r.expect("all 1 rectangle(s) lie inside the 640 by 480 image")
		r.key("o")
		r.expect("Outline of ACME Imaging Scan One")
		r.key("esc", "n")
		r.expect("Preview ACME Imaging Scan One", "2 held file(s) of this device wait for a template")
		if r.calls("CreatePixelTemplates") != 0 {
			t.Fatal("a template was saved before its preview")
		}
		r.key("tab", "tab", "tab", "tab", "enter", "enter", "enter")
		r.expect("Every sample fit; nothing is saved yet.", "held file q1", "held file q2", "matched")
		if r.calls("CreatePixelTemplates") != 0 {
			t.Fatal("the template was saved while its preview was only shown")
		}
		var try v1.TryProfileRequest
		lastRequest(t, r, "TryProfile", &try)
		if len(try.GetPixelTemplates()) != 1 || try.GetPixelTemplates()[0].GetModel() != "Scan One" || len(try.GetPixelTemplates()[0].GetRectangles()) != 1 ||
			len(try.GetQuarantineRecords()) != 2 || try.GetShowValues() {
			t.Fatalf("the preview asked %v, want the candidate template over the device's two held files, no values", &try)
		}

		r.key("enter")
		r.expect("Held files of this device", "template of ACME Imaging Scan One saved", "2 of ACME Imaging Scan One are held")
		reqs := r.fake.PixelTemplateRequests()
		if len(reqs) != 1 || len(reqs[0].GetTemplates()) != 1 || reqs[0].GetTemplates()[0].GetStation() != "ST1" || reqs[0].GetTemplates()[0].GetRows() != 480 {
			t.Fatalf("the template saved: %v", reqs)
		}

		r.key("p")
		r.expect("Decide the held files of this device")
		r.key("enter", "enter")
		var pre v1.DecideQuarantinedFilesRequest
		lastRequest(t, r, "DecideQuarantinedFiles", &pre)
		f := pre.GetFilter()
		if !pre.GetValidateOnly() || f.GetCause() != causeNoTemplate || f.GetDeviceManufacturer() != "ACME Imaging" || f.GetDeviceModel() != "Scan One" || f.GetDeviceStation() != "ST1" {
			t.Fatalf("the release preview asked %v, want validate only with the cause and the device", &pre)
		}
		r.expect("release 2 held files")
		r.typeText("t000")
		r.key("enter")
		r.expect("released 2 of 2 held files")
		files, err := r.m.c.client.Quarantine.ListQuarantinedFiles(context.Background(), &v1.ListQuarantinedFilesRequest{Tenant: "t000", State: v1.QuarantineState_QUARANTINE_STATE_HELD})
		if err != nil || len(files.GetFiles()) != 1 || files.GetFiles()[0].GetId() != "q3" {
			t.Fatalf("held after the release: %v, %v; want only q3, the other device's", files, err)
		}
	})
}

// TestTemplateSaveIsRefusedAfterAFailedPreviewUntilAskedTwice guards a preview
// where a sample did not fit: Save the template is not offered, Save anyway
// asks first naming the sample, and nothing is stored until it is confirmed.
func TestTemplateSaveIsRefusedAfterAFailedPreviewUntilAskedTwice(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		templateSetup(f)
		f.SetTrialAnswer(&v1.TryProfileResponse{Results: []*v1.TrialResult{{Pixels: &v1.TrialPixels{AtRisk: true, Rows: 480, Columns: 640, Rule: "by-device"}}}})
	})
	withResearch(t, r)
	r.key("enter", "enter", "z", "a", "right", "tab", "enter", "enter", "enter", "tab", "tab", "enter", "enter", "enter")
	r.key("enter", "enter", "enter", "enter", "enter", "enter", "a")
	addRectangle(r, "0", "0", "640", "40")
	r.key("n", "tab", "tab", "tab", "tab", "enter", "enter", "enter")
	r.expect("A sample did not fit; nothing is saved.", "no template fits")
	r.refuse("Save the template")
	r.key("down", "enter")
	r.expect("held file q1")
	if r.calls("CreatePixelTemplates") != 0 {
		t.Fatal("a template that did not fit was saved without asking")
	}
}

// TestTemplateChangePreviewsThenSendsOneUpdateWithTheEtag guards a change of
// the rectangles: it starts from the stored template, is previewed on samples
// first, and is sent as one UpdatePixelTemplate carrying the etag the list
// read, never as a delete and a create.
func TestTemplateChangePreviewsThenSendsOneUpdateWithTheEtag(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		templateSetup(f)
		f.AddPixelTemplate("t000", &v1.PixelTemplate{Manufacturer: "ACME Imaging", Model: "Scan One", Rows: 480, Columns: 640, Station: "ST1",
			Rectangles: []*v1.PixelRectangle{{X: 0, Y: 0, Width: 640, Height: 20}}})
	})
	withResearch(t, r)
	r.key("enter", "enter", "z")
	r.expect("Pixel templates of t000", "ACME Imaging", "Scan One")
	listed, err := r.m.c.client.Deid.ListPixelTemplates(context.Background(), &v1.ListPixelTemplatesRequest{Tenant: "t000"})
	if err != nil || len(listed.GetTemplates()) != 1 || listed.GetTemplates()[0].GetEtag() == "" {
		t.Fatalf("the template seeded: %v, %v", listed, err)
	}
	etag := listed.GetTemplates()[0].GetEtag()
	r.key("e")
	r.expect("Rectangles of ACME Imaging Scan One")
	r.key("e", "tab", "tab", "tab", "ctrl+u")
	r.typeText("40")
	r.key("enter", "enter")
	r.expect("0,0,640,40")
	r.key("n", "tab", "tab", "tab", "tab", "enter", "enter", "enter")
	r.expect("Every sample fit")
	if len(r.fake.PixelTemplateUpdates()) != 0 {
		t.Fatal("the change was sent before it was previewed")
	}
	r.key("enter")
	ups := r.fake.PixelTemplateUpdates()
	if len(ups) != 1 || ups[0].GetEtag() != etag || ups[0].GetTemplate().GetRectangles()[0].GetHeight() != 40 || len(ups[0].GetTemplate().GetRectangles()) != 1 {
		t.Fatalf("the updates sent: %v, want one carrying etag %s and the new height", ups, etag)
	}
	if r.calls("CreatePixelTemplates") != 0 || r.calls("DeletePixelTemplate") != 0 {
		t.Fatal("a change was made as a delete and a create")
	}
}

// TestTemplateChangeSaysThatItChangedSinceItWasOpened guards the etag of a
// template's change: another admin's change between the preview and the save
// is refused, the screen says the template changed since it was opened and
// offers no save anyway, and the stored template stays the other admin's.
func TestTemplateChangeSaysThatItChangedSinceItWasOpened(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		templateSetup(f)
		f.AddPixelTemplate("t000", &v1.PixelTemplate{Manufacturer: "ACME Imaging", Model: "Scan One", Rows: 480, Columns: 640, Station: "ST1",
			Rectangles: []*v1.PixelRectangle{{X: 0, Y: 0, Width: 640, Height: 20}}})
	})
	withResearch(t, r)
	r.key("enter", "enter", "z", "e", "e", "tab", "tab", "tab", "ctrl+u")
	r.typeText("40")
	r.key("enter", "enter")
	r.key("n", "tab", "tab", "tab", "tab", "enter", "enter", "enter")
	r.expect("Every sample fit")
	listed, err := r.m.c.client.Deid.ListPixelTemplates(context.Background(), &v1.ListPixelTemplatesRequest{Tenant: "t000"})
	if err != nil || len(listed.GetTemplates()) != 1 {
		t.Fatalf("the template seeded: %v, %v", listed, err)
	}
	other := listed.GetTemplates()[0]
	other.Rectangles = []*v1.PixelRectangle{{X: 0, Y: 0, Width: 640, Height: 60}}
	if _, err := r.m.c.client.Deid.UpdatePixelTemplate(context.Background(), &v1.UpdatePixelTemplateRequest{Tenant: "t000", Template: other, Etag: other.GetEtag()}); err != nil {
		t.Fatal(err)
	}
	r.key("enter")
	r.expect("changed since you opened it")
	r.refuse("Save anyway")
	kept, err := r.m.c.client.Deid.ListPixelTemplates(context.Background(), &v1.ListPixelTemplatesRequest{Tenant: "t000"})
	if err != nil || len(kept.GetTemplates()) != 1 || kept.GetTemplates()[0].GetRectangles()[0].GetHeight() != 60 {
		t.Fatalf("the stored template is %v, %v; want the other admin's height 60", kept, err)
	}
}

// TestTemplateRemovePreviewSaysWhereItIsInForceAndAsksForTheModel guards the removal:
// the screen says what the template does today and what holds files for
// want of one, the model must be typed exactly, and the delete carries the
// station of the template under the cursor.
func TestTemplateRemovePreviewSaysWhereItIsInForceAndAsksForTheModel(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		templateSetup(f)
		f.AddPixelTemplate("t000", &v1.PixelTemplate{Manufacturer: "ACME Imaging", Model: "Scan One", Rows: 480, Columns: 640, Station: "ST1",
			Rectangles: []*v1.PixelRectangle{{X: 0, Y: 0, Width: 640, Height: 20}}})
	})
	r.key("enter", "enter", "z", "d")
	r.expect("Delete the template of ACME Imaging Scan One", "no_pixel_template")
	r.typeText("Scan")
	r.key("enter")
	r.expect("not done: type Scan One exactly")
	if r.calls("DeletePixelTemplate") != 0 {
		t.Fatal("a removal was sent with the model half typed")
	}
	r.typeText(" One")
	r.key("enter")
	var del v1.DeletePixelTemplateRequest
	lastRequest(t, r, "DeletePixelTemplate", &del)
	if del.GetStation() != "ST1" || del.GetRows() != 480 {
		t.Fatalf("the delete sent %v, want the template's own key with its station", &del)
	}
	r.expect("no pixel template yet")
}

// TestTemplateHeldFilesPreviewThenReleaseOnlyThatDevice guards h on a
// template: the release is counted first with the cause and the template's
// device as the filter, so the file of another device stays held.
func TestTemplateHeldFilesPreviewThenReleaseOnlyThatDevice(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		templateSetup(f)
		f.AddPixelTemplate("t000", &v1.PixelTemplate{Manufacturer: "ACME Imaging", Model: "Scan One", Rows: 480, Columns: 640, Station: "ST1",
			Rectangles: []*v1.PixelRectangle{{X: 0, Y: 0, Width: 640, Height: 20}}})
	})
	r.key("enter", "enter", "z", "enter")
	r.expect("Pixel template of Scan One", "2 held for want of a template")
	r.key("h")
	r.key("enter", "enter")
	var pre v1.DecideQuarantinedFilesRequest
	lastRequest(t, r, "DecideQuarantinedFiles", &pre)
	if !pre.GetValidateOnly() || pre.GetFilter().GetDeviceModel() != "Scan One" || pre.GetFilter().GetCause() != causeNoTemplate {
		t.Fatalf("the preview asked %v", &pre)
	}
	r.expect("release 2 held files")
	r.typeText("t000")
	r.key("enter")
	r.expect("released 2 of 2 held files")
}

// TestTemplateKeysFollowTheRoleAndTheMask guards who is offered what: an
// operator reads templates and previews them but is offered no add, change or
// remove; an admin is offered all; a masked key reads the list and is offered
// no change.
func TestTemplateKeysFollowTheRoleAndTheMask(t *testing.T) {
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_OPERATOR}}, templateSetup)
	r.key("z")
	r.expect("Pixel templates of t000")
	helpOf(r, "Pixel templates of t000")
	r.refuse("add a template from a sample", "change the rectangles")

	r = openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}}, templateSetup)
	r.key("z")
	helpOf(r, "Pixel templates of t000")
	r.expect("add from a sample", "change the rectangles", "remove")

	r = openKeyTenant(t, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(templateSetup))
	r.key("z")
	helpOf(r, "Pixel templates of t000")
	r.refuse("add from a sample", "change the rectangles")
}

// TestTemplateSaveIsOneConfirmWhenEverySampleFits guards the other side of the
// double question: when no sample failed the template is saved by the first
// choice of Save, with no second question.
func TestTemplateSaveIsOneConfirmWhenEverySampleFits(t *testing.T) {
	r := newRig(t, 120, 40, templateSetup)
	withResearch(t, r)
	r.key("enter", "enter", "z", "a", "right", "tab", "enter", "enter", "enter", "tab", "tab", "enter", "enter", "enter")
	r.key("enter", "enter", "enter", "enter", "enter", "enter", "a")
	addRectangle(r, "0", "0", "640", "40")
	r.key("n", "tab", "tab", "tab", "tab", "enter", "enter", "enter")
	r.expect("Every sample fit")
	r.refuse("Save anyway")
	r.key("enter")
	if r.calls("CreatePixelTemplates") != 1 {
		t.Fatalf("one confirm saved %d templates, want 1", r.calls("CreatePixelTemplates"))
	}
}
