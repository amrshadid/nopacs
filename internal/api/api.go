// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"log/slog"
	"time"

	connect "connectrpc.com/connect/v2"

	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/holds"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/receive/stow"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/secret"
)

// RequestIDHeader is the response header that carries the request's id
// (access.proto, "The request id"). The server sets it; a handler that has no
// Decision reads it back to name the request in its log line.
const RequestIDHeader = "Nopacs-Request-Id"

// internalMessage is the whole message of every INTERNAL answer: the contract
// says it tells nothing about the cause, which is in the log.
const internalMessage = "internal error"

// Config is what New needs. Access, Registry, Master, NewID and Keys are
// required; every other field has a default.
type Config struct {
	// Access is the access package: keys and grants are changed through it,
	// and reads are recorded through its audit writer.
	Access *access.Access
	// Registry holds every tenant's store; tenants are created and removed
	// through it. It seals a tenant's database address with the key file it
	// was given, so this package needs no key file of its own.
	Registry *registry.Registry
	// Master is the master database: tenants, the installation's settings and
	// its audit log are read from it.
	Master master.Store
	// NewID makes a new tenant's id: 1 to 64 of A-Z, a-z, 0-9, "_" and "-",
	// unique among tenants.
	NewID func() string
	// Log receives a line for each internal fault, with the request's id and
	// its cause, and for each read whose audit entry the tenant's log
	// refused. Nil discards.
	Log *slog.Logger
	// Settings is the list of settings the server knows. Nil is
	// settings.MustBuiltin(), the list the binary ships; a test passes a
	// table with definitions of its own added, so no setting made for tests
	// ships.
	Settings *settings.Table
	// Keys is the installation key file. An S3 storage's secret access key
	// is sealed with it, bound to the storage, before it reaches the
	// tenant's store, and opened with it only to test the storage.
	Keys *secret.Keys
	// Now is the server's clock, which the time of every change made
	// through the tenant's store is read from. Nil is time.Now.
	Now func() time.Time
	// Receivers answers a receiver's health. Nil answers every receiver
	// down, as a server that runs none (notStarted).
	Receivers Receivers
	// TLSDir returns a tenant's TLS directory, where its receivers' TLS
	// files are, for the check of a receiver before it is saved. Nil
	// answers that check failed: the server cannot read the files.
	TLSDir func(tenantName string) string
	// Incoming removes files from the incoming area after a discard or a
	// rejection is recorded. Nil removes nothing and leaves them to the
	// reception pipeline (leaveForPipeline).
	Incoming Incoming
	// Headers reads a quarantined file's header. Nil reads none (noHeaders).
	Headers Headers
	// HeldFiles reads a quarantined file's bytes for a trial run of a
	// profile. Nil reads none (noHeldFiles).
	HeldFiles HeldFiles
	// Live answers what the server holds in memory of a tenant, for a
	// status. Nil holds nothing (noLive).
	Live Live
	// Feeds streams tenants' events for Watch. Nil answers every Watch
	// unavailable.
	Feeds Feeds
	// SenderHealths answers a sender's health, and is told when a tenant's
	// senders change if it implements SenderChanges. Nil answers every
	// sender down when disabled and unknown otherwise, as a server that
	// sends nothing yet (unknownSenders).
	SenderHealths SenderHealths
	// SenderTests tries a sender's peer for TestSender. Nil answers every
	// test unavailable (noSenderTests).
	SenderTests SenderTester
	// STOW finds the running stow receiver that takes a key's STOW-RS
	// requests. Nil takes none: every such request is refused.
	STOW *stow.Directory
	// Reads counts the reads of archived bytes open in the server, shared
	// with the senders, so one bound (checkedread.MaxServerReads) covers
	// the API's streams and downloads and the instances senders read. Nil
	// gives the API a count of its own.
	Reads *checkedread.Slots
	// ReadCounts counts the reads of archived bytes a replica served
	// because the primary could not, for the server's metrics, shared
	// with the senders and deid jobs. Nil counts nothing.
	ReadCounts *checkedread.Counts
	// DeidMemory is the server's bound on de-identification's memory
	// (deid.memory), shared with the reception pipelines and the deid
	// jobs, which a trial run takes its copies of a file from. Nil gives
	// the API a bound of its own at deid.memory.
	DeidMemory check.Memory
	// Installation is the installation's id, which every audit checkpoint
	// it signs names. Empty answers every AuditSealService call as an
	// internal fault: a server always has one.
	Installation string
	// ImportGuarded are the server's own directories no import root may
	// be, contain or lie inside: its data directory, its incoming area and
	// the directory of its key file (place.CheckImportRoots). Nil guards
	// none beyond the storage roots and the other import roots.
	ImportGuarded []string
	// Corrections holds every tenant's corrections engine, which
	// CorrectionService's changes act through, and runs what they leave to
	// the background. Nil answers each change of a correction unavailable;
	// the reads of corrections need none.
	Corrections *correct.Engines
	// ReplaceSources makes the file a replace puts from a held quarantined
	// file. Nil answers every replace unavailable (noReplaceSources).
	ReplaceSources ReplaceSources
	// Handoffs drains a tenant's writers for an export and checks its
	// owner records for a reclaim. Nil answers both unavailable.
	Handoffs Handoffs
	// StorageCleanups is the server's one record of the storages whose
	// crash leftovers its first open removed (place.Cleanups), shared with
	// every store the server opens to write, so a storage test opened
	// after one never removes another's work in progress. Nil gives the
	// API a record of its own, for a server that opens no other store.
	StorageCleanups *place.Cleanups
	// SealPause keeps the audit's sealing pass from sealing while a backup
	// reads the databases one after another, and returns what lets it seal
	// again, or an error when ctx ends before a running pass does
	// (auditseal.Sealer.Pause). Nil for a server that seals nothing.
	SealPause func(ctx context.Context) (resume func(), err error)
	// BackupSlot is the server's one place for a backup or an export, shared
	// with the backups the server makes by itself. Nil gives the API one of
	// its own, for a server that makes none.
	BackupSlot *backup.Slot
	// BackupRuns begins the backups RunBackup asks for into the backup
	// directory. Nil answers each unavailable.
	BackupRuns BackupStarter
	// Switches finds the switch runner of a tenant (storageswitch.Switcher),
	// which SwitchStorage previews, starts and waits for. Nil answers every
	// switch unavailable.
	Switches Switches
	// StorageReports answers what the server learned of a storage when it
	// opened it (its encryption at rest) and its scrub coverage, for a
	// status. Nil leaves both out: an S3 storage's encryption answered
	// unknown, a directory's what its admin declared, and no coverage.
	StorageReports StorageReports
	// Holds returns the hold writer of the tenant named (holds.Writer),
	// which PlaceHold and ReleaseHold act through, so a hold's record is on
	// every primary its target touches before its row commits. Nil answers
	// both unavailable.
	Holds func(ctx context.Context, tenant string) (*holds.Writer, error)
	// Webhooks is the part of the server that delivers webhooks, told of
	// each change of a tenant's webhooks and making TestWebhook's delivery.
	// Nil stores every change and answers every test unavailable
	// (noWebhooks).
	Webhooks WebhookDeliveries
	// Nodes reaches a tenant's nodes for NodeService's echoes, queries and
	// retrieves. Nil answers each of them unavailable (noNodes).
	Nodes NodeClients
	// Blocks is the server's blocks of failed calls, which ListBlocks and
	// LiftBlock read and end. Nil runs none (noBlocks).
	Blocks Blocks
}

