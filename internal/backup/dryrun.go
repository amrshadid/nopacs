// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/fileerr"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A dry run of a restore: what a restore of the backup would read and do
// with each storage's owner record, decided from the backup's own rows,
// with nothing written. No data directory is made, no database loaded, no
// owner record written; each storage is opened for reading only. A person
// about to restore on a machine that may still reach the live storages
// sees, before any record is taken, which place each storage would be read
// at and whose record is there.

// Plan is what a dry run of a restore found.
type Plan struct {
	// Installation is the backup's installation id, and BackupTime when
	// the backup was made.
	Installation string
	BackupTime   time.Time
	// Relocated are the places the restore would read at a copy given
	// instead of the place the backup names, as a restore's report names
	// them.
	Relocated []Relocated
	// ScheduleOff is the backup.interval the restore would set to 0, "" when
	// no backup is scheduled.
	ScheduleOff string
	// Tenants are each tenant's storages, in the backup's order.
	Tenants []TenantPlan
	// Refusal is why the restore would refuse, the error it would answer,
	// as text; "" when it would proceed.
	Refusal string
}

// TenantPlan is what a dry run found of one tenant.
type TenantPlan struct {
	// Tenant is the tenant's name, and ID its id.
	Tenant, ID string
	// Fenced is why the restore would leave the tenant fenced, not
	// reconciled: an owner record on one of its storages names another
	// installation. "" otherwise.
	Fenced string
	// Storages are its storages, in order of name.
	Storages []StoragePlan
}

// StoragePlan is what a dry run found of one storage.
type StoragePlan struct {
	// Storage is the storage's name, and Type its type.
	Storage string
	Type    tenant.StorageType
	// Place is where the restore would read it; Was where the backup names
	// it, when a copy is given instead ("" otherwise).
	Place, Was string
	// Answers is whether it opened and its owner record could be read;
	// Problem is why not, when it did not.
	Answers bool
	Problem string
	// Found is whether it holds an owner record; Owner is what the record
	// says, when it decoded, and OwnerUnreadable why it did not.
	Found           bool
	Owner           OwnerSeen
	OwnerUnreadable string
	// Held is the owner generation the backup's database holds for it, and
	// Pending whether it holds it marked pending.
	Held    int64
	Pending bool
	// Action is what the restore would do with it.
	Action Action
	// TakeAt is the owner generation it would take it over at, for
	// ActionTake; Why is the reason of a refusal or of a fence.
	TakeAt int64
	Why    string
	// AliveRun and AliveWritten are, for a storage the restore would take,
	// the run and time of its liveness record, of this installation and
	// tenant, whatever its time (the clocks need not agree): a server of
	// this installation may still write the storage, and the restore
	// would watch the record and refuse if it changes (watchAlive). Empty
	// otherwise; AliveProblem is why the record could not be read.
	AliveRun     string
	AliveWritten time.Time
	AliveProblem string
}

// OwnerSeen is an owner record as a dry run read it.
type OwnerSeen struct {
	Installation, Tenant string
	Generation           int64
}

// Action is what a restore would do with one storage.
type Action string

// What a restore would do with one storage.
const (
	// ActionTake is a storage whose owner record the restore would take
	// one generation further.
	ActionTake Action = "take"
	// ActionFence is the storage whose record names another installation:
	// the restore would leave it as it is and its tenant fenced.
	ActionFence Action = "fence"
	// ActionLeave is a storage of a tenant the restore would leave fenced
	// for another of its storages: left as it is.
	ActionLeave Action = "leave"
	// ActionRefuse is a storage the restore would refuse: it does not
	// answer, or its record names another tenant, a later generation, or
	// this installation without a MAC its key file makes.
	ActionRefuse Action = "refuse"
	// ActionNotReached is a storage the restore would not reach: it stops
	// before, at an earlier refusal.
	ActionNotReached Action = "not reached"
)

// staticValues answers the place settings from values held, not from a
// master database: a dry run has none.
type staticValues struct {
	roots     settings.DirectoryRoots
	endpoints settings.S3Endpoints
}

