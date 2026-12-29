// SPDX-License-Identifier: Apache-2.0

package send

import (
	"bytes"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/receive/frames"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestStowSendsJPEGXLLosslessToAPeerThatTakesOnlyIt guards a stow sender
// whose peer lists only JPEG XL Lossless (PS3.5 A.4.12,
// 1.2.840.10008.1.2.4.110): instances archived native arrive as Part 10
// files in that syntax under the same SOP Instance UIDs, and libjxl's djxl
// decodes each one's frame to the samples pydicom reads from the archived
// file. The outside check needs djxl and Python with pydicom and NumPy.
func TestStowSendsJPEGXLLosslessToAPeerThatTakesOnlyIt(t *testing.T) {
	const jxl = "1.2.840.10008.1.2.4.110"
	f := newFixture(t)
	f.inst.plain = true
	peer := &webPeer{auth: "Bearer token-xyz"}
	url := startWebPeer(t, peer)
	files := [][]byte{corpus(t, "MR_small.dcm"), corpus(t, "CT_small.dcm")}
	f.archive("stu-1", seriesFiles{"a", files})
	f.addStow("web", url, func(s *tenant.Sender) { s.STOW.AcceptedSyntaxes = []string{jxl} })
	job := f.createJob("web", "stu-1")
	s := f.start(f.config())
	j := f.waitJob(s, job.ID, 30*time.Second, ended)
	if j.State != tenant.JobDone || j.Counts.InstancesSent != 2 {
		t.Fatalf("job %s %+v, want done with 2 sent; failures %+v", j.State, j.Counts, f.failures(job.ID))
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	for _, native := range files {
		sent := peer.parts[uidOf(t, native)]
		if got := syntaxOfFile(t, sent); got != jxl {
			t.Fatalf("an instance arrived in %s, want JPEG XL Lossless", got)
		}
		h, err := header.Read(bytes.NewReader(sent), int64(len(sent)))
		if err != nil {
			t.Fatal(err)
		}
		table, err := frames.Table(h, bytes.NewReader(sent))
		if err != nil || len(table) != 1 {
			t.Fatalf("the sent file's frames: %d, %v", len(table), err)
		}
		var stream []byte
		for _, r := range table[0] {
			stream = append(stream, sent[r.Offset:r.Offset+r.Length]...)
		}
		testkit.CheckJPEGXL(t, stream, native)
	}
}
