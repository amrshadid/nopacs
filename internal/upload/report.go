// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"time"
)

// StudyDate writes a Study Date (DA, YYYYMMDD, PS3.5 6.2) as 2006-01-02,
// as it is when it is not one, and "-" when it is empty: the plan's and the
// report's one way of writing it, in the command and the program alike.
func StudyDate(d string) string {
	if t, err := time.Parse("20060102", d); err == nil {
		return t.Format("2006-01-02")
	}
	if d == "" {
		return "-"
	}
	return d
}

// FileIssue is a file of a study the answer did not take, with what became
// of it.
type FileIssue struct {
	Path    string  `json:"path"`
	Outcome Outcome `json:"outcome"`
	Reason  uint16  `json:"reason,omitempty"`
	Detail  string  `json:"detail"`
}

// StudyReport is one study of the upload: what was sent, what the answers
// said, and the receptions it was followed in.
type StudyReport struct {
	UID         string   `json:"studyInstanceUid"`
	Date        string   `json:"studyDate,omitempty"`
	Description string   `json:"description,omitempty"`
	Modalities  []string `json:"modalities"`
	Series      int      `json:"series"`
	Files       int      `json:"files"`
	Bytes       int64    `json:"bytes"`
	// Stored counts the files the answers took (Warned among them);
	// Refused, Unconfirmed and NotSent the others, each listed in Issues, and
	// Dropped those a rule of the receiver drops, listed there too.
	Stored      int         `json:"stored"`
	Warned      int         `json:"warned"`
	Refused     int         `json:"refused"`
	Unconfirmed int         `json:"unconfirmed"`
	NotSent     int         `json:"notSent"`
	Dropped     int         `json:"dropped"`
	Issues      []FileIssue `json:"issues"`
	// Receptions are the ids of the receptions matched to it by its UID;
	// empty when they could not be (a receiver that de-identifies).
	Receptions []string `json:"receptions"`
}

// Totals are the counts of the whole upload.
type Totals struct {
	Files       int   `json:"files"`
	Bytes       int64 `json:"bytes"`
	Skipped     int   `json:"skipped"`
	Stored      int   `json:"stored"`
	Refused     int   `json:"refused"`
	Unconfirmed int   `json:"unconfirmed"`
	NotSent     int   `json:"notSent"`
	Dropped     int   `json:"dropped"`
	// Archived, Duplicate and Quarantined are the receptions' counts;
	// Failed counts the receptions that failed, and Pending those still
	// being handled when the follow ended.
	Archived    int64 `json:"archived"`
	Duplicate   int64 `json:"duplicate"`
	Quarantined int64 `json:"quarantined"`
	Failed      int   `json:"failedReceptions"`
	Pending     int   `json:"pendingReceptions"`
}

// Report is the whole outcome of an upload, the same for the command's text
// and JSON and the program's review.
type Report struct {
	Tenant   string   `json:"tenant"`
	Receiver Receiver `json:"receiver"`
	Totals   Totals   `json:"totals"`
	// Studies are the plan's studies with their outcome.
	Studies []StudyReport `json:"studies"`
	// Skipped are the files the scan left out.
	Skipped []Skip `json:"skipped"`
	// Disc says what the DICOMDIRs among the paths held, when they held one.
	Disc *DiscSummary `json:"disc,omitempty"`
	// Receptions are the receptions followed, by when they started.
	Receptions []Reception `json:"receptions"`
	// Followed says the receptions were followed; false with --no-wait,
	// a dry run, or when nothing was stored.
	Followed bool `json:"followed"`
	// TimedOut says the follow gave up before every reception ended.
	TimedOut bool `json:"timedOut"`
	// Stopped says the upload was stopped before every file was sent.
	Stopped bool `json:"stopped"`
	// DryRun says nothing was sent: the report is the plan.
	DryRun  bool    `json:"dryRun"`
	Seconds float64 `json:"seconds"`
}