// DirectoryRoots implements place.Values.
func (v staticValues) DirectoryRoots(context.Context) (settings.DirectoryRoots, error) {
	return v.roots, nil
}

// S3Endpoints implements place.Values.
func (v staticValues) S3Endpoints(context.Context) (settings.S3Endpoints, error) {
	return v.endpoints, nil
}

// sealedSecrets hands back the sealed secret access keys read from the
// backup's rows of one tenant (place.Secrets).
type sealedSecrets map[string][]byte

// StorageSecret implements place.Secrets.
func (s sealedSecrets) StorageSecret(_ context.Context, name string) ([]byte, error) {
	b, ok := s[name]
	if !ok || len(b) == 0 {
		return nil, fault.New(fault.NotFound, "the backup holds no secret access key for the S3 storage "+name)
	}
	return b, nil
}

// DryRun reads the backup in cfg.File with cfg.Keys as Restore does and
// says, for each tenant and each storage, where the restore would read it,
// whether it answers, the owner record there, and what the restore would
// do with it, writing nothing. It applies the restore's refusals before
// any storage is read (a data directory not empty, a file that does not
// open or is an export, a schema this version does not restore, a
// relocation the backup does not fit, a master the key file does not
// open), each returned as the restore returns it with no plan. A storage
// the restore would refuse fills the plan and is returned as the error the
// restore would answer, so the exit status is the restore's for these
// checks. It opens none of the databases the restore loads and takes no
// lock, so a refusal that needs one (a Postgres master not empty or not
// answering, a lock another process holds, a tenant database that does not
// open, a setting the master refuses) is not met here; and it reads each
// storage's row from the backup's columns as stored, before the restore's
// migration runs over them.
func DryRun(ctx context.Context, cfg RestoreConfig) (Plan, error) {
	if cfg.Keys == nil || cfg.File == "" {
		return Plan{}, fault.New(fault.Internal, "backup: a dry run of a restore needs the file and the key file")
	}
	if cfg.DataDir != "" {
		if err := checkEmptyDir(cfg.DataDir, cfg.KeyFile); err != nil {
			return Plan{}, err
		}
	}
	f, err := os.Open(cfg.File) // #nosec G304 -- the file a person named on the command line.
	if err != nil {
		return Plan{}, fault.Wrap(fault.Invalid, err, "backup: the backup "+cfg.File+" cannot be opened"+fileerr.Why(err))
	}
	defer func() { _ = f.Close() }()
	v, err := Verify(f, cfg.Keys)
	if err != nil {
		return Plan{}, err
	}
	if v.Header.Format != Format {
		return Plan{}, fault.New(fault.Invalid, "backup: "+cfg.File+" is a tenant's export, not a backup; load it with nopacs-server tenant import")
	}
	if err := v.CheckVersions(); err != nil {
		return Plan{}, err
	}
	roots, endpoints, err := cfg.Relocation.check(v.places)
	if err != nil {
		return Plan{}, err
	}
	// The restore checks the master it loaded; its rows are in the backup.
	if v.places.installation != v.Header.Installation {
		return Plan{}, fault.New(fault.Invalid, "backup: the master database in the backup is not the installation its header names")
	}
	if v.places.keyCheck == "" {
		return Plan{}, fault.New(fault.Invalid, "backup: the master database in the backup has no key check")
	}
	if err := installation.CheckKeyFile(cfg.Keys, v.places.installation, v.places.keyCheck); err != nil {
		return Plan{}, err
	}
	wasRoots, _ := settings.ParseDirectoryRoots(v.places.roots)
	plan := Plan{Installation: v.Header.Installation, BackupTime: v.Header.Time}
	if v.places.interval != "0" {
		plan.ScheduleOff = v.places.interval
	}
	if !cfg.Relocation.IsZero() {
		for _, mv := range cfg.Relocation.Roots {
			old, _ := wasRoots.Lookup(mv.Name)
			plan.Relocated = append(plan.Relocated, Relocated{What: "root", Name: mv.Name, From: old.Path, To: mv.Path})
		}
		_, moved := cfg.Relocation.storageMoves(v.places)
		plan.Relocated = append(plan.Relocated, moved...)
	}
	moves, _ := cfg.Relocation.storageMoves(v.places)
	opener := place.Opener{Values: staticValues{roots: roots, endpoints: endpoints}, Keys: cfg.Keys, StaleUploadAge: -1}
	var refusal error
	for _, s := range v.Starts {
		if s.Database != DatabaseTenant {
			continue
		}
		tp := planTenant(ctx, cfg, opener, v, s.Tenant, s.TenantID, moves[s.Tenant], wasRoots, roots)
		if refusal == nil {
			refusal = tp.refusal
		} else {
			// The restore stops at the first refusal, before any tenant after
			// it is read.
			for i := range tp.Storages {
				tp.Storages[i].Action, tp.Storages[i].Why = ActionNotReached, ""
			}
			tp.Fenced = ""
		}
		plan.Tenants = append(plan.Tenants, tp.TenantPlan)
	}
	if refusal != nil {
		plan.Refusal = fault.Message(refusal)
	}
	return plan, refusal
}

