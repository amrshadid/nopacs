// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/clock"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/deidjob"
	"github.com/amrshadid/nopacs/internal/dirimport"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/events"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/obs"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/receive/stow"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/scrub"
	"github.com/amrshadid/nopacs/internal/send"
	"github.com/amrshadid/nopacs/internal/server"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/snapshot"
)

// The tenant registry's settings in serve. They are constants, not flags:
// none is something an operator has a reason to change yet, and each is sized
// so a dead database costs seconds, not minutes, while a slow but working one
// is not called dead. A flag can be added when a measured need shows.
const (
	// TenantCheckInterval is how often every tenant is checked, and the
	// registry reconciled with the master's list: 30 seconds, so a tenant
	// whose database comes back is served again within half a minute, at
	// the cost of one ping per tenant per interval.
	TenantCheckInterval = 30 * time.Second
	// TenantOpenTimeout bounds one tenant's open and ping: 10 seconds, ample
	// for a SQLite file or a reachable Postgres server, and the longest a
	// dead database delays the start of serve, since the tenants are opened
	// in parallel.
	TenantOpenTimeout = 10 * time.Second
	// DefaultMigrateTimeout bounds one tenant's migration, which begins once
	// its database answers: 30 minutes, for a file that rewrites a large
	// tenant's tables. The serve flag --migrate-timeout changes it. A tenant
	// migrating is shown upgrading and the others are served meanwhile.
	DefaultMigrateTimeout = 30 * time.Minute
	// TenantPingTimeout bounds one check of an open tenant: 2 seconds, so a
	// database that stops answering is seen within one interval and a ping
	// never holds a check round for long.
	TenantPingTimeout = 2 * time.Second
	// TenantMaxOpening is how many tenants are opened at once: 16, enough to
	// open a thousand SQLite tenants in a few seconds without opening them
	// all in the same instant, against the process's limit of open files
	// and a Postgres server's limit of connections.
	TenantMaxOpening = 16
	// tenantNamesTTL is how long the names behind the tenants-by-state
	// metric are kept before the master is read again (see stateCounts).
	tenantNamesTTL = 10 * time.Second
	// tenantNamesTimeout bounds that read, so a scrape never waits long on a
	// master that does not answer.
	tenantNamesTimeout = 2 * time.Second
)

// migrateTimeout returns the bound a tenant's migration runs under: the one
// given, or DefaultMigrateTimeout when none is.
func migrateTimeout(given time.Duration) time.Duration {
	if given > 0 {
		return given
	}
	return DefaultMigrateTimeout
}

