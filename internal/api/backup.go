// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/snapshot"
)

// CreateBackup streams an encrypted backup of the installation while the
// server runs (backup.proto). It is made by backup.Create, the one writer
// the command made with the server stopped uses too, and the backups the
// server makes by itself (backup.Maker), from the same
// snapshot reads (snapshot.Database.Snapshot): the master's database, then
// each tenant's, each in its own read transaction, so a section stands for
// its own moment and the server keeps writing meanwhile (backup.Create says
// why sections a few seconds apart restore whole).
//
// Memory is bounded: the file is encrypted as it is written and sent in
// messages of at most 1 MiB, holding one at a time, and a Send waits on the
// client's flow control, so the reads wait on the client. A read
// transaction held open takes no lock and holds no writer back on either
// database: on SQLite readers and the writer go on beside it (write-ahead
// log); on Postgres a read-only transaction at repeatable read waits on
// nothing, and the event feed orders its writers by a lock of its own (the
// feed's row), never by the oldest open transaction, so events go on being
// written and read during the backup. What it costs while it is open is
// space: SQLite's log cannot be reset past it, and Postgres keeps every old
// row version of the whole cluster it may still read (vacuum is held back).
//
// So a backup is bounded twice. A client that reads nothing is cut by the
// server's write stall bound (server.StallTimeout, 5 minutes): the Send
// fails. A client that reads slowly but steadily passes that bound at each
// write, so the whole backup is bounded by backup.max-duration, read when
// it starts: past it the backup's context ends, its read is stopped at the
// next row or write, and the stream ends with resource exhausted naming the
// setting, without its summary, which the client must take as no backup. A
// key revoked meanwhile ends it within RecheckInterval (watchKey) in the
// same way; while a Send waits on a client that reads nothing, no byte
// leaves either, and the stall bound ends it.
//
// One backup or export runs at a time; another is answered resource
// exhausted. The audit's sealing pass is paused for the backup's length
// (its passes skipped, not waited on), so no database is read holding an
// anchor of a checkpoint that another database's section, read earlier,
// does not hold. The entry that opens the stream is written to the
// installation's log before anything is read, and a backup whose entry
// cannot be written is refused: it is the largest read the API answers. The
// entry that ends it is written as every other request's.
func (s backupService) CreateBackup(ctx context.Context, _ *v1.CreateBackupRequest, stream nopacsv1connect.BackupServiceCreateBackupServerStream) error {
	c := s.c
	// A backup holds every tenant's configuration and audit log: the key
	// is checked again before anything is read, as a change's is, and then
	// every RecheckInterval while the stream is open (watchKey).
	d, err := c.changing(ctx, nopacsv1connect.BackupServiceCreateBackupProcedure)
	if err != nil {
		return err
	}
	sm, ok := c.master.(snapshot.Database)
	if !ok {
		return c.fail(d, fault.New(fault.Internal, "api: the master database cannot be backed up"))
	}
	run, err := c.backupMaker(sm).Begin(ctx)
	if err != nil {
		return c.fail(d, err)
	}
	defer run.End()
	ctx = run.Context()
	held := backup.TenantDetails(run.Tenants())
	opened := d.Entry(master.OutcomeDone, "", access.Facts{Details: withDetails(held, map[string]string{detailStream: "opened"})})
	if err := c.master.AppendAudit(ctx, opened); err != nil {
		if past := run.PastLimit(); past != nil {
			return c.fail(d, past)
		}
		c.log.Error("api: the entry that opens a backup could not be written; the backup was refused",
			"request_id", opened.RequestID, "method", opened.Method, "error", err.Error())
		return c.toAPI(d, fault.New(fault.Unavailable, "the installation's audit log cannot be written now; no backup was made"))
	}

	ctx, stop := c.watchKey(ctx, d)
	defer stop()
	w := &chunkWriter{send: func(b []byte) error {
		return stream.Send(&v1.CreateBackupResponse{Kind: &v1.CreateBackupResponse_Data{Data: b}})
	}}
	sum, err := run.Write(ctx, w)
	if err == nil {
		err = w.flush()
	}
	if err == nil {
		if err = stream.Send(&v1.CreateBackupResponse{Kind: &v1.CreateBackupResponse_Summary{Summary: summaryMessage(backup.Format, sum)}}); err != nil {
			err = fault.Wrap(fault.Unavailable, err, "the summary could not be sent")
		}
	}
	end := func(how string, more map[string]string) access.Facts {
		return access.Facts{Details: withDetails(withDetails(held, more), map[string]string{detailStream: "ended", detailEnded: how})}
	}
	if refusal, ok := refusedWhileOpen(ctx); ok {
		// Confirm recorded the refusal.
		return c.toAPI(d, refusal)
	}
	past := run.PastLimit()
	switch {
	case err == nil:
		c.record(d, nil, master.OutcomeDone, "", end("complete", map[string]string{
			detailSizeBytes: strconv.FormatInt(sum.Size, 10), detailSHA256: hex.EncodeToString(sum.SHA256)}))
		return nil
	case past != nil:
		c.record(d, nil, master.OutcomeFailed, fault.Message(past), end("max_duration", nil))
		return c.toAPI(d, past)
	case ctx.Err() != nil:
		c.record(d, nil, master.OutcomeFailed, "the stream ended before its summary: the client went away or the server stopped; it is no backup",
			end("canceled", nil))
		return c.toAPI(d, fault.Wrap(fault.Unavailable, ctx.Err(), "the backup ended before its summary"))
	}
	return c.failWith(d, nil, end(strings.ReplaceAll(fault.KindOf(err).String(), " ", "_"), nil), err)
}

// backupMaker returns what makes a backup of the installation as it runs,
// from sm, its master database: package backup's one way, which the backups
// the server makes by itself take too.
func (c *core) backupMaker(sm snapshot.Database) backup.Maker {
	limit := c.values().BackupMaxDuration
	if set := c.seams.backupLimit; set != 0 {
		limit = func(context.Context) (time.Duration, error) { return set, nil }
	}
	tenants := func(ctx context.Context) ([]backup.Database, error) {
		return backup.RunningTenants(ctx, c.master, c.reg.Reader)
	}
	if wrap := c.seams.backupDatabase; wrap != nil {
		sm = wrap("", sm)
		list := tenants
		tenants = func(ctx context.Context) ([]backup.Database, error) {
			dbs, err := list(ctx)
			for i := range dbs {
				dbs[i].DB = wrap(dbs[i].Tenant, dbs[i].DB)
			}
			return dbs, err
		}
	}
	return backup.Maker{Installation: c.installation, Keys: c.keys, Master: sm, Tenants: tenants, MaxDuration: limit,
		SealPause: c.sealPause, Slot: c.exports, Now: c.now}
}
