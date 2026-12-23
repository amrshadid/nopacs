// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/amrshadid/nopacs/internal/blob/readat"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// copyRange copies length bytes of the file of the instance held from
// offset to out through checkedread.CopyChecked, checked against sum when
// it is not nil, read from the series' storage or a replica in step
// (metaSource.file); bytes found wrong are recorded as damage
// (checkedread.Stores.Mismatch). part, when not nil, is called before the first byte, so a part
// of a multipart body starts only once its first piece is read and
// checked.
func (x *webRequest) copyRange(ctx context.Context, sl *seriesLines, held tenant.SeriesInstance, offset, length int64, sum *tenant.SHA256, part func() (io.Writer, error)) (int64, error) {
	src := sl.src.file(held)
	body, err := src.Read(ctx, offset, length)
	if err != nil {
		return 0, err
	}
	defer func() { _ = body.Close() }() // Only read from.
	var out io.Writer
	emit := func(b []byte) error {
		if out == nil {
			if out, err = part(); err != nil {
				return err
			}
		}
		_, err := out.Write(b)
		return err
	}
	chunk := min(max(length, 1), httpChunk)
	n, err := checkedread.CopyChecked(body, length, sum, [2][]byte{make([]byte, chunk), make([]byte, chunk)}, emit)
	x.c.mismatched(ctx, src.Mismatch, err)
	return n, err
}

// target is what a retrieve names, found in the catalog: the series it
// reads, and the one instance when it names one.
type target struct {
	seriesList iterator[tenant.CatalogSeries]
	instance   *tenant.SeriesInstance
	series     tenant.CatalogSeries
}

// locate finds what the resource names: a Study Instance UID's series by label, one
// series, or one instance. Anything the tenant does not hold is NotFound.
func (x *webRequest) locate(ctx context.Context) (target, error) {
	res := x.res
	if res.Series == "" {
		sess, err := x.study(ctx, res.Study)
		if err != nil {
			return target{}, err
		}
		x.object = labelPath(sess.PatientLabel, sess.Label)
		return target{seriesList: x.seriesList(tenant.SeriesFilter{PatientLabel: sess.PatientLabel, StudyLabel: sess.Label, Order: tenant.OrderLabel}, master.MaxPageLimit)}, nil
	}
	s, err := x.series(ctx, res.Study, res.Series)
	if err != nil {
		return target{}, err
	}
	x.object = labelPath(s.PatientLabel, s.StudyLabel, s.Label)
	t := target{seriesList: &rowsOf[tenant.CatalogSeries]{rows: []tenant.CatalogSeries{s}}, series: s}
	if res.Instance != "" {
		in, err := x.heldInstance(ctx, s, res.Instance)
		if fault.KindOf(err) == fault.NotFound {
			err = fault.Wrap(fault.NotFound, err, messageNoWebInstance)
		}
		if err != nil {
			return target{}, err
		}
		t.instance = &in
	}
	return t, nil
}

// marked returns the data loss of a target that names one instance a scrub
// marked and that no replica in step serves, before anything of it is read
// or answered (checkedread.Stores.Readable); nil otherwise.
func (x *webRequest) marked(ctx context.Context, t target) error {
	if t.instance == nil {
		return nil
	}
	return x.readable(ctx, t.series, *t.instance)
}

// allReadable returns the data loss of the first instance of a target that a
// scrub marked and no replica in step serves, reading the catalog's rows
// only. It consumes the target's series: the caller locates it again.
func (x *webRequest) allReadable(ctx context.Context, t target) error {
	it := x.instancesOf(t)
	for {
		row, ok, err := it.next(ctx)
		if err != nil || !ok {
			return err
		}
		if err := x.readable(ctx, row.series, row.held); err != nil {
			return err
		}
	}
}

// readable returns the data loss of an instance of the series s a scrub
// marked and that no replica in step serves; nil otherwise.
func (x *webRequest) readable(ctx context.Context, s tenant.CatalogSeries, in tenant.SeriesInstance) error {
	if err := x.stores.Readable(ctx, checkedread.InstanceObject(in, s.SeriesUID, pathOf(s))); err != nil {
		return instanceFailure(err, pathOf(s))
	}
	return nil
}

// instancesOf iterates the instances of a target.
func (x *webRequest) instancesOf(t target) iterator[instanceRow] {
	if t.instance != nil {
		return &rowsOf[instanceRow]{rows: []instanceRow{{series: t.series, held: *t.instance}}}
	}
	return &seriesInstances{x: x, seriesList: t.seriesList, size: master.MaxPageLimit}
}