// tenantPlanned is one tenant's plan and the error the restore would answer
// for it, nil when it would not refuse it.
type tenantPlanned struct {
	TenantPlan
	refusal error
}

// planTenant is DryRun for the tenant named name, whose id is id: each of
// its storages read and judged as claimOf judges it, in order of name. The
// first storage whose record names another installation leaves the tenant
// fenced and the storages after it unjudged, as claimOf returns there; the
// first other refusal is the tenant's refusal.
func planTenant(ctx context.Context, cfg RestoreConfig, opener place.Opener, v Verified, name, id string, moves map[string]storageMove,
	wasRoots, roots settings.DirectoryRoots) tenantPlanned {
	out := tenantPlanned{TenantPlan: TenantPlan{Tenant: name, ID: id}}
	storages := slices.Clone(v.places.storages[name])
	slices.SortFunc(storages, func(a, b tenant.Storage) int { return strings.Compare(a.Name, b.Name) })
	pt := place.Tenant{ID: id, Name: name, Secrets: sealedSecrets(v.places.secrets[name])}
	decided := false
	for _, s := range storages {
		was := s
		if mv, ok := moves[s.Name]; ok {
			s.S3.Endpoint, s.S3.Bucket = mv.endpointOr(s.S3.Endpoint), mv.bucketOr(s.S3.Bucket)
		}
		held := v.places.owners[name][s.Name]
		sp := StoragePlan{Storage: s.Name, Type: s.Type, Held: held.Generation, Pending: held.Pending}
		sp.Place, sp.Was = placeOf(name, s, roots, was, wasRoots)
		r, problem := readPlanned(ctx, opener, pt, s)
		if problem == nil {
			sp.Answers = true
			sp.Found = r.found
			if r.found && r.decodeErr != nil {
				sp.OwnerUnreadable = fault.Message(r.decodeErr)
			} else if r.found {
				sp.Owner = OwnerSeen{Installation: r.record.Installation, Tenant: r.record.Tenant, Generation: r.record.Generation}
			}
		} else {
			sp.Problem = fault.Message(problem)
		}
		switch {
		case decided:
			sp.Action = ActionLeave
			if out.refusal != nil {
				sp.Action = ActionNotReached
			}
		case problem != nil:
			sp.Action, sp.Why, decided = ActionRefuse, sp.Problem, true
			out.refusal = prefixed(problem, "backup: the tenant "+name+" cannot be reconciled with its storages: ")
		default:
			gen, other, err := restoreClaim(cfg, v.Header.Installation, id, s.Name, held).judge(r)
			if err == nil {
				gen, err = nextGeneration(s.Name, gen)
			}
			switch {
			case err != nil && other:
				sp.Action, sp.Why, decided = ActionFence, fault.Message(err), true
				out.Fenced = sp.Why
			case err != nil:
				sp.Action, sp.Why, decided = ActionRefuse, fault.Message(err), true
				out.refusal = prefixed(err, "backup: the tenant "+name+" cannot be reconciled with its storages: ")
			default:
				sp.Action, sp.TakeAt = ActionTake, gen
				if !cfg.TakeOver {
					alivePlanned(ctx, cfg, opener, v.Header.Installation, pt, s, &sp)
				}
			}
		}
		out.Storages = append(out.Storages, sp)
	}
	// A storage judged before the one that leaves the tenant fenced is left
	// as it is too: the restore takes none of a fenced tenant's storages.
	if out.Fenced != "" {
		for i := range out.Storages {
			if out.Storages[i].Action == ActionTake {
				out.Storages[i].Action, out.Storages[i].TakeAt = ActionLeave, 0
			}
		}
	}
	return out
}

