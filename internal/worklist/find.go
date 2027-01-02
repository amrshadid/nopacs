// SPDX-License-Identifier: Apache-2.0

package worklist

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/matching"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/querydigest"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// FindRequest is one Modality Worklist C-FIND.
type FindRequest struct {
	// Receiver is the receiver as its listener runs it.
	Receiver tenant.Receiver
	// Caller is who asked.
	Caller Caller
	// Query is the request's identifier.
	Query *dataset.Dataset
}

// matchedTop are the keys at the top of a query that are matched: the
// required Patient's Name and Patient ID, and the optional Accession
// Number, Requested Procedure ID and Study Instance UID. Every other key is
// returned, not matched (PS3.4 K.2.2.1.1.2).
var matchedTop = []tag.Tag{tagPatientName, tagPatientID, tagAccessionNumber, tagRequestedProcedureID, tagStudyInstanceUID}

// matchedSPS are the keys of the SPS item that are matched: the required
// Scheduled Station AE Title, start date and time, Modality and Scheduled
// Performing Physician's Name, and the optional SPS ID, Station Name,
// Location and Status.
var matchedSPS = []tag.Tag{tagStationAETitle, tagSPSStartDate, tagSPSStartTime, tagModality, tagPerformingPhysician, tagSPSID,
	tagStationName, tagSPSLocation, tagSPSStatus}

// literal names the keys matched by single value alone: Scheduled Station
// AE Title, Modality and Patient ID (PS3.4 Table K.6-1), and Accession
// Number and Requested Procedure ID (IHE RAD TF-2 Table 4.5-3, Note 1).
func literal(parent, t tag.Tag) bool {
	if parent == tagSPSSequence {
		return t == tagStationAETitle || t == tagModality
	}
	return parent == 0 && (t == tagPatientID || t == tagAccessionNumber || t == tagRequestedProcedureID)
}

// spsStatusWord is the Scheduled Procedure Step Status (0040,0020) a step
// of a status is answered with: SCHEDULED and STARTED of PS3.3 C.4.10's
// defined terms, and COMPLETED and DISCONTINUED for a step its MPPS ended.
func spsStatusWord(s tenant.WorklistStepStatus) string {
	switch s {
	case tenant.WorklistInProgress:
		return "STARTED"
	case tenant.WorklistCompleted:
		return "COMPLETED"
	case tenant.WorklistDiscontinued:
		return "DISCONTINUED"
	}
	return "SCHEDULED"
}

// Find answers a worklist query, handing each answer to emit as it is
// found: the steps the caller's rule lets it see that match, one answer per
// step (PS3.4 K.6.1.2.1). Past worklist.max-matches it ends with a
// *Refusal A700 asking to narrow the query; a refused caller with a
// *Refusal of its own. Each query is audited as a read, with its keys'
// tags and its counts; one that matched nothing may be counted with the same
// one asked just before (auditFind).
func (s *Service) Find(ctx context.Context, r FindRequest, emit func(*dataset.Dataset) error) error {
	p, err := s.cfg.Store()
	if err != nil {
		return &Refusal{Status: statusUnableToProcess, Comment: "the archive is not ready; try again later"}
	}
	stations, err := s.admit(ctx, p, r.Receiver, r.Caller, tenant.WorklistServiceFind)
	if err != nil {
		var rf *Refusal
		if errors.As(err, &rf) {
			return s.refuseIn(p, r.Receiver, r.Caller, opFind, tenant.WorklistServiceFind, rf, map[string]string{detailKeys: keyTags(r.Query)})
		}
		return &Refusal{Status: statusUnableToProcess, Comment: "the archive is not ready; try again later"}
	}
	found, err := s.find(ctx, p, r, stations, emit)
	outcome, reason := master.OutcomeDone, ""
	if err != nil {
		outcome, reason = master.OutcomeFailed, fault.Message(err)
	}
	details := map[string]string{
		detailCallingAE: r.Caller.callingAE(), detailService: string(tenant.WorklistServiceFind), detailKeys: keyTags(r.Query),
		detailMatches: itoa(found.matches), detailStationRefused: strconv.FormatBool(found.refused)}
	if found.unread > 0 {
		details[detailStepsUnread] = itoa(found.unread)
	}
	s.auditFind(p, r, s.entry(r.Receiver.Name, r.Caller.addrPort(), opFind, outcome, reason, details),
		err == nil && ctx.Err() == nil && found == findCounts{})
	return err
}

