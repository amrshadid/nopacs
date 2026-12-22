// SPDX-License-Identifier: Apache-2.0

package rebuild

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/manifest"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/receive/storedheader"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What a rebuild reads from one storage, and nothing else: its correction
// records, the list of its series under meta/, and each series' manifest and
// metadata.

// errUnreadableRecord is a correction record that cannot be read: the build
// stops rather than show what it may hide.
var errUnreadableRecord = errors.New("a correction record cannot be read")

// notARecord returns the refusal of an object under the correction records
// that is not one: a key that is not a record's (key empty), or a record
// at key whose bytes are not in the record's form. A storage that answered
// with such bytes answers them again, so it holds tenant.ErrRebuildRefused
// and the unit ends its job failed with the reason, rather than trying it
// again; what the object would hide cannot be known, so the build never
// goes on without it. The reason names the record by its operation id, a
// ULID of the archive's, never by anything read from its bytes.
func notARecord(key string, err error) error {
	why := "an object under the correction records is not a correction record; the rebuild cannot know what it hides"
	if id, perr := layout.ParseCorrectionKey(key); perr == nil {
		why = "the correction record " + id + " is not in its form; the rebuild cannot know what it hides"
	}
	return fault.Wrap(fault.Precondition, errors.Join(tenant.ErrRebuildRefused, errUnreadableRecord, err), why)
}

// hides is what a storage's correction records keep out of a rebuild:
// whole series, and instances of series, each series by its labels and its
// Series Instance UID together, as a record names it.
type hides struct {
	// series are the series hidden whole.
	seriesList map[string]bool
	// instances are the instances hidden in a series that stays.
	instances map[string]map[string]bool
	// unresolved counts the deletes applied with no row in the tenant's
	// database to confirm them.
	unresolved int64
	// unauthenticated counts the records in the form whose MAC is missing
	// or does not verify: each is applied not at all.
	unauthenticated int64
	// applied are the ids of the records applied, so a row read for the same
	// correction (addRows) is not applied twice.
	applied map[string]bool
}

// recordAuth is what a record is checked against: the tenant's id and the
// installation keys (record.DecodeCorrection); and what a manifest is: the
// tenant's id and its manifest key (record.VerifyManifest).
type recordAuth struct {
	tenantID string
	keys     record.Keyring
	// manifestKey reads the tenant's manifest key (tenantkey.Manifest),
	// which each series' manifest is verified with, once, at the first
	// manifest met.
	manifestKey func() ([]byte, error)
}

// hideKey names a series by its labels and its series.
func hideKey(p label.Path, seriesUID string) string {
	return p.Patient + "/" + p.Study + "/" + p.Series + "\x00" + seriesUID
}

// pathOf returns a record's series' labels.
func pathOf(s record.Series) label.Path {
	return label.Path{Patient: s.Patient, Study: s.Study, Series: s.Series}
}

// relabeled returns p with its label at level changed to to.
func relabeled(p label.Path, level, to string) label.Path {
	switch level {
	case record.LevelPatient:
		p.Patient = to
	case record.LevelStudy:
		p.Study = to
	default:
		p.Series = to
	}
	return p
}

// add applies one record. A delete hides what it names unless it was
// undone or abandoned; one still prepared is taken as committed, since no
// row says otherwise and a delete is fail-closed. A relabel hides the tree
// that is not the archive's: the old labels once it was published, the new
// ones before (its copy may be partial). A move hides as a relabel does,
// its new tree being the old one under the destination patient; undone, it
// hides that new tree too. A replace hides nothing: the manifest names the
// revision it read back before naming it.
//
// With no Config.Decide the record alone is read, and its state decides: the
// fail-closed side, a delete the record names applied whatever a row might
// say. The server's rebuilds and a restore's read the row (ByRow): add is
// handed the record with the row's state, so a delete undone or abandoned,
// or still prepared, hides nothing whatever its record says, or it is kept
// out. A delete applied is counted unresolved unless a row confirms it (add's
// confirmed): with no Decide no row is read, so every delete applied is
// counted.
func (h *hides) add(c record.Correction, confirmed bool) {
	if c.ID != "" {
		if h.applied == nil {
			h.applied = map[string]bool{}
		}
		h.applied[c.ID] = true
	}
	if c.Kind == record.KindDelete && c.State != record.StateUndone && c.State != record.StateAbandoned && !confirmed {
		h.unresolved++
	}
	h.hide(c)
}