// readPlanned opens the storage s of t for reading and reads its owner
// record; an error is why the restore could not.
func readPlanned(ctx context.Context, opener place.Opener, t place.Tenant, s tenant.Storage) (ownerRead, error) {
	bs, err := opener.OpenForReading(ctx, t, s)
	if err != nil {
		return ownerRead{}, prefixed(err, "the storage "+s.Name+" cannot be opened: ")
	}
	r, err := readOwner(ctx, bs, s.Name)
	_ = bs.Close()
	return r, err
}

// alivePlanned reads the liveness record of the storage s of t, which the
// restore would take, and fills sp's AliveRun and AliveWritten when it
// holds one of this installation and tenant: the restore would watch it
// (watchAlive). A dry run does not wait to see it change. A storage whose
// record cannot be read is said so.
func alivePlanned(ctx context.Context, cfg RestoreConfig, opener place.Opener, installation string, t place.Tenant, s tenant.Storage, sp *StoragePlan) {
	bs, err := opener.OpenForReading(ctx, t, s)
	if err == nil {
		var seen aliveSeen
		seen, err = readAlive(ctx, bs, installation, t.ID, cfg.Keys)
		_ = bs.Close()
		if err == nil && seen.ok && !seen.record.Stopped {
			sp.AliveRun, sp.AliveWritten = seen.record.Run, seen.record.Written
		}
	}
	if err != nil {
		sp.AliveProblem = fault.Message(err)
	}
}

// placeOf returns where the storage s of the tenant named tenantName would
// be read, with the roots the restore applies, and where the backup names
// it (was, under wasRoots) when that differs.
func placeOf(tenantName string, s tenant.Storage, roots settings.DirectoryRoots, was tenant.Storage, wasRoots settings.DirectoryRoots) (at, before string) {
	switch s.Type {
	case tenant.StorageDirectory:
		at, before = directoryAt(roots, tenantName, s), directoryAt(wasRoots, tenantName, was)
	case tenant.StorageS3:
		at, before = s3At(s), s3At(was)
	default:
		at = "a storage of type " + string(s.Type)
	}
	if before == at {
		before = ""
	}
	return at, before
}

// directoryAt returns the directory of the directory storage s of the
// tenant named tenantName under roots, or why it has none.
func directoryAt(roots settings.DirectoryRoots, tenantName string, s tenant.Storage) string {
	d, err := place.Resolve(roots, tenantName, s.Directory)
	if err != nil {
		return "no directory: " + fault.Message(err)
	}
	return d.Path()
}

// s3At names the place of the S3 storage s: its endpoint, normalized,
// bucket and prefix.
func s3At(s tenant.Storage) string {
	endpoint, err := tenant.NormalizeEndpoint(s.S3.Endpoint)
	if err != nil {
		endpoint = "an endpoint refused (" + fault.Message(err) + ")"
	}
	out := endpoint + ", bucket " + s.S3.Bucket
	if s.S3.Prefix != "" {
		out += ", prefix " + s.S3.Prefix
	}
	return out
}

// generationText returns gen as text, "none" for 0.
func generationText(gen int64) string {
	if gen == 0 {
		return "none"
	}
	return strconv.FormatInt(gen, 10)
}
