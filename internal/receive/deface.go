// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"io"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deface"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// DefaceSetting reads the tenant's setting deface: off, on or required.
type DefaceSetting func(ctx context.Context) (tenant.DefaceMode, error)

// defaceImageClasses are the storage SOP classes whose series the defacing
// engine reads (PS3.4 B.5): CT and MR images, single frame, enhanced and
// legacy converted. A series of any other class is not a head volume it
// can fill, and is not read at all.
var defaceImageClasses = map[string]bool{
	"1.2.840.10008.5.1.4.1.1.2":   true, // CT Image Storage
	"1.2.840.10008.5.1.4.1.1.2.1": true, // Enhanced CT Image Storage
	"1.2.840.10008.5.1.4.1.1.2.2": true, // Legacy Converted Enhanced CT Image Storage
	"1.2.840.10008.5.1.4.1.1.4":   true, // MR Image Storage
	"1.2.840.10008.5.1.4.1.1.4.1": true, // Enhanced MR Image Storage
	"1.2.840.10008.5.1.4.1.1.4.4": true, // Legacy Converted Enhanced MR Image Storage
}

// rtStructureSetClass is RT Structure Set Storage (PS3.4 B.5), whose
// contours are drawn on an image series: a body outline among them draws
// the face a defaced series no longer has.
const rtStructureSetClass = "1.2.840.10008.5.1.4.1.1.481.3"

// defaceSlack is the memory a series' defacing takes beyond its files and
// their decoded pixels: the engine's working volumes on its 2 mm grid and
// the fit's, which do not grow with the series' resolution.
const defaceSlack = 64 << 20

// defaceState keeps the tenant's setting deface last read, and when.
type defaceState struct {
	mu    sync.Mutex
	mode  tenant.DefaceMode
	known bool
	read  time.Time
}

// defaceRun is what one archive step knows of the series it defaces.
type defaceRun struct {
	// defaced are the Series Instance UIDs the step defaced so far: an RT
	// Structure Set archived after them in the same step is matched against
	// them before the catalog holds their records.
	defaced map[string]bool
	// inCatalog are the series the catalog held when the step read it: a
	// part defaced into one of them whose record does not say defaced joins
	// instances archived with their face.
	inCatalog map[string]bool
	// archived are the series the step archives with images and none of
	// them held: an RT Structure Set drawn on one of them is decided by what
	// defacing did to it, not held awaiting it.
	archived map[string]bool
}

// newDefaceRun returns the run of an archive step that read the catalog's
// series as catalog.
func newDefaceRun(catalog tenant.CatalogLabels) *defaceRun {
	run := &defaceRun{defaced: map[string]bool{}, inCatalog: make(map[string]bool, len(catalog.Series)), archived: map[string]bool{}}
	for uid := range catalog.Series {
		run.inCatalog[uid] = true
	}
	return run
}

// contoursLast returns groups with every series that holds an RT Structure
// Set moved after the others, each part in its order: contours are drawn on
// an image series, which is then archived, and defaced, first.
func contoursLast(groups []seriesUID) []seriesUID {
	holds := func(g seriesUID) bool {
		return slices.ContainsFunc(g.files, func(f tenant.ReceivedFile) bool { return f.SOPClassUID == rtStructureSetClass })
	}
	out := make([]seriesUID, 0, len(groups))
	for _, g := range groups {
		if !holds(g) {
			out = append(out, g)
		}
	}
	for _, g := range groups {
		if holds(g) {
			out = append(out, g)
		}
	}
	return out
}

// tenantDeface returns the tenant's setting deface, read again once
// HeaderLimitInterval has passed. A read that fails keeps the mode last
// read; one that fails before any read succeeded is an error, so the step
// is tried again later: a tenant that requires defacing never archives a
// face because its setting could not be read. No Config.Deface is off.
func (p *Pipeline) tenantDeface(ctx context.Context) (tenant.DefaceMode, error) {
	if p.cfg.Deface == nil {
		return tenant.DefaceOff, nil
	}
	s := &p.defacing
	now := p.cfg.Clock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.known && now.Sub(s.read) < HeaderLimitInterval && !now.Before(s.read) {
		return s.mode, nil
	}
	m, err := p.cfg.Deface(ctx)
	if err == nil && (m == tenant.DefaceFollow || !m.Valid()) {
		err = fault.New(fault.Internal, "the tenant's setting deface holds a value defacing does not know")
	}
	if err != nil {
		if s.known {
			p.log.Warn("receive: the setting deface could not be read; the last one is kept", "reason", fault.Message(err))
			s.read = now
			return s.mode, nil
		}
		return "", fault.Wrap(fault.Unavailable, err, "the tenant's setting deface cannot be read now")
	}
	s.mode, s.known, s.read = m, true, now
	return m, nil
}