// hide keeps out what c names, by the rules of add, counting nothing.
func (h *hides) hide(c record.Correction) {
	switch c.Kind {
	case record.KindDelete:
		if c.State == record.StateUndone || c.State == record.StateAbandoned {
			return
		}
		for _, s := range c.Series {
			k := hideKey(pathOf(s), s.SeriesUID)
			if c.Level != record.LevelInstance {
				h.seriesList[k] = true
				continue
			}
			if h.instances[k] == nil {
				h.instances[k] = map[string]bool{}
			}
			for _, u := range c.Instances {
				h.instances[k][u] = true
			}
		}
	case record.KindRelabel:
		for _, s := range c.Series {
			p := pathOf(s)
			if !c.State.Published() {
				p = relabeled(p, c.Relabel.Level, c.Relabel.To)
			}
			h.seriesList[hideKey(p, s.SeriesUID)] = true
		}
	case record.KindMove:
		// As a relabel: the old tree once it was published, the tree under
		// the destination before (its copy may be partial) and once it was
		// undone (its copies not yet swept). A merge's patient is left with
		// no series, so no row of it is made.
		for _, s := range c.Series {
			p := pathOf(s)
			if !c.State.Published() {
				p = tenant.MovedPath(p, c.Move.To)
			}
			h.seriesList[hideKey(p, s.SeriesUID)] = true
		}
	}
}

// decider answers how a record is applied (Config.Decide); nil applies it
// as it reads.
type decider func(c record.Correction) (record.Correction, bool, error)

// readHides reads every correction record of the storage, each applied as
// decide answers. A record that cannot be listed or read is an error the
// unit fails on. A record whose MAC is missing or does not verify was not
// written by this installation for this tenant, or was changed since:
// anyone who can write to a storage can put one there, and applying it
// would let them hide a live series for good, so it hides nothing and is
// counted, and the build goes on.
//
// hasRow, when set, answers whether the tenant's database holds a row for a
// correction id; a delete applied with a row is confirmed and not counted
// unresolved. Nil confirms nothing.
func readHides(ctx context.Context, st Storage, auth recordAuth, decide decider, hasRow func(id string) (bool, error)) (*hides, error) {
	h := &hides{seriesList: map[string]bool{}, instances: map[string]map[string]bool{}, applied: map[string]bool{}}
	token := ""
	for range maxListPages {
		page, err := st.List(ctx, blob.ListOptions{Prefix: layout.CorrectionsPrefix, Token: token})
		if err != nil {
			return nil, err
		}
		for _, key := range page.Keys {
			if _, err := layout.ParseCorrectionKey(key); err != nil {
				return nil, notARecord("", err)
			}
			c, err := readRecord(ctx, st, key, auth)
			if errors.Is(err, record.ErrUnauthenticated) {
				h.unauthenticated++
				continue
			}
			if err != nil {
				return nil, err
			}
			apply := true
			if decide != nil {
				if c, apply, err = decide(c); err != nil {
					return nil, err
				}
			}
			if apply {
				confirmed := false
				if hasRow != nil && c.Kind == record.KindDelete {
					if confirmed, err = hasRow(c.ID); err != nil {
						return nil, err
					}
				}
				h.add(c, confirmed)
			}
		}
		if token = page.Next; token == "" {
			return h, nil
		}
	}
	return nil, fault.New(fault.Unavailable, "the listing of the correction records did not end")
}

// readRecord reads, decodes and authenticates one correction record; a
// record that does not verify is an error wrapping
// record.ErrUnauthenticated.
func readRecord(ctx context.Context, st Storage, key string, auth recordAuth) (record.Correction, error) {
	rc, err := st.Read(ctx, key, 0, -1)
	if err != nil {
		return record.Correction{}, err
	}
	defer func() { _ = rc.Close() }()
	c, err := record.DecodeCorrection(rc, auth.tenantID, auth.keys)
	if errors.Is(err, record.ErrUnauthenticated) {
		return record.Correction{}, err
	}
	if errors.Is(err, record.ErrFormat) {
		// The storage answered and the bytes are not a record: no later
		// attempt reads them otherwise, so the job ends failed, naming the
		// record, rather than being tried again for as long as it runs.
		return record.Correction{}, notARecord(key, err)
	}
	if err != nil {
		return record.Correction{}, fault.Wrap(fault.Unavailable, errors.Join(errUnreadableRecord, err), "a correction record cannot be read")
	}
	return c, nil
}

// seriesKeys is one series as a listing of meta/ answers it: its labels and the
// first of its keys the listing gave, which orders it.
type seriesKeys struct {
	path label.Path
	key  string
}

