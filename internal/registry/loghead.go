// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The details a removal's entry holds of where the tenant's own audit log
// stood when it was removed (LogHead).
const (
	// DetailAuditEntry is the id of the newest entry of the tenant's log.
	DetailAuditEntry = "audit_entry"
	// DetailAuditEntryTime is that entry's time, RFC 3339 with
	// nanoseconds.
	DetailAuditEntryTime = "audit_entry_time"
	// DetailAuditSeq is the last seq of the log's latest checkpoint.
	DetailAuditSeq = "audit_seq"
	// DetailAuditDigest is that checkpoint's digest, in hex.
	DetailAuditDigest = "audit_digest"
	// DetailAnchorSeq is the seq of the master's anchor of the tenant's log.
	DetailAnchorSeq = "anchor_seq"
	// DetailAnchorDigest is that anchor's digest, in hex.
	DetailAnchorDigest = "anchor_digest"
	// DetailChangeMark is the tenant database's change mark
	// (tenant.ChangeMarks).
	DetailChangeMark = "change_mark"
)

// LogHead is where a tenant's database stood when it was removed: its
// change mark, its audit log's newest entry and latest checkpoint, and the
// master's anchor of the log. A restore refuses a database that does not
// reach it (CheckHead): a copy of the tenant's database taken before its
// last changes holds the naming key a removal proves too, and taken back it
// would undo those changes without a trace. The change mark covers the
// changes no audit entry records (a DIMSE reception, a job's step); the
// log's parts cover a database whose mark was set by hand. A zero part was
// not there to keep (an empty log, a log never sealed, a master that never
// anchored it) and is not checked.
type LogHead struct {
	// Mark is the database's change mark.
	Mark int64
	// Entry and EntryTime are the newest entry's id and time.
	Entry     string
	EntryTime time.Time
	// Checkpoint is the log's latest checkpoint: its To and Digest.
	Checkpoint master.AuditAnchor
	// Anchor is the master's anchor of the log, which a restore keeps again.
	Anchor master.AuditAnchor
}

// Empty reports whether h holds nothing to check: the removal could not
// read the database.
func (h LogHead) Empty() bool {
	return h.Mark == 0 && h.Entry == "" && h.Checkpoint.To == 0 && h.Anchor.To == 0
}

// details returns h as a removal's entry keeps it.
func (h LogHead) details() map[string]string {
	d := map[string]string{}
	if h.Mark > 0 {
		d[DetailChangeMark] = strconv.FormatInt(h.Mark, 10)
	}
	if h.Entry != "" {
		d[DetailAuditEntry] = h.Entry
		d[DetailAuditEntryTime] = h.EntryTime.UTC().Format(time.RFC3339Nano)
	}
	if h.Checkpoint.To > 0 {
		d[DetailAuditSeq] = strconv.FormatInt(h.Checkpoint.To, 10)
		d[DetailAuditDigest] = hex.EncodeToString(h.Checkpoint.Digest[:])
	}
	if h.Anchor.To > 0 {
		d[DetailAnchorSeq] = strconv.FormatInt(h.Anchor.To, 10)
		d[DetailAnchorDigest] = hex.EncodeToString(h.Anchor.Digest[:])
	}
	return d
}

// LogHeadOf reads the LogHead of the tenant whose id is id back from its
// removal's entry details. A part the entry does not hold stays zero; a
// part it holds that does not parse is Internal, since only the registry
// writes it.
func LogHeadOf(id string, details map[string]string) (LogHead, error) {
	var h LogHead
	bad := func(what string) error {
		return fault.New(fault.Internal, "registry: the removal's entry holds a "+what+" that does not parse")
	}
	if m := details[DetailChangeMark]; m != "" {
		n, err := strconv.ParseInt(m, 10, 64)
		if err != nil || n < 1 {
			return LogHead{}, bad("change mark")
		}
		h.Mark = n
	}
	if e := details[DetailAuditEntry]; e != "" {
		at, err := time.Parse(time.RFC3339Nano, details[DetailAuditEntryTime])
		if err != nil || master.ValidateID("audit entry id", e) != nil {
			return LogHead{}, bad("newest audit entry")
		}
		h.Entry, h.EntryTime = e, at
	}
	anchor := func(seqKey, digestKey, what string) (master.AuditAnchor, error) {
		s := details[seqKey]
		if s == "" {
			return master.AuditAnchor{}, nil
		}
		to, err := strconv.ParseInt(s, 10, 64)
		raw, derr := hex.DecodeString(details[digestKey])
		if err != nil || to < 1 || derr != nil || len(raw) != master.AuditDigestSize {
			return master.AuditAnchor{}, bad(what)
		}
		a := master.AuditAnchor{Log: id, To: to}
		copy(a.Digest[:], raw)
		return a, nil
	}
	var err error
	if h.Checkpoint, err = anchor(DetailAuditSeq, DetailAuditDigest, "checkpoint"); err != nil {
		return LogHead{}, err
	}
	if h.Anchor, err = anchor(DetailAnchorSeq, DetailAnchorDigest, "anchor"); err != nil {
		return LogHead{}, err
	}
	return h, nil
}

