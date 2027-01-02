// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	dicomds "github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// qrSettings are the Query/Retrieve settings a comparison's C-FIND runs
// under: more matches than the tenant holds rows.
type qrSettings struct{}

func (qrSettings) QRMaxMatches(context.Context) (int, error)   { return 100000, nil }
func (qrSettings) QRMaxRetrieves(context.Context) (int, error) { return 1, nil }
func (qrSettings) FailuresKept(context.Context) (int, error)   { return 10, nil }
func (qrSettings) QRCallerAssociations(context.Context) (int, error) {
	return 64, nil
}
func (qrSettings) HeaderLimit(context.Context) (int64, error) { return 256 << 20, nil }
func (qrSettings) QRCallerFindsPerMinute(context.Context) (int, error) {
	return 10000, nil
}

// finder answers C-FINDs over the series tenant's store, as a receiver's
// Query/Retrieve service does, to a caller admitted to see what was
// archived as received, as lab1's reader is.
type finder struct {
	svc *qr.Service
	// agreed is what its caller proposed by Extended Negotiation.
	agreed qr.Agreed
}

// newFinder makes the service.
func newFinder(t *testing.T, st *seriesTenant) *finder {
	t.Helper()
	opener := place.Opener{Values: settingvalue.Reader{Master: st.f.master}, Keys: st.f.keys, StaleUploadAge: -1}
	tenantID := func(ctx context.Context, name string) (string, error) {
		row, err := st.f.master.TenantByName(ctx, name)
		return row.ID, err
	}
	n := 0
	svc, err := qr.New(qr.Config{Tenant: "lab1",
		Store:    func() (tenant.Pipeline, error) { return st.p, nil },
		Stores:   func(p tenant.Pipeline) *checkedread.Stores { return checkedread.NewStores(opener, tenantID, p, "lab1") },
		Reads:    &checkedread.Slots{},
		Settings: func(tenant.Pipeline) qr.Settings { return qrSettings{} },
		Audit:    func(tenant.Pipeline, master.AuditEntry) {},
		NewID: func() string {
			n++
			return "find" + strconv.Itoa(n)
		},
		Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	return &finder{svc: svc}
}

// find runs a C-FIND in Study Root at level with keys (a tag and its value
// as text; "" is universal matching) and returns the values of the
// attribute want of its answers, sorted, or the refusal that ended it.
func (f *finder) find(t *testing.T, level string, keys map[uint32]string, want uint32) ([]string, error) {
	t.Helper()
	ds := dicomds.NewDataset()
	_ = ds.Add(dataelem.NewDataElement(tag.Tag(0x00080052), dataelem.CS, level))
	if _, ok := keys[want]; !ok {
		_ = ds.Add(dataelem.NewDataElement(tag.Tag(want), dataelem.VR(tag.Tag(want).GetVR()), ""))
	}
	for k, v := range keys {
		if err := ds.Add(dataelem.NewDataElement(tag.Tag(k), dataelem.VR(tag.Tag(k).GetVR()), v)); err != nil {
			t.Fatal(err)
		}
	}
	r := qr.Request{Model: matching.StudyRoot, Identifier: ds, Agreed: f.agreed, Caller: qr.Caller{CallingAE: "VIEWER"},
		Receiver: tenant.Receiver{Name: "scanner1", DIMSE: tenant.DIMSEReceiver{QueryRetrieve: &tenant.QueryRetrieve{
			Find: true, StudyRoot: true, AllowIdentified: true, Callers: tenant.QRCallers([]tenant.CallerRule{{CallingAETitle: "VIEWER"}})}}}}
	var out []string
	err := f.svc.Find(t.Context(), r, func(answer *dicomds.Dataset, _ bool) error {
		v, err := answer.GetTextValue(tag.Tag(want))
		if err != nil {
			return err
		}
		out = append(out, strings.TrimSpace(v))
		return nil
	})
	slices.Sort(out)
	return out, err
}

// valuesOf returns the values of an attribute of a search's answer, sorted.
func valuesOf(t *testing.T, a httpAnswer, hex string) []string {
	t.Helper()
	var out []string
	for _, r := range results(t, a) {
		out = append(out, value(r, hex))
	}
	slices.Sort(out)
	return out
}

// studyKeyForms returns the values a search of studies is tried with for
// an attribute: up to three of the values the studies hold, and the forms
// of each a matching rule tells apart (another case, a prefix pattern, a
// range), and one no study holds.
func studyKeyForms(vr string, held []string) []string {
	slices.Sort(held)
	held = slices.Compact(held)
	if len(held) > 3 {
		held = []string{held[0], held[len(held)/2], held[len(held)-1]}
	}
	out := slices.Clone(held)
	for _, v := range held {
		switch vr {
		case "DA", "TM":
			out = append(out, v+"-", "-"+v, v+"-"+v)
		case "UI", "AS", "CS":
			out = append(out, strings.ToLower(v))
		default:
			out = append(out, strings.ToLower(v), strings.ToUpper(v))
			if len([]rune(v)) >= 3 {
				out = append(out, string([]rune(v)[:2])+"*", "*"+string([]rune(v)[1:]))
			}
		}
	}
	switch vr {
	case "DA":
		// A date that is not YYYYMMDD, which both refuse.
		out = append(out, "19000101", "2024")
	case "TM":
		out = append(out, "235959")
	default:
		out = append(out, "ZZZNONE")
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// TestStudyAndInstanceKeysMatchAsCFind guards that a key means the same
// in a QIDO-RS search and in a C-FIND of one archive (PS3.18 10.6, PS3.4
// C.2.2.2): every key a search of studies serves, each value in the forms
// a matching rule tells apart, finds the same Study Instance UIDs by both,
// or is refused by both; at the instance level, the keys a C-FIND matches
// there find the same SOP Instance UIDs; and a masked key finds no study
// archived as received by a key only the search tables hold.
func TestStudyAndInstanceKeysMatchAsCFind(t *testing.T) {
	t.Parallel()
	st := newSeriesTenant(t)
	f := newFinder(t, st)
	reader := st.f.lab1Reader
	attrs := []string{"StudyInstanceUID", "PatientID", "StudyDate", "ModalitiesInStudy", "PatientName", "PatientSex",
		"PatientAge", "StudyDescription", "StudyTime", "AccessionNumber", "StudyID"}
	all := results(t, st.get(t, reader, "studies?limit=1000&includefield="+strings.Join(attrs, ",")))
	if len(all) < 3 {
		t.Fatalf("%d studies: the comparison proves little", len(all))
	}
	compared, nonEmpty, refused := 0, 0, 0
	for _, kw := range attrs {
		tg := tag.GlobalDictionary().GetByKeyword(kw)
		hex := tg.Hex()
		var held []string
		for _, r := range all {
			if v := value(r, hex); v != "" {
				held = append(held, v)
			}
		}
		forms := studyKeyForms(strings.SplitN(tg.GetVR(), " ", 2)[0], held)
		if kw == "StudyInstanceUID" && len(held) >= 2 {
			forms = append(forms, held[0]+`\`+held[1])
		}
		for _, v := range forms {
			param := kw + "=" + url.QueryEscape(v)
			a := st.get(t, reader, "studies?limit=1000&"+param)
			got, err := f.find(t, "STUDY", map[uint32]string{uint32(tg): v}, 0x0020000D)
			var rf *qr.Refusal
			switch {
			case a.status == http.StatusBadRequest && strings.Contains(string(a.body), "no index serves"):
				// A pattern no index serves: the search tables refuse it,
				// naming the index; a C-FIND matches it on each row instead.
				continue
			case a.status == http.StatusBadRequest:
				if !errors.As(err, &rf) || rf.Status != qr.StatusIdentifierDoesNotMatch {
					t.Errorf("%s: QIDO-RS refuses it (%q), C-FIND answers %v, %v", param, clipBody(a.body), got, err)
				}
				refused++
				continue
			case err != nil:
				t.Errorf("%s: C-FIND refuses it (%v), QIDO-RS answers %d", param, err, a.status)
				continue
			}
			want := valuesOf(t, a, "0020000D")
			if !slices.Equal(got, want) {
				t.Errorf("%s: QIDO-RS finds %v, C-FIND %v", param, want, got)
			}
			compared++
			if len(want) > 0 {
				nonEmpty++
			}
		}
	}
	if compared < 60 || nonEmpty < 35 || refused == 0 {
		t.Errorf("%d searches compared, %d found a study, %d refused by both: the comparison proves little", compared, nonEmpty, refused)
	}

	t.Run("Instances", func(t *testing.T) {
		images, tried := 0, 0
		for _, se := range st.seriesUID {
			studyUID := st.studyUID[se]
			base := "studies/" + studyUID + "/series/" + se + "/instances"
			inst := results(t, st.get(t, reader, base))
			if len(inst) < 2 {
				continue
			}
			if tried++; tried > 3 {
				break
			}
			forms := map[uint32][]string{
				0x00080018: {value(inst[0], "00080018"), value(inst[0], "00080018") + `\` + value(inst[1], "00080018"), "1.2.3.999"},
				0x00080016: {value(inst[0], "00080016"), "1.2.3.999"},
				// An Instance Number is tried as written and with a leading
				// zero, which both compare by value ("06" is 6).
				0x00200013: {value(inst[0], "00200013"), "0" + value(inst[0], "00200013"), "9999"},
			}
			for k, vs := range forms {
				for _, v := range vs {
					hex := tag.Tag(k).Hex()
					a := st.get(t, reader, base+"?"+tag.Tag(k).GetKeyword()+"="+url.QueryEscape(v))
					got, err := f.find(t, "IMAGE", map[uint32]string{0x0020000D: studyUID, 0x0020000E: se, k: v}, 0x00080018)
					if err != nil {
						t.Errorf("%s=%s: C-FIND %v", hex, v, err)
						continue
					}
					if want := valuesOf(t, a, "00080018"); !slices.Equal(got, want) {
						t.Errorf("%s=%s in series %s: QIDO-RS finds %v, C-FIND %v", hex, v, se, want, got)
					}
					images++
				}
			}
		}
		if images < 20 {
			t.Errorf("%d searches of instances compared", images)
		}
	})

	t.Run("Masked", func(t *testing.T) {
		masked, _ := st.f.maskedKey(st.f.onTenant("lab1", master.RoleReader))
		name := value(all[0], "00100010")
		if found := valuesOf(t, st.get(t, reader, "studies?limit=1000&PatientName="+url.QueryEscape(name)), "0020000D"); len(found) == 0 {
			t.Fatalf("PatientName=%s finds no study for the reader", name)
		}
		if a := st.get(t, masked, "studies?limit=1000&PatientName="+url.QueryEscape(name)); a.status != http.StatusOK || strings.TrimSpace(string(a.body)) != "[]" {
			t.Errorf("a masked key's search of studies by name answers %d %q, want 200 and []: every study was archived as received", a.status, clipBody(a.body))
		}
	})
}

// TestQIDOKeysReadAsCFindReadsThem guards each place a search's key is
// read as a C-FIND reads it, where it was once matched by hand: a person's
// name without regard to case or accents, by any component group; a value
// its attribute cannot take (a date that is not YYYYMMDD, a pattern in a
// number or a UID, several values without multiplevaluematching) refused
// with 400 at every level, never answered as no match; a time range's high
// bound read as the start of the second it names.
func TestQIDOKeysReadAsCFindReadsThem(t *testing.T) {
	t.Parallel()
	st := newSeriesTenant(t)
	reader := st.f.lab1Reader
	se := st.seriesUID[0]
	base := "studies/" + st.studyUID[se] + "/series/" + se + "/instances"

	for _, rest := range []string{
		"studies?StudyDate=2024", "instances?StudyDate=2024",
		base + "?InstanceNumber=1*", "series?SeriesNumber=1*",
		base + "?SOPClassUID=1.2*", "studies?StudyInstanceUID=1.2*",
		base + "?Modality=" + url.QueryEscape(`MR\CT`), "series?Modality=" + url.QueryEscape(`MR\CT`),
	} {
		if a := st.get(t, reader, rest); a.status != http.StatusBadRequest {
			t.Errorf("%s: %d %q, want 400", rest, a.status, clipBody(a.body))
		}
	}

	// A study whose name has an ideographic group, with an accent folded
	// away: found by each group, in capitals, without the accent.
	for _, r := range results(t, st.get(t, reader, "studies?limit=1000&includefield=PatientName")) {
		name := value(r, "00100010")
		st0 := value(r, "0020000D")
		var forms []string
		switch name {
		case "Smith^Ann":
			forms = []string{"Smith^Anne", "SMITH^ANN", "smith^anne"}
		case "Müller^Hans":
			forms = []string{"Muller^Hans", "MÜLLER^HANS", "mul*"}
		default:
			continue
		}
		for _, v := range forms {
			found := valuesOf(t, st.get(t, reader, "studies/"+st0+"/instances?limit=1000&PatientName="+url.QueryEscape(v)), "0020000D")
			if len(found) == 0 {
				t.Errorf("the instances of study %s (%s) are not found by PatientName=%s", st0, name, v)
			}
			if got := valuesOf(t, st.get(t, reader, "studies?limit=1000&PatientName="+url.QueryEscape(v)), "0020000D"); !slices.Contains(got, st0) {
				t.Errorf("study %s (%s) is not found by PatientName=%s: %v", st0, name, v, got)
			}
		}
	}

	// A time to the second, and a range whose high bound names its minute
	// (HHMM): the bound is HHMM00, so a time later in that minute is past
	// it, at the instance level as in the search tables.
	timed := 0
	for _, se := range st.seriesUID {
		path := "studies/" + st.studyUID[se] + "/series/" + se + "/instances"
		one := results(t, st.get(t, reader, path+"?includefield=StudyTime"))[0]
		tm := value(one, "00080030")
		if len(tm) < 6 || tm[4:6] == "00" {
			continue
		}
		at := func(q string) int {
			return len(results(t, st.get(t, reader, path+"?SOPInstanceUID="+value(one, "00080018")+"&StudyTime="+url.QueryEscape(q))))
		}
		if a, b, c := at("-"+tm[:4]), at("-"+tm[:6]), at(tm[:4]+"-"); a != 0 || b != 1 || c != 1 {
			t.Errorf("StudyTime %s: -%s finds %d, -%s %d, %s- %d; want 0, 1, 1", tm, tm[:4], a, tm[:6], b, tm[:4], c)
		}
		if timed++; timed == 3 {
			break
		}
	}
	if timed == 0 {
		t.Error("no instance has a study time with seconds: the range's bound is not tried")
	}
}
