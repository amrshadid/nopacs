// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bufio"

	"github.com/amrshadid/nopacs/internal/exportrows"
)

// newExportWriter returns a writer of req's rows to w, through the package
// the download packages' metadata tables are written by too.
func newExportWriter(w *bufio.Writer, req exportRequest) *exportrows.Writer {
	cols := make([]exportrows.Column, len(req.columns))
	for i, f := range req.columns {
		cols[i] = exportrows.Column{Name: f.name, Number: f.number, Multi: f.multi}
	}
	return exportrows.NewWriter(w, !req.csv, req.safe, req.level, cols)
}
