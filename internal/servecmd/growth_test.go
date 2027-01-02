// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/repair"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// The sizes the looks are counted at: what a look must not follow is there
// from the first page of it on.
const (
	growthSeries    = 60
	growthSends     = 30
	growthTransfers = 10
)

// loopLook is one look of a loop of a tenant's background work.
type loopLook struct {
	// loop is the loop as startSet starts it (loopsStarted).
	loop string
	testkit.GrowthOperation
}

// waiting is what there are n of for a loop's look: nothing of it is the
// loop's to do.
const waiting = "series archived and send jobs waiting, which no look needs"

// looks returns one look of every loop startSet starts, each with the cost
// it has on SQLite. A new loop is listed here with its look: until it is,
// TestEveryTenantLoopIsCounted names it.
func (g *growthRig) looks() []loopLook {
	g.t.Helper()
	g.w.setEngines(retentionEngines(g.t, g.workRig))
	g.w.transfers.Store(&transferDeps{pipes: &runningPipelines{}, reads: &checkedread.Slots{}, counts: &checkedread.Counts{}, values: g.w.values, d: g.w.d})
	g.w.retrieves.Store(&retrieveDeps{pipes: &runningPipelines{}})
	// Without it the loop of automatic repairs reads the setting and ends.
	if err := g.plain.SetSetting(g.ctx, "replica.repair", "auto", g.audit(), nil); err != nil {
		g.t.Fatal(err)
	}
	set, quarantine, quota, ops := g.startedOnce()

	log := slog.New(slog.DiscardHandler)
	w, st := g.w, g.db
	repairs := &tenantRepairs{w: w, name: "lab", st: st, open: w.openFor(place0(g.workRig), st), gate: nil, wake: make(chan struct{}, 1), log: log}
	retention := &tenantRetention{w: w, name: "lab", st: st, base: st, log: log}
	prepared := &tenantPrepared{w: w, name: "lab", st: st}
	holds, err := w.holdWriterOver(g.ctx, "lab", st, st)
	if err != nil {
		g.t.Fatal(err)
	}
	look := func(loop string, statements int, run func(ctx context.Context) error) loopLook {
		return loopLook{loop: loop, GrowthOperation: testkit.GrowthOperation{Name: "a look of " + loop, Rows: waiting, Statements: statements, Run: run}}
	}
	job := func(loop string, statements int, once func(ctx context.Context) (bool, error)) loopLook {
		return look(loop, statements, func(ctx context.Context) error {
			busy, err := once(ctx)
			if err == nil && busy {
				return errors.New("the look found work of its own, so it is not the look that finds none")
			}
			return err
		})
	}
	daily := look("ret.run", 18, retention.once)
	daily.Name = "the daily pass of ret.run"
	daily.Before = func(context.Context) error { retention.owed = true; return nil }
	return []loopLook{
		look("repl.Run", 5, func(ctx context.Context) error { _, err := set.repl.RunOnce(ctx); return err }),
		look("recalls.Run", 1, func(ctx context.Context) error { _, err := set.recalls.RunOnce(ctx); return err }),
		look("lag.Run", 2, set.lag.Check),
		look("w.quarantine.watch", 4, quarantine.Check),
		look("w.quota.watch", 4, quota.Check),
		look("w.ops.watch", 10, ops.Check),
		look("r.run", 5, func(ctx context.Context) error {
			runner, err := repairs.runner(ctx)
			if err != nil {
				return err
			}
			if _, err := runner.Run(ctx); !errors.Is(err, repair.ErrNotDue) {
				return fmt.Errorf("a repair was due: %w", err)
			}
			return nil
		}),
		look("r.autoLoop", 5, repairs.autoOnce),
		look("ret.run", 15, retention.once),
		daily,
		job("tenantBatches.run", 1, (&tenantBatches{w: w, name: "lab", st: st, base: st, log: log}).once),
		job("tenantRejections.run", 6, (&tenantRejections{w: w, name: "lab", st: st, base: st, log: log}).once),
		job("tenantSearchFills.run", 1, (&tenantSearchFills{w: w, name: "lab", st: st, log: log}).once),
		job("tenantSearchOwed.run", 1, (&tenantSearchOwed{w: w, name: "lab", st: st, log: log}).reader().Pass),
		job("tenantTopicBatches.run", 1, (&tenantTopicBatches{w: w, name: "lab", st: st, log: log}).once),
		job("tenantTransfers.run", 1, (&tenantTransfers{w: w, name: "lab", st: st, base: st, log: log}).once),
		job("tenantRetrieves.run", 1, (&tenantRetrieves{w: w, name: "lab", st: st, log: log}).once),
		job("tenantPackages.run", 4, (&tenantPackages{w: w, name: "lab", st: st, log: log, open: repairs.open}).once),
		job("tenantDeidCoverages.run", 1, (&tenantDeidCoverages{w: w, name: "lab", st: st, log: log}).once),
		// The loop itself sweeps nothing without the registry, whose part of
		// it, the tenant's key, reads one row.
		look("tenantWorklist.run", 8, func(ctx context.Context) error {
			_, err := worklist.Sweep(ctx, st, growthUIDKey, 24*time.Hour, w.now(), tenant.SettledCursor{At: w.now().Add(-time.Hour)})
			return err
		}),
		look("tenantPrepared.run", 12, func(ctx context.Context) error { return prepared.sweepBy(ctx, growthUIDKey) }),
		look("w.holdRecords", 7, func(ctx context.Context) error { _, err := holds.WriteOwed(ctx); return err }),
	}
}

