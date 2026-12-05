// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
)

// The bounds of a storage commitment request.
const (
	// MaxCommitmentInstances is the most instances one request names: a
	// large multi-phase CT study. A request naming more is refused before
	// anything is kept; the requestor asks in parts.
	MaxCommitmentInstances = 20_000
	// MaxSealedCommitmentRequest is the most bytes a request's sealed copy
	// takes: MaxCommitmentInstances references of two UIDs of at most 64
	// characters each, with the Transaction UID and the seal's overhead.
	MaxSealedCommitmentRequest = 3 << 20
	// CommitmentKeep is how long a commitment that ended is kept, its
	// counts only, before a sweep removes it.
	CommitmentKeep = 30 * 24 * time.Hour
	// MaxOpenCommitments is the most commitments one receiver holds not
	// ended, and MaxOpenCommitmentInstances the most instances they name
	// together: past either a request is refused as a resource limitation,
	// so a requestor cannot make a receiver's decision passes and rows grow
	// without end.
	MaxOpenCommitments         = 100
	MaxOpenCommitmentInstances = 200_000
)

// The Failure Reasons (0008,1197) a commitment reports an instance with
// (PS3.3 C.14.1.1, PS3.4 J.3.3).
const (
	// CommitmentNoSuchObject is 0112H: the catalog holds no instance of
	// the UID when the request's time runs out.
	CommitmentNoSuchObject uint16 = 0x0112
	// CommitmentProcessingFailure is 0110H: the catalog holds the instance
	// but cannot vouch for it (a scrub found it damaged, or, for a block
	// that commits protected instances, a replica does not yet hold it).
	CommitmentProcessingFailure uint16 = 0x0110
	// CommitmentClassConflict is 0119H, "Class / Instance conflict": the
	// catalog holds an instance of the UID, but under a SOP Class UID other
	// than the one the request's reference names.
	CommitmentClassConflict uint16 = 0x0119
)

// CommitmentState is where a storage commitment request stands.
type CommitmentState string

// The states of a commitment.
const (
	// CommitmentPending is a request whose instances are being decided.
	CommitmentPending CommitmentState = "pending"
	// CommitmentReporting is a request decided whose report is owed to its
	// requestor.
	CommitmentReporting CommitmentState = "reporting"
	// CommitmentReported is a request whose report its requestor took.
	CommitmentReported CommitmentState = "reported"
	// CommitmentUndelivered is a request whose report could not be
	// delivered: no sender to send it to, or every attempt failed.
	CommitmentUndelivered CommitmentState = "undelivered"
)

// Ended reports whether s is an end: reported or undelivered.
func (s CommitmentState) Ended() bool { return s == CommitmentReported || s == CommitmentUndelivered }

// CommitmentStart is a request a DIMSE receiver accepted, as it is kept. It
// holds nothing the requestor sent in the clear but its AE title and
// address: the Transaction UID and the SOP Instance UIDs as received are in
// Request, sealed with the installation key, and Instances are the UIDs
// the receiver archives them under (remapped at a receiver that
// de-identifies), so no original UID is readable from the database.
type CommitmentStart struct {
	// ID is the commitment's id (master.ValidateID).
	ID string
	// Receiver names the receiver that took the request.
	Receiver string
	// TransactionKey is a keyed digest (HMAC-SHA-256) of the Transaction
	// UID under a key of the installation's, in lowercase hexadecimal: a
	// second request with the same Transaction UID while one has not ended
	// is refused by it, without the UID being kept or being found again by
	// hashing guesses. It is cleared when the commitment ends.
	TransactionKey string
	// CallingAE and Address are the requestor's: its Calling AE Title and
	// its address and port.
	CallingAE, Address string
	// Sender names the tenant's sender the report goes to on a new
	// association; empty for a request answered on its own association
	// only.
	Sender string
	// Protected says an instance is committed only once every replica of
	// its storage holds its series in step.
	Protected bool
	// Instances are the SOP Instance UIDs as the receiver archives them,
	// in the order of the request, at most MaxCommitmentInstances.
	Instances []string
	// Request is the request sealed: its Transaction UID and its
	// references as received, at most MaxSealedCommitmentRequest bytes.
	Request []byte
	// Now is when it was taken; Deadline when what is still undecided is
	// failed (commitment.timeout after Now).
	Now, Deadline time.Time
	// SupersedeBefore, when not zero, lets this request take the place of a
	// commitment of the same receiver, Transaction UID and Calling AE Title
	// that has not ended and was taken before that instant: the earlier one
	// is ended undelivered, with its event, in the transaction that keeps
	// this one. The server sets it to when the process started, so a request
	// kept by an earlier process (whose N-ACTION response may never have been sent,
	// as a crash between the two leaves it) does not make the requestor's
	// retry a duplicate. One taken at or after it, or by another Calling AE
	// Title, is still refused as a duplicate. Zero supersedes none, and so
	// does an empty CallingAE (callers with no valid title share that
	// identity).
	SupersedeBefore time.Time
}

