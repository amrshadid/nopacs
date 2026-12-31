// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// identify gives a complete reception its patient and study labels and its
// storage, and holds the files whose labels cannot be made.
//
// Order of effects, each safe to repeat or to stop after:
//
//  1. Read the reception. One past complete took this step before a crash:
//     its unit is completed with the unit its state needs.
//  2. Hold as lost every received file whose incoming copy is gone
//     (dropLost), but for a retry's files that the reception it runs again
//     let go as duplicates; the rest go on. A retry left with only such
//     files takes the step with the catalog's labels (identifyDuplicates).
//  3. Read what the catalog holds for the study and its series
//     (CatalogLabels): a study or series it knows keeps its labels and
//     storage, so a later arrival lands beside the first. The rest are named
//     by the receiver's rule over the header of a file of each, the same
//     file every run (the first of its series by UID whose bytes are here),
//     so a run again makes the same labels. A study with no study whose
//     receiver was removed is held as unrouted (receiver_removed): its
//     patient would be named under the receiver's namespace, gone with it.
//     A study prepared before its files came (preparationOf) has the labels
//     and the ids it was prepared with, and the rule names its series; where
//     the receiver does not take them, its files are held after 4's deleted
//     data and before 5's unrouted. So is a study the rule gives a label
//     kept for another (besidePrepared).
//  4. Hold, with the label reason, every file of a series whose series label
//     cannot be made, or every file when the patient or study label cannot
//     be. A record's id is made from the reception and the file, so a run
//     again writes nothing new.
//     Then hold, as was_deleted, every file that names data a delete
//     removed (holdDeleted), the same way.
//  5. Route the study: a study the catalog holds gives its storage and
//     what was chosen for it; else another reception of the study in
//     flight, already identified, gives what was chosen for it (one not
//     yet identified that arrived first is waited for: the step is tried
//     again later); else the receiver's routing is evaluated (route), and
//     every file is held as unrouted when it does not route the study. A
//     run that finds files held as unrouted before finishes that hold.
//  6. Take the identify step with the labels, the storage and what was
//     chosen, or the quarantine step when no file can go on.
//  7. Complete the unit with the archive unit, in one transaction. A crash
//     between 6 and 7 is taken up by 1.
//
// A label that collides with one the catalog holds for another study or
// series is found by the archive step's commit, which holds those files
// then: the catalog decides that in its own transaction.
func (p *Pipeline) identify(ctx context.Context, w tenant.Work) error {
	r, arrivals, err := p.store.Reception(ctx, w.ReceptionID)
	if err != nil {
		return err
	}
	switch {
	case r.State.Ended():
		if err := p.recordEnded(ctx, r); err != nil {
			return err
		}
		return p.complete(ctx, w, nil)
	case r.State != reception.Complete:
		return p.completeFor(ctx, w, r)
	}
	groups, err := p.receivedBySeries(ctx, r.ID)
	if err != nil {
		return err
	}
	groups, gone, err := p.dropLost(ctx, w, r, groups)
	if err != nil {
		return err
	}
	if len(groups) == 0 && gone.files > 0 {
		return p.identifyDuplicates(ctx, w, r)
	}
	if len(groups) == 0 {
		return p.quarantineAll(ctx, w, r)
	}
	// A run before held files as unrouted: that decision was made, and is
	// finished as it was made, whatever the routes say now, so a study is
	// never part held and part archived.
	if details, err := p.unroutedBefore(ctx, r.ID); err != nil || details != nil {
		if err != nil {
			return err
		}
		return p.holdUnrouted(ctx, w, r, groups, details)
	}
	catalog, err := p.catalogLabels(ctx, r.StudyUID, groups)
	if err != nil {
		return err
	}
	rule, err := p.ruleFor(ctx, r.Receiver)
	if err != nil {
		return err
	}
	rcv, err := p.receivers.get(ctx, r.Receiver)
	removed := fault.KindOf(err) == fault.NotFound
	if err != nil && !removed {
		return err
	}
	if removed && catalog.Study == nil {
		// A new patient is named under the receiver's namespace, which
		// is gone with the receiver; named under the default one, the
		// same patient would become a second patient, and a delete of the
		// first would not hold its files. Fail closed: hold the study.
		return p.holdUnrouted(ctx, w, r, groups, map[string]string{"cause": tenant.UnroutedReceiverRemoved})
	}
	// A study is routed once, at its first reception: a later arrival goes by
	// what was chosen for the study, a reception of a study another
	// reception in flight was routed for goes by that, and only the first
	// reception of a new study evaluates the routes. What is chosen is
	// kept with the step, so a step run again after the step finds it
	// taken, and the steps after go by it. The choice is made before the
	// labels, since the archive rule chosen may name the study's naming
	// rule (Receiver.NamingRuleFor); a study it leaves unrouted is held
	// only after the labels, so a file of data a delete removed is still
	// held as was_deleted first.
	var way routed
	var sibling tenant.Reception
	if s := catalog.Study; s != nil {
		way = routed{choice: s.Route.Archived(), storage: s.Storage}
	} else {
		var found bool
		sibling, found, err = p.routedInFlight(ctx, r, arrivals)
		switch {
		case err != nil:
			return err
		case found:
			way = routed{choice: sibling.Route.Archived(), storage: sibling.Storage}
		default:
			if way, err = p.route(ctx, r, rcv, groups); err != nil {
				return err
			}
		}
	}
	if way.unrouted == nil {
		if rule, err = p.ruleForRoute(ctx, r.Receiver, way.choice); err != nil {
			return err
		}
	}
	var patient, study, storage string
	var prep preparation
	if s := catalog.Study; s != nil {
		patient, study, storage = s.PatientLabel, s.StudyLabel, s.Storage
	} else if prep, err = p.preparationOf(ctx, r, rcv, sibling); err != nil {
		return err
	} else if prep.hold == nil {
		// The patient and study labels come from the first series whose
		// file the rule names whole. A fault at the patient or study
		// level is the study's: no study can be made, and every file is
		// held. A fault at the series level is that series' alone, and the
		// next series is tried.
		for _, g := range groups {
			// The study's visit number is reserved here, the step that
			// names the study; a series' run waits for the archive step.
			path, lf, err := p.labelsOf(ctx, rule, g, p.counters(ctx, r.StudyUID, g.uid, reserveVisit), prep.under)
			if err != nil {
				return err
			}
			if lf != nil && lf.level != "series" {
				return p.holdEverything(ctx, w, r, groups, lf)
			}
			if lf == nil {
				patient, study = path.Patient, path.Study
				break
			}
		}
		if patient == "" {
			// Every series failed its series label: hold each with its
			// fault, and nothing is left.
			if _, err := p.holdBadSeries(ctx, w, r, groups, catalog, rule, prep.under); err != nil {
				return err
			}
			return p.quarantineAll(ctx, w, r)
		}
		if err := p.besidePrepared(ctx, &prep, patient, study); err != nil {
			return err
		}
	}
	// A file of data a delete removed is held as was_deleted, before the
	// study is routed, so a study sent again never lands again.
	if prep.hold != nil || prep.ids.Study != "" {
		groups, err = p.holdDeletedPrepared(ctx, w, r, groups, rule, prep.under.Patient)
	} else {
		groups, err = p.holdDeleted(ctx, w, r, groups, patient)
	}
	if err != nil {
		return err
	}
	if len(groups) == 0 {
		return p.quarantineAll(ctx, w, r)
	}
	if prep.hold != nil {
		return p.holdPrepared(ctx, w, r, groups, *prep.hold)
	}
	if catalog.Study == nil {
		storage = way.storage
	}
	if way.unrouted != nil {
		return p.holdUnrouted(ctx, w, r, groups, way.unrouted)
	}
	// The forward rules are each reception's own: every arrival of a
	// study is forwarded by the rules its receiver runs now, over its
	// own series.
	if way.choice.ForwardRuleSet, way.choice.Forwards, err = p.forwards(ctx, rcv, groups); err != nil {
		return err
	}
	under := prep.under
	if under.Patient != "" {
		under.Study = study
	}
	left, err := p.holdBadSeries(ctx, w, r, groups, catalog, rule, under)
	if err != nil {
		return err
	}
	if left == 0 {
		return p.quarantineAll(ctx, w, r)
	}
	p.at("identify.before-step")
	if _, err := p.step(ctx, w, tenant.ReceptionStep{ID: r.ID, From: reception.Complete, Event: reception.Identify,
		PatientLabel: patient, StudyLabel: study, Storage: storage, Route: way.choice, Prepared: prep.ids, PreparedUIDGiven: prep.uidGiven}); err != nil {
		return err
	}
	p.at("identify.after-step")
	next := unitFor(kindArchive, r.ID, p.now())
	return p.complete(ctx, w, &next)
}

