// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

// changeVerbs are the leading words of the API methods that change what the
// archive holds or how it is set up: a place that calls one makes a change.
var changeVerbs = []string{"Create", "Update", "Delete", "Set", "Unset", "Place", "Release", "Dispose", "Add", "Remove"}

// previewedBy names, for each place whose change is shown before it is made,
// the test that drives it over the fake server and sees the preview (a
// validate-only request, or a preview the confirmation names) before the
// change itself.
var previewedBy = map[string]string{
	"tenant/correction/delete":    "TestDeleteShowsItsPreviewAndNeedsTheTargetTyped",
	"tenant/batch":                "TestBatchDeleteFromMarkedRowsPreviewsThenFollowsItsJob",
	"tenant/retention/dispose":    "TestDisposeShowsItsPreviewAndNeedsTheRuleNameTyped",
	"tenant/retention/add":        "TestRuleIsSavedOnlyAfterItsPreview",
	"tenant/search/attribute/add": "TestAddAndRemoveAnAttributeFromTheList",
	"tenant/retention/change":     "TestRuleChangeSendsOnlyWhatChangedWithItsEtag",
	"tenant/retention/remove":     "TestRemovingARuleShowsWhatBecomesDue",
	"tenant/dataset/export":       "TestDatasetShowsWhatBecameOfEachAndExports",
	"tenant/package/new":          "TestPackageIsMadeAfterThePlanAndItsLinkIsDrawnOnce",
	"tenant/hold/place":           "TestHoldIsPlacedAfterASummaryCountedFromTheCatalog",
	"tenant/hold/release":         "TestHoldIsReleasedFromItsOwnScreen",
	"tenant/jobs/deid":            "TestDeidJobStartsAfterASummaryOfWhatItReads",
	"tenant/transfer/new":         "TestTransferCopyShowsItsPreviewThenItsStepsAndOutcomes",
	"tenant/send":                 "TestSendShowsWhatItSendsBeforeItSends",
	"tenant/storage/add":          "TestStorageAddIsTestedThenSavedAndLandsOnItsScreen",
	"backup/bucket/set":           "TestBackupBucketIsTestedThenSaved",
	"tenant/storage/change":       "TestStorageChangeSendsTheEtagAndOnlyWhatChanged",
	"tenant/receiver/add":         "TestCreateReceiverOffersTheTenantsChoices",
	"tenant/receiver/change":      "TestEditReceiverSendsOnlyWhatChanged",
	"tenant/receiver/answers":     "TestEditReceiverWorklistBlock",
	"tenant/receiver/naming":      "TestNamingFormBuildsARuleFromAPresetToASavedChange",
	"tenant/node/new":             "TestAddADicomNodeIsTriedThenSavedAndSaysWhatTheOtherSideMustSet",
	"tenant/node/change":          "TestEditANodeNamesOnlyWhatChanged",
	"tenant/sender/add":           "TestAddStowSenderIsTestedThenSavedWithTheCredentialFromAFile",
	"tenant/sender/change":        "TestEditStowSenderAsksForTheCredentialAgain",
	"tenant/profile/rerun":        "TestRerunIsPreviewedThenRunWithAReason",
	"tenant/templates/add":        "TestTemplateAddPreviewsOnSamplesBeforeItSaves",
	"tenant/template/change":      "TestTemplateChangePreviewsThenSendsOneUpdateWithTheEtag",
	"tenant/template/remove":      "TestTemplateRemovePreviewSaysWhereItIsInForceAndAsksForTheModel",
	"tenant/profile/new":          "TestProfileVersionCheckedThenCreated",
	"tenant/receiver/route/new":   "TestRuleSetEditorMakesTriesAndActivatesWithTheNameTyped",
	"tenant/profile/edit":         "TestRulesEditorAddsARuleFromTheDictionaryAndStoresItAfterThePreview",
	"tenant/profile/document":     "TestDocumentEditorEditsAPrivateFileAndStoresAfterThePreview",
	"keys/new":                    "TestKeyIsMadeFromItsSummaryInOneRequest",
	"tenant/grants/set":           "TestGrantIsSetFromItsSummary",
	"settings":                    "TestSettingIsSetFromItsSummaryAndPutBack",
	"settings/list":               "TestSettingIsSetFromItsSummaryAndPutBack",
	"tenant/settings":             "TestSettingIsSetFromItsSummaryAndPutBack",
	"tenant/webhook/add":          "TestWebhookIsTestedBeforeItIsSaved",
	"tenant/webhook/change":       "TestWebhookChangeIsTestedThenSavedWithTheEtag",
	"tenant/replica/attach":       "TestAttachShowsASummaryCountedHereAndRefusesAStorageThatFilledMeanwhile",
}

