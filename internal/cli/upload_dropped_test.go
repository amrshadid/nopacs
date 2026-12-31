// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/upload"
)

// TestAnUploadSaysWhatARuleDropped guards the report of nopacs upload: files
// a rule of the receiver drops have their own column and count, the result
// names the command that shows the rules and does not tell the person to
// send them again or that they were archived; an upload with none says
// nothing of rules.
func TestAnUploadSaysWhatARuleDropped(t *testing.T) {
	text := func(stored, dropped int) string {
		p := &upload.Plan{Studies: []upload.Study{{UID: "1.2.3"}}}
		var rs []upload.FileResult
		for i := range stored + dropped {
			p.Studies[0].Files = append(p.Studies[0].Files, upload.File{Path: "f"})
			r := upload.FileResult{Outcome: upload.Stored}
			if i >= stored {
				r = upload.FileResult{Outcome: upload.Dropped, Reason: 0xD001, Detail: upload.FailureWords(0xD001)}
			}
			rs = append(rs, r)
		}
		var b bytes.Buffer
		rep := upload.Build("lab1", upload.Receiver{Name: "web"}, p, &upload.Sent{Results: [][]upload.FileResult{rs}}, &upload.Followed{})
		if err := (&app{}).reportText(&b, rep); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	for _, c := range []struct {
		stored, dropped int
		want, not       []string
	}{
		{2, 1, []string{"DROPPED", "0 refused, 1 dropped by a rule of the receiver", "Every other file sent was archived", "nopacs route get lab1 web", "f: dropped: "}, []string{"Next: run"}},
		{0, 2, []string{"Every file sent was dropped by a rule of the receiver, so nothing was stored."}, []string{"was archived", "Next: run"}},
		{2, 0, []string{"Every file sent was archived"}, []string{"by a rule", "route show"}},
	} {
		got := text(c.stored, c.dropped)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%d stored, %d dropped: no %q in:\n%s", c.stored, c.dropped, w, got)
			}
		}
		for _, w := range c.not {
			if strings.Contains(got, w) {
				t.Errorf("%d stored, %d dropped: %q in:\n%s", c.stored, c.dropped, w, got)
			}
		}
	}
}
