// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The check, after a restore's rebuild, that every object the catalog names
// is on its storage at the size it was archived at. The rebuild reads each
// series' manifest and metadata file, not its objects, so a storage copy
// that lost an object, or holds one cut short, rebuilds a catalog that still
// counts it, and a restore that ends without saying so is taken for whole.
// The check asks each instance's storage, the primary its reads go to, for
// the object's size (a stat, an S3 HEAD), never its bytes, and never a
// replica's copy. It runs as a scrub job of every storage worked here, so
// each object found missing or of another size is recorded as a scrub
// records it (tenant.Scrubbing.RecordScrubFinding): a finding of kind
// missing or damaged that marks its instance, so every read of it answers
// data loss until a repair or a later scrub that reads it whole clears it.
//
// The bytes, and the replicas' copies, are a scrub's to read, and the
// check's job is a scrub of every storage made last: the server would
// schedule the next scrub one scrub.interval after it, though it read no
// byte. So once the check is done a scrub of every storage is queued, which
// reads every object's bytes on every copy when the server starts, unless
// scrub.interval is 0 (scheduled scrubs off). An object the storage did not
// answer for is counted as not checked, as is an instance the catalog
// counts that the check's job did not hold (held, on the clock of the
// installation that archived it, after this machine's clock made the job):
// either ends the run with the installation restored and the check not
// whole, never as all checked.

// ErrObjectsNotWhole is the case, inside an error of kind Precondition, of a
// restore or a reconcile that ended with the installation restored but with
// objects the catalog names missing from their storages or not at their
// recorded size (ObjectCheck): the report says which, and the caller prints
// it as a restore that finished.
var ErrObjectsNotWhole = errors.New("objects the catalog names are missing from their storages or not at their recorded size")

// objectsError returns the error a run whose every tenant was restored ends
// with when its check found objects missing or of another size, wrapping
// ErrObjectsNotWhole; nil when it found none.
func objectsError(rep Report) error {
	var bad, unanswered, notChecked int64
	for _, t := range rep.Tenants {
		bad += t.Objects.Bad()
		unanswered += t.Objects.Unanswered
		notChecked += t.Objects.NotChecked
	}
	if bad == 0 && unanswered == 0 && notChecked == 0 {
		return nil
	}
	what := "restore"
	if rep.ReconcileOnly {
		what = "reconcile"
	}
	var parts []string
	if bad > 0 {
		parts = append(parts, "found "+strconv.FormatInt(bad, 10)+" wrong, named in the report and each recorded as a scrub finding that marks its instance")
	}
	if unanswered > 0 {
		parts = append(parts, strconv.FormatInt(unanswered, 10)+" objects their storages did not answer for, not checked")
	}
	if notChecked > 0 {
		parts = append(parts, strconv.FormatInt(notChecked, 10)+" instances the catalog counts not reached, not checked")
	}
	return fault.Wrap(fault.Precondition, ErrObjectsNotWhole, "backup: the "+what+" finished and the installation may be served, but its check of "+
		"every object's size "+strings.Join(parts, "; ")+" (the report says which; a scrub reads every object: nopacs job scrub)")
}

// ObjectCheck is what the check of one tenant's objects found.
type ObjectCheck struct {
	// Skipped says the operator asked for no check (--skip-object-check).
	Skipped bool
	// NotMade, when not empty, says why the check was not made.
	NotMade string
	// Job is the scrub job the check ran as, whose findings are its.
	Job string
	// Scrub is the scrub of every storage queued once the check was done,
	// which reads every object's bytes on every copy when the server
	// starts; "" when none was (scrub.interval 0, or the check not made).
	Scrub string
	// Checked counts the objects their storage answered for.
	Checked int64
	// Missing counts the objects not on their storage; WrongSize those of
	// another size than the catalog's.
	Missing, WrongSize int64
	// MissingAt and WrongSizeAt are the first of them (at most
	// maxDisagreements each), by their series' labels and their finding's
	// id: an object's key holds a SOP Instance UID as received, which no
	// report carries.
	MissingAt, WrongSizeAt []ObjectAt
	// Unanswered counts the objects whose storage could not be opened or
	// did not answer for them: not checked. UnansweredAt are the first of
	// them (at most maxDisagreements), by their series' labels; their
	// Finding is empty, since nothing was found.
	Unanswered   int64
	UnansweredAt []ObjectAt
	// NotChecked counts the instances the catalog counts beyond those the
	// check's job held (checked or unanswered): held, on the clock of the
	// installation that archived them, after this machine's clock made the
	// job.
	NotChecked int64
}

