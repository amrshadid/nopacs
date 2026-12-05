// SPDX-License-Identifier: Apache-2.0

package deidjob

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"

	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A pixel re-run blanks an archived image again by the tenant's pixel
// templates as they are now (engine.Engine.TemplateRegions under the version
// the instance records, then engine.BlankStored in the image's own syntax),
// and gives each image it changes a new revision through the same Reviser,
// and so the same corrections' edit path, as a profile re-run. A template is
// a setting of the tenant, not a profile version, so an image archived
// before a template for its device was added or changed keeps the blanking
// in force when it came; this mode is how it gets the current one. An
// instance revised but not yet recorded is met again at its new revision,
// whose regions already hold the filling (a lossy image's within the
// coding's noise, engine.BlankStored), and is passed as unchanged, never
// revised twice.

// The words of a pixel re-run's tallies and refusals.
const (
	tallyRerunPixels = "rerun_pixels"
	detailPixelsKept = "pixels_kept/"
	// detailPixelsNoTemplate is an archived image whose rule fills by
	// template but that no template fits by the device its header names.
	detailPixelsNoTemplate = "pixels_no_template"
	// detailPixelsUndecodable is an archived image the library could not
	// decode, fill and code again.
	detailPixelsUndecodable = "deid_failed/pixels_undecodable"
	detailUnwritable        = "deid_failed/unwritable"
	detailUnreadable        = "deid_failed/unreadable"
	detailAfterUnreadable   = "deid_failed/after_unreadable"
	detailCharset           = "deid_failed/" + receive.TightenCharset
)

// reblankParams code a lossy image again after its regions are filled, its
// original parameters being unknown: a JPEG quality of 95, JPEG-LS at NEAR 0
// (lossless, a coding its near-lossless syntax includes) and lossy JPEG 2000
// to a PSNR of 50 dB, close to what a lossy archive keeps, so the second
// loss stays small beside the first. A JPEG 2000 or HTJ2K image stored
// without loss under its lossy syntax is coded again without loss, not with
// these (engine.BlankStored).
var reblankParams = dataset.EncoderParams{JPEGQuality: 95, JPEGLSNear: 0, JPEG2000Rate: compress.JPEG2000Rate{PSNR: 50}}

// errNothingToWrite stops a rewrite whose image is kept or already blank.
var errNothingToWrite = errors.New("deidjob: the image needs no new revision")

