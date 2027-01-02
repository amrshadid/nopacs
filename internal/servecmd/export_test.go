// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"

	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/obs"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/secret"
)

// ServedRoutes returns every route serve registers, with the binary's own
// services, over the installation in dir: each API method's path and each
// plain route's pattern, read from the server itself, so a test that walks
// them walks a route added later too. It serves nothing, and leaves dir as a
// stop does.
func ServedRoutes(ctx context.Context, dir string) (routes []string, err error) {
	lock, err := installation.TakeLock(dir)
	if err != nil {
		return nil, err
	}
	outputs, err := obs.NewOutputs(obs.OutputConfig{Format: obs.JSON, Level: slog.LevelError, Stderr: io.Discard})
	if err != nil {
		return nil, errors.Join(err, lock.Release())
	}
	defer func() { _ = outputs.Close() }()
	opts := Options{Services: APIServices}.withDefaults()
	srv, _, err := open(ctx, opts, serveFlags{dataDir: dir}, dir, filepath.Join(dir, KeyFileName), lock, outputs.Logger, outputs)
	if err != nil {
		return nil, errors.Join(err, lock.Release())
	}
	return srv.Routes(), srv.Stop()
}

// openedClose is how long OpenedHandler's stop gives each part to close. The
// server's own few seconds are for a stop a service manager waits for; the
// last close of a SQLite file flushes it to the disk, which a shared Windows
// test machine has taken longer than that to answer, and a test of requests
// is not a test of its disk.
const openedClose = time.Minute

// OpenedHandler opens the installation in dir as serve does, with the
// binary's own services, without serving it on any listener: it returns the
// handler every listener would serve, a key made admin on the installation
// for the requests a test sends it, and the stop, which leaves dir as a stop
// does. A test sends requests to the handler itself, so the wiring serve
// builds is the one tested.
func OpenedHandler(ctx context.Context, dir string) (h http.Handler, adminKey string, stop func() error, err error) {
	lock, err := installation.TakeLock(dir)
	if err != nil {
		return nil, "", nil, err
	}
	outputs, err := obs.NewOutputs(obs.OutputConfig{Format: obs.JSON, Level: slog.LevelError, Stderr: io.Discard})
	if err != nil {
		return nil, "", nil, errors.Join(err, lock.Release())
	}
	var deps Deps
	opts := Options{Services: func(d Deps) (Built, error) {
		deps = d
		return APIServices(d)
	}, closeWithin: openedClose}.withDefaults()
	srv, reception, err := open(ctx, opts, serveFlags{dataDir: dir}, dir, filepath.Join(dir, KeyFileName), lock, outputs.Logger, outputs)
	if err != nil {
		_ = outputs.Close()
		return nil, "", nil, errors.Join(err, lock.Release())
	}
	// The reception is never started here, but parts of it run from open
	// on (the installation feed's key notices): it is stopped before the
	// server, as serve stops it, so none outlives the master.
	stop = func() error {
		var rerr error
		if reception != nil {
			rctx, cancel := context.WithTimeout(context.Background(), ReceptionStopTimeout)
			rerr = reception.Stop(rctx)
			cancel()
		}
		return errors.Join(rerr, srv.Stop(), outputs.Close())
	}
	made, err := secret.MakeAPIKey()
	if err != nil {
		return nil, "", nil, errors.Join(err, stop())
	}
	setup := func() master.AuditEntry {
		return master.AuditEntry{ID: randid.ID(), Time: time.Now(), Method: "test.setup", Outcome: master.OutcomeDone}
	}
	k := master.Key{ID: made.ID, Hash: made.Hash[:], Holder: "test", Created: time.Now()}
	if err := deps.Master.CreateKey(ctx, k, setup(), master.LocalOperator()); err != nil {
		return nil, "", nil, errors.Join(err, stop())
	}
	g := master.Grant{KeyID: k.ID, Scope: master.Installation, Role: master.RoleAdmin}
	if _, err := deps.Master.SetGrant(ctx, g, setup(), master.LocalOperator()); err != nil {
		return nil, "", nil, errors.Join(err, stop())
	}
	return srv.Handler(), made.Key(), stop, nil
}
