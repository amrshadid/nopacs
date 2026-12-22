// SPDX-License-Identifier: Apache-2.0

package frames

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// heldPage is how many held instances one read of a series' rows lists.
const heldPage = 1000

// UpgradeCatalog is what the rewrite of older sidecars asks of the tenant's
// database: its series and studies, a study's routing, each series' held
// instances, and the checksums of profile versions.
type UpgradeCatalog interface {
	// ListSeries is tenant.SeriesReads.ListSeries.
	ListSeries(ctx context.Context, filter tenant.SeriesFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error)
	// CatalogSeries is tenant.SeriesReads.CatalogSeries.
	CatalogSeries(ctx context.Context, path label.Path) (tenant.CatalogSeries, error)
	// CatalogStudy is tenant.StudyReads.CatalogStudy.
	CatalogStudy(ctx context.Context, patientLabel, studyLabel string) (tenant.CatalogStudy, error)
	// CatalogLabels is tenant.Pipeline.CatalogLabels, which answers the
	// routing a study keeps.
	CatalogLabels(ctx context.Context, studyUID string, seriesUIDs []string) (tenant.CatalogLabels, error)
	// ListHeldInstances is tenant.InstanceReads.ListHeldInstances.
	ListHeldInstances(ctx context.Context, path label.Path, page master.Page) ([]tenant.SeriesInstance, string, error)
	// ListProfileVersions is tenant.Profiles.ListProfileVersions.
	ListProfileVersions(ctx context.Context, name string, page master.Page) ([]tenant.ProfileVersion, string, error)
	// SidecarRewrites records each sidecar rewritten, with its digest, and
	// queues the series' replicas.
	tenant.SidecarRewrites
}

// UpgradeConfig is what a rewrite is handed. Every port is given; none is
// opened here.
type UpgradeConfig struct {
	// Catalog is the tenant's database.
	Catalog UpgradeCatalog
	// OpenStorage opens one of the tenant's storages by name. The store is
	// the caller's: the pass never closes it. It is asked again for each
	// series, and again once Enter has admitted a rewrite (Config.OpenStorage).
	OpenStorage func(ctx context.Context, name string) (blob.Store, error)
	// Enter asks the gate of writes to a storage before a series' sidecar is
	// rewritten there, as Config.Enter does. Nil admits every rewrite.
	Enter func(ctx context.Context, storage string) (release func(), err error)
	// Lock takes the lock the archive step holds while it writes a series'
	// metadata and manifest on a storage, and returns its release.
	Lock func(storage string, path label.Path) (unlock func())
	// Busy says the pipeline has a step in flight or files arriving; the
	// pass then slows to a fraction of its pace. Nil is never busy.
	Busy func() bool
	// Clock is the pass's clock.
	Clock Clock
	// Logger receives the pass's log lines: labels, counts and fault
	// messages only. Nil discards them.
	Logger *slog.Logger
	// Sealer seals a series' manifest again beside the metadata file a
	// rewrite puts, as Config.Sealer does.
	Sealer *Sealer
}

// UpgradeReport is what a rewrite did.
type UpgradeReport struct {
	// SeriesChecked counts the series whose metadata version was read.
	SeriesChecked int64
	// SeriesDone counts the series whose metadata was rewritten.
	SeriesDone int64
	// InstancesDone counts the lines of those series.
	InstancesDone int64
	// SeriesLeft counts the series left as they are because the catalog and
	// the sidecar do not agree on them (a line the catalog has no row for, a
	// row with no line, another key, size or checksum), or the sidecar is
	// not in a form this version reads. A scrub reports such a series; the next
	// pass tries it again.
	SeriesLeft int64
	// SeriesWaiting counts the series whose sidecar still lacks frame tables,
	// which the pass of frame tables gives before this one can.
	SeriesWaiting int64
}

// errDisagree is a series whose catalog rows and sidecar lines are not the
// same instances with the same bytes.
var errDisagree = errors.New("the catalog and the sidecar disagree on the series")