// readLogHead reads the LogHead of the tenant whose id is id from its
// store st and from the master.
func (r *Registry) readLogHead(ctx context.Context, id string, st tenant.Store) (LogHead, error) {
	var h LogHead
	if cm, ok := st.(tenant.ChangeMarks); ok {
		m, err := cm.ChangeMark(ctx)
		if err != nil {
			return LogHead{}, err
		}
		h.Mark = m
	}
	newest, _, err := st.ListAudit(ctx, master.AuditFilter{}, master.Page{Limit: 1})
	if err != nil {
		return LogHead{}, err
	}
	if len(newest) == 1 {
		h.Entry, h.EntryTime = newest[0].ID, newest[0].Time
	}
	if sr, ok := st.(master.AuditSealReads); ok {
		latest, err := sr.RecentAuditCheckpoints(ctx, 0, 1)
		if err != nil {
			return LogHead{}, err
		}
		if len(latest) == 1 {
			h.Checkpoint = master.AuditAnchor{Log: id, To: latest[0].To, Digest: latest[0].Digest}
		}
	}
	if mr, ok := r.cfg.Master.(master.AuditSealReads); ok {
		anchors, err := mr.AuditAnchors(ctx)
		if err != nil {
			return LogHead{}, err
		}
		for _, a := range anchors {
			if a.Log == id {
				h.Anchor = a
			}
		}
	}
	return h, nil
}

// CheckHead returns nil when st, a removed tenant's database opened by
// OpenRemoved, reaches h: its change mark is at least h's, its log holds
// h's newest entry, and it holds a checkpoint at each of h's seqs with its
// digest, which verify (the installation's check of a checkpoint's
// signature, auditseal.CheckSigned) accepts, so a row written by hand to
// match fails. Otherwise it is Precondition, saying the database is an
// older copy than the removal left.
func (r *Registry) CheckHead(ctx context.Context, st tenant.Store, h LogHead, verify func(master.AuditCheckpoint) error) error {
	older := func(what string) error {
		return fault.New(fault.Precondition, "the database is an older copy of the tenant than its removal left: "+what+
			"; restoring it would undo the changes made since, so give the database the removal left")
	}
	if h.Mark > 0 {
		cm, ok := st.(tenant.ChangeMarks)
		if !ok {
			return fault.New(fault.Internal, "registry: the tenant's store keeps no change mark")
		}
		m, err := cm.ChangeMark(ctx)
		if err != nil {
			return err
		}
		if m < h.Mark {
			return older("its change mark is " + strconv.FormatInt(m, 10) + ", below the " + strconv.FormatInt(h.Mark, 10) + " the removal found")
		}
	}
	if h.Entry != "" {
		found, err := holdsEntry(ctx, st, h.Entry, h.EntryTime)
		if err != nil {
			return err
		}
		if !found {
			return older("its audit log lacks the newest entry the removal found, " + h.Entry)
		}
	}
	for _, a := range []master.AuditAnchor{h.Checkpoint, h.Anchor} {
		if a.To < 1 {
			continue
		}
		sr, ok := st.(master.AuditSealReads)
		if !ok {
			return fault.New(fault.Internal, "registry: the tenant's store does not read its audit seal")
		}
		cps, err := sr.AuditCheckpoints(ctx, a.To, 1)
		if err != nil {
			return err
		}
		if len(cps) == 0 || cps[0].To != a.To || cps[0].Digest != a.Digest {
			return older("its audit log lacks the checkpoint at seq " + strconv.FormatInt(a.To, 10) + " the removal found")
		}
		if err := verify(cps[0]); err != nil {
			return fault.New(fault.Precondition, "the database's audit checkpoint at seq "+strconv.FormatInt(a.To, 10)+
				" does not verify under this installation's seal key: "+fault.Message(err))
		}
	}
	return nil
}

// holdsEntry reports whether st's audit log holds the entry with this id,
// written at this time: the entries of that microsecond are read, a few.
func holdsEntry(ctx context.Context, st tenant.Store, id string, at time.Time) (bool, error) {
	f := master.AuditFilter{Since: at, Until: at.Add(time.Microsecond)}
	cursor := ""
	for {
		entries, next, err := st.ListAudit(ctx, f, master.Page{Limit: master.MaxPageLimit, Cursor: cursor})
		if err != nil {
			return false, err
		}
		for _, e := range entries {
			if e.ID == id {
				return true, nil
			}
		}
		if next == "" {
			return false, nil
		}
		cursor = next
	}
}
