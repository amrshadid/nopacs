// SPDX-License-Identifier: Apache-2.0

package send

import (
	"bytes"
	"errors"
	"io"
	"slices"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/transcode"
)

// wholeFile reads the instance st whole, its Part 10 file as head, the
// start already read, followed by ds, to be converted for a peer that did
// not accept the syntax it is stored in. It waits for a place among the
// server's transcodes (checkedread.Slots.TakeDecode) before it reads, and
// returns the function that gives the place back once the converted bytes
// are sent. An instance whose stored bytes, or whose pixels decoded, are
// past transcode.max-bytes is the refusal too_large_to_transcode: it fails
// alone and is never sent as stored in its place. A read that ends early is
// the refusal or the outcome a read of the archive has (readEnded); the
// unit's end while it waits is the outcome stopped.
func (u *unitRun) wholeFile(st *stream, head []byte, ds io.Reader, size int64) (file []byte, info transcode.Info, give func(), res *result, out *outcome) {
	maxBytes, _ := u.sup.cfg.Reads.DecodeBounds()
	refuse := func(r result) ([]byte, transcode.Info, func(), *result, *outcome) {
		return nil, transcode.Info{}, nil, &r, nil
	}
	tooLarge := refused(tenant.FailureTooLargeToTranscode, 0, detailTooLargeToTranscode)
	if size > maxBytes {
		return refuse(tooLarge)
	}
	give, err := u.sup.cfg.Reads.TakeDecode(u.ctx)
	if err != nil {
		return nil, transcode.Info{}, nil, nil, &outcome{stopped: true}
	}
	file, err = transcode.Whole(head, ds, size, maxBytes)
	switch {
	case errors.Is(err, transcode.ErrTooLarge):
		give()
		return refuse(tooLarge)
	case err != nil:
		give()
		_ = st.Close()
		d := &dimseAssociation{u: u}
		r, o := d.readEnded(st, err)
		if o != nil {
			return nil, transcode.Info{}, nil, nil, o
		}
		return refuse(r)
	}
	info, err = transcode.Inspect(file)
	switch {
	case err != nil:
		give()
		return refuse(refused(tenant.FailureSyntaxNotAccepted, 0, detailNotConverted))
	case info.Decoded > maxBytes:
		give()
		return refuse(tooLarge)
	}
	return file, info, give, nil, nil
}

// notConverted returns the refusal of an instance a conversion failed for:
// a stored syntax that is not decoded, or a target no lossless coder
// writes, is told apart from a decoder's or coder's own failure.
func notConverted(err error) result {
	if errors.Is(err, transcode.ErrNotConvertible) {
		return refused(tenant.FailureSyntaxNotAccepted, 0, detailNotDecoded)
	}
	return refused(tenant.FailureSyntaxNotAccepted, 0, detailNotConverted)
}

// stowPart returns the bytes of the part x is sent as, its Part 10 file, for
// a stow sender that names the syntaxes its peer takes
// (tenant.STOWSender.AcceptedSyntaxes): the stored file as it is when its
// syntax is one of them, and otherwise, unless the sender never transcodes,
// the file converted without loss into the first of them a coder reaches,
// with that syntax and the function that gives back the place the
// conversion holds among the server's transcodes. An instance that cannot
// be sent is the refusal it gets alone. A failure of the storage is the
// error, which ends the request.
func (u *unitRun) stowPart(st *stream, x *item) (body io.Reader, give func(), syntax string, res *result, err error) {
	prefix := make([]byte, metaPrefix)
	size := x.in.Length
	m, ds, err := dataSetOf(st, size, prefix)
	if err != nil {
		_ = st.Close()
		switch {
		case st.damaged():
			u.dataLoss(detailDamaged)
			r := refused(tenant.FailureDamagedInStorage, 0, detailDamaged)
			return nil, nil, "", &r, nil
		case errors.Is(err, errNoMeta), errors.Is(err, errMetaDisagrees):
			r := refused(tenant.FailureMetaUnreadable, 0, detailNoMeta)
			if errors.Is(err, errMetaDisagrees) {
				r = refused(tenant.FailureMetaUnreadable, 0, detailMetaDisagrees)
			}
			return nil, nil, "", &r, nil
		case st.failed() != nil:
			return nil, nil, "", nil, st.failed()
		}
		return nil, nil, "", nil, err
	}
	head := prefix[:m.start]
	if slices.Contains(u.row.STOW.AcceptedSyntaxes, m.syntax) {
		return io.MultiReader(bytes.NewReader(head), ds), nil, "", nil, nil
	}
	if u.row.STOW.TranscodeNever {
		r := refused(tenant.FailureSyntaxNotAccepted, 0, detailSyntax)
		return nil, nil, "", &r, nil
	}
	file, info, give, rr, out := u.wholeFile(st, head, ds, size)
	if out != nil {
		return nil, nil, "", nil, errors.New("send: the unit is ending")
	}
	if rr != nil {
		return nil, nil, "", rr, nil
	}
	var last error
	for _, target := range u.row.STOW.AcceptedSyntaxes {
		if !transcode.CanCode(m.syntax, info, target) {
			continue
		}
		conv, _, err := transcode.ConvertFile(file, target)
		if err == nil {
			return bytes.NewReader(conv), give, target, nil, nil
		}
		last = err
	}
	give()
	r := notConverted(last)
	if last == nil {
		r = refused(tenant.FailureSyntaxNotAccepted, 0, detailNotDecoded)
	}
	return nil, nil, "", &r, nil
}
