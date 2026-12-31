// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/remote"
	"github.com/amrshadid/nopacs/internal/send"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ratedNodes is a tenant's database that answers its nodes' byte rates, and
// no node for a name it does not hold.
type ratedNodes struct {
	tenantDB
	rates map[string]int64
}

func (r ratedNodes) Node(_ context.Context, name string) (tenant.Node, error) {
	rate, ok := r.rates[name]
	if !ok {
		return tenant.Node{}, fault.New(fault.NotFound, "the tenant has no node with this name")
	}
	return tenant.Node{Name: name, MaxBytesPerSecond: rate}, nil
}

// TestTheRetrievesOfANodeShareItsPacer guards a node's byte rate over all
// its jobs: every retrieve from one node is given the same pacer and another
// node its own, a rate changed or removed while a job runs holds from its
// next study, and a node that cannot be read keeps the rate the job knows.
func TestTheRetrievesOfANodeShareItsPacer(t *testing.T) {
	db := ratedNodes{rates: map[string]int64{"cloud": 1 << 20, "other": 1 << 21}}
	r := &tenantRetrieves{st: db}
	cloud := tenant.Node{Name: "cloud", MaxBytesPerSecond: 1 << 20}
	first, rate := r.paceOf(t.Context(), cloud)
	if first == nil || rate != 1<<20 {
		t.Fatalf("the first job's pacer is %v at %d", first, rate)
	}
	if again, _ := r.paceOf(t.Context(), cloud); again != first {
		t.Error("a second job from the node was given a pacer of its own")
	}
	if other, rate := r.paceOf(t.Context(), tenant.Node{Name: "other"}); other == first || rate != 1<<21 {
		t.Errorf("another node shares the first's pacer, or reads at %d", rate)
	}
	for _, want := range []int64{1 << 22, 0} {
		db.rates["cloud"] = want
		if p, rate := r.paceOf(t.Context(), cloud); p != first || rate != want {
			t.Errorf("after a change the rate is %d, want %d", rate, want)
		}
	}
	delete(db.rates, "cloud")
	if _, rate := r.paceOf(t.Context(), cloud); rate != 1<<20 {
		t.Errorf("a node that cannot be read is read at %d, want the rate the job knows", rate)
	}
}

// openSending is the installation of a supervisor that may reach this machine
// over plain HTTP; the test sends nothing through it.
type openSending struct {
	send.Tenants
	send.Installation
}

func (openSending) AllowPlainHTTP(context.Context) (bool, error) { return true, nil }

func (openSending) SenderDestinations(context.Context) (settings.Destinations, error) {
	return settings.ParseDestinations("127.0.0.0/8")
}

// TestARetrieveReadsAtTheRateOfItsNode guards the way from a node's row to
// the bytes read: the client a retrieve job is given asks for the node's rate
// when it reads a WADO-RS answer (PS3.18 10.4), so a rate accepted and shown
// is never one that nothing applies.
func TestARetrieveReadsAtTheRateOfItsNode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", `multipart/related; type="application/dicom"; boundary=b`)
		_, _ = io.WriteString(w, "--b\r\nContent-Type: application/dicom\r\n\r\nno DICOM file\r\n--b--\r\n")
	}))
	t.Cleanup(srv.Close)
	s, err := send.New(send.Config{Tenants: openSending{}, Installation: openSending{}, Reads: &checkedread.Slots{},
		TenantSettings: func(tenant.Store) send.TenantSettings { return nil },
		OpenStorages:   func(string, tenant.Pipeline) send.Storages { return nil },
		Credential:     func(context.Context, string, string, []byte) (string, error) { return "", nil },
		TLSDir:         func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	r := &tenantRetrieves{name: "lab", st: ratedNodes{rates: map[string]int64{"cloud": 1 << 20}}}
	n := tenant.Node{Name: "cloud", Type: tenant.NodeDICOMweb, Receiver: "scanner", Web: tenant.WebNode{URL: srv.URL}}.Normalize()
	c, err := r.client(nodeClients{s: s, log: slog.New(slog.DiscardHandler)}, "")(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.WADO(t.Context(), "1.2.3", 1<<20, 0, func(context.Context, remote.Arrival) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if r.pacers["cloud"] == nil {
		t.Error("a retrieve read the node's answer without asking for its rate")
	}
}

// heldJobs is a tenant's database whose status and held jobs a test sets.
type heldJobs struct {
	tenant.Events
	tenant.Retrieves
	jobs []tenant.JobStateCount
	held int64
}

func (h heldJobs) StatusSnapshot(context.Context) (tenant.StatusSnapshot, error) {
	return tenant.StatusSnapshot{JobsInProgress: h.jobs}, nil
}

func (h heldJobs) RetrieveJobsHeld(context.Context, time.Time) (int64, error) { return h.held, nil }

// TestARetrieveThatWaitsForItsNodeIsNotAQueuedJob guards the metric an
// operator alerts on: a retrieve its node's window or rate holds is counted
// as waiting and not as queued, so a job made on Friday for the weekend
// raises no alert on the queue, while the other queued jobs still count.
func TestARetrieveThatWaitsForItsNodeIsNotAQueuedJob(t *testing.T) {
	jobs := []tenant.JobStateCount{{State: tenant.JobQueued, Jobs: 3}, {State: tenant.JobRunning, Jobs: 1}}
	running := tenant.JobStateCount{State: tenant.JobRunning, Jobs: 1}
	for held, want := range map[int64][]tenant.JobStateCount{
		0: jobs,
		2: {{State: jobsWaiting, Jobs: 2}, {State: tenant.JobQueued, Jobs: 1}, running},
		3: {{State: jobsWaiting, Jobs: 3}, running},
		9: {{State: jobsWaiting, Jobs: 3}, running},
	} {
		w := &operationsWatch{name: "lab", store: heldJobs{jobs: jobs, held: held}, now: time.Now, log: slog.New(slog.DiscardHandler)}
		if err := w.Check(t.Context()); err != nil {
			t.Fatal(err)
		}
		if m, _ := w.measure(); !reflect.DeepEqual(m.jobs, want) {
			t.Errorf("with %d held the jobs are %v, want %v", held, m.jobs, want)
		}
	}
}