// rerunPixels judges one archived file of a pixel re-run and publishes its
// new revision when the current templates change its pixels. An error is a
// cause that is not the file's.
func (j *judge) rerunPixels(ctx context.Context, in tenant.SeriesInstance, file []byte, facts receptionFacts, v *verdict) error {
	refuse := func(detail string, tally ...string) {
		v.kind, v.code, v.detail = resultRefused, tenant.FailureWouldHold, detail
		v.tallies[tallyKey(append([]string{tallyHold}, tally...)...)]++
	}
	unchanged := func() error {
		v.kind = resultPassed
		v.tallies[tallyKey(tallyRerunPixels, "unchanged")]++
		return nil
	}
	if in.Profile.IsZero() {
		// Its pixels are what was sent: blanking them is a reception's work,
		// under a profile, never a re-run's.
		v.kind, v.code, v.detail = resultNoted, tenant.FailureNotDeidentified, detailAsReceived
		v.tallies[tallyAsReceived]++
		return nil
	}
	en, err := j.engineFor(ctx, in.Profile)
	if err != nil {
		return err
	}
	if en == nil {
		refuse(detailUnusable, "deid_failed", "profile_unusable")
		return nil
	}
	h, err := header.ReadWithin(bytes.NewReader(file), int64(len(file)), j.headerLimit)
	if err != nil {
		refuse(detailUnreadable, "deid_failed", "unreadable")
		return nil
	}
	ds, source, _, err := h.Dataset(bytes.NewReader(file))
	if err != nil {
		refuse(detailUnreadable, "deid_failed", "unreadable")
		return nil
	}
	if uid, ok := h.UID(header.SeriesUID); ok && validUID(uid) {
		if facts.rec.Device, err = j.keptDevice(ctx, uid); err != nil {
			return err
		}
	}
	work, err := en.TemplateRegions(ctx, ds, facts.rec, j.pixelLimit)
	var failure *engine.Failure
	switch {
	case errors.As(err, &failure):
		refuse("deid_failed/"+string(failure.Cause), "deid_failed", string(failure.Cause))
		return nil
	case err != nil:
		return fault.New(fault.KindOf(err), "a pixel template could not be read now")
	case work == nil:
		return unchanged()
	case len(work.Regions) == 0:
		// Its rule asks for a template and none fits: listed by instance,
		// apart from the images already blank, so a site sees which images
		// a template did not reach (an image of a device no template is
		// written for, or one of a series archived with no kept device whose
		// maker or model the profile removed) and can add the template they
		// need.
		v.kind, v.code, v.detail = resultNoted, tenant.FailureUndecided, detailPixelsNoTemplate
		v.tallies[tallyKey(tallyRerunPixels, "no_template")]++
		return nil
	}
	if receive.CheckRewritable(file, j.headerLimit) != nil {
		refuse(detailCharset, "deid_failed", receive.TightenCharset)
		return nil
	}
	if j.memory != nil {
		// The file, its rewrite, and the image decoded twice (BlankStored).
		release, err := j.memory.Reserve(ctx, 2*int64(len(file))+2*work.DecodedBytes)
		var refusal *check.Refusal
		switch {
		case errors.As(err, &refusal):
			refuse("deid_failed/"+refusal.Detail(), "deid_failed", refusal.Detail())
			return nil
		case err != nil:
			return fault.New(fault.Unavailable, "an image could not be blanked now")
		}
		defer release()
	}
	var res engine.Reblanked
	var blankErr error
	written, err := receive.RewriteFile(file, j.headerLimit, func(rds *dataset.Dataset) error {
		if err := imageInMemory(rds, source); err != nil {
			blankErr = err
			return err
		}
		res, blankErr = engine.BlankStored(rds, work.Regions, reblankParams)
		switch {
		case blankErr != nil:
			return blankErr
		case res.Kept, res.Unchanged:
			return errNothingToWrite
		}
		return nil
	})
	switch {
	case blankErr != nil:
		refuse(detailPixelsUndecodable, "deid_failed", "pixels_undecodable")
		return nil
	case errors.Is(err, errNothingToWrite) && res.Kept:
		// No coder here writes its syntax, and writing it native would grow
		// the archive several times over: kept as it is, and listed by
		// instance for a person to act on.
		v.kind, v.code, v.detail = resultRefused, tenant.FailureWouldHold, detailPixelsKept+res.Syntax
		v.tallies[tallyKey(tallyRerunPixels, "kept", res.Syntax)]++
		return nil
	case errors.Is(err, errNothingToWrite):
		return unchanged()
	case err != nil:
		refuse(detailUnwritable, "deid_failed", "unwritable")
		return nil
	}
	if _, err := header.ReadWithin(bytes.NewReader(written), int64(len(written)), int64(len(written))+j.headerLimit); err != nil {
		refuse(detailAfterUnreadable, "deid_failed", "after_unreadable")
		return nil
	}
	// Published without the check after, by design: the header's values
	// are the archived file's own, which the check after passed when it was
	// archived, and BlankStored replaces only the image's own elements
	// (groups 0028 and 7FE0) with what the coder wrote, which carry no value
	// read from the sender; the check after does not search pixel data. So
	// no value is searched for again.
	return j.publish(ctx, in, Revision{File: written, Profile: in.Profile, ProfileSHA256: j.sums[in.Profile], Base: baseText(j.base),
		Pixels: true}, tallyRerunPixels, v)
}

// imageInMemory reads into memory, from source (the file the data set was
// read from), the values of ds's image elements (groups 0028 and 7FE0) that
// were left in the file, which BlankStored decodes and codes again; each is
// at most MaxPixelBytes.
func imageInMemory(ds *dataset.Dataset, source io.ReaderAt) error {
	for _, t := range ds.Tags() {
		if g := uint16(uint32(t) >> 16); g != 0x0028 && g != 0x7FE0 {
			continue
		}
		e, _ := ds.Get(t)
		ref, inFile := e.GetValue().(dataelem.ValueInFile)
		if !inFile {
			continue
		}
		if ref.Length < 0 || ref.Length > MaxPixelBytes || source == nil {
			return errors.New("deidjob: an image element cannot be read into memory")
		}
		b := make([]byte, ref.Length)
		if _, err := source.ReadAt(b, ref.Offset); err != nil {
			return errors.New("deidjob: an image element cannot be read from its file")
		}
		e.SetValue(b)
	}
	return nil
}

// keptDevice returns the device the series of archived UID seriesUID named
// as received, which its reception kept sealed (tenant.SeriesDevices), so
// its images are matched to a template by the device that drew them even
// when the profile removed it from the archived header; nil for a series
// that keeps none (one archived before devices were kept, or by a store
// that keeps none) or whose seal does not open, whose images are matched by
// the archived header. It is read once per series and only to pick a
// template: never logged, tallied or written. An error is a database that
// does not answer.
func (j *judge) keptDevice(ctx context.Context, seriesUID string) (*engine.Device, error) {
	if d, ok := j.devices[seriesUID]; ok {
		return d, nil
	}
	if j.devices == nil {
		j.devices = map[string]*engine.Device{}
	}
	store, ok := j.p.(tenant.SeriesDevices)
	if !ok || len(j.uidKey) == 0 {
		j.devices[seriesUID] = nil
		return nil, nil
	}
	sealed, found, err := store.SeriesDevice(ctx, seriesUID)
	if err != nil {
		return nil, err
	}
	var out *engine.Device
	if found {
		if d, err := receive.OpenSeriesDevice(j.uidKey, seriesUID, sealed); err == nil {
			out = &d
		}
	}
	j.devices[seriesUID] = out
	return out, nil
}
