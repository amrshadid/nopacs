// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"

	"github.com/amrshadid/go-dicom/uid"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/readat"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// nativeSyntaxes are the transfer syntaxes whose pixel data is not
// compressed (PS3.5 A.1, A.2, A.3, A.5): each holds the samples as they
// are, so a file in one is lossless whatever the library's list says.
var nativeSyntaxes = map[string]bool{
	"1.2.840.10008.1.2":      true,
	"1.2.840.10008.1.2.1":    true,
	"1.2.840.10008.1.2.1.99": true,
	"1.2.840.10008.1.2.2":    true,
}

// lossless reports whether a transfer syntax keeps every sample as it was
// (PS3.5 8.2): a native one, or a lossless compression the library names.
func lossless(ts string) bool { return nativeSyntaxes[ts] || uid.IsLossless(uid.New(ts)) }

// crossSyntaxCap bounds, whatever deid.pixel-limit says, the size of each
// file the comparison element by element (sameInstance: across transfer
// syntaxes, or within one written another way) reads whole: it holds both
// files, both data sets and both decoded pixel buffers at once, about five
// times a file's size. A larger file is held as a different file, which a
// person can release.
const crossSyntaxCap = 256 << 20

// crossSyntaxSlot lets one comparison element by element run at a time
// in the process, whichever tenant's pipeline asks: with crossSyntaxCap it
// bounds the memory those comparisons take together, however many series
// are archived at once. The comparison of the bytes of two data sets
// streams both files and takes no slot.
var crossSyntaxSlot = make(chan struct{}, 1)

// crossSyntaxLimit returns the largest file the comparison element by
// element reads, under a pixel limit of pixelLimit bytes.
func crossSyntaxLimit(pixelLimit int64) int64 { return min(pixelLimit, crossSyntaxCap) }

// sameAsHeld reports which files a claim answered as a different file are
// the instance the tenant holds under their SOP Instance UID all the same,
// by their content: what the received checksum, taken over the bytes as
// written, cannot see. A receiver writes the File Meta Information for
// itself (the Source, Sending and Receiving AE Titles, PS3.10 7.1), so the
// same instance sent by two callers, or through two services, has two
// checksums; and a sender may send it in another transfer syntax it
// negotiated (PS3.7 D.3.3.2). Each file is first made the bytes the
// archive would put (prepare: as received, or de-identified and checked,
// which gives the same bytes for the same data set, since the engine reads
// no clock and no random source), then compared with the instance the
// catalog holds (sameAsObject). A file prepare holds is returned with its
// own hold, the reason the de-identification or the check after gives, so
// it is held for what is wrong with it rather than as a different file. A
// file that cannot be compared (the instance not yet confirmed, its object
// missing, not online or no longer the bytes archived, a file past the
// bounds) is not the same: it stays held as a different file, which a
// person can release. An error says nothing of the files: the step is
// tried again.
func (p *Pipeline) sameAsHeld(ctx context.Context, r tenant.Reception, store blob.Store, path label.Path, g givenLabels, files []tenant.ReceivedFile) (map[string]bool, []tenant.QuarantinedFile, error) {
	same := map[string]bool{}
	if len(files) == 0 {
		return same, nil, nil
	}
	puts := make([]written, len(files))
	for i, f := range files {
		puts[i] = written{f: f}
	}
	ready, holds, err := p.prepare(ctx, r, path, g, puts)
	if err != nil {
		return nil, nil, err
	}
	defer p.dropMade(ready)
	record, err := p.heldDefacing(ctx, files[0].SeriesUID)
	if err != nil {
		return nil, nil, err
	}
	headerLimit, decodeLimit := p.headerLimit(ctx), crossSyntaxLimit(p.pixelLimit(ctx))
	compare := func(skip map[int]bool) error {
		for i, wr := range ready {
			if skip[i] || same[wr.f.Incoming] {
				continue
			}
			held, err := p.store.HeldInstance(ctx, path, wr.f.SOPInstanceUID)
			if fault.KindOf(err) == fault.NotFound {
				continue
			}
			if err != nil {
				return err
			}
			ok, err := p.sameAsObject(ctx, store, held, wr, headerLimit, decodeLimit)
			if err != nil {
				return err
			}
			if ok {
				same[wr.f.Incoming] = true
			}
		}
		return nil
	}
	if record != nil && !record.Defaced {
		// Some instances were archived with their face and others defaced,
		// and which is not recorded: each file is the instance held when
		// either copy of it is.
		if err := compare(nil); err != nil || len(same) == len(ready) {
			return same, holds, err
		}
	}
	var skip map[int]bool
	if record != nil {
		if skip, err = p.defacedAsHeld(ctx, r, ready); err != nil {
			return nil, nil, err
		}
	}
	if err := compare(skip); err != nil {
		return nil, nil, err
	}
	return same, holds, nil
}

