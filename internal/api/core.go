// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"log/slog"
	"sync"
	"time"

	connect "connectrpc.com/connect/v2"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/dirimport"
	"github.com/amrshadid/nopacs/internal/holds"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/receive/stow"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
)

// decisionKey is the context key of the Decision. Unexported, so only
// WithDecision can set it.
type decisionKey struct{}

// WithDecision returns ctx carrying d, the Decision access.Check made for the
// request. The server calls it once per request, after the check allowed the
// request and before the handler runs.
func WithDecision(ctx context.Context, d access.Decision) context.Context {
	return context.WithValue(ctx, decisionKey{}, d)
}

// DecisionFrom returns the Decision WithDecision put in ctx, and whether
// there is one that carries a caller. A zero Decision is reported as none:
// only access.Check makes one that carries rights.
func DecisionFrom(ctx context.Context) (access.Decision, bool) {
	d, ok := ctx.Value(decisionKey{}).(access.Decision)
	if !ok {
		return access.Decision{}, false
	}
	p := d.Principal()
	if _, isKey := p.Key(); !isKey && !p.IsLocalOperator() {
		return access.Decision{}, false
	}
	return d, true
}

// core is what every service shares.
type core struct {
	access *access.Access
	reg    *registry.Registry
	master master.Store
	newID  func() string
	log    *slog.Logger
	// settings is the list of settings the server knows.
	settings *settings.Table
	// keys seals and opens an S3 storage's secret access key.
	keys *secret.Keys
	// now is the server's clock.
	now func() time.Time
	// tlsDir returns a tenant's TLS directory (Config.TLSDir).
	tlsDir func(tenantName string) string
	// receivers answers a receiver's health.
	receivers Receivers
	// senders answers a sender's health.
	senders SenderHealths
	// senderTests tries a sender's peer.
	senderTests SenderTester
	// incoming carries a release, a retry and the removal of bytes to the
	// tenant's reception pipeline.
	incoming Incoming
	// headers reads a quarantined file's header.
	headers Headers
	// heldFiles reads a quarantined file's bytes.
	heldFiles HeldFiles
	// bounds holds the buckets that bound forward lookups and lookup
	// imports (DeidService).
	bounds rateBuckets
	// layouts holds the layouts of the package parts being served.
	layouts layoutCache
	// plans counts the download packages being planned or made now, per
	// caller and in all (maxPlansPerCaller, maxPlansAtOnce).
	plans *checkedread.Slots
	// makingDatasets holds the name of each tenant a dataset snapshot is being
	// made in now (oneDataset).
	makingDatasets sync.Map
	// trials holds a place for each trial run or explanation running, at
	// most MaxTrialsAtOnce, since each holds its files in memory.
	trials chan struct{}
	// live answers what is held in memory of a tenant.
	live Live
	// feeds streams tenants' events.
	feeds Feeds
	// stowReceivers finds the stow receiver that takes a key's requests.
	stowReceivers *stow.Directory
	// reads counts the streams of ReadFiles and the downloads open now,
	// for their bounds, in the server's one count, which the senders'
	// reads share (Config.Reads).
	reads *checkedread.Slots
	// readCounts counts the reads a replica served (Config.ReadCounts).
	readCounts *checkedread.Counts
	// deidMemory bounds what trial runs hold in memory, with the rest of
	// de-identification's work (Config.DeidMemory).
	deidMemory check.Memory
	// installation is the installation's id (Config.Installation).
	installation string
	// importGuarded are the directories no import root may touch
	// (Config.ImportGuarded).
	importGuarded []string
	// corrections holds the tenants' corrections engines
	// (Config.Corrections); nil for none.
	corrections *correct.Engines
	// replaceSources makes a replace's file (Config.ReplaceSources).
	replaceSources ReplaceSources
	// handoffs drains a tenant's writers and checks its owner records
	// (Config.Handoffs); nil for none.
	handoffs Handoffs
	// cleanups is Config.StorageCleanups, or a record of the API's own.
	cleanups *place.Cleanups
	// exports holds a place while an export runs (one backup or export at
	// a time on a server, as the contract says) and the tenants a reclaim
	// takes back, so no reclaim runs beside an export of its tenant
	// (Config.BackupSlot).
	exports *backup.Slot
	// sealPause is Config.SealPause; nil for none.
	sealPause func(ctx context.Context) (resume func(), err error)
	// switches finds a tenant's switch runner (Config.Switches); nil for
	// none.
	switches Switches
	// backupRuns begins the backups asked for (Config.BackupRuns); nil for
	// none.
	backupRuns BackupStarter
	// storageReports answers a storage's encryption and coverage
	// (Config.StorageReports); nil for none.
	storageReports StorageReports
	// holds returns a tenant's hold writer (Config.Holds); nil for none.
	holds func(ctx context.Context, tenant string) (*holds.Writer, error)
	// webhooks delivers the tenants' webhooks (Config.Webhooks).
	webhooks WebhookDeliveries
	// nodes reaches the tenants' nodes (Config.Nodes).
	nodes NodeClients
	// blocks is the server's blocks of failed calls (Config.Blocks).
	blocks Blocks
	// nodeQueries bounds the queries of nodes running at once per tenant,
	// by tenant name (takeNodeQuery).
	nodeQueries sync.Map
	// places orders the changes that depend on where the installation lets
	// data go (its roots, endpoints, ports and bind addresses) against the
	// changes of those settings: a storage or a receiver is checked and
	// stored under a read lock, a setting that could take away what one
	// uses is checked and stored under the write lock, so neither passes the
	// other unseen. One process serves an installation (the lock on its
	// data directory), so a lock in memory is enough.
	places sync.RWMutex
	// before orders a change of configuration's read of what it replaces
	// with its write, so the audit entry's values before the change are the
	// ones the write replaced, even when two changes of one thing race.
	// It is taken last, after places, and nothing is locked under it.
	before sync.Mutex
	// seams are set by tests only (export_test.go).
	seams struct {
		// readWait, when not zero, stands for checkedread.ReadWait, the
		// wait of a DICOMweb read past its bound; negative means none, so
		// a test of the bound is refused at once.
		readWait time.Duration
		// exportPage, when positive, stands for the rows of a page of a
		// bulk export, so a small tenant is read in several pages.
		exportPage int
		// sortRows, when positive, stands for the tenant's search.sort-rows,
		// whose least value is far more rows than a test archives.
		sortRows int64
		// sortRowsRead, when set, is told the search.sort-rows read for a
		// sorted search, so a test sees a tenant's own value reach it.
		sortRowsRead func(n int64)
		// probe, when set, stands for place.SystemProbe in the choice of a
		// free port.
		probe place.Probe
		// importRoots, when set, stands for the import roots an import
		// job's check reads (core.importRoots), so a test can hold the
		// check as a file system that does not answer.
		importRoots dirimport.Roots
		// importCheck, when not zero, stands for importCheckTimeout.
		importCheck time.Duration
		// summarySend, when set, is the error an export's summary meets
		// in place of its Send, after the data was streamed.
		summarySend error
		// backupDatabase, when set, stands for each database a backup
		// reads, given the tenant's name ("" for the master) and the
		// database, so a test can hold a read transaction open or fail
		// one part way.
		backupDatabase func(tenantName string, db snapshot.Database) snapshot.Database
		// directoryProbe, when not zero, stands for directoryProbeTimeout.
		directoryProbe time.Duration
		// backupLimit, when not zero, stands for backup.max-duration.
		backupLimit time.Duration
		// beforeLinkCheck, when set, runs just before an answer by a study
		// link is judged for its first byte, so a test can end the link
		// while the answer is planned.
		beforeLinkCheck func()
		// linkLookupFails, when set, is the error each later check of a
		// study link meets, when it returns one, instead of the database's
		// answer.
		linkLookupFails func() error
		// recheck, when not zero, stands for RecheckInterval in watchKey.
		recheck time.Duration
		// layoutBuilt, when set, is told each time a package part's layout
		// is built, so a test sees a cached layout reused.
		layoutBuilt func()
		// packageRead, when set, runs before each read of a package member's
		// bytes from the storage, with the request's context, so a test can
		// hold a transfer open while it changes the package.
		packageRead func(ctx context.Context)
		// packageLookupFails, when set, is the error each check of a
		// package during its transfer meets instead of the database's
		// answer, so a test can make the lookup fail as a passing fault.
		packageLookupFails func() error
		// crcFilled, when set, is told each time a ZIP's plan reads an
		// instance for its CRC-32.
		crcFilled func()
		// seriesFromCatalog, when set, serves a search of series by the
		// keys the catalog also holds (modality, description, number) from
		// the catalog's lists, as the search tables did not exist, so a test
		// compares the two paths.
		seriesFromCatalog bool
		// guarding, when set, runs as the guard of a delete that lifts
		// retention, or of a clock's confirmation on the installation,
		// begins: inside the change's transaction, after the request was
		// let in, so a test can change the caller's grants between.
		guarding func()
		// maxAnswer, when positive, stands for webMaxAnswer, so a test
		// meets the bound of a DICOMweb answer with small instances.
		maxAnswer int64
		// maxPassed, when positive, stands for webMaxPassed, so a test
		// meets the bound on rows a search passes over with a few rows.
		maxPassed int
		// resultMade, when set, runs as each result of a DICOMweb search
		// is made, before it is written, so a test counts how many a
		// search has made while its client waits.
		resultMade func()
		// decodeWait, when positive, stands for decodeWait, so a test
		// meets the bound of a DICOMweb read's wait for a place among the
		// server's transcodes without waiting it out.
		decodeWait time.Duration
	}
}

