// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/sr"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ReasonJoinRefused is the phrase a source tells the sender of a file a
// receiver that joins results to archived studies refused
// (tenant.QuarantineJoinRefused). One phrase for every cause: a sender is
// never told which UIDs the archive holds, or how.
const ReasonJoinRefused = "the file names no archived study this receiver joins it to"

// maxJoinSeries bounds the series of a joined study whose metadata a
// reception reads for the study's Frame of Reference UIDs and its archived
// Patient and General Study values: one line of each, so a study of many
// series costs that many short reads, never a walk of every instance.
const maxJoinSeries = 64

// The Frame of Reference UID (PS3.3 C.7.4.1).
var tagFrameOfReference = tag.New(0x0020, 0x0052)

// studyModuleTags are the attributes of the General Study module (PS3.3
// C.7.2.1) a joined file takes from its archived study, beside every
// attribute of group 0010 (the Patient and Patient Study modules, C.7.1.1
// and C.7.2.2). The Study Instance UID is kept by the join itself.
var studyModuleTags = map[tag.Tag]bool{
	tag.New(0x0008, 0x0020): true, // Study Date
	tag.New(0x0008, 0x0030): true, // Study Time
	tag.New(0x0008, 0x0050): true, // Accession Number
	tag.New(0x0008, 0x0051): true, // Issuer of Accession Number Sequence
	tag.New(0x0008, 0x0090): true, // Referring Physician's Name
	tag.New(0x0008, 0x0096): true, // Referring Physician Identification Sequence
	tag.New(0x0008, 0x009C): true, // Consulting Physician's Name
	tag.New(0x0008, 0x009D): true, // Consulting Physician Identification Sequence
	tag.New(0x0008, 0x1030): true, // Study Description
	tag.New(0x0008, 0x1032): true, // Procedure Code Sequence
	tag.New(0x0008, 0x1048): true, // Physician(s) of Record
	tag.New(0x0008, 0x1049): true, // Physician(s) of Record Identification Sequence
	tag.New(0x0008, 0x1060): true, // Name of Physician(s) Reading Study
	tag.New(0x0008, 0x1062): true, // Physician(s) Reading Study Identification Sequence
	tag.New(0x0008, 0x1110): true, // Referenced Study Sequence
	tag.New(0x0020, 0x0010): true, // Study ID
	tag.New(0x0032, 0x1033): true, // Requesting Service
	tag.New(0x0032, 0x1034): true, // Requesting Service Code Sequence
	tag.New(0x0032, 0x1066): true, // Reason for Visit
	tag.New(0x0032, 0x1067): true, // Reason for Visit Code Sequence
	tag.New(0x0040, 0x1012): true, // Reason For Performed Procedure Code Sequence
}

// studyModule reports whether t is an attribute a joined file takes from its
// archived study (studyModuleTags, group 0010).
func studyModule(t tag.Tag) bool { return t.Group() == 0x0010 || studyModuleTags[t] }

// landingJoin decides, from a file's placing UIDs as received, whether a
// receiver that joins results to archived studies files it in the archived
// study its Study Instance UID names (tenant.JoinArchived over the two),
// and whether that study keeps the patient identity a joined file is keyed
// by (no_identity otherwise), so the sender is answered the refusal now
// rather than told Received of a file then held. The whole file's UIDs are
// looked up again when it is de-identified (joinFacts); landing needs only
// the ones its rows are placed by. A failure to read either is a
// joinUnavailable error: the sender is answered a temporary failure, never
// Received of a file whose study was not judged.
func (p *Pipeline) landingJoin(ctx context.Context, studyUID, inst string) (tenant.Join, error) {
	found, err := p.store.ArchivedUIDs(ctx, []string{studyUID, inst})
	if err != nil {
		return tenant.Join{}, &joinUnavailable{err: err}
	}
	j := tenant.JoinArchived(studyUID, inst, found)
	if j.Cause != "" {
		return j, nil
	}
	_, state, err := p.studySeal(ctx, studyUID, tenant.StudyIdentityNamed)
	if err != nil {
		return tenant.Join{}, &joinUnavailable{err: err}
	}
	if state != sealOpened {
		return tenant.Join{Cause: tenant.JoinRefusedNoIdentity}, nil
	}
	return j, nil
}

// joinUnavailable is a failure to read what a file's join is decided by at
// landing: the tenant's database, or a sealed identity that could not be
// opened for now. The file is let go and its sender answered a temporary
// failure (PS3.4 B.2.3 A700H, PS3.18 10.5.3 503), so it sends the file again
// once the archive can judge it.
type joinUnavailable struct{ err error }

