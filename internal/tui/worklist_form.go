// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/amrshadid/go-dicom/charset"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/randid"
)

// This file is the form that schedules a step by its common attributes: the
// patient, the accession, the modality, the station and the start. The step's
// DICOM JSON (PS3.18 F.2) is made from them by go-dicom's data set, never
// written by hand here, and the two identifiers the order needs and a person
// has no value for (Requested Procedure ID and Scheduled Procedure Step ID)
// are made. The values are a patient's: they stay out of the command shown,
// the bottom line and every note, as the JSON form keeps them.

// The labels of the field form.
const (
	lblStepPatient   = "Patient name"
	lblStepPatientID = "Patient ID"
	lblStepAccession = "Accession"
	lblStepModality  = "Modality"
	lblStepStation   = "Station AE title"
	lblStepStart     = "Starts"
)

// stepStartLayout is how the start is typed: the day and the hour in the
// server's time zone as this program shows times.
const stepStartLayout = "2006-01-02 15:04"

// stepModalities are the modalities offered for a step (PS3.3 C.7.3.1.1.1);
// another is typed, or given in the DICOM JSON form.
var stepModalities = []pickItem{
	{"CT", "computed tomography"}, {"MR", "magnetic resonance"}, {"CR", "computed radiography"}, {"DX", "digital radiography"},
	{"US", "ultrasound"}, {"XA", "x-ray angiography"}, {"NM", "nuclear medicine"}, {"PT", "positron emission tomography"},
	{"MG", "mammography"}, {"RF", "radio fluoroscopy"}, {"OT", "other"},
}

// stepFields are the common attributes of a step, as typed.
type stepFields struct {
	patient, patientID, accession, modality, station string
	start                                            time.Time
	// procedureID and stepID are the order's own identifiers, made when the
	// form is submitted.
	procedureID, stepID string
}

// stepAttributes writes a step's DICOM JSON (PS3.18 F.2) through go-dicom's
// data set: the Table K.6-1 attributes the common fields name, with one
// Scheduled Procedure Step Sequence item. The text is UTF-8, so a name with
// accents is kept whole.
func stepAttributes(v stepFields) (string, error) {
	ds := dataset.NewDataset()
	text := func(t uint32, vr, value string) error {
		return ds.Add(dataelem.NewDataElement(tag.Tag(t), dataelem.VR(vr), []byte(value)))
	}
	if err := text(0x00080005, "CS", "ISO_IR 192"); err != nil {
		return "", err
	}
	if err := ds.SetPersonName(tag.Tag(0x00100010), charset.NewPersonName(v.patient, "", "")); err != nil {
		return "", err
	}
	for _, e := range []struct {
		tag       uint32
		vr, value string
	}{{0x00100020, "LO", v.patientID}, {0x00080050, "SH", v.accession}, {0x00401001, "SH", v.procedureID}} {
		if e.value == "" {
			continue
		}
		if err := text(e.tag, e.vr, e.value); err != nil {
			return "", err
		}
	}
	item := dataset.NewDataset()
	for _, e := range []struct {
		tag       uint32
		vr, value string
	}{{0x00080060, "CS", v.modality}, {0x00400001, "AE", v.station}, {0x00400002, "DA", v.start.Format("20060102")},
		{0x00400003, "TM", v.start.Format("150405")}, {0x00400009, "SH", v.stepID}} {
		if err := item.Add(dataelem.NewDataElement(tag.Tag(e.tag), dataelem.VR(e.vr), []byte(e.value))); err != nil {
			return "", err
		}
	}
	seq := sequence.New()
	if err := seq.Append(item); err != nil {
		return "", err
	}
	if err := ds.AddSequence(tag.Tag(0x00400100), seq); err != nil {
		return "", err
	}
	return ds.ToDICOMJSONString()
}