// APIServices builds the API over an open installation: the tenant registry,
// with the SQLite and Postgres tenant drivers under the database types a
// tenant's row records, then the handlers of package internal/api.
//
// The registry is started before the server listens: Start opens every
// tenant in parallel, TenantMaxOpening at a time, each under
// TenantOpenTimeout, and returns once each is ready, unreachable or failed.
// So serve answers its first request with every tenant already tried once;
// a tenant whose database did not answer in time is unreachable, answers
// UNAVAILABLE to a request into it while the others are served, and is
// tried again each TenantCheckInterval. The alternative, listening first and
// opening behind, would answer a tenant that is fine as unavailable for the
// first seconds of every start, and would let a creation race the start's
// own reading of the tenants.
func APIServices(d Deps) (Built, error) {
	// The senders are made after the registry and the receivers, which
	// tell them of a tenant let go and of a reception that may have made
	// forward jobs; until they are made there is nobody to tell.
	var sending atomic.Pointer[send.Supervisor]
	var deidJobs atomic.Pointer[deidjob.Supervisor]
	var scrubJobs atomic.Pointer[scrub.Supervisor]
	var importJobs atomic.Pointer[dirimport.Supervisor]
	var tenantJobs atomic.Pointer[tenantWork]
	pokeSenders := func(name string) {
		if s := sending.Load(); s != nil {
			s.Poke(name)
		}
	}
	installationID, err := installation.ReadInstallationID(d.DataDir)
	if err != nil {
		return Built{}, err
	}
	// The owner record of each of a tenant's storages is read when the
	// tenant opens and at each of the registry's checks; one that names
	// another installation, tenant or a later generation fences the tenant.
	// One record, for the whole server, of the storages whose crash
	// leftovers its first open removed, shared by every store it opens to
	// write (the owner records', the pipelines', the corrections', a
	// storage test's), so no later store removes the work in progress of
	// one already writing there.
	cleanups := &place.Cleanups{}
	// The liveness records of the storages each passing check leaves, which
	// its own timer renews (a runner below), whatever the checks do.
	alive := backup.NewAlive(clock.Now, d.Log)
	// Set when a step of the stop before the liveness records' last write
	// fails to end, so they are not marked stopped (noteStop).
	unclean := &atomic.Bool{}
	ownerCheck := backup.OwnerCheck{Installation: installationID, Keys: d.Keys, Alive: alive,
		Opener: place.Opener{Values: settingvalue.Reader{Master: d.Master}, Keys: d.Keys, StaleUploadAge: -1, Cleanups: cleanups}}
	reg, err := registry.New(registry.Config{
		// A tenant a check fences stops its background work at once, not at
		// the work's next reading of the tenants.
		Fence: fenceNotice(ownerCheck.Fence, func(name string) {
			if s := tenantJobs.Load(); s != nil {
				s.Fenced(name)
			}
		}),
		Master: d.Master,
		Keys:   d.Keys,
		Drivers: map[string]registry.Driver{
			driver.SQLiteDriver:   driver.SQLiteTenants{DataDir: d.DataDir},
			driver.PostgresDriver: driver.PostgresTenants{},
		},
		Now:            clock.Now,
		Interval:       TenantCheckInterval,
		OpenTimeout:    TenantOpenTimeout,
		MigrateTimeout: migrateTimeout(d.MigrateTimeout),
		PingTimeout:    TenantPingTimeout,
		MaxOpening:     TenantMaxOpening,
		Log:            d.Log,
		NewID:          randid.ID,
		// A removed tenant's incoming area and TLS files stay, so a new
		// tenant of the same name is refused while they hold any
		// (tenantAreas).
		Areas: tenantAreas(d.DataDir),
		// A tenant let go stops its sends at once, not at the senders'
		// next reading of the tenants.
		Unregistered: func(name string) {
			// Nothing more is renewed in a tenant's places once it is let go.
			alive.ReleaseName(name)
			if s := sending.Load(); s != nil {
				s.TenantRemoved(name)
			}
			if s := deidJobs.Load(); s != nil {
				s.TenantRemoved(name)
			}
			if s := scrubJobs.Load(); s != nil {
				s.TenantRemoved(name)
			}
			if s := importJobs.Load(); s != nil {
				s.TenantRemoved(name)
			}
			if s := tenantJobs.Load(); s != nil {
				s.TenantRemoved(name)
			}
		},
	})
	if err != nil {
		return Built{}, err
	}
	if err := reg.Start(context.Background()); err != nil {
		closeRegistry(reg)
		return Built{}, err
	}
	// The supervisor runs every tenant's receivers and reception pipeline,
	// and answers each receiver's health. The removal of discarded and
	// rejected files is left to the handlers' defaults: nothing is removed
	// from the incoming area by a handler (the pipeline removes it at its
	// next start). A quarantined file's header is read through the pipeline
	// that owns the incoming area.
	// One broadcaster wakes the streams of a tenant after a commit that
	// wrote its events; its timer covers a wake missed.
	feeds, err := events.New(events.Config{})
	if err != nil {
		closeRegistry(reg)
		return Built{}, err
	}
	// The running stow receivers, which the supervisor starts and stops
	// and the STOW-RS route finds by the caller's key.
	stowReceivers := stow.NewDirectory()
	// One bound on de-identification's memory (deid.memory) for the whole
	// server: every tenant's reception pipeline and the API's trial runs
	// take from it.
	deidMemory := check.NewBudget(settingvalue.Reader{Master: d.Master}.DeidMemory, check.BoundInterval)
	// Each tenant's series locks, shared by its pipelines and its corrections
	// engine, and its running pipeline, which a replace makes its file
	// through.
	seriesLocks, pipes := &tenantSeriesLocks{}, &runningPipelines{}
	// Each tenant's background work that keeps its copies whole, and the
	// switcher whose gate every write to a primary asks: made before the
	// reception, whose pipelines ask the gate, and the corrections, whose
	// purges do. One lock per tenant serializes every advance of its owner
	// records (an export's, a reclaim's, a switch's).
	owners := &ownerLocks{}
	work, err := newTenantWork(d, reg, cleanups, installationID, owners)
	if err != nil {
		_ = feeds.Close()
		closeRegistry(reg)
		return Built{}, err
	}
	work.wakeFeed = feeds.Wake
	tenantJobs.Store(work)
	// The time of the last backup that ended whole, read from the master's
	// audit log, for the metrics.
	backups := &backupWatch{master: d.Master, log: d.Log, now: clock.Now, longest: settingvalue.Reader{Master: d.Master}.BackupMaxDuration}
	// The senders, the receivers' retrieves and the API read archived bytes
	// under one count of reads open, so one bound covers them all.
	reads := &checkedread.Slots{Limits: readLimits(settingvalue.Reader{Master: d.Master}, time.Now),
		Decodes: transcodeLimits(settingvalue.Reader{Master: d.Master}, time.Now)}
	// The reads a replica served because a primary could not, for the
	// metrics, counted by the API, the senders and the deid jobs alike, and
	// warned of in the server's log at most once a minute a primary storage.
	readCounts := &checkedread.Counts{Log: d.Log}
	sup, err := newReception(d, reg, feeds.Wake, pokeSenders, stowReceivers, deidMemory, seriesLocks, pipes, cleanups, work,
		qrWiring{d: d, reg: reg, reads: reads, counts: readCounts, senders: &sending})
	if err != nil {
		_ = feeds.Close()
		closeRegistry(reg)
		return Built{}, err
	}
	// Every tenant's corrections engine, and the pass that takes up what a
	// stop left and purges what is due.
	engines, err := newCorrections(d, reg, sup, seriesLocks, cleanups, work, deidMemory)
	if err != nil {
		_ = feeds.Close()
		closeRegistry(reg)
		return Built{}, err
	}
	work.setEngines(engines)
	// The transfers copy into other tenants through their running pipelines,
	// reading under the same bound on reads open.
	work.setTransferDeps(pipes, reads, readCounts)
	senders, err := newSending(d, reg, feeds.Wake, reads, readCounts)
	if err != nil {
		_ = feeds.Close()
		closeRegistry(reg)
		return Built{}, err
	}
	sending.Store(senders)
	// The retrieves pull studies from the tenants' nodes through the
	// senders' connections and land them through the running pipelines.
	work.setRetrieveDeps(pipes, senders)
	// The deid jobs, which read archived bytes under the same count.
	deids, err := newDeidJobs(d, reg, feeds.Wake, reads, readCounts, deidMemory, work.deidRevisions)
	if err != nil {
		_ = feeds.Close()
		closeRegistry(reg)
		return Built{}, err
	}
	deidJobs.Store(deids)
	// The scrubs, which read archived bytes under the same count.
	scrubs, err := newScrubs(d, reg, feeds.Wake, reads)
	if err != nil {
		_ = feeds.Close()
		closeRegistry(reg)
		return Built{}, err
	}
	scrubJobs.Store(scrubs)
	// The rebuilds, which read the storages' meta/ trees and write each
	// tenant's shadow catalog.
	rebuilds, err := newRebuilds(d, reg, feeds.Wake, handoffs{sup: sup, engines: engines, locks: owners, work: work})
	if err != nil {
		_ = feeds.Close()
		closeRegistry(reg)
		return Built{}, err
	}
	// The import units, which hand files to the tenants' reception
	// pipelines the supervisor runs.
	imports, err := newImports(d, reg, sup, feeds.Wake)
	if err != nil {
		_ = feeds.Close()
		closeRegistry(reg)
		return Built{}, err
	}
	importJobs.Store(imports)
	// The webhooks, which deliver each tenant's events to the platforms it
	// names.
	hooks, err := newWebhooks(d, reg, feeds.Wake)
	if err != nil {
		_ = feeds.Close()
		closeRegistry(reg)
		return Built{}, err
	}
	// The sealing pass of every audit log.
	sealer, err := newSealer(d, reg)
	if err != nil {
		_ = feeds.Close()
		closeRegistry(reg)
		return Built{}, err
	}
	// The backups the server makes by itself, which share the one place for
	// a backup or an export with the API's.
	masterDB, _ := d.Master.(snapshot.Database)
	slot := &backup.Slot{}
	scheduled := &backupSchedule{master: d.Master, values: settingvalue.Reader{Master: d.Master}, guarded: importGuarded(d.DataDir),
		staging: filepath.Join(d.DataDir, backupStagingDir), log: d.Log, now: clock.Now, newID: randid.ID,
		maker: backup.Maker{Installation: installationID, Keys: d.Keys, Master: masterDB,
			Tenants: func(ctx context.Context) ([]backup.Database, error) {
				return backup.RunningTenants(ctx, d.Master, reg.Reader)
			},
			MaxDuration: settingvalue.Reader{Master: d.Master}.BackupMaxDuration, SealPause: sealer.Pause, Slot: slot, Now: clock.Now}}
	h, err := api.New(api.Config{Access: d.Access, Registry: reg, Master: d.Master, NewID: randid.ID, Log: d.Log, Keys: d.Keys, Now: clock.Now,
		Receivers: receiverHealth{sup}, Live: receiverHealth{sup}, Feeds: feeds, Incoming: pipelineDecisions{sup}, Headers: heldHeaders{sup}, HeldFiles: heldHeaders{sup}, STOW: stowReceivers,
		Reads: reads, ReadCounts: readCounts, SenderHealths: senderHealths{s: senders, deid: deids, scrub: scrubs, imports: imports, rebuilds: rebuilds, work: work}, SenderTests: senderTests{senders}, DeidMemory: deidMemory,
		Installation: installationID, ImportGuarded: importGuarded(d.DataDir), Corrections: engines, ReplaceSources: pipes,
		Handoffs: handoffs{sup: sup, engines: engines, owners: ownerCheck, locks: owners, work: work, sealer: sealer}, StorageCleanups: cleanups, SealPause: sealer.Pause, BackupSlot: slot,
		Holds:      work.HoldWriter,
		BackupRuns: scheduled,
		Webhooks:   webhookDeliveries{hooks},
		Nodes:      nodeClients{s: senders, keys: d.Keys, log: d.Log},
		Blocks:     apiBlocks(d.Blocks),
		TLSDir:     func(tenantName string) string { return installation.TLSDir(d.DataDir, tenantName) },
		// A switch request runs through the tenant's switcher, made when
		// its reception pipeline starts; none yet is answered as the
		// server not ready for it, never as a nil switcher.
		Switches: api.SwitchesFunc(func(ctx context.Context, name string) (api.Switcher, error) {
			sw, err := work.Switcher(ctx, name)
			if err != nil {
				return nil, err
			}
			if sw == nil {
				return nil, fault.New(fault.Unavailable, "the server runs no switch of the tenant's storages now")
			}
			return sw, nil
		}),
		StorageReports: newStorageReports(d.Master, reg, settingvalue.Reader{Master: d.Master}, d.Keys, clock.Now)})
	if err != nil {
		closeRegistry(reg)
		return Built{}, err
	}
	counts := &stateCounts{master: d.Master, registry: reg, now: clock.Now}
	return Built{
		Register:       h.Register,
		Methods:        api.Methods{},
		WithDecision:   api.WithDecision,
		Registry:       reg,
		TenantsByState: counts.byState,
		// A tenant's networks live in its own database; each answer is kept
		// a few seconds, so a request into a tenant does not read it. The
		// rule is read through Reader: it guards every request, so a moved
		// or fenced tenant still applies its rule, and a request the rule
		// lets through is refused afterward with the tenant's state
		// (FAILED_PRECONDITION, TENANT_MOVED for a change, TENANT_FENCED for
		// a change or a read of a fenced tenant's data), never failed as an
		// internal error by the check.
		TenantNetworks: access.CachedTenantNetworks(func(ctx context.Context, t access.TenantRef) (settings.Networks, error) {
			st, err := reg.Reader(t.Name)
			if err != nil {
				return nil, err
			}
			return settingvalue.Reader{Master: d.Master}.OnTenant(st).TenantNetworks(ctx)
		}, tenantNetworksRefresh, time.Now),
		// The download of an instance over plain HTTP, and a tenant's
		// DICOMweb services (QIDO-RS, WADO-RS) on one route for their
		// subtree, each checked and audited as every route is.
		PatternRoutes: []server.PatternRoute{
			// The download also takes a download link in place of a key.
			{Pattern: api.DownloadPattern, Need: api.DownloadNeed, Handler: h.Download, Links: true},
			// A download package's link: no key, the token in the path is
			// looked up at every request and acts for the key that made it.
			// A download resumed while the tenant is briefly away is told so.
			{Pattern: api.PackagePattern, Need: api.PackageNeed, Handler: h.PackageLink, Token: h.PackageToken, Shaped: api.PackageLinkShaped, RetryLookup: true},
			// The bulk export of catalog and search values.
			{Pattern: api.ExportPattern, Need: api.ExportNeed, Handler: h.Export},
			// The DICOMweb reads also take a study link's token as the
			// bearer token, and, for a viewer that can send no header, in
			// the path of a root of the link's own: both answer the link's
			// one study. A store, on the next line, takes keys alone.
			{Pattern: api.DICOMwebPattern, Need: api.DICOMwebNeed, Handler: h.DICOMweb, Bearer: h.StudyLinkBearer, Shaped: api.StudyLinkShaped},
			{Pattern: api.StudyLinkPattern, Need: api.DICOMwebNeed, Handler: h.DICOMweb, Token: h.StudyLinkToken, Shaped: api.StudyLinkShaped},
			// The URI service (WADO-URI) reads one instance as the DICOMweb
			// reads do, and takes a study link the same two ways.
			{Pattern: api.WADOURIPattern, Need: api.WADOURINeed, Handler: h.WADOURI, Bearer: h.WADOURIBearer, Shaped: api.StudyLinkShaped},
			{Pattern: api.StudyLinkWADOURIPattern, Need: api.WADOURINeed, Handler: h.WADOURI, Token: h.StudyLinkWADOURIToken, Shaped: api.StudyLinkShaped},
			// STOW-RS, a POST on the same subtree, served by the tenant's
			// stow receiver that lists the caller's key.
			{Pattern: api.STOWPattern, Need: api.STOWNeed, Handler: h.STOW},
		},
		LongMethods: longMethods(),
		// Stopped last first: the event keeper, the webhooks (a delivery in
		// flight cut, and delivered again after a start), the imports (each
		// finishing the file it hands in), the scrubs, the deid jobs and the senders
		// (each giving its unit back), then the receivers and pipelines,
		// then each tenant's background work and switches (a switch before
		// its swap refused, once no pipeline writes), then the backup being
		// made by the server itself (recorded interrupted), then the sealing
		// pass's timer, then the renewal of the storages' liveness records
		// (kept to the last, since the server writes until then), then the
		// feeds. The corrections'
		// engines start with them but stop after the drain (AfterDrain).
		Reception: noteStop{failed: unclean, r: runners{closer{feeds}, alive.Renewer(servedTenant(reg)), sealer, backups, scheduled, work, sup, startOnly{engines}, senders, deids, scrubs, rebuilds, imports, hooks, events.NewKeeper(events.KeeperConfig{
			Tenants: keptFeeds{tenants: registryTenants{master: d.Master, registry: reg}, registry: reg, values: settingvalue.Reader{Master: d.Master}},
			Logger:  d.Log,
		}),
			// The bound of the text lists' cache (deid.list-cache-bytes),
			// read live.
			&listCacheBound{read: settingvalue.Reader{Master: d.Master}.ListCacheBytes, log: d.Log},
			// The storage commitment requests no receiver serves, ended.
			&commitmentSweeper{tenants: registryTenants{master: d.Master, registry: reg}, registry: reg, log: d.Log},
			&packageSweeper{tenants: registryTenants{master: d.Master, registry: reg}, registry: reg, log: d.Log},
			// The installation's own feed: the tenants' changes of
			// configuration copied in, the keys expired told, and its
			// retention kept.
			installationRunners(d, reg, feeds)}},
		// Once the server has drained its requests: the corrections' pass
		// and background work (each at its next step), whose storages a
		// request in flight may still write through, so they are closed only
		// once no request holds them; then the audit's last pass, which seals
		// the entries the requests and the engines wrote.
		// The confirms of reads' damage still running are ended and waited
		// for while the tenants' databases are open, then the audit's last
		// seal.
		// The storages' liveness records are marked stopped first, once no
		// request writes, so a restore after this clean stop does not wait.
		// They are left running when a stop before (the reception's, the
		// engines') did not end within its bound, since its work may still
		// write.
		AfterDrain: stopThen(noteStop{r: engines, failed: unclean}, func(ctx context.Context) error {
			return errors.Join(alive.Stop(ctx, !unclean.Load()), readCounts.Stop(ctx), sealer.Last(ctx))
		}),
		Counters: func() []obs.Counter {
			return append(append(append(sealCounters(sealer.Stats()), readCounters(readCounts)...), operationsCounters(pipes, &work.ops, d.Master)...),
				scheduled.counters()...)
		},
		Gauges: func() []obs.Gauge {
			return append(append(sealGauges(sealer.Stats(), time.Now()), copyGauges(work, scrubs)...),
				append(work.ops.gauges(d.Master), operationsGauges(incomingUsage(d.DataDir), backups)...)...)
		},
	}, nil
}

