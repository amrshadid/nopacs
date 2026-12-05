// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/frames"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// seriesResult is what archiving one series decided.
type seriesResult struct {
	// kept counts the instances this reception holds in the series after
	// the run: confirmed now or before.
	kept int
	// dupFiles and dupBytes count the files ignored as the same file the
	// tenant holds.
	dupFiles, dupBytes int64
	// claimed says another reception in flight claims some instances.
	claimed bool
}

// written is one file put on the storage.
type written struct {
	f   tenant.ReceivedFile
	key string
	// size and sum are the size and SHA-256 of the bytes put: the file as
	// received, or its de-identified copy when made.
	size int64
	sum  tenant.SHA256
	// made says the bytes put are the de-identified copy beside the
	// received file in the incoming area (incoming.Area.Derive), which
	// profile made; false, the file as received.
	made    bool
	profile tenant.ProfileRef
	// base is the tenant's base profile the file was de-identified over, zero
	// when it had none (profile.Reception).
	base tenant.ProfileRef
	// pixelRiskAccepted says the image was at risk of burned-in text and a
	// pixel rule of profile accepted it as it is; the catalog and the
	// metadata record it so no sender sends it unless marked
	// (tenant.SendRefusal).
	pixelRiskAccepted bool
	// unnamed and unnamedOver are what the profile's run recorded of the
	// elements no rule named (sidecar.Instance.Unnamed): non-nil, possibly
	// empty, for a file profile de-identified; nil for one archived as it is.
	unnamed     []sidecar.UnnamedElement
	unnamedOver int
	// identity is the patient identity the engine de-identified the file
	// by, proven to be its study's patient's (studyIdentity); empty for a
	// file archived as it is.
	identity naming.PatientIdentity
	// device is the device the file named as received, read before the
	// profile ran, which its series keeps sealed (keepSeriesDevice); nil
	// for a file archived as it is, or one whose header named none.
	device *engine.Device
}