// seriesDeface returns the mode a series of r is defaced by: the archive
// rule's its route recorded, else its receiver's, else the tenant's, the
// tenant's required a floor under a mode no admin of the installation set
// (tenant.EffectiveDeface). The tenant's setting is read unless the level
// that chooses names a mode that stands whatever it says.
func (p *Pipeline) seriesDeface(ctx context.Context, r tenant.Reception, rcv tenant.Receiver) (tenant.DefaceMode, error) {
	rule, receiver := tenant.RouteDeface(r.Route), tenant.ReceiverDeface(rcv)
	chooses := rule
	if chooses.Mode == tenant.DefaceFollow || !chooses.Mode.Valid() {
		chooses = receiver
	}
	if chooses.Decides() {
		return tenant.EffectiveDeface(tenant.DefaceOff, receiver, rule), nil
	}
	m, err := p.tenantDeface(ctx)
	if err != nil {
		return "", err
	}
	return tenant.EffectiveDeface(m, receiver, rule), nil
}

// defaceSeries removes the face of a series made ready to put (prepare),
// when the mode its route, receiver or tenant sets says to, and returns the
// files still to put, the files held, and the record to commit with the
// series (nil for none). It runs once the series is whole in its reception,
// after its files were de-identified and checked and before any is put.
//
// Each file it defaces is written again as the copy beside the received one
// (incoming.Area.Derive), its puts entry changed in place (made, size, sum),
// so the caller's own list of the prepared files removes every copy made.
// The engine is deterministic, so a step tried again after a crash writes
// the same bytes.
//
// The series' localizers are judged apart from its slices (apartScouts):
// the slices as a volume, each localizer by whether it may show a face. One
// of another modality than the slices leaves the series judged whole, not a
// volume.
//
// Under required, a head volume the engine turns down is held
// deface_failed with the engine's reason, and so is a localizer that may
// show a face, alone, while the slices beside it are defaced and archived,
// and an RT Structure Set whose contours reference a series defaced in this
// step or before. A part
// of a CT or MR series too short to be a volume yet (not_a_volume) is held
// awaiting_series: the series' held parts are decided with its later parts
// as one volume (gatherDefaceParts), so a head series that comes in more than
// one reception is not archived with its face. A series labeled as another part
// of the body does not wait so: a part of it in which no head is found is
// archived, also when it holds a piece of one too small to be told, since most
// of its short parts are whole scans that nothing follows. A part the engine turns
// down for good (not a head: its pixels were looked at, or its part shows no
// face) and a localizer of a part away from the head are archived as they
// came with the reason recorded, unless the series has instances archived
// defaced: then they are held partly_defaced.
//
// Under on, a volume the engine turns down is archived as it came with the
// reason recorded. The record says defaced only while no instance of the
// series is archived with its face: a part defaced into a series that holds
// undefaced instances, or a part or a localizer archived as it came into a
// defaced series, leaves the series recorded partly_defaced. Every series
// with a CT or MR image archived here has a record, or was archived without
// one before (judgeDefaced).
func (p *Pipeline) defaceSeries(ctx context.Context, r tenant.Reception, rcv tenant.Receiver, seriesUID string, puts []written,
	run *defaceRun) ([]written, []tenant.QuarantinedFile, *tenant.SeriesDefacing, error) {
	mode, err := p.seriesDeface(ctx, r, rcv)
	if err != nil || mode == tenant.DefaceOff || len(puts) == 0 {
		return puts, nil, nil, err
	}
	var images, contours, undefaced []int
	for i, wr := range puts {
		switch {
		case releasedUndefaced(r, wr.f):
			// An admin of the installation released it to be archived as
			// it came: it is neither defaced nor held, and the series'
			// record says it holds an instance with its face.
			undefaced = append(undefaced, i)
		case defaceImageClasses[wr.f.SOPClassUID]:
			images = append(images, i)
		case wr.f.SOPClassUID == rtStructureSetClass:
			contours = append(contours, i)
		}
	}
	held := map[int]tenant.QuarantinedFile{}
	if mode == tenant.DefaceRequired && len(contours) > 0 {
		if err := p.holdContours(ctx, r, puts, contours, run, held); err != nil {
			return nil, nil, nil, err
		}
	}
	var record *tenant.SeriesDefacing
	if len(images) > 0 {
		before, err := p.store.SeriesDefacing(ctx, seriesUID)
		if err != nil {
			return nil, nil, nil, err
		}
		p.at("archive.before-deface")
		plan, err := p.defaceImages(ctx, r, puts, images)
		if err != nil {
			return nil, nil, nil, err
		}
		hold := func(i int, cause string) {
			held[i] = p.holdRecord(r, puts[i].f, tenant.QuarantineDefaceFailed, map[string]string{"cause": cause})
		}
		if len(plan.stack) > 0 {
			v := judgeDefaced(mode, plan.reason, plan.reason.Applies(), before, run.inCatalog[seriesUID])
			if v.hold != "" {
				for _, i := range plan.stack {
					hold(i, v.hold)
				}
			}
			// A volume whose every defaced copy the check after holds
			// archives no image: a record would say defaced of a series
			// that holds only its other objects, or of instances archived
			// before that this step did not touch, and contours drawn on
			// it would be judged by it.
			none := !slices.ContainsFunc(plan.stack, func(i int) bool { _, ok := plan.held[i]; return !ok })
			if !none && (v.defaced || v.record != "") {
				record = &tenant.SeriesDefacing{Defaced: v.defaced, Reason: v.record, Method: deface.Method(),
					HeadOverlap: unit(plan.measures.HeadOverlap), MaskInView: unit(plan.measures.MaskInView)}
				if plan.outcome == deface.Defaced {
					record.VoxelsChanged = plan.measures.VoxelsChanged
				}
				keepMeasures(record, before)
			}
			run.defaced[seriesUID] = run.defaced[seriesUID] || v.defaced && !none
			for i, q := range plan.held {
				held[i] = q
			}
		}
		for _, s := range plan.scouts {
			v := judgeDefaced(mode, deface.ReasonLocalizer, s.face, before, run.inCatalog[seriesUID])
			switch {
			case v.hold != "":
				hold(s.at, v.hold)
			case record != nil && record.Defaced:
				// Archived as it came beside the slices defaced now.
				record.Defaced, record.Reason = false, tenant.DefaceCausePartly
			case record == nil && v.record != "":
				record = &tenant.SeriesDefacing{Reason: v.record, Method: deface.Method()}
				keepMeasures(record, before)
			}
		}
		p.at("archive.after-deface")
	}
	if len(undefaced) > 0 {
		if record, err = p.undefacedRecord(ctx, seriesUID, record); err != nil {
			return nil, nil, nil, err
		}
	}
	if slices.ContainsFunc(puts, holdsImage) && !slices.ContainsFunc(images, func(i int) bool { _, ok := held[i]; return ok }) {
		run.archived[seriesUID] = true
	}
	if len(held) == 0 {
		return puts, nil, record, nil
	}
	ready := puts[:0:0]
	var holds []tenant.QuarantinedFile
	for i, wr := range puts {
		if q, ok := held[i]; ok {
			holds = append(holds, q)
			continue
		}
		ready = append(ready, wr)
	}
	return ready, holds, record, nil
}

