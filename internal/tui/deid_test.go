package tui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// deidSetup is tenant t000 with the report the next refresh makes: three
// elements no rule named, one of a private creator the server withheld, from a
// run that could not read one series.
func deidSetup(f *fakeserver.Server) {
	addTenants(f, 1)
	f.SetCoverageRefresh("t000", &v1.CoverageReport{SeriesRead: 4, SeriesSkipped: 1, Instances: 40, InstancesRecorded: 38, DistinctElements: 3},
		[]*v1.CoverageElement{
			{Tag: "0008,0080", Vr: "LO", Instances: 40, Occurrences: 40},
			{Tag: "0029,xx10", Vr: "LO", PrivateCreator: "ACME CSA", Instances: 12, Occurrences: 24},
			{Tag: "0029,xx11", Vr: "UN", CreatorWithheld: true, Instances: 3, Occurrences: 3},
		})
}

// TestCoverageShowsTheReportAndRefreshAsksFirst guards the coverage screen: with
// no report it says so and how to build one; the refresh asks before it queues
// the job, sends the request the command sends, and the report that follows is
// drawn with its elements, a withheld creator as such, and a partial run said to
// be partial.
func TestCoverageShowsTheReportAndRefreshAsksFirst(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, deidSetup)
		r.key("enter", "enter", "u")
		r.expect("De-identification coverage of t000", "No coverage report yet; r builds one")

		r.key("r")
		r.expect("Build the coverage report of t000", "reads the metadata file of every series once")
		before := r.calls("RefreshCoverage")
		r.key("enter")
		r.expect("choose yes to build the report")
		if r.calls("RefreshCoverage") != before {
			t.Fatalf("a refresh was sent before yes was chosen")
		}
		r.key("right", "enter")
		if r.calls("RefreshCoverage") != before+1 {
			t.Fatalf("the refresh was not sent")
		}
		r.expect("coverage job job_1 queued; the report follows it")
		r.expect("De-identification coverage of t000", "0008,0080", "0029,xx10", "ACME CSA", "(withheld)", "40", "24",
			"─ report ", "made 2026-11-17 15:00:00,", "partial: 1 series could not be read",
			"Series     ████████░░ 80%  4 of 5 read", "Instances  40 (38 with a record)", "Elements   3 without a rule")
		r.refuse("No coverage report yet")
	})
}

// TestCoverageRefreshRefusalIsShownOnTheForm guards a refresh the server refuses
// (one runs at a time): its reason is on the form, not only the bottom line.
func TestCoverageRefreshRefusalIsShownOnTheForm(t *testing.T) {
	r := newRig(t, 100, 30, deidSetup)
	r.fake.FailWithReason(nopacsv1connect.DeidServiceRefreshCoverageProcedure, fault.Precondition, "the tenant has a coverage job not ended; one runs at a time", "FAILED_PRECONDITION", 0)
	r.key("enter", "enter", "u", "r", "right", "enter")
	r.expect("Build the coverage report of t000", "one runs at a time")
}

