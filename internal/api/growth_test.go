// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// The sizes the requests are counted at, and the page each list is asked
// for, which both sizes fill.
const (
	growthSeries = 60
	growthJobs   = 30
	growthFiles  = 8
	growthPage   = 5
)

// growthRig is an installation whose tenant lab1 is open twice: the server's
// database, whose statements are counted with the master's, and plain, which
// the test writes through.
type growthRig struct {
	*placeFixture
	plain    tenant.Pipeline
	counters testkit.GrowthCounters
	// postgres says lab1 is on Postgres. The costs the table states are
	// SQLite's: on Postgres only their growth is held, and the master, which
	// stays on SQLite, is not counted.
	postgres bool
	study    int
	jobs     int
}

// newGrowthRig makes the rig with lab1 on SQLite, or on Postgres at an
// address that is not empty.
func newGrowthRig(t *testing.T, address string) *growthRig {
	t.Helper()
	// The registry looks at each tenant once an hour, so never while a
	// request is counted.
	e := newEnvChecking(t, time.Hour)
	g := &growthRig{placeFixture: &placeFixture{fixture: &fixture{env: e}}, postgres: address != ""}
	var plainly interface {
		Open(ctx context.Context, id, name, address string) (tenant.Store, error)
	} = driver.SQLiteTenants{DataDir: e.data}
	if g.postgres {
		plainly = driver.PostgresTenants{}
		e.pg.real = driver.PostgresTenants{}
		var counted string
		counted, g.counters.Statements = testkit.CountPostgres(t, address)
		if o := call(e.as(local).tenants.CreateTenant, &v1.CreateTenantRequest{Name: "lab1",
			DatabaseType: v1.DatabaseType_DATABASE_TYPE_POSTGRES, DatabaseAddress: counted}); o.err != nil {
			t.Fatal(o.err)
		}
	} else {
		e.tenant("lab1")
		g.counters.Statements = testkit.CountSQLite(t, e.master, e.pipelineOf("lab1"))
	}
	row, err := e.master.TenantByName(ctx, "lab1")
	if err != nil {
		t.Fatal(err)
	}
	st, err := plainly.Open(ctx, row.ID, "lab1", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	var ok bool
	if g.plain, ok = st.(tenant.Pipeline); !ok {
		t.Fatal("the tenant's database keeps no pipeline")
	}

	g.root = filepath.Join(e.dir, "roots", "fast")
	if err := os.MkdirAll(g.root, 0o700); err != nil {
		t.Fatal(err)
	}
	g.setSetting(installation(), settings.StorageDirectoryRoots, "fast="+g.root)
	g.setSetting(tenantScope("lab1"), settings.ReceiverPorts, "11112-11113")
	g.setSetting(tenantScope("lab1"), settings.ReceiverAllowAsReceived, "true")
	return g
}

// labeledLast is a tenant's database that labels the patients written
// through it after every patient named by the server's own rule.
type labeledLast struct{ tenant.Pipeline }

// StepReception takes the step, the patient's label moved last.
func (l labeledLast) StepReception(ctx context.Context, s tenant.ReceptionStep, hook tenant.StepHook) (tenant.Reception, error) {
	if s.PatientLabel != "" {
		s.PatientLabel = "z" + s.PatientLabel
	}
	return l.Pipeline.StepReception(ctx, s, hook)
}

// CommitSeries commits the series under the label moved last.
func (l labeledLast) CommitSeries(ctx context.Context, c tenant.SeriesCommit) (tenant.Series, error) {
	c.PatientLabel = "z" + c.PatientLabel
	c.Instances = slices.Clone(c.Instances)
	for i := range c.Instances {
		key, err := layout.InstanceKey(label.Path{Patient: c.PatientLabel, Study: c.StudyLabel, Series: c.SeriesLabel}, c.Instances[i].SOPInstanceUID)
		if err != nil {
			return tenant.Series{}, err
		}
		c.Instances[i].Key = key
	}
	return l.Pipeline.CommitSeries(ctx, c)
}

// addSeries adds n generated series of each instances, uncounted.
func (g *growthRig) addSeries(t *testing.T, n, each int) {
	t.Helper()
	// The generator makes neither when they are there: its own receiver would
	// take the port and title the rig's has, its own storage is in no
	// directory root of the rig's.
	if _, err := g.plain.Receiver(ctx, testkit.GenReceiver); err != nil {
		if err := os.MkdirAll(filepath.Join(g.root, "lab1", "synthetic"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := g.plain.CreateStorage(ctx, tenant.Storage{Name: testkit.GenStorage, Type: tenant.StorageDirectory, Tier: tenant.TierOnline,
			Directory: tenant.DirectoryStorage{Root: "fast", Path: "synthetic"}}, g.now(), g.setupEntry(), nil); err != nil {
			t.Fatal(err)
		}
		if _, err := g.plain.CreateReceiver(ctx, tenant.Receiver{Name: testkit.GenReceiver, Type: tenant.ReceiverDIMSE, Storage: "main",
			QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes,
			DIMSE: tenant.DIMSEReceiver{Port: 11113, AETitle: "SYNTHETIC"}}, g.now(), g.setupEntry(), nil); err != nil {
			t.Fatal(err)
		}
	}
	made, err := testkit.GenerateTenant(ctx, labeledLast{g.plain}, testkit.TenantShape{Instances: int64(n * each), SeriesInstances: each, SearchRows: true,
		Seed: 7, FirstStudy: g.study, Profiles: []testkit.FileProfile{testkit.ProfileOf(t, corpusFile(t, "MR_small.dcm"))}})
	if err != nil {
		t.Fatal(err)
	}
	g.study = made.NextStudy
}

// addJobs queues n send jobs, uncounted.
func (g *growthRig) addJobs(t *testing.T, n int) {
	t.Helper()
	if g.jobs == 0 {
		if _, err := g.plain.CreateSender(ctx, tenant.Sender{Name: "pacs", Type: tenant.SenderDIMSE, Enabled: true,
			DIMSE: tenant.DIMSESender{Host: "pacs.example", Port: 4242, CalledAETitle: "PACS", CallingAETitle: "NOPACS"}},
			g.now(), g.setupEntry(), nil); err != nil {
			t.Fatal(err)
		}
	}
	patients, err := g.plain.(tenant.CatalogReads).ListPatients(ctx, tenant.PatientFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1})
	if err != nil || len(patients.Items) == 0 {
		t.Fatalf("no patient to send: %v", err)
	}
	for range n {
		g.jobs++
		if _, err := g.plain.CreateJob(ctx, tenant.NewJob{ID: fmt.Sprintf("send-%05d", g.jobs), Sender: "pacs",
			Target: tenant.JobTarget{PatientLabel: patients.Items[0].Label}, Created: g.now()}, g.setupEntry(), nil); err != nil {
			t.Fatal(err)
		}
	}
}

// seriesOf returns the labels of a series of each instances, made now.
func (g *growthRig) seriesOf(t *testing.T, each int) label.Path {
	t.Helper()
	held := map[label.Path]bool{}
	list := func() (out label.Path) {
		p, err := g.plain.(tenant.CatalogReads).ListSeries(ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1000})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range p.Items {
			path := label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
			if !held[path] {
				out = path
			}
			held[path] = true
		}
		return out
	}
	list()
	g.addSeries(t, 1, each)
	return list()
}

// TestARequestCostsTheSameHoweverManyRows guards the requests a client
// pages and looks with against reading the tenant row by row: each asks for a page of
// a fixed size, or for one object, and in a tenant four times as large sends
// the statements it sent before, and no more than its entry says. What the
// metadata of a series answers has an item for each instance, so there the
// instances are what there are n of.
func TestARequestCostsTheSameHoweverManyRows(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { requestsCounted(t, newGrowthRig(t, "")) })
	t.Run("postgres", func(t *testing.T) {
		address, ok := testkit.PostgresSchema(t)
		if !ok {
			t.Skip("no Postgres to count statements on")
		}
		requestsCounted(t, newGrowthRig(t, address))
	})
}

