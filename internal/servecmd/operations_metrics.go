// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/dir"
	"github.com/amrshadid/nopacs/internal/obs"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/send"
)

// The names of the metrics an operator alerts on. Every label comes from a
// fixed set of the server or is a name an admin made (tenant, receiver,
// webhook, storage's driver), never a value of a file or of a request, so no label
// holds anything of a patient and the number of series is bounded.
const (
	metricFilesLanded   = "nopacs_receive_files_landed_total"
	metricFilesHeld     = "nopacs_receive_files_held_total"
	metricFilesDropped  = "nopacs_receive_files_dropped_total"
	metricFilesRefused  = "nopacs_receive_files_refused_total"
	metricStepFailures  = "nopacs_receive_step_failures_total"
	metricSendFailures  = "nopacs_send_failures_total"
	metricStorageErrors = "nopacs_storage_errors_total"
	metricIncomingFree  = "nopacs_incoming_free_bytes"
	metricIncomingTotal = "nopacs_incoming_total_bytes"
)

// incomingUsageTimeout bounds the read of the incoming disk's space at a
// scrape, so a disk that hangs delays a scrape by this much and no more.
const incomingUsageTimeout = 2 * time.Second

// each calls f for every published pipeline, in order of tenant name.
func (r *runningPipelines) each(f func(name string, p *receive.Pipeline)) {
	r.mu.Lock()
	names := make([]string, 0, len(r.pipes))
	pipes := make(map[string]*receive.Pipeline, len(r.pipes))
	for n, p := range r.pipes {
		names = append(names, n)
		pipes[n] = p
	}
	r.mu.Unlock()
	slices.Sort(names)
	for _, n := range names {
		f(n, pipes[n])
	}
}

// operationsCounters returns the counters an operator alerts on: what each
// tenant's pipeline received, held, refused and failed to step since it
// started, the instances that failed to send by code, the failed calls of
// the storages by driver and class, and the waits of the Postgres pools.
// Every metric is described with no sample when it has none, so the page that
// lists them holds them all.
func operationsCounters(pipes *runningPipelines, ops *operationsWatches, masterStore any) []obs.Counter {
	type family struct {
		name, help string
		value      func(*receive.Stats) int64
	}
	families := []family{
		{metricFilesLanded, "Files kept in a tenant's incoming area and acknowledged to their sender since its pipeline started, by tenant: the reception rate is its rate.",
			func(s *receive.Stats) int64 { return s.Landed.Load() }},
		{metricFilesHeld, "Files a tenant's pipeline held in quarantine on reception since it started, by tenant.",
			func(s *receive.Stats) int64 { return s.Held.Load() }},
		{metricFilesRefused, "Files a tenant's pipeline refused as a temporary failure (its incoming area or its storage full, or a limit) since it started, by tenant.",
			func(s *receive.Stats) int64 { return s.Refused.Load() }},
		{metricStepFailures, "Attempts at a step of a tenant's reception pipeline that failed since it started, by tenant; each is tried again.",
			func(s *receive.Stats) int64 { return s.StepsFailed.Load() }},
	}
	var names []string
	var stats []*receive.Stats
	if pipes != nil {
		pipes.each(func(n string, p *receive.Pipeline) { names, stats = append(names, n), append(stats, p.Stats()) })
	}
	var out []obs.Counter
	for _, f := range families {
		if len(names) == 0 {
			out = append(out, obs.Counter{Name: f.name, Help: f.help, Empty: true})
			continue
		}
		for i, s := range stats {
			out = append(out, obs.Counter{Name: f.name, Help: f.help, Value: uint64(max(f.value(s), 0)), Labels: []string{"tenant", names[i]}})
		}
	}
	const dropHelp = "Files a receiver's discard rules dropped since its tenant's pipeline started, by tenant and receiver: not archived, their bytes removed, counted in the receiver's rule hits."
	dropped := false
	for i, s := range stats {
		n := s.Dropped.Load()
		for _, receiver := range slices.Sorted(maps.Keys(n)) {
			dropped = true
			out = append(out, obs.Counter{Name: metricFilesDropped, Help: dropHelp, Value: uint64(max(n[receiver], 0)),
				Labels: []string{"tenant", names[i], "receiver", receiver}})
		}
	}
	if !dropped {
		out = append(out, obs.Counter{Name: metricFilesDropped, Help: dropHelp, Empty: true})
	}
	const sendHelp = "Instances a send did not deliver whole since the server started, by the failure's code (peer_refused, peer_warning, damaged_in_storage and the rest of the contract's list)."
	if fails := send.FailureCounts(); len(fails) > 0 {
		for _, c := range fails {
			out = append(out, obs.Counter{Name: metricSendFailures, Help: sendHelp, Value: c.Instances, Labels: []string{"code", c.Code}})
		}
	} else {
		out = append(out, obs.Counter{Name: metricSendFailures, Help: sendHelp, Empty: true})
	}
	for _, c := range blob.ErrorCounts() {
		out = append(out, obs.Counter{Name: metricStorageErrors, Value: c.Calls, Labels: []string{"driver", c.Driver, "class", c.Class},
			Help: "Calls to a storage that failed since the server started, by its driver (directory, s3) and class (unavailable: unreachable, refused or closed; internal: unexpected). A key that holds nothing and a call a caller canceled are not counted."})
	}
	if ops != nil {
		out = append(out, ops.poolCounters(masterStore)...)
	}
	return out
}

// incomingUsage returns how the space of the incoming area's disk is read:
// the area is opened for reading only, which creates and sweeps nothing.
func incomingUsage(dataDir string) func(context.Context) (blob.Usage, error) {
	root := filepath.Join(dataDir, IncomingDirName)
	return func(ctx context.Context) (blob.Usage, error) {
		s, err := dir.OpenForReading(root)
		if err != nil {
			return blob.Usage{}, err
		}
		defer func() { _ = s.Close() }()
		return s.Usage(ctx)
	}
}

// operationsGauges returns the gauges an operator alerts on that no tenant's
// look keeps: the incoming area's disk, read now, and the last backup.
func operationsGauges(incoming func(context.Context) (blob.Usage, error), backups *backupWatch) []obs.Gauge {
	const (
		freeHelp  = "Free bytes on the disk of the incoming area, where received files wait before they are archived; below the reserve, receivers refuse new files. Absent where the system cannot report it."
		totalHelp = "Bytes of the disk of the incoming area."
	)
	var out []obs.Gauge
	known := false
	if incoming != nil {
		ctx, cancel := context.WithTimeout(context.Background(), incomingUsageTimeout)
		u, err := incoming(ctx)
		cancel()
		if err == nil && u.Known {
			known = true
			out = append(out, obs.Gauge{Name: metricIncomingFree, Help: freeHelp, Value: float64(u.Free)},
				obs.Gauge{Name: metricIncomingTotal, Help: totalHelp, Value: float64(u.Total)})
		}
	}
	if !known {
		out = append(out, obs.Gauge{Name: metricIncomingFree, Help: freeHelp, Empty: true}, obs.Gauge{Name: metricIncomingTotal, Help: totalHelp, Empty: true})
	}
	if backups != nil {
		out = append(out, backups.gauges()...)
	}
	return out
}