// worklistStations are the Scheduled Station AE titles the tenant's receivers
// answer: each worklist caller's stations, or its calling AE title when it
// names none, each once with the receivers it is on. "*" is every station and
// is not a station to schedule on.
func worklistStations(receivers []*v1.Receiver) []pickItem {
	var words []string
	on := map[string][]string{}
	for _, r := range receivers {
		w := r.GetDimse().GetWorklist()
		if w == nil || !w.GetFind() {
			continue
		}
		for _, caller := range w.GetCallers() {
			stations := caller.GetStations()
			if len(stations) == 0 {
				stations = []string{caller.GetRule().GetCallingAeTitle()}
			}
			for _, s := range stations {
				if s == "" || s == "*" {
					continue
				}
				if !slices.Contains(words, s) {
					words = append(words, s)
				}
				if !slices.Contains(on[s], r.GetName()) {
					on[s] = append(on[s], r.GetName())
				}
			}
		}
	}
	slices.Sort(words)
	out := make([]pickItem, 0, len(words))
	for _, s := range words {
		out = append(out, pickItem{word: s, desc: "answered by " + strings.Join(on[s], ", ")})
	}
	return out
}

// checkStationAE refuses an AE title no modality can have (PS3.5 6.2: 1 to 16
// printable ASCII characters other than a backslash).
func checkStationAE(s string) error {
	if s == "" || len(s) > 16 || strings.ContainsRune(s, '\\') {
		return fault.New(fault.Invalid, "a station AE title is 1 to 16 characters, without a backslash")
	}
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return fault.New(fault.Invalid, "a station AE title is printable ASCII")
		}
	}
	return nil
}

// checkModality refuses a modality that is not a code string (PS3.5 6.2:
// capitals, digits, space and underscore, 1 to 16).
func checkModality(s string) error {
	if s == "" || len(s) > 16 {
		return fault.New(fault.Invalid, "a modality is 1 to 16 characters, such as CT or MR")
	}
	for _, r := range s {
		if !unicode.IsUpper(r) && !unicode.IsDigit(r) && r != ' ' && r != '_' || r > unicode.MaxASCII {
			return fault.New(fault.Invalid, "a modality is capitals, digits, space and underscore, such as CT or MR")
		}
	}
	return nil
}

// readStepValues reads the form's fields into a step's values, refusing what
// the order cannot hold, without naming a value.
func readStepValues(f formScreen, loc *time.Location, now time.Time) (stepFields, error) {
	v := stepFields{patient: f.valueOf(lblStepPatient), patientID: f.valueOf(lblStepPatientID), accession: f.valueOf(lblStepAccession),
		modality: f.valueOf(lblStepModality), station: f.valueOf(lblStepStation)}
	switch {
	case v.patient == "":
		return v, fault.New(fault.Invalid, "give the patient's name, family^given")
	case strings.Contains(v.patient, "\\") || len([]rune(v.patient)) > 64:
		return v, fault.New(fault.Invalid, "the patient's name is at most 64 characters, without a backslash")
	case v.patientID == "":
		return v, fault.New(fault.Invalid, "give the patient's ID")
	case strings.Contains(v.patientID, "\\") || len([]rune(v.patientID)) > 64:
		return v, fault.New(fault.Invalid, "the patient's ID is at most 64 characters, without a backslash")
	case strings.Contains(v.accession, "\\") || len([]rune(v.accession)) > 16:
		return v, fault.New(fault.Invalid, "the accession number is at most 16 characters, without a backslash")
	}
	if err := checkModality(v.modality); err != nil {
		return v, err
	}
	if err := checkStationAE(v.station); err != nil {
		return v, err
	}
	start, err := time.ParseInLocation(stepStartLayout, f.valueOf(lblStepStart), loc)
	if err != nil {
		return v, fault.New(fault.Invalid, "give the start as day and hour, such as "+now.In(loc).Format(stepStartLayout))
	}
	v.start = start
	return v, nil
}

// newStepFieldsFlow reads the stations the tenant's receivers answer and
// opens the form that schedules a step by its common attributes.
func newStepFieldsFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Schedule a step in "+clean(tenant), "nopacs worklist create "+clean(tenant)+" --file STEP.json", choiceWant{receivers: true},
		func(c *ctx, set choiceSet) screen {
			return newStepFields(c, tenant, worklistStations(set.receiverList))
		})
}