// archiveSeries archives the files of one series into its series. A file is
// written to the storage and read back before its catalog row is committed:
// the catalog never says an instance is held before its bytes on the storage
// were found to be the bytes received.
//
// Order of effects, each safe to repeat or to stop after:
//
//  1. Claim the files' instances (ClaimInstances, under the fence, in
//     batches). The answers decide each file, as the port documents: claimed
//     now or before, written; archived before, already done; the same file,
//     a duplicate; a different file or the UID elsewhere, held; claimed by
//     another reception, left for a later run. A claim run again answers
//     ClaimedBefore or ArchivedBefore and changes nothing. A file claimed
//     before that a held record of this reception keeps (a read-back
//     mismatch of an earlier run) is not written again: it stays held.
//     A different file of an instance another reception holds, not marked
//     damaged, is first compared by its content with the object archived
//     (sameAsHeld): the same instance under another File Meta Information,
//     or in another lossless transfer syntax, is a duplicate; one the
//     de-identification or the check after refuses is held for that
//     reason; any other is held as a different file.
//  2. Hold the files the claims decided to hold, under the unit's fence. A
//     record's id is made from the reception and the file, so a run again
//     writes nothing new.
//  3. Under the series' lock (below), read the catalog's series and study at
//     the path. When they are another Series Instance UID's series or another study's
//     study, every file to be written is held as a label conflict and
//     nothing is put: the other series' objects, sidecar and manifest stay
//     as they are. Otherwise put each file to be written to its layout key, up to archiveParallel
//     at once, every put ended before step 4 starts. A key already holding
//     an object (a run again) is replaced whole by the port's rule, with the
//     same bytes, so the object is what it was.
//  4. Read each one back from the storage, up to archiveParallel at once, as
//     a stream through SHA-256 and
//     compare with the checksum it was received with. A mismatch, or an
//     object that is not there, holds the file with the read-back reason; it
//     keeps its incoming copy and goes no further. Its instance stays claimed
//     by this reception, unconfirmed, until the reception ends, when the
//     store releases every claim the reception did not confirm (by the
//     finish, quarantine or fail step). The object written under its key is
//     one no catalog row explains; it is not deleted (nothing is deleted
//     from a storage without a recorded reason and a checksum proving the
//     copy that replaces it), and a later correct file of the same instance,
//     by a retry or a release, is put to the same key and replaces it whole.
//  5. Put the series' metadata sidecar, then its manifest, with the files that
//     read back equal, each replaced whole by the port. The manifest is made
//     from the catalog's list of the series (SeriesInstances: every instance
//     confirmed, by any reception) with this reception's files added; the
//     sidecar, which holds headers the catalog does not, from what the
//     storage holds for a series the catalog holds, every entry under a UID
//     this reception claims, or that the manifest does not list, taken out,
//     and with a scan header made from the catalog's scan and study as
//     the commit leaves them. Before either is put, a series the catalog
//     holds that a repair holds (tenant.Repairs.SeriesRepairHeld) fails the
//     step, which is tried again, so its manifest is never replaced for a
//     commit the hold would refuse.
//  6. Commit the series' catalog rows with the instances that read back equal
//     (CommitSeries, under the fence, at most MaxSeriesCommit per call).
//
// A crash after 3, 4 or 5 and before 6 leaves objects on the storage that the
// catalog does not list: the data objects of instances this reception still
// claims (nobody else can write those keys, since nobody else holds the
// claim), and a manifest and sidecar that list them. The next run of this
// step, which the unit's lease guarantees, puts and reads back the same
// objects again and commits. If the reception fails instead, its claims are
// released and the objects stay unlisted until the retry of the reception
// writes them again.
//
// The sidecar and manifest are made and replaced, and the series committed,
// under a lock held by this process per storage and series, so a reception
// writing a series sees the commit of another of this process that wrote it
// before, and the two never lose each other's entries. Two processes on one
// tenant (a database with several writers) are not serialized here: the
// catalog then holds every instance, a manifest can miss one confirmed by
// the other process meanwhile, the verify step finds it (seriesListed), and
// the series' next manifest, made from the catalog, lists it.
//
// study is the Study Instance UID's study as the archive step read it before its
// first series, nil when the catalog had none.
func (p *Pipeline) archiveSeries(ctx context.Context, w tenant.Work, r tenant.Reception, store blob.Store, path label.Path, g seriesUID, kept map[string]bool,
	study *tenant.StudyLabels) (seriesResult, error) {
	var res seriesResult
	fence := w.Fence()
	var toWrite []tenant.ReceivedFile
	var holds []tenant.QuarantinedFile
	// differ are the files claimed as a different file of an instance
	// another reception holds, with the held checksum of each.
	var differ []tenant.ReceivedFile
	var differHeld []tenant.SHA256
	for start := 0; start < len(g.files); start += tenant.MaxClaimBatch {
		part := g.files[start:min(start+tenant.MaxClaimBatch, len(g.files))]
		claims := make([]tenant.InstanceClaim, len(part))
		for i, f := range part {
			claims[i] = tenant.InstanceClaim{SOPInstanceUID: f.SOPInstanceUID, StudyUID: f.StudyUID, SeriesUID: f.SeriesUID, SHA256: f.SHA256}
		}
		p.at("archive.before-claim")
		answers, err := p.store.ClaimInstances(ctx, r.ID, claims, p.now(), &fence)
		if err != nil {
			return res, err
		}
		p.at("archive.after-claim")
		if len(answers) != len(part) {
			return res, fault.New(fault.Internal, "a claim answered another number of files than it was given")
		}
		marks, err := p.repairs(ctx, part, answers)
		if err != nil {
			return res, err
		}
		for i, d := range answers {
			f := part[i]
			switch d.Kind {
			case tenant.ClaimedNow, tenant.ClaimedBefore:
				if !kept[f.Incoming] {
					toWrite = append(toWrite, f)
				}
			case tenant.ArchivedBefore:
				res.kept++
			case tenant.SameFile:
				if finding, ok := marks[f.SOPInstanceUID]; ok {
					held, err := p.repairHeld(ctx, r, f, finding)
					if err != nil {
						return res, err
					}
					if !held {
						// The same file as an instance a scrub marked
						// damaged: held, not ignored, so a person can
						// repair the instance with it.
						holds = append(holds, p.holdRecord(r, f, tenant.QuarantineRepairsDamaged, map[string]string{"finding": finding}))
						continue
					}
					// Another reception holds these bytes for the repair
					// already: one copy is enough, so this one is a
					// duplicate of it and its bytes go.
				}
				res.dupFiles++
				res.dupBytes += f.Size
			case tenant.DifferentFile:
				if _, damaged := marks[f.SOPInstanceUID]; d.HeldBy != r.ID && !damaged {
					// Another checksum may still be the same instance
					// (sameAsHeld): compared once the claims are made.
					differ = append(differ, f)
					differHeld = append(differHeld, d.HeldSHA256)
					continue
				}
				q := p.holdRecord(r, f, tenant.QuarantineDifferentFile, nil)
				q.KeptSHA256 = d.HeldSHA256
				holds = append(holds, q)
			case tenant.UIDElsewhere:
				details := map[string]string{}
				if validUID(d.HeldStudyUID) && validUID(d.HeldSeriesUID) {
					details["study_instance_uid"], details["series_instance_uid"] = d.HeldStudyUID, d.HeldSeriesUID
				}
				holds = append(holds, p.holdRecord(r, f, tenant.QuarantineUIDElsewhere, details))
			case tenant.Claimed:
				res.claimed = true
			default:
				return res, fault.New(fault.Internal, "a claim gave an answer this version does not know: "+d.Kind.String())
			}
		}
	}
	same, refused, err := p.sameAsHeld(ctx, r, store, path, differ)
	if err != nil {
		return res, err
	}
	// A file the de-identification or the check after refuses is held for
	// that reason, never as a different file.
	holds = append(holds, refused...)
	refusedFiles := make(map[string]bool, len(refused))
	for _, q := range refused {
		refusedFiles[q.Incoming] = true
	}
	for i, f := range differ {
		if refusedFiles[f.Incoming] {
			continue
		}
		if same[f.Incoming] {
			res.dupFiles++
			res.dupBytes += f.Size
			continue
		}
		q := p.holdRecord(r, f, tenant.QuarantineDifferentFile, nil)
		q.KeptSHA256 = differHeld[i]
		holds = append(holds, q)
	}
	if err := p.hold(ctx, w, holds); err != nil {
		return res, err
	}
	if len(toWrite) == 0 {
		return res, nil
	}
	manifestKey, err := layout.ManifestKey(path)
	if err != nil {
		return res, fault.Wrap(fault.Internal, err, "the series' labels make no key")
	}
	metadataKey, err := layout.MetadataKey(path)
	if err != nil {
		return res, fault.Wrap(fault.Internal, err, "the series' labels make no key")
	}
	puts := make([]written, len(toWrite))
	for i, f := range toWrite {
		key, err := layout.InstanceKey(path, f.SOPInstanceUID)
		if err != nil {
			return res, fault.Wrap(fault.Internal, err, "an instance makes no key")
		}
		puts[i] = written{f: f, key: key}
	}
	// Every UID this reception claims and writes: its entries already on
	// the storage are not the catalog's (no committed instance has a UID
	// while a claim on it stands), whether its file reads back or not, and
	// whether or not it is held before it is put.
	ours := make(map[string]bool, len(puts))
	for _, wr := range puts {
		ours[wr.f.SOPInstanceUID] = true
	}
	// Each file is made ready to put before the series is locked: as it was
	// received, or de-identified and checked (prepare); one that cannot be
	// is held now, and goes no further.
	puts, unready, err := p.prepare(ctx, r, path, puts)
	if err != nil {
		return res, err
	}
	defer p.dropMade(puts)
	if err := p.hold(ctx, w, unready); err != nil {
		return res, err
	}
	if len(puts) == 0 {
		return res, nil
	}
	unlock := p.lockSeries(r.Storage, manifestKey)
	defer unlock()

	// What the catalog holds at the path, read under the lock so no
	// reception of this process commits the series meanwhile. Labels that are
	// another Study Instance UID's study or another Series Instance UID's series (a naming rule that
	// gives two series one label) hold the files before any put, so the
	// other series' objects, sidecar and manifest are never touched.
	cat, err := p.catalogAt(ctx, path, g.uid, study)
	if err != nil {
		return res, err
	}
	if details := cat.clash(r.StudyUID, g.uid); details != nil {
		return res, p.holdWritten(ctx, w, r, puts, tenant.QuarantineLabelConflict, details)
	}
	// Labels or UIDs a correction not ended holds (a delete in its grace, a
	// relabel's old tree) are not the catalog's to give: a put there would
	// replace the manifest and sidecar the correction still owns, so the
	// files are held before any put, naming the correction.
	if h, err := p.store.HeldByCorrection(ctx, path, r.StudyUID, g.uid); err != nil || h.Correction != "" {
		if err != nil {
			return res, err
		}
		return res, p.holdWritten(ctx, w, r, puts, tenant.QuarantineLabelConflict, map[string]string{"label": h.Level,
			"fault": tenant.FaultHeldByCorrection, "correction": h.Correction})
	}

	// Each instance has a key of its own, so its put waits on no other's;
	// one after another, a series of hundreds of slices took that many
	// storage round trips in a row (two syncs each on a directory, a
	// request each on S3). Every put still ends before any read-back.
	if err := parallel(ctx, len(puts), func(ctx context.Context, i int) error {
		return p.putIncoming(ctx, store, puts[i])
	}); err != nil {
		return res, err
	}

	sums := make([]tenant.SHA256, len(puts))
	errs := make([]error, len(puts))
	if err := parallel(ctx, len(puts), func(ctx context.Context, i int) error {
		p.at("archive.before-readback")
		sums[i], errs[i] = readSum(ctx, store, puts[i].key)
		if errs[i] != nil && fault.KindOf(errs[i]) != fault.NotFound {
			return errs[i]
		}
		return nil
	}); err != nil {
		return res, err
	}
	good := puts[:0:0]
	var mismatched []tenant.QuarantinedFile
	for i, wr := range puts {
		sum, err := sums[i], errs[i]
		switch {
		case fault.KindOf(err) == fault.NotFound:
			mismatched = append(mismatched, p.holdRecord(r, wr.f, tenant.QuarantineReadBackMismatch, map[string]string{"storage": r.Storage}))
		case err != nil:
			return res, err
		case sum != wr.sum:
			mismatched = append(mismatched, p.holdRecord(r, wr.f, tenant.QuarantineReadBackMismatch,
				map[string]string{"storage": r.Storage, "read_sha256": hex.EncodeToString(sum[:])}))
			p.log.Warn("an archived file read back with another checksum; it is held, not committed, and its incoming copy kept",
				"reception", r.ID, "storage", r.Storage)
		default:
			good = append(good, wr)
		}
	}
	p.at("archive.after-readback")
	if err := p.hold(ctx, w, mismatched); err != nil {
		return res, err
	}
	puts = good
	if len(puts) == 0 {
		return res, nil
	}
	files := make([]manifest.File, len(puts))
	for i, wr := range puts {
		files[i] = manifest.File{Key: wr.key, Length: wr.size, Size: wr.size, SHA256: wr.sum.String(), SOPInstanceUID: wr.f.SOPInstanceUID}
	}
	merged, err := p.seriesManifest(ctx, g.uid, files)
	if err != nil {
		return res, fault.Wrap(fault.KindOf(err), err, "the series' manifest cannot be made")
	}
	inManifest := make(map[string]bool, len(merged.Files))
	for _, mf := range merged.Files {
		inManifest[mf.SOPInstanceUID] = true
	}
	// One reading of the clock for the sidecar's times and for every row the
	// commits below make, so a line's held_at and the series' created and
	// updated times are the catalog's own.
	at := p.now()
	// A repair holding the series refuses its commit; were the sidecar and
	// manifest put first, the catalog would keep naming the old manifest's
	// digest while the object is the new one (or the repair put the old one
	// back over it). So a hold is looked for before either is written, and
	// the step is tried again once the repair ends; the commit still checks,
	// for a repair recorded between here and there.
	if cat.hasSeries {
		held, err := p.store.SeriesRepairHeld(ctx, g.uid, at)
		if err != nil {
			return res, err
		}
		if held {
			return res, tenant.SeriesRepairingError()
		}
	}
	p.at("archive.before-sidecar")
	var values tenant.SeriesValues
	var searched search.Row
	drop := func(u string) bool { return !inManifest[u] || ours[u] }
	ids := cat.ids()
	var sidecarSum tenant.SHA256
	vouch := p.metadataVouch(ctx, store, manifestKey, cat, &sidecarSum)
	sidecarSum, err = p.putSidecar(ctx, store, metadataKey, cat, g.uid, r, at, puts, drop, ids, &values, &searched, vouch)
	if errors.Is(err, record.ErrMetadataUnvouched) {
		p.log.Warn("a series' metadata file on the storage is not the one the archive wrote; the reception's files are held, and the file is left as it is",
			"reception", r.ID, "storage", r.Storage, "patient", path.Patient, "study", path.Study, "series", path.Series)
		return res, p.holdWritten(ctx, w, r, puts, tenant.QuarantineStorageRefused, map[string]string{"storage": r.Storage, "fault": tenant.FaultWrongAnswer})
	}
	if err != nil {
		return res, err
	}
	// The manifest is sealed with the digest of the metadata file just
	// written, so it is made only now (record.SealManifest), and made again
	// whenever the metadata file is.
	putManifest := func(metadata tenant.SHA256) (tenant.SHA256, error) {
		encoded, err := p.encodeManifest(ctx, merged, metadata)
		if err != nil {
			return tenant.SHA256{}, fault.Wrap(fault.Internal, err, "the series' manifest cannot be written")
		}
		p.at("archive.before-manifest")
		if _, err := store.Put(ctx, manifestKey, bytes.NewReader(encoded)); err != nil {
			return tenant.SHA256{}, storageError(err, "the series' manifest cannot be written")
		}
		p.at("archive.after-manifest")
		return tenant.SHA256(sha256.Sum256(encoded)), nil
	}
	manifestSum, err := putManifest(sidecarSum)
	if err != nil {
		return res, err
	}

	moved, sealed, deviceKept := 0, false, false
	for start := 0; start < len(puts); start += tenant.MaxSeriesCommit {
		part := puts[start:min(start+tenant.MaxSeriesCommit, len(puts))]
		c := tenant.SeriesCommit{
			ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: g.uid,
			PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series, IDs: ids,
			Storage: r.Storage, ManifestSHA256: manifestSum, SidecarSHA256: sidecarSum, Values: values, Search: searched, At: at, Fence: &fence,
		}
		for _, wr := range part {
			c.Instances = append(c.Instances, tenant.ConfirmedInstance{
				SOPInstanceUID: wr.f.SOPInstanceUID, Key: wr.key, Length: wr.size, Size: wr.size, ArchivedSHA256: wr.sum,
				Profile: wr.profile, PixelRiskAccepted: wr.pixelRiskAccepted && !wr.profile.IsZero(),
			})
		}
		p.at("archive.before-commit")
		_, err := p.store.CommitSeries(ctx, c)
		if errors.Is(err, tenant.ErrCatalogIDsMoved) && start == 0 && moved < maxIDRetries {
			// Another reception of this process or another made the series'
			// patient or study after the catalog was read, with ids of its
			// own. The catalog is read again under the same lock, and the
			// metadata written again with the ids it holds, before the commit
			// is tried again: no metadata file names an id the catalog lacks.
			moved++
			if cat, err = p.catalogAt(ctx, path, g.uid, study); err != nil {
				return res, err
			}
			if details := cat.clash(r.StudyUID, g.uid); details != nil {
				return res, p.holdWritten(ctx, w, r, puts, tenant.QuarantineLabelConflict, details)
			}
			ids = cat.ids()
			if sidecarSum, err = p.putSidecar(ctx, store, metadataKey, cat, g.uid, r, at, puts, drop, ids, &values, &searched, vouch); err != nil {
				return res, err
			}
			if manifestSum, err = putManifest(sidecarSum); err != nil {
				return res, err
			}
			start -= tenant.MaxSeriesCommit
			continue
		}
		var lc *tenant.LabelConflict
		switch {
		case errors.As(err, &lc):
			details := map[string]string{"label": lc.Label, "fault": lc.Fault}
			if lc.Correction != "" {
				details["correction"] = lc.Correction
			}
			return res, p.holdWritten(ctx, w, r, puts[start:], tenant.QuarantineLabelConflict, details)
		case errors.Is(err, tenant.ErrSeriesElsewhere):
			return res, p.holdWritten(ctx, w, r, puts[start:], tenant.QuarantineUIDElsewhere, nil)
		case err != nil:
			return res, err
		}
		p.wake()
		var bytes int64
		for _, wr := range part {
			bytes += wr.size
		}
		p.meter.archived(p.cfg.Clock.Now(), int64(len(part)), bytes)
		p.at("archive.after-commit")
		res.kept += len(part)
		if !sealed {
			// The study's identity is sealed once its files are committed,
			// never before: a study whose files were all held keeps none.
			for _, wr := range part {
				if wr.identity.PatientID != "" {
					p.keepStudySeal(ctx, r.StudyUID, wr.identity)
					sealed = true
					break
				}
			}
		}
		if !deviceKept {
			// So is the series' device, for a pixel re-run to match a
			// template by after the profile removed it from the files.
			for _, wr := range part {
				if wr.device != nil {
					p.keepSeriesDevice(ctx, g.uid, *wr.device)
					deviceKept = true
					break
				}
			}
		}
	}
	return res, nil
}