// listSeries calls fn with each series of the storage whose first key is after
// after, in the listing's order: byte order of keys, in which a series' two
// files are next to each other, since they share its directory and no
// other key lies between them. The records under meta/ are not a series'
// and are passed over, as is a key of no series.
func listSeries(ctx context.Context, st Storage, after string, fn func(seriesKeys) error) error {
	token := ""
	var cur *seriesKeys
	flush := func() error {
		if cur == nil || cur.key <= after {
			return nil
		}
		return fn(*cur)
	}
	for range maxListPages {
		page, err := st.List(ctx, blob.ListOptions{Prefix: layout.MetaRoot, Token: token})
		if err != nil {
			return err
		}
		for _, key := range page.Keys {
			if strings.HasPrefix(key, layout.MetaRoot+".") {
				continue
			}
			k, err := layout.Parse(key)
			if err != nil || (k.Kind != layout.Manifest && k.Kind != layout.Metadata) {
				continue
			}
			if cur != nil && cur.path == k.Path {
				continue
			}
			if err := flush(); err != nil {
				return err
			}
			cur = &seriesKeys{path: k.Path, key: key}
		}
		if token = page.Next; token == "" {
			return flush()
		}
	}
	return fault.New(fault.Unavailable, "the listing of meta/ did not end")
}

// seriesRead is what a series' manifest and metadata say, or why the series is
// left out.
type seriesRead struct {
	// series is its rows; instances its instances, in order of SOP Instance
	// UID.
	series    tenant.RebuiltSeries
	instances []tenant.RebuiltInstance
	// unreadable, when set, says why the series cannot be cataloged; files
	// and bytes then count what its manifest listed, when it could be
	// read.
	unreadable string
	files      int64
	bytes      int64
	// noValues says the series' search values are in a file that gives no
	// header (storedheader.Unreadable), so its search row is the empty one.
	noValues bool
}

