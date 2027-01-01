// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"encoding/binary"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/tenant"
)

var (
	stationName      = tag.New(0x0008, 0x1010)
	studyDescription = tag.New(0x0008, 0x1030)
	kernel           = tag.New(0x0018, 0x1210)
	patientID        = tag.New(0x0010, 0x0020)
)

// runnable is one profile version over the basic profile as a re-run has it:
// its engine, and its expanded rules, which TightenOptions names.
type runnable struct {
	en    *engine.Engine
	rules []*v1.ExpandedRule
}

// versionOf compiles version n of a profile of rules.
func versionOf(t *testing.T, n int32, rules ...*v1.ProfileRule) runnable {
	t.Helper()
	ref := tenant.ProfileRef{Name: "research", Version: n}
	return runnable{en: tightenEngine(t, ref, rules...), rules: tightenExpanded(t, ref, rules...).GetRules()}
}

// over are the options of a re-run of v over files of older, of patient pat-7.
func (v runnable) over(older runnable) TightenOptions {
	o := keyedOptions("pat-7")
	o.Rules, o.OlderRules = v.rules, older.rules
	return o
}

// planted is the corpus file as v archives it for patient pat-7, with texts
// written over it afterwards, by tag.
func (v runnable) planted(t *testing.T, texts map[tag.Tag]string) []byte {
	t.Helper()
	return rewrite(t, archivedBy(t, v.en, corpus(t, "ct5n-2062.dcm")), "", func(ds *dataset.Dataset) {
		_ = ds.SetTextValue(patientID, "LO", "pat-7")
		for _, at := range slices.Sorted(maps.Keys(texts)) {
			_ = ds.SetTextValue(at, "SH", texts[at])
		}
	})
}

var (
	cleanAction    = &v1.ProfileAction{Kind: &v1.ProfileAction_Clean{Clean: &v1.CleanAction{}}}
	constantKernel = &v1.ProfileAction{Kind: &v1.ProfileAction_Replace{Replace: &v1.ReplaceAction{Value: &v1.ReplaceAction_Constant{Constant: "KERNEL"}}}}
	hashedTemplate = &v1.ProfileAction{Kind: &v1.ProfileAction_Replace{Replace: &v1.ReplaceAction{Value: &v1.ReplaceAction_Template{Template: "{#StationName}"}}}}
)

func redactAction(pattern string) *v1.ProfileAction {
	return &v1.ProfileAction{Kind: &v1.ProfileAction_Redact{Redact: &v1.RedactAction{Pattern: pattern}}}
}

// TestTightenFileKeepsTextOfAnyScript guards files with text outside the
// default repertoire, whose Specific Character Set the engine writes itself
// (ISO_IR 192, PS3.5 6.1.2.3): its own version changes nothing in one, a
// newer version that removes KVP writes it with the text as it was, and one
// that takes that text out, the last of it, writes the file too.
func TestTightenFileKeepsTextOfAnyScript(t *testing.T) {
	older := versionOf(t, 1, tightenRule("study", "StudyDescription", cleanAction))
	newer := versionOf(t, 2, tightenRule("study", "StudyDescription", cleanAction), tightenRule("kvp", "KVP", removeAction))
	strict := versionOf(t, 2, tightenRule("study", "StudyDescription", removeAction))
	for name, text := range map[string]string{"Latin": "Schädel nativ", "Arabic": "تصوير الرأس", "Japanese": "頭部 単純"} {
		t.Run(name, func(t *testing.T) {
			received := rewrite(t, corpus(t, "ct5n-2062.dcm"), "", func(ds *dataset.Dataset) {
				_ = ds.SetTextValue(tag.New(0x0008, 0x0005), "CS", "ISO_IR 192")
				_ = ds.SetTextValue(studyDescription, "LO", text)
			})
			archived := rewrite(t, archivedBy(t, older.en, received), "", func(ds *dataset.Dataset) { _ = ds.SetTextValue(patientID, "LO", "pat-7") })
			if got, _ := textAt(t, archived, studyDescription); got != text {
				t.Fatalf("archived as %q", got)
			}
			wantUnchanged(t, older.en, archived, older.over(older))
			got := reran(t, newer.en, older.en, archived, newer.over(older))
			if len(got.Changes) != 1 || got.Changes[0].Tag != 0x00180060 {
				t.Fatalf("changes %+v, want KVP alone", got.Changes)
			}
			for at, want := range map[tag.Tag]string{studyDescription: text, tag.New(0x0008, 0x0005): "ISO_IR 192"} {
				if now, _ := textAt(t, got.Written, at); now != want {
					t.Errorf("%s is %q, want %q", at, now, want)
				}
			}
			wantUnchanged(t, newer.en, got.Written, newer.over(newer))
			out := reran(t, strict.en, older.en, archived, strict.over(older))
			if bytes.Contains(out.Written, []byte(text)) || out.Written == nil {
				t.Errorf("the text was not taken out: %+v", out.Changes)
			}
			wantUnchanged(t, strict.en, out.Written, strict.over(strict))
		})
	}
}

