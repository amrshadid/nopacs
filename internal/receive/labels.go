// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"slices"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// series is the received files of one series of a reception, in order of
// SOP Instance UID.
type seriesUID struct {
	uid   string
	files []tenant.ReceivedFile
}

// receivedBySeries returns a reception's received files grouped by series,
// the series in order of UID. Its memory is the files' rows, a few hundred
// bytes each, never their bytes.
func (p *Pipeline) receivedBySeries(ctx context.Context, receptionID string) ([]seriesUID, error) {
	by := map[string][]tenant.ReceivedFile{}
	err := p.eachReceived(ctx, receptionID, func(f tenant.ReceivedFile) error {
		by[f.SeriesUID] = append(by[f.SeriesUID], f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]seriesUID, 0, len(by))
	for uid, files := range by {
		out = append(out, seriesUID{uid: uid, files: files})
	}
	slices.SortFunc(out, func(a, b seriesUID) int {
		switch {
		case a.uid < b.uid:
			return -1
		case a.uid > b.uid:
			return 1
		}
		return 0
	})
	return out, nil
}

// eachReceived calls fn for each received file of a reception, a page at a
// time.
func (p *Pipeline) eachReceived(ctx context.Context, receptionID string, fn func(tenant.ReceivedFile) error) error {
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		files, next, err := p.store.ReceivedFiles(ctx, receptionID, page)
		if err != nil {
			return err
		}
		for _, f := range files {
			if err := fn(f); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		page.Cursor = next
	}
}

// catalogLabels returns what the catalog holds for the study and the series,
// asked in bounded batches.
func (p *Pipeline) catalogLabels(ctx context.Context, studyUID string, groups []seriesUID) (tenant.CatalogLabels, error) {
	out := tenant.CatalogLabels{Series: map[string]string{}}
	uids := make([]string, len(groups))
	for i, g := range groups {
		uids[i] = g.uid
	}
	for start := 0; start == 0 || start < len(uids); start += tenant.MaxSeriesLookup {
		part := uids[start:min(start+tenant.MaxSeriesLookup, len(uids))]
		c, err := p.store.CatalogLabels(ctx, studyUID, part)
		if err != nil {
			return out, err
		}
		if c.Study != nil {
			out.Study = c.Study
		}
		for k, v := range c.Series {
			out.Series[k] = v
		}
		if len(uids) == 0 {
			break
		}
	}
	return out, nil
}

// ruleFor returns the receiver's naming rule, the default when it has none
// or when the receiver was removed.
func (p *Pipeline) ruleFor(ctx context.Context, receiverName string) (*naming.Rule, error) {
	rcv, err := p.receivers.get(ctx, receiverName)
	if fault.KindOf(err) == fault.NotFound {
		return naming.Default(), nil
	}
	if err != nil {
		return nil, err
	}
	return ruleOf(rcv)
}

// ruleForRoute returns the naming rule of a study of the receiver routed by
// route (tenant.Receiver.NamingRuleFor): the rule of the archive rule that
// chose it, as the rule set version that chose it keeps it, or the
// receiver's; the default when the receiver was removed.
func (p *Pipeline) ruleForRoute(ctx context.Context, receiverName string, route tenant.ReceptionRoute) (*naming.Rule, error) {
	rcv, err := p.receivers.get(ctx, receiverName)
	if fault.KindOf(err) == fault.NotFound {
		return naming.Default(), nil
	}
	if err != nil {
		return nil, err
	}
	rs := rcv.Routing
	if route.Route != "" && route.RuleSet != 0 && route.RuleSet != rs.Version {
		if rs, err = p.store.RuleSet(ctx, receiverName, route.RuleSet); err != nil {
			return nil, err
		}
	}
	rule, err := rcv.NamingRuleFor(route, rs)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "the route's naming rule does not parse")
	}
	return rule, nil
}

// ruleOf returns a receiver's naming rule, the default when it has none,
// with the parts an import receiver's paths give (Receiver.NamingRule).
func ruleOf(rcv tenant.Receiver) (*naming.Rule, error) {
	rule, err := rcv.NamingRule()
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "the receiver's naming rule does not parse")
	}
	return rule, nil
}

// withIdentity returns rec carrying the patient identity read from a
// under the namespace ns (naming.ReadPatientIdentity), the same read the
// naming rule makes the patient label from, so the engine shifts and
// hashes by the identity the label is of (engine.Reception.IdentityGiven):
// a file's header, or the reading of it studyIdentity chose. Attributes
// with no identity it can read give an empty key, and the engine refuses
// every action that needs one.
func withIdentity(rec engine.Reception, a naming.Attributes, ns string) engine.Reception {
	rec.IdentityGiven, rec.Identity, rec.Namespace = true, "", ns
	if id, err := naming.ReadPatientIdentity(a, ns); err == nil {
		rec.Identity = string(id.Key())
	}
	return rec
}

// patientMismatch is the deid_failed cause of a file whose patient is not
// its study's patient (studyIdentity).
const patientMismatch = "patient_mismatch"

// labelFault is why a file's labels could not be made: the level, the
// attribute when it is one a quarantine record may name, and the fault
// word, all from the closed lists of the quarantine's details.
type labelFault struct {
	level, attribute, fault string
}

// record returns the details of a bad_label record.
func (f *labelFault) details() map[string]string {
	d := map[string]string{"label": f.level, "fault": f.fault}
	if f.attribute != "" {
		d["attribute"] = f.attribute
	}
	return d
}

