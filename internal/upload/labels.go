// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The request headers that give the labels the files of a study are archived
// under, each the percent-encoded UTF-8 of one label. A test holds them to the
// server's names.
const (
	patientLabelHeader = "Nopacs-Patient-Label"
	studyLabelHeader   = "Nopacs-Study-Label"
)

// Labels are the labels an upload gives its files; the zero value gives none,
// and the receiver's naming rule makes them.
type Labels struct {
	// Patient is the patient's label, and Study the study's, empty for the
	// naming rule to make it.
	Patient, Study string
}

// Any reports whether the upload gives labels.
func (l Labels) Any() bool { return l != Labels{} }

// Validate returns an Invalid error unless l gives no label, a patient's, or
// a patient's and a study's.
func (l Labels) Validate() error {
	if !l.Any() {
		return nil
	}
	if l.Patient == "" {
		return fault.New(fault.Invalid, "a study's label is one of its patient's: give --patient-label with --study-label")
	}
	if err := tenant.ValidateLabel("patient", l.Patient); err != nil {
		return err
	}
	if l.Study != "" {
		return tenant.ValidateLabel("study", l.Study)
	}
	return nil
}

// Check refuses, before anything is sent, labels that would be put on what
// they do not name: a study's label on several studies, or one patient's label
// on files of several patients, by their Patient ID (0010,0020), which the
// answer never repeats; and what the server would refuse or, one that does not
// know given labels, ignore. The plan is one Fit was applied to.
func (l Labels) Check(p *Plan, rc Receiver, who Caller, tenantName string) error {
	if !l.Any() {
		return nil
	}
	if who.Masked {
		return fault.New(fault.Denied, "a key that sees no original value does not give labels with its files")
	}
	if !rc.TakesLabels {
		return fault.New(fault.Precondition, "the receiver "+rc.Name+" does not archive files under given labels: an admin of the tenant allows it with nopacs receiver update "+
			tenantName+" "+rc.Name+" --accept-given-labels")
	}
	if n := len(p.Studies); l.Study != "" && n > 1 {
		return fault.New(fault.Invalid, "--study-label names one study, and the paths hold "+strconv.Itoa(n)+": upload each by itself, or give --patient-label alone")
	}
	if n := p.patients(); n > 1 {
		return fault.New(fault.Invalid, "--patient-label names one patient, and the files hold "+strconv.Itoa(n)+" different Patient IDs: upload each patient by itself")
	}
	return nil
}

// headers are the request headers that give l.
func (l Labels) headers() http.Header {
	h := http.Header{}
	if l.Patient != "" {
		h.Set(patientLabelHeader, url.PathEscape(l.Patient))
	}
	if l.Study != "" {
		h.Set(studyLabelHeader, url.PathEscape(l.Study))
	}
	return h
}

// patients counts the different Patient IDs of the plan's files, those with
// none apart.
func (p *Plan) patients() int {
	ids := map[string]bool{}
	for _, s := range p.Studies {
		for id := range s.patients {
			ids[id] = true
		}
	}
	return len(ids)
}