// Handlers is the services of the contract this package serves, each an
// implementation of the generated Connect handler interface, ready to
// register on a connect.Server behind the server's access check.
type Handlers struct {
	// Tenants is TenantService.
	Tenants nopacsv1connect.TenantServiceHandler
	// Access is AccessService.
	Access nopacsv1connect.AccessServiceHandler
	// Settings is SettingsService.
	Settings nopacsv1connect.SettingsServiceHandler
	// Audit is AuditService.
	Audit nopacsv1connect.AuditServiceHandler
	// Storages is StorageService.
	Storages nopacsv1connect.StorageServiceHandler
	// Receivers is ReceiverService.
	Receivers nopacsv1connect.ReceiverServiceHandler
	// Receptions is ReceptionService.
	Receptions nopacsv1connect.ReceptionServiceHandler
	// Quarantine is QuarantineService.
	Quarantine nopacsv1connect.QuarantineServiceHandler
	// Monitor is MonitorService.
	Monitor nopacsv1connect.MonitorServiceHandler
	// Metadata is MetadataService.
	Metadata nopacsv1connect.MetadataServiceHandler
	// Catalog is CatalogService.
	Catalog nopacsv1connect.CatalogServiceHandler
	// Data is DataService.
	Data nopacsv1connect.DataServiceHandler
	// Senders is SenderService.
	Senders nopacsv1connect.SenderServiceHandler
	// Jobs is JobService.
	Jobs nopacsv1connect.JobServiceHandler
	// Profiles is ProfileService.
	Profiles nopacsv1connect.ProfileServiceHandler
	// Deid is DeidService.
	Deid nopacsv1connect.DeidServiceHandler
	// AuditSeal is AuditSealService.
	AuditSeal nopacsv1connect.AuditSealServiceHandler
	// Corrections is CorrectionService.
	Corrections nopacsv1connect.CorrectionServiceHandler
	// Backups is BackupService.
	Backups nopacsv1connect.BackupServiceHandler
	// Replicas is ReplicaService.
	Replicas nopacsv1connect.ReplicaServiceHandler
	// Retention is RetentionService.
	Retention nopacsv1connect.RetentionServiceHandler
	// Routes is RouteService.
	Routes nopacsv1connect.RouteServiceHandler
	// Transfers is TransferService.
	Transfers nopacsv1connect.TransferServiceHandler
	// Search is SearchService.
	Search nopacsv1connect.SearchServiceHandler
	// Webhooks is WebhookService.
	Webhooks nopacsv1connect.WebhookServiceHandler
	// Nodes is NodeService.
	Nodes nopacsv1connect.NodeServiceHandler
	// Worklist is WorklistService.
	Worklist nopacsv1connect.WorklistServiceHandler
	// Prepared is PreparedService.
	Prepared nopacsv1connect.PreparedServiceHandler
	// Topics is TopicService.
	Topics nopacsv1connect.TopicServiceHandler
	// Rejections is RejectionService.
	Rejections nopacsv1connect.RejectionServiceHandler
	// Downloads is DownloadService.
	Downloads nopacsv1connect.DownloadServiceHandler
	// StudyLinks is StudyLinkService.
	StudyLinks nopacsv1connect.StudyLinkServiceHandler
	// Datasets is DatasetService.
	Datasets nopacsv1connect.DatasetServiceHandler

	// c is what the services share, kept for the test seams
	// (export_test.go).
	c *core
}