// releasedUndefaced reports whether f is a file an admin of the
// installation released to be archived as it came (tenant.Release.Undefaced),
// which r's route keeps by its SOP Instance UID and checksum
// (tenant.UndefacedKey). Only that released file is: another file of the
// same UID the reception received, released or not, is defaced as any.
func releasedUndefaced(r tenant.Reception, f tenant.ReceivedFile) bool {
	return f.Released && slices.Contains(r.Route.ReleasedUndefaced, tenant.UndefacedKey(f.SOPInstanceUID, f.SHA256))
}

// undefacedRecord returns the record of a series some of whose files this
// step archives undefaced, released so by an admin of the installation:
// record, what defacing the rest came to (nil for nothing), turned to
// partly_defaced when the rest was defaced; a series the catalog holds
// defaced is partly_defaced too, with the measures of what was defaced; any other is recorded not defaced, for the
// release (released_undefaced), unless record already says why not. A
// series is never read as defaced while it holds an instance with its face.
func (p *Pipeline) undefacedRecord(ctx context.Context, seriesUID string, record *tenant.SeriesDefacing) (*tenant.SeriesDefacing, error) {
	if record != nil && !record.Defaced {
		return record, nil
	}
	if record != nil {
		out := *record
		out.Defaced, out.Reason = false, tenant.DefaceCausePartly
		return &out, nil
	}
	before, err := p.store.SeriesDefacing(ctx, seriesUID)
	if err != nil {
		return nil, err
	}
	reason := tenant.DefaceCauseReleasedUndefaced
	if before != nil && (before.Defaced || before.Reason == tenant.DefaceCausePartly) {
		reason = tenant.DefaceCausePartly
	}
	out := &tenant.SeriesDefacing{Reason: reason, Method: deface.Method()}
	keepMeasures(out, before)
	return out, nil
}