// Build puts a plan, what the send did and what the follow found into one
// report. sent and followed may be nil: a dry run sent nothing, and an
// upload with --no-wait followed nothing.
func Build(tenant string, rc Receiver, plan *Plan, sent *Sent, followed *Followed) *Report {
	r := &Report{Tenant: tenant, Receiver: rc, Studies: []StudyReport{}, Skipped: plan.Skipped, Disc: plan.Disc, Receptions: []Reception{}, DryRun: sent == nil}
	if r.Skipped == nil {
		r.Skipped = []Skip{}
	}
	r.Totals.Skipped = len(r.Skipped)
	byUID := map[string][]string{}
	if followed != nil {
		r.Followed, r.TimedOut = true, followed.TimedOut
		r.Receptions = append(r.Receptions, followed.Receptions...)
		for _, rec := range followed.Receptions {
			if rec.StudyUID != "" {
				byUID[rec.StudyUID] = append(byUID[rec.StudyUID], rec.ID)
			}
			r.Totals.Archived += rec.Archived
			r.Totals.Duplicate += rec.Duplicate
			r.Totals.Quarantined += rec.Quarantined
			switch {
			case rec.Failure != "":
				r.Totals.Failed++
			case !rec.Ended:
				r.Totals.Pending++
			}
		}
	}
	if sent != nil {
		r.Stopped = sent.Stopped
		r.Seconds = float64(sent.Ended.Sub(sent.Started).Round(time.Millisecond)) / float64(time.Second)
	}
	for i, st := range plan.Studies {
		sr := StudyReport{UID: st.UID, Date: st.Date, Description: st.Description, Modalities: st.Modalities, Series: st.Series,
			Files: len(st.Files), Bytes: st.Bytes, Issues: []FileIssue{}, Receptions: byUID[st.UID]}
		if sr.Receptions == nil {
			sr.Receptions = []string{}
		}
		r.Totals.Files += sr.Files
		r.Totals.Bytes += sr.Bytes
		if sent != nil {
			for j, res := range sent.Results[i] {
				switch res.Outcome {
				case Stored:
					sr.Stored++
					continue
				case Warned:
					sr.Stored++
					sr.Warned++
					continue
				case Refused:
					sr.Refused++
				case Dropped:
					sr.Dropped++
				case Unconfirmed:
					sr.Unconfirmed++
				default:
					sr.NotSent++
				}
				sr.Issues = append(sr.Issues, FileIssue{Path: st.Files[j].Path, Outcome: res.Outcome, Reason: res.Reason, Detail: res.Detail})
			}
		}
		r.Totals.Stored += sr.Stored
		r.Totals.Refused += sr.Refused
		r.Totals.Unconfirmed += sr.Unconfirmed
		r.Totals.NotSent += sr.NotSent
		r.Totals.Dropped += sr.Dropped
		r.Studies = append(r.Studies, sr)
	}
	return r
}

// Whole says every file sent was archived, is a duplicate or was dropped by a
// rule of the receiver, and nothing is left for a person: no file refused, unconfirmed or not sent, no
// reception that failed, held a file or is still being handled. A dry run
// and an upload not followed are whole when every file was taken.
func (r *Report) Whole() bool {
	t := r.Totals
	return !r.Stopped && t.Refused == 0 && t.Unconfirmed == 0 && t.NotSent == 0 &&
		t.Quarantined == 0 && t.Failed == 0 && t.Pending == 0 && !r.TimedOut
}

// StoredStudies are the UIDs of the studies a file of which the answers
// took: the receptions to follow.
func StoredStudies(r *Report) []string {
	var out []string
	for _, s := range r.Studies {
		if s.Stored > 0 {
			out = append(out, s.UID)
		}
	}
	return out
}

// PathsByUID maps each SOP Instance UID of the plan to its file on this
// machine, for naming a held file by its path.
func PathsByUID(p *Plan) map[string]string {
	out := map[string]string{}
	for _, s := range p.Studies {
		for _, f := range s.Files {
			out[f.SOPInstanceUID] = f.Path
		}
	}
	return out
}