// Error says what failed.
func (e *joinUnavailable) Error() string {
	return "a result's archived study cannot be looked up: " + e.err.Error()
}

// Unwrap returns the failure.
func (e *joinUnavailable) Unwrap() error { return e.err }

// rejectionTitled reports whether a file of SOP Class class is a Key Object
// Selection document whose title (the Concept Name Code Sequence (0040,A043)
// of its root, PS3.3 C.17.3) is a rejection of CID 7010 or its withdrawal (PS3.16 CID
// 7010, IHE RAD IOCM), or one whose title cannot be read from the header:
// its value read as the library reads a note's (dataset.CodeValueOf), from
// the Code Value, else the Long Code Value, else the URN Code Value (PS3.3
// 8.8, Table 8.8-1a), and none of them readable counted a rejection. A
// receiver that joins results never joins it: a note names the instances it
// acts on, and one filed with the archive's own UIDs kept would name
// archived instances under a rejection title as no note of this receiver
// otherwise does. It takes the path it would with the join off, every UID
// remapped.
func rejectionTitled(class string, h *header.Header) bool {
	if class != sr.KeyObjectSelectionSOPClassUID {
		return false
	}
	value := ""
	for _, t := range []naming.Tag{tagCodeValue, tagLongCodeValue, tagURNCodeValue} {
		v, _, err := h.Item([]naming.Tag{tagConceptName, t})
		if err != nil {
			return true
		}
		if v != "" {
			value = v
			break
		}
	}
	if value == "" {
		return true
	}
	scheme, _, err := h.Item([]naming.Tag{tagConceptName, tagCodingScheme})
	if err != nil {
		return true
	}
	code := &sr.Code{Value: value, SchemeDesignator: scheme}
	return sr.IsRejection(code) || sr.IsRejectionWithdrawal(code)
}

// The attributes a document's title is read from (PS3.3 8.8, C.17.3).
var (
	tagConceptName   = naming.NewTag(0x0040, 0xA043)
	tagCodeValue     = naming.NewTag(0x0008, 0x0100)
	tagLongCodeValue = naming.NewTag(0x0008, 0x0119)
	tagURNCodeValue  = naming.NewTag(0x0008, 0x0120)
	tagCodingScheme  = naming.NewTag(0x0008, 0x0102)
)

// joinedRow reports whether a received file's rows were placed joined to
// its archived study (check): they hold its Study Instance UID as received,
// which a file filed as a new study never does (its rows hold the keyed
// remapping). A file so placed at a receiver that no longer joins is held as
// uid_not_remapped by the comparison after the profile.
func joinedRow(f tenant.ReceivedFile, h *header.Header) bool {
	studyUID, _ := h.UID(header.StudyUID)
	return f.Deidentified && studyUID != "" && f.StudyUID == studyUID
}

// keptOf returns the UIDs a file kept as the archive gave them, for the
// catalog's count (tenant.ConfirmedInstance.KeptUIDs): none for a file the
// profile did not write.
func keptOf(wr written) int {
	if wr.profile.IsZero() {
		return 0
	}
	return wr.kept
}

// joined is what a joined file is de-identified with: the UIDs it keeps,
// the archived study's own values of the Patient and General Study modules,
// and the patient identity its study was named by.
type joined struct {
	// kept are the UIDs kept as they are (engine.Reception.Archived).
	kept map[string]bool
	// study is an archived instance's data set, read from its series'
	// metadata, whose module values the file takes.
	study *dataset.Dataset
	// identity is the study's patient identity, sealed when it was first
	// archived (tenant.StudyIdentities).
	identity naming.PatientIdentity
}