// TestPixelTemplatesAreListedAddedFromAFileAndRemovedAfterAsking guards the
// template screens: the list shows each device and its rectangles; adding reads
// a file on this machine and sends all its templates; a file that is not there
// or not templates is refused before anything is sent; removing asks for the
// model to be typed and sends the key of the template under the cursor.
func TestPixelTemplatesAreListedAddedFromAFileAndRemovedAfterAsking(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, deidSetup)
		r.key("enter", "enter", "z")
		r.expect("Pixel templates of t000", "no pixel template yet")

		file := filepath.Join(t.TempDir(), "templates.csv")
		csv := "manufacturer,model,rows,columns,sop_class,x,y,width,height\n" +
			"ACME Imaging,Scan One,480,640,,0,0,640,40\n" +
			"ACME Imaging,Scan One,480,640,,10,10,120,20\n"
		if err := os.WriteFile(file, []byte(csv), 0o600); err != nil {
			t.Fatal(err)
		}
		r.key("a")
		r.expect("Add pixel templates to t000", "up to 1000 templates")
		adds := r.calls("CreatePixelTemplates")
		r.key("enter")
		r.expect("give the path of a file of templates")
		r.typeText(filepath.Join(t.TempDir(), "absent.csv"))
		r.key("enter")
		r.expect("cannot read")
		if r.calls("CreatePixelTemplates") != adds {
			t.Fatalf("templates were sent from a file that is not there")
		}
		r.key("ctrl+u")
		r.typeText(file)
		r.key("enter")
		r.expect("1 pixel templates added to tenant t000", "Pixel templates of t000", "ACME Imaging", "Scan One", "480x640", "any", "0,0,640,40 10,10,120,20")
		reqs := r.fake.PixelTemplateRequests()
		if len(reqs) != adds+1 || len(reqs[len(reqs)-1].GetTemplates()) != 1 || len(reqs[len(reqs)-1].GetTemplates()[0].GetRectangles()) != 2 {
			t.Fatalf("the templates sent: %v", reqs)
		}

		// A template the tenant already has refuses the whole file, on the form.
		r.key("a")
		r.typeText(file)
		r.key("enter")
		r.expect("already held", "Add pixel templates to t000")
		r.key("esc")

		// Remove: the model typed first.
		r.key("d")
		r.expect("Delete the template of ACME Imaging Scan One", "no_pixel_template")
		removes := r.calls("DeletePixelTemplate")
		r.typeText("Scan")
		r.key("enter")
		r.expect("not done: type Scan One exactly")
		if r.calls("DeletePixelTemplate") != removes {
			t.Fatalf("a removal was sent with the model half typed")
		}
		r.typeText(" One")
		r.key("enter")
		if r.calls("DeletePixelTemplate") != removes+1 {
			t.Fatalf("the removal was not sent")
		}
		r.expect("the pixel template of ACME Imaging Scan One removed from tenant t000", "no pixel template yet")
	})
}

// TestDeidKeysFollowTheRoleAndTheMask guards who is offered the screens: a reader
// searches and nothing more of them; an operator also sees the coverage and the
// templates but no key that changes a template; an admin changes them; a masked
// key reads the coverage and the templates and is offered no change.
func TestDeidKeysFollowTheRoleAndTheMask(t *testing.T) {
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, deidSetup)
	helpOf(r, "Tenant t000")
	r.expect("search")
	r.refuse("coverage", "pixel templates")

	r = openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_OPERATOR}}, deidSetup)
	r.key("z")
	r.expect("Pixel templates of t000")
	helpOf(r, "Pixel templates of t000")
	r.refuse("add from file", "remove")
	r.key("x", "esc")
	r.key("u")
	r.expect("De-identification coverage of t000")
	helpOf(r, "De-identification coverage of t000")
	r.expect("refresh")

	r = openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}}, deidSetup)
	r.key("z")
	helpOf(r, "Pixel templates of t000")
	r.expect("add from file", "remove")

	r = openKeyTenant(t, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(deidSetup))
	r.key("z")
	helpOf(r, "Pixel templates of t000")
	r.refuse("add from file", "remove")
}