// keptDefacing returns the record of the series' defacing the catalog holds
// once a commit carrying committed (nil for none) is made: committed, which
// replaces the record, or the record the catalog holds now, which a commit
// carrying none leaves. The series' metadata file keeps it in its header, so
// a catalog made again from the storage alone gives the record back.
func (p *Pipeline) keptDefacing(ctx context.Context, seriesUID string, committed *tenant.SeriesDefacing) (*tenant.SeriesDefacing, error) {
	if committed != nil {
		return committed, nil
	}
	return p.store.SeriesDefacing(ctx, seriesUID)
}

// unit keeps a measure the engine gave within 0 to 1, the range a record
// keeps: a NaN of a fit never made is 0.
func unit(v float64) float64 {
	if !(v > 0) {
		return 0
	}
	return min(v, 1)
}

// imagePlan is what defacing a series' images came to.
type imagePlan struct {
	// stack are the images outcome, reason and measures speak of, by index
	// in puts: the slices, or every image of a series turned down before its
	// localizers were told from them.
	stack []int
	// scouts are the localizers told from the slices, judged apart.
	scouts   []scoutImage
	outcome  deface.Outcome
	reason   deface.Reason
	measures deface.Measures
	// held are image files held by the check after their defaced copy was
	// made, by index in puts.
	held map[int]tenant.QuarantinedFile
}

// defaceImages reads the image files of a series whole, under a reservation
// of the memory they take from Config.DefaceMemory, tells the localizers
// from the slices (apartScouts), has the engine decide on the slices
// and, when it defaces them, writes each file again with its face filled
// and the method recorded (writeDefaced).
func (p *Pipeline) defaceImages(ctx context.Context, r tenant.Reception, puts []written, images []int) (imagePlan, error) {
	// Every image is read before the localizers are told from the slices, so
	// a series one of whose files cannot be read, or that does not fit in
	// memory, is turned down whole.
	whole := func(reason deface.Reason) imagePlan {
		return imagePlan{stack: images, outcome: deface.Refused, reason: reason}
	}
	need, err := p.defaceMemoryOf(puts, images)
	if err != nil {
		return imagePlan{}, err
	}
	if p.cfg.DefaceMemory != nil {
		release, err := p.cfg.DefaceMemory.Reserve(ctx, need)
		var refusal *check.Refusal
		if errors.As(err, &refusal) && refusal.Cause == check.CauseTooLarge {
			return whole(deface.ReasonTooLarge), nil
		}
		if err != nil {
			return imagePlan{}, fault.Wrap(fault.Unavailable, err, "a series could not take the memory its defacing needs now")
		}
		defer release()
	}
	sets := make([]*dataset.Dataset, len(images))
	syntaxes := make([]string, len(images))
	for n, i := range images {
		ds, ts, err := p.readWhole(puts[i], need)
		if errors.Is(err, errUnreadable) {
			return whole(deface.ReasonPixelsUnreadable), nil
		}
		if err != nil {
			return imagePlan{}, err
		}
		sets[n], syntaxes[n] = ds, ts
	}
	cut, scouts, mixed := apartScouts(images, sets)
	if mixed {
		return whole(deface.ReasonNotAVolume), nil
	}
	if len(cut) == 0 {
		return imagePlan{scouts: scouts}, nil
	}
	stack := make([]int, len(cut))
	for k, n := range cut {
		stack[k], sets[k], syntaxes[k] = images[n], sets[n], syntaxes[n]
	}
	sets, syntaxes = sets[:len(cut)], syntaxes[:len(cut)]
	plan, changed, err := p.removeFace(ctx, sets)
	if err != nil {
		return imagePlan{}, fault.Wrap(fault.Unavailable, err, "a series could not be defaced now")
	}
	out := imagePlan{stack: stack, scouts: scouts, outcome: plan.Outcome, reason: plan.Reason, measures: plan.Measures}
	if plan.Outcome != deface.Defaced {
		return out, nil
	}
	held, unwritable, err := p.writeDefaced(ctx, r, puts, stack, changed, syntaxes)
	if err != nil {
		return imagePlan{}, err
	}
	if unwritable {
		out.outcome, out.reason = deface.Refused, deface.Reason(tenant.DefaceCauseUnwritable)
		return out, nil
	}
	out.held = held
	return out, nil
}

