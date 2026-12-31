// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// errClaimedElsewhere is a step that must wait: another reception in flight
// claims some of its instances. It is tried again through the unit's retry
// delay, by which time that reception has confirmed them (a held answer) or
// let them go (they can be claimed).
var errClaimedElsewhere = fault.New(fault.Unavailable, "another reception in flight claims some of these instances; the step is tried again later")

// archive writes an identified reception's files to its storage and commits
// them to the catalog, one series at a time.
//
// Order of effects, each safe to repeat or to stop after (archiveSeries gives
// the order inside one series):
//
//  1. Read the reception. One past identified took this step before a
//     crash: its unit is completed with the unit its state needs.
//  2. Hold as lost every received file whose incoming copy is gone
//     (dropLost), before any claim, and count a duplicate each one a retried
//     reception let go as one. Then for each series, in order of UID: its series label from the catalog, or
//     the receiver's rule over the same file identify read (the series'
//     files are held with the label reason when it cannot be made: identify
//     held them already, and the record's id makes the second hold
//     nothing); then the series is archived (archiveSeries), which holds the
//     series' files as a label conflict, before any put, when the label
//     is another Series Instance UID's series in the catalog.
//     A study the catalog holds on another storage than the
//     reception's (another reception of the study made it meanwhile)
//     holds every file as unrouted, study_elsewhere, before any put.
//  3. When an instance is claimed by another reception, the step fails
//     here, after every other series is archived, and is tried again after
//     the unit's retry delay; the series done stay done (their claims answer
//     ArchivedBefore on the next run).
//  4. Take the archive step with the duplicate counts, counted afresh on
//     every run from the claims' answers, or the quarantine step when
//     nothing was archived and nothing was a duplicate. Archived counts only
//     files read back equal and committed, and a file that read back other
//     bytes is quarantined and never archived, so a reception's received
//     files are its archived, duplicate and quarantined ones, by
//     construction.
//  5. Complete the unit with the verify unit, in one transaction. A crash
//     between 4 and 5 is taken up by 1.
func (p *Pipeline) archive(ctx context.Context, w tenant.Work) error {
	r, _, err := p.store.Reception(ctx, w.ReceptionID)
	if err != nil {
		return err
	}
	switch {
	case r.State.Ended():
		if err := p.recordEnded(ctx, r); err != nil {
			return err
		}
		return p.complete(ctx, w, nil)
	case r.State == reception.Archived || r.State == reception.Verified:
		return p.completeFor(ctx, w, r)
	case r.State != reception.Identified:
		return fault.New(fault.Internal, "an archive unit names a reception that is not identified")
	}
	if p.cfg.Pause != nil {
		// Entered before the storage is opened and held to the step's end:
		// a switch of the storage waits for this step's puts and commit, or
		// this step waits for the switch and opens the place it leaves.
		release, err := p.cfg.Pause.Enter(ctx, r.Storage)
		if err != nil {
			return err
		}
		defer release()
		p.at("archive.entered")
	}
	store, err := p.cfg.OpenStorage(ctx, r.Storage)
	if err != nil {
		return err
	}
	groups, err := p.receivedBySeries(ctx, r.ID)
	if err != nil {
		return err
	}
	groups, gone, err := p.dropLost(ctx, w, r, groups)
	if err != nil {
		return err
	}
	catalog, err := p.catalogLabels(ctx, r.StudyUID, groups)
	if err != nil {
		return err
	}
	if c := catalog.Study; c != nil && c.Storage != r.Storage {
		// Another reception of the study archived the study on another
		// storage while this one was in flight: its files are held before
		// any is put, rather than put where the study is not.
		return p.holdUnrouted(ctx, w, r, groups, map[string]string{"cause": "study_elsewhere"})
	}
	// The naming rule the study was routed with, as the identify step
	// named it: the rule set version the reception recorded keeps it.
	rule, err := p.ruleForRoute(ctx, r.Receiver, r.Route)
	if err != nil {
		return err
	}
	kept, err := p.heldPaths(ctx, r.ID)
	if err != nil {
		return err
	}
	// A gone file the reception this one retries let go as a duplicate is
	// one here too (dropLost).
	total := seriesResult{dupFiles: gone.files, dupBytes: gone.bytes}
	// Series of contours go after the images they may be drawn on, so one
	// that references a series this step defaces finds it defaced
	// (defaceSeries).
	groups = contoursLast(groups)
	run := newDefaceRun(catalog)
	// The labels a prepared study gave, which the rule is not run for.
	var under label.Path
	if r.Prepared.Study != "" {
		under = label.Path{Patient: r.PatientLabel, Study: r.StudyLabel}
	}
	for _, g := range groups {
		series, ok := catalog.Series[g.uid]
		if !ok {
			path, lf, err := p.seriesLabelOf(ctx, rule, g, p.counters(ctx, r.StudyUID, g.uid, reserveBoth), under, catalog.Study)
			if err != nil {
				return err
			}
			if lf != nil {
				records := make([]tenant.QuarantinedFile, 0, len(g.files))
				for _, f := range g.files {
					records = append(records, p.holdRecord(r, f, tenant.QuarantineBadLabel, lf.details()))
				}
				if err := p.hold(ctx, w, records); err != nil {
					return err
				}
				continue
			}
			series = path.Series
		}
		res, err := p.archiveSeries(ctx, w, r, store, label.Path{Patient: r.PatientLabel, Study: r.StudyLabel, Series: series}, g, kept, catalog.Study, run)
		if err != nil {
			return err
		}
		total.kept += res.kept
		total.dupFiles += res.dupFiles
		total.dupBytes += res.dupBytes
		total.claimed = total.claimed || res.claimed
	}
	if total.claimed {
		return errClaimedElsewhere
	}
	if total.kept == 0 && total.dupFiles == 0 {
		return p.quarantineAll(ctx, w, r)
	}
	p.at("archive.before-step")
	if _, err := p.step(ctx, w, tenant.ReceptionStep{ID: r.ID, From: reception.Identified, Event: reception.Archive,
		Counts: &tenant.StepCounts{FilesDuplicate: total.dupFiles, BytesDuplicate: total.dupBytes}}); err != nil {
		return err
	}
	p.at("archive.after-step")
	next := unitFor(kindVerify, r.ID, p.now())
	return p.complete(ctx, w, &next)
}