// joinFacts returns what a joined file f, already placed in its archived
// study, is de-identified with, or the join_refused cause it is held with:
// every UID it holds is looked up (too_many_uids past the bound) and judged
// by the port's rule again (the study may have changed since landing); a
// Frame of Reference UID is kept only when an instance of the study holds it;
// the study must keep its patient identity and an archived data set to give
// the file (no_identity otherwise). A file the rule now refuses was placed
// joined, so it is held, never filed under remapped rows its UIDs disagree
// with.
func (p *Pipeline) joinFacts(ctx context.Context, f tenant.ReceivedFile, h *header.Header, ds *dataset.Dataset) (joined, string, error) {
	uids, ok := engine.UIDValues(ds, tenant.MaxArchivedLookup)
	if !ok {
		return joined{}, tenant.JoinRefusedTooManyUIDs, nil
	}
	found, err := p.store.ArchivedUIDs(ctx, uids)
	if err != nil {
		return joined{}, "", err
	}
	studyUID, _ := h.UID(header.StudyUID)
	inst, _ := h.UID(header.SOPInstanceUID)
	j := tenant.JoinArchived(studyUID, inst, found)
	if j.Cause != "" {
		return joined{}, j.Cause, nil
	}
	frames, study, err := p.studyArchived(ctx, f.ReceptionID, f.StudyUID)
	if err != nil {
		return joined{}, "", err
	}
	if study == nil {
		return joined{}, tenant.JoinRefusedNoIdentity, nil
	}
	for _, u := range uids {
		if frames[u] {
			j.Kept[u] = true
		}
	}
	id, state, err := p.studySeal(ctx, f.StudyUID, tenant.StudyIdentityNamed)
	if err != nil {
		return joined{}, "", err
	}
	if state != sealOpened {
		return joined{}, tenant.JoinRefusedNoIdentity, nil
	}
	return joined{kept: j.Kept, study: study, identity: id}, "", nil
}

// studyArchived returns the Frame of Reference UIDs the instances of the
// archived study of studyUID hold, and the data set of one of them, read from
// the first line of each series' metadata file (at most maxJoinSeries); a
// nil data set when none could be read. The catalog keeps neither: the
// metadata is where the archive keeps each instance's de-identified header.
// Every image of a series shares one frame of reference (PS3.3 C.7.4.1), so
// a series' first instance names the series'.
//
// Each file is vouched for before anything of it is used (joinRead). The
// series whose values a file takes is read and vouched for on every call;
// the frame of reference of every other series is vouched for once per
// reception and series manifest (joinSeen), so a result of many instances
// hashes each other series' metadata file once, not once a file. One series
// the archive does not vouch for gives no data set at all: the file is held
// (no_identity), never joined from an edit made on the storage.
func (p *Pipeline) studyArchived(ctx context.Context, receptionID, studyUID string) (map[string]bool, *dataset.Dataset, error) {
	cat, err := p.store.CatalogLabels(ctx, studyUID, nil)
	if err != nil || cat.Study == nil {
		return nil, nil, err
	}
	page, err := p.store.ListSeries(ctx, tenant.SeriesFilter{PatientLabel: cat.Study.PatientLabel, StudyLabel: cat.Study.StudyLabel,
		Order: tenant.OrderLabel}, master.Page{Limit: maxJoinSeries})
	if err != nil {
		return nil, nil, err
	}
	frames := map[string]bool{}
	var first *dataset.Dataset
	for _, s := range page.Items {
		var frame string
		if first == nil && !s.AsReceived {
			ds, err := p.joinRead(ctx, studyUID, s)
			if errors.Is(err, errMetadataUnvouched) {
				return nil, nil, nil
			}
			if err != nil {
				return nil, nil, err
			}
			if ds != nil {
				first, frame = ds, dsUID(ds, tagFrameOfReference)
				p.joinSeen.keep(receptionID, s, frame)
			}
		} else {
			var seen bool
			if frame, seen = p.joinSeen.frame(receptionID, s); !seen {
				ds, err := p.joinRead(ctx, studyUID, s)
				if errors.Is(err, errMetadataUnvouched) {
					return nil, nil, nil
				}
				if err != nil {
					return nil, nil, err
				}
				if ds != nil {
					frame = dsUID(ds, tagFrameOfReference)
				}
				p.joinSeen.keep(receptionID, s, frame)
			}
		}
		if frame != "" {
			frames[frame] = true
		}
	}
	return frames, first, nil
}

// errMetadataUnvouched is a joined study's metadata file that neither the
// catalog's digest of it nor the series' sealed manifest vouches for
// (record.VouchMetadata), whose manifest is missing, is not the one the
// catalog records or cannot be decoded, or whose first line names another
// study or series than the catalog's.
var errMetadataUnvouched = errors.New("a joined study's metadata file is not the one the archive wrote")

