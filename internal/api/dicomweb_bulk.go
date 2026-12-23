// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"io"
	"net/http"
	"strconv"

	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
)

// bulkData answers a bulk value of an instance (PS3.18 10.4.1.1.5): the
// bytes at the place of its file a BulkDataURI of the metadata names, its
// query's offset and length, as the plain download's window names them.
// The SHA-256 is that of the whole instance, so a part of it is checked
// for its length only.
func (x *webRequest) bulkData(ctx context.Context) error {
	multi, perr := dicomweb.AcceptBulk(x.r)
	if perr != nil {
		return x.refuse(perr)
	}
	win, err := windowOf(x.r.URL.RawQuery)
	if err == nil && !win.given {
		err = invalid("query", messageBadWindow)
	}
	if err != nil {
		return x.refuse(&dicomweb.Error{Status: http.StatusBadRequest, Message: fault.Message(err)})
	}
	t, err := x.locate(ctx)
	if err != nil {
		return x.fail(err)
	}
	if err := x.marked(ctx, t); err != nil {
		return x.fail(err)
	}
	in := *t.instance
	if win.offset+win.length > in.Length {
		return x.fail(fault.New(fault.NotFound, "the instance holds no bulk value at this place"))
	}
	ls := x.newLines()
	defer ls.closeAll()
	sl, err := ls.of(ctx, t.series)
	if err != nil {
		return x.fail(err)
	}
	// A bulk value may be the instance's pixels, or a part of them: a
	// masked key is refused every bulk value of an instance whose pixels
	// are not known clean, whichever the window names.
	if perr, err := x.storedRefusal(ctx, sl, in); err != nil || perr != nil {
		if err != nil {
			return x.fail(err)
		}
		return x.refuse(perr)
	}
	var mp *dicomweb.Multipart
	stream, stop, err := x.openStream(ctx, func() {
		h := x.w.Header()
		if multi {
			h.Set("Content-Type", mp.ContentType())
		} else {
			h.Set("Content-Type", dicomweb.MediaOctetStream)
			h.Set("Content-Length", strconv.FormatInt(win.length, 10))
		}
		x.w.WriteHeader(http.StatusOK)
	})
	if err != nil {
		return x.fail(err)
	}
	defer stop()
	mp = dicomweb.NewMultipart(stream, dicomweb.MediaOctetStream)
	if x.r.Method == http.MethodHead {
		return stream.end(nil, 0)
	}
	part := func() (io.Writer, error) { return stream, nil }
	if multi {
		part = func() (io.Writer, error) { return mp.Part(dicomweb.MediaOctetStream, "") }
	}
	if _, err := x.copyRange(stream.ctx, sl, in, in.Offset+win.offset, win.length, nil, part); err != nil {
		return stream.end(instanceFailure(err, pathOf(t.series)), 0)
	}
	if multi {
		if err := mp.Close(); err != nil {
			return stream.end(err, 1)
		}
	}
	return stream.end(nil, 1)
}
