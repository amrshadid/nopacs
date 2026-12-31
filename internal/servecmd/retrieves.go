// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/clock"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/pace"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/remote"
	"github.com/amrshadid/nopacs/internal/retrieve"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/send"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// retrieveInterval is how often a tenant's retrieve jobs not ended are
// looked for and taken a step: a job made starts within it, and a study
// whose receptions are still receiving is looked at again within it.
const retrieveInterval = 5 * time.Second

// nodeClients makes the clients of the tenants' nodes: every connection
// through the senders' supervisor, so it resolves once and goes only where
// sender.destinations allows, with the tenant's TLS files; a DICOMweb
// node's credential opened with the installation key under the context it
// was sealed with (place.NodeCredentialContext), only when a request
// needs it.
type nodeClients struct {
	s    *send.Supervisor
	keys *secret.Keys
	log  *slog.Logger
}

// Client returns the client of the tenant's node n.
func (c nodeClients) Client(ctx context.Context, tenantName, tenantID string, n tenant.Node, sealed func(context.Context) ([]byte, error)) (*remote.Client, error) {
	return c.pacedClient(ctx, tenantName, tenantID, n, sealed, nil)
}

// pacedClient is Client with what its WADO-RS retrieves read paced
// (remote.Config.Pace); a nil paced paces nothing.
func (c nodeClients) pacedClient(ctx context.Context, tenantName, tenantID string, n tenant.Node, sealed func(context.Context) ([]byte, error),
	paced func(context.Context) (*pace.Pacer, int64)) (*remote.Client, error) {
	cfg := remote.Config{Node: n, Pace: paced, Phrase: send.ConnectPhrase, Log: c.log}
	switch n.Type {
	case tenant.NodeDIMSE:
		dial, err := c.s.NodeDial(tenantName, n)
		if err != nil {
			return nil, err
		}
		cfg.Dial = dial
	case tenant.NodeDICOMweb:
		hc, err := c.s.NodeHTTP(ctx, tenantName, n)
		if err != nil {
			if phrase, _, ok := send.ConnectPhrase(err); ok {
				return nil, fault.Wrap(fault.Precondition, err, phrase)
			}
			return nil, err
		}
		cfg.HTTP = hc
		if n.Web.Authentication != tenant.StowAuthNone {
			cfg.Credential = func(ctx context.Context) (string, error) {
				b, err := sealed(ctx)
				if err != nil {
					return "", err
				}
				plain, err := c.keys.Open(place.NodeCredentialContext(tenantID, n.Name), b)
				if err != nil {
					return "", fault.Wrap(fault.Internal, err, "the node's sealed credential does not open with the installation key")
				}
				return string(plain), nil
			}
		}
	}
	return remote.New(cfg)
}

// retrieveDeps are what the server's retrieves share, set once the
// reception and the senders exist.
type retrieveDeps struct {
	pipes *runningPipelines
	nodes nodeClients
}

// setRetrieveDeps gives the work what the retrieve jobs need; until then
// they wait.
func (w *tenantWork) setRetrieveDeps(pipes *runningPipelines, senders *send.Supervisor) {
	w.retrieves.Store(&retrieveDeps{pipes: pipes, nodes: nodeClients{s: senders, keys: w.d.Keys, log: w.d.Log}})
}

// tenantRetrieves runs one tenant's retrieve jobs: every retrieveInterval,
// each job not ended is taken as far as it goes (retrieve.Runner.Run), each
// job in a goroutine of its own, so one job waiting on a slow node does not
// hold another; a job is never run twice at once. The state is the
// database's, so a restart goes on where the last pass stopped.
type tenantRetrieves struct {
	w    *tenantWork
	name string
	// st is the tenant's database as the background work writes it, each
	// write fenced.
	st  tenantDB
	log *slog.Logger

	// wake rings when a job is made or resumed (tenantWork.WakeJobs).
	wake *bell

	mu      sync.Mutex
	running map[string]bool
	// pacers holds one pacer per node, shared by every job that pulls from
	// it, so a node's byte rate is over all of them.
	pacers map[string]*pace.Pacer
	wg     sync.WaitGroup
}

