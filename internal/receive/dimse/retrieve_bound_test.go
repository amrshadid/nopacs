// SPDX-License-Identifier: Apache-2.0

package dimse_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/network"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/qr"
	"github.com/amrshadid/nopacs/internal/receive/dimse"
)

// corpusEnv names the directory of pydicom's public test files, the variable
// the other corpus checks read.
const corpusEnv = "NOPACS_PYDICOM_CORPUS"

// boundArchive answers a C-MOVE or C-GET with instances as the listener
// hands them to the DICOM library (retrieveItem), under Transcode, and keeps
// how each one ended.
type boundArchive struct {
	network.BaseHandler
	items []qr.Item

	mu   sync.Mutex
	done map[string]qr.Outcome
}

func (a *boundArchive) plan() *network.RetrievePlan {
	p := &network.RetrievePlan{Count: len(a.items), Transcode: true}
	for _, it := range a.items {
		p.Contexts = append(p.Contexts, network.RetrieveContext{SOPClassUID: it.SOPClassUID, TransferSyntaxUID: it.TransferSyntaxUID})
	}
	return p
}

func (a *boundArchive) send(ctx context.Context, out chan<- network.RetrieveItem) error {
	for _, it := range a.items {
		uid, done := it.SOPInstanceUID, it.Done
		it.Done = func(o qr.Outcome) {
			a.mu.Lock()
			a.done[uid] = o
			a.mu.Unlock()
			if done != nil {
				done(o)
			}
		}
		select {
		case out <- dimse.RetrieveItemOf(it):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (a *boundArchive) PlanCGet(context.Context, *network.CGetRequest) (*network.RetrievePlan, error) {
	return a.plan(), nil
}

func (a *boundArchive) SendCGet(ctx context.Context, _ *network.CGetRequest, out chan<- network.RetrieveItem) error {
	return a.send(ctx, out)
}

func (a *boundArchive) PlanCMove(context.Context, *network.CMoveRequest) (*network.RetrievePlan, error) {
	return a.plan(), nil
}

func (a *boundArchive) SendCMove(ctx context.Context, _ *network.CMoveRequest, out chan<- network.RetrieveItem) error {
	return a.send(ctx, out)
}

// stored is an instance held as the archive holds it: its identity, its
// syntax and the bytes after its file meta information.
type stored struct {
	class, uid, syntax string
	data               []byte
}

func (s stored) item(maxBytes int64) qr.Item {
	return qr.Item{SOPClassUID: s.class, SOPInstanceUID: s.uid, TransferSyntaxUID: s.syntax, MaxBytes: maxBytes,
		Open: func(context.Context, bool) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(s.data)), nil }}
}

// flatCT is a 16-bit CT image of rows by columns zero pixels: a few bytes
// in RLE, rows x columns x 2 decoded.
func flatCT(t *testing.T, uid string, rows, columns uint16) stored {
	t.Helper()
	ds := dataset.NewDataset()
	add := func(g, e uint16, vr dataelem.VR, v any) { _ = ds.Add(dataelem.NewDataElement(tag.New(g, e), vr, v)) }
	add(0x0008, 0x0016, dataelem.UI, network.CTImageStorageUID)
	add(0x0008, 0x0018, dataelem.UI, uid)
	add(0x0028, 0x0002, dataelem.US, []byte{1, 0})
	add(0x0028, 0x0004, dataelem.CS, "MONOCHROME2")
	add(0x0028, 0x0010, dataelem.US, binary.LittleEndian.AppendUint16(nil, rows))
	add(0x0028, 0x0011, dataelem.US, binary.LittleEndian.AppendUint16(nil, columns))
	add(0x0028, 0x0100, dataelem.US, []byte{16, 0})
	add(0x0028, 0x0101, dataelem.US, []byte{12, 0})
	add(0x0028, 0x0102, dataelem.US, []byte{11, 0})
	add(0x0028, 0x0103, dataelem.US, []byte{0, 0})
	add(0x7FE0, 0x0010, dataelem.OW, make([]byte, int(rows)*int(columns)*2))
	ds.SetTransferSyntaxUID(network.ExplicitVRLittleEndianUID)
	coded, err := ds.Transcode(network.RLELosslessUID, dataset.TranscodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := network.EncodeDataset(coded, network.RLELosslessUID)
	if err != nil {
		t.Fatal(err)
	}
	return stored{class: network.CTImageStorageUID, uid: uid, syntax: network.RLELosslessUID, data: data}
}

// lossyHeld is the corpus's JPEG Baseline secondary capture image as the
// archive could hold it, with Lossy Image Compression and its method taken
// out, so that what arrives says lossy only if the retrieve wrote it.
func lossyHeld(t *testing.T) stored {
	t.Helper()
	dir := os.Getenv(corpusEnv)
	if dir == "" {
		t.Skip(corpusEnv + " is not set; it names pydicom's public test files")
	}
	file, err := os.ReadFile(filepath.Join(dir, "SC_rgb_jpeg_dcmtk.dcm")) // #nosec G304 G703 -- a file of the public corpus the operator names.
	if err != nil {
		t.Fatal(err)
	}
	// Preamble, "DICM", then (0002,0000) UL: 4 bytes of tag, 2 of VR, 2 of
	// length and the group's length.
	if len(file) < 144 || string(file[128:132]) != "DICM" {
		t.Fatal("the corpus file is not a Part 10 file")
	}
	ds, err := network.DecodeDataset(file[144+int(binary.LittleEndian.Uint32(file[140:144])):], network.JPEGBaselineUID)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []tag.Tag{tag.New(0x0028, 0x2110), tag.New(0x0028, 0x2114)} {
		if !ds.Remove(at) {
			t.Fatalf("the corpus file has no %v to take out", at)
		}
	}
	data, err := network.EncodeDataset(ds, network.JPEGBaselineUID)
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := ds.Get(tag.New(0x0008, 0x0018))
	return stored{class: network.SecondaryCaptureImageStorageUID, uid: fmt.Sprint(uid.GetValue()), syntax: network.JPEGBaselineUID, data: data}
}

// retrieved is what a requestor of the archive came away with.
type retrieved struct {
	result *network.RetrieveResult
	got    map[string]*dataset.Dataset
	done   map[string]qr.Outcome
}

// retrieve runs a C-MOVE (to a destination) or a C-GET (the requestor itself)
// of items from an archive built as the listener builds its items, the peer
// taking the transfer syntaxes peer names, Explicit VR Little Endian alone
// when it names none.
func retrieve(t *testing.T, get bool, items []qr.Item, peer ...string) retrieved {
	if len(peer) == 0 {
		peer = []string{network.ExplicitVRLittleEndianUID}
	}
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	var mu sync.Mutex
	got := map[string]*dataset.Dataset{}
	onStore := func(_ context.Context, _, uid string, ds *dataset.Dataset) uint16 {
		mu.Lock()
		got[uid] = ds
		mu.Unlock()
		return network.StatusSuccess
	}
	archive := &boundArchive{items: items, done: map[string]qr.Outcome{}}
	cfg := network.SCPConfig{AETitle: "ARCHIVE", Port: 0, BindAddress: "127.0.0.1",
		AbstractSyntaxes: []string{network.StudyRootQueryRetrieveGet, network.StudyRootQueryRetrieveMove,
			network.VerificationSOPClassUID, network.CTImageStorageUID, network.SecondaryCaptureImageStorageUID}}
	scuCfg := network.SCUConfig{CallingAE: "VIEWER", CalledAE: "ARCHIVE"}
	var contexts []network.PresentationContextItem
	if get {
		scuCfg.OnCStore = onStore
		contexts = []network.PresentationContextItem{
			{ID: 1, AbstractSyntax: network.StudyRootQueryRetrieveGet, TransferSyntaxes: []string{network.ExplicitVRLittleEndianUID}},
			{ID: 3, AbstractSyntax: network.CTImageStorageUID, TransferSyntaxes: peer},
			{ID: 5, AbstractSyntax: network.SecondaryCaptureImageStorageUID, TransferSyntaxes: peer},
		}
	} else {
		dest, err := network.StartServer(ctx, network.SCPConfig{AETitle: "DEST", Port: 0, BindAddress: "127.0.0.1",
			AbstractSyntaxes: network.StorageAndVerificationSyntaxes()}, &network.StorageHandler{OnStore: onStore})
		if err != nil {
			t.Fatal(err)
		}
		defer dest.Stop()
		dest.SetSupportedTransferSyntaxes(peer)
		cfg.MoveDestinations = map[string]string{"DEST": dest.Addr()}
		contexts = []network.PresentationContextItem{
			{ID: 1, AbstractSyntax: network.StudyRootQueryRetrieveMove, TransferSyntaxes: []string{network.ExplicitVRLittleEndianUID}}}
	}
	server, err := network.StartServer(ctx, cfg, archive)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	server.SetSupportedTransferSyntaxes(network.AllTransferSyntaxes())
	scuCfg.Address = server.Addr()
	scu := network.NewSCU(scuCfg)
	if err := scu.Associate(ctx, contexts); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = scu.Abort(context.WithoutCancel(ctx)) }()
	query := dataset.NewDataset()
	_ = query.Add(dataelem.NewDataElement(tag.New(0x0008, 0x0052), dataelem.CS, "STUDY"))
	_ = query.Add(dataelem.NewDataElement(tag.New(0x0020, 0x000D), dataelem.UI, "1.2.3"))
	var res *network.RetrieveResult
	if get {
		res, err = scu.GetWithSOPClass(ctx, network.StudyRootQueryRetrieveGet, query, network.RetrieveOptions{})
	} else {
		res, err = scu.MoveWithSOPClass(ctx, network.StudyRootQueryRetrieveMove, query, "DEST", network.RetrieveOptions{})
	}
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	archive.mu.Lock()
	defer archive.mu.Unlock()
	return retrieved{result: res, got: got, done: archive.done}
}

// TestAnInstancePastTheTranscodeBoundFailsAloneInAMoveAndAGet guards
// transcode.max-bytes on a retrieve whose peer takes no syntax the instances
// are stored in: of three RLE instances, the one whose pixels decoded are
// past the bound it is handed fails alone, listed too large with nothing of
// it sent as stored, the two others arrive decoded, and the final answer is
// B000 with 2 completed and 1 failed (PS3.4 C.4.2.1.5), in a C-MOVE and in a
// C-GET alike.
func TestAnInstancePastTheTranscodeBoundFailsAloneInAMoveAndAGet(t *testing.T) {
	const bound = 64 << 10
	small1, big, small2 := flatCT(t, "1.7.1", 64, 48), flatCT(t, "1.7.2", 256, 256), flatCT(t, "1.7.3", 64, 48)
	for _, s := range []stored{small1, big, small2} {
		if len(s.data) >= bound {
			t.Fatalf("%s is stored in %d bytes, not under the bound", s.uid, len(s.data))
		}
	}
	for _, get := range []bool{false, true} {
		name := map[bool]string{false: "C-MOVE", true: "C-GET"}[get]
		t.Run(name, func(t *testing.T) {
			r := retrieve(t, get, []qr.Item{small1.item(bound), big.item(bound), small2.item(bound)})
			if r.result.Status != 0xB000 || r.result.Completed != 2 || r.result.Failed != 1 {
				t.Errorf("final answer %+v, want B000 with 2 completed and 1 failed", r.result)
			}
			if len(r.result.FailedSOPInstanceUIDs) != 1 || r.result.FailedSOPInstanceUIDs[0] != "1.7.2" {
				t.Errorf("failed list %v, want the large instance alone", r.result.FailedSOPInstanceUIDs)
			}
			for _, uid := range []string{"1.7.1", "1.7.3"} {
				if r.got[uid] == nil {
					t.Errorf("%s did not arrive", uid)
				}
				if o := r.done[uid]; o.NotSent != qr.Answered || o.TransferSyntaxUID != network.ExplicitVRLittleEndianUID {
					t.Errorf("%s ended %+v, want answered in Explicit VR Little Endian", uid, o)
				}
			}
			if r.got["1.7.2"] != nil {
				t.Error("the instance past the bound arrived")
			}
			if o := r.done["1.7.2"]; o.NotSent != qr.TooLarge {
				t.Errorf("the large instance ended %+v, want too large", o)
			}
		})
	}
}

// TestAnInstancePastTheTranscodeBoundGoesAsStoredToAPeerThatTakesIt guards
// that transcode.max-bytes bounds only a conversion: an RLE instance past it,
// retrieved by a peer that accepts RLE, is sent as stored and completes, by
// C-MOVE and by C-GET.
func TestAnInstancePastTheTranscodeBoundGoesAsStoredToAPeerThatTakesIt(t *testing.T) {
	const bound = 64 << 10
	big := flatCT(t, "1.7.2", 256, 256)
	for _, get := range []bool{false, true} {
		name := map[bool]string{false: "C-MOVE", true: "C-GET"}[get]
		t.Run(name, func(t *testing.T) {
			r := retrieve(t, get, []qr.Item{big.item(bound)}, network.RLELosslessUID)
			if r.result.Completed != 1 || r.result.Failed != 0 {
				t.Fatalf("final answer %+v, want 1 completed", r.result)
			}
			if r.got["1.7.2"] == nil {
				t.Error("the instance did not arrive")
			}
			if o := r.done["1.7.2"]; o.NotSent != qr.Answered || o.TransferSyntaxUID != network.RLELosslessUID {
				t.Errorf("the instance ended %+v, want answered as stored in RLE", o)
			}
		})
	}
}

// TestAnInstanceDecodedFromALossySyntaxArrivesMarkedLossy guards what a
// retrieve's re-encode writes and the listener leaves alone: a JPEG Baseline
// image held without Lossy Image Compression, taken by a peer that accepts
// only Explicit VR Little Endian, arrives with (0028,2110) "01" and
// (0028,2114) "ISO_10918_1" (PS3.3 C.7.6.1.1.5), by C-MOVE and by C-GET.
func TestAnInstanceDecodedFromALossySyntaxArrivesMarkedLossy(t *testing.T) {
	held := lossyHeld(t)
	for _, get := range []bool{false, true} {
		name := map[bool]string{false: "C-MOVE", true: "C-GET"}[get]
		t.Run(name, func(t *testing.T) {
			r := retrieve(t, get, []qr.Item{held.item(0)})
			if r.result.Completed != 1 || r.result.Failed != 0 {
				t.Fatalf("final answer %+v, want 1 completed", r.result)
			}
			ds := r.got[held.uid]
			if ds == nil {
				t.Fatal("the instance did not arrive")
			}
			value := func(g, e uint16) string {
				el, ok := ds.Get(tag.New(g, e))
				if !ok {
					return ""
				}
				if b, ok := el.GetValue().([]byte); ok {
					return string(b)
				}
				return fmt.Sprint(el.GetValue())
			}
			if v := value(0x0028, 0x2110); v != "01" {
				t.Errorf("Lossy Image Compression is %q, want 01", v)
			}
			if v := value(0x0028, 0x2114); !strings.HasPrefix(v, "ISO_10918_1") {
				t.Errorf("Lossy Image Compression Method is %q, want ISO_10918_1", v)
			}
		})
	}
}
