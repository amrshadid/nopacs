// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"
)

// The values of the dose report below that identify, or repeat.
const (
	doseDevice  = "1.2.840.99999.40.7"
	doseSerial  = "SN-774120"
	doseStation = "CTBAY04"
	doseStudy   = "1.2.840.99999.41.1"
	doseEvent   = "1.2.840.99999.42.3"
	doseSite    = "Orgqx Trust"
)

// doseReport are the elements of a CT dose report as a scanner writes it
// (PS3.16 TID 10011): the observers' context, the device's again in its role
// in the procedure (TID 1021), the scope with the study's UID, the accumulated
// dose, an irradiation event with the people who took part (TID 1020). Every
// value is made up.
func doseReport(t *testing.T) []el {
	t.Helper()
	code := func(value, scheme, meaning string) el {
		return el{0x0040A168, "SQ", []*dataset.Dataset{build(t, el{0x00080100, "SH", value}, el{0x00080102, "SH", scheme}, el{0x00080104, "LO", meaning})}}
	}
	item := func(concept, valueType string, els ...el) *dataset.Dataset {
		return reportItem(t, concept, "DCM", valueType, append([]el{{0x0040A010, "CS", "CONTAINS"}}, els...)...)
	}
	number := func(concept, value, unit string) *dataset.Dataset {
		units := build(t, el{0x00080100, "SH", unit}, el{0x00080102, "SH", "UCUM"}, el{0x00080104, "LO", unit})
		return item(concept, "NUM", el{0x0040A300, "SQ", []*dataset.Dataset{build(t, el{0x004008EA, "SQ", []*dataset.Dataset{units}}, el{0x0040A30A, "DS", value})}})
	}
	device := func(more ...*dataset.Dataset) *dataset.Dataset {
		return item("113876", "CODE", code("113859", "DCM", "Irradiating Device"), contentOf(append([]*dataset.Dataset{
			textItem(t, "113877", doseStation), textItem(t, "113878", "ACME Imaging"), textItem(t, "113879", "Scan 9000"),
			textItem(t, "113880", doseSerial), uidItem(t, "121012", doseDevice)}, more...)...))
	}
	person := item("113870", "PNAME", el{0x0040A123, "PN", "Tech^Tina"}, contentOf(
		item("113875", "CODE", code("113851", "DCM", "Irradiation Administering")), textItem(t, "113871", "EMP-55012"),
		textItem(t, "113872", doseSite), textItem(t, "113873", doseSite)))
	event := item("113819", "CONTAINER", el{0x0040A050, "CS", "SEPARATE"}, contentOf(
		textItem(t, "125203", "Head routine"), item("123014", "CODE", code("69536005", "SCT", "Head")),
		item("113820", "CODE", code("116152004", "SCT", "Spiral Acquisition")), uidItem(t, "113769", doseEvent),
		item("113822", "CONTAINER", el{0x0040A050, "CS", "SEPARATE"}, contentOf(number("113824", "12.5", "s"), number("113825", "300", "mm"))),
		item("113829", "CONTAINER", el{0x0040A050, "CS", "SEPARATE"}, contentOf(number("113830", "45.2", "mGy"), number("113838", "812.4", "mGy.cm"))),
		textItem(t, "121106", "repeated for motion"), person, device()))
	return []el{
		{0x00080016, "UI", "1.2.840.10008.5.1.4.1.1.88.67"}, {0x00080020, "DA", "20250417"}, {0x00080050, "SH", "ACC-90817"}, {0x00080060, "CS", "SR"},
		{0x00080070, "LO", "ACME Imaging"}, {0x00080080, "LO", doseSite}, {0x00080090, "PN", "Refer^Rhea"}, {0x00081010, "SH", doseStation},
		{0x00081030, "LO", "CT head"}, {0x00081090, "LO", "Scan 9000"}, {0x00100030, "DA", "19610203"},
		{0x00181000, "LO", doseSerial}, {0x0020000D, "UI", doseStudy}, {0x0020000E, "UI", "1.2.840.99999.41.2"}, {0x00200010, "SH", "ST-3310"},
		{0x0040A040, "CS", "CONTAINER"}, {0x0040A050, "CS", "SEPARATE"}, {0x0040A491, "CS", "COMPLETE"}, {0x0040A493, "CS", "UNVERIFIED"},
		{0x0040A043, "SQ", []*dataset.Dataset{build(t, el{0x00080100, "SH", "113701"}, el{0x00080102, "SH", "DCM"}, el{0x00080104, "LO", "X-Ray Radiation Dose Report"})}},
		contentOf(
			item("121058", "CODE", code("77477000", "SCT", "Computed Tomography X-Ray")),
			item("121005", "CODE", code("121007", "DCM", "Device")), uidItem(t, "121012", doseDevice), textItem(t, "121013", doseStation),
			textItem(t, "121014", "ACME Imaging"), textItem(t, "121015", "Scan 9000"), textItem(t, "121016", doseSerial), textItem(t, "121017", "Room 4 West"),
			item("121005", "CODE", code("121006", "DCM", "Person")), item("121008", "PNAME", el{0x0040A123, "PN", "Tech^Tina"}), textItem(t, "121009", doseSite),
			device(),
			item("113809", "DATETIME", el{0x0040A120, "DT", "20250417101500"}), item("113810", "DATETIME", el{0x0040A120, "DT", "20250417101730"}),
			item("113705", "CODE", code("113014", "DCM", "Study"), contentOf(uidItem(t, "110180", doseStudy))),
			item("113811", "CONTAINER", el{0x0040A050, "CS", "SEPARATE"}, contentOf(number("113812", "1", "{events}"), number("113813", "812.4", "mGy.cm"))),
			event,
			item("113854", "CODE", code("113856", "DCM", "Automated Data Collection")),
		),
	}
}