// TestTightenFileRunsTheOwnVersionFirst guards a value an earlier build left
// that the file's version takes out and a newer one, which dropped the rule,
// leaves: the newer is held with the cause that says to run the file's own
// version first, whether it changes something else or not; run in that
// order both pass and the value is gone. A newer version that cuts less
// there than the older, by another rule, is held alike.
func TestTightenFileRunsTheOwnVersionFirst(t *testing.T) {
	kvp := tightenRule("kvp", "KVP", removeAction)
	for name, c := range map[string]struct {
		rule *v1.ProfileRule
		at   tag.Tag
		left string
	}{
		"a constant": {tightenRule("rule", "ConvolutionKernel", constantKernel), kernel, "WARD NINE"},
		"a removal":  {tightenRule("rule", "ConvolutionKernel", removeAction), kernel, "WARD NINE"},
		"a redact":   {tightenRule("rule", "ConvolutionKernel", redactAction("WARD [A-Z]+")), kernel, "B31 WARD NINE"},
		"a clean":    {tightenRule("rule", "ConvolutionKernel", cleanAction), kernel, "B31 WARDNINE7"},
	} {
		t.Run(name, func(t *testing.T) {
			older := versionOf(t, 1, c.rule)
			planted := map[tag.Tag]string{c.at: c.left}
			if name == "a clean" {
				// An accession number, which both versions take out, is what
				// the older's clean then finds in the kernel.
				planted[tag.New(0x0008, 0x0050)] = "WARDNINE7"
			}
			archived := older.planted(t, planted)
			for what, newer := range map[string]runnable{"nothing else": versionOf(t, 2), "KVP": versionOf(t, 2, kvp)} {
				got, err := TightenFile(t.Context(), newer.en, older.en, archived, engine.Reception{Patient: "pat-7"}, newer.over(older))
				if err != nil || got.Hold == nil || got.Hold.Details["cause"] != TightenOwnVersionFirst || len(got.Hold.Details) != 1 {
					t.Fatalf("a newer version that changes %s: hold %+v changes %+v err %v, want %s", what, got.Hold, got.Changes, err, TightenOwnVersionFirst)
				}
				own := reran(t, older.en, older.en, archived, older.over(older))
				if own.Written == nil || bytes.Contains(own.Written, []byte("WARD")) {
					t.Fatalf("the file's own version left the value: %+v", own.Changes)
				}
				after := reran(t, newer.en, older.en, own.Written, newer.over(older))
				if what == "KVP" && (after.Written == nil || len(after.Changes) != 1) {
					t.Errorf("after it the newer version changed %+v, want KVP alone", after.Changes)
				}
			}
		})
	}
	older := versionOf(t, 1, tightenRule("rule", "ConvolutionKernel", redactAction("WARD [A-Z]+")))
	less := versionOf(t, 2, &v1.ProfileRule{Name: "other", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Path{Path: "00181210"}}, Action: redactAction("B[0-9]+")})
	got, err := TightenFile(t.Context(), less.en, older.en, older.planted(t, map[tag.Tag]string{kernel: "B31 WARD NINE"}), engine.Reception{Patient: "pat-7"}, less.over(older))
	if err != nil || got.Hold == nil || got.Hold.Details["cause"] != TightenOwnVersionFirst {
		t.Errorf("a newer version that cuts something else there: hold %+v changes %+v err %v", got.Hold, got.Changes, err)
	}
}

// TestTightenFileHoldsAnOriginalADroppedRuleHashed guards a value received
// under a hash of the file's version that a newer version, without the rule,
// keeps: neither version can make the hash, so the file is held as needing
// the original, never passed under the newer version's name.
func TestTightenFileHoldsAnOriginalADroppedRuleHashed(t *testing.T) {
	older, newer := versionOf(t, 1, tightenRule("kernel", "ConvolutionKernel", hashAction)), versionOf(t, 2, tightenRule("kvp", "KVP", removeAction))
	got, err := TightenFile(t.Context(), newer.en, older.en, older.planted(t, map[tag.Tag]string{kernel: "WARD NINE"}), engine.Reception{Patient: "pat-7"}, newer.over(older))
	if err != nil || got.Hold == nil || got.Hold.Details["cause"] != TightenNeedsOriginal || got.Hold.Details["action"] != "hash" {
		t.Errorf("hold %+v changes %+v err %v, want the hash to need the original", got.Hold, got.Changes, err)
	}
	// A hash the archive made stays, and passes.
	if kept := reran(t, newer.en, older.en, older.planted(t, nil), newer.over(older)); len(kept.Changes) != 1 {
		t.Errorf("changes %+v, want KVP alone", kept.Changes)
	}
}