// servedTenant answers, for the renewal of the storages' liveness records,
// whether the tenant named name is open and served (ready, or moved and
// still read), its id, and whether the registry knows it, from the registry's view
// alone: it reads no database and takes no tenant's lock, so a renewal
// never waits for a check, an open or a creation.
func servedTenant(reg *registry.Registry) backup.AliveServed {
	return func(name string) (bool, string, bool) {
		id, known := reg.ID(name)
		s, ok := reg.State(name)
		return ok && (s.State == master.StateReady || s.State == master.StateMoved), id, known && ok
	}
}

// noteStop is a runner whose stop is noted in failed when it returns an
// error (a step that did not end within its bound): the server's last step
// then leaves its storages' liveness records running, since that step's
// work may still write (backup.Alive.Stop).
type noteStop struct {
	r      Runner
	failed *atomic.Bool
}

// Start starts the runner.
func (n noteStop) Start(ctx context.Context) error { return n.r.Start(ctx) }

// Stop stops the runner and notes a failure.
func (n noteStop) Stop(ctx context.Context) error {
	err := n.r.Stop(ctx)
	if err != nil {
		n.failed.Store(true)
	}
	return err
}

// closeRegistry closes a registry that will not be served, within the
// server's close deadline.
func closeRegistry(reg *registry.Registry) {
	ctx, cancel := context.WithTimeout(context.Background(), server.DefaultClose)
	defer cancel()
	_ = reg.Close(ctx)
}

