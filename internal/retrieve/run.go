// SPDX-License-Identifier: Apache-2.0

package retrieve

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/remote"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The reasons a job ends with, fixed phrases the contract's Job.reason may
// hold, none naming a value of a file.
const (
	reasonNodeGone     = "the node was removed"
	reasonNoSelection  = "the job's selection could not be opened"
	reasonSomeDiffer   = "some studies differ from what was expected; the report says which"
	reasonAllFailed    = "no study could be retrieved"
	reasonKeyPrefix    = "stopped: the key that made the retrieve may no longer run it ("
	reasonKeyCloseText = ")"
)

// Runner runs the retrieve jobs of one tenant.
type Runner struct {
	cfg Config
	log *slog.Logger
}

// New returns a runner over cfg.
func New(cfg Config) (*Runner, error) {
	if cfg.Store == nil || cfg.Selection == nil || cfg.Client == nil || cfg.ArchivedUID == nil || cfg.Accept == nil {
		return nil, fault.New(fault.Internal, "retrieve: a runner needs its store, selection, client, UID mapping and receiver")
	}
	if cfg.ArrivalWait == 0 {
		cfg.ArrivalWait = DefaultArrivalWait
	}
	if cfg.RetryWaits == nil {
		cfg.RetryWaits = DefaultRetryWaits
	}
	if cfg.PassWaits == nil {
		cfg.PassWaits = DefaultPassWaits
	}
	if cfg.MaxArriving == 0 {
		cfg.MaxArriving = DefaultMaxArriving
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Runner{cfg: cfg, log: log}, nil
}

func (r *Runner) now() time.Time { return r.cfg.Now().UTC().Truncate(time.Microsecond) }

// Result is what one pass did.
type Result struct {
	// Ended says the job ended (or had).
	Ended bool
	// Waiting says some study's receptions have not ended, or its node
	// holds it: the job goes on at a later pass.
	Waiting bool
}

// Run takes the job as far as it goes now: it counts what arrived of each
// study whose receptions ended, retrieves the queued studies its node does
// not hold (tenant.Node.PullHold), at most the node's max associations at
// once, and ends the job once every study ended. It may run again at any
// time and after any stop: every step reads the job's saved state first, and
// a study a stop cut short while retrieving is asked of the node again.
func (r *Runner) Run(ctx context.Context, jobID string) (Result, error) {
	rj, err := r.cfg.Store.RetrieveJob(ctx, jobID)
	if err != nil {
		return Result{}, err
	}
	if rj.Job.State.Ended() {
		return Result{Ended: true}, nil
	}
	if stop, err := r.admit(ctx, rj); err != nil || stop {
		return Result{Ended: stop}, err
	}
	node, err := r.cfg.Store.Node(ctx, rj.Node)
	if fault.KindOf(err) == fault.NotFound {
		return r.end(ctx, rj, tenant.JobFailed, reasonNodeGone)
	}
	if err != nil {
		return Result{}, err
	}
	hold, err := r.cfg.Store.RetrieveHold(ctx, jobID, r.now())
	if err != nil {
		return Result{}, err
	}
	if hold.Held() && rj.Studies[tenant.RetrieveRetrieving]+rj.Studies[tenant.RetrieveArriving] == 0 {
		// Every study left waits for the node's window or rate: nothing is
		// opened, read or asked until a look finds it open.
		return Result{Waiting: true}, nil
	}
	studyUIDs, err := r.studyUIDs(ctx, jobID)
	if err != nil {
		return Result{}, err
	}
	var originals []string
	if hasWork(studyUIDs) {
		sealed, err := r.cfg.Store.RetrieveSelection(ctx, jobID)
		if err == nil {
			originals, err = r.cfg.Selection(jobID, sealed)
		}
		if err != nil || len(originals) < len(studyUIDs) {
			r.log.Error("retrieve: a job's selection could not be opened; it ends", "job", jobID, "kind", fault.KindOf(err).String())
			return r.end(ctx, rj, tenant.JobFailed, reasonNoSelection)
		}
	}
	u := &unitRun{r: r, job: rj, node: node, originals: originals, archived: map[int]string{}, held: hold.Held()}
	// The client is made only when a study needs the node: a node that
	// cannot be reached for good (refused by sender.destinations, a TLS file
	// gone) fails what needs it, and a study arriving is still counted.
	if u.needsNode(studyUIDs, r.now()) {
		client, err := r.cfg.Client(ctx, node)
		switch {
		case err == nil:
			u.client = client
		case permanent(err):
			r.log.Info("retrieve: the node cannot be reached; what needs it fails", "job", jobID, "reason", fault.Message(err))
			if err := u.failNeedingNode(ctx, studyUIDs); err != nil {
				return Result{}, err
			}
		default:
			return Result{}, err
		}
	}
	if err := u.finishArrived(ctx, studyUIDs); err != nil {
		return Result{}, err
	}
	if err := u.retrieveQueued(ctx, studyUIDs); err != nil {
		return Result{}, err
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if studyUIDs, err = r.studyUIDs(ctx, jobID); err != nil {
		return Result{}, err
	}
	if err := u.finishArrived(ctx, studyUIDs); err != nil {
		return Result{}, err
	}
	if studyUIDs, err = r.studyUIDs(ctx, jobID); err != nil {
		return Result{}, err
	}
	failed, differs := 0, 0
	for _, s := range studyUIDs {
		switch {
		case !s.State.Ended():
			return Result{Waiting: true}, nil
		case s.State == tenant.RetrieveFailed:
			failed++
		case s.Differs:
			differs++
		}
	}
	switch {
	case failed == len(studyUIDs):
		return r.end(ctx, rj, tenant.JobFailed, reasonAllFailed)
	case failed > 0 || differs > 0:
		return r.end(ctx, rj, tenant.JobPartial, reasonSomeDiffer)
	}
	return r.end(ctx, rj, tenant.JobDone, "")
}

// needsNode reports whether a study needs the node now: one queued, due and
// not held by it, one a stop cut short while retrieving, or one arriving
// with a verification to make.
func (u *unitRun) needsNode(studyUIDs []tenant.RetrieveStudy, now time.Time) bool {
	for _, s := range studyUIDs {
		if due(s, now) && !u.nodeHolds() || s.State == tenant.RetrieveRetrieving || (s.State == tenant.RetrieveArriving && u.job.Verify) {
			return true
		}
	}
	return false
}

// due reports whether a queued study is to be asked now: one never
// deferred, or one whose wait after a pass that could not reach the node
// has passed (tenant.Retrieves.DeferRetrieveStudy).
func due(s tenant.RetrieveStudy, now time.Time) bool {
	return s.State == tenant.RetrieveQueued && !s.RetryAfter.After(now)
}

// permanent reports whether a client that could not be made stays so
// until a person changes something: the installation refuses the node's
// address, a TLS file or the credential cannot be read (a precondition or
// an internal fault), as against a database or a server not ready, which
// passes by itself.
func permanent(err error) bool {
	k := fault.KindOf(err)
	return k == fault.Precondition || k == fault.Invalid || k == fault.Internal || k == fault.Denied
}

// failNeedingNode fails each study queued or cut short, the node not
// reachable; a study arriving with a verification is counted without it
// (finishOne, noVerify). A queued study the node holds is left to wait: it
// was not to be asked now.
func (u *unitRun) failNeedingNode(ctx context.Context, studyUIDs []tenant.RetrieveStudy) error {
	u.noVerify = true
	for _, s := range studyUIDs {
		if s.State != tenant.RetrieveQueued && s.State != tenant.RetrieveRetrieving || s.State == tenant.RetrieveQueued && u.nodeHolds() {
			continue
		}
		if err := u.r.cfg.Store.RecordRetrieveAnswer(ctx, tenant.RetrieveAnswer{JobID: u.job.Job.ID, Unit: s.Unit, Failed: true,
			Detail: tenant.RetrieveDetailUnreachable, Now: u.r.now()}); err != nil {
			return err
		}
	}
	return nil
}

// hasWork reports whether a study still needs the node: one queued, being
// retrieved, or arriving with a verification to make.
func hasWork(studyUIDs []tenant.RetrieveStudy) bool {
	for _, s := range studyUIDs {
		if !s.State.Ended() {
			return true
		}
	}
	return false
}

// studies reads every study of the job.
func (r *Runner) studyUIDs(ctx context.Context, jobID string) ([]tenant.RetrieveStudy, error) {
	var out []tenant.RetrieveStudy
	after := -1
	for {
		page, err := r.cfg.Store.RetrieveStudies(ctx, jobID, after, tenant.MaxRetrieveStudyPage)
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if len(page) < tenant.MaxRetrieveStudyPage {
			return out, nil
		}
		after = page[len(page)-1].Unit
	}
}

// admit checks again that the key that made the job may still run it, and
// ends the job failed when it may not: its work stops rather than go on in
// the name of a key revoked or demoted since. It reports whether the job
// ended.
func (r *Runner) admit(ctx context.Context, rj tenant.RetrieveJob) (bool, error) {
	if r.cfg.Authorize == nil || rj.Job.CreatedByKeyID == "" {
		return false, nil
	}
	err := r.cfg.Authorize(ctx, rj.Job.CreatedByKeyID)
	var refused *correct.KeyRefused
	if !errors.As(err, &refused) {
		return false, err
	}
	reason := reasonKeyPrefix + refused.Why + reasonKeyCloseText
	if len(reason) > tenant.MaxFailureLength {
		reason = reason[:tenant.MaxFailureLength]
	}
	r.log.Warn("retrieve: a job stopped: the key that made it may no longer run it", "job", rj.Job.ID, "key_id", rj.Job.CreatedByKeyID)
	_, err = r.cfg.Store.EndRetrieve(ctx, rj.Job.ID, tenant.JobFailed, reason, r.now())
	return true, err
}

// end ends the job with the state and reason, which deletes its sealed
// selection in the same transaction.
func (r *Runner) end(ctx context.Context, rj tenant.RetrieveJob, state tenant.JobState, reason string) (Result, error) {
	_, err := r.cfg.Store.EndRetrieve(ctx, rj.Job.ID, state, reason, r.now())
	if err == nil {
		r.log.Info("retrieve: a job ended", "job", rj.Job.ID, "state", string(state))
	}
	return Result{Ended: err == nil}, err
}

// unitRun is one pass over a job's studies. It uses the node as it is
// now: its address, AE titles, TLS and credential, which a change of the
// node moves for the job's studies not yet asked; the job's receiver and
// method are those it was made with.
type unitRun struct {
	r         *Runner
	job       tenant.RetrieveJob
	node      tenant.Node
	client    *remote.Client
	originals []string
	// archived holds each unit's archived study UID, computed in the pass
	// (archivedOf), never read from a row before something arrived.
	archived map[int]string
	mu       sync.Mutex
	// noVerify says the node cannot be asked this pass: a study arriving
	// is counted without its verification, said in its detail.
	noVerify bool
	// down is the node's answer once a study has used up its retries as
	// unreachable (nil before): a study not yet started fails at once with
	// it, so a node that is down is waited for once in a pass, not once per
	// study. Guarded by mu.
	down *remote.NodeError
	// held says the node holds the queued studies (tenant.Node.PullHold):
	// none is begun for the rest of the pass, and nothing about them is
	// recorded, so a wait is never counted as an attempt. Guarded by mu.
	held bool
}

// nodeHolds reports whether the node was found to hold the queued studies
// this pass.
func (u *unitRun) nodeHolds() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.held
}

// checkHold looks again whether the node holds the queued studies, as it
// is set now: a pass over many studies can outlast the window it began in.
// It reports whether it does.
func (u *unitRun) checkHold(ctx context.Context) (bool, error) {
	if u.nodeHolds() {
		return true, nil
	}
	hold, err := u.r.cfg.Store.RetrieveHold(ctx, u.job.Job.ID, u.r.now())
	if err != nil || !hold.Held() {
		return false, err
	}
	u.markHeld(hold)
	return true, nil
}

// markHeld records that the node holds the queued studies.
func (u *unitRun) markHeld(hold tenant.RetrieveHold) {
	u.mu.Lock()
	first := !u.held
	u.held = true
	u.mu.Unlock()
	if first {
		u.r.log.Info("retrieve: the studies not yet begun wait", "job", u.job.Job.ID, "reason", hold.Reason)
	}
}

// nodeDown returns the answer that marked the node unreachable this pass,
// or nil.
func (u *unitRun) nodeDown() *remote.NodeError {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.down
}

// markDown records that the node could not be reached after every retry.
func (u *unitRun) markDown(ne *remote.NodeError) {
	u.mu.Lock()
	if u.down == nil {
		u.down = ne
	}
	u.mu.Unlock()
}

// archivedOf returns the UID the job's receiver archives a unit's study
// as, computed from the original with the tenant's UID key.
func (u *unitRun) archivedOf(ctx context.Context, unit int) (string, error) {
	u.mu.Lock()
	a, ok := u.archived[unit]
	u.mu.Unlock()
	if ok {
		return a, nil
	}
	a, err := u.r.cfg.ArchivedUID(ctx, u.job.Receiver, u.originals[unit])
	if err != nil {
		return "", err
	}
	u.mu.Lock()
	u.archived[unit] = a
	u.mu.Unlock()
	return a, nil
}

// receiverType is the type of receiver the job's method lands its files
// through, as the job was made: a DIMSE receiver for a C-MOVE, a receiver
// of type job otherwise. A node changed to another method since does not
// change the job's.
func (u *unitRun) receiverType() tenant.ReceiverType {
	if u.job.Method == tenant.NodeMove {
		return tenant.ReceiverDIMSE
	}
	return tenant.ReceiverJob
}

// retrieveQueued retrieves every study queued and due, and every one a stop
// cut short while retrieving, at most the node's max associations at once.
func (u *unitRun) retrieveQueued(ctx context.Context, studyUIDs []tenant.RetrieveStudy) error {
	if u.client == nil {
		// The node could not be reached: what needed it was failed.
		return nil
	}
	var todo []tenant.RetrieveStudy
	now := u.r.now()
	for _, s := range studyUIDs {
		if due(s, now) && !u.nodeHolds() || s.State == tenant.RetrieveRetrieving {
			todo = append(todo, s)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	rcv, err := u.r.cfg.Store.Receiver(ctx, u.job.Receiver)
	receiverOK := err == nil && rcv.Enabled && rcv.Type == u.receiverType()
	if err != nil && fault.KindOf(err) != fault.NotFound {
		return err
	}
	work := make(chan tenant.RetrieveStudy)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for range min(max(u.node.MaxAssociations, 1), len(todo)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for s := range work {
				if err := u.retrieveOne(ctx, s, rcv, receiverOK); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
				}
			}
		}()
	}
	for _, s := range todo {
		if ctx.Err() != nil {
			break
		}
		work <- s
	}
	close(work)
	wg.Wait()
	return firstErr
}

// retrieveOne asks the node for one study and records its answer. A
// study the job cannot ask for (its receiver gone or of another type, the
// node unreachable or refusing) ends failed with why; the end of ctx leaves
// it retrieving, so the next pass asks again.
func (u *unitRun) retrieveOne(ctx context.Context, s tenant.RetrieveStudy, rcv tenant.Receiver, receiverOK bool) error {
	cfg := u.r.cfg
	original := u.originals[s.Unit]
	answer := tenant.RetrieveAnswer{JobID: u.job.Job.ID, Unit: s.Unit}
	fail := func(detail string, status int) error {
		answer.Failed, answer.Detail, answer.NodeStatus, answer.Now = true, detail, int32(min(max(status, 0), 1<<16)), u.r.now() // #nosec G115 -- a status, within 0 to 65536
		return cfg.Store.RecordRetrieveAnswer(ctx, answer)
	}
	if s.State == tenant.RetrieveQueued {
		// First of all: a study that waits for its node is neither failed
		// nor put off for a receiver or a node it was not to be asked with now.
		if held, err := u.checkHold(ctx); err != nil || held {
			return err
		}
	}
	if !receiverOK {
		return fail(tenant.RetrieveDetailNoReceiver, 0)
	}
	if ne := u.nodeDown(); ne != nil {
		// Another study of this pass has waited out the node's retries: this
		// one is not asked, and waits for a later pass with it.
		u.r.log.Info("retrieve: the node is unreachable; the study is not asked", "job", u.job.Job.ID, "unit", s.Unit)
		return u.unreachable(ctx, s, func() error { return fail(tenant.RetrieveDetailUnreachable, ne.Status) })
	}
	archivedUID, err := u.archivedOf(ctx, s.Unit)
	if err != nil {
		return err
	}
	if err := cfg.Store.StartRetrieveStudy(ctx, u.job.Job.ID, s.Unit, archivedUID, u.r.now()); err != nil {
		var held *tenant.RetrieveHeldError
		if errors.As(err, &held) {
			u.markHeld(held.Hold)
			return nil
		}
		return err
	}
	s.State = tenant.RetrieveRetrieving
	var foreign atomic.Int64
	land := func(ctx context.Context, a remote.Arrival) bool {
		return landChecked(ctx, cfg.Accept, u.job.Receiver, original, rcv.MaxFileBytes, a, &foreign)
	}
	var out remote.Outcome
	for try := 0; ; try++ {
		// A retry sends the whole study again, so the foreign files of the
		// tries before it are counted again by this one, not added to it.
		foreign.Store(0)
		var hard error
		if out, err, hard = u.ask(ctx, original, rcv, land); hard != nil {
			return hard
		}
		var ne *remote.NodeError
		if ctx.Err() != nil || !errors.As(err, &ne) || !ne.Unreachable {
			break
		}
		if try >= len(cfg.RetryWaits) {
			u.markDown(ne)
			break
		}
		if u.nodeDown() != nil {
			// Another study has used up its retries: wait no more.
			break
		}
		// A node that could not be reached (a restart, a network blip) is
		// asked again after a wait before its study is failed. What it sent
		// before it dropped is counted, and what comes again is counted
		// duplicate.
		u.r.log.Info("retrieve: the node could not be reached; the study is asked again", "job", u.job.Job.ID, "unit", s.Unit, "try", try+1)
		wait := time.NewTimer(cfg.RetryWaits[try])
		select {
		case <-ctx.Done():
		case <-wait.C:
		}
		wait.Stop()
		// Asked again whole: what it dropped before is not counted with what
		// comes now (RetrieveStudy.DroppedBefore).
		if err := cfg.Store.StartRetrieveStudy(ctx, u.job.Job.ID, s.Unit, archivedUID, u.r.now()); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	answer.NodeCompleted, answer.NodeFailed, answer.NodeWarning, answer.NodeFailedUIDs = out.Completed, out.Failed, out.Warning, out.FailedUIDs
	answer.NodeStatus, answer.Foreign = out.Status, foreign.Load()
	if errors.Is(err, remote.ErrStudyTooLarge) {
		// What came before the bound was landed and is counted; the study
		// differs, said by its detail.
		answer.Detail = tenant.RetrieveDetailTooLarge
		err = nil
	}
	if err != nil {
		var ne *remote.NodeError
		detail := tenant.RetrieveDetailUnreachable
		status := 0
		if errors.As(err, &ne) {
			status = ne.Status
			if !ne.Unreachable {
				detail = tenant.RetrieveDetailRefused
			}
		}
		if detail == tenant.RetrieveDetailUnreachable {
			return u.unreachable(ctx, s, func() error { return fail(detail, status) })
		}
		u.r.log.Info("retrieve: the node did not retrieve a study", "job", u.job.Job.ID, "unit", s.Unit, "detail", detail, "status", status)
		return fail(detail, status)
	}
	answer.Now = u.r.now()
	return cfg.Store.RecordRetrieveAnswer(ctx, answer)
}

// unreachable queues a study the node could not be reached for, after the
// pass's retries, for a later pass (Config.PassWaits), each such pass
// counted on the study's row so a restart keeps the count; once the passes
// are used up it fails the study with fail.
func (u *unitRun) unreachable(ctx context.Context, s tenant.RetrieveStudy, fail func() error) error {
	waits := u.r.cfg.PassWaits
	if s.Attempts >= len(waits) {
		u.r.log.Info("retrieve: the node could not be reached in any pass; the study fails", "job", u.job.Job.ID, "unit", s.Unit,
			"passes", s.Attempts+1)
		return fail()
	}
	now := u.r.now()
	u.r.log.Info("retrieve: the node could not be reached; the study is asked again at a later pass", "job", u.job.Job.ID,
		"unit", s.Unit, "pass", s.Attempts+1, "wait", waits[s.Attempts].String())
	return u.r.cfg.Store.DeferRetrieveStudy(ctx, u.job.Job.ID, s.Unit, now.Add(waits[s.Attempts]), now)
}

// ask makes one request of the node for a study by the job's method. err
// is the node's answer when it did not succeed; hard is a fault of the job
// itself (a setting that cannot be read, a method that is none), which ends
// the pass.
func (u *unitRun) ask(ctx context.Context, original string, rcv tenant.Receiver, land func(context.Context, remote.Arrival) bool) (out remote.Outcome, err, hard error) {
	switch u.job.Method {
	case tenant.NodeMove:
		out, err = u.client.Move(ctx, original, rcv.DIMSE.AETitle)
	case tenant.NodeGet:
		// The study's classes, when the node says them, are proposed in
		// every syntax, so its instances come in the syntax they are
		// stored in; a node that does not say gets the common image classes
		// in the compressed syntaxes archives hold too (remote.getContexts).
		classes, _ := u.client.StudyClasses(ctx, original)
		out, err = u.client.Get(ctx, original, classes, rcv.MaxFileBytes, land)
	case tenant.NodeWADO:
		var most int64
		if cfg := u.r.cfg; cfg.MaxStudyBytes != nil {
			if most, hard = cfg.MaxStudyBytes(ctx); hard != nil {
				return out, nil, hard
			}
		}
		out, err = u.client.WADO(ctx, original, rcv.MaxFileBytes, most, land)
	default:
		hard = fault.New(fault.Internal, "retrieve: a job's method is move, get or wado")
	}
	return out, err, hard
}