// requestsCounted counts every request of the table over g.
func requestsCounted(t *testing.T, g *growthRig) {
	// The files of one series, archived by a real reception, since its
	// metadata is read from the storage: through the plain database, so the
	// pipeline beside the requests counts for nothing.
	files := testkit.NewGenerator(t, corpusFile(t, "MR_small.dcm"))
	some := func(from, to int) [][]byte {
		var out [][]byte
		for i := from; i < to; i++ {
			r, _ := files.File(i, 512)
			b, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, b)
		}
		return out
	}
	received := some(0, growthFiles)
	// A search by DICOMweb reads the metadata files of the series it answers,
	// which the generated rows lack. So a page of files is archived too, each
	// a study of its own, which every list answers first: they are newer than
	// the generated rows and come before them by label (labeledLast).
	for last := '1'; last <= '0'+growthPage; last++ {
		f := corpusFile(t, "MR_small.dcm")
		for _, uid := range []header.Attribute{header.StudyUID, header.SeriesUID, header.SOPInstanceUID} {
			f = reUIDOf(t, f, uid, byte(last))
		}
		received = append(received, f)
	}
	a := receiveArchiveVia(t, g.placeFixture, received, func(tenant.Pipeline) tenant.Pipeline { return g.plain })
	a.settle(t)
	first := some(0, 1)[0]
	h, err := header.Read(bytes.NewReader(first), int64(len(first)))
	if err != nil {
		t.Fatal(err)
	}
	studyUID, _ := h.UID(header.StudyUID)
	seriesUID, _ := h.UID(header.SeriesUID)
	g.addSeries(t, growthSeries, 1)
	g.addJobs(t, growthJobs)
	series := g.seriesOf(t, growthSeries)

	reader, readerID := g.key(g.onTenant("lab1", master.RoleReader))
	masked, maskedID := g.maskedKey(g.onTenant("lab1", master.RoleReader))
	// The first request with a key records its use, by a worker no answer
	// waits for and FlushAudit does not either, so the write could land in any
	// later request's count. Recorded here it is not due again for a minute
	// of the test's clock, which counts microseconds.
	for _, id := range []string{readerID, maskedID} {
		if _, err := g.master.MarkKeyUsed(ctx, id, g.now(), "127.0.0.1"); err != nil {
			t.Fatal(err)
		}
	}
	web := serveWeb(t, g.env)
	const rows = "rows of the tenant beyond the page"
	asked := func(name, rows string, statements int, run func() error) testkit.GrowthOperation {
		return testkit.GrowthOperation{Name: name, Rows: rows, Statements: statements, Run: func(context.Context) error {
			if err := run(); err != nil {
				return err
			}
			// The entry of the audit log is written beside the answer.
			g.flush()
			return nil
		}}
	}
	get := func(c caller, path string) func() error {
		return func() error {
			if got := web.get(t, http.MethodGet, webPath(path), c, "Accept", "application/dicom+json"); got.status != http.StatusOK {
				return fmt.Errorf("answered %d: %s", got.status, clipBody(got.body))
			}
			return nil
		}
	}
	page := fmt.Sprintf("?limit=%d", growthPage)
	var operations []testkit.GrowthOperation
	for _, k := range []struct {
		name string
		c    caller
		// cost are the statements of the requests below, in their order.
		cost [9]int
	}{
		{"", reader, [9]int{9, 11, 12, 10, 14, 43, 44, 38, 25}},
		{", masked key", masked, [9]int{31, 13, 14, 12, 16, 76, 9, 9, 9}},
	} {
		c := g.as(k.c)
		operations = append(operations,
			asked("a page of patients"+k.name, rows, k.cost[0], func() error {
				return call(c.catalog.ListPatients, &v1.ListPatientsRequest{Tenant: "lab1", PageSize: growthPage}).err
			}),
			asked("a page of studies"+k.name, rows, k.cost[1], func() error {
				return call(c.catalog.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1", PageSize: growthPage}).err
			}),
			asked("a page of series"+k.name, rows, k.cost[2], func() error {
				return call(c.catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1", PageSize: growthPage}).err
			}),
			asked("GetSeries"+k.name, "instances of the series", k.cost[3], func() error {
				return call(c.catalog.GetSeries, &v1.GetSeriesRequest{Tenant: "lab1", PatientLabel: series.Patient,
					StudyLabel: series.Study, SeriesLabel: series.Series}).err
			}),
			asked("a page of jobs"+k.name, rows, k.cost[4], func() error {
				return call(c.jobs.ListJobs, &v1.ListJobsRequest{Tenant: "lab1", PageSize: growthPage}).err
			}),
			asked("the status of a tenant"+k.name, "rows of the tenant", k.cost[5], func() error {
				return call(c.monitor.GetStatus, &v1.GetStatusRequest{Scope: tenantScope("lab1")}).err
			}),
			asked("QIDO-RS, a page of studies"+k.name, rows, k.cost[6], get(k.c, "studies"+page)),
			asked("QIDO-RS, a page of series"+k.name, rows, k.cost[7], get(k.c, "series"+page)),
			asked("QIDO-RS, a page of instances"+k.name, rows, k.cost[8], get(k.c, "instances"+page)),
		)
	}
	// The API lists no instances but by DICOMweb.
	archived := "studies/" + studyUID + "/series/" + seriesUID
	operations = append(operations,
		asked("QIDO-RS, a page of a series' instances", "instances of the series beyond the page", 18, get(reader, archived+"/instances"+page)),
		asked("WADO-RS, the metadata of a series", "instances the answer holds, read a page of a thousand at a time", 23,
			get(reader, archived+"/metadata")),
	)
	for i := range operations {
		if operations[i].Name == "the status of a tenant, masked key" {
			operations[i].Rows = "send jobs waiting"
			operations[i].Rise = testkit.GrowthRise{Statements: 3 * growthJobs, Known: true,
				Why: "a masked key's jobs in progress are counted from the list of them, which reads for each send job whether it is paused"}
		}
	}
	results := testkit.MeasureGrowth(ctx, t, g.counters, func() {
		g.addSeries(t, 3*growthSeries, 1)
		g.addJobs(t, 3*growthJobs)
		series = g.seriesOf(t, 4*growthSeries)
		a.send(t, "scanner1", some(growthFiles, 4*growthFiles)...)
		a.settle(t)
	}, operations)
	t.Logf("\n%s", testkit.GrowthTable(results))
	for _, r := range results {
		if p := r.Problem(!g.postgres); p != "" {
			t.Error(p)
		}
	}
}
