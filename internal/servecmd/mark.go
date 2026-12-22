// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"fmt"
	"io"
	"runtime"

	"github.com/amrshadid/nopacs/internal/brand"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/version"
)

// printMark writes the mark, the version and where the server serves to
// standard error, once, before the log starts, and only when standard error
// is a terminal: a person who started the server by hand sees what it is; a
// service manager, a container or a file gets the log and nothing else, so
// log shippers never meet a line that is not a log record.
func printMark(opts Options, f serveFlags) {
	if !output.IsTerminal(opts.Stderr) {
		return
	}
	color := opts.Getenv("NO_COLOR") == "" && opts.Getenv("TERM") != "dumb" && runtime.GOOS != "windows"
	writeMark(opts.Stderr, color, f)
}

// writeMark draws the name in block letters, with what the product is and
// its version under them, then the addresses, in bold when color is true, and
// a blank line after it.
func writeMark(w io.Writer, color bool, f serveFlags) {
	var paint func(string) string
	if color {
		paint = brand.ANSI
	}
	lines := brand.Lines(paint)
	lines = append(lines, "", brand.Name+" · "+brand.Tagline, "version "+version.Get().Version)
	for _, l := range lines {
		// An error here is a closed stderr; the log that follows meets it too.
		_, _ = fmt.Fprintln(w, l)
	}
	_, _ = fmt.Fprintln(w, "local socket "+installation.SocketPath(f.dataDir))
	if f.listen != "" {
		scheme := "http://"
		if f.tlsCert != "" {
			scheme = "https://"
		}
		_, _ = fmt.Fprintln(w, "network      "+scheme+f.listen)
	}
	_, _ = fmt.Fprintln(w)
}