// New returns the services over cfg. It fails as Internal when a required
// field is missing.
func New(cfg Config) (Handlers, error) {
	if cfg.Access == nil || cfg.Registry == nil || cfg.Master == nil || cfg.NewID == nil || cfg.Keys == nil {
		return Handlers{}, fault.New(fault.Internal, "api: the access package, the registry, the master, an id source and the installation key file are required")
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	known := cfg.Settings
	if known == nil {
		known = settings.MustBuiltin()
	}
	c := &core{
		access: cfg.Access, reg: cfg.Registry, master: cfg.Master, newID: cfg.NewID, log: log, settings: known,
		keys: cfg.Keys, now: cfg.Now, receivers: cfg.Receivers, incoming: cfg.Incoming, headers: cfg.Headers,
		live: cfg.Live, feeds: cfg.Feeds, stowReceivers: cfg.STOW, senders: cfg.SenderHealths, senderTests: cfg.SenderTests,
		reads: cfg.Reads, readCounts: cfg.ReadCounts, heldFiles: cfg.HeldFiles, trials: make(chan struct{}, MaxTrialsAtOnce), deidMemory: cfg.DeidMemory,
		installation: cfg.Installation, importGuarded: cfg.ImportGuarded, corrections: cfg.Corrections, replaceSources: cfg.ReplaceSources,
		handoffs: cfg.Handoffs, cleanups: cfg.StorageCleanups, sealPause: cfg.SealPause, exports: cfg.BackupSlot,
		switches: cfg.Switches, backupRuns: cfg.BackupRuns, storageReports: cfg.StorageReports, holds: cfg.Holds, webhooks: cfg.Webhooks,
		nodes: cfg.Nodes, tlsDir: cfg.TLSDir, blocks: cfg.Blocks,
		plans: &checkedread.Slots{Limits: func() (int, int) { return maxPlansPerCaller, maxPlansAtOnce }},
	}
	if c.exports == nil {
		c.exports = &backup.Slot{}
	}
	if c.webhooks == nil {
		c.webhooks = noWebhooks{}
	}
	if c.nodes == nil {
		c.nodes = noNodes{}
	}
	if c.blocks == nil {
		c.blocks = noBlocks{}
	}
	if c.cleanups == nil {
		c.cleanups = &place.Cleanups{}
	}
	if c.replaceSources == nil {
		c.replaceSources = noReplaceSources{}
	}
	if c.deidMemory == nil {
		c.deidMemory = check.NewBudget(c.values().DeidMemory, check.BoundInterval)
	}
	if c.heldFiles == nil {
		c.heldFiles = noHeldFiles{}
	}
	if c.reads == nil {
		c.reads = &checkedread.Slots{}
	}
	if c.live == nil {
		c.live = noLive{}
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.receivers == nil {
		c.receivers = notStarted{}
	}
	if c.senders == nil {
		c.senders = unknownSenders{}
	}
	if c.senderTests == nil {
		c.senderTests = noSenderTests{}
	}
	if c.incoming == nil {
		c.incoming = leaveForPipeline{}
	}
	if c.headers == nil {
		c.headers = noHeaders{}
	}
	return Handlers{
		Tenants:     tenantService{c},
		Access:      accessService{c},
		Settings:    settingsService{c},
		Audit:       auditService{c},
		Storages:    storageService{c},
		Receivers:   receiverService{c},
		Receptions:  receptionService{c},
		Quarantine:  quarantineService{c},
		Monitor:     monitorService{c},
		Metadata:    metadataService{c},
		Catalog:     catalogService{c},
		Data:        dataService{c},
		Senders:     senderService{c},
		Jobs:        jobService{c},
		Profiles:    profileService{c},
		Deid:        deidService{c},
		AuditSeal:   auditSealService{c},
		Corrections: correctionService{c},
		Backups:     backupService{c},
		Replicas:    replicaService{c: c},
		Retention:   retentionService{c: c},
		Routes:      routeService{c: c},
		Transfers:   transferService{c: c},
		Search:      searchService{c},
		Webhooks:    webhookService{c},
		Nodes:       nodeService{c},
		Worklist:    worklistService{c},
		Prepared:    preparedService{c},
		Topics:      topicService{c},
		Rejections:  rejectionService{c},
		Downloads:   downloadService{c},
		StudyLinks:  studyLinkService{c},
		Datasets:    datasetService{c},
		c:           c,
	}, nil
}

// Register registers the services on srv.
func (h Handlers) Register(srv *connect.Server) {
	nopacsv1connect.RegisterTenantServiceHandler(srv, h.Tenants)
	nopacsv1connect.RegisterAccessServiceHandler(srv, h.Access)
	nopacsv1connect.RegisterSettingsServiceHandler(srv, h.Settings)
	nopacsv1connect.RegisterAuditServiceHandler(srv, h.Audit)
	nopacsv1connect.RegisterStorageServiceHandler(srv, h.Storages)
	nopacsv1connect.RegisterReceiverServiceHandler(srv, h.Receivers)
	nopacsv1connect.RegisterReceptionServiceHandler(srv, h.Receptions)
	nopacsv1connect.RegisterQuarantineServiceHandler(srv, h.Quarantine)
	nopacsv1connect.RegisterMonitorServiceHandler(srv, h.Monitor)
	nopacsv1connect.RegisterMetadataServiceHandler(srv, h.Metadata)
	nopacsv1connect.RegisterCatalogServiceHandler(srv, h.Catalog)
	nopacsv1connect.RegisterDataServiceHandler(srv, h.Data)
	nopacsv1connect.RegisterSenderServiceHandler(srv, h.Senders)
	nopacsv1connect.RegisterJobServiceHandler(srv, h.Jobs)
	nopacsv1connect.RegisterProfileServiceHandler(srv, h.Profiles)
	nopacsv1connect.RegisterDeidServiceHandler(srv, h.Deid)
	nopacsv1connect.RegisterAuditSealServiceHandler(srv, h.AuditSeal)
	nopacsv1connect.RegisterCorrectionServiceHandler(srv, h.Corrections)
	nopacsv1connect.RegisterBackupServiceHandler(srv, h.Backups)
	nopacsv1connect.RegisterReplicaServiceHandler(srv, h.Replicas)
	nopacsv1connect.RegisterRetentionServiceHandler(srv, h.Retention)
	nopacsv1connect.RegisterRouteServiceHandler(srv, h.Routes)
	nopacsv1connect.RegisterTransferServiceHandler(srv, h.Transfers)
	nopacsv1connect.RegisterSearchServiceHandler(srv, h.Search)
	nopacsv1connect.RegisterWebhookServiceHandler(srv, h.Webhooks)
	nopacsv1connect.RegisterNodeServiceHandler(srv, h.Nodes)
	nopacsv1connect.RegisterWorklistServiceHandler(srv, h.Worklist)
	nopacsv1connect.RegisterPreparedServiceHandler(srv, h.Prepared)
	nopacsv1connect.RegisterTopicServiceHandler(srv, h.Topics)
	nopacsv1connect.RegisterRejectionServiceHandler(srv, h.Rejections)
	nopacsv1connect.RegisterDownloadServiceHandler(srv, h.Downloads)
	nopacsv1connect.RegisterStudyLinkServiceHandler(srv, h.StudyLinks)
	nopacsv1connect.RegisterDatasetServiceHandler(srv, h.Datasets)
}

// The reasons of the precondition kind a delete is refused with
// (access.proto), from fault's table of reasons.
const (
	reasonHeld             = fault.ReasonHeld
	reasonRetentionMinimum = fault.ReasonRetentionMinimum
	reasonNotDue           = fault.ReasonNotDue
)