// sweeps returns what the installation's loops that go through every tenant
// do in one: the parts of periodic that read a tenant's database.
func (g *growthRig) sweeps() []loopLook {
	g.t.Helper()
	db, ok := g.db.(interface {
		tenant.Packages
		tenant.StudyLinks
		tenant.Commitments
	})
	if !ok {
		g.t.Fatal("the tenant's database keeps no packages, study links or commitments")
	}
	return []loopLook{
		{"packageSweeper.round", testkit.GrowthOperation{Name: "one tenant of packageSweeper.round", Rows: waiting, Statements: 6,
			Run: func(ctx context.Context) error {
				_, err := sweepPackages(ctx, db, g.w.now())
				_, lerr := sweepStudyLinks(ctx, db, g.w.now())
				return errors.Join(err, lerr)
			}}},
		{"commitmentSweeper.round", testkit.GrowthOperation{Name: "one tenant of commitmentSweeper.round", Rows: waiting, Statements: 4,
			Run: func(ctx context.Context) error { _, err := db.SweepCommitments(ctx, g.w.now()); return err }}},
	}
}

// growthUIDKey stands for the tenant's UID key, by which an arrival is joined
// to a step or a study prepared; no row here was made with it.
var growthUIDKey = bytes.Repeat([]byte{0x42}, 32)

// startedOnce starts the tenant's work as the server does, takes the
// workers only startSet makes, and stops it, so that nothing runs beside
// what is counted.
func (g *growthRig) startedOnce() (*tenantSet, *quarantineWatch, *quotaWatch, *operationsWatch) {
	g.t.Helper()
	g.start()
	set := g.w.set("lab")
	var quarantine *quarantineWatch
	var quota *quotaWatch
	var ops *operationsWatch
	g.waitFor("the watches to be running", time.Minute, func() bool {
		g.w.quarantine.mu.Lock()
		quarantine = g.w.quarantine.m["lab"]
		g.w.quarantine.mu.Unlock()
		g.w.quota.mu.Lock()
		quota = g.w.quota.m["lab"]
		g.w.quota.mu.Unlock()
		g.w.ops.mu.Lock()
		ops = g.w.ops.m["lab"]
		g.w.ops.mu.Unlock()
		return quarantine != nil && quota != nil && ops != nil
	})
	if err := g.w.Quiesce(g.ctx, "lab"); err != nil {
		g.t.Fatal(err)
	}
	return set, quarantine, quota, ops
}