// decision returns the request's Decision. A request without one reached the
// handler without the server's check: it is refused as INTERNAL, logged, and
// never decided here (doc.go, "What this package must never do").
func (c *core) decision(ctx context.Context, procedure string) (access.Decision, error) {
	if d, ok := DecisionFrom(ctx); ok {
		return d, nil
	}
	requestID := ""
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		requestID = info.ResponseHeader().Get(RequestIDHeader)
	}
	c.log.Error("api: a request reached its handler without an access decision and was refused",
		"method", procedure, "request_id", requestID)
	return access.Decision{}, codes.Ensure(connect.NewError(connect.CodeInternal, internalMessage))
}

// changing returns the Decision of a request that changes something, after
// the access package has checked the caller's key again (access.Confirm),
// before the handler validates the request or reads anything it names. So a
// key that lapsed since the check is answered UNAUTHENTICATED or
// PERMISSION_DENIED whatever it asked, as the contract's order of checks
// says, and never told whether what it named exists or whether its request
// was valid. The change itself checks the key again in its transaction. A
// refusal is recorded by the access package.
func (c *core) changing(ctx context.Context, procedure string) (access.Decision, error) {
	d, err := c.decision(ctx, procedure)
	if err != nil {
		return d, err
	}
	if d, err = c.access.Confirm(ctx, d); err != nil {
		return d, c.toAPI(d, err)
	}
	return d, nil
}