// Whole reports whether the check reached every instance the catalog
// counts and found each object at its recorded size.
func (o ObjectCheck) Whole() bool { return o.Bad() == 0 && o.Unanswered == 0 && o.NotChecked == 0 }

// Bad counts the objects found missing or of another size.
func (o ObjectCheck) Bad() int64 { return o.Missing + o.WrongSize }

// ObjectAt names one object the check found wrong.
type ObjectAt struct {
	// Storage is its storage; Path its series' labels.
	Storage string
	Path    label.Path
	// Finding is the id of the scrub finding recorded of it.
	Finding string
}

// The bounds of the check.
const (
	// objectCheckWorkers bounds the sizes asked for at once: enough to hide
	// an S3 round trip, few enough that a storage does not throttle.
	objectCheckWorkers = 16
	// objectCheckLease is how long the check holds each unit of its job
	// between writes; each page renews it.
	objectCheckLease = 10 * time.Minute
	// objectCheckOwner is the owner the check's units are leased to.
	objectCheckOwner = "restore-object-check"
)

// The details of an instance the check refused, as a scrub's are written.
const (
	detailObjectMissing   = "its object is not on its storage"
	detailObjectWrongSize = "its object is not of the size that was archived"
	// detailObjectUnanswered is an instance whose storage did not open or
	// did not answer for its object: not checked.
	detailObjectUnanswered = "its storage did not answer for its object's size: not checked"
)

// checkObjects checks the objects of the tenant t, whose catalog the
// reconcile has just rebuilt, as a scrub job of every storage worked here
// (the package's comment above). A scrub job the tenant's database already
// holds queued or running refuses the job: the check is then not made, and
// says so, since that scrub reads every object when the server starts. An
// error is a storage or the database failing while asked.
func checkObjects(ctx context.Context, cfg RestoreConfig, m master.Store, t openedTenant) (ObjectCheck, error) {
	var out ObjectCheck
	p, ok := t.store.(tenant.Pipeline)
	if !ok {
		return out, fault.New(fault.Internal, "backup: this database type cannot be checked")
	}
	kept, err := settingvalue.Reader{Master: m}.OnTenant(t.store).FailuresKept(ctx)
	if err != nil {
		return out, err
	}
	user, method, after := restoreUser, restoreMethod, "a restore"
	if cfg.reconcileOnly {
		user, method, after = reconcileUser, reconcileMethod, "a reconcile"
	}
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return out, fault.Wrap(fault.Internal, err, "no random id could be made")
	}
	// Made at the clock's time now, not the run's start: a job's stream
	// holds the instances held when it was made, and the rebuild held
	// every instance after the run began.
	now := cfg.Now().UTC().Truncate(time.Microsecond)
	if cfg.seams.checkNow != nil {
		now = cfg.seams.checkNow().UTC().Truncate(time.Microsecond)
	}
	job, err := p.CreateJob(ctx, tenant.NewJob{ID: user + hex.EncodeToString(id), Kind: tenant.JobScrub, Created: now},
		master.AuditEntry{ID: randid.ID(), Time: now, LocalUser: user, Method: method, TenantName: t.row.Name, Outcome: master.OutcomeDone,
			Reason: "every object the catalog names checked on its storage by its size after " + after}, nil)
	if k := fault.KindOf(err); k == fault.Conflict || k == fault.Precondition {
		out.NotMade = "a scrub job the tenant's database holds queued or running reads every object when the server starts (nopacs job list " +
			t.row.Name + ")"
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Job = job.ID
	c := &objectChecker{ctx: ctx, p: p, cfg: cfg, job: job.ID, kept: kept, out: &out, stores: map[string]blob.Store{},
		opener: place.Opener{Values: settingvalue.Reader{Master: m}, Keys: cfg.Keys, StaleUploadAge: -1},
		pt:     place.TenantOf(t.row.ID, t.row.Name, t.store)}
	defer c.close()
	for {
		w, err := p.ClaimWork(ctx, tenant.ScrubWorkKind, objectCheckOwner, c.now(), objectCheckLease)
		if fault.KindOf(err) == fault.NotFound {
			break
		}
		if err != nil {
			return out, err
		}
		if err := c.unit(w); err != nil {
			return out, err
		}
	}
	totals, err := p.CatalogTotals(ctx)
	if err != nil {
		return out, err
	}
	if left := totals.Instances - out.Checked - out.Unanswered; left > 0 {
		out.NotChecked = left
	}
	err = queueScrub(ctx, m, t, p, user, method, c.now(), &out)
	return out, err
}