// findCounts is what a query came to, as its audit entry says it. The zero
// value is a query that was empty: every step it read was opened and none
// matched.
type findCounts struct {
	// matches is how many steps were answered.
	matches int
	// unread is how many steps could not be opened, so were not matched.
	unread int
	// refused says the query named stations and its caller may see none.
	refused bool
}

// auditFind hands over the audit entry e of the query r. A scanner asks its
// worklist again every few seconds, so a query that is empty (ended normally,
// with no step, could open each it read, and did not name only stations its
// caller may not see) may be counted
// instead of written when it is the same: from the same caller, connected the
// same way, for the same whole identifier. e cannot tell that, as it names
// the keys and never their values, nor an AE title that is not valid. Every
// other is written: what was shown, refused, failed or canceled, and when, is
// what the log is read for.
func (s *Service) auditFind(p tenant.Pipeline, r FindRequest, e master.AuditEntry, empty bool) {
	if empty {
		if digest, ok := querydigest.Of(r.Query, "Modality Worklist", r.Caller.CallingAE, r.Caller.CalledAE, r.Caller.CertificateSHA256,
			strconv.FormatBool(r.Caller.TLS)); ok {
			s.cfg.AuditEmpty(p, e, digest)
			return
		}
	}
	s.cfg.Audit(p, e)
}

// errScanBound ends a query that read MaxWorklistScan steps without being
// done.
var errScanBound = &Refusal{Status: statusOutOfResources, Comment: "too many steps to match; name a station, a modality or a date"}