// removeFace has the engine decide on sets and, when it defaces them, apply its
// plan; a plan that cannot be applied is refused as pixels_unreadable.
//
// So is a series that makes the engine panic. Its pixels and its geometry are
// whatever was sent, and a panic left alone would end the server, and again at
// each start, as the step is taken up again. Nothing of such a series was
// judged, so it is refused for a reason that applies: held where defacing is
// required, and archived with the reason recorded where it is on. The engine
// raises a panic of its own goroutines here too (deface.WorkerPanic); one in a
// goroutine an image decoder starts itself is not reached. The log has the
// stack and not the value, which may quote what the file holds.
func (p *Pipeline) removeFace(ctx context.Context, sets []*dataset.Dataset) (plan *deface.Plan, changed []*dataset.Dataset, err error) {
	refused := &deface.Plan{Outcome: deface.Refused, Reason: deface.ReasonPixelsUnreadable}
	defer func() {
		if v := recover(); v != nil {
			stack := debug.Stack()
			if worker, ok := v.(*deface.WorkerPanic); ok {
				stack = worker.Stack
			}
			p.log.Error("receive: defacing panicked; its series is refused as pixels_unreadable", "stack", string(stack))
			plan, changed, err = refused, nil, nil
		}
	}()
	decide := deface.Decide
	if p.seams.decideFace != nil {
		decide = p.seams.decideFace
	}
	plan, err = decide(ctx, sets, deface.Options{Template: p.seams.defaceTemplate})
	if err != nil || plan.Outcome != deface.Defaced {
		return plan, nil, err
	}
	if changed, err = deface.Apply(sets, plan); err != nil {
		refused.Measures = plan.Measures
		return refused, nil, nil
	}
	return plan, changed, nil
}

// errUnreadable is a file of a series that does not read as a whole DICOM
// file within its bound.
var errUnreadable = errors.New("receive: a file to deface cannot be read whole")

// defaceMemoryOf is the memory defacing the images of puts takes: each
// file's bytes, read whole, and four times its decoded pixels (the decoded
// frames the engine assembles, a copy of an edited data set and the frame
// go-dicom fills), and defaceSlack. Each header is read for its pixels'
// size before any file is read whole, so a series that cannot fit is
// turned down before its memory is taken.
func (p *Pipeline) defaceMemoryOf(puts []written, images []int) (int64, error) {
	need := int64(defaceSlack)
	for _, i := range images {
		decoded, err := p.decodedOf(puts[i])
		if err != nil {
			return 0, err
		}
		need += puts[i].size + 4*decoded
	}
	return need, nil
}