// queueScrub queues a scrub of every storage of the tenant t once its
// check is done, unless scrub.interval is 0, and puts its id in out.Scrub:
// the check's job is the scrub a scheduled one follows (tenant.Scrubbing.
// LastScrub), and without it the next read of the bytes would wait a whole
// interval after a check that read none. A scrub the database already holds
// queued or running reads them already, and none is queued.
func queueScrub(ctx context.Context, m master.Store, t openedTenant, p tenant.Pipeline, user, method string, now time.Time, out *ObjectCheck) error {
	interval, err := settingvalue.Reader{Master: m}.OnTenant(t.store).ScrubInterval(ctx)
	if err != nil {
		return err
	}
	if interval <= 0 {
		return nil
	}
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return fault.Wrap(fault.Internal, err, "no random id could be made")
	}
	job, err := p.CreateJob(ctx, tenant.NewJob{ID: user + "-scrub-" + hex.EncodeToString(id), Kind: tenant.JobScrub, Created: now},
		master.AuditEntry{ID: randid.ID(), Time: now, LocalUser: user, Method: method, TenantName: t.row.Name, Outcome: master.OutcomeDone,
			Reason: "every object's bytes read on every copy when the server starts, after a check that asked only their sizes"}, nil)
	switch {
	case fault.KindOf(err) == fault.Conflict, fault.KindOf(err) == fault.Precondition:
		return nil
	case err != nil:
		return err
	}
	out.Scrub = job.ID
	return nil
}

// objectChecker works the units of one tenant's check.
type objectChecker struct {
	ctx    context.Context
	p      tenant.Pipeline
	cfg    RestoreConfig
	job    string
	kept   int
	out    *ObjectCheck
	opener place.Opener
	pt     place.Tenant
	stores map[string]blob.Store
}

// now is the restore's clock, read at each write.
func (c *objectChecker) now() time.Time {
	clock := c.cfg.Now
	if c.cfg.seams.checkNow != nil {
		clock = c.cfg.seams.checkNow
	}
	return clock().UTC().Truncate(time.Microsecond)
}

// close closes every storage the check opened.
func (c *objectChecker) close() {
	for _, st := range c.stores {
		_ = st.Close()
	}
}

// store returns the storage named name, opened for reading once, and
// whether it opened: a storage that does not open is not an error of the
// check, whose objects there go unanswered. An error is the database
// failing to say what the storage is.
func (c *objectChecker) store(name string) (blob.Store, bool, error) {
	if st, ok := c.stores[name]; ok {
		return st, true, nil
	}
	s, err := c.p.Storage(c.ctx, name)
	if err != nil {
		return nil, false, err
	}
	st, err := c.opener.OpenForReading(c.ctx, c.pt, s)
	if err != nil {
		return nil, false, nil
	}
	c.stores[name] = st
	return st, true, nil
}

// unit works one unit of the check's job: its listing, which queues a unit
// per series, or one series.
func (c *objectChecker) unit(w tenant.Work) error {
	fence := w.Fence()
	u, err := c.p.StartJobUnit(c.ctx, fence, c.now())
	if err != nil {
		return err
	}
	if u.Job.ID != c.job {
		// Only the check's own job has scrub units: any other scrub refused
		// its creation. One found here is left to its own job.
		return fault.New(fault.Internal, "backup: the check of the objects claimed a unit of another scrub job")
	}
	if u.Listing {
		for range maxListPages {
			_, more, err := c.p.ListJobSeries(c.ctx, fence, c.now())
			if err != nil {
				return err
			}
			if !more {
				return nil
			}
		}
		return fault.New(fault.Internal, "backup: the listing of the series to check did not end")
	}
	// A storage that cannot be opened leaves each of the series' objects
	// unanswered (page), counted and named, rather than stopping the run
	// after the whole rebuild.
	st, opened, err := c.store(u.Series.Storage)
	if err != nil {
		return err
	}
	if !opened {
		st = nil
	}
	cursor := u.Series.Cursor
	for range maxListPages {
		page, err := c.p.JobSeriesInstances(c.ctx, fence, cursor, tenant.MaxJobInstancePage)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			break
		}
		prog, err := c.page(fence, st, u.Series, cursor, page)
		if err != nil {
			return err
		}
		if _, err := c.p.RecordJobProgress(c.ctx, prog); err != nil {
			return err
		}
		cursor = prog.To
		if _, err := c.p.RenewWork(c.ctx, fence, c.now(), objectCheckLease); err != nil {
			return err
		}
		if len(page) < tenant.MaxJobInstancePage {
			break
		}
	}
	_, err = c.p.EndJobSeries(c.ctx, tenant.JobProgress{Fence: fence, From: cursor, To: cursor, FailuresKept: c.kept, Now: c.now()})
	return err
}

