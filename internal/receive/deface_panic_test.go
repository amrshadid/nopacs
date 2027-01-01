// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/dataset"

	"github.com/amrshadid/nopacs/internal/deface"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestPanicInDefacingRefusesTheSeries guards a series that makes the defacing
// engine panic: the server goes on, the series is held under required and
// archived with the reason recorded under on, and the log has the stack
// without what the panic said, which may quote the file. Without it the
// process ends, and again at each start.
func TestPanicInDefacingRefusesTheSeries(t *testing.T) {
	spec := testkit.DefaultHead()
	spec.Slices = 20
	files := headFiles(t, spec)
	for _, mode := range []tenant.DefaceMode{tenant.DefaceRequired, tenant.DefaceOn} {
		t.Run(string(mode), func(t *testing.T) {
			e := newEnv(t, envOptions{deface: mode})
			var logged bytes.Buffer
			e.p.log = slog.New(slog.NewTextHandler(&logged, nil))
			e.p.seams.decideFace = func(context.Context, []*dataset.Dataset, deface.Options) (*deface.Plan, error) {
				panic("no voxel for " + spec.PatientName)
			}
			e.sendAll(files)
			e.settle(1)
			if mode == tenant.DefaceRequired {
				e.wantHeld(spec.Slices, "pixels_unreadable")
				e.wantArchived(0)
			} else {
				e.wantHeld(0, "")
				e.wantArchived(spec.Slices)
				e.wantRecord(spec, "pixels_unreadable")
			}
			if out := logged.String(); !strings.Contains(out, "level=ERROR") || !strings.Contains(out, "removeFace") || strings.Contains(out, spec.PatientName) {
				t.Errorf("the log says %q", out)
			}
		})
	}
}