// Upgrade makes one pass over every series of the tenant, in label order, and
// rewrites each sidecar of version 2 as version 3 from the catalog's rows
// (sidecar.Upgrade): the series' header, and for each line its reception,
// when it was held, its received checksum, its profile version's checksum,
// and, for a file archived as received, the syntax it arrived in. Version 3
// sidecars are written so by the archive step from the start, and the pass
// reads only the first bytes of each, so a pass that ends leaves nothing to
// do, and a pass run again changes nothing it did.
//
// It returns when every series was checked, or at the first failure that is
// not a fact of a series (a storage or the database not answering, ctx
// ending), with what it did so far; a pass run again goes on from the first
// series not done, each series being replaced whole or not at all.
func Upgrade(ctx context.Context, cfg UpgradeConfig) (UpgradeReport, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	u := &upgrader{
		runner: &runner{cfg: Config{OpenStorage: cfg.OpenStorage, Enter: cfg.Enter, Lock: cfg.Lock, Busy: cfg.Busy, Clock: cfg.Clock,
			Logger: cfg.Logger, Sealer: cfg.Sealer}},
		cat:      cfg.Catalog,
		profiles: map[string]map[int32]string{},
	}
	cursor := ""
	for {
		page, err := cfg.Catalog.ListSeries(ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: seriesPage, Cursor: cursor})
		if err != nil {
			return u.rep, err
		}
		for _, sc := range page.Items {
			if err := u.series(ctx, sc); err != nil {
				return u.rep, err
			}
		}
		if page.Next == "" {
			return u.rep, nil
		}
		cursor = page.Next
	}
}

// upgrader is one rewrite in progress. It borrows the frame pass's runner
// for its pace, its storages and its logger.
type upgrader struct {
	*runner
	cat UpgradeCatalog
	rep UpgradeReport
	// profiles are the checksums of the profile versions read so far, by
	// name and version; a name with no versions is an empty map.
	profiles map[string]map[int32]string
}

// series checks one series and, when its sidecar is of version 2, rewrites it.
func (u *upgrader) series(ctx context.Context, sc tenant.CatalogSeries) error {
	path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
	store, err := u.storage(ctx, sc.Storage)
	if err != nil {
		return err
	}
	key, err := metadataKey(path)
	if err != nil {
		return err
	}
	at := u.cfg.Clock.Now()
	head, ok, err := readHead(ctx, store, key, sidecar.HeadLength)
	if err != nil {
		return err
	}
	u.rep.SeriesChecked++
	if err := u.pause(ctx, u.cfg.Clock.Now().Sub(at)); err != nil {
		return err
	}
	if !ok {
		u.cfg.Logger.Warn("upgrade: a series has no metadata on its storage", "patient", path.Patient, "study", path.Study, "series", path.Series)
		return nil
	}
	switch sidecar.VersionOf(head) {
	case sidecar.Version:
		return u.settleDigest(ctx, u.cat, sc.Storage, path, key)
	case sidecar.VersionFrames:
	case 1:
		u.rep.SeriesWaiting++
		return nil
	default:
		u.rep.SeriesLeft++
		u.cfg.Logger.Warn("upgrade: a series' metadata is not in a form this version reads; it is left as it is",
			"patient", path.Patient, "study", path.Study, "series", path.Series)
		return nil
	}
	n, err := u.rewrite(ctx, sc.Storage, path, key)
	return u.settle(ctx, sc.Storage, path, key, n, err)
}

// settle counts a rewrite of a series' sidecar that wrote n lines or failed
// with err: a failure that is a fact of the series leaves it for the next
// pass, its digest recorded again; any other is the pass's.
func (u *upgrader) settle(ctx context.Context, storage string, path label.Path, key string, n int64, err error) error {
	switch {
	case errors.Is(err, errDisagree) || errors.Is(err, sidecar.ErrFormat) || errors.Is(err, sidecar.ErrOrder) || errors.Is(err, sidecar.ErrIncomplete) ||
		errors.Is(err, errNotSealed):
		u.rep.SeriesLeft++
		u.cfg.Logger.Warn("upgrade: a series' metadata is left as it is for the next pass", "patient", path.Patient,
			"study", path.Study, "series", path.Series, "reason", err.Error())
		// The digest dropped before the put that did not land is the file's
		// still: recorded again.
		return u.settleDigest(ctx, u.cat, storage, path, key)
	case err != nil:
		return err
	case n > 0:
		u.rep.SeriesDone++
		u.rep.InstancesDone += n
	}
	return nil
}

