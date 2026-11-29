package rebuild

import (
	"fmt"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// rowsPage is how many corrections one read of the tenant's rows asks for.
const rowsPage = 500

// readRows returns the corrections of the tenant's database that hide or
// move a tree, as records, each answered by decide. The rows, not the
// records on a storage, are what says a correction was made: a record
// removed, or one that never reached a storage, would otherwise show again
// what the correction withdrew. A correction a record also names is
// applied once (hides.addRows). Without decide the rows are not read: the
// caller applies each record as it reads.
func (u *unitRun) readRows(decide decider) ([]rowHide, error) {
	if decide == nil {
		return nil, nil
	}
	var out []rowHide
	page := master.Page{Limit: rowsPage}
	filter := tenant.CorrectionFilter{Kinds: []record.Kind{record.KindDelete, record.KindRelabel, record.KindMove}}
	for {
		ctx, cancel := u.op()
		rows, next, err := u.p.ListCorrections(ctx, filter, page)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("rebuild: the corrections cannot be listed: %w", err)
		}
		for _, row := range rows {
			if err := u.stopping(); err != nil {
				return nil, err
			}
			ctx, cancel := u.op()
			scans, err := u.p.CorrectionScans(ctx, row.ID)
			cancel()
			if err != nil {
				return nil, fmt.Errorf("rebuild: a correction's scans cannot be read: %w", err)
			}
			c := asRecord(row, scans)
			c, apply, err := decide(c)
			if err != nil {
				return nil, fmt.Errorf("rebuild: a correction cannot be decided: %w", err)
			}
			if apply {
				h := rowHide{c: c, storages: map[string]bool{}}
				for _, s := range scans {
					h.storages[s.Storage] = true
				}
				out = append(out, h)
			}
		}
		if next == "" {
			return out, nil
		}
		page.Cursor = next
	}
}

// asRecord returns row and its scans as the record that names what the row
// hides.
func asRecord(row tenant.Correction, scans []tenant.CorrectionScan) record.Correction {
	c := record.Correction{ID: row.ID, Kind: row.Kind, State: row.State, Level: row.Level}
	for _, s := range scans {
		c.Scans = append(c.Scans, record.Scan{Subject: s.Path.Subject, Session: s.Path.Session, Scan: s.Path.Scan,
			StudyUID: s.StudyUID, SeriesUID: s.SeriesUID})
	}
	switch row.Kind {
	case record.KindDelete:
		if row.Target.Instance != "" {
			c.Instances = []string{row.Target.Instance}
		}
	case record.KindRelabel:
		c.Relabel = &record.Relabel{Level: row.Level, To: row.ToLabel}
	case record.KindMove:
		c.Move = &record.Move{To: row.ToLabel}
	}
	return c
}

// rowHide is a correction read from a row (readRows) and the storages its
// scans are on.
type rowHide struct {
	c        record.Correction
	storages map[string]bool
}

// addRows applies the corrections read from the rows that touch the storage
// being built and that no record on it applied, and returns how many it
// applied: a correction whose scans are all on another storage is that
// storage's to hide.
func (h *hides) addRows(rows []rowHide, storage string) int {
	n := 0
	for _, r := range rows {
		c := r.c
		if h.applied[c.ID] || !r.storages[storage] {
			continue
		}
		h.hide(c)
		n++
	}
	return n
}