// changeWithoutPreview are the change places that keep no preview, each with
// the reason a typed confirmation or the screen's own words are the whole
// check; a reason must begin "kept: ".
var changeWithoutPreview = map[string]string{
	"tenant/held/release": "kept: the file is received again as the first time and its screen says why it was held; releasing many is previewed by the decision of the list",
	"tenant/remove":       "kept: the tenant's name typed confirms it, and the server has no preview of a tenant's removal",

	"tenants/new":                    "kept: the server has no preview of a tenant's creation; the next steps that follow each test before they save",
	"tenant/storage/remove":          "kept: the storage's name typed confirms it, after the screen lists the receivers and replicas that name it; the server has no preview of a removal",
	"tenant/receiver/onoff":          "kept: the switch is one word the screen names and the same switch undoes",
	"tenant/receiver/remove":         "kept: the receiver's name typed confirms it, after the screen says what stops with it; the server has no preview of a removal",
	"tenant/receiver/import":         "kept: the job only hands the files to the receiver, which runs every one through de-identification as a received file would; a file it refuses is quarantined with its reason, and cancel stops the job while it runs",
	"tenant/node/remove":             "kept: the node's name typed confirms it; what it pulled in stays, and the server refuses it while a retrieve is not ended",
	"tenant/sender/onoff":            "kept: the sender's name typed confirms it, and the same switch undoes it",
	"tenant/sender/identified":       "kept: the sender's name typed confirms it, after the screen says what identified data leaves; the same switch undoes it",
	"tenant/sender/remove":           "kept: the sender's name typed confirms it, after the screen lists the receivers that forward to it; the server has no preview of a removal",
	"keys/key/rules":                 "kept: the form starts at the rules the key holds and shows them; the key stays as it was and the rules are set back by the same form",
	"tenant/grants/unset":            "kept: the key id typed confirms it, after the screen names the role and where; the undo is the command that sets the role again",
	"tenant/search/attribute/remove": "kept: the attribute's name typed confirms it, after the screen says searches naming it are refused at once; the undo is the command that adds it again",
	"tenant/search/unsave":           "kept: the saved search's name typed confirms it, after the screen says nothing archived changes; the undo is the command that keeps the search again",
	"tenant/topic/add":               "kept: the names to add are the preview, each checked before the call and shown in the command under the form; the same screen's remove takes them back, and no file, rule or access changes",
	"tenant/topic/remove":            "kept: the names to remove are picked among those the row holds and shown in the command under the form; the same screen's add puts them back, and no file, rule or access changes",
	"tenant/prepared/add":            "kept: the labels, the expiry and the patient typed are the preview, shown in the command under the form; nothing is archived, and the record's remove takes it back",
	"tenant/prepared/change":         "kept: the form starts at the label the study has and shows the command; no archived file changes, and the same form sets it back",
	"tenant/prepared/remove":         "kept: the study's id typed confirms it, after the screen says how files that come later are named; nothing archived changes",
	"tenant/prepared/patient/add":    "kept: the label and the expiry typed are the preview, shown in the command under the form; nothing is archived, and the record's remove takes it back",
	"tenant/prepared/patient/change": "kept: the form starts at the label the patient has, says that every study waiting under it follows, and shows the command; the same form sets it back",
	"tenant/prepared/patient/remove": "kept: the patient's id typed confirms it, after the screen says how files that come later are named; the server refuses it while a study waits under it",
	"tenant/webhook/remove":          "kept: the webhook's name typed confirms it, after the screen says what stops with it; the server has no preview of a removal",
	"tenant/worklist/add":            "kept: the fields of the order are the preview, the step is made scheduled and cancel takes it back; the server has no preview of a step",
	"tenant/worklist/json":           "kept: the document typed is the preview, the step is made scheduled and cancel takes it back; the server has no preview of a step",
	"tenant/dataset/new":             "kept: a snapshot copies and changes nothing archived; the form says so, the screen it lands on shows how many instances it holds, and the same screen deletes it",
	"tenant/dataset/delete":          "kept: the snapshot's id typed confirms it, after the screen says the list cannot be made again and how to keep it first",
	"tenant/study-link/new":          "kept: the study picked and the lifetime are the preview, shown in the command under a form that says what holding the link means; nothing archived changes, and the link's own screen revokes it",
	"backup/bucket/test":             "kept: it only tests: the server saves nothing",
	"backup/bucket/remove":           "kept: a word typed confirms it, after the screen says what stays; nothing in the bucket is deleted, and the server refuses it while backups are scheduled into it",
	"backup":                         "kept: the file named is new and the form says so before it asks; nothing in the installation changes",
	"tenant/receiver/route/file":     "kept: a version made from a file is stored and not running, and the screen it lands on offers its dry run on the latest studies, from which running it is chosen with the receiver's name typed",
	"tenant/findings/scrub":          "kept: a scrub only reads and the form says so; the job is canceled while it runs",
	"tenant/findings/rebuild":        "kept: a compare changes nothing and a replace needs the tenant's name typed, after the form says it swaps the catalog in use",
}

