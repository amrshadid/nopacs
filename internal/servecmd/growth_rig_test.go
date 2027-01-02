// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// growthRig is a workRig whose database is open twice: db, which the work
// under test is given, counts its statements, and plain, which the test
// writes and waits through, does not.
type growthRig struct {
	*workRig
	plain    tenantDB
	counters testkit.GrowthCounters
	// postgres is the database's address when it is on Postgres. The costs
	// the tables state are SQLite's: on Postgres only their growth is held.
	postgres string

	profiles []testkit.FileProfile
	study    int // the next study to generate
	sends    int // the send jobs made
}

// onEachDatabase runs f over a growthRig on SQLite, and on Postgres where
// one is given.
func onEachDatabase(t *testing.T, f func(t *testing.T, g *growthRig)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { f(t, newGrowthRig(t, "")) })
	t.Run("postgres", func(t *testing.T) {
		address, ok := testkit.PostgresSchema(t)
		if !ok {
			t.Skip("no Postgres to count statements on")
		}
		f(t, newGrowthRig(t, address))
	})
}

// newGrowthRig makes the rig on SQLite, or on Postgres at an address that
// is not empty.
func newGrowthRig(t *testing.T, postgres string) *growthRig {
	t.Helper()
	base := t.TempDir()
	t.Cleanup(func() { releaseFiles(t, filepath.Join(base, "data", "tenants")) })
	var tenants tenantOpener = driver.SQLiteTenants{DataDir: filepath.Join(base, "data")}
	if postgres != "" {
		tenants = driver.PostgresTenants{}
	}
	g := &growthRig{workRig: newWorkRigOn(t, base, true, tenants, postgres), postgres: postgres}
	g.plain = g.db

	counted := postgres
	if postgres != "" {
		counted, g.counters.Statements = testkit.CountPostgres(t, postgres)
	}
	st, err := tenants.Open(g.ctx, workTenantID, "lab", counted)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Logf("closing the tenant's counted database: %v", err)
		}
	})
	if g.db, err = dbOf(st); err != nil {
		t.Fatal(err)
	}
	if postgres == "" {
		g.counters.Statements = testkit.CountSQLite(t, st)
	}
	g.requests = &testkit.StorageRequests{}
	g.counters.Requests = g.requests

	for _, name := range []string{"MR_small.dcm", "ct5n-2062.dcm"} {
		b, err := os.ReadFile(filepath.Join(workCorpus, name)) // #nosec G304 -- a test's own file names.
		if err != nil {
			t.Fatal(err)
		}
		g.profiles = append(g.profiles, testkit.ProfileOf(t, b))
	}
	if _, err := g.plain.CreateSender(g.ctx, tenant.Sender{Name: "pacs", Type: tenant.SenderDIMSE, Enabled: true,
		DIMSE: tenant.DIMSESender{Host: "pacs.example", Port: 4242, CalledAETitle: "PACS", CallingAETitle: "NOPACS"}},
		time.Now(), g.audit(), nil); err != nil {
		t.Fatal(err)
	}
	// The generator makes neither when they are there: its own receiver would
	// take the port and title the rig's has, its own storage is in no
	// directory root of the rig's.
	if err := os.MkdirAll(filepath.Join(g.root, "lab", "synthetic"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := g.plain.CreateStorage(g.ctx, tenant.Storage{Name: testkit.GenStorage, Type: tenant.StorageDirectory, Tier: tenant.TierOnline,
		Directory: tenant.DirectoryStorage{Root: "fast", Path: "synthetic"}}, time.Now(), g.audit(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := g.plain.CreateReceiver(g.ctx, tenant.Receiver{Name: testkit.GenReceiver, Type: tenant.ReceiverDIMSE, Storage: "main",
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes,
		DIMSE: tenant.DIMSEReceiver{Port: 11113, AETitle: "SYNTHETIC"}}, time.Now(), g.audit(), nil); err != nil {
		t.Fatal(err)
	}
	return g
}

// generate adds series series of each instances instances, through p, with
// the values a search reads or without, which are drawn for each series and
// so are not the same number of rows twice. It returns an error rather than
// failing, as an operation counted needs.
func (g *growthRig) generate(ctx context.Context, p tenant.Pipeline, series, each int, searched bool) error {
	made, err := testkit.GenerateTenant(ctx, p, testkit.TenantShape{Instances: int64(series * each), SeriesInstances: each,
		SearchRows: searched, Seed: 11, FirstStudy: g.study, Profiles: g.profiles})
	g.study = made.NextStudy
	return err
}

// nextPatient makes the next study generated one of a patient the tenant
// does not hold: a patient has at most four, and the first study of one
// costs a few statements more than the next.
func (g *growthRig) nextPatient(context.Context) error { g.study += 4; return nil }

// addSeries adds n series of one instance, uncounted.
func (g *growthRig) addSeries(n int) {
	g.t.Helper()
	if err := g.generate(g.ctx, g.plain, n, 1, true); err != nil {
		g.t.Fatal(err)
	}
}

// addSends queues n send jobs, each of a whole patient: jobs of a kind no
// loop of the tenant's background work works, which each of them must leave
// unread.
func (g *growthRig) addSends(n int) {
	g.t.Helper()
	patients, err := g.plain.ListPatients(g.ctx, tenant.PatientFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1})
	if err != nil || len(patients.Items) == 0 {
		g.t.Fatalf("no patient to send: %v", err)
	}
	for range n {
		g.sends++
		if _, err := g.plain.CreateJob(g.ctx, tenant.NewJob{ID: fmt.Sprintf("send-%05d", g.sends), Sender: "pacs",
			Target: tenant.JobTarget{PatientLabel: patients.Items[0].Label}, Created: time.Now()}, g.audit(), nil); err != nil {
			g.t.Fatal(err)
		}
	}
}

// waitReceptions waits until want receptions of the rig's own receiver are
// archived.
func (g *growthRig) waitReceptions(want int) error {
	return g.waitDimse(want, "archived", func(rc tenant.Reception) bool { return rc.State == reception.Done })
}

// waitRecorded waits until want receptions of the rig's own receiver have a
// file recorded.
func (g *growthRig) waitRecorded(want int) error {
	return g.waitDimse(want, "recorded", func(rc tenant.Reception) bool { return rc.Counts.FilesReceived > 0 })
}

// waitDimse waits until want receptions of the rig's own receiver are as is
// says, in a word what, reading through the database that is not counted.
func (g *growthRig) waitDimse(want int, what string, is func(tenant.Reception) bool) error {
	deadline := time.Now().Add(minWait)
	for {
		rs, _, err := g.plain.ListReceptions(g.ctx, tenant.ReceptionFilter{Receiver: "dimse"}, master.Page{Limit: 1000})
		if err != nil {
			return err
		}
		done := 0
		for _, rc := range rs {
			if is(rc) {
				done++
			} else if rc.State.Ended() {
				return fmt.Errorf("a reception ended %v: %s", rc.State, rc.Failure)
			}
		}
		if done >= want {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%d of %d receptions are %s", done, want, what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitSteps waits until the pipeline has finished want steps in all. A
// reception is done before its last step is: what the step still sends, its
// audit entry and the end of its unit of work, belongs to the reception and
// not to the next one.
func (g *growthRig) waitSteps(p *receive.Pipeline, want int) error {
	deadline := time.Now().Add(minWait)
	for {
		done, failed := p.Stats().StepsDone.Load(), p.Stats().StepsFailed.Load()
		switch {
		case failed > 0:
			return fmt.Errorf("%d steps failed and were tried again, so the reception cost more than it does", failed)
		case done == int64(want):
			return nil
		case done > int64(want), time.Now().After(deadline):
			return fmt.Errorf("the pipeline finished %d steps, want %d: when a reception takes more or fewer than %d, correct receptionSteps", done, want, receptionSteps)
		}
		time.Sleep(time.Millisecond)
	}
}

// check reports every operation whose cost is not what its entry says.
func (g *growthRig) check(t *testing.T, results []testkit.GrowthResult) {
	t.Helper()
	t.Logf("\n%s", testkit.GrowthTable(results))
	for _, r := range results {
		if p := r.Problem(g.postgres == ""); p != "" {
			t.Error(p)
		}
	}
}
