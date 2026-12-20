// SPDX-License-Identifier: Apache-2.0

package send

import (
	"bytes"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

const (
	syntaxRLE = "1.2.840.10008.1.2.5"
	syntaxJLS = "1.2.840.10008.1.2.4.80"
	syntaxEVR = "1.2.840.10008.1.2.1"
)

// syntaxOfFile returns the transfer syntax of a Part 10 file.
func syntaxOfFile(t *testing.T, b []byte) string {
	t.Helper()
	s, err := header.ReadTransferSyntax(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestStowConvertsToTheSyntaxesThePeerTakes guards a stow sender's
// accepted_syntaxes: an RLE instance, which the peer does not list, arrives
// re-encoded without loss in the first listed syntax a coder writes (JPEG-LS
// lossless), an Explicit VR Little Endian instance listed arrives as stored,
// and the job counts the converted one as transcoded to that syntax.
func TestStowConvertsToTheSyntaxesThePeerTakes(t *testing.T) {
	f := newFixture(t)
	f.inst.plain = true
	peer := &webPeer{auth: "Bearer token-xyz"}
	url := startWebPeer(t, peer)
	rle, native := corpus(t, "MR_small_RLE.dcm"), corpus(t, "ct2n-6293.dcm")
	f.archive("stu-1", seriesFiles{"a", [][]byte{rle, native}})
	f.addStow("web", url, func(s *tenant.Sender) { s.STOW.AcceptedSyntaxes = []string{syntaxJLS, syntaxEVR} })
	job := f.createJob("web", "stu-1")
	s := f.start(f.config())
	j := f.waitJob(s, job.ID, 30*time.Second, ended)
	if j.State != tenant.JobDone || j.Counts.InstancesSent != 2 {
		t.Fatalf("job %s %+v, want done with 2 sent", j.State, j.Counts)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if got := syntaxOfFile(t, peer.parts[uidOf(t, rle)]); got != syntaxJLS {
		t.Errorf("the RLE instance arrived in %s, want JPEG-LS lossless", got)
	}
	if !bytes.Equal(peer.parts[uidOf(t, native)], native) {
		t.Error("an instance in a syntax the peer lists was not sent as stored")
	}
}

// TestStowNeverTranscodesRefusesWhatThePeerDoesNotList guards
// transcode: never on a stow sender with accepted_syntaxes: an instance whose
// syntax is not listed is refused syntax_not_accepted and never sent.
func TestStowNeverTranscodesRefusesWhatThePeerDoesNotList(t *testing.T) {
	f := newFixture(t)
	f.inst.plain = true
	peer := &webPeer{auth: "Bearer token-xyz"}
	url := startWebPeer(t, peer)
	rle, native := corpus(t, "MR_small_RLE.dcm"), corpus(t, "ct2n-6293.dcm")
	f.archive("stu-1", seriesFiles{"a", [][]byte{rle, native}})
	f.addStow("web", url, func(s *tenant.Sender) {
		s.STOW.AcceptedSyntaxes, s.STOW.TranscodeNever = []string{syntaxEVR}, true
	})
	job := f.createJob("web", "stu-1")
	s := f.start(f.config())
	j := f.waitJob(s, job.ID, 30*time.Second, ended)
	if j.State != tenant.JobPartial || j.Counts.InstancesSent != 1 || j.Counts.InstancesRefused != 1 {
		t.Fatalf("job %s %+v, want partial with 1 sent and 1 refused", j.State, j.Counts)
	}
	fails := f.failures(job.ID)
	if len(fails) != 1 || fails[0].Code != tenant.FailureSyntaxNotAccepted {
		t.Errorf("failures %+v, want the RLE instance syntax_not_accepted", fails)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if _, ok := peer.parts[uidOf(t, rle)]; ok {
		t.Error("the RLE instance was sent")
	}
}

// TestAnInstancePastTheTranscodeBoundFailsAlone guards transcode.max-bytes on
// both send paths: with the bound at 8 KiB, a two-frame RGB RLE instance whose
// pixels decoded pass it is refused too_large_to_transcode and never sent as
// stored in its place, while a 64 by 64 MR one (8,192 bytes decoded) in the
// same job is converted and sent, for a C-STORE peer that takes only Explicit
// VR Little Endian and for a stow peer that lists JPEG-LS lossless.
func TestAnInstancePastTheTranscodeBoundFailsAlone(t *testing.T) {
	big, small := corpus(t, "SC_rgb_rle_2frame.dcm"), corpus(t, "MR_small_RLE.dcm")
	for _, kind := range []string{"dimse", "stow"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			f.inst.plain = true
			f.archive("stu-1", seriesFiles{"a", [][]byte{big, small}})
			var arrived func(uid string) bool
			if kind == "dimse" {
				peer := &dimsePeer{syntaxes: []string{syntaxEVR}}
				f.addDIMSE("peer", startPeer(t, peer))
				arrived = func(uid string) bool { peer.mu.Lock(); defer peer.mu.Unlock(); return peer.count[uid] > 0 }
			} else {
				peer := &webPeer{auth: "Bearer token-xyz"}
				url := startWebPeer(t, peer)
				f.addStow("peer", url, func(s *tenant.Sender) { s.STOW.AcceptedSyntaxes = []string{syntaxJLS} })
				arrived = func(uid string) bool { peer.mu.Lock(); defer peer.mu.Unlock(); return peer.count[uid] > 0 }
			}
			job := f.createJob("peer", "stu-1")
			cfg := f.config()
			cfg.Reads.Decodes = func() (int64, int) { return 8192, 1 }
			s := f.start(cfg)
			j := f.waitJob(s, job.ID, 30*time.Second, ended)
			if j.State != tenant.JobPartial || j.Counts.InstancesSent != 1 || j.Counts.InstancesRefused != 1 {
				t.Fatalf("job %s %+v, want partial with 1 sent and 1 refused", j.State, j.Counts)
			}
			fails := f.failures(job.ID)
			if len(fails) != 1 || fails[0].Code != tenant.FailureTooLargeToTranscode {
				t.Errorf("failures %+v, want the large instance too_large_to_transcode", fails)
			}
			if arrived(uidOf(t, big)) || !arrived(uidOf(t, small)) {
				t.Error("the large instance arrived or the small one did not")
			}
		})
	}
}
