// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"fmt"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
)

// labelsHeader is the first line of a file of labels.
const labelsHeader = "study_instance_uid,patient_label,study_label\n"

// newLabelRig is a rig whose tenant lab1 has the node "pacs", and a function
// that runs "node retrieve" of it.
func newLabelRig(t *testing.T) (*rig, func(args ...string) result) {
	t.Helper()
	r := newArchiveRig(t)
	r.must("node", "create", "lab1", "pacs", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS", "--receiver", "scanner")
	return r, func(args ...string) result {
		return r.run(append([]string{"node", "retrieve", "lab1", "pacs", "--reason", "trial intake"}, args...)...)
	}
}

// sentLabels returns the studies and the labels the last retrieve sent, each
// as uid=patient/study.
func (r *rig) sentLabels(t *testing.T) (studies, labels string) {
	t.Helper()
	req, ok := r.fake.LastRequest(nopacsv1connect.NodeServiceRetrieveProcedure).(*v1.RetrieveRequest)
	if !ok {
		t.Fatal("no retrieve was sent")
	}
	for _, l := range req.GetLabels() {
		labels += fmt.Sprintf("%s=%s/%s ", l.GetStudyInstanceUid(), l.GetPatientLabel(), l.GetStudyLabel())
	}
	return strings.Join(req.GetStudyInstanceUids(), ","), labels
}

// TestRetrieveSendsLabels guards what "node retrieve" sends of the labels
// given: one study's from its flags, and a file's, whose studies are the ones
// pulled unless --study or --from-query names them; the answer says how many
// studies are labeled and what becomes of a label not used.
func TestRetrieveSendsLabels(t *testing.T) {
	r, retrieve := newLabelRig(t)
	file := writeFile(t, t.TempDir(), "labels.csv", labelsHeader+"1.2.3,P-001,V1\n1.2.4,P-001,\n")
	for _, tt := range []struct {
		what            string
		args            []string
		studies, labels string
	}{
		{"one study", []string{"--study", "1.2.3", "--patient-label", "P-001", "--study-label", "V1"}, "1.2.3", "1.2.3=P-001/V1 "},
		{"a file alone", []string{"--labels", file}, "1.2.3,1.2.4", "1.2.3=P-001/V1 1.2.4=P-001/ "},
		{"a file and the studies", []string{"--labels", file, "--study", "1.2.5,1.2.4,1.2.3"}, "1.2.5,1.2.4,1.2.3", "1.2.3=P-001/V1 1.2.4=P-001/ "},
		{"a file and a query", []string{"--labels", file, "--from-query", `PatientID == "P1"`}, "", "1.2.3=P-001/V1 1.2.4=P-001/ "},
		{"no label", []string{"--study", "1.2.3"}, "1.2.3", ""},
	} {
		res := retrieve(tt.args...)
		if res.code != 0 {
			t.Errorf("%s: exit %d: %s", tt.what, res.code, res.stderr)
			continue
		}
		if studies, labels := r.sentLabels(t); studies != tt.studies || labels != tt.labels {
			t.Errorf("%s: sent studies %q and labels %q", tt.what, studies, labels)
		}
		if said := strings.Contains(res.stdout, "will be archived under the labels given; a label whose study does not arrive waits until it expires"); said != (tt.labels != "") {
			t.Errorf("%s: the answer: %s", tt.what, res.stdout)
		}
	}
}

// TestRetrieveRefusesLabelsItCannotGive guards the labels refused with exit 2
// before the server is asked: a wrong file named by line and column, a study
// --study does not name, flags of one study given for several or for a query,
// a flag left empty by a script's unset variable, and both forms at once. None
// repeats a study's UID.
func TestRetrieveRefusesLabelsItCannotGive(t *testing.T) {
	r, retrieve := newLabelRig(t)
	dir := t.TempDir()
	good := writeFile(t, dir, "labels.csv", labelsHeader+"1.2.840.77.3,P-001,V1\n")
	bad := writeFile(t, dir, "bad.csv", labelsHeader+"1.2.840.77.3,P-001,V1\n1.2.840.77.4,DOE^JANE,\n")
	before := len(r.fake.SeenRequests())
	for _, tt := range []struct {
		what, want string
		args       []string
	}{
		{"a name in the file", "bad.csv line 3, column patient_label: a patient's label is 1 to 128", []string{"--labels", bad}},
		{"a study not named", "labels.csv line 2, column study_instance_uid: is a study --study does not name", []string{"--labels", good, "--study", "1.2.840.77.9"}},
		{"no file", "cannot read", []string{"--labels", dir + "/none.csv"}},
		{"an empty file name", "--labels is empty", []string{"--labels", "", "--study", "1.2.840.77.3"}},
		{"one label for two studies", "are of one study", []string{"--study", "1.2.840.77.3,1.2.840.77.4", "--patient-label", "P-001"}},
		{"one label for a query", "are of one study", []string{"--from-query", `PatientID == "P1"`, "--patient-label", "P-001"}},
		{"a study label alone", "give --patient-label with --study-label", []string{"--study", "1.2.840.77.3", "--study-label", "V1"}},
		{"an empty patient label", "--patient-label is empty", []string{"--study", "1.2.840.77.3", "--patient-label", ""}},
		{"a file and a flag", "none of the others can be", []string{"--labels", good, "--patient-label", "P-001"}},
	} {
		res := retrieve(tt.args...)
		if res.code != 2 || !strings.Contains(res.stderr, tt.want) {
			t.Errorf("%s: exit %d, want 2 with %q: %s", tt.what, res.code, tt.want, res.stderr)
		}
		if strings.Contains(res.stderr+res.stdout, "1.2.840.77") || strings.Contains(res.stderr, "DOE") {
			t.Errorf("%s: a value is repeated: %s", tt.what, res.stderr)
		}
	}
	if n := len(r.fake.SeenRequests()) - before; n != 0 {
		t.Errorf("the server was asked %d times", n)
	}
}

// TestRetrieveNamesTheLineTheServerRefuses guards the server's refusal of an
// entry of the labels said by the line of the file it came from, with the exit
// code and the request id kept, and for one study's flags as the labels given.
func TestRetrieveNamesTheLineTheServerRefuses(t *testing.T) {
	r, retrieve := newLabelRig(t)
	file := writeFile(t, t.TempDir(), "labels.csv", labelsHeader+"1.2.3,P-001,V1\n\n1.2.4,P-002,V1\n")
	for _, tt := range []struct{ message, want string }{
		{"labels[1]: the study is prepared with other labels", "labels.csv line 4: the study is prepared with other labels (request id "},
		{"labels[1].study_instance_uid: is a study the request does not ask for", "labels.csv line 4, column study_instance_uid: is a study"},
		{"labels[7]: no such entry", "labels[7]: no such entry"},
	} {
		r.fake.FailWith(nopacsv1connect.NodeServiceRetrieveProcedure, connect.CodeAlreadyExists, tt.message)
		if res := retrieve("--labels", file); res.code != 8 || !strings.Contains(res.stderr, tt.want) {
			t.Errorf("%q: exit %d, want 8 with %q: %s", tt.message, res.code, tt.want, res.stderr)
		}
	}
	r.fake.FailWith(nopacsv1connect.NodeServiceRetrieveProcedure, connect.CodeAlreadyExists, "labels[0]: the study is prepared with other labels")
	if res := retrieve("--study", "1.2.3", "--patient-label", "P-001"); !strings.Contains(res.stderr, "the labels given: the study is prepared") {
		t.Errorf("one study's labels: %s", res.stderr)
	}
}

// TestRetrieveDryRunShowsLabelsByLine guards the preview: how many studies and
// the labels by the line that gives them, no study's UID, and nothing sent.
func TestRetrieveDryRunShowsLabelsByLine(t *testing.T) {
	r, retrieve := newLabelRig(t)
	file := writeFile(t, t.TempDir(), "labels.csv", labelsHeader+"1.2.840.77.3,P-001,V1\n1.2.840.77.4,P-002,\n")
	before := len(r.fake.SeenRequests())
	res := retrieve("--labels", file, "--study", "1.2.840.77.3,1.2.840.77.4,1.2.840.77.5", "--dry-run")
	for _, want := range []string{"would pull 3 studies from node pacs; nothing was sent", "2 would be archived under the labels given", "P-001", "V1", "P-002", "(the one it has, or the naming rule's)"} {
		if res.code != 0 || !strings.Contains(res.stdout, want) {
			t.Errorf("the preview lacks %q: %+v", want, res)
		}
	}
	if strings.Contains(res.stdout, "1.2.840.77") {
		t.Errorf("the preview shows a study's UID beside its labels: %s", res.stdout)
	}
	if n := len(r.fake.SeenRequests()) - before; n != 0 {
		t.Errorf("the server was asked %d times", n)
	}
}