// holdWritten holds files whose commit the catalog refused, or would refuse
// for their labels. Objects already put on the storage stay, unlisted by
// the catalog; nothing is deleted from a storage without a recorded reason,
// and the files keep their incoming copies for a person to decide.
func (p *Pipeline) holdWritten(ctx context.Context, w tenant.Work, r tenant.Reception, puts []written, reason tenant.QuarantineReason, details map[string]string) error {
	records := make([]tenant.QuarantinedFile, len(puts))
	for i, wr := range puts {
		records[i] = p.holdRecord(r, wr.f, reason, details)
	}
	return p.hold(ctx, w, records)
}

// putIncoming puts a file's bytes to its key: its incoming copy as
// received, or the de-identified copy made from it (written.made). It
// checks that what the storage counted is what was received, or what was
// de-identified and checked: a copy changed on the disk since is not
// archived.
func (p *Pipeline) putIncoming(ctx context.Context, store blob.Store, wr written) error {
	in, err := p.openPut(wr)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	// The bytes are compared with the row (the received file's checksum,
	// or the de-identified copy's) before any of them is written: wrong
	// bytes never reach the storage, and the handle compared is the one
	// put. A file recorded de-identified keeps a keyed checksum in its row;
	// its own was compared before it was de-identified (prepareOne), and
	// what is put is the copy, whose checksum is wr.sum.
	sum, n, err := sumAt(in, wr.size+1)
	if err != nil {
		return err
	}
	if n != wr.size || sum != wr.sum {
		return fault.New(fault.Internal, "an incoming copy no longer has the checksum it was received or checked with; nothing of it is archived")
	}
	p.at("archive.before-put")
	got, err := store.Put(ctx, wr.key, io.NewSectionReader(in, 0, wr.size))
	if err != nil {
		return storageError(err, "a file cannot be written to the storage")
	}
	p.at("archive.after-put")
	if got.Size != wr.size || tenant.SHA256(got.SHA256) != wr.sum {
		return fault.New(fault.Internal, "an incoming copy no longer has the checksum it was received or checked with; it is not archived")
	}
	return nil
}