// identifyDuplicates takes the identify step for a retry each of whose
// files the reception it runs again let go as a duplicate (dropLost): the
// study is the catalog's, so its labels, storage and route are the ones the
// catalog holds, and the archive step counts every file a duplicate. The
// reception ends done, as one whose files were all sent before does,
// rather than quarantined with nothing held.
func (p *Pipeline) identifyDuplicates(ctx context.Context, w tenant.Work, r tenant.Reception) error {
	catalog, err := p.catalogLabels(ctx, r.StudyUID, nil)
	if err != nil {
		return err
	}
	s := catalog.Study
	if s == nil {
		return fault.New(fault.Internal, "a retry's duplicates name a study the catalog does not hold")
	}
	p.at("identify.before-step")
	if _, err := p.step(ctx, w, tenant.ReceptionStep{ID: r.ID, From: reception.Complete, Event: reception.Identify,
		PatientLabel: s.PatientLabel, StudyLabel: s.StudyLabel, Storage: s.Storage, Route: s.Route.Archived()}); err != nil {
		return err
	}
	p.at("identify.after-step")
	next := unitFor(kindArchive, r.ID, p.now())
	return p.complete(ctx, w, &next)
}

// holdBadSeries holds the files of each series whose series label cannot be
// made, and returns how many series can go on. under are the labels a
// prepared study gave (seriesLabelOf).
func (p *Pipeline) holdBadSeries(ctx context.Context, w tenant.Work, r tenant.Reception, groups []seriesUID, catalog tenant.CatalogLabels, rule *naming.Rule,
	under label.Path) (int, error) {
	left := 0
	var records []tenant.QuarantinedFile
	for _, g := range groups {
		if _, ok := catalog.Series[g.uid]; ok {
			left++
			continue
		}
		_, lf, err := p.seriesLabelOf(ctx, rule, g, p.counters(ctx, r.StudyUID, g.uid, reserveNone), under, catalog.Study)
		if err != nil {
			return 0, err
		}
		if lf != nil {
			for _, f := range g.files {
				records = append(records, p.holdRecord(r, f, tenant.QuarantineBadLabel, lf.details()))
			}
			continue
		}
		left++
	}
	return left, p.hold(ctx, w, records)
}

// holdEverything holds every file of the reception with the label fault,
// then ends it as quarantined.
func (p *Pipeline) holdEverything(ctx context.Context, w tenant.Work, r tenant.Reception, groups []seriesUID, lf *labelFault) error {
	var records []tenant.QuarantinedFile
	for _, g := range groups {
		for _, f := range g.files {
			records = append(records, p.holdRecord(r, f, tenant.QuarantineBadLabel, lf.details()))
		}
	}
	if err := p.hold(ctx, w, records); err != nil {
		return err
	}
	return p.quarantineAll(ctx, w, r)
}

// quarantineAll ends a reception none of whose files can go on, and
// completes its unit with nothing after it.
func (p *Pipeline) quarantineAll(ctx context.Context, w tenant.Work, r tenant.Reception) error {
	p.at("step.before-quarantine")
	if _, err := p.step(ctx, w, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quarantine}); err != nil {
		return err
	}
	return p.complete(ctx, w, nil)
}