// heldDefacing returns the record of a series the archive holds defaced,
// whole or in part, and nil for any other.
func (p *Pipeline) heldDefacing(ctx context.Context, seriesUID string) (*tenant.SeriesDefacing, error) {
	if p.cfg.Deface == nil {
		return nil, nil
	}
	record, err := p.store.SeriesDefacing(ctx, seriesUID)
	if err != nil || record == nil || !record.Defaced && record.Reason != tenant.DefaceCausePartly {
		return nil, err
	}
	return record, nil
}

// defacedAsHeld makes the files of ready the bytes the archive holds of a
// series archived defaced (heldDefacing): their images defaced as the
// archive step defaced them (defaceImages), whose engine reads no clock and
// no random source, so the same images give the same copy, and their
// localizers left as they are. A re-sent head is then compared with its
// defaced copy rather than with its face, and is a duplicate when it is the
// same instance. The images are defaced as one volume, so a series sent
// again whole matches; a part sent again alone, which the engine turns down
// as too short, is compared as it came and stays a different file. It
// returns the indexes of ready not to compare: those the check after
// refused once defaced.
//
// Comparing a recorded checksum instead would need the checksum of each
// file as prepared before it was defaced, which the catalog does not keep,
// and would still miss the same instance sent in another transfer syntax.
func (p *Pipeline) defacedAsHeld(ctx context.Context, r tenant.Reception, ready []written) (map[int]bool, error) {
	var images []int
	for i, wr := range ready {
		if defaceImageClasses[wr.f.SOPClassUID] && !releasedUndefaced(r, wr.f) {
			images = append(images, i)
		}
	}
	if len(images) == 0 {
		return nil, nil
	}
	plan, err := p.defaceImages(ctx, r, ready, images)
	if err != nil {
		return nil, err
	}
	skip := map[int]bool{}
	for i := range plan.held {
		skip[i] = true
	}
	return skip, nil
}

// sameAsCatalog reports whether a file recorded as received, which the
// catalog holds another checksum of under its SOP Instance UID, is the
// instance held all the same, for the answer a source that asks is given
// at once (conflictOf). It runs on the request path, once per part of a
// request, so it compares only the bytes of the two data sets, streaming
// both files: a copy in another transfer syntax, or written another way, is
// answered as a conflict, the answer being advice, and the archive step,
// which compares element by element within its bounds, decides
// (sameAsHeld). Any failure
// to find or read the instance answers false.
func (p *Pipeline) sameAsCatalog(ctx context.Context, f *tenant.ReceivedFile) bool {
	labels, err := p.store.CatalogLabels(ctx, f.StudyUID, []string{f.SeriesUID})
	if err != nil || labels.Study == nil {
		return false
	}
	series, ok := labels.Series[f.SeriesUID]
	if !ok {
		return false
	}
	path := label.Path{Patient: labels.Study.PatientLabel, Study: labels.Study.StudyLabel, Series: series}
	held, err := p.store.HeldInstance(ctx, path, f.SOPInstanceUID)
	if err != nil {
		return false
	}
	store, err := p.cfg.OpenStorage(ctx, labels.Study.Storage)
	if err != nil {
		return false
	}
	same, err := p.sameAsObject(ctx, store, held, written{f: *f}, p.headerLimit(ctx), 0)
	return err == nil && same
}

// sameAsObject compares the bytes wr would put with the object of the
// instance held, whose archived checksum the bytes read must match: an
// object changed since it was archived is never the instance, so no file
// is dropped as a duplicate of bytes the archive did not keep. An instance
// that is not one whole object, or whose object is missing, not online or
// of another size, is not compared.
func (p *Pipeline) sameAsObject(ctx context.Context, store blob.Store, held tenant.SeriesInstance, wr written, headerLimit, decodeLimit int64) (bool, error) {
	if held.Offset != 0 || (held.Length != 0 && held.Length != held.Size) || held.ArchivedSHA256.IsZero() {
		return false, nil
	}
	info, err := store.Stat(ctx, held.Key)
	if fault.KindOf(err) == fault.NotFound {
		return false, nil
	}
	if err != nil {
		return false, storageError(err, "an archived instance cannot be compared with a file sent again")
	}
	if info.State != blob.Online || info.Size != held.Size {
		return false, nil
	}
	open := p.area.Open
	if wr.made {
		open = p.area.OpenDerived
	}
	in, size, err := open(wr.f.Incoming)
	if err != nil {
		return false, err
	}
	defer func() { _ = in.Close() }()
	obj := readat.New(ctx, store, held.Key, info.Size)
	ok, err := sameInstance(ctx, in, size, obj, info.Size, held.ArchivedSHA256, headerLimit, decodeLimit)
	if err != nil {
		return false, storageError(err, "an archived instance cannot be compared with a file sent again")
	}
	return ok, nil
}

