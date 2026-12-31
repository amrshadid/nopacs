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
	// labelsHeader is the answer's header by which the server says it took
	// them, with the value labelsAccepted.
	labelsHeader   = "Nopacs-Labels"
	labelsAccepted = "accepted"
)

// labelsIgnored is what is said of files stored by an answer that does not say
// the labels were taken.
const labelsIgnored = "the server did not say that it took the labels (its answer has no Nopacs-Labels header): it is older than given labels, or a proxy " +
	"dropped the headers. The files already sent may be archived under the naming rule's labels; no new request is sent"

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
	switch ids, without := p.patients(); {
	case ids > 1:
		return fault.New(fault.Invalid, "--patient-label names one patient, and the files hold "+strconv.Itoa(ids)+" different Patient IDs: upload each patient by itself")
	case ids == 1 && without > 0:
		return fault.New(fault.Invalid, "--patient-label names one patient, and some files have a Patient ID while others have none, so they may be of two: upload them apart")
	case without > 1:
		return fault.New(fault.Invalid, "--patient-label names one patient, and "+strconv.Itoa(without)+" studies have no Patient ID, so they may be of several: upload each by itself")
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

// patients counts the different Patient IDs of the plan's files, and the studies
// that hold a file with none: nothing in such a file says whose it is.
func (p *Plan) patients() (ids, without int) {
	all := map[string]bool{}
	for _, s := range p.Studies {
		if s.patients[""] {
			without++
		}
		for id := range s.patients {
			if id != "" {
				all[id] = true
			}
		}
	}
	return len(all), without
}