// labelsOf runs the rule over the header of the first file of g whose bytes
// are in the incoming area, and, for a rule that uses parts a file's path
// gives, over the parts its import arrival keeps (tenant.ImportWork's
// ArrivalParts); a file with none is named without them, and a part the
// rule uses is then missing. c gives the rule's counters their numbers
// (Pipeline.counters). A label under holds is the study's already, and is
// not the rule's to make (naming.Rule.LabelsUnder). A file's fault is a
// *labelFault; anything else (no file readable, a hasher missing, a number
// not reserved) is an error of the server.
func (p *Pipeline) labelsOf(ctx context.Context, rule *naming.Rule, g seriesUID, c naming.Counters, under label.Path) (label.Path, *labelFault, error) {
	return p.labeledBy(ctx, rule, g, func(h naming.Attributes, parts map[string]string) (label.Path, error) {
		return rule.LabelsUnder(under, h, parts, p.cfg.Hasher, c)
	})
}

// labeledBy runs name over the file labelsOf reads, and sorts its error into
// the file's fault or the server's.
func (p *Pipeline) labeledBy(ctx context.Context, rule *naming.Rule, g seriesUID,
	name func(h naming.Attributes, parts map[string]string) (label.Path, error)) (label.Path, *labelFault, error) {
	var lastErr error
	given := len(rule.GivenParts()) > 0
	for _, f := range g.files {
		h, err := p.readHeader(ctx, f.Incoming)
		if err != nil {
			lastErr = err
			continue
		}
		var parts map[string]string
		if given {
			if parts, _, err = p.store.ArrivalParts(ctx, f.ReceptionID, f.SOPInstanceUID, f.SHA256); err != nil {
				return label.Path{}, nil, err
			}
		}
		path, err := name(h, parts)
		if err == nil {
			return path, nil, nil
		}
		lf, err := labelFaultOf(err)
		return label.Path{}, lf, err
	}
	if lastErr == nil {
		lastErr = fault.New(fault.Internal, "a series has no file")
	}
	return label.Path{}, nil, fault.Wrap(fault.KindOf(lastErr), lastErr, "no file of the series could be read to name it")
}

// labelFaultOf returns the fault of a file the naming rule could not name,
// from the rule's error: a *naming.Error of the file's (a value missing,
// empty, too long, of a bad character, not a UID, not matching the
// pattern, not a label), or an error of the server's (no hasher, a hash
// that is not one), which is returned as such.
func labelFaultOf(err error) (*labelFault, error) {
	var ce *naming.CounterError
	if errors.As(err, &ce) {
		// The store could not give a number: its error, of its kind, so a
		// store that is not reachable is tried again.
		return nil, fault.Wrap(fault.KindOf(ce.Err), ce.Err, "a naming rule's counter has no number")
	}
	var ne *naming.Error
	if !errors.As(err, &ne) {
		return nil, fault.Wrap(fault.Internal, err, "the naming rule failed")
	}
	word, ok := tenant.LabelFaultWord(ne.Fault)
	if !ok {
		// NoHasher, BadHash and NoCounter are the server's mistakes,
		// never a file's.
		return nil, fault.New(fault.Internal, "the naming rule cannot be run: "+ne.Fault.String())
	}
	lf := &labelFault{level: ne.Level, fault: word}
	if _, perr := naming.ParseAttribute(ne.Attribute); perr == nil {
		lf.attribute = ne.Attribute
	}
	return lf, nil
}

// readHeader reads the header of a file in the incoming area, within the
// header bound, as its outline when the whole is past it (ReadOutline): a
// naming rule reads the top level and first items only, as the check that
// recorded the file did.
func (p *Pipeline) readHeader(ctx context.Context, path string) (*header.Header, error) {
	f, size, err := p.area.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	h, err := header.ReadOutline(f, size, p.headerLimit(ctx))
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "a recorded file's header cannot be read")
	}
	return h, nil
}

// holdRecord returns the quarantine record of a received file of reception
// r. Its id is made from the reception, the UID and the checksum, so one
// file is held at most once by one reception, however many runs of a step
// hold it: the store skips a record it holds.
func (p *Pipeline) holdRecord(r tenant.Reception, f tenant.ReceivedFile, reason tenant.QuarantineReason, details map[string]string) tenant.QuarantinedFile {
	return tenant.QuarantinedFile{
		ID: derivedID("q", "reception", r.ID, f.SOPInstanceUID, f.SHA256.String()), Reason: reason, Details: details,
		Receiver: r.Receiver, ReceptionID: r.ID, Caller: f.Caller, Size: f.Size, SHA256: f.SHA256,
		SOPClassUID: f.SOPClassUID, SOPInstanceUID: f.SOPInstanceUID, StudyUID: f.StudyUID, SeriesUID: f.SeriesUID,
		TransferSyntaxUID: f.TransferSyntaxUID, Incoming: f.Incoming, ContentKept: true, Quarantined: p.now(),
		Deidentified: f.Deidentified,
	}
}

// hold writes quarantine records in bounded batches, under the fence of the
// unit w the worker holds (HoldFilesFenced): a worker whose lease was taken
// over holds nothing and is answered that its lease is lost. A record
// written before (a step run again) is skipped by the store.
func (p *Pipeline) hold(ctx context.Context, w tenant.Work, records []tenant.QuarantinedFile) error {
	fence := w.Fence()
	for start := 0; start < len(records); start += tenant.MaxQuarantineBatch {
		part := records[start:min(start+tenant.MaxQuarantineBatch, len(records))]
		p.at("step.before-hold")
		if _, err := p.store.HoldFiles(ctx, part, &fence); err != nil {
			return err
		}
		p.wake()
	}
	return nil
}