// openPut opens the bytes a file puts: its incoming copy, or the
// de-identified copy made from it.
func (p *Pipeline) openPut(wr written) (*os.File, error) {
	if wr.made {
		f, _, err := p.area.OpenDerived(wr.f.Incoming)
		return f, err
	}
	f, _, err := p.area.Open(wr.f.Incoming)
	return f, err
}

// readManifest reads a series' manifest from the storage, or an empty one
// when there is none. One that cannot be decoded is an error: it is not
// replaced by a manifest that would drop what it lists.
func readManifest(ctx context.Context, store blob.Store, key string) (manifest.Manifest, error) {
	rc, err := store.Read(ctx, key, 0, -1)
	if fault.KindOf(err) == fault.NotFound {
		return manifest.Manifest{}, nil
	}
	if err != nil {
		return manifest.Manifest{}, storageError(err, "the series' manifest cannot be read")
	}
	defer func() { _ = rc.Close() }()
	m, err := manifest.Decode(rc)
	if err != nil {
		return manifest.Manifest{}, fault.Wrap(fault.Internal, err, "the series' manifest on the storage cannot be read; it is left as it is")
	}
	return m, nil
}

// lockSeries takes the lock held while a series' metadata sidecar and manifest
// on a storage are made and replaced, by the archive step and by the pass
// that gives old sidecars their frame tables (frames.Run), and returns its
// release.
func (p *Pipeline) lockSeries(storage, manifestKey string) func() {
	if p.cfg.SeriesLocks != nil {
		return p.cfg.SeriesLocks.Lock(storage, manifestKey)
	}
	return p.seriesLocks.lock(storage + "\x00" + manifestKey)
}