// changeWithoutUndo are the change places whose Undo is still empty, each
// with the area that writes it.
var changeWithoutUndo = map[string]string{}

// TestEveryChangeHasAPreviewAndUndo guards that a person sees what a change
// will do before it is made and is told how to take it back: every place
// whose methods change something says its undo, and its flow is either
// proven, by a named test, to show a preview before the change, or listed
// above with the area that adds one. An entry that no longer applies fails,
// so the lists shrink as previews are added.
func TestEveryChangeHasAPreviewAndUndo(t *testing.T) {
	tests := testBodies(t)
	changes := map[string]bool{}
	for _, p := range Places() {
		if !changesSomething(p.Methods) {
			continue
		}
		changes[p.ID] = true
		_, noUndo := changeWithoutUndo[p.ID]
		switch {
		case p.Undo == "" && !noUndo:
			t.Errorf("%s changes something (%s) and does not say how it is undone", p.ID, strings.Join(p.Methods, ", "))
		case p.Undo != "" && noUndo:
			t.Errorf("%s says its undo now: take it out of changeWithoutUndo", p.ID)
		}
		test, previewed := previewedBy[p.ID]
		why, gap := changeWithoutPreview[p.ID]
		if gap && !strings.HasPrefix(why, "kept: ") {
			t.Errorf("%s is listed without a preview and no reason: add its preview or say why it keeps none, beginning \"kept: \"", p.ID)
		}
		switch {
		case previewed && gap:
			t.Errorf("%s is both previewed and listed without a preview", p.ID)
		case previewed:
			body, ok := tests[test]
			if !ok {
				t.Errorf("%s is previewed by %s, which is not a test of this package", p.ID, test)
			} else if !strings.Contains(strings.ToLower(body), "preview") && !strings.Contains(body, "ValidateOnly") {
				t.Errorf("%s: %s does not look at a preview", p.ID, test)
			}
		case !gap:
			t.Errorf("%s changes something (%s) and shows no preview before it: add a test, plan or server preview step and name its test in previewedBy",
				p.ID, strings.Join(p.Methods, ", "))
		}
	}
	for _, list := range []map[string]string{changeWithoutPreview, changeWithoutUndo} {
		var stale []string
		for id := range list {
			if !changes[id] {
				stale = append(stale, id)
			}
		}
		sort.Strings(stale)
		for _, id := range stale {
			t.Errorf("%s is listed as a change but is no place that changes something", id)
		}
	}
	for id := range previewedBy {
		if !changes[id] {
			t.Errorf("previewedBy names %s, which is no place that changes something", id)
		}
	}
}

// changesSomething says whether any method, "Service.Method", begins with a
// verb of change.
func changesSomething(methods []string) bool {
	for _, m := range methods {
		name := m[strings.LastIndex(m, ".")+1:]
		for _, v := range changeVerbs {
			if strings.HasPrefix(name, v) {
				return true
			}
		}
	}
	return false
}

// testBodies maps every test function of the package's test files to its
// source text, so a test named as the proof of a preview is known to exist
// and to look at one.
func testBodies(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	fset := token.NewFileSet()
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, e.Name(), src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv != nil || !strings.HasPrefix(fd.Name.Name, "Test") {
				continue
			}
			out[fd.Name.Name] = string(src[fset.Position(fd.Pos()).Offset:fset.Position(fd.End()).Offset])
		}
	}
	return out
}