// decodedOf returns the bytes of a file's pixels decoded, read from its
// header; 0 for a header that names none or cannot be read, which the read
// whole then turns down.
func (p *Pipeline) decodedOf(wr written) (int64, error) {
	in, err := p.openPut(wr)
	if err != nil {
		return 0, err
	}
	defer func() { _ = in.Close() }()
	h, err := header.ReadWithin(in, wr.size, 0)
	if err != nil {
		return 0, nil
	}
	values, err := h.Values()
	if err != nil {
		return 0, nil
	}
	info, err := values.GetPixelDataInfo()
	if err != nil {
		return 0, nil
	}
	return int64(max(info.NumberOfFrames, 1)) * int64(info.BytesPerFrame), nil
}

// readWhole reads the file to put whole, every value in memory, within
// bound bytes, and returns its data set and transfer syntax. A file that
// does not read is errUnreadable; one that changed since it was made ready
// is an error.
func (p *Pipeline) readWhole(wr written, bound int64) (*dataset.Dataset, string, error) {
	in, err := p.openPut(wr)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = in.Close() }()
	if err := sameBytes(in, wr); err != nil {
		return nil, "", err
	}
	c, err := header.Whole(in, wr.size, bound)
	if err != nil {
		var tooLarge *header.TooLargeError
		var notDICOM *header.NotDICOMError
		if errors.As(err, &tooLarge) || errors.As(err, &notDICOM) {
			return nil, "", errUnreadable
		}
		return nil, "", fault.Wrap(fault.Unavailable, err, "a file to deface cannot be read now")
	}
	ds := c.Dataset()
	return ds, ds.TransferSyntaxUID(), nil
}

// sameBytes checks that in holds the bytes wr was made ready with.
func sameBytes(in io.ReaderAt, wr written) error {
	sum, n, err := sumAt(in, wr.size+1)
	if err != nil {
		return err
	}
	if n != wr.size || sum != wr.sum {
		return fault.New(fault.Internal, "a file to deface no longer has the checksum it was made ready with; nothing of it is archived")
	}
	return nil
}

// writeDefaced writes each image of a defaced series again, beside its
// received file: a file the profile de-identified carries the method in its
// record of de-identification (engine.RecordDefacing) and is checked again
// as the first copy was (recheck), since its record changed. It returns the files the check holds, by index in puts,
// and whether a data set could not be written, which turns the series down
// whole: a series is defaced whole or not at all.
func (p *Pipeline) writeDefaced(ctx context.Context, r tenant.Reception, puts []written, images []int, changed []*dataset.Dataset,
	syntaxes []string) (map[int]tenant.QuarantinedFile, bool, error) {
	method := deface.Method()
	type made struct {
		size int64
		sum  tenant.SHA256
	}
	out := make([]made, len(images))
	for n, i := range images {
		wr := puts[i]
		ds := changed[n]
		// The defacing joins the record of de-identification only in a file
		// the profile wrote that record in (PS3.15 E.1.1): De-identification
		// Method and its code sequence (CID 7050) tell a reader the file was
		// de-identified, which a file archived with its identifiers was not.
		// Such a file's defacing is kept by its series' record alone.
		var written *engine.Written
		if wr.recheck != nil {
			w := wr.recheck.written
			written = &w
			if err := engine.RecordDefacing(ds, method, written); err != nil {
				return nil, true, nil
			}
		}
		ts := ds.TransferSyntaxUID()
		if ts == "" {
			ts = syntaxes[n]
		}
		d, err := p.area.Derive(wr.f.Incoming, func(w io.WriteSeeker) error {
			return writeDataset(w, ds, ts, nil, true)
		})
		var we errWrite
		if errors.As(err, &we) {
			return nil, true, nil
		}
		if err != nil {
			return nil, false, err
		}
		// The copy is the file put from here on, whatever the check below
		// finds: the caller's list removes it.
		puts[i].made, puts[i].size, puts[i].sum = true, d.Size, tenant.SHA256(d.SHA256)
		if written != nil {
			rc := *puts[i].recheck
			rc.written = *written
			puts[i].recheck = &rc
		}
		out[n] = made{size: d.Size, sum: tenant.SHA256(d.SHA256)}
	}
	held := map[int]tenant.QuarantinedFile{}
	for n, i := range images {
		wr := puts[i]
		if wr.recheck == nil {
			continue
		}
		q, err := p.recheckDefaced(ctx, r, wr, out[n].size, out[n].sum)
		if err != nil {
			return nil, false, err
		}
		if q != nil {
			held[i] = *q
		}
	}
	return held, false, nil
}