// newStepFields makes the form of a step's common attributes; stations are the
// ones a receiver's worklist answers, and others may be typed.
func newStepFields(c *ctx, tenant string, stations []pickItem) formScreen {
	station := pickerField(lblStepStation, "the modality's AE title; choose one a receiver's worklist answers, or type another", "station", stations, "")
	station.pick.typed = checkStationAE
	modality := pickerField(lblStepModality, "the scanner's kind of equipment; type another code if it is not listed", "modality", stepModalities, "")
	modality.pick.typed = checkModality
	start := formField{label: lblStepStart, hint: "the day and hour the exam is scheduled, in this program's time zone, such as " +
		c.now().In(c.loc).Truncate(time.Hour).Add(time.Hour).Format(stepStartLayout), in: field{limit: 16}}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Schedule a step in " + clean(tenant),
		intro: []string{
			"A step is one exam waiting on a modality, which asks for it by Modality Worklist C-FIND (PS3.4 Annex K). The values below are a patient's: they are kept sealed and answered to the modality and to an operator only, and are never shown in the command or the bottom line. The two identifiers the order needs are made for you.",
			"For the other attributes of the order, give its DICOM JSON instead: tab on the worklist, then schedule from DICOM JSON.",
		},
		fields: []formField{
			{label: lblStepPatient, hint: "family^given, as DICOM writes a name (PS3.5 6.2.1.2)"},
			{label: lblStepPatientID, hint: "the patient's ID at the site"},
			{label: lblStepAccession, hint: "optional: the order's accession number, at most 16 characters"},
			modality, station, start,
		},
		verb:    "schedule",
		refusal: true,
		// The command names no value: they are a patient's.
		cmd:   "nopacs worklist create " + clean(tenant) + " --file STEP.json",
		topic: topicWorklist,
	}
	cl := c.client
	// One idempotency key for what is typed: the same values sent again after
	// a lost answer make no second step, other values get a key of their own.
	var key, sent, rp, sps string
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		v, err := readStepValues(f, c.loc, c.now())
		if err != nil {
			return nil, err
		}
		// The identifiers are made with the key, so the same values sent again
		// are the same request to the server.
		if sig := stepSignature(v); sig != sent || key == "" {
			key, sent, rp, sps = randid.Base32(10), sig, "RP"+randid.Base32(5), "SPS"+randid.Base32(5)
		}
		v.procedureID, v.stepID = rp, sps
		doc, err := stepAttributes(v)
		if err != nil {
			return nil, fault.Wrap(fault.Internal, err, "writing the step's DICOM JSON: "+err.Error())
		}
		idem := key
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "worklist create", func(ctx context.Context) (*v1.CreateStepResponse, error) {
				return cl.Worklist.CreateStep(ctx, &v1.CreateStepRequest{Tenant: tenant, Attributes: doc, IdempotencyKey: idem})
			})
			return answer(res, err, func(r *v1.CreateStepResponse) tea.Msg {
				// The Study Instance UID is the order's value: it stays out of
				// the bottom line, which any passer-by reads.
				note := "step " + clean(r.GetStep().GetId()) + " scheduled: " + clean(r.GetStep().GetModality()) + " on " + output.Stations(r.GetStep().GetStationAeTitles()) +
					"; undo: nopacs worklist cancel " + clean(tenant) + " " + clean(r.GetStep().GetId())
				return actionDoneMsg{note: note, seek: r.GetStep().GetId()}
			})
		}), nil
	}
	return f
}

// stepSignature is what the values typed come to, to tell the same request
// sent again from another one. It stays in this process.
func stepSignature(v stepFields) string {
	return strings.Join([]string{v.patient, v.patientID, v.accession, v.modality, v.station, v.start.Format(time.RFC3339)}, "\x00")
}