// TestRerunAsksForTheTenantAndSendsWhatTheCommandSends guards the re-run of a
// profile version over archived data: the tenant is typed first, a run needs a
// reason and a preview does not, the profile and the target are read as the
// command reads them, and the job made carries the same fields the command's
// does. A re-run is an admin's, never a masked key's.
func TestRerunAsksForTheTenantAndSendsWhatTheCommandSends(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		deidSetup(f)
	}
	r := newRig(t, 120, 40, setup)
	if _, err := r.m.c.client.Profiles.CreateProfileVersion(context.Background(), &v1.CreateProfileVersionRequest{Tenant: "t000", Name: "research",
		Document: &v1.ProfileDocument{Bases: []string{"annex-e/basic:2026d"}}}); err != nil {
		t.Fatal(err)
	}
	r.key("enter", "enter", "p")
	r.expect("Profiles of t000", "research")
	r.key("u")
	r.expect("Re-run a profile over t000", "Type the tenant", "research")

	jobs := func() []*v1.Job {
		res, err := r.m.c.client.Jobs.ListJobs(context.Background(), &v1.ListJobsRequest{Tenant: "t000"})
		if err != nil {
			t.Fatal(err)
		}
		return res.GetJobs()
	}
	// The tenant first: sent from the last field with the name wrong or not typed.
	r.key("enter", "enter", "enter", "enter", "enter")
	r.expect("not done: type t000 exactly")
	r.key("up", "up", "up", "up")
	r.typeText("t000")
	r.key("tab", "ctrl+u")
	r.typeText("research@5")
	r.key("tab")
	r.typeText("pat-a/stu-1")
	r.key("tab", "right", "tab", "enter")
	r.expect("say why the profile is re-run")
	if len(jobs()) != 0 {
		t.Fatalf("a run was sent with no reason")
	}
	r.typeText("the site now removes KVP")
	r.key("enter")
	r.expect("re-run job job_1 queued")
	got := jobs()
	if len(got) != 1 {
		t.Fatalf("the jobs made: %v", got)
	}
	d := got[0].GetDeid()
	if d.GetMode() != v1.DeidJobMode_DEID_JOB_MODE_RERUN || d.GetProfile() != "research" || d.GetProfileVersion() != 5 ||
		d.GetPatientLabel() != "pat-a" || d.GetStudyLabel() != "stu-1" || d.GetSeriesLabel() != "" || d.GetReason() != "the site now removes KVP" {
		t.Fatalf("the job made: %v", got)
	}

	// A preview needs no reason and sends none.
	r.key("u")
	r.typeText("t000")
	r.key("enter", "enter", "enter", "enter", "enter")
	r.expect("re-run preview job job_2 queued")
	got = jobs()
	if len(got) != 2 || got[1].GetDeid().GetMode() != v1.DeidJobMode_DEID_JOB_MODE_RERUN_PREVIEW || got[1].GetDeid().GetReason() != "" || got[1].GetDeid().GetProfile() != "research" {
		t.Fatalf("the preview made: %v", got)
	}

	// A bad target is refused before anything is sent.
	r.key("u")
	r.typeText("t000")
	r.key("tab", "tab")
	r.typeText("a/b/c/d")
	r.key("enter", "enter", "enter")
	r.expect("type patient, patient/study or patient/study/series")
	if len(jobs()) != 2 {
		t.Fatalf("a job was made for a target that is not one")
	}
}

// TestRerunIsOfferedToAnAdminWhoIsNotMasked guards the role of the re-run key of
// the profile list: an operator is offered the trial keys and not the re-run; an
// admin is offered all; a masked admin is not offered it.
func TestRerunIsOfferedToAnAdminWhoIsNotMasked(t *testing.T) {
	open := func(role v1.Role, masked bool) *rig {
		setup := deidSetup
		if masked {
			setup = maskedKeySetup(deidSetup)
		}
		grant := keyGrant{tenant: "t000", role: role}
		if masked {
			grant = keyGrant{role: role}
		}
		r := openKeyTenant(t, []keyGrant{grant}, setup)
		r.key("p")
		r.expect("Profiles of t000")
		helpOf(r, "Profiles of t000")
		return r
	}
	r := open(v1.Role_ROLE_OPERATOR, false)
	r.expect("try on a file", "explain on a file", "diff two versions")
	r.refuse("re-run")
	r = open(v1.Role_ROLE_ADMIN, false)
	r.expect("try on a file", "re-run on archived data")
	r = open(v1.Role_ROLE_ADMIN, true)
	r.expect("try on a file")
	r.refuse("re-run")
}
