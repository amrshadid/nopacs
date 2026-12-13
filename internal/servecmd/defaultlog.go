// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	stdlog "log"
	"log/slog"
)

// routeDefaultLog makes l the process's default slog logger for as long as
// the server runs, and returns what puts the earlier one back. A package
// that has no logger of its own to hand (a database driver warning once of
// a stored search attribute it must leave out) writes through slog's
// default; without this its line would go to standard error as text, past
// the log's format, file and syslog.
//
// slog.SetDefault also points the standard log package at l. That package
// writes free text, which the log's schema does not take as a message, and
// the server already routes the one user it knows of, net/http's error log
// (server.httpErrorLog), so the standard log package is put back where it
// wrote before.
func routeDefaultLog(l *slog.Logger) (restore func()) {
	previous := slog.Default()
	out, flags, prefix := stdlog.Writer(), stdlog.Flags(), stdlog.Prefix()
	keep := func() {
		stdlog.SetOutput(out)
		stdlog.SetFlags(flags)
		stdlog.SetPrefix(prefix)
	}
	slog.SetDefault(l)
	keep()
	return func() {
		slog.SetDefault(previous)
		keep()
	}
}