// recheckDefaced runs the check after on a defaced copy of a file the
// profile de-identified, with the needles and record the first check had:
// the copy's record now names the defacing too. A copy the check refuses is
// held for what it found.
func (p *Pipeline) recheckDefaced(ctx context.Context, r tenant.Reception, wr written, size int64, sum tenant.SHA256) (*tenant.QuarantinedFile, error) {
	if p.cfg.Check == nil {
		return nil, errNoCheck
	}
	out, n, err := p.area.OpenDerived(wr.f.Incoming)
	if err != nil {
		return nil, err
	}
	defer func() { _ = out.Close() }()
	if n != size {
		return nil, fault.New(fault.Internal, "a defaced file changed after it was written")
	}
	rc := wr.recheck
	bound := max(rc.bound, size+checkHeadroom)
	_, err = p.cfg.Check(bound).CheckWritten(ctx, out, size, rc.needles, rc.written, rc.charset)
	if reason, details, held := checkHold(err); held {
		q := p.holdRecord(r, wr.f, reason, details)
		return &q, nil
	} else if err != nil {
		return nil, fault.Wrap(fault.Unavailable, err, "a defaced file could not be checked now")
	}
	if got, m, err := sumAt(out, size); err != nil {
		return nil, err
	} else if m != size || got != sum {
		return nil, fault.New(fault.Internal, "a defaced file changed while it was checked; it is not archived")
	}
	return nil, nil
}

// holdContours holds, into held by index in puts, each RT Structure Set of
// contours whose contours reference a series defaced in this step (run) or
// one the catalog holds defaced: its outline of the body draws the face
// the series no longer has (deface_failed, contours_reference_defaced). A
// file whose references cannot be checked is held too, as
// contours_unreadable: under required, contours of a defaced head are never
// archived for want of reading them. One that references a series neither this
// step archives nor the catalog holds, or whose images are still to come
// (imagesAwaited), is held awaiting it (awaiting_referenced_series, the series
// named in its details): whether that series will be defaced is
// not known yet, and the reception that brings it takes the contours in
// (gatherDefaceParts).
func (p *Pipeline) holdContours(ctx context.Context, r tenant.Reception, puts []written, contours []int, run *defaceRun,
	held map[int]tenant.QuarantinedFile) error {
	for _, i := range contours {
		refs, err := p.contourReferences(puts[i])
		if err != nil && !errors.Is(err, errUnreadable) {
			return err
		}
		// References past what one lookup reads, or none that names a
		// series, cannot be checked: under required the contours are held
		// as contours_unreadable, as those whose references cannot be read
		// are (PS3.3 C.8.8: a file is never trusted to be well formed),
		// unless one series they name was defaced in this step, which
		// holds them for that.
		unreadable := err != nil || len(refs) > maxContourRefs
		hold := false
		var ask []string
		for _, ref := range refs {
			if run.defaced[ref.series] {
				hold = true
			}
			if validUID(ref.series) && !slices.Contains(ask, ref.series) {
				ask = append(ask, ref.series)
			}
		}
		unreadable = unreadable || len(ask) == 0
		if unreadable && !hold {
			held[i] = p.holdRecord(r, puts[i].f, tenant.QuarantineDefaceFailed, map[string]string{"cause": tenant.DefaceCauseContoursUnreadable})
			continue
		}
		var got map[string]tenant.SeriesDefacing
		if !hold {
			if got, err = p.store.SeriesDefacings(ctx, ask); err != nil {
				return err
			}
			for _, d := range got {
				// A series partly defaced (a part released undefaced, or
				// defaced into one archived with its face) still holds
				// defaced instances whose face the contours draw.
				hold = hold || d.Defaced || d.Reason == tenant.DefaceCausePartly || d.VoxelsChanged > 0
			}
		}
		if hold {
			held[i] = p.holdRecord(r, puts[i].f, tenant.QuarantineDefaceFailed, map[string]string{"cause": tenant.DefaceCauseContours})
			continue
		}
		missing, err := p.notArchived(ctx, r, refs, run, got)
		if err != nil {
			return err
		}
		if missing != "" {
			held[i] = p.holdRecord(r, puts[i].f, tenant.QuarantineDefaceFailed, map[string]string{
				"cause": tenant.DefaceCauseAwaitingReferenced, "series_instance_uid": missing})
		}
	}
	return nil
}

