// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"

	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/obs"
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
