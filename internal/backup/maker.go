// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The details that name the tenants a backup holds in its audit entries
// (TenantDetails).
const (
	// detailTenants is how many tenants the backup holds.
	detailTenants = "tenants"
	// detailTenantNames is their names, joined by commas, cut to what an
	// entry's detail holds (master.MaxAuditDetailValueLength) and then
	// ending in "...": every name is in the backup itself.
	detailTenantNames = "tenant_names"
)

// Maker makes backups of the installation while its server runs: the one
// way to, for a backup the API answers and for one the server makes by
// itself. It holds what both must do the same: one backup or export at a
// time, the bound of backup.max-duration, no audit log sealed meanwhile, and
// every tenant or nothing. What differs, who asked, the audit entries and
// where the bytes go, is the caller's.
type Maker struct {
	// Installation is the installation's id.
	Installation string
	// Keys is the installation key file.
	Keys *secret.Keys
	// Master is the master database.
	Master snapshot.Database
	// Tenants lists every tenant's database, in order of name
	// (RunningTenants).
	Tenants func(ctx context.Context) ([]Database, error)
	// MaxDuration reads backup.max-duration, once for each backup.
	MaxDuration func(ctx context.Context) (time.Duration, error)
	// SealPause keeps the audit's sealing pass from sealing until the
	// function it returns is called; nil for a server that seals nothing.
	// Without it a database could be read holding an anchor of a checkpoint
	// that another database's section, read earlier, does not hold.
	SealPause func(ctx context.Context) (resume func(), err error)
	// Slot is the server's one place for a backup or an export.
	Slot *Slot
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Session is one backup being made: it holds the server's one place for a
// backup, and the sealing pass paused, until End.
type Session struct {
	m       Maker
	ctx     context.Context
	tenants []Database
	undo    []func()
}

// Begin takes what a backup holds while it is made and lists the tenants it
// will read. ErrOneAtATime when another backup or an export runs; Exhausted
// naming the setting when backup.max-duration passed already. The caller
// ends the session, whatever became of it.
func (m Maker) Begin(ctx context.Context) (_ *Session, err error) {
	if m.Slot == nil || m.Tenants == nil || m.MaxDuration == nil {
		return nil, fault.New(fault.Internal, "backup: a maker needs the server's place for a backup, its tenants and its time limit")
	}
	if err := m.Slot.TakeBackup(); err != nil {
		return nil, err
	}
	s := &Session{m: m, undo: []func(){m.Slot.EndBackup}}
	defer func() {
		if err != nil {
			s.End()
		}
	}()
	limit, err := m.MaxDuration(ctx)
	if err != nil {
		return nil, err
	}
	var stop context.CancelFunc
	s.ctx, stop = context.WithTimeoutCause(ctx, limit, errPastMaxDuration{limit})
	s.undo = append(s.undo, stop)
	if m.SealPause != nil {
		resume, err := m.SealPause(s.ctx)
		if err != nil {
			return nil, s.orPastLimit(err)
		}
		s.undo = append(s.undo, resume)
	}
	if s.tenants, err = m.Tenants(s.ctx); err != nil {
		return nil, s.orPastLimit(err)
	}
	return s, nil
}

// Context is the context the backup is made under: the caller's, ended when
// backup.max-duration passes.
func (s *Session) Context() context.Context { return s.ctx }

// Tenants are the databases of the tenants the backup reads.
func (s *Session) Tenants() []Database { return s.tenants }

// Write writes the backup to out (Create). ctx is Context or one made from
// it.
func (s *Session) Write(ctx context.Context, out io.Writer) (Summary, error) {
	return Create(ctx, CreateConfig{Installation: s.m.Installation, Keys: s.m.Keys, Master: s.m.Master, Tenants: s.tenants, Out: out, Now: s.m.Now})
}

// End gives back what the backup held: the sealing pass goes on, and
// another backup may begin. A second End does nothing.
func (s *Session) End() {
	for i := len(s.undo) - 1; i >= 0; i-- {
		s.undo[i]()
	}
	s.undo = nil
}

// PastLimit returns the Exhausted error of a backup that ran past
// backup.max-duration, or nil. A step the bound cut short fails with an
// error of its own, which says nothing of the setting, so a caller asks
// here first.
func (s *Session) PastLimit() error {
	var past errPastMaxDuration
	if errors.As(context.Cause(s.ctx), &past) {
		return fault.New(fault.Exhausted, past.Error())
	}
	return nil
}

// orPastLimit returns PastLimit, or err when the bound has not passed.
func (s *Session) orPastLimit(err error) error {
	if past := s.PastLimit(); past != nil {
		return past
	}
	return err
}

// errPastMaxDuration is the cause of a backup's context ended by
// backup.max-duration.
type errPastMaxDuration struct{ limit time.Duration }

// Error says what ended the backup and what to do.
func (e errPastMaxDuration) Error() string {
	return "the backup ran past " + settings.BackupMaxDuration + " (" + e.limit.String() + ") and was stopped; it is no backup: " +
		"take it again from a client nearer the server, or raise the setting"
}

// RunningTenants returns the database of every tenant the master lists, in
// order of name, as the running server serves it now, which reader answers
// (registry.Registry.Reader): a tenant that is ready, moved or fenced (whose
// database is read as it stands). Any other tenant, and one whose database
// cannot be read as a snapshot, fails the backup, naming it: a backup is of
// the whole installation or nothing, rather than one leaving out a tenant a
// person would believe was kept.
func RunningTenants(ctx context.Context, m master.Store, reader func(name string) (tenant.Store, error)) ([]Database, error) {
	var out []Database
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		rows, next, err := m.ListTenants(ctx, page)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			st, err := reader(row.Name)
			if err != nil {
				return nil, fault.Wrap(fault.Unavailable, err, "the tenant "+row.Name+" cannot be backed up, and a backup is of the whole installation or nothing: "+
					fault.Message(err))
			}
			sdb, ok := st.(snapshot.Database)
			if !ok {
				return nil, fault.New(fault.Internal, "backup: the tenant "+row.Name+"'s database cannot be backed up")
			}
			out = append(out, Database{Tenant: row.Name, TenantID: row.ID, Driver: row.Driver, DB: sdb})
		}
		if next == "" {
			return out, nil
		}
		page.Cursor = next
	}
}

// TenantDetails returns the details of an audit entry that name the tenants
// a backup holds.
func TenantDetails(tenants []Database) map[string]string {
	names := make([]string, 0, len(tenants))
	for _, t := range tenants {
		names = append(names, t.Tenant)
	}
	joined := strings.Join(names, ",")
	if len(joined) > master.MaxAuditDetailValueLength {
		joined = joined[:master.MaxAuditDetailValueLength-3]
		if i := strings.LastIndexByte(joined, ','); i > 0 {
			joined = joined[:i+1]
		}
		joined += "..."
	}
	return map[string]string{detailTenants: strconv.Itoa(len(tenants)), detailTenantNames: joined}
}