// TestALookCostsTheSameHoweverManyRows guards every loop of a tenant's
// background work against reading the tenant again at each look: with four
// times the series archived and the jobs of other kinds waiting, a look
// that finds nothing of its own sends the statements it sent before, and no
// more than its entry says. Then no statement of a look may read every row
// of the instances or the series, which its count does not show: each is
// planned at the last size, and wholeReads lists the ones that may.
func TestALookCostsTheSameHoweverManyRows(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, g *growthRig) {
		g.addSeries(growthSeries)
		g.addSends(growthSends)
		looks := append(g.looks(), g.sweeps()...)
		operations := make([]testkit.GrowthOperation, len(looks))
		for i, l := range looks {
			operations[i] = l.GrowthOperation
		}
		results := testkit.MeasureGrowth(g.ctx, t, g.counters, func() {
			g.addSeries(3 * growthSeries)
			g.addSends(3 * growthSends)
		}, operations)
		g.check(t, results)

		// While a repair waits, its loop reads the largest instance once an
		// hour: planned with the others, not counted, as the hour passes once.
		if _, err := g.plain.CreateJob(g.ctx, tenant.NewJob{ID: "repair-1", Kind: tenant.JobRepair, Created: time.Now(),
			Repair: &tenant.RepairJob{Storage: "main", All: true}}, g.audit(), nil); err != nil {
			t.Fatal(err)
		}
		g.counters.Statements.Take()
		if _, err := (&tenantRepairs{w: g.w, name: "lab", st: g.db, open: g.w.openFor(place0(g.workRig), g.db),
			log: slog.New(slog.DiscardHandler)}).runner(g.ctx); err != nil {
			t.Fatal(err)
		}
		results = append(results, testkit.GrowthResult{GrowthOperation: testkit.GrowthOperation{Name: "r.run while a repair waits"},
			Large: testkit.GrowthCost{Statements: g.counters.Statements.Take()}})
		g.checkPlans(t, results)
	})
}

// TestALookReadsEveryTransferEverMade guards the one growth known among the
// looks from growing further: the transfer loop lists every transfer job,
// those ended too, and reads each one's rows on their own.
func TestALookReadsEveryTransferEverMade(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, g *growthRig) {
		g.addSeries(1)
		g.looks() // For what the loop is given; its looks are not counted here.
		made := 0
		add := func(n int) {
			patients, err := g.plain.ListPatients(g.ctx, tenant.PatientFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1})
			if err != nil || len(patients.Items) == 0 {
				t.Fatalf("no patient to transfer: %v", err)
			}
			for range n {
				made++
				id := fmt.Sprintf("transfer-%05d", made)
				if _, err := g.plain.QueueTransfer(g.ctx, tenant.TransferQueue{ID: id, Target: tenant.JobTarget{PatientLabel: patients.Items[0].Label},
					TargetTenant: "other", TargetTenantID: "t-other", Receiver: "xfer", SourceTenant: "lab", Reason: "moved to other", KeyID: "k-admin",
					Now: time.Now()}, g.audit(), nil); err != nil {
					t.Fatal(err)
				}
				if _, err := g.plain.CancelJob(g.ctx, id, time.Now(), g.audit(), nil); err != nil {
					t.Fatal(err)
				}
			}
		}
		add(growthTransfers)
		transfers := &tenantTransfers{w: g.w, name: "lab", st: g.db, base: g.db, log: slog.New(slog.DiscardHandler)}
		g.check(t, testkit.MeasureGrowth(g.ctx, t, g.counters, func() { add(3 * growthTransfers) }, []testkit.GrowthOperation{
			{Name: "a look of tenantTransfers.run over ended transfers", Rows: "transfer jobs ended", Statements: 31,
				Rise: testkit.GrowthRise{Statements: 9 * growthTransfers, Known: true, Why: "the loop lists every transfer job ever made and fills in each"},
				Run:  func(ctx context.Context) error { _, err := transfers.once(ctx); return err }},
		}))
	})
}

// commitsCounted is the tenant's database that is not counted, but for the
// commit of a series.
type commitsCounted struct {
	tenant.Pipeline
	counted tenant.Pipeline
}

// CommitSeries commits through the counted database.
func (c commitsCounted) CommitSeries(ctx context.Context, s tenant.SeriesCommit) (tenant.Series, error) {
	return c.counted.CommitSeries(ctx, s)
}

// TestACommitCostsTheSameHoweverManyRows guards the commit of a series: in
// a tenant four times as large it costs the same.
func TestACommitCostsTheSameHoweverManyRows(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, g *growthRig) {
		g.addSeries(growthSeries)
		commits := commitsCounted{Pipeline: g.plain, counted: g.db}
		g.check(t, testkit.MeasureGrowth(g.ctx, t, g.counters, func() { g.addSeries(3 * growthSeries) }, []testkit.GrowthOperation{
			{Name: "the commit of a series", Rows: "series archived before it", Statements: 65, Before: g.nextPatient,
				Run: func(ctx context.Context) error { return g.generate(ctx, commits, 1, 1, false) }},
		}))
		// On SQLite a row's statement crosses no network, and one transaction
		// commits at most tenant.MaxSeriesCommit rows; on Postgres the rows of
		// a commit go in one statement however many they are.
		rise := testkit.GrowthRise{Statements: 225, Why: "three statements of SQLite's for each instance committed"}
		if g.postgres != "" {
			rise = testkit.GrowthRise{}
		}
		each := 25
		g.check(t, testkit.MeasureGrowth(g.ctx, t, g.counters, func() { each *= 4 }, []testkit.GrowthOperation{
			{Name: "the commit of a series of n instances", Rows: "instances in the series", Statements: 137, Rise: rise, Before: g.nextPatient,
				Run: func(ctx context.Context) error { return g.generate(ctx, commits, 1, each, false) }},
		}))
	})
}