// paceOf returns what paces the bytes read from the node n and its rate as
// the node is set now: a rate changed while a job runs holds from its next
// study. A node that cannot be read keeps the rate n has.
func (t *tenantRetrieves) paceOf(ctx context.Context, n tenant.Node) (*pace.Pacer, int64) {
	if now, err := t.st.Node(ctx, n.Name); err == nil {
		n = now
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.pacers[n.Name]
	if p == nil {
		if t.pacers == nil {
			t.pacers = map[string]*pace.Pacer{}
		}
		p = pace.New(nil, nil)
		t.pacers[n.Name] = p
	}
	return p, n.MaxBytesPerSecond
}

// run works the retrieves every retrieveInterval while a job is not ended,
// less often while none is (idleLoop), until ctx ends, and waits for the
// passes it started.
func (t *tenantRetrieves) run(ctx context.Context) {
	defer t.wg.Wait()
	idleLoop{first: retrieveInterval, max: maxJobPoll, wake: t.wake}.run(ctx, t.once, func(err error) {
		t.log.Warn("retrieves: a pass could not finish; it goes on at the next", "kind", fault.KindOf(err).String(), "reason", fault.Message(err))
	})
}

// once starts a pass of every retrieve job not ended that no pass runs, and
// reports whether a job was not ended. Until the server has handed the
// retrieves what they use, it reports one, so the loop looks again soon.
func (t *tenantRetrieves) once(ctx context.Context) (bool, error) {
	deps := t.w.retrieves.Load()
	if deps == nil {
		return true, nil
	}
	ids, err := t.st.RetrieveJobsNotEnded(ctx)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		t.mu.Lock()
		if t.running == nil {
			t.running = map[string]bool{}
		}
		busy := t.running[id]
		t.running[id] = true
		t.mu.Unlock()
		if busy {
			continue
		}
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			defer func() {
				t.mu.Lock()
				delete(t.running, id)
				t.mu.Unlock()
			}()
			if err := t.work(ctx, deps, id); err != nil && ctx.Err() == nil {
				t.log.Warn("retrieves: a job's pass could not finish; it goes on at the next", "job", id, "kind", fault.KindOf(err).String(),
					"reason", fault.Message(err))
			}
		}()
	}
	return len(ids) > 0, nil
}

// StartRetrieveStudy asks the fence, then starts the study: a tenant
// fenced or moved records no more of a retrieve here.
func (d fencedDB) StartRetrieveStudy(ctx context.Context, id string, unit int, archivedUID string, now time.Time) error {
	if err := d.fence(); err != nil {
		return err
	}
	return d.tenantDB.StartRetrieveStudy(ctx, id, unit, archivedUID, now)
}

// RecordRetrieveAnswer asks the fence, then records.
func (d fencedDB) RecordRetrieveAnswer(ctx context.Context, a tenant.RetrieveAnswer) error {
	if err := d.fence(); err != nil {
		return err
	}
	return d.tenantDB.RecordRetrieveAnswer(ctx, a)
}

// FinishRetrieveStudy asks the fence, then finishes.
func (d fencedDB) FinishRetrieveStudy(ctx context.Context, a tenant.RetrieveArrival) error {
	if err := d.fence(); err != nil {
		return err
	}
	return d.tenantDB.FinishRetrieveStudy(ctx, a)
}

// EndRetrieve asks the fence, then ends the job.
func (d fencedDB) EndRetrieve(ctx context.Context, id string, state tenant.JobState, reason string, now time.Time) (tenant.Job, error) {
	if err := d.fence(); err != nil {
		return tenant.Job{}, err
	}
	return d.tenantDB.EndRetrieve(ctx, id, state, reason, now)
}

// client returns what makes the client a retrieve pulls through from a node:
// it opens the node's credential when needed and reads at the node's rate.
func (t *tenantRetrieves) client(nodes nodeClients, tenantID string) func(context.Context, tenant.Node) (*remote.Client, error) {
	return func(ctx context.Context, n tenant.Node) (*remote.Client, error) {
		return nodes.pacedClient(ctx, t.name, tenantID, n,
			func(ctx context.Context) ([]byte, error) { return t.st.NodeCredential(ctx, n.Name) },
			func(ctx context.Context) (*pace.Pacer, int64) { return t.paceOf(ctx, n) })
	}
}

// work runs one pass of a retrieve job.
func (t *tenantRetrieves) work(ctx context.Context, deps *retrieveDeps, jobID string) error {
	w := t.w
	id, err := w.tenantID(ctx, t.name)
	if err != nil {
		return err
	}
	p, ok := deps.pipes.get(t.name)
	if !ok {
		return fault.New(fault.Unavailable, "the tenant's reception pipeline is not running")
	}
	runner, err := retrieve.New(retrieve.Config{
		Store: t.st,
		Selection: func(job string, sealed []byte) ([]string, error) {
			return place.OpenRetrieveSelection(w.d.Keys, id, job, sealed)
		},
		Client: t.client(deps.nodes, id),
		ArchivedUID: func(ctx context.Context, receiver, uid string) (string, error) {
			row, err := p.TransferRow(ctx, receiver, uid, tenant.SHA256{})
			return row.SOPInstanceUID, err
		},
		Accept: func(ctx context.Context, a receive.Arrival) receive.Outcome { return p.AcceptTransfer(ctx, a) },
		Authorize: func(ctx context.Context, keyID string) error {
			return w.roleGuard(id, keyID, master.RoleOperator)(ctx)
		},
		MaxStudyBytes: w.values.RetrieveMaxStudyBytes,
		Now:           clock.Now, Log: t.log,
	})
	if err != nil {
		return err
	}
	_, err = runner.Run(ctx, jobID)
	return err
}