// rewrite replaces the series' sidecar of version 2 by one of version 3,
// admitted by the gate of writes to the storage, on the place the storage
// names once admitted, and under the series' lock so no reception writes the
// series meanwhile and the rows read are the ones its lines were written for.
// It returns how many lines it wrote, 0 when the sidecar was not of version
// 2 under the lock.
func (u *upgrader) rewrite(ctx context.Context, storage string, path label.Path, key string) (int64, error) {
	store, release, err := u.admit(ctx, storage)
	if err != nil {
		return 0, err
	}
	defer release()
	unlock := u.cfg.Lock(storage, path)
	defer unlock()
	head, ok, err := readHead(ctx, store, key, sidecar.HeadLength)
	if err != nil {
		return 0, err
	}
	if !ok || sidecar.VersionOf(head) != sidecar.VersionFrames {
		return 0, nil
	}
	sc, err := u.cat.CatalogSeries(ctx, path)
	if err != nil {
		return 0, u.catalogError(err)
	}
	series, err := u.header(ctx, sc, path)
	if err != nil {
		return 0, err
	}
	// The manifest is taken only when it is the catalog's, and the metadata
	// file is read once, through a digest, checked against it before the
	// put ends (reseal.go).
	reseal, err := u.beginReseal(ctx, u.cat, store, storage, path)
	if err != nil {
		return 0, err
	}
	oldRead, err := store.Read(ctx, key, 0, -1)
	if err != nil {
		return 0, storageError(err, "the series' metadata cannot be read")
	}
	defer func() { _ = oldRead.Close() }()
	old := hashed(oldRead)
	// The digest of the file replaced is dropped before the put, so a
	// record that fails after it leaves the file unchecked (forgetDigest).
	if err := forgetDigest(ctx, u.cat, sc.SeriesUID, storage); err != nil {
		return 0, err
	}
	held := &heldRows{cat: u.cat, path: path}
	var n int64
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		got, err := sidecar.Upgrade(pw, old, series, func(in sidecar.Instance) (sidecar.Instance, error) {
			return u.fill(ctx, held, in)
		})
		if err == nil {
			// A row the sidecar has no line for is a series the lines do not
			// describe whole; the put is cut off and nothing is replaced.
			var more bool
			if more, err = held.more(ctx); err == nil && more {
				err = fmt.Errorf("%w: the catalog holds an instance the sidecar has no line for", errDisagree)
			}
		}
		if err == nil {
			err = reseal.check(old)
		}
		n = int64(got)
		_ = pw.CloseWithError(err)
		done <- err
	}()
	w, perr := store.Put(ctx, key, pr)
	_ = pr.CloseWithError(errors.New("the storage stopped reading"))
	if merr := <-done; merr != nil && !errors.Is(merr, io.ErrClosedPipe) {
		return 0, merr
	}
	if perr != nil {
		return 0, storageError(perr, "the series' metadata cannot be written")
	}
	manifest, err := reseal.finish(ctx, store, tenant.SHA256(w.SHA256))
	if err != nil {
		return 0, err
	}
	if err := recordRewrite(ctx, u.cat, u.cfg.Logger, u.cfg.Clock.Now(), path, sc.SeriesUID, storage, w, reseal.was(), manifest); err != nil {
		return 0, err
	}
	return n, nil
}