// errNotOpened is the answer of an object whose storage did not open.
var errNotOpened = errors.New("the storage did not open")

// sized is what a stat of one instance's object found.
type sized struct {
	missing bool
	size    int64
	err     error
}

// page asks the size of each object of page on st, objectCheckWorkers at a
// time, records a finding of each that is missing or of another size, and
// returns the page's progress write after the cursor from. An object st
// does not answer for, and every object when st is nil (its storage did
// not open), is counted unanswered and its series named: the check of the
// others goes on.
func (c *objectChecker) page(fence tenant.WorkFence, st blob.Store, series tenant.JobSeries, from string, page []tenant.SeriesInstance) (tenant.JobProgress, error) {
	found := make([]sized, len(page))
	slots := make(chan struct{}, objectCheckWorkers)
	var wg sync.WaitGroup
	for i, in := range page {
		if st == nil {
			found[i] = sized{err: errNotOpened}
			continue
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			info, err := st.Stat(c.ctx, in.Key)
			switch {
			case fault.KindOf(err) == fault.NotFound:
				found[i] = sized{missing: true}
			case err != nil:
				found[i] = sized{err: err}
			default:
				found[i] = sized{size: info.Size}
			}
		}()
	}
	wg.Wait()
	if err := c.ctx.Err(); err != nil {
		return tenant.JobProgress{}, fault.Wrap(fault.Unavailable, err, "the check of the objects was stopped")
	}
	prog := tenant.JobProgress{Fence: fence, From: from, To: page[len(page)-1].SOPInstanceUID, FailuresKept: c.kept, Now: c.now()}
	for i, in := range page {
		got := found[i]
		if got.err != nil {
			c.out.Unanswered++
			if len(c.out.UnansweredAt) < maxDisagreements && !slices.ContainsFunc(c.out.UnansweredAt, func(x ObjectAt) bool {
				return x.Storage == series.Storage && x.Path == series.Path
			}) {
				c.out.UnansweredAt = append(c.out.UnansweredAt, ObjectAt{Storage: series.Storage, Path: series.Path})
			}
			// Counted, so the job's cursor moves past it, with a failure
			// that says nothing is known of it, and no finding: nothing was
			// found.
			prog.Refused, prog.RefusedBytes = prog.Refused+1, prog.RefusedBytes+in.Size
			prog.Failures = append(prog.Failures, tenant.JobFailure{SOPInstanceUID: in.SOPInstanceUID, Code: tenant.FailurePeerUnaccounted,
				Detail: detailObjectUnanswered, Time: c.now()})
			continue
		}
		c.out.Checked++
		offset, length, size := checkedread.OwnBytes(in)
		whole := length < 0
		switch {
		case !got.missing && ((whole && got.size == size) || (!whole && got.size >= offset+length)):
			prog.Sent, prog.SentBytes = prog.Sent+1, prog.SentBytes+in.Size
			continue
		}
		f := checkedread.InstanceFinding(series.Storage, series.Path, in)
		detail := detailObjectWrongSize
		if got.missing {
			f.Kind, detail = tenant.FindingMissing, detailObjectMissing
		} else {
			n := got.size
			f.FoundSize = &n
		}
		f.ID = tenant.ScrubFindingID(c.job, f.Storage, f.Key, f.Kind)
		rec, _, err := c.p.RecordScrubFinding(c.ctx, tenant.ScrubFindingRecord{Fence: fence, Finding: f, Now: c.now()})
		if err != nil {
			return prog, err
		}
		at := ObjectAt{Storage: series.Storage, Path: series.Path, Finding: rec.ID}
		if got.missing {
			c.out.Missing++
			if len(c.out.MissingAt) < maxDisagreements {
				c.out.MissingAt = append(c.out.MissingAt, at)
			}
		} else {
			c.out.WrongSize++
			if len(c.out.WrongSizeAt) < maxDisagreements {
				c.out.WrongSizeAt = append(c.out.WrongSizeAt, at)
			}
		}
		prog.Refused, prog.RefusedBytes = prog.Refused+1, prog.RefusedBytes+in.Size
		prog.Failures = append(prog.Failures, tenant.JobFailure{SOPInstanceUID: in.SOPInstanceUID, Code: tenant.FailureDamagedInStorage,
			Detail: detail, Time: c.now()})
	}
	return prog, nil
}