// stateCounts counts the tenants in each state for /metrics. A tenant's
// state is the registry's current view, which costs no database read; only
// the names come from the master, since the registry does not list its
// tenants. They are read with one paged listing at most every
// tenantNamesTTL, so a scrape every few seconds costs the master nothing
// most of the time; a tenant created or removed shows within that time. A
// tenant the registry does not hold yet counts in the master's state.
type stateCounts struct {
	master   master.Store
	registry *registry.Registry
	now      func() time.Time

	mu    sync.Mutex
	rows  []master.Tenant
	until time.Time
}

// byState returns how many tenants are in each state.
func (s *stateCounts) byState() map[string]int {
	rows := s.names()
	out := make(map[string]int, 4)
	for _, row := range rows {
		state := row.State
		if v, ok := s.registry.State(row.Name); ok {
			state = v.State
		}
		out[string(state)]++
	}
	return out
}

// names returns the tenants as last read from the master, reading them
// again when the copy is older than tenantNamesTTL. A read that fails keeps
// the last copy, so a master that does not answer leaves the counts as they
// were rather than empty.
func (s *stateCounts) names() []master.Tenant {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if now.Before(s.until) {
		return s.rows
	}
	ctx, cancel := context.WithTimeout(context.Background(), tenantNamesTimeout)
	defer cancel()
	var rows []master.Tenant
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		batch, next, err := s.master.ListTenants(ctx, page)
		if err != nil {
			return s.rows
		}
		rows = append(rows, batch...)
		if next == "" {
			break
		}
		page.Cursor = next
	}
	s.rows, s.until = rows, now.Add(tenantNamesTTL)
	return rows
}