// syntaxOf returns the transfer syntax of an instance's file: its line's,
// or, for a line written before the field existed, the file's meta group,
// read by a bounded ranged read.
func syntaxOf(ctx context.Context, sl *seriesLines, held tenant.SeriesInstance) (string, error) {
	in, err := sl.line(ctx, held.SOPInstanceUID)
	if err != nil {
		return "", err
	}
	if in.TransferSyntax != "" {
		return in.TransferSyntax, nil
	}
	ts, err := header.ReadTransferSyntax(readat.New(ctx, sl.src.file(held).Store(), held.Key, held.Size), held.Size)
	if err != nil {
		return "", fileFailure(err)
	}
	return ts, nil
}

// retrieve answers a retrieve of instances (PS3.18 10.4.1.1.1): each as it
// is stored, byte for byte, checked against its SHA-256 as it is sent, when
// the request accepts its transfer syntax. One it does not accept is
// converted without loss into the first syntax the request names that a
// coder reaches (decoded to Explicit VR Little Endian, or re-encoded in
// another lossless syntax): read whole, within transcode.max-bytes and a
// place among the server's transcodes. A syntax that loses detail is never
// a target; an instance with no target, or too large, is left out, 206 when
// others were kept (PS3.18 10.4.3.1), 406 when none is, and 413 when the
// only cause is size. For a masked key, an instance whose pixels are not
// known clean (pixelGate.stored) is left out too, the answer 206 with a
// Warning that says so (dicomweb.WarnMaskedPixels), and refused with its
// reason, 403, when it leaves nothing.
func (x *webRequest) retrieve(ctx context.Context) error {
	want, perr := dicomweb.AcceptInstances(x.r)
	if perr != nil {
		return x.refuse(perr)
	}
	if want.Bare && x.res.Level != dicomweb.Instance {
		return x.refuse(&dicomweb.Error{Status: http.StatusNotAcceptable, Message: `several instances are retrieved as multipart/related; type="` + dicomweb.MediaDICOM + `"`})
	}
	t, err := x.locate(ctx)
	if err != nil {
		return x.fail(err)
	}
	if err := x.marked(ctx, t); err != nil {
		return x.fail(err)
	}
	// The count reads the series' metadata files and, for a masked key,
	// every instance's header: within the key's place among the reads, as
	// the answer's bytes are.
	if err := x.holdRead(); err != nil {
		return x.fail(err)
	}
	ls := x.newLines()
	defer ls.closeAll()
	status := http.StatusOK
	// Every instance the answer will hold is looked at before its first
	// byte: one a scrub marked damaged is data loss for the whole answer,
	// said while a status can still be given, never a multipart body cut
	// at that instance after the others were sent.
	kept, left, large, masked, err := x.countAccepted(ctx, t, want, ls)
	if err != nil {
		return x.fail(err)
	}
	if kept == 0 && masked != nil {
		return x.refuse(masked)
	}
	if !want.Any && kept == 0 {
		if large > 0 && large == left {
			return x.refuse(&dicomweb.Error{Status: http.StatusRequestEntityTooLarge, Message: messageTooLargeToTranscode})
		}
		return x.refuse(&dicomweb.Error{Status: http.StatusNotAcceptable, Message: messageServedMediaType})
	}
	maskedOut := masked != nil
	if left > 0 || maskedOut {
		status = http.StatusPartialContent
	}
	if t, err = x.locate(ctx); err != nil {
		return x.fail(err)
	}
	if want.Bare {
		return x.retrieveBare(ctx, *t.instance, t.series, ls, want)
	}
	var mp *dicomweb.Multipart
	stream, stop, err := x.openStream(ctx, func() {
		x.w.Header().Set("Content-Type", mp.ContentType())
		if maskedOut {
			x.w.Header().Add("Warning", dicomweb.Warning(x.r, dicomweb.WarnMaskedPixels))
		}
		x.w.WriteHeader(status)
	})
	if err != nil {
		return x.fail(err)
	}
	defer stop()
	mp = dicomweb.NewMultipart(stream, dicomweb.MediaDICOM)
	if x.r.Method == http.MethodHead {
		return stream.end(nil, 0)
	}
	ctx = stream.ctx
	it := x.instancesOf(t)
	sent := 0
	// refused keeps why instances converted were left out for what only
	// their header says, or for want of a place among the transcodes: the
	// answer is then partial (206, while its status is not yet written),
	// and when it holds nothing, it is refused as a single instance would
	// be (413 when every one was too large, 406 otherwise, 503 when none
	// found a place).
	var refused []*dicomweb.Error
	for {
		row, ok, err := it.next(ctx)
		if err != nil {
			return stream.end(err, sent)
		}
		if !ok {
			break
		}
		sl, err := ls.of(ctx, row.series)
		if err != nil {
			return stream.end(err, sent)
		}
		kind, target, ts, err := x.answerFor(ctx, sl, row, want)
		if err != nil {
			return stream.end(err, sent)
		}
		if kind == answerLeft || kind == answerTooLarge {
			continue
		}
		in, sum := row.held, row.held.ArchivedSHA256
		if err := x.readable(ctx, row.series, in); err != nil {
			// Before the instance's part begins: none of its bytes is sent.
			return stream.end(err, sent)
		}
		if x.d.Masked() {
			// Only what the count judged is answered, so the status and the
			// Warning, written before the first part, say all that is left
			// out: an instance refused was counted out, and one that came
			// since the count was never judged and is not sent either, as if
			// it had come after the answer.
			if refused, judged := x.pixelGate().judgedBefore(in); refused || !judged {
				continue
			}
		}
		if kind == answerConverted {
			err := x.sendConverted(ctx, mp, sl, row, ts, target)
			switch {
			case err == nil:
				sent++
			case errors.Is(err, errNoDecodePlace) && !stream.begun:
				// Before the answer begins, the client is told to come
				// back rather than sent less than it asked for.
				return stream.end(err, sent)
			case leftOut(err):
				// Nothing of the instance's part was written: the part
				// is skipped (PS3.18 10.4.3.1).
				var perr *dicomweb.Error
				errors.As(err, &perr)
				refused = append(refused, perr)
				if !stream.begun {
					status = http.StatusPartialContent
				}
			default:
				return stream.end(err, sent)
			}
			continue
		}
		if _, err := x.copyRange(ctx, sl, in, in.Offset, in.Length, &sum, func() (io.Writer, error) {
			return mp.Part(dicomweb.MediaDICOM, ts)
		}); err != nil {
			return stream.end(instanceFailure(err, pathOf(row.series)), sent)
		}
		sent++
	}
	if sent == 0 && len(refused) > 0 {
		if left > large {
			// One left out before the answer had no syntax to be made in.
			refused = append(refused, &dicomweb.Error{Status: http.StatusNotAcceptable})
		}
		return stream.end(refusedAll(refused), 0)
	}
	if sent == 0 {
		// Everything was removed between the look and the answer.
		return stream.end(fault.New(fault.NotFound, messageNoStudy), 0)
	}
	if err := mp.Close(); err != nil {
		return stream.end(err, sent)
	}
	return stream.end(nil, sent)
}

