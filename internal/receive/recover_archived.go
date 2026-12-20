// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/uid"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// archivedForm is what the archive holds of a file in the incoming area
// that no row keeps.
type archivedForm int

const (
	// formNone: nothing the file can be let go for.
	formNone archivedForm = iota
	// formHeld: its bytes, in the form its receiver archives in, the object
	// on the storage.
	formHeld
	// formUnshown: the catalog holds it in that form, and the storage does
	// not show the object.
	formUnshown
	// formOther: it, in the other form only.
	formOther
)

// archivedAs says in which form the archive holds the file's bytes: an
// instance of its SOP Instance UID with its received checksum, in whatever
// study and series a correction has put it since. A receiver that archives
// as received records both as they are; one that de-identifies, remapped
// and keyed. Only the form rcv, whose rules the file runs by, archives in
// now lets go of the file: a tenant may archive the same instance in both,
// each sent for its own purpose, and one is no copy of the other.
//
// An instance marked damaged does not count: the file can repair it, and
// the pipeline holds it for that. Last, the storage is asked for the object
// (objectLook), since a storage, too, may have been put back to an earlier
// time, and the file may be all there is.
func (p *Pipeline) archivedAs(ctx context.Context, f incoming.File, rcv tenant.Receiver, objects *objectLook) (archivedForm, error) {
	h, ok, err := p.outlineOf(ctx, f.Path)
	if err != nil || !ok {
		return formNone, err
	}
	inst, _ := h.UID(header.SOPInstanceUID)
	study, _ := h.UID(header.StudyUID)
	series, _ := h.UID(header.SeriesUID)
	if !uid.Valid(inst) || !uid.Valid(study) || !uid.Valid(series) {
		// Never recorded as received, so never archived.
		return formNone, nil
	}
	own := tenant.DuplicateQuery{SOPInstanceUID: inst, StudyUID: study, SeriesUID: series, SHA256: f.SHA256}
	asked := []tenant.DuplicateQuery{own}
	keys, err := p.deidKeys(ctx)
	switch {
	case err == nil:
		asked = append(asked, tenant.DuplicateQuery{SOPInstanceUID: remapPlacingUID(keys, inst), StudyUID: remapPlacingUID(keys, study),
			SeriesUID: remapPlacingUID(keys, series), SHA256: keyedSum(keys, f.SHA256)})
		if rcv.Deidentifies() {
			asked[0], asked[1] = asked[1], asked[0]
		}
	case !errors.Is(err, errNoKeys):
		return formNone, err
	case rcv.Deidentifies():
		// Nothing can be asked in the receiver's form, nor the file
		// checked: it waits for the keys (check).
		return formNone, nil
	}
	found, err := p.store.CheckDuplicates(ctx, asked)
	if err != nil {
		return formNone, err
	}
	holds := func(i int) bool {
		return i < len(found) && found[i].Kind != tenant.NotHeld && found[i].Kind != tenant.Claimed && found[i].HeldSHA256 == asked[i].SHA256
	}
	if !holds(0) {
		if !holds(1) {
			return formNone, nil
		}
		// Data a delete removed in the receiver's form is not kept for a
		// person because the other form was left: taken in again, it is
		// held as was_deleted with nothing of it kept.
		gone, err := p.store.DeletedMatches(ctx, tenant.DeletedProbe{StudyUID: asked[0].StudyUID,
			Series: []string{asked[0].SeriesUID}, Instances: []string{asked[0].SOPInstanceUID}})
		if err != nil {
			return formNone, err
		}
		if gone.Of(asked[0].SeriesUID, asked[0].SOPInstanceUID) != "" {
			return formNone, nil
		}
		return formOther, nil
	}
	damaged, err := p.store.DamagedInstances(ctx, []string{asked[0].SOPInstanceUID})
	if err != nil {
		return formNone, err
	}
	if _, marked := damaged[asked[0].SOPInstanceUID]; marked {
		return formNone, nil
	}
	shown, err := objects.shows(ctx, asked[0].SOPInstanceUID, found[0])
	if err != nil {
		return formNone, err
	}
	if !shown {
		return formUnshown, nil
	}
	return formHeld, nil
}

// objectLookLimit bounds one question to a storage at a start, so a storage
// that hangs delays the start once, not once a file.
const objectLookLimit = 30 * time.Second

// objectLook asks storages for the objects of archived instances during one
// start. A storage that does not answer is not asked again.
type objectLook struct {
	p      *Pipeline
	silent map[string]bool
}

// shows reports whether the storage has the object of the instance held,
// with the size the catalog says, by one Stat: its bytes are a scrub's to
// read. An instance the catalog does not give by its labels, an object that
// is missing or of another size, and a storage that does not answer show
// nothing. An error is the database's.
func (o *objectLook) shows(ctx context.Context, sopInstanceUID string, held tenant.Duplicate) (bool, error) {
	labels, err := o.p.store.CatalogLabels(ctx, held.HeldStudyUID, []string{held.HeldSeriesUID})
	if err != nil {
		return false, err
	}
	series, ok := labels.Series[held.HeldSeriesUID]
	if labels.Study == nil || !ok {
		return false, nil
	}
	in, err := o.p.store.HeldInstance(ctx, label.Path{Patient: labels.Study.PatientLabel, Study: labels.Study.StudyLabel, Series: series}, sopInstanceUID)
	if fault.KindOf(err) == fault.NotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	name := labels.Study.Storage
	if o.silent[name] {
		return false, nil
	}
	sctx, cancel := context.WithTimeout(ctx, objectLookLimit)
	defer cancel()
	store, err := o.p.cfg.OpenStorage(sctx, name)
	if err == nil {
		info, serr := store.Stat(sctx, in.Key)
		if serr == nil {
			if in.Offset != 0 || (in.Length != 0 && in.Length != in.Size) {
				// A part of an object that holds more than one instance.
				return info.Size >= in.Offset+in.Length, nil
			}
			return info.Size == in.Size, nil
		}
		err = serr
	}
	if fault.KindOf(err) != fault.NotFound {
		o.silent[name] = true
		o.p.log.Warn("a storage did not answer at the start; files whose objects it holds are kept in the incoming area", "storage", name, "reason", safe(err))
	}
	return false, nil
}
