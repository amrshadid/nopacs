// SPDX-License-Identifier: Apache-2.0

package transfer

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// confirmAll finds each copied item in the target's catalog and compares
// what the target received with what the source archived. The target gives
// an instance the UID its receiver's mapping gives (the source's UID when the
// receiver archives as received, its keyed remapping when it de-identifies)
// and records the checksum it received the bytes with: the SHA-256 of the
// source's archived bytes as they are, or the keyed form of it when the
// receiver de-identifies (receive.Pipeline.TransferRow computes the form that
// applies). The copy must be the one the transfer's receiver made, under the
// profile version its routing chose (profileDetail). An item that agrees has the
// topics of its source rows carried to its target rows and its provenance
// recorded in the target, then is confirmed; one whose checksum or profile
// differs fails and is never confirmed; one the target does not hold yet
// waits, and fails once it has waited ConfirmWait.
func (r *Runner) confirmAll(ctx context.Context, tj tenant.TransferJob, tgt Target, rcv tenant.Receiver) (Result, error) {
	pending := 0
	until := r.now()
	after := tenant.TransferItemKey{}
	topics := newTopicCarry(r.cfg.Source)
	for {
		items, err := r.cfg.Source.TransferItems(ctx, tj.Job.ID, tenant.TransferItemCopied, after, pageSize)
		if err != nil {
			return Result{Step: tj.Step}, err
		}
		if len(items) == 0 {
			break
		}
		after = items[len(items)-1].Key()
		rows := make([]receive.TransferRow, len(items))
		uids := make([]string, len(items))
		for i, it := range items {
			if rows[i], err = tgt.TransferRow(ctx, tj.Receiver, it.SOPInstanceUID, it.SHA256); err != nil {
				return Result{Step: tj.Step}, err
			}
			uids[i] = rows[i].SOPInstanceUID
		}
		held, err := tgt.FindTransferred(ctx, uids)
		if err != nil {
			return Result{Step: tj.Step}, err
		}
		var agreed []int
		landed := map[int]label.Path{}
		for i, it := range items {
			f, ok := held[rows[i].SOPInstanceUID]
			switch {
			case !ok && r.now().Sub(it.Copied) >= r.cfg.ConfirmWait:
				if err := r.recordFailed(ctx, tj, it, tenant.FailurePeerUnaccounted, tenant.TransferDetailNotFound); err != nil {
					return Result{Step: tj.Step}, err
				}
			case !ok:
				pending++
				until = r.now().Add(retryWait)
			case f.SHA256 != rows[i].SHA256:
				if err := r.recordFailed(ctx, tj, it, tenant.FailurePeerRefused, tenant.TransferDetailMismatch); err != nil {
					return Result{Step: tj.Step}, err
				}
			case profileDetail(f, tj.Receiver, rcv, it.AsReceived) != "":
				if err := r.recordFailed(ctx, tj, it, tenant.FailurePeerRefused, profileDetail(f, tj.Receiver, rcv, it.AsReceived)); err != nil {
					return Result{Step: tj.Step}, err
				}
			default:
				agreed = append(agreed, i)
				landed[i] = f.Path
				topics.add(it.Path, f.Path)
			}
		}
		// The topics come before the provenance and the confirmation: a
		// pass that stops between them carries them again, which changes
		// nothing, and an item is never confirmed without them. A target row
		// a correction moved after it was found takes none, so the items
		// that land in it fail rather than be confirmed without them.
		carried, err := topics.rows(ctx)
		if err != nil {
			return Result{Step: tj.Step}, err
		}
		missing, err := tgt.CarryTransferTopics(ctx, carried, topicAuthor(tj), r.now())
		if err != nil {
			return Result{Step: tj.Step}, err
		}
		var provenance []tenant.TransferProvenance
		kept := agreed[:0]
		for _, i := range agreed {
			it := items[i]
			if landsIn(landed[i], missing) {
				if err := r.recordFailed(ctx, tj, it, tenant.FailurePeerUnaccounted, tenant.TransferDetailMoved); err != nil {
					return Result{Step: tj.Step}, err
				}
				continue
			}
			kept = append(kept, i)
			p := tenant.TransferProvenance{SOPInstanceUID: rows[i].SOPInstanceUID, SourceTenantID: r.cfg.SourceID, Revision: it.Revision,
				JobID: tj.Job.ID, Recorded: r.now()}
			// The labels of an instance the source archived as received may
			// be an original identifier; those of one it de-identified are
			// the archive's own.
			if !it.AsReceived {
				p.Path = it.Path
			}
			provenance = append(provenance, p)
		}
		if err := tgt.RecordTransferProvenance(ctx, provenance); err != nil {
			return Result{Step: tj.Step}, err
		}
		for _, i := range kept {
			it := items[i]
			rec := tenant.TransferRecord{JobID: tj.Job.ID, Key: it.Key(), State: tenant.TransferItemConfirmed, TargetUID: rows[i].SOPInstanceUID, Now: r.now()}
			if err := r.cfg.Source.RecordTransferItem(ctx, rec); err != nil {
				return Result{Step: tj.Step}, err
			}
		}
	}
	if pending > 0 {
		// Items that wait stay copied, and the cursor passed them: the next
		// pass reads them again.
		return Result{Step: tj.Step, Waiting: true, Until: until}, nil
	}
	return r.afterConfirm(ctx, tj)
}