// refusedAll is the refusal of a retrieve every instance of which was left
// out converting it: 413 when each was too large, 503 when one found no
// place among the transcodes (asking again may serve it), 406 otherwise.
func refusedAll(refused []*dicomweb.Error) *dicomweb.Error {
	large := 0
	for _, r := range refused {
		if r.Status == http.StatusServiceUnavailable {
			return r
		}
		if r.Status == http.StatusRequestEntityTooLarge {
			large++
		}
	}
	if large == len(refused) {
		return &dicomweb.Error{Status: http.StatusRequestEntityTooLarge, Message: messageTooLargeToTranscode}
	}
	return &dicomweb.Error{Status: http.StatusNotAcceptable, Message: messageLossyNotWritten}
}

// sendConverted writes the instance row as one part, converted into target.
func (x *webRequest) sendConverted(ctx context.Context, mp *dicomweb.Multipart, sl *seriesLines, row instanceRow, ts, target string) error {
	conv, give, err := x.convertedInstance(ctx, sl, row, ts, target)
	if err != nil {
		return err
	}
	defer give()
	w, err := mp.Part(dicomweb.MediaDICOM, target)
	if err != nil {
		return err
	}
	if _, err := w.Write(conv); err != nil {
		return err
	}
	if x.transcoded == nil {
		x.transcoded = map[string]int{}
	}
	x.transcoded[target]++
	return nil
}