// find matches and answers a query, reading the candidate steps one at a
// time and stopping at worklist.max-matches, and returns what it came to. A
// step that cannot be opened is left out and counted: one broken step must
// not hide the others from a scanner.
func (s *Service) find(ctx context.Context, p tenant.Pipeline, r FindRequest, stations tenant.WorklistStations,
	emit func(*dataset.Dataset) error) (findCounts, error) {
	var found findCounts
	st := s.cfg.Settings(p)
	maxMatches, err := st.WorklistMaxMatches(ctx)
	if err != nil {
		return found, err
	}
	charset, err := st.WorklistCharset(ctx)
	if err != nil {
		return found, err
	}
	tid, err := s.cfg.TenantID(ctx)
	if err != nil {
		return found, err
	}
	q, err := prepare(r.Query)
	if err != nil {
		return found, err
	}
	f := tenant.WorklistPrefilter{Stations: stations}
	if sps := spsQuery(q); sps != nil {
		if v, _ := Text(sps, tagStationAETitle); v != "" {
			names := stationNames(v)
			found.refused = len(names) > 0 && !stations.Sees(names)
			if !strings.Contains(v, `\`) {
				// A station named the caller may not see matches nothing: no
				// key widens what a rule lets a caller see.
				if found.refused {
					return found, nil
				}
				f.Stations = tenant.WorklistStations{Names: []string{v}}
			}
			// The key is matched by a single value (PS3.4 Table K.6-1), so
			// a list matches no step, whoever asks; what was asked is for
			// the audit entry alone to say.
		}
		if v, _ := Text(sps, tagModality); v != "" && !strings.Contains(v, `\`) {
			f.Modality = v
		}
		if v, _ := Text(sps, tagSPSStartDate); v != "" {
			f.DateFrom, f.DateTo = dateBounds(v)
		}
	}
	opts := matching.Options{CombineDateTime: matching.WorklistDateTime, Literal: literal}
	if charset != "ISO_IR 192" {
		opts.AnswerCharacterSet = []string{charset}
	}
	id, err := matching.Compile(q, opts)
	if err != nil {
		return found, &Refusal{Status: 0xA900, Comment: "the identifier does not match the worklist model"}
	}
	scanned := 0
	err = p.WorklistCandidates(ctx, f, func(step tenant.WorklistStep) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if scanned++; scanned > tenant.MaxWorklistScan {
			return errScanBound
		}
		cand, err := s.candidate(tid, step)
		if err != nil {
			s.log.Warn("worklist: a step could not be opened", "kind", fault.KindOf(err).String())
			found.unread++
			return nil
		}
		if !id.MatchDataset(cand) {
			return nil
		}
		if found.matches >= maxMatches {
			return &Refusal{Status: statusOutOfResources, Comment: "too many matches; narrow the query"}
		}
		answer, err := matching.Response(q, cand, opts)
		var cs *matching.CharacterSetError
		if errors.As(err, &cs) {
			// A name the set cannot hold is answered in UTF-8, which holds
			// every name (PS3.4 K.4: the SCP need not answer in the set the
			// caller asked).
			plain := opts
			plain.AnswerCharacterSet = nil
			answer, err = matching.Response(q, cand, plain)
		}
		if err != nil {
			return fault.Wrap(fault.Internal, err, "an answer could not be built")
		}
		if err := emit(answer); err != nil {
			return err
		}
		found.matches++
		return nil
	})
	var rf *Refusal
	if errors.As(err, &rf) {
		return found, rf
	}
	return found, err
}

// stationNames returns the AE titles a query's Scheduled Station AE Title
// value lists, without the spaces around them, which an AE title does not
// mean (PS3.5 6.2), and without the empty ones.
func stationNames(v string) []string {
	var out []string
	for _, name := range strings.Split(v, `\`) {
		if name = strings.Trim(name, " "); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// dateBounds returns the start dates a query's SPS Start Date value bounds
// a step's to (DA, inclusive, empty for an open side): one date, or a range
// of either side open (PS3.4 C.2.2.2.5). A value of another shape bounds
// nothing; it is matched as it is.
func dateBounds(v string) (from, to string) {
	day := func(s string) bool { return len(s) == 8 && strings.Trim(s, "0123456789") == "" }
	lo, hi, isRange := strings.Cut(v, "-")
	switch {
	case !isRange && day(v):
		return v, v
	case isRange && (lo == "" || day(lo)) && (hi == "" || day(hi)) && lo+hi != "":
		return lo, hi
	}
	return "", ""
}

// candidate opens a step sealed for the tenant tid and returns it as a data
// set to match, its SPS Status the store's.
func (s *Service) candidate(tid string, step tenant.WorklistStep) (*dataset.Dataset, error) {
	plain, err := s.cfg.Open(tid, step.ID, step.Sealed)
	if err != nil {
		return nil, err
	}
	ds, err := readStepJSON(string(plain))
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "a step's attributes could not be read")
	}
	if item, err := spsItem(ds); err == nil {
		item.Remove(tagSPSStatus)
		_ = item.Add(dataelem.NewDataElement(tagSPSStatus, dataelem.CS, spsStatusWord(step.Status)))
	}
	return ds, nil
}

// spsQuery returns the query's SPS item, nil for none.
func spsQuery(q *dataset.Dataset) *dataset.Dataset {
	seq, err := q.GetSequence(tagSPSSequence)
	if err != nil || seq.Length() != 1 {
		return nil
	}
	item, _ := seq.Items()[0].(*dataset.Dataset)
	return item
}

// prepare returns a copy of a query in the form it is matched and answered
// in: every key the worklist does not match emptied, so it is returned and
// not matched (K.2.2.1.1.2); a literal key of "*" alone emptied, as
// universal matching (C.2.2.2.4) still asks for every value; and a person's
// name of a matched key asked with spaces made a list of the names a space
// can stand for (see nameVariants), so "john smith" finds "SMITH^JOHN"'s
// kind of name written "JOHN^SMITH" as well as one written as typed.
func prepare(query *dataset.Dataset) (*dataset.Dataset, error) {
	q := dataset.NewDataset()
	if query == nil {
		return q, nil
	}
	if err := copyKeys(q, query, 0, matchedTop); err != nil {
		return nil, err
	}
	// The values copied are text as read in the query's own character set:
	// the copy is UTF-8 and says so.
	_ = q.Add(dataelem.NewDataElement(tagSpecificCharacterSet, dataelem.CS, "ISO_IR 192"))
	return q, nil
}

// maxNameSpaces bounds the spaces of one asked name that are expanded: each
// doubles the names a query lists, so past this a query is refused instead
// of made to match a very long list.
const maxNameSpaces = 6

// errNameSpaces refuses a name asked with more spaces than maxNameSpaces.
var errNameSpaces = &Refusal{Status: 0xA900, Comment: "too many spaces in a name; use a wildcard"}

// nameVariants returns a person's name key as the list of values that
// match it: every way each space of the name is either a space or the
// component separator "^", since a name typed as "john smith" is written
// "JOHN^SMITH" in the data (PS3.5 6.2.1.1) and a wildcard cannot say "a
// space or a caret". A key with no space is returned as it is. The values
// are a list (C.2.2.2.8), so a step matches when its name meets any one.
// A "\" in the key already lists names: each is expanded on its own.
func nameVariants(v string) (string, error) {
	if !strings.Contains(v, " ") {
		return v, nil
	}
	var out []string
	for _, name := range strings.Split(v, `\`) {
		if strings.Count(name, " ") > maxNameSpaces {
			return "", errNameSpaces
		}
		vs := []string{""}
		for _, r := range name {
			if r != ' ' {
				for i := range vs {
					vs[i] += string(r)
				}
				continue
			}
			next := make([]string, 0, 2*len(vs))
			for _, x := range vs {
				next = append(next, x+" ", x+"^")
			}
			vs = next
		}
		out = append(out, vs...)
	}
	return strings.Join(out, `\`), nil
}

// copyKeys copies the keys of src into dst, prepared for parent: a key
// matched keeps its value, one returned only is emptied, and the SPS
// Sequence's one item is prepared with the SPS item's keys.
func copyKeys(dst, src *dataset.Dataset, parent tag.Tag, matched []tag.Tag) error {
	for _, e := range src.GetAll() {
		t, ok := e.Tag()
		if !ok {
			continue
		}
		if t == tagSpecificCharacterSet {
			continue
		}
		if e.GetVR() == dataelem.SQ {
			seq, _ := e.GetValue().(*sequence.Sequence)
			out := sequence.New()
			if seq != nil {
				for _, it := range seq.Items() {
					item, ok := it.(*dataset.Dataset)
					if !ok {
						continue
					}
					prepared := dataset.NewDataset()
					var err error
					if parent == 0 && t == tagSPSSequence {
						err = copyKeys(prepared, item, tagSPSSequence, matchedSPS)
					} else {
						err = copyKeys(prepared, item, t, nil)
					}
					if err != nil {
						return err
					}
					_ = out.Append(prepared)
				}
			}
			_ = dst.AddSequence(t, out)
			continue
		}
		v, _ := Text(src, t)
		switch {
		case !slices.Contains(matched, t):
			v = ""
		case literal(parent, t) && v == "*":
			v = ""
		case e.GetVR() == dataelem.PN:
			var err error
			if v, err = nameVariants(v); err != nil {
				return err
			}
		}
		_ = dst.Add(dataelem.NewDataElement(t, e.GetVR(), v))
	}
	return nil
}

// keyTags returns the tags of a query's keys, as an audit entry records
// them: never their values.
func keyTags(q *dataset.Dataset) string {
	if q == nil {
		return ""
	}
	var out []string
	for _, e := range q.ElementsInTagOrder() {
		t, ok := e.Tag()
		if !ok || t == tagSpecificCharacterSet {
			continue
		}
		out = append(out, t.Hex())
		if len(out) == 64 {
			break
		}
	}
	return strings.Join(out, ",")
}