// catalogError keeps the catalog's failure with its kind; a series or study
// the catalog no longer has is a series gone since it was listed, left for the
// next pass.
func (u *upgrader) catalogError(err error) error {
	if fault.KindOf(err) == fault.NotFound {
		return fmt.Errorf("%w: the catalog no longer has the series", errDisagree)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	k := fault.KindOf(err)
	if k == fault.Internal {
		k = fault.Unavailable
	}
	return fault.Wrap(k, err, "the catalog cannot be read")
}

// header returns the series' header from the catalog: its study's Study Instance UID,
// receiver, routing and study date, its own series, receiver, values and
// times. A receiver the catalog holds none for is written empty, as the
// catalog says, so such a series is rewritten once like any other.
func (u *upgrader) header(ctx context.Context, sc tenant.CatalogSeries, path label.Path) (sidecar.SeriesHeader, error) {
	se, err := u.cat.CatalogStudy(ctx, path.Patient, path.Study)
	if err != nil {
		return sidecar.SeriesHeader{}, u.catalogError(err)
	}
	labels, err := u.cat.CatalogLabels(ctx, se.StudyUID, []string{sc.SeriesUID})
	if err != nil {
		return sidecar.SeriesHeader{}, u.catalogError(err)
	}
	values := sc.Values
	values.StudyDate = se.StudyDate
	h := sidecar.SeriesHeader{StudyUID: se.StudyUID, SeriesUID: sc.SeriesUID, StudyReceiver: se.Receiver, Receiver: sc.Receiver,
		Values: sidecar.ValuesOf(values), Created: sc.Created.UTC(), Updated: sc.Updated.UTC(),
		IDs:   sidecar.IDsOf(tenant.CatalogIDs{Patient: sc.PatientID, Study: sc.StudyID, Series: sc.ID}),
		Visit: se.VisitNumber, Run: sidecar.RunOf(sc.Run)}
	if labels.Study != nil {
		h.Route = sidecar.RouteOf(labels.Study.Route)
	}
	// The series' defacing, from a catalog that keeps it, so the header a
	// rebuild reads holds it as one the archive step wrote does.
	if d, ok := u.cat.(tenant.SeriesDefacings); ok {
		got, err := d.SeriesDefacing(ctx, sc.SeriesUID)
		if err != nil {
			return sidecar.SeriesHeader{}, u.catalogError(err)
		}
		h.Defacing = sidecar.DefacingOf(got)
	}
	if err := h.Validate(); err != nil {
		return sidecar.SeriesHeader{}, fmt.Errorf("%w: %w", errDisagree, err)
	}
	return h, nil
}

// fill gives a line of the sidecar what the catalog's row for the same
// instance holds, after checking that they describe the same bytes.
func (u *upgrader) fill(ctx context.Context, held *heldRows, in sidecar.Instance) (sidecar.Instance, error) {
	row, ok, err := held.seek(ctx, in.SOPInstanceUID)
	if err != nil {
		return in, err
	}
	if !ok {
		return in, fmt.Errorf("%w: the sidecar's next line and the catalog's next row are not the same instance", errDisagree)
	}
	archived := row.ArchivedSHA256
	if archived.IsZero() {
		archived = row.SHA256
	}
	if row.Key != in.Key || row.Size != in.Size || archived.String() != in.SHA256 {
		return in, fmt.Errorf("%w: a line and its row name other bytes", errDisagree)
	}
	// A line written before its profile was recorded is given the row's.
	if in.Profile == "" {
		if !row.Profile.IsZero() {
			in.Profile = row.Profile.String()
		}
	} else if in.Profile != row.Profile.String() {
		return in, fmt.Errorf("%w: a line and its row name other profile versions", errDisagree)
	}
	in.Reception, in.HeldAt = row.ReceptionID, row.Held.UTC()
	if row.ReceptionID == "" || row.Held.IsZero() {
		return in, fmt.Errorf("%w: a row without its reception or time", errDisagree)
	}
	if archived != row.SHA256 {
		in.ReceivedSHA256 = row.SHA256.String()
	}
	if row.Profile.IsZero() {
		// An instance archived as received arrived in the syntax it is in.
		in.ReceivedSyntax = in.TransferSyntax
	} else if in.ProfileSHA256, err = u.profileSum(ctx, row.Profile); err != nil {
		return in, err
	}
	return in, nil
}

// profileSum returns the checksum of a profile version's expanded text, or
// "" when the database holds no such version, reading each profile's
// versions once without their texts.
func (u *upgrader) profileSum(ctx context.Context, ref tenant.ProfileRef) (string, error) {
	vs, ok := u.profiles[ref.Name]
	if !ok {
		vs = map[int32]string{}
		cursor := ""
		for {
			page, next, err := u.cat.ListProfileVersions(ctx, ref.Name, master.Page{Limit: 100, Cursor: cursor})
			if fault.KindOf(err) == fault.NotFound {
				break
			}
			if err != nil {
				return "", u.catalogError(err)
			}
			for _, v := range page {
				vs[v.Version] = v.Checksum
			}
			if next == "" {
				break
			}
			cursor = next
		}
		u.profiles[ref.Name] = vs
	}
	return vs[ref.Version], nil
}

// heldRows reads a series' held instances in order of SOP Instance UID, a
// page at a time, alongside the sidecar's lines in the same order.
type heldRows struct {
	cat    UpgradeCatalog
	path   label.Path
	cursor string
	rows   []tenant.SeriesInstance
	pos    int
	done   bool
}

// fetch makes sure the next row is at hand, reading a page when it is not;
// false when the series has no more.
func (h *heldRows) fetch(ctx context.Context) (bool, error) {
	for h.pos >= len(h.rows) {
		if h.done {
			return false, nil
		}
		rows, next, err := h.cat.ListHeldInstances(ctx, h.path, master.Page{Limit: heldPage, Cursor: h.cursor})
		if err != nil {
			if fault.KindOf(err) == fault.NotFound {
				return false, fmt.Errorf("%w: the catalog no longer has the series", errDisagree)
			}
			return false, fault.Wrap(fault.Unavailable, err, "the catalog cannot be read")
		}
		h.rows, h.pos, h.cursor, h.done = rows, 0, next, next == ""
	}
	return true, nil
}

// seek returns the row for the instance uid, skipping the rows before it
// (instances the sidecar has no line for: that is a disagreement, found as
// the first row that is not the line's), and false when the next row is
// another instance.
func (h *heldRows) seek(ctx context.Context, uid string) (tenant.SeriesInstance, bool, error) {
	ok, err := h.fetch(ctx)
	if err != nil || !ok {
		return tenant.SeriesInstance{}, false, err
	}
	row := h.rows[h.pos]
	if row.SOPInstanceUID != uid {
		return tenant.SeriesInstance{}, false, nil
	}
	h.pos++
	return row, true, nil
}

// more reports whether the series has a row not yet matched to a line.
func (h *heldRows) more(ctx context.Context) (bool, error) { return h.fetch(ctx) }