// TestRedactAtAnEndOfAValueIsDoneAtReception guards a redact bound to the
// end of a value: the space a cut leaves there is padding, gone when the file
// is read again (PS3.5 6.2), so a reception cuts on as a later run would, and
// a run of the same version changes nothing in what it archived.
func TestRedactAtAnEndOfAValueIsDoneAtReception(t *testing.T) {
	for pattern, want := range map[string]string{"[A-Z]+$": "ct 2", "^[A-Z0-9]+ ": "SMITH"} {
		en := versionOf(t, 1, tightenRule("study", "StudyDescription", redactAction(pattern)))
		archived := rewrite(t, archivedBy(t, en.en, rewrite(t, corpus(t, "ct5n-2062.dcm"), "", func(ds *dataset.Dataset) {
			_ = ds.SetTextValue(studyDescription, "LO", map[string]string{"ct 2": "ct 2 CHEST FOR SMITH", "SMITH": "CT 2 CHEST FOR SMITH"}[want])
		})), "", func(ds *dataset.Dataset) { _ = ds.SetTextValue(patientID, "LO", "pat-7") })
		if got, _ := textAt(t, archived, studyDescription); got != want {
			t.Errorf("%s: archived as %q, want %q", pattern, got, want)
		}
		wantUnchanged(t, en.en, archived, en.over(en))
	}
}

// TestTightenFileTellsAValueReceivedFromTheArchives guards what stands where
// the version writes a hash or a template of hashes. A hash is in lower case
// but in a CS (PS3.5 6.2), so a word in capitals is the value received and
// holds the file; a word of a hash's form with no digit in it, and any value
// under the template, cannot be told, so the file passes with that said, and
// the value under the template is not spared where clean finds it in a text.
func TestTightenFileTellsAValueReceivedFromTheArchives(t *testing.T) {
	hashed := versionOf(t, 1, tightenRule("station", "StationName", hashAction))
	run := func(v runnable, texts map[tag.Tag]string) Tightened {
		t.Helper()
		got, err := TightenFile(t.Context(), v.en, v.en, v.planted(t, texts), engine.Reception{Patient: "pat-7"}, v.over(v))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := run(hashed, map[tag.Tag]string{stationName: "GARCIAMARTINEZJO"}); got.Hold == nil || got.Hold.Details["action"] != "hash" {
		t.Errorf("a word in capitals: hold %+v unjudged %v, want it held", got.Hold, got.Unjudged)
	}
	if got := run(hashed, map[tag.Tag]string{stationName: "garciamartinezjo"}); got.Hold != nil || !slices.Equal(got.Unjudged, []string{"hash"}) {
		t.Errorf("a word of a hash's form: hold %+v unjudged %v, want it said", got.Hold, got.Unjudged)
	}
	if got := run(hashed, map[tag.Tag]string{stationName: "garcia2martinezj"}); got.Hold != nil || len(got.Unjudged) != 0 {
		t.Errorf("a hash: hold %+v unjudged %v, want nothing said", got.Hold, got.Unjudged)
	}
	template := versionOf(t, 1, tightenRule("station", "StationName", hashedTemplate), tightenRule("study", "StudyDescription", cleanAction))
	got := run(template, map[tag.Tag]string{stationName: "WARDNINE7", studyDescription: "CT AT WARDNINE7"})
	if got.Hold != nil || got.Written == nil || !slices.Equal(got.Unjudged, []string{"replace"}) {
		t.Fatalf("a value under a template: hold %+v changes %+v unjudged %v, want it said and cut from the text", got.Hold, got.Changes, got.Unjudged)
	}
	if text, _ := textAt(t, got.Written, studyDescription); strings.Contains(text, "WARDNINE7") {
		t.Errorf("the text still reads %q", text)
	}
}

// TestTightenFileClearsAnOverlayItsDescriptionNamed guards an overlay an
// earlier build left in the samples of an image whose version keeps the
// overlay's description, which says so: a newer version that takes the
// description out clears the bit with it (PS3.5 8.1.2), or holds the file
// where the pixels are not known to be those received. Nothing would say
// afterwards that the bit holds an overlay.
func TestTightenFileClearsAnOverlayItsDescriptionNamed(t *testing.T) {
	ref, basic := tenant.ProfileRef{Name: "research", Version: 1}, []string{profile.AnnexE("basic")}
	path := func(p string) *v1.ProfileRule {
		return &v1.ProfileRule{Name: "keep-" + p, Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Path{Path: p}}, Action: keepAction}
	}
	described := tightenEngineOver(t, ref, basic, path("60000100"), path("60000102"))
	// The earlier build is stood for by a rule that keeps the overlay too.
	archived := archivedBy(t, tightenEngineOver(t, ref, basic, path("60003000"), path("60000100"), path("60000102")), overlayImage(t))
	newer := tightenEngineOver(t, tenant.ProfileRef{Name: "research", Version: 2}, basic)
	got := reran(t, newer, described, archived, (&askedPixels{}).options())
	if got.Written == nil {
		t.Fatal("nothing was changed")
	}
	e, _ := decoded(t, got.Written).Get(tag.New(0x7FE0, 0x0010))
	px, _ := e.Bytes()
	for i := 0; i+1 < len(px); i += 2 {
		if binary.LittleEndian.Uint16(px[i:])&(1<<12) != 0 {
			t.Fatalf("sample %d still holds the overlay's bit, and nothing says so", i/2)
		}
	}
	held, err := TightenFile(t.Context(), newer, described, archived, engine.Reception{}, (&askedPixels{answer: TightenPixelsNotOriginal}).options())
	if err != nil || held.Hold == nil || held.Hold.Details["cause"] != TightenPixelsNotOriginal {
		t.Errorf("hold %+v err %v, want %s", held.Hold, err, TightenPixelsNotOriginal)
	}
}