// TestADoseReportPasses guards a scanner's dose report under the profiles most
// sites run: it is archived, not held for a value the profile keeps, and holds
// nothing of the patient, the people, the study or the event; the device's UID
// stays under Retain Device Identity alone, where the table keeps it. So it is
// where the scanner writes the same UID in Device UID (0018,1002) too.
func TestADoseReportPasses(t *testing.T) {
	for name, c := range map[string]struct {
		bases  []string
		device bool
	}{
		"longitudinal":                    {[]string{"nopacs/longitudinal:1"}, true},
		"strict":                          {[]string{"nopacs/strict:1"}, false},
		"basic":                           {[]string{annexEB}, false},
		"basic, cleaned":                  {[]string{annexEB, annexESC}, false},
		"basic, institution, cleaned":     {institution("clean-structured-content"), false},
		"device and institution, cleaned": {institution("clean-structured-content", "retain-device-identity"), true},
	} {
		for how, e := range aloneAndStacked(t, doc(c.bases, nil, nil), smallReceiver()) {
			t.Run(name+" "+how, func(t *testing.T) {
				if _, _, held := checkedFile(t, e, append(doseReport(t), el{0x00181002, "UI", doseDevice})...); held != nil {
					t.Errorf("the file with the UID in its header is held: %v", held)
				}
				written, rec, held := checkedFile(t, e, doseReport(t)...)
				if held != nil {
					t.Fatalf("the file is held: %v", held)
				}
				for _, v := range []string{"Reader", "Tech^Tina", "Refer", "PID-58213", "ACC-90817", "EMP-55012", "19610203", "20250417", doseStudy, doseEvent} {
					if bytes.Contains(written, []byte(v)) {
						t.Errorf("the file holds %q", v)
					}
				}
				if got := bytes.Contains(written, []byte(doseDevice)); got != c.device {
					t.Errorf("the device's UID is in the file: %v, want %v", got, c.device)
				}
				if name == "longitudinal" && len(rec.Written.Kept) == 0 {
					t.Error("no kept place is named, so nothing is proven of them")
				}
			})
		}
	}
}
