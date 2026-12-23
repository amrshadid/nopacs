// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"io"
	"net/http"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/dicomweb"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// metadata answers the metadata of a study, a series or an instance
// (PS3.18 10.4.1.1.2): a JSON array of each instance's DICOM JSON, read as
// the metadata service reads it, from one read of each series' metadata
// file a page of instances at a time, so a study is never held whole.
// Each BulkDataURI names the bulk data resource of the instance (PS3.18
// F.2.6), which answers the same bytes the plain download's window does.
// An instance whose DICOM JSON is longer than one answer holds (webMaxAnswer)
// fails the answer, never listed with its UIDs alone.
func (x *webRequest) metadata(ctx context.Context) error {
	media, perr := dicomweb.AcceptJSON(x.r)
	if perr != nil {
		return x.refuse(perr)
	}
	t, err := x.locate(ctx)
	if err != nil {
		return x.fail(err)
	}
	if err := x.marked(ctx, t); err != nil {
		// One instance a scrub marked: data loss before the answer's first
		// byte, as its retrieve answers.
		return x.fail(err)
	}
	if t.instance == nil {
		// Of a study or a series, every instance is looked at before the
		// first byte too: a marked one met after the answer began would end
		// the JSON array there, with a status of success sent.
		if err := x.allReadable(ctx, t); err != nil {
			return x.fail(err)
		}
		if t, err = x.locate(ctx); err != nil {
			return x.fail(err)
		}
	}
	stream, stop, err := x.openStream(ctx, func() {
		x.w.Header().Set("Content-Type", media)
		x.w.WriteHeader(http.StatusOK)
	})
	if err != nil {
		return x.fail(err)
	}
	defer stop()
	if x.r.Method == http.MethodHead {
		return stream.end(nil, 0)
	}
	ctx = stream.ctx
	sent := 0
	sep := "["
	write := func(js string) error {
		_, err := io.WriteString(stream, sep+js)
		sep = ","
		return err
	}
	seriesList := t.seriesList
	for {
		s, ok, err := seriesList.next(ctx)
		if err != nil {
			return stream.end(err, sent)
		}
		if !ok {
			break
		}
		n, err := x.seriesMetadata(ctx, s, t.instance, write)
		sent += n
		if err != nil {
			return stream.end(err, sent)
		}
	}
	if sent == 0 {
		return stream.end(fault.New(fault.NotFound, messageNoStudy), 0)
	}
	if _, err := io.WriteString(stream, "]"); err != nil {
		return stream.end(err, sent)
	}
	return stream.end(nil, sent)
}

// seriesMetadata writes the DICOM JSON of the instances of one series, or of
// the one instance when only is not nil, and returns how many it wrote.
func (x *webRequest) seriesMetadata(ctx context.Context, s tenant.CatalogSeries, only *tenant.SeriesInstance, write func(string) error) (int, error) {
	path := pathOf(s)
	src, closeSrc, err := x.c.metadataSource(ctx, x.p, x.tenant, s, path, x.stores, x.d.Masked())
	if err != nil {
		return 0, err
	}
	defer closeSrc()
	// An answer of this kind holds each instance whole, up to what one
	// answer holds, since it has no field to say an instance was left out.
	src.maxJSON = x.c.answerBound()
	sess, err := x.p.CatalogStudy(ctx, s.PatientLabel, s.StudyLabel)
	if err != nil {
		return 0, err
	}
	var held iterator[tenant.SeriesInstance]
	if only != nil {
		held = &rowsOf[tenant.SeriesInstance]{rows: []tenant.SeriesInstance{*only}}
	} else {
		held = x.heldOf(s, master.MaxPageLimit)
	}
	n := 0
	var batch []tenant.SeriesInstance
	flush := func() error {
		for len(batch) > 0 {
			got, err := src.page(ctx, batch)
			if err != nil {
				return err
			}
			for i, m := range got {
				js, err := x.webJSON(src, sess, s, batch[i], m)
				if err != nil {
					return err
				}
				if err := write(js); err != nil {
					return err
				}
				n++
			}
			batch = batch[len(got):]
		}
		return nil
	}
	for {
		in, ok, err := held.next(ctx)
		if err != nil {
			return n, err
		}
		if !ok {
			return n, flush()
		}
		batch = append(batch, in)
		if len(batch) == master.MaxPageLimit {
			if err := flush(); err != nil {
				return n, err
			}
		}
	}
}

// webJSON returns an instance's DICOM JSON as the retrieve service answers
// it: the metadata service's, with each BulkDataURI made the absolute URI
// of the instance's bulk data resource, the same place in its query. An
// instance whose JSON is longer than one answer holds, or whose header is
// longer than receiver.header-limit, is an error (tooLargeToAnswer): the
// answer fails with 413 before its first byte or is cut visibly, and never
// lists the instance with its UIDs alone as if that were all it holds.
func (x *webRequest) webJSON(src *metaSource, sess tenant.CatalogStudy, s tenant.CatalogSeries, held tenant.SeriesInstance, m *v1.InstanceMetadata) (string, error) {
	instance := x.base() + "/studies/" + sess.StudyUID + "/series/" + s.SeriesUID + "/instances/" + held.SOPInstanceUID
	if m.GetJsonTooLarge() || m.GetDicomJson() == "" {
		return "", tooLargeToAnswer(messageMetadataTooLarge)
	}
	// The metadata service writes each URI as the plain download's path
	// and a query; every part of that path is a label or a UID, which JSON
	// writes as they are, so the path is found as written.
	from := src.uriFor(held.SOPInstanceUID)(0, 0)
	from = `"` + from[:strings.IndexByte(from, '?')+1]
	return strings.ReplaceAll(m.GetDicomJson(), from, `"`+instance+"/bulkdata?"), nil
}

// messageMetadataTooLarge is what a metadata answer says of an instance
// whose header cannot be answered whole.
const messageMetadataTooLarge = "an instance's header is too long to be answered as metadata; download the instance for its header"