// TestTightenFileLeavesARenamedPatientsFile guards a file archived before its
// patient was renamed from pat-1 to pat-12: the label a reception writes now
// holds the one in Patient ID, which cannot be told from an identifier the
// label was made of, and as nothing else changes the file is left as it is
// and that is said. With another change to make it is held as before, and a
// label that holds nothing of the old one is written.
func TestTightenFileLeavesARenamedPatientsFile(t *testing.T) {
	older, newer := versionOf(t, 1), versionOf(t, 2, tightenRule("kvp", "KVP", removeAction))
	archived := older.planted(t, map[tag.Tag]string{patientID: "pat-1"})
	renamed := func(v runnable, to string) Tightened {
		t.Helper()
		o := v.over(older)
		o.PatientLabel = to
		got, err := TightenFile(t.Context(), v.en, older.en, archived, engine.Reception{Patient: to}, o)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, v := range []runnable{older, versionOf(t, 2, tightenRule("comments", "ImageComments", removeAction))} {
		if got := renamed(v, "pat-12"); got.Hold != nil || got.Written != nil || len(got.Changes) != 0 || !slices.Equal(got.Unjudged, []string{"label"}) {
			t.Errorf("hold %+v changes %+v unjudged %v, want the file left and said", got.Hold, got.Changes, got.Unjudged)
		}
	}
	if got := renamed(newer, "pat-12"); got.Hold == nil || got.Hold.Reason != tenant.QuarantineResidualValue {
		t.Errorf("with KVP to take out: hold %+v changes %+v, want it held", got.Hold, got.Changes)
	}
	if id, _ := textAt(t, renamed(older, "other-7").Written, patientID); id != "other-7" {
		t.Errorf("the Patient ID is %q, want the new label", id)
	}
}

// TestTightenFileKeepsTheUIDsOfAStudyArchivedAsReceived guards a result
// filed, de-identified, in a study the archive holds as received: it keeps
// that study's UIDs and frame of reference (engine.Reception.Archived), which
// are no value an earlier build left, so its own version changes nothing in
// it, once the archive says it holds the study so; a UID it does not hold is
// the one received and holds the file.
func TestTightenFileKeepsTheUIDsOfAStudyArchivedAsReceived(t *testing.T) {
	const study, frame = "1.2.3.4.5", "1.2.3.4.9"
	en := versionOf(t, 1)
	file := rewrite(t, en.planted(t, nil), "", func(ds *dataset.Dataset) {
		_ = ds.SetTextValue(tag.New(0x0020, 0x000D), "UI", study)
		_ = ds.SetTextValue(tag.New(0x0020, 0x0052), "UI", frame)
	})
	for _, holds := range []string{study, "1.2.3.4.6"} {
		o := en.over(en)
		o.AsReceivedUIDs = func(_ context.Context, uids []string) (map[string]bool, error) {
			out := map[string]bool{}
			for _, u := range uids {
				if u == holds {
					out[u] = true
				}
			}
			return out, nil
		}
		got, err := TightenFile(t.Context(), en.en, en.en, file, engine.Reception{Patient: "pat-7"}, o)
		if err != nil {
			t.Fatal(err)
		}
		if holds == study && (got.Hold != nil || len(got.Changes) != 0) {
			t.Errorf("in the study: hold %+v changes %+v, want the file left", got.Hold, got.Changes)
		}
		if holds != study && (got.Hold == nil || got.Hold.Details["action"] != "uid") {
			t.Errorf("in no study held: hold %+v, want it held", got.Hold)
		}
	}
}