// maxContourRefs bounds the series references of one RT Structure Set
// that are looked up: one read of the series' defacing records
// (tenant.MaxDefacingBatch) and one of the catalog's series
// (tenant.MaxSeriesLookup). A set naming more is held, not read in part.
const maxContourRefs = min(tenant.MaxDefacingBatch, tenant.MaxSeriesLookup)

// notArchived returns the first series refs names, by a valid UID, that
// this step does not archive (run.archived) and the catalog does not hold, or
// holds without the images that are to come (imagesAwaited, by records, those
// the catalog keeps of their defacing), or "" when every one is archived. The
// catalog finds a series by its Series Instance UID across the whole tenant, whatever study is asked
// (tenant.Pipeline.CatalogLabels), so one lookup answers for every study a
// set may name; r's study is the one given. At most maxContourRefs
// references are given (holdContours).
func (p *Pipeline) notArchived(ctx context.Context, r tenant.Reception, refs []contourRef, run *defaceRun,
	records map[string]tenant.SeriesDefacing) (string, error) {
	var ask []string
	for _, ref := range refs {
		if validUID(ref.series) && !run.archived[ref.series] && !slices.Contains(ask, ref.series) {
			ask = append(ask, ref.series)
		}
	}
	if len(ask) == 0 {
		return "", nil
	}
	got, err := p.store.CatalogLabels(ctx, r.StudyUID, ask)
	if err != nil {
		return "", err
	}
	for _, u := range ask {
		if _, ok := got.Series[u]; !ok {
			return u, nil
		}
	}
	held, err := p.heldForDefacing(ctx, r)
	if err != nil {
		return "", err
	}
	for _, u := range ask {
		_, recorded := records[u]
		if awaited, err := p.imagesAwaited(ctx, u, recorded, held); err != nil {
			return "", err
		} else if awaited {
			return u, nil
		}
	}
	return "", nil
}

// RT Structure Set's path to the series its contours are drawn on (PS3.3
// C.8.8.5): Referenced Frame of Reference Sequence, RT Referenced Study
// Sequence, RT Referenced Series Sequence, Series Instance UID.
var (
	tagReferencedFrameOfReference = tag.New(0x3006, 0x0010)
	tagRTReferencedStudy          = tag.New(0x3006, 0x0012)
	tagRTReferencedSeries         = tag.New(0x3006, 0x0014)
)

// contourRef is a series an RT Structure Set's contours are drawn on.
type contourRef struct {
	series string
}

// contourReferences returns the series an RT Structure Set's contours
// reference (PS3.3 C.8.8.5), as the file to put holds them: the archive's
// own UIDs, after de-identification remapped them.
func (p *Pipeline) contourReferences(wr written) ([]contourRef, error) {
	in, err := p.openPut(wr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = in.Close() }()
	if err := sameBytes(in, wr); err != nil {
		return nil, err
	}
	h, err := header.ReadWithin(in, wr.size, 0)
	if err != nil {
		return nil, errUnreadable
	}
	ds, err := h.Values()
	if err != nil {
		return nil, errUnreadable
	}
	var refs []contourRef
	for _, frame := range items(ds, tagReferencedFrameOfReference) {
		for _, study := range items(frame, tagRTReferencedStudy) {
			for _, series := range items(study, tagRTReferencedSeries) {
				refs = append(refs, contourRef{series: dsUID(series, dsSeriesUID)})
			}
		}
	}
	return refs, nil
}

// items returns the data sets of the sequence at t in ds; none when ds holds
// no such sequence.
func items(ds *dataset.Dataset, t tag.Tag) []*dataset.Dataset {
	seq, err := ds.GetSequence(t)
	if err != nil || seq == nil {
		return nil
	}
	var out []*dataset.Dataset
	for _, it := range seq.Items() {
		if item, ok := it.(*dataset.Dataset); ok {
			out = append(out, item)
		}
	}
	return out
}
