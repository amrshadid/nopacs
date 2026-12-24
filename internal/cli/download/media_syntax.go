// SPDX-License-Identifier: Apache-2.0

package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"strings"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
)

// errNotConverted is an instance that stayed in the syntax it is stored in
// though Explicit VR Little Endian was asked for: the server could not make
// the copy without loss, or the copy was not what was asked for. The
// download goes on, and says so.
var errNotConverted = errors.New("kept in its stored syntax")

// maxConvertedBytes bounds a converted copy that is read: the server bounds
// what it converts (transcode.max-bytes), and this keeps a server that does
// not from filling the disk.
const maxConvertedBytes = 16 << 30

// convertAccept asks for an instance in Explicit VR Little Endian, as stored
// when it already is (PS3.18 8.7.3.5).
const convertAccept = `multipart/related; type="application/dicom"; transfer-syntax=` + syntaxExplicitLE

// convert replaces the file at full, a whole checked copy of the instance
// the archive holds, with the copy in Explicit VR Little Endian the server
// makes without loss (WADO-RS with the transfer-syntax parameter, PS3.18
// 10.4.1.1.1). The copy is written beside the file and renamed over it only
// when its header names the same SOP Instance UID in the syntax asked for;
// the selection file records what is on disk now beside what the archive
// announced, so a rerun keeps the copy and fetches nothing. An instance the
// server cannot convert is returned as errNotConverted and left as it is.
//
// The request names the UIDs in the file's own header: the archive answers by
// the UIDs it holds, which a de-identifying receiver replaced before the file
// was archived, so the header of the archived file and the archive agree.
func (r *run) convert(ctx context.Context, j convertJob) error {
	e, full, sop := j.e, j.full, j.sop
	study, series := j.study, j.series
	if study == "" || series == "" || sop == "" {
		return fmt.Errorf("%w: its header names no study, series and instance UIDs", errNotConverted)
	}
	res, err := r.c.OpenWADOInstance(ctx, r.tenant, study, series, sop, convertAccept)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	switch {
	case res.StatusCode == http.StatusOK:
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500:
		return fault.New(fault.Unavailable, fmt.Sprintf("the server answered %d for the copy of %s in Explicit VR Little Endian; running the same download again continues", res.StatusCode, cleanText(e.Path)))
	default:
		return fmt.Errorf("%w: the server answered %d", errNotConverted, res.StatusCode)
	}
	mt, params, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/related" || params["boundary"] == "" {
		return fmt.Errorf("%w: the server did not answer multipart/related", errNotConverted)
	}
	part, err := multipart.NewReader(res.Body, params["boundary"]).NextPart()
	if err != nil {
		return fmt.Errorf("%w: the server's answer holds no instance", errNotConverted)
	}
	tmp := full + partSuffix
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // #nosec G304 -- a file under the download's directory.
	if err != nil {
		return fault.Wrap(fault.Internal, err, "cannot write "+tmp+": "+err.Error())
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(part, maxConvertedBytes+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		_ = os.Remove(tmp)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fault.Wrap(fault.Unavailable, err, "the copy of "+cleanText(e.Path)+" broke off: "+err.Error())
	case n > maxConvertedBytes:
		_ = os.Remove(tmp)
		return fmt.Errorf("%w: the copy is larger than %d bytes", errNotConverted, int64(maxConvertedBytes))
	}
	got, err := readHeader(tmp)
	if err != nil || got.GetDataset().TransferSyntaxUID() != syntaxExplicitLE || uidOf(got.GetDataset(), 0x0008, 0x0018) != sop {
		_ = os.Remove(tmp)
		return fmt.Errorf("%w: the copy is not the instance in Explicit VR Little Endian", errNotConverted)
	}
	if err := os.Rename(tmp, full); err != nil {
		_ = os.Remove(tmp)
		return fault.Wrap(fault.Internal, err, "renaming "+tmp+": "+err.Error())
	}
	st, _ := os.Stat(full)
	r.sel.recordLocal(e.Path, n, hex.EncodeToString(h.Sum(nil)), st)
	return nil
}

// uidOf reads the UID at group, element from ds, without its padding; "" when
// it is absent.
func uidOf(ds *dataset.Dataset, group, element uint16) string {
	elem, ok := ds.Get(tag.New(group, element))
	if !ok {
		return ""
	}
	raw, ok := elem.Bytes()
	if !ok {
		return ""
	}
	return strings.TrimRight(string(raw), " \x00")
}