// LockSeries takes the same lock for another writer of a series' manifest and
// sidecar in this process (a correction's purge or replace, which rewrites
// them in place), and returns its release: the two never lose each other's
// entries.
func (p *Pipeline) LockSeries(storage, manifestKey string) func() {
	return p.lockSeries(storage, manifestKey)
}

// putSidecar writes the series' metadata sidecar: the sidecar the storage
// holds, merged with this reception's instances, streamed to the storage as
// it is made, each instance's header and frame table read from its
// incoming copy only when its line is written. It returns the SHA-256 of
// the bytes put, which the commit keeps with the manifest's, so a replica's
// copy and a read of the file are checked against it. It sets values to what the
// first of those headers says of the series and its study (seriesValues),
// which the commit gives the catalog, so no header is read twice; that
// first line is made before the sidecar's header is written, which holds
// the values the catalog will keep.
//
// The header and the lines kept come from what the catalog holds (c): for
// a series the catalog does not hold, a sidecar on the storage is one an
// attempt that never committed wrote, and nothing of it is kept, since
// every line it holds is one the manifest does not list.
func (p *Pipeline) putSidecar(ctx context.Context, store blob.Store, key string, c seriesCatalog, seriesUID string, r tenant.Reception,
	at time.Time, puts []written, drop func(string) bool, ids tenant.CatalogIDs, values *tenant.SeriesValues, searched *search.Row,
	vouch func(tenant.SHA256) error) (tenant.SHA256, error) {
	var old io.Reader
	var oldSum hash.Hash
	if c.hasSeries {
		rc, err := store.Read(ctx, key, 0, -1)
		switch {
		case err == nil:
			// The file kept is read once, through its digest, and the put is
			// cut off unless the catalog or the manifest vouches for exactly
			// the bytes merged (record.VouchMetadata).
			oldSum = sha256.New()
			old = io.TeeReader(rc, oldSum)
			defer func() { _ = rc.Close() }()
		case fault.KindOf(err) != fault.NotFound:
			return tenant.SHA256{}, storageError(err, "the series' metadata cannot be read")
		}
	}
	meta := p.sidecarMetaFor(ctx, r, c, seriesUID, at, ids)
	if err := p.withNumbers(ctx, &meta, r, c, seriesUID); err != nil {
		return tenant.SHA256{}, err
	}
	first, h, err := p.sidecarLine(ctx, meta, puts[0])
	if err != nil {
		return tenant.SHA256{}, err
	}
	*values = seriesValues(h)
	*searched = p.searchRow(ctx, puts, h)
	meta.withValues(c, *values)
	i := 0
	added := func() (sidecar.Instance, bool, error) {
		if i == len(puts) {
			return sidecar.Instance{}, false, nil
		}
		wr := puts[i]
		i++
		if i == 1 {
			return first, true, nil
		}
		in, _, err := p.sidecarLine(ctx, meta, wr)
		if err != nil {
			return sidecar.Instance{}, false, err
		}
		return in, true, nil
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := sidecar.MergeSeries(pw, old, meta.series, added, drop)
		if err == nil && old != nil {
			if _, err = io.Copy(io.Discard, old); err == nil {
				var got tenant.SHA256
				oldSum.Sum(got[:0])
				err = vouch(got)
			}
		}
		_ = pw.CloseWithError(err)
		done <- err
	}()
	w, perr := store.Put(ctx, key, pr)
	_ = pr.CloseWithError(errors.New("the storage stopped reading"))
	merr := <-done
	if merr != nil && !errors.Is(merr, io.ErrClosedPipe) {
		if fault.KindOf(merr) == fault.Internal {
			return tenant.SHA256{}, fault.Wrap(fault.Internal, merr, "the series' metadata cannot be made")
		}
		return tenant.SHA256{}, merr
	}
	if perr != nil {
		return tenant.SHA256{}, storageError(perr, "the series' metadata cannot be written")
	}
	return tenant.SHA256(w.SHA256), nil
}

