// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"log/slog"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/deid/check"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Clock is the only source of time the pipeline has: Now for every time it
// gives the tenant's database, After for every wait. A test gives one it
// moves by hand.
type Clock interface {
	// Now returns the current time.
	Now() time.Time
	// After returns a channel that receives once d has passed.
	After(d time.Duration) <-chan time.Time
}

// SystemClock is the clock of the machine.
type SystemClock struct{}

// Now returns time.Now().
func (SystemClock) Now() time.Time { return time.Now() }

// After returns time.After(d).
func (SystemClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// OpenStorage opens a tenant's storage by its name. The store it returns is
// the caller's: the pipeline uses it and never closes it, so the caller may
// hand the same store to every step.
type OpenStorage func(ctx context.Context, name string) (blob.Store, error)

// Limit reads a bound that may change while the pipeline runs, such as the
// setting receiver.header-limit, in bytes.
type Limit func(ctx context.Context) (int64, error)

// Check says whether something holds now, for a refusal the pipeline makes
// without reading settings itself: the tenant over its limit of incoming
// bytes, or the disk below its reserve.
type Check func(ctx context.Context) (bool, error)

// WritePause is the gate every write to a tenant's storage asks before it
// lands bytes there (storageswitch.Gate). Enter waits while the storage is
// paused, then admits the write and returns its release, or answers why
// not: a switch of the storage to its replica holds new writes, waits for
// those admitted to release, and swaps the storage's place only then, so a
// write never lands on a place its storage's name no longer names.
type WritePause interface {
	// Enter admits a write to the storage named and returns its release,
	// called once after the write's last effect; an error refuses it.
	Enter(ctx context.Context, storage string) (func(), error)
}

// The defaults of a Config.
const (
	DefaultWorkers       = 4
	DefaultLease         = 2 * time.Minute
	DefaultPollInterval  = time.Second
	DefaultBatchSize     = 500
	DefaultBatchInterval = 200 * time.Millisecond
	DefaultRetryInterval = 5 * time.Second
	// DefaultRetryGrace is how long a reception waits, at most, for a file
	// of the retry list: one whose check could not decide, or whose row the
	// database refused.
	DefaultRetryGrace = 10 * time.Minute
)

// HeaderLimitInterval is how long a header limit read is used before it
// is read again: a setting read once a second at most, not once a file.
const HeaderLimitInterval = time.Second

// DefaultPixelLimit is the pixel bound when none can be read: the setting
// deid.pixel-limit's default.
const DefaultPixelLimit = 1 << 30

// Config is what one tenant's pipeline is handed. Every port is given, none
// is opened here.
type Config struct {
	// Tenant is the tenant's name: its directory in the incoming area.
	Tenant string
	// TenantID is the tenant's id and Keys the installation keys, with
	// which the archive step reads the tenant's UID key from Store
	// (tenantkey.Manifest) and seals every series' manifest it writes for
	// the tenant under the key derived from it (record.SealManifest): a
	// rebuild with no catalog to compare with, on this installation or on
	// one the tenant is exported to, takes only a sealed manifest as the
	// archive's. With either unset the manifest is written unsealed, and
	// such a rebuild leaves its series out.
	TenantID string
	Keys     record.Keyring
	// Store is the tenant's database.
	Store tenant.Pipeline
	// OpenStorage opens one of the tenant's storages by name.
	OpenStorage OpenStorage
	// Hasher is the tenant's keyed hash for naming rules ({#...}).
	Hasher naming.Hasher
	// DeidKeys reads the tenant's keys of de-identification, for a
	// receiver that de-identifies (tenant.Receiver.Profile): asked once,
	// when such a receiver's first file comes. Nil, a file at such a
	// receiver waits unrecorded, and is never recorded as received.
	DeidKeys DeidKeys
	// Check returns the check after de-identification for files of at
	// most maxFileBytes (the receiver's largest file, with room for what
	// the engine adds), run on every de-identified file before it is put
	// on a storage. Nil, a de-identified file is never archived: its step
	// fails and is tried again.
	Check func(maxFileBytes int64) Checker
	// Wake is called after every commit that wrote an event of the tenant
	// (events.Broadcaster.Wake with the tenant's name). Nil does nothing.
	Wake func()
	// Forwarded is called after a reception's step reached done, the step
	// that makes a send job for each sender its receiver forwards to
	// (tenant.Sending), so the senders look for that work at once rather
	// than at their next poll. Nil does nothing.
	Forwarded func()
	// Clock is the pipeline's clock; nil is SystemClock.
	Clock Clock
	// Logger receives the pipeline's log lines: ids, labels, counts and
	// fault messages only. Nil discards them.
	Logger *slog.Logger
	// IncomingRoot is the root of the incoming area; the tenant's files are
	// in the directory of its name below it.
	IncomingRoot string
	// OverLimit says the tenant holds more incoming bytes than it may; a
	// new file is then refused as a temporary failure. Nil never refuses.
	OverLimit Check
	// LowDisk says the incoming area's disk is below its reserve; a new
	// file is then refused as a temporary failure. Nil never refuses.
	LowDisk Check
	// Quota reads the tenant's storage quota; a new file is refused as a
	// temporary failure while the tenant is at or past a bound (quota.go).
	// Nil never refuses.
	Quota QuotaBounds
	// HeaderLimit reads the most bytes of a file read as its header,
	// everything before its pixel data (the setting
	// receiver.header-limit); it is read again at most every
	// HeaderLimitInterval, so a raised bound applies without a restart. Nil,
	// or a read that fails before any has succeeded, is header.MaxHeader.
	HeaderLimit Limit
	// PixelLimit reads the most bytes of an image decoded that
	// de-identification works on the pixels of (the setting
	// deid.pixel-limit, as it applies on the tenant); read again at most
	// every HeaderLimitInterval, so a raised bound applies without a
	// restart. Nil, or a read that fails before any has succeeded, is
	// DefaultPixelLimit.
	PixelLimit Limit
	// RejectionTargets reads the most instances a rejection note may name
	// and still be applied (the setting rejection.max-targets); read again at
	// most every HeaderLimitInterval. Nil, or a read that fails before any
	// has succeeded, is tenant.DefaultRejectionTargets.
	RejectionTargets Limit
	// Deface reads the tenant's setting deface (off, on or required), the
	// mode a series is defaced by when neither its archive rule nor its
	// receiver names one; read again at most every HeaderLimitInterval.
	// Nil is off. A read that fails keeps the mode last read; one that
	// fails before any has succeeded fails the step, which is tried again:
	// a tenant that requires defacing never archives a face because its
	// setting could not be read.
	Deface DefaceSetting
	// DefaceMemory is the server's bound on de-identification's memory
	// (deid.memory), which defacing a series takes its pixels' memory
	// from: a series that does not fit beside other work waits, and one
	// larger than the whole bound is turned down as too_large. Nil bounds
	// each series by the engine's own limit alone.
	DefaceMemory check.Memory
	// Rejections is, when not nil, called after a commit that recorded a
	// rejection note or archived an instance while the tenant had a
	// rejection target pending (Pipeline.SetPendingRejections), and again
	// when a reception ends while one is pending or after it recorded a
	// note to apply, since a rejection's delete waits for every reception
	// of its study to end: so the rejection's runner hides the instance at
	// once. It must not block.
	Rejections func()
	// Workers is the most steps run at once; 0 is DefaultWorkers.
	Workers int
	// Lease is how long a worker holds a unit between renewals; 0 is
	// DefaultLease. It is renewed every third of it.
	Lease time.Duration
	// PollInterval is how soon an idle worker first asks for work again;
	// 0 is DefaultPollInterval. Each look that finds nothing doubles the
	// wait, up to MaxPollInterval; a unit claimed, or a poke, sets it back.
	// A unit the pipeline queues itself wakes a worker at once, and one it
	// queues for later is looked for when it is due (idle.go).
	PollInterval time.Duration
	// MaxPollInterval bounds an idle worker's wait; 0 is
	// DefaultMaxPollInterval. It is at least PollInterval.
	MaxPollInterval time.Duration
	// BatchSize is the most received files or holds written at once; 0 is
	// DefaultBatchSize, and it is at most tenant.MaxReceivedBatch.
	BatchSize int
	// BatchInterval is the longest a received file waits for its row; 0 is
	// DefaultBatchInterval.
	BatchInterval time.Duration
	// RetryInterval is how long a file whose row could not be written waits
	// before it is checked again; 0 is DefaultRetryInterval.
	RetryInterval time.Duration
	// RetryGrace is the longest a reception stays open for one file of the
	// retry list, counted from the file's first failure, past its max open
	// time too: a database that refuses one file's row for good must not
	// keep a reception receiving for ever. The file stays on the list and
	// opens the study's next reception when it is written; 0 is
	// DefaultRetryGrace.
	RetryGrace time.Duration
	// Owner names this process's workers in their leases; empty is a
	// random name.
	Owner string
	// StepHook, when not nil, is run inside the transaction of every step
	// the pipeline takes (tenant.Pipeline.StepReception). It is for a store
	// whose step does not write its own event: the server passes the hook
	// that writes it (tenant.StepEventHook), so a step and its event commit
	// together. On a store whose StepReception writes the step's event
	// itself it is nil, and passes through as nil.
	StepHook tenant.StepHook
	// SeriesLocks, when not nil, are the locks a series' manifest and sidecar
	// are rewritten under (LockSeries), shared with the tenant's other
	// writers of them (a correction's purge or replace) and with the
	// pipelines that follow this one: a lock of the pipeline's own would
	// end with it, and a correction holding one across a restart would no
	// longer keep the next pipeline from the same series. Nil gives the
	// pipeline locks of its own.
	SeriesLocks *SeriesLocks
	// Pause, when not nil, is asked by the archive step before it opens
	// the reception's storage, and released after its last put and its
	// commit: a reception admitted finishes on the place it opened, and one
	// that comes while the storage is switched waits, or fails its step
	// with the pause's refusal and is tried again after its retry delay.
	// Every reception, release and import hand-off archives through this
	// one step. The passes a start runs over older sidecars ask it too,
	// before each rewrite of a series' sidecar, and open the storage once
	// admitted. Nil admits every write.
	Pause WritePause
}

// withDefaults returns c with every zero field given its default, or an
// error naming the first port that is missing.
func (c Config) withDefaults() (Config, error) {
	switch {
	case c.Store == nil:
		return c, fault.New(fault.Internal, "the reception pipeline is given no tenant database")
	case c.OpenStorage == nil:
		return c, fault.New(fault.Internal, "the reception pipeline is given no way to open a storage")
	case c.IncomingRoot == "":
		return c, fault.New(fault.Internal, "the reception pipeline is given no incoming area")
	}
	if err := master.ValidateTenantName(c.Tenant); err != nil {
		return c, err
	}
	if c.Clock == nil {
		c.Clock = SystemClock{}
	}
	if c.Logger == nil {
		c.Logger = slog.New(slog.DiscardHandler)
	}
	if c.Wake == nil {
		c.Wake = func() {}
	}
	if c.Workers <= 0 {
		c.Workers = DefaultWorkers
	}
	if c.Lease == 0 {
		c.Lease = DefaultLease
	}
	c.Lease = min(max(c.Lease, tenant.MinLease), tenant.MaxLease)
	if c.PollInterval <= 0 {
		c.PollInterval = DefaultPollInterval
	}
	if c.MaxPollInterval <= 0 {
		c.MaxPollInterval = DefaultMaxPollInterval
	}
	c.MaxPollInterval = max(c.MaxPollInterval, c.PollInterval)
	if c.BatchSize <= 0 {
		c.BatchSize = DefaultBatchSize
	}
	c.BatchSize = min(c.BatchSize, tenant.MaxReceivedBatch, tenant.MaxQuarantineBatch, tenant.MaxDuplicateBatch, tenant.MaxDiscardBatch)
	if c.BatchInterval <= 0 {
		c.BatchInterval = DefaultBatchInterval
	}
	if c.RetryInterval <= 0 {
		c.RetryInterval = DefaultRetryInterval
	}
	if c.RetryGrace <= 0 {
		c.RetryGrace = DefaultRetryGrace
	}
	if c.Owner == "" {
		c.Owner = "receive-" + newID()[:12]
	}
	return c, nil
}