// profileDetail returns why the copy the target holds is not the one the
// transfer's receiver made under the profile version it was to be
// de-identified with, and "" when it is. PS3.15 Annex E: a de-identified
// copy is the one its profile version made, and the target records that
// version per instance. The target gives an instance the same keyed UID and
// checksum through any of its receivers, so a copy it held already from
// another receiver, under that one's profile, is found as this one: it is
// refused unless its reception's receiver is the transfer's. Then a copy
// archived as received is refused when the source archived it as received
// (it must be de-identified to leave) or when the receiver de-identifies; a
// copy de-identified must hold the version its routing chose (an archive
// rule's, or a release's), or, when the routing chose none, the receiver's
// own as it is now. A receiver whose profile moved to another version
// between the copy and the confirmation fails its copies, so a move keeps
// the source: the safe answer, and the person transfers again.
func profileDetail(f tenant.TransferFound, receiver string, rcv tenant.Receiver, asReceived bool) string {
	switch {
	case f.Receiver != receiver:
		return tenant.TransferDetailReceiver
	case f.Profile.IsZero():
		if asReceived || rcv.Deidentifies() {
			return tenant.TransferDetailNotDeid
		}
	case !f.Chosen.IsZero():
		if f.Profile != f.Chosen {
			return tenant.TransferDetailProfile
		}
	case !rcv.Deidentifies() || f.Profile != rcv.Profile:
		return tenant.TransferDetailRcvProfile
	}
	return ""
}

// landsIn reports whether an item whose series is at p in the target lands
// in a row of missing: the series, its study or its patient.
func landsIn(p label.Path, missing []label.Path) bool {
	for _, m := range missing {
		if m == p || m == (label.Path{Patient: p.Patient, Study: p.Study}) || m == (label.Path{Patient: p.Patient}) {
			return true
		}
	}
	return false
}

// topicAuthor is who the topics a job carries are recorded as added by: the
// key that made the job, or the local operator for a job made without one.
func topicAuthor(tj tenant.TransferJob) string {
	if tj.Job.CreatedByKeyID == "" {
		return tenant.TopicLocalOwner
	}
	return tj.Job.CreatedByKeyID
}

// topicCarry gathers, over one confirming pass, the rows of the target that
// confirmed items land in and the source rows they came from, at each level
// (a series, its study, its patient), and reads each source row's topics
// once.
type topicCarry struct {
	src Source
	// read are the source rows' topics read in this pass, by the row's
	// labels; sent the pairs of source and target rows already given.
	read map[label.Path][]string
	sent map[[2]label.Path]bool
	// next are the pairs gathered since the last rows.
	next [][2]label.Path
}

// newTopicCarry returns an empty gathering over the source src.
func newTopicCarry(src Source) *topicCarry {
	return &topicCarry{src: src, read: map[label.Path][]string{}, sent: map[[2]label.Path]bool{}}
}

// add gathers the rows of a confirmed item: from its series' labels in the
// source to those in the target.
func (t *topicCarry) add(from, to label.Path) {
	for _, pair := range [][2]label.Path{
		{from, to},
		{{Patient: from.Patient, Study: from.Study}, {Patient: to.Patient, Study: to.Study}},
		{{Patient: from.Patient}, {Patient: to.Patient}},
	} {
		if !t.sent[pair] {
			t.sent[pair] = true
			t.next = append(t.next, pair)
		}
	}
}

// rows returns the target rows gathered since the last call with the topics
// of their source rows, leaving out a row whose source holds none. A source
// row gone meanwhile (a correction) holds none.
func (t *topicCarry) rows(ctx context.Context) ([]tenant.TransferTopics, error) {
	var out []tenant.TransferTopics
	for _, pair := range t.next {
		names, ok := t.read[pair[0]]
		if !ok {
			row, err := t.src.TopicsOf(ctx, pair[0], false)
			switch {
			case fault.KindOf(err) == fault.NotFound:
			case err != nil:
				return nil, err
			}
			for _, x := range row.Topics {
				names = append(names, x.Name)
			}
			t.read[pair[0]] = names
		}
		if len(names) > 0 {
			out = append(out, tenant.TransferTopics{Path: pair[1], Names: names})
		}
	}
	t.next = t.next[:0]
	return out, nil
}

// recordFailed records an item as failed with the code and detail.
func (r *Runner) recordFailed(ctx context.Context, tj tenant.TransferJob, it tenant.TransferItem, code tenant.JobFailureCode, detail string) error {
	return r.cfg.Source.RecordTransferItem(ctx, tenant.TransferRecord{JobID: tj.Job.ID, Key: it.Key(), State: tenant.TransferItemFailed,
		Code: code, Detail: detail, Now: r.now()})
}