// sameInstance reports whether the Part 10 file a holds the same instance
// as b, the archived object whose SHA-256 is bSum:
//
//   - the bytes of their data sets are equal, group 0002 left out (no
//     decoding: the same transfer syntax, written the same way);
//   - or, when decodeLimit is above zero, both transfer syntaxes are
//     lossless (PS3.5 8.2), the same one written another way or two
//     different ones, each file is within decodeLimit bytes, and, each
//     read whole by the DICOM library, every element but
//     Pixel Data holds the same value (header.Content.SameElements: the
//     value's bytes, not its VR or the form of its length) and their Pixel
//     Data is the same (samePixels: its bytes, or its samples decoded
//     where one is compressed and the other not, or the two compressed
//     differently).
//     The comparison waits for the process's one slot (crossSyntaxSlot),
//     or for ctx.
//
// The same transfer syntax does not mean the same bytes: a sender that
// converts a file to the syntax it negotiated writes the data set again
// (dcmtk's storescu sends a file stored in implicit VR as explicit VR, its
// private elements, whose VR the implicit file lost, as UN, PS3.5 6.2.2),
// so data sets whose bytes differ are compared element by element too.
//
// Either way, the bytes of b compared are hashed as they are read and must
// be bSum: an object changed since it was archived is not the instance.
// Anything else is not the same, so a lossy copy, or one whose attributes
// differ in any value, is held as a different file. A file that is not
// DICOM or is past the bounds is not the same either; an error is a
// failure to read one of them, or ctx ended while waiting.
func sameInstance(ctx context.Context, a io.ReaderAt, aSize int64, b io.ReaderAt, bSize int64, bSum tenant.SHA256, headerLimit, decodeLimit int64) (bool, error) {
	ha, err := readHeader(a, aSize, headerLimit)
	if ha == nil || err != nil {
		return false, err
	}
	hb, err := readHeader(b, bSize, headerLimit)
	if hb == nil || err != nil {
		return false, err
	}
	if ha.TransferSyntaxUID == hb.TransferSyntaxUID {
		same, err := equalTails(a, ha.DataSetOffset(), aSize, b, hb.DataSetOffset(), bSize, bSum)
		if same || err != nil {
			return same, err
		}
	}
	if decodeLimit <= 0 || !lossless(ha.TransferSyntaxUID) || !lossless(hb.TransferSyntaxUID) || aSize > decodeLimit || bSize > decodeLimit {
		return false, nil
	}
	select {
	case crossSyntaxSlot <- struct{}{}:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	defer func() { <-crossSyntaxSlot }()
	// b is read once, hashed as it is read, and compared from memory, so
	// the bytes compared are the bytes whose checksum is checked.
	held, err := io.ReadAll(io.NewSectionReader(b, 0, bSize))
	if err != nil {
		return false, err
	}
	if tenant.SHA256(sha256.Sum256(held)) != bSum {
		return false, nil
	}
	ca, err := header.Whole(a, aSize, decodeLimit)
	if notComparable(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	cb, err := header.Whole(bytes.NewReader(held), bSize, decodeLimit)
	if notComparable(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !ca.SameElements(cb) {
		return false, nil
	}
	return samePixels(ca, cb, ha.TransferSyntaxUID == hb.TransferSyntaxUID, decodeLimit), nil
}

// samePixels reports whether two files read whole hold the same Pixel Data,
// so strictly that a changed byte is never the same wherever it is (a
// sample, the last byte, a padding byte of an odd length, a fragment):
//
//   - both native (PS3.5 8.1.1): every byte of the values is equal; a
//     native value's bytes are the same in every little endian transfer
//     syntax;
//   - both encapsulated in the same transfer syntax: every byte of the
//     encapsulations is equal, items, Basic Offset Table and padding
//     included; the same compression written another way is not the same;
//   - one native, one encapsulated: the native value's bytes equal the
//     other decoded (a native value of odd length may have one more byte,
//     its padding, which must be zero, PS3.5 7.1.1);
//   - encapsulated in two transfer syntaxes: both decode to the same
//     samples, the only comparison there is of two compressions.
//
// Each decoding is bounded by decodeLimit; one that fails or is past it is
// not the same.
func samePixels(a, b *header.Content, sameSyntax bool, decodeLimit int64) bool {
	if a.HasPixels() != b.HasPixels() {
		return false
	}
	if !a.HasPixels() {
		return true
	}
	ea, eb := a.Encapsulated(), b.Encapsulated()
	switch {
	case !ea && !eb, ea && eb && sameSyntax:
		return bytes.Equal(a.PixelValue(), b.PixelValue())
	case ea && eb:
		pa, okA := a.DecodedPixels(decodeLimit)
		pb, okB := b.DecodedPixels(decodeLimit)
		return okA && okB && bytes.Equal(pa, pb)
	}
	native, other := a, b
	if ea {
		native, other = b, a
	}
	decoded, ok := other.DecodedPixels(decodeLimit)
	if !ok {
		return false
	}
	raw := native.PixelValue()
	if len(raw) == len(decoded)+1 && raw[len(raw)-1] == 0 {
		raw = raw[:len(decoded)]
	}
	return bytes.Equal(raw, decoded)
}

// readHeader reads a file's header, answering nil and no error for one that
// is not DICOM or does not fit in bound.
func readHeader(r io.ReaderAt, size, bound int64) (*header.Header, error) {
	h, err := header.ReadWithin(r, size, bound)
	if notComparable(err) {
		return nil, nil
	}
	return h, err
}

// notComparable reports an error that says the file is not one sameInstance
// compares (not DICOM, or past a bound), rather than a failure to read it.
func notComparable(err error) bool {
	var nd *header.NotDICOMError
	var big *header.TooLargeError
	return errors.As(err, &nd) || errors.As(err, &big)
}

// compareChunk is how much of each file equalTails reads at a time.
const compareChunk = 64 << 10

// equalTails reports whether the bytes of a from aStart to aSize equal those
// of b from bStart to bSize, and b's whole bytes, its first bStart read
// once more, have the SHA-256 bSum.
func equalTails(a io.ReaderAt, aStart, aSize int64, b io.ReaderAt, bStart, bSize int64, bSum tenant.SHA256) (bool, error) {
	if aSize-aStart != bSize-bStart {
		return false, nil
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, io.NewSectionReader(b, 0, bStart)); err != nil {
		return false, err
	}
	ra, rb := io.NewSectionReader(a, aStart, aSize-aStart), io.NewSectionReader(b, bStart, bSize-bStart)
	bufA, bufB := make([]byte, compareChunk), make([]byte, compareChunk)
	for {
		na, errA := io.ReadFull(ra, bufA)
		nb, errB := io.ReadFull(rb, bufB)
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		sum.Write(bufB[:nb])
		endA := errors.Is(errA, io.EOF) || errors.Is(errA, io.ErrUnexpectedEOF)
		endB := errors.Is(errB, io.EOF) || errors.Is(errB, io.ErrUnexpectedEOF)
		switch {
		case errA != nil && !endA:
			return false, errA
		case errB != nil && !endB:
			return false, errB
		case endA || endB:
			return endA && endB && tenant.SHA256(sum.Sum(nil)) == bSum, nil
		}
	}
}

// repairs returns, of the files a claim answered as the same file as an
// instance held, those whose instance a scrub marked damaged or missing,
// each with the id of the finding that marked it: the same SOP Instance UID
// and received checksum, a copy of what was archived, which is held as one
// that repairs the instance rather than ignored as a duplicate. A file the
// claim answered as a different file of a marked instance is held as one,
// never compared with the damaged object (sameAsHeld). It asks the catalog
// only when the claim answered a same or a different file.
func (p *Pipeline) repairs(ctx context.Context, files []tenant.ReceivedFile, answers []tenant.Duplicate) (map[string]string, error) {
	var uids []string
	for i, d := range answers {
		if d.Kind == tenant.SameFile || d.Kind == tenant.DifferentFile {
			uids = append(uids, files[i].SOPInstanceUID)
		}
	}
	if len(uids) == 0 {
		return nil, nil
	}
	return p.store.DamagedInstances(ctx, uids)
}

// repairHeld reports whether a reception other than r holds, for the
// repair of the instance the finding marked, a file of f's SOP Instance UID
// and received checksum: one held copy per finding and checksum is kept,
// however many times the same bytes are sent again. A record of r itself
// (a step run again) is not another's: r's own hold is written again,
// which the store skips.
func (p *Pipeline) repairHeld(ctx context.Context, r tenant.Reception, f tenant.ReceivedFile, finding string) (bool, error) {
	filter := tenant.QuarantineFilter{State: tenant.QuarantineHeld, Reason: tenant.QuarantineRepairsDamaged, SOPInstanceUID: f.SOPInstanceUID}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		held, next, err := p.store.ListQuarantined(ctx, filter, page)
		if err != nil {
			return false, err
		}
		for _, q := range held {
			if q.ReceptionID != r.ID && q.SHA256 == f.SHA256 && q.Details["finding"] == finding && q.ContentKept {
				return true, nil
			}
		}
		if next == "" {
			return false, nil
		}
		page.Cursor = next
	}
}
