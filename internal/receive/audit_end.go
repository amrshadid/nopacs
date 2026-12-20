// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// endedAuditID returns the id of a reception's ended entry. It is made from
// the reception's id, so an entry written twice (a step taken again after a
// crash between the step and its entry) is refused the second time and the
// log holds one entry for each reception, however many times it is tried.
func endedAuditID(receptionID string) string {
	sum := sha256.Sum256([]byte(receptionID))
	return "end-" + hex.EncodeToString(sum[:])[:56]
}

// endedEntry returns the audit entry of a reception that reached an end:
// which receiver took it, who sent it (the calling AE titles, the keys whose
// requests brought the files), its study by labels, and what became of its
// files. Never a file's name, a value of its header or an original
// identifier: the labels are the archive's own.
func endedEntry(tenantName string, r tenant.Reception, now time.Time) master.AuditEntry {
	d := map[string]string{
		reception.AuditDetailReception: r.ID,
		reception.AuditDetailReceiver:  r.Receiver,
		reception.AuditDetailState:     string(r.State),
		reception.AuditDetailReceived:  strconv.FormatInt(r.Counts.FilesReceived, 10),
		reception.AuditDetailArchived:  strconv.FormatInt(r.Counts.FilesArchived, 10),
		reception.AuditDetailHeld:      strconv.FormatInt(r.Counts.FilesQuarantined, 10),
		reception.AuditDetailDuplicate: strconv.FormatInt(r.Counts.FilesDuplicate, 10),
	}
	if ae := clipList(r.CallingAETitles); ae != "" {
		d[reception.AuditDetailCallingAE] = ae
	}
	if k := clipList(r.KeyIDs); k != "" {
		d[reception.AuditDetailKeyIDs] = k
	}
	e := master.AuditEntry{ID: endedAuditID(r.ID), Time: r.Ended, LocalUser: "server", Method: reception.AuditMethodEnded,
		TenantName: tenantName, Outcome: master.OutcomeDone, Details: d}
	if e.Time.IsZero() {
		e.Time = now
	}
	if r.PatientLabel != "" && r.StudyLabel != "" {
		e.Object = r.PatientLabel + "/" + r.StudyLabel
	}
	if r.State == reception.Failed {
		e.Outcome = master.OutcomeFailed
		e.Reason = clip(r.Failure, master.MaxAuditReasonLength)
	}
	return e
}

// clipList joins values with commas, leaving off the ones that do not fit in
// one detail.
func clipList(values []string) string {
	var b strings.Builder
	for _, v := range values {
		if b.Len()+len(v)+1 > master.MaxAuditDetailValueLength {
			break
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(v)
	}
	return b.String()
}

// clip cuts s to at most n bytes.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

// recordEnded writes the audit entry of a reception that reached an end, once.
// A reception that has not ended writes nothing. The entry's id is made from
// the reception's, so it is written again, harmlessly, wherever the pipeline
// finds an ended reception it cannot be sure it recorded (the step was taken
// and the process stopped before the entry): the log's refusal of an id it
// holds is the answer "already recorded". Any other failure is returned, so
// the unit is tried again.
func (p *Pipeline) recordEnded(ctx context.Context, r tenant.Reception) error {
	if !r.State.Ended() {
		return nil
	}
	e := endedEntry(p.cfg.Tenant, r, p.now())
	if err := p.store.AppendAudit(ctx, e); err != nil && !errors.Is(err, master.ErrDuplicateAuditID) {
		return err
	}
	return nil
}

// recordFailed writes the ended entry of the reception a unit that gave up
// failed in the same transaction as its failure (FailWork); the entry is not
// in that transaction, so a failure to write it is logged and the next pass
// over the reception, which finds it ended, writes it.
func (p *Pipeline) recordFailed(ctx context.Context, w tenant.Work) {
	if w.ReceptionID == "" {
		return
	}
	r, _, err := p.store.Reception(ctx, w.ReceptionID)
	if err == nil {
		err = p.recordEnded(ctx, r)
	}
	if err != nil {
		p.log.Warn("the audit entry of a failed reception could not be written", "reception", w.ReceptionID, "reason", safe(err))
	}
}
