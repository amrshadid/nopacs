// SPDX-License-Identifier: Apache-2.0

package retrieve

import (
	"context"
	"log/slog"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/remote"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Store is the tenant's database as a runner reads and writes it: its
// retrieve jobs, its nodes, its receivers, its receptions and quarantine,
// and its catalog's instances by UID.
type Store interface {
	tenant.Retrieves
	// Node answers the node of that name.
	Node(ctx context.Context, name string) (tenant.Node, error)
	// Receiver answers the receiver of that name.
	Receiver(ctx context.Context, name string) (tenant.Receiver, error)
	// ListReceptions lists receptions newest first.
	ListReceptions(ctx context.Context, filter tenant.ReceptionFilter, page master.Page) ([]tenant.Reception, string, error)
	// ListQuarantined lists quarantined files.
	ListQuarantined(ctx context.Context, filter tenant.QuarantineFilter, page master.Page) ([]tenant.QuarantinedFile, string, error)
	// FindTransferred answers, for each UID the tenant holds as an instance,
	// its checksum and labels; a UID it does not hold is absent.
	FindTransferred(ctx context.Context, uids []string) (map[string]tenant.TransferFound, error)
	// StudyDiscards answers what the receiver's discard rules dropped of a
	// study.
	StudyDiscards(ctx context.Context, receiver, studyUID string) ([]tenant.RouteHit, error)
}

// Config is what a Runner needs.
type Config struct {
	// Store is the tenant's database, each write fenced by the caller.
	Store Store
	// Selection opens a job's sealed selection, the original Study Instance
	// UIDs in unit order (place.OpenRetrieveSelection with the installation
	// key and the tenant's id).
	Selection func(jobID string, sealed []byte) ([]string, error)
	// Client returns the client of a node (remote.New over the server's
	// connections).
	Client func(ctx context.Context, n tenant.Node) (*remote.Client, error)
	// ArchivedUID returns the UID the receiver named archives a placing UID
	// as: the keyed remapping under the tenant's UID key when it
	// de-identifies, the UID itself otherwise (receive.Pipeline.TransferRow).
	ArchivedUID func(ctx context.Context, receiver, uid string) (string, error)
	// Accept hands a file a C-GET or a WADO-RS retrieve brought to the
	// tenant's receiver of type job (receive.Pipeline.AcceptTransfer).
	Accept func(ctx context.Context, a receive.Arrival) receive.Outcome
	// Authorize checks again that the key that made a job may still run it,
	// answering a *correct.KeyRefused when it may not; nil checks nothing.
	Authorize func(ctx context.Context, keyID string) error
	// ArrivalWait is how long a study the node said it sent waits for a
	// reception to open at the receiver before it is counted as nothing
	// arrived; zero is DefaultArrivalWait.
	ArrivalWait time.Duration
	// MaxArriving is how long after the node answered a study waits for its
	// receptions to end before what arrived is counted as it stands, with
	// RetrieveDetailWaitedTooLong; zero is DefaultMaxArriving.
	MaxArriving time.Duration
	// RetryWaits are the waits between asking a node for a study again after
	// it could not be reached: one retry per entry. Nil is
	// DefaultRetryWaits; an empty, non-nil list asks once.
	RetryWaits []time.Duration
	// PassWaits are the waits before a later pass asks the node again for a
	// study it could not reach after every one of RetryWaits: one more pass
	// per entry, the study failed once they are used up. Nil is
	// DefaultPassWaits; an empty, non-nil list fails it in its first pass.
	PassWaits []time.Duration
	// MaxStudyBytes answers retrieve.max-study-bytes, the most bytes one
	// WADO-RS retrieve of a study reads; nil is the client's own bound.
	MaxStudyBytes func(ctx context.Context) (int64, error)
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Log receives a line per study that failed and per job ended, never a
	// UID or a value; nil discards.
	Log *slog.Logger
}

// DefaultArrivalWait is the wait of a study whose node said it sent files
// and whose receiver opened no reception for them: a C-MOVE's files are
// answered by the receiver before the node's final response, so any that
// came opened a reception by then; the wait covers a reception the
// pipeline has not yet recorded.
const DefaultArrivalWait = 2 * time.Minute

// DefaultRetryWaits are the waits before a node that could not be reached is
// asked for a study again: three more tries over about two and a half
// minutes, long enough for a node's restart, short enough that a node that is
// down for good fails its studies in the same pass.
var DefaultRetryWaits = []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute}

// DefaultPassWaits are the waits before a study whose node stayed
// unreachable through a pass's retries is asked again at a later pass: three
// more passes over about an hour and forty minutes, so a node down for a
// maintenance window is asked again rather than failing every study, and a
// node gone for good still ends the job the same day.
var DefaultPassWaits = []time.Duration{10 * time.Minute, 30 * time.Minute, time.Hour}

// DefaultMaxArriving is the longest a study waits for its receptions to
// end after the node answered: a receiver's quiet period is at most an
// hour, so a reception still open past a day is held by something else.
const DefaultMaxArriving = 24 * time.Hour

// maxVerifyInstances bounds the instances a verification asks the node for
// per study, the C-FIND's limit.
const maxVerifyInstances = 10000