// readSeries reads the series at path on the storage named storage. Its
// manifest must carry the seal the archive commits every manifest with
// (record.SealManifest), for the tenant and under its manifest key of auth,
// beside the series' metadata file as the storage holds it, whose digest
// the seal covers: a manifest with none, or one that does not verify, was
// not written by an installation holding this tenant, for it, or it or its
// metadata file was changed since, and the series is left out, counted,
// rather than cataloged as the storage now says it is. Its search values are
// those of its first instance gone does not hide, read from that instance's
// file, within headerLimit bytes, when the metadata file omitted its data set
// for its length (longSearch).
func readSeries(ctx context.Context, st Storage, storage string, path label.Path, gone *hides, auth recordAuth, headerLimit int64) (seriesRead, error) {
	out := seriesRead{series: tenant.RebuiltSeries{Storage: storage, Path: path}}
	mk, err := layout.ManifestKey(path)
	if err != nil {
		return out, err
	}
	raw, err := readAll(ctx, st, mk, int64(manifest.MaxBytes))
	if fault.KindOf(err) == fault.NotFound {
		out.unreadable = "no manifest"
		return out, nil
	}
	if err != nil {
		return out, err
	}
	m, err := manifest.Decode(bytes.NewReader(raw))
	if err != nil {
		out.unreadable = "the manifest is not in its form"
		return out, nil
	}
	out.files = int64(len(m.Files))
	files := make(map[string]manifest.File, len(m.Files))
	for _, f := range m.Files {
		files[f.SOPInstanceUID] = f
		out.bytes += f.Length
	}
	key, err := auth.manifestKey()
	if err != nil {
		return out, err
	}
	notSealed := "the manifest is not sealed with the tenant's manifest key"
	if m.KeyVersion == 0 || m.MAC == "" {
		out.unreadable = notSealed
		return out, nil
	}
	sk, err := layout.MetadataKey(path)
	if err != nil {
		return out, err
	}
	// The seal covers the metadata file's digest too (record.SealManifest):
	// the file is read whole through its digest, and the series is taken
	// only once the manifest verifies beside it.
	verify := func(metadata tenant.SHA256) (bool, error) {
		err := record.VerifyManifest(m, auth.tenantID, key, metadata)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, record.ErrUnauthenticated) {
			return false, err
		}
		return false, nil
	}
	rc, err := st.Read(ctx, sk, 0, -1)
	if fault.KindOf(err) == fault.NotFound {
		ok, err := verify(tenant.SHA256{})
		switch {
		case err != nil:
			return out, err
		case !ok:
			out.unreadable = notSealed + " with no metadata file " + sk
		default:
			out.unreadable = "no metadata"
		}
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer func() { _ = rc.Close() }()
	digest := sha256.New()
	rd := sidecar.NewReader(io.TeeReader(rc, digest))
	var instances []tenant.RebuiltInstance
	var searched search.Row
	haveSearch := false
	var long *sidecar.Instance
	// The lines that omitted their data set for its length, with the place
	// of their instance in instances: read from their files once the
	// manifest that names them is verified.
	var omitted []omittedLine
	why := ""
	for why == "" {
		line, _, err := rd.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if errors.Is(err, sidecar.ErrFormat) {
			why = "the metadata is not in its form"
			break
		}
		if err != nil {
			return out, err
		}
		if rd.Version() != sidecar.Version || rd.Series() == nil {
			why = "the metadata is of a form older than version " + strconv.Itoa(sidecar.Version)
			break
		}
		in, bad := instanceOf(line, files)
		if bad != "" {
			why = bad
			break
		}
		if !haveSearch && !gone.instances[hideKey(path, rd.Series().SeriesUID)][line.SOPInstanceUID] {
			// The lines are in order of SOP Instance UID: the first that no
			// delete hides is the file the series' search values are read
			// from. A deleted file's line stays until its purge, and its
			// values are not the shown series'.
			haveSearch = true
			if line.DatasetOmitted {
				long = &line
			} else {
				searched = search.ExtractJSON(line.Dataset, line.SOPInstanceUID)
			}
		}
		if line.DatasetOmitted && !gone.instances[hideKey(path, rd.Series().SeriesUID)][line.SOPInstanceUID] {
			omitted = append(omitted, omittedLine{at: len(instances), line: line})
		}
		instances = append(instances, in)
	}
	// What the reader left unread is hashed too, so the digest is the
	// file's.
	if _, err := io.Copy(io.Discard, io.TeeReader(rc, digest)); err != nil {
		return out, err
	}
	var sum tenant.SHA256
	digest.Sum(sum[:0])
	ok, err := verify(sum)
	if err != nil {
		return out, err
	}
	if !ok {
		out.unreadable = notSealed + " beside its metadata file " + sk + ": the manifest or the metadata file was changed since"
		return out, nil
	}
	if why != "" {
		out.unreadable = why
		return out, nil
	}
	out.series.ManifestSHA256 = sha256.Sum256(raw)
	out.instances = instances
	if len(out.instances) != len(files) {
		out.unreadable = "the manifest and the metadata list other instances"
		return out, nil
	}
	if err := longInstances(ctx, st, instances, omitted, headerLimit); err != nil {
		return out, err
	}
	h := rd.Series()
	if long != nil && !gone.seriesList[hideKey(path, h.SeriesUID)] {
		// Read only now: the manifest, which names the file, is verified.
		if searched, out.noValues, err = longSearch(ctx, st, *long, headerLimit); err != nil {
			return out, err
		}
	}
	out.series.Search = searched
	out.series.StudyUID, out.series.SeriesUID = h.StudyUID, h.SeriesUID
	// The ids the catalog gave the series, its study and its patient, so a
	// platform's references hold across the rebuild; none in a header
	// written before they were kept, whose rows the shadow gives new ones.
	out.series.IDs = h.IDs.Tenant()
	out.series.StudyReceiver, out.series.Receiver = h.StudyReceiver, h.Receiver
	out.series.Route = h.Route.Tenant()
	out.series.Values = h.Values.Tenant()
	out.series.Visit, out.series.Run = h.Visit, h.Run.Tenant()
	out.series.Defacing = h.Defacing.Tenant()
	out.series.Created, out.series.Updated = h.Created, h.Updated
	return out, nil
}

// longSearch returns the search row of a series whose values are those of the
// instance of line, whose data set the line omitted for its length
// (sidecar.MaxDataset): it is read from the instance's file, as the archive
// step read it, so the row is the one the archive made. A file that gives no
// header (storedheader.Unreadable) gives a row with no value and true: the
// series is cataloged, and the rebuild goes on. The row still names the file
// as its source, so no later instance's values take its place.
func longSearch(ctx context.Context, st Storage, line sidecar.Instance, headerLimit int64) (search.Row, bool, error) {
	js, err := storedheader.Dataset(ctx, st, line.Key, line.Size, headerLimit)
	switch {
	case err == nil:
		return search.ExtractJSON(js, line.SOPInstanceUID), false, nil
	case storedheader.Unreadable(err):
		return search.ExtractJSON([]byte("{}"), line.SOPInstanceUID), true, nil
	}
	return search.Row{}, false, err
}