// joinRead returns the data set of the first instance of the archived
// series s of the study of studyUID, from its metadata file; nil when the
// file keeps none for it (a data set too long for a line, a file in an older
// form). Under the series' lock, the lock the archive step holds while it
// replaces the file and its manifest (lockSeries), so a series archived
// again meanwhile is read whole, the whole file is hashed as it is read and
// checked as the archive step checks a file it merges (joinVouched). A file
// that check refuses, or whose first line names a Study Instance UID or a
// Series Instance UID the catalog does not hold for s, is
// errMetadataUnvouched: its values would be written into a result and taken
// as the archive's own. The lock is taken alone: the stage that joins holds
// no series lock (the archive step takes its own after it), so no order of
// two locks exists to deadlock on.
func (p *Pipeline) joinRead(ctx context.Context, studyUID string, s tenant.CatalogSeries) (*dataset.Dataset, error) {
	path := label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
	key, err := layout.MetadataKey(path)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "a joined study's metadata key cannot be made")
	}
	manifestKey, err := layout.ManifestKey(path)
	if err != nil {
		return nil, fault.Wrap(fault.Internal, err, "a joined study's manifest key cannot be made")
	}
	store, err := p.cfg.OpenStorage(ctx, s.Storage)
	if err != nil {
		return nil, err
	}
	unlock := p.lockSeries(s.Storage, manifestKey)
	defer unlock()
	rc, err := store.Read(ctx, key, 0, -1)
	if fault.KindOf(err) == fault.NotFound {
		return nil, nil
	}
	if err != nil {
		return nil, storageError(err, "a joined study's metadata cannot be read")
	}
	defer func() { _ = rc.Close() }()
	sum := sha256.New()
	in, _, err := sidecar.NewReader(io.TeeReader(rc, sum)).Next()
	if errors.Is(err, io.EOF) || errors.Is(err, sidecar.ErrFormat) || errors.Is(err, sidecar.ErrOrder) {
		return nil, nil
	}
	if err != nil {
		return nil, storageError(err, "a joined study's metadata cannot be read")
	}
	if _, err := io.Copy(sum, rc); err != nil {
		return nil, storageError(err, "a joined study's metadata cannot be read")
	}
	var got tenant.SHA256
	sum.Sum(got[:0])
	row, err := p.joinVouched(ctx, store, path, manifestKey, got)
	if err != nil {
		return nil, err
	}
	text := in.KeptDataset()
	if len(text) == 0 {
		return nil, nil
	}
	ds := dataset.NewDataset()
	if err := ds.FromDICOMJSONString(string(text)); err != nil {
		return nil, nil
	}
	if dsUID(ds, dsStudyUID) != studyUID || dsUID(ds, dsSeriesUID) != row.SeriesUID {
		return nil, errMetadataUnvouched
	}
	return ds, nil
}

// joinVouched returns the catalog's row of the series at path when got, the
// digest of its metadata file, is one the archive vouches for: the archive
// step's own check (vouchMetadata, which takes a manifest only when its
// files are the series'), given the manifest at manifestKey only when its
// bytes are the ones the catalog records (CatalogSeries.ManifestSHA256).
// Otherwise a sealed pair the series itself held before (an older
// metadata file with the manifest sealed beside it, written back) would
// verify, and a result would take the study's values as they were. It
// returns errMetadataUnvouched when the file is not vouched for, the
// manifest is missing, is not the catalog's or cannot be decoded, or the
// series is gone; and another error, to be tried again, when the storage,
// the catalog or the keys cannot be reached now.
//
// A manifest that is not the catalog's is held for, not tried again, though
// it is not always an edit. The caller holds the series' lock, so the
// archive step of this process is never between its writes; but a
// correction's edit or replace writes the pair under that lock and commits
// the catalog's digests after releasing it, and an archive step that
// crashed between its manifest and its commit leaves the new pair until
// its reception is tried again, which commits it. A result that arrives in
// either window is held (no_identity) and joins when sent again after the
// pair and the catalog agree; a retry here could wait on a leftover that
// only a correction or a reception's own retry cures.
//
// A pipeline given no keys checks the catalog's digest of the metadata
// alone, and a series whose row keeps none (record.NoMetadata) then takes
// any file; the server always gives the pipeline the installation's keys,
// so there the sealed manifest decides.
func (p *Pipeline) joinVouched(ctx context.Context, store blob.Store, path label.Path, manifestKey string, got tenant.SHA256) (tenant.CatalogSeries, error) {
	// A listed series carries no digest of its metadata file: the series'
	// own row does, read once.
	row, err := p.store.CatalogSeries(ctx, path)
	if fault.KindOf(err) == fault.NotFound {
		return row, errMetadataUnvouched
	}
	if err != nil {
		return row, err
	}
	err = p.vouchMetadata(ctx, manifestKey, seriesCatalog{series: row, hasSeries: true}, got, func() (manifest.Manifest, error) {
		return catalogsManifest(ctx, store, manifestKey, row.ManifestSHA256)
	})
	if errors.Is(err, record.ErrMetadataUnvouched) {
		return row, errMetadataUnvouched
	}
	return row, err
}