// receptionSteps is how many units of work take a reception from its first
// file to done.
const receptionSteps = 5

// receptionBeside are the statements a running pipeline sends by its timers
// and not for a reception: how many of them fall into one is a question of
// how long it took.
var receptionBeside = []string{
	// A worker's look for due work, of each kind, several times a second.
	"FROM work WHERE kind = ",
	// The mark of a change, which SQLite sets at the end of each look too.
	"SELECT total_changes()", "UPDATE change_mark SET n = n + 1", "INSERT INTO change_log ",
	// The receiver's configuration, kept for a second of the pipeline's clock.
	"created, updated FROM receivers WHERE name = ",
	// Whether the storage is being switched, kept for a while too.
	"FROM storage_switches WHERE primary_name = ",
}

// TestAReceptionCostsTheSameHoweverManyRows guards a whole reception, one
// file received, its study quiet, named, archived and done, through the
// server's own pipeline: in a tenant four times as large it sends the same
// statements and asks the same of its storage.
func TestAReceptionCostsTheSameHoweverManyRows(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, g *growthRig) {
		g.addSeries(growthSeries)
		// The pipeline's clock moves only past each study's quiet period: on a
		// slow machine a reception would else write its progress event, which it
		// owes after five seconds at a step, in one run and not in the next. With
		// the longest lease no step is renewed, or lost and taken again, either.
		clock := &stillClock{start: time.Now()}
		g.clock, g.lease = clock, tenant.MaxLease
		p := g.pipeline()
		// A pipeline that starts passes once over the series archived before it,
		// beside the receptions; the last of its passes is marked when it ends.
		g.waitFor("the passes of the pipeline's start to end", time.Minute, func() bool {
			ended, err := g.plain.PassEnded(g.ctx, tenant.PassDefacing)
			if err != nil {
				t.Fatal(err)
			}
			return ended
		})
		received := 0
		g.check(t, testkit.MeasureGrowth(g.ctx, t, g.counters, func() { g.addSeries(3 * growthSeries) }, []testkit.GrowthOperation{
			{Name: "a reception from its first file to archived", Rows: "series archived before it", Statements: 238, Requests: 6, Beside: receptionBeside,
				Run: func(ctx context.Context) error {
					received++
					out := p.Accept(ctx, receive.Arrival{Receiver: "dimse", Body: bytes.NewReader(studyFile(t, received)),
						Caller: tenant.Caller{CallingAETitle: "SCANNER", Address: "192.0.2.7:40000"}})
					if out.Status != receive.Received {
						return fmt.Errorf("the file was answered %v (%s)", out.Status, out.Reason)
					}
					// The file is recorded after it is answered, and its study's quiet
					// period, 20 s, begins then.
					if err := g.waitRecorded(received); err != nil {
						return err
					}
					// The first look whether the study is quiet comes after the least
					// quiet period there is, and puts the next off to the receiver's.
					clock.skip(tenant.MinQuietPeriod)
					if err := g.waitSteps(p, receptionSteps*(received-1)+1); err != nil {
						return err
					}
					clock.skip(time.Minute)
					if err := g.waitReceptions(received); err != nil {
						return err
					}
					return g.waitSteps(p, receptionSteps*received)
				}},
		}))
	})
}

// studyFile returns the n-th copy of a public test file, each a study,
// a series and an instance of its own: the last four digits of each UID are
// changed, so no length is.
func studyFile(t *testing.T, n int) []byte {
	t.Helper()
	file, err := os.ReadFile(filepath.Join(workCorpus, "MR_small.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := header.Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []naming.Tag{naming.NewTag(0x0020, 0x000D), naming.NewTag(0x0020, 0x000E), naming.NewTag(0x0008, 0x0018)} {
		uid, _ := h.Lookup(tag)
		if len(uid) < 5 {
			t.Fatalf("the file has no UID at %v", tag)
		}
		file = bytes.ReplaceAll(file, []byte(uid), []byte(fmt.Sprintf("%s%04d", uid[:len(uid)-4], 1000+n)))
	}
	return file
}