// Validate returns an Invalid error unless s can be kept.
func (s CommitmentStart) Validate() error {
	if err := master.ValidateID("commitment id", s.ID); err != nil {
		return err
	}
	if err := ValidateName("receiver", s.Receiver); err != nil {
		return err
	}
	if !isHex64(s.TransactionKey) {
		return invalid("a commitment's transaction key is a SHA-256 in 64 lowercase hexadecimal digits")
	}
	if s.CallingAE != "" {
		if err := ValidateAETitle(s.CallingAE); err != nil {
			return err
		}
	}
	if len(s.Address) > MaxAddressRange {
		return invalid("a requestor's address is at most 64 characters")
	}
	if s.Sender != "" {
		if err := ValidateSenderName(s.Sender); err != nil {
			return err
		}
	}
	if len(s.Instances) == 0 || len(s.Instances) > MaxCommitmentInstances {
		return invalid("a commitment names 1 to 20000 instances")
	}
	for _, u := range s.Instances {
		if err := ValidateInstanceUID(u); err != nil {
			return err
		}
	}
	if len(s.Request) == 0 || len(s.Request) > MaxSealedCommitmentRequest {
		return invalid("a commitment's sealed request is 1 byte to 3 MiB")
	}
	if err := master.ValidateTime("time", s.Now); err != nil {
		return err
	}
	if !s.Deadline.After(s.Now) {
		return invalid("a commitment's deadline is after the time it was taken")
	}
	if !s.SupersedeBefore.IsZero() {
		if err := master.ValidateTime("time", s.SupersedeBefore); err != nil {
			return err
		}
	}
	return nil
}

// CommitmentDecision is what was decided of one instance of a request.
type CommitmentDecision struct {
	// Committed says the archive took responsibility for it.
	Committed bool
	// Reason is the Failure Reason of one not committed
	// (CommitmentNoSuchObject, CommitmentProcessingFailure); 0 for one
	// committed.
	Reason uint16
}

// CommitmentRecord is a commitment as kept.
type CommitmentRecord struct {
	// ID, Receiver, CallingAE, Address, Sender and Protected are as
	// started.
	ID, Receiver, CallingAE, Address, Sender string
	Protected                                bool
	// State is where it stands.
	State CommitmentState
	// Instances counts the instances it names; Committed and Failed those
	// decided so far each way.
	Instances, Committed, Failed int64
	// RequestedAt, Deadline: as started. DecidedAt is when it became
	// reporting; EndedAt when it ended; zero before.
	RequestedAt, Deadline, DecidedAt, EndedAt time.Time
	// Attempts counts the report's failed attempts; NextAttempt is when the
	// next is due (zero for none); LastError the last failure's phrase.
	Attempts    int
	NextAttempt time.Time
	LastError   string
	// Request is the sealed request, held until the commitment ends; set
	// only by the reads that need it (DecideCommitments,
	// DueCommitmentReports).
	Request []byte
	// Decisions are what was decided of each instance, in the order of the
	// request; set by the same reads, once the commitment is decided.
	Decisions []CommitmentDecision
}

// CommittedInstance is an instance a commitment decided committed, with the
// series the catalog holds it in, so the SOP Class it is stored under can be
// read from that series' metadata file.
type CommittedInstance struct {
	// Seq is its place in the request, counted from 0.
	Seq int
	// SOPInstanceUID is the UID the receiver archives it under.
	SOPInstanceUID string
	// Series places the series that holds it.
	Series label.Path
}

// CommitmentEnd ends a commitment: its report delivered or given up.
type CommitmentEnd struct {
	// ID names the commitment.
	ID string
	// State is CommitmentReported or CommitmentUndelivered.
	State CommitmentState
	// OnAssociation says the report went on the request's own association.
	OnAssociation bool
	// Reason is why a report was not delivered, a fixed phrase; empty for
	// one that was.
	Reason string
	// Now is when it ended.
	Now time.Time
}

// Validate returns an Invalid error unless e can end a commitment.
func (e CommitmentEnd) Validate() error {
	if err := master.ValidateID("commitment id", e.ID); err != nil {
		return err
	}
	if !e.State.Ended() {
		return invalid("a commitment ends reported or undelivered")
	}
	if len(e.Reason) > master.MaxAuditFieldLength {
		return invalid("a commitment's end reason is at most 1024 bytes")
	}
	return master.ValidateTime("time", e.Now)
}