// metadataVouch returns the check putSidecar makes of the series' metadata
// file it merges, of the series cat holds, before it replaces it: the file
// is the one the catalog keeps the digest of, or the manifest at
// manifestKey on store, read then, under the series' lock, is sealed beside
// it (record.VouchMetadata), or the file this step put itself (*wrote, once
// set: a commit tried again after the catalog's ids moved merges it). A
// pipeline given no keys checks the catalog's digest alone.
func (p *Pipeline) metadataVouch(ctx context.Context, store blob.Store, manifestKey string, cat seriesCatalog, wrote *tenant.SHA256) func(tenant.SHA256) error {
	return func(got tenant.SHA256) error {
		if !wrote.IsZero() && got == *wrote {
			return nil
		}
		var key []byte
		var m manifest.Manifest
		if p.cfg.TenantID != "" && p.cfg.Keys != nil {
			k, err := p.manifestKey.Manifest(ctx, p.store, p.cfg.Keys, p.cfg.TenantID)
			if err != nil {
				return err
			}
			if m, err = readManifest(ctx, store, manifestKey); err != nil {
				return err
			}
			key = k
		}
		return record.VouchMetadata(got, cat.series.SidecarSHA256, m, p.cfg.TenantID, key)
	}
}

// sidecarLine returns the sidecar line of the written file wr, read from
// the bytes it put, and the header read.
func (p *Pipeline) sidecarLine(ctx context.Context, meta sidecarMeta, wr written) (sidecar.Instance, *header.Header, error) {
	h, table, sums, err := p.readLine(ctx, wr)
	if err != nil {
		return sidecar.Instance{}, nil, err
	}
	in := p.lineOf(meta, wr)
	in.TransferSyntax = h.TransferSyntaxUID
	// A deflated data set's positions count inflated bytes (PS3.5 A.5), so
	// the sidecar's check would refuse them as outside the file and the series
	// could never be made; such a file has no place for its pixels.
	if h.HasPixelData && h.TransferSyntaxUID != header.TransferSyntaxDeflated {
		in.PixelData = &sidecar.PixelData{Offset: h.PixelData.Offset, Length: h.PixelData.Length}
		in.Frames, in.FrameSHA256 = table, sums
	}
	if js, err := h.DICOMJSON(); err == nil {
		in.Dataset = js
	}
	return in, h, nil
}