// catalogsManifest reads the manifest at manifestKey on store, read whole
// up to manifest.MaxBytes, and decodes it when its bytes hash to want, the
// catalog's digest of it; errMetadataUnvouched when it is missing, another,
// or not a manifest.
func catalogsManifest(ctx context.Context, store blob.Store, manifestKey string, want tenant.SHA256) (manifest.Manifest, error) {
	rc, err := store.Read(ctx, manifestKey, 0, -1)
	if fault.KindOf(err) == fault.NotFound {
		return manifest.Manifest{}, errMetadataUnvouched
	}
	if err != nil {
		return manifest.Manifest{}, storageError(err, "a joined study's manifest cannot be read")
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(io.LimitReader(rc, int64(manifest.MaxBytes)+1))
	if err != nil {
		return manifest.Manifest{}, storageError(err, "a joined study's manifest cannot be read")
	}
	if tenant.SHA256(sha256.Sum256(b)) != want {
		return manifest.Manifest{}, errMetadataUnvouched
	}
	m, err := manifest.Decode(bytes.NewReader(b))
	if err != nil {
		return manifest.Manifest{}, errMetadataUnvouched
	}
	return m, nil
}

// takeStudyModules gives a joined file's data set ds, de-identified, the
// archived study's own Patient and General Study values (studyModule): each
// such attribute of ds is removed, and each of the study's is put in its
// place, so a value the application added (a name, an identifier) is gone
// whatever the profile did with it, and the file names its patient and study
// exactly as the archive does. PS3.18 10.5.2 lets an origin server coerce
// attributes of a stored instance; PS3.4 B.4.1.3 does for C-STORE. The
// Original Attributes Sequence is not written: PS3.15 E.1.1 removes it, the
// values it would hold are what the profile removed, and the method record
// says the file was de-identified. It returns the text of every value put,
// which needles must not be: they are the archive's own, never an original.
func takeStudyModules(ds, study *dataset.Dataset) map[string]bool {
	for _, t := range ds.Tags() {
		if studyModule(t) {
			ds.Remove(t)
		}
	}
	put := map[string]bool{}
	wide := false
	for _, t := range study.Tags() {
		if !studyModule(t) {
			continue
		}
		elem, ok := study.Get(t)
		if !ok {
			continue
		}
		wide = valueTexts(elem, put) || wide
		_ = ds.Add(elem)
	}
	if wide {
		// The archive's text is UTF-8, as every value the library decoded.
		_ = ds.SetTextValue(tag.New(0x0008, 0x0005), dataelem.CS, "ISO_IR 192")
	}
	return put
}

// valueTexts adds the text of elem's values, and those inside its items, to
// out, and reports whether any is not ASCII.
func valueTexts(elem *dataelem.DataElement, out map[string]bool) bool {
	wide := false
	if seq, ok := elem.GetValue().(*sequence.Sequence); ok {
		for _, it := range seq.Items() {
			item, ok := it.(*dataset.Dataset)
			if !ok {
				continue
			}
			for _, t := range item.Tags() {
				if e, ok := item.Get(t); ok {
					wide = valueTexts(e, out) || wide
				}
			}
		}
		return wide
	}
	b, ok := elem.Bytes()
	if !ok {
		return false
	}
	v := strings.Trim(string(b), " \x00")
	if v == "" {
		return false
	}
	out[v] = true
	for _, part := range strings.Split(v, `\`) {
		out[strings.Trim(part, " ")] = true
	}
	return !isASCIIText(v) && utf8.ValidString(v)
}

// isASCIIText reports whether s is ASCII.
func isASCIIText(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// withoutValues returns needles without those whose value is one of put:
// the archive's own values a joined file took (takeStudyModules), which the
// check after must not hold the file for. The profile's text lists are kept.
func withoutValues(needles engine.Needles, put map[string]bool) engine.Needles {
	out := needles[:0:0]
	for _, n := range needles {
		if n.Kind != engine.NeedleList && put[n.Value] {
			continue
		}
		out = append(out, n)
	}
	return out
}