// Commitments is what the tenant's database keeps of the storage
// commitment requests its DIMSE receivers answer (PS3.4 J.3): a row per
// request, restart-safe, decided from the catalog and reported to its
// requestor. A request's own values (its Transaction UID and the UIDs as
// received) are held sealed only until its report is sent or given up.
type Commitments interface {
	// StartCommitment keeps a request, pending, with its event
	// commitment_requested and its audit entry, in one transaction. An id
	// taken is Conflict; so is a transaction key a commitment of the
	// receiver holds that has not ended, unless CommitmentStart.SupersedeBefore
	// lets this request take the place of one of the same Calling AE Title
	// taken before it. A receiver holding
	// MaxOpenCommitments not ended, or whose open ones and this one would
	// name more than MaxOpenCommitmentInstances, is Exhausted.
	StartCommitment(ctx context.Context, s CommitmentStart, audit master.AuditEntry) (CommitmentRecord, error)
	// DecideCommitments decides the pending commitments of the receiver,
	// or only the one named by id when id is not empty, and with onlyDue
	// only those whose deadline is at or before now: each undecided
	// instance the catalog holds whole now (in instances and not marked
	// damaged, and for a protected commitment held in step by every
	// replica of its storage) is committed; a commitment with nothing left
	// undecided, or whose deadline is at or before now, or every one named
	// when force is set, becomes reporting, its undecided instances failed
	// (CommitmentNoSuchObject when the catalog holds none of the UID,
	// CommitmentProcessingFailure otherwise), its first report due now.
	// It answers those that became reporting, with Request and Decisions.
	DecideCommitments(ctx context.Context, receiver, id string, force, onlyDue bool, now time.Time) ([]CommitmentRecord, error)
	// CommitmentReady reports, reading only, whether a decision of the
	// commitment would end its wait: it is no longer pending, its deadline
	// is at or before now, or every undecided instance is held whole
	// (protected says by every replica too). A held request asks it often;
	// a decision, a write, follows only when it answers true.
	CommitmentReady(ctx context.Context, id string, protected bool, now time.Time) (bool, error)
	// CommitmentMark answers a short text that changes whenever something
	// a decision reads may have been added to the catalog: a decision pass
	// that sees the mark it saw last decides only what is due.
	CommitmentMark(ctx context.Context) (string, error)
	// SweepCommitments ends undelivered, with their events, the
	// commitments not ended whose receiver no longer exists or has no
	// commitment block, and those of a disabled receiver a day past their
	// deadline, removing their sealed requests; and removes those ended
	// more than CommitmentKeep before now. It answers how many it ended.
	SweepCommitments(ctx context.Context, now time.Time) (int64, error)
	// DueCommitmentReports answers at most limit commitments of the
	// receiver whose report is due at now, earliest first, with Request
	// and Decisions.
	DueCommitmentReports(ctx context.Context, receiver string, now time.Time, limit int) ([]CommitmentRecord, error)
	// CommittedInstances answers the instances of the commitment decided
	// committed, in the order of the request, each with the series that
	// holds it; an instance no longer in the catalog is left out. An
	// unknown commitment is NotFound.
	CommittedInstances(ctx context.Context, id string) ([]CommittedInstance, error)
	// FailCommitmentInstances changes the instances of the commitment at
	// the places seqs from committed to failed with the Failure Reason
	// given, and the commitment's committed and failed counts with them. It
	// is for an instance found, after it was decided, not to be one the
	// request names (CommitmentClassConflict) or not to be vouched for
	// (CommitmentProcessingFailure). A commitment that has ended is left
	// as it is.
	FailCommitmentInstances(ctx context.Context, id string, seqs []int, reason uint16) error
	// CommitmentReportFailed records a failed attempt of a report: one
	// more attempt, the next due at next, the failure's phrase. One ended
	// is a precondition failure.
	CommitmentReportFailed(ctx context.Context, id string, next time.Time, lastError string) error
	// EndCommitment ends a commitment as e says, removing its sealed
	// request, its transaction key and its decisions (what was not decided
	// counted failed), with its event commitment_answered and its
	// audit entry, in one transaction. One ended already is answered as it
	// is, with no second event and no entry.
	EndCommitment(ctx context.Context, e CommitmentEnd, audit master.AuditEntry) (CommitmentRecord, error)
	// Commitment answers the commitment of that id, without its request
	// and decisions, or NotFound.
	Commitment(ctx context.Context, id string) (CommitmentRecord, error)
}
