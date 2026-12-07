// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"log/slog"
	"time"

	"github.com/amrshadid/nopacs/internal/auditmsg"
	"github.com/amrshadid/nopacs/internal/clock"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
)

// lifecycleWrite is the longest the server waits for the master to take the
// entry of its start or its stop: a master that does not answer must not hold
// a start or a stop for ever, and the entry it could not take is logged.
const lifecycleWrite = 5 * time.Second

// lifecycleAudit writes the entries of the server's own life to the
// installation's audit log: that it started serving and that it began to
// stop. A person reading the log, or a system reading its DICOM audit
// messages (Application Activity, PS3.15 A.5.3.1), then sees when the
// archive was up and when it was not. It is a Runner listed last of the
// runners: it starts after the listeners and the pipelines are up, and
// stops first, while every database is still open.
type lifecycleAudit struct {
	m      master.Store
	log    *slog.Logger
	listen string
}

// Start writes the entry of the start.
func (l lifecycleAudit) Start(ctx context.Context) error {
	l.write(ctx, auditmsg.MethodServerStarted)
	return nil
}

// Stop writes the entry of the stop. It never fails the stop.
func (l lifecycleAudit) Stop(ctx context.Context) error {
	l.write(ctx, auditmsg.MethodServerStopped)
	return nil
}

// write appends the entry of method, written by the server itself, to the
// installation's log; a failure is logged, never returned.
func (l lifecycleAudit) write(ctx context.Context, method string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lifecycleWrite)
	defer cancel()
	e := master.AuditEntry{ID: randid.ID(), Time: clock.Now().UTC().Truncate(time.Microsecond), LocalUser: "server",
		Method: method, Outcome: master.OutcomeDone}
	if l.listen != "" {
		e.Details = map[string]string{"listen": l.listen}
	}
	if err := l.m.AppendAudit(ctx, e); err != nil {
		l.log.Warn("server: the audit entry of the server's own start or stop could not be written", "method", method, "error", err)
	}
}