// readLine reads what a file's sidecar line holds from the bytes it put
// (its incoming copy, or the de-identified copy made from it): its header,
// its frame table (frames.Table) and each frame's checksum
// (frames.Checksums), from the same open file, whose bytes are those
// written to the storage, so the table's offsets are places in the
// archived file and the header is what the archive holds, never an
// original a profile changed. The frames' checksums are read in one pass
// with the file's own, which must be the one the bytes were put with: a
// copy that changed since is never given checksums that are not of the
// bytes archived. A header past the bound is read as its outline
// (ReadOutline), which gives the frame table and the catalog's values; its
// line then omits the data set (DICOMJSON refuses an outline), as the line
// of any header longer than sidecar.MaxDataset does.
func (p *Pipeline) readLine(ctx context.Context, wr written) (*header.Header, [][]sidecar.Range, []string, error) {
	f, err := p.openPut(wr)
	if err != nil {
		return nil, nil, nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, nil, fault.Wrap(fault.Unavailable, err, "a recorded file cannot be looked at")
	}
	size, sum := info.Size(), wr.sum
	h, err := header.ReadOutline(f, size, p.headerLimit(ctx))
	if err != nil {
		return nil, nil, nil, fault.Wrap(fault.Internal, err, "a recorded file's header cannot be read")
	}
	table, err := frames.Table(h, f)
	if err != nil {
		return nil, nil, nil, fault.Wrap(fault.Internal, err, "a recorded file's pixel data cannot be read")
	}
	if len(table) == 0 {
		// No frames to checksum: the header read is still of the bytes
		// put only when the file's checksum is theirs.
		whole, n, err := sumAt(f, size)
		if err != nil {
			return nil, nil, nil, err
		}
		if n != wr.size || whole != sum {
			return nil, nil, nil, fault.New(fault.Internal, "a recorded file changed after it was put; its header is not written as the archive's")
		}
		return h, table, nil, nil
	}
	sums, whole, err := frames.Checksums(io.NewSectionReader(f, 0, size), table)
	if err != nil {
		return nil, nil, nil, fault.Wrap(fault.Internal, err, "a recorded file's frames cannot be read")
	}
	if whole != sum {
		return nil, nil, nil, fault.New(fault.Internal, "a recorded file changed after it was received; its frames are not checksummed")
	}
	return h, table, sums, nil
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

// maxIDRetries bounds how many times one series' commit reads the catalog
// again after another commit made its patient or study first: each time
// another reception won a race that is rare, and the rows it made stay.
const maxIDRetries = 3

// storageError keeps a storage's failure with its kind, and a message for
// the log and the unit's last error that says which write failed.
func storageError(err error, message string) error {
	k := fault.KindOf(err)
	if k == fault.Internal {
		k = fault.Unavailable
	}
	return fault.Wrap(k, err, message+": "+safe(err))
}

// seriesValues returns what a file's header says of its series and study, as
// the catalog keeps it (tenant.SeriesValuesOf of header.CatalogText): one
// absent or not of its kind is left empty.
func seriesValues(h *header.Header) tenant.SeriesValues {
	return tenant.SeriesValuesOf(h.CatalogText())
}