// tenantAreas returns, for the data directory dataDir, the directories the
// server keeps for a tenant by its name beside its database, which a
// tenant's creation and an import check to hold no file (registry.Areas):
// the incoming area, whose files a new tenant's reception would take up as
// its own (a landed file) or clear away (a quarantined one), and the TLS
// directory, whose certificates and private keys a new tenant's receivers
// and senders would present to the removed tenant's partners.
func tenantAreas(dataDir string) func(name string) []registry.Area {
	return func(name string) []registry.Area {
		return []registry.Area{
			{Dir: filepath.Join(dataDir, IncomingDirName, name),
				Holds: "files a removed tenant of that name received or quarantined (its incoming area)"},
			{Dir: installation.TLSDir(dataDir, name),
				Holds: "a removed tenant's TLS credentials (the certificates and private keys its receivers and senders present)",
				Note:  "to give them to the new tenant on purpose, move them back once it is made"},
		}
	}
}

// apiBlocks returns b as the API's Blocks, or nil for none, so a missing
// table reaches the API as no tables at all and never as a nil pointer
// inside an interface.
func apiBlocks(b *server.Blocks) api.Blocks {
	if b == nil {
		return nil
	}
	return b
}

// longMethods are the calls no default deadline applies to.
//
// No deadline applies to a read of a patient's instances, whose
// stream may take hours; a client that stops reading is cut by the
// server's stall bound instead. DICOMweb's one route carries both
// retrieval, which may stream a whole study, and search, which is
// bounded by its own row limits, so the route is long as a whole.
// A store by STOW-RS may send a whole study in one request; a client
// that stops sending is cut by the receiver's read stall bound.
// An export of a long audit log, a tenant's export and a backup
// stream for as long as they take, as their contract says when the
// client sends no deadline; a backup's client that stops reading is
// cut by the stall bound, which ends the read transactions it held.
// A watch of the event feed has no deadline when its client sends
// none, as its contract says: under the 30-second default every
// follower was cut and logged as failed twice a minute. What bounds
// it is the feed's count of streams (per caller and in all) and the
// check of its key, made again every 15 seconds; the stall bound
// cuts a client that stops reading only once its buffers are full,
// which a quiet feed's keep-alives take hours to do. Like every long
// method it is sent uncompressed.
// A switch of a storage waits for its drain, bounded by its own
// drain_timeout (an hour at most) and each write after it by 30 seconds, as
// its contract says no deadline is applied: under the 30-second default a
// drain longer than that answered a deadline while the switch ran on.
func longMethods() []string {
	return []string{nopacsv1connect.DataServiceReadFilesProcedure, api.DownloadPattern, api.PackagePattern, api.DICOMwebPattern, api.StudyLinkPattern, api.WADOURIPattern, api.StudyLinkWADOURIPattern, api.STOWPattern, api.ExportPattern,
		nopacsv1connect.MonitorServiceWatchProcedure,
		nopacsv1connect.AuditSealServiceExportAuditProcedure, nopacsv1connect.BackupServiceExportTenantProcedure,
		nopacsv1connect.BackupServiceCreateBackupProcedure,
		nopacsv1connect.ReplicaServiceSwitchStorageProcedure}
}