// omittedLine is a line of a series' metadata file that omitted its data
// set for its length, and where its instance is among the series' rebuilt
// instances.
type omittedLine struct {
	at   int
	line sidecar.Instance
}

// longInstances gives each instance whose line omitted its data set
// (sidecar.MaxDataset) the search row the archive made of it, read from its
// file within headerLimit bytes as longSearch reads a series': a row left
// with the catalog's columns only would make a search by the instance's
// attribute miss it after a rebuild. A file that gives no header
// (storedheader.Unreadable) keeps the catalog's columns only, and the
// rebuild goes on. The headers of one series are read within header.MaxHeader
// bytes together, each charged by the header bytes it gave (not by its file,
// whose pixels are never read); once that is spent the instances left keep
// the catalog's columns only.
func longInstances(ctx context.Context, st Storage, instances []tenant.RebuiltInstance, omitted []omittedLine, headerLimit int64) error {
	budget := headerBudget(headerLimit)
	for _, o := range omitted {
		if budget <= 0 {
			return nil
		}
		bound := budget
		if headerLimit > 0 {
			bound = min(headerLimit, budget)
		}
		js, err := storedheader.Dataset(ctx, st, o.line.Key, o.line.Size, bound)
		var tooLarge *header.TooLargeError
		switch {
		case err == nil:
			budget -= int64(len(js))
			instances[o.at].Search = search.ExtractInstanceJSON(js)
		case errors.As(err, &tooLarge):
			// What the bound allowed was spent on a header that did not fit.
			budget -= bound
		case !storedheader.Unreadable(err):
			return err
		}
	}
	return nil
}

// instanceOf returns the instance a metadata line and its manifest line
// say, or why they cannot be cataloged: no manifest line, or one that names
// another key, size or checksum.
func instanceOf(line sidecar.Instance, files map[string]manifest.File) (tenant.RebuiltInstance, string) {
	f, ok := files[line.SOPInstanceUID]
	if !ok || f.Key != line.Key || f.Length != line.Size || f.SHA256 != line.SHA256 {
		return tenant.RebuiltInstance{}, "the manifest and the metadata say other things of an instance"
	}
	archived, err := sha256Of(line.SHA256)
	if err != nil {
		return tenant.RebuiltInstance{}, "an instance's checksum is not one"
	}
	received := archived
	if line.ReceivedSHA256 != "" {
		if received, err = sha256Of(line.ReceivedSHA256); err != nil {
			return tenant.RebuiltInstance{}, "an instance's checksum is not one"
		}
	}
	in := tenant.RebuiltInstance{SOPInstanceUID: line.SOPInstanceUID, Key: line.Key, Offset: f.Offset, Length: f.Length, Size: line.Size,
		ReceivedSHA256: received, ArchivedSHA256: archived, Reception: line.Reception, HeldAt: line.HeldAt,
		// The instance's search row, from the data set its line keeps, as the
		// archive step read it: the catalog's columns only for a line that
		// omitted it.
		Search: search.ExtractInstanceJSON(line.Dataset)}
	if line.Profile != "" {
		name, version, _ := strings.Cut(line.Profile, "@")
		n, err := strconv.ParseInt(version, 10, 32)
		if err != nil {
			return tenant.RebuiltInstance{}, "an instance's profile version is not name@version"
		}
		in.Profile = tenant.ProfileRef{Name: name, Version: int32(n)}
		in.PixelRiskAccepted = line.PixelRiskAccepted
	}
	return in, ""
}

// sha256Of parses 64 lowercase hexadecimal digits.
func sha256Of(s string) (tenant.SHA256, error) {
	var out tenant.SHA256
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != len(out) || hex.EncodeToString(b) != s {
		return out, fmt.Errorf("not a SHA-256")
	}
	copy(out[:], b)
	return out, nil
}

// readAll reads a whole object of at most limit bytes.
func readAll(ctx context.Context, st Storage, key string, limit int64) ([]byte, error) {
	rc, err := st.Read(ctx, key, 0, -1)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fault.New(fault.Unavailable, "an object is larger than its form allows")
	}
	return b, nil
}

// headerBudget is the bytes of headers one series' reads may take together:
// the reader's own bound (header.MaxHeader), or receiver.header-limit when
// that is raised past it, so a header the archive step let through is read
// again by a rebuild.
func headerBudget(limit int64) int64 { return max(limit, int64(header.MaxHeader)) }