// countAccepted counts the instances of the target the answer will hold
// (those stored in a transfer syntax the request accepts, or that can be
// converted into one), those left out, and of those the ones left out for
// their size, and returns the data loss of the first instance it holds that
// a scrub marked and no replica in step serves. A request that accepts any
// syntax reads no instance's syntax. For a masked key it judges each
// instance's pixels (pixelGate.stored): one refused is left out of kept and
// of left, and masked is the first such refusal, nil when none is.
func (x *webRequest) countAccepted(ctx context.Context, t target, want dicomweb.InstanceWant, ls *lines) (kept, left, large int, masked *dicomweb.Error, err error) {
	it := x.instancesOf(t)
	for {
		row, ok, err := it.next(ctx)
		if err != nil || !ok {
			return kept, left, large, masked, err
		}
		if !want.Any {
			sl, err := ls.of(ctx, row.series)
			if err != nil {
				return 0, 0, 0, nil, err
			}
			kind, _, _, err := x.answerFor(ctx, sl, row, want)
			if err != nil {
				return 0, 0, 0, nil, err
			}
			if kind == answerLeft || kind == answerTooLarge {
				left++
				if kind == answerTooLarge {
					large++
				}
				continue
			}
		}
		if err := x.readable(ctx, row.series, row.held); err != nil {
			return 0, 0, 0, nil, err
		}
		if x.d.Masked() {
			sl, err := ls.of(ctx, row.series)
			if err != nil {
				return 0, 0, 0, nil, err
			}
			perr, err := x.storedRefusal(ctx, sl, row.held)
			if err != nil {
				return 0, 0, 0, nil, err
			}
			if perr != nil {
				if masked == nil {
					masked = perr
				}
				continue
			}
		}
		kept++
	}
}

// retrieveBare answers one instance as application/dicom with no multipart
// body around it, which a request that accepts only that form asks for.
func (x *webRequest) retrieveBare(ctx context.Context, in tenant.SeriesInstance, s tenant.CatalogSeries, ls *lines, want dicomweb.InstanceWant) error {
	sl, err := ls.of(ctx, s)
	if err != nil {
		return x.fail(err)
	}
	// Judged when the answer was counted; asked again for the instance as
	// it is now, from what that judgment kept.
	if perr, err := x.storedRefusal(ctx, sl, in); err != nil || perr != nil {
		if err != nil {
			return x.fail(err)
		}
		return x.refuse(perr)
	}
	kind, target, ts, err := x.answerFor(ctx, sl, instanceRow{series: s, held: in}, want)
	if err != nil {
		return x.fail(err)
	}
	if kind == answerConverted {
		return x.retrieveBareConverted(ctx, in, s, sl, ts, target)
	}
	stream, stop, err := x.openStream(ctx, func() {
		h := x.w.Header()
		h.Set("Content-Type", dicomweb.MediaDICOM+"; transfer-syntax="+ts)
		h.Set("Content-Length", strconv.FormatInt(in.Length, 10))
		x.w.WriteHeader(http.StatusOK)
	})
	if err != nil {
		return x.fail(err)
	}
	defer stop()
	if x.r.Method == http.MethodHead {
		return stream.end(nil, 0)
	}
	sum := in.ArchivedSHA256
	if _, err := x.copyRange(stream.ctx, sl, in, in.Offset, in.Length, &sum, func() (io.Writer, error) { return stream, nil }); err != nil {
		return stream.end(instanceFailure(err, pathOf(s)), 0)
	}
	return stream.end(nil, 1)
}

// retrieveBareConverted is retrieveBare for an instance converted into
// target: the converted file is made before the head, so its length is known
// and a refusal is still a status.
func (x *webRequest) retrieveBareConverted(ctx context.Context, in tenant.SeriesInstance, s tenant.CatalogSeries, sl *seriesLines, ts, target string) error {
	stream, stop, err := x.openStream(ctx, func() {})
	if err != nil {
		return x.fail(err)
	}
	defer stop()
	if x.r.Method == http.MethodHead {
		stream.head = func() {
			x.w.Header().Set("Content-Type", dicomweb.MediaDICOM+"; transfer-syntax="+target)
			x.w.WriteHeader(http.StatusOK)
		}
		return stream.end(nil, 0)
	}
	conv, give, err := x.convertedInstance(stream.ctx, sl, instanceRow{series: s, held: in}, ts, target)
	if err != nil {
		return stream.end(err, 0)
	}
	defer give()
	stream.head = func() {
		h := x.w.Header()
		h.Set("Content-Type", dicomweb.MediaDICOM+"; transfer-syntax="+target)
		h.Set("Content-Length", strconv.Itoa(len(conv)))
		x.w.WriteHeader(http.StatusOK)
	}
	x.transcoded = map[string]int{target: 1}
	if _, err := stream.Write(conv); err != nil {
		return stream.end(err, 0)
	}
	return stream.end(nil, 1)
}
