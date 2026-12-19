// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"strconv"
	"sync"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// datasetStats is how many members' files one resolution asks the storages
// for at once.
const datasetStats = 8

// Why a member's bytes cannot be read now, as ResolvedDatasetMember.detail
// says it: never a key or a storage's own words.
const (
	offlineTier    = "its file is held in a tier its storage cannot read at once"
	offlineMissing = "its file is missing from its storage"
	offlineDamaged = "its file on the storage is not what was archived"
	offlineRefused = "its storage answered with an error when asked for it"
	offlineSilent  = "its storage does not answer"
)

// ResolveDataset answers a page of a snapshot's members with what became of
// each.
func (s datasetService) ResolveDataset(ctx context.Context, req *v1.ResolveDatasetRequest) (*v1.ResolveDatasetResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.DatasetServiceResolveDatasetProcedure)
	if err != nil {
		return nil, err
	}
	var asked map[string]string
	if req.GetCatalogOnly() {
		asked = map[string]string{detailCatalogOnly: "true"}
	}
	p, st, err := c.inTenant(readingOnly(ctx), d, req.GetTenant(), asked)
	if err != nil {
		return nil, err
	}
	fail := func(err error) error { return c.failIn(d, st, err) }
	got, next, err := datasetPage(ctx, d, p, req.GetId(), req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, fail(err)
	}
	offline := make([]string, len(got))
	if !req.GetCatalogOnly() {
		if offline, err = c.offlineMembers(ctx, d, p, req.GetTenant(), got); err != nil {
			return nil, fail(err)
		}
	}
	out := &v1.ResolveDatasetResponse{NextPageToken: next}
	tally := map[v1.DatasetMemberState]int64{}
	for i, m := range got {
		r := &v1.ResolvedDatasetMember{Member: datasetMemberMessage(d.Masked(), m.DatasetMember), Correction: m.Correction}
		switch {
		case m.State == tenant.DatasetSuperseded:
			r.State, r.CurrentRevision = v1.DatasetMemberState_DATASET_MEMBER_STATE_SUPERSEDED, int32(m.CurrentRevision) //nolint:gosec // G115: bounded by layout.MaxRevision.
		case m.State == tenant.DatasetWithdrawn:
			r.State = v1.DatasetMemberState_DATASET_MEMBER_STATE_WITHDRAWN
		case offline[i] != "":
			r.State, r.Detail = v1.DatasetMemberState_DATASET_MEMBER_STATE_OFFLINE, offline[i]
		default:
			r.State = v1.DatasetMemberState_DATASET_MEMBER_STATE_CURRENT
		}
		tally[r.State]++
		out.Members = append(out.Members, r)
	}
	details := withDetails(asked, map[string]string{detailMembers: strconv.Itoa(len(got))})
	for _, state := range datasetStates {
		if n := tally[state.state]; n > 0 {
			out.Counts = append(out.Counts, &v1.DatasetMemberCount{State: state.state, Members: n})
			details[state.word] = strconv.FormatInt(n, 10)
		}
	}
	c.record(d, st, master.OutcomeDone, "", access.Facts{Object: req.GetId(), Details: details})
	return out, nil
}

// datasetStates are the states in the order they are counted, each with the
// word its count is recorded under.
var datasetStates = []struct {
	state v1.DatasetMemberState
	word  string
}{
	{v1.DatasetMemberState_DATASET_MEMBER_STATE_CURRENT, "current"},
	{v1.DatasetMemberState_DATASET_MEMBER_STATE_SUPERSEDED, "superseded"},
	{v1.DatasetMemberState_DATASET_MEMBER_STATE_WITHDRAWN, "withdrawn"},
	{v1.DatasetMemberState_DATASET_MEMBER_STATE_OFFLINE, "offline"},
}

// offlineMembers asks the storages whether the file of each current member
// can be read now, and answers why not for each that cannot, "" for the rest.
func (c *core) offlineMembers(ctx context.Context, d access.Decision, p tenant.Pipeline, name string, members []tenant.DatasetMemberNow) ([]string, error) {
	out := make([]string, len(members))
	release, err := c.reads.Take(ownerOf(d))
	if err != nil {
		return nil, err
	}
	defer release()
	askFiles(members, min(datasetStats, len(members)), out, func() (fileAsk, func()) {
		// Stores are one goroutine's.
		stores := c.newReadStores(p, name)
		return func(m tenant.DatasetMemberNow) (blob.Info, error) {
			info, _, err := stores.Stat(ctx, checkedread.InstanceObject(m.Instance, m.NowSeriesUID, m.Path))
			return info, err
		}, stores.Close
	})
	// A request that ended answers every Stat with its end, which says nothing
	// of the files.
	if err := ctx.Err(); err != nil {
		return nil, fault.Wrap(fault.Unavailable, err, "the request ended while the storages were asked")
	}
	return out, nil
}

// fileAsk asks a member's storage for its file, without reading it.
type fileAsk func(tenant.DatasetMemberNow) (blob.Info, error)

// askFiles asks for the file of each current member with as many workers,
// each asking through its own begin, and writes why each cannot be read now
// to out. A storage that did not answer once is not asked again: its other
// members are answered the same, so one that is down costs its timeout once
// for each worker and not once for each member. A storage that answered with
// an error for one file says nothing of its others, which are asked for.
func askFiles(members []tenant.DatasetMemberNow, workers int, out []string, begin func() (fileAsk, func())) {
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		silent = map[string]bool{}
		next   = make(chan int)
	)
	for range workers {
		wg.Go(func() {
			ask, end := begin()
			defer end()
			for i := range next {
				storage := members[i].Instance.Storage
				mu.Lock()
				down := silent[storage]
				mu.Unlock()
				if down {
					out[i] = offlineSilent
					continue
				}
				info, err := ask(members[i])
				if out[i] = offlineReason(info, err); out[i] == offlineSilent {
					mu.Lock()
					silent[storage] = true
					mu.Unlock()
				}
			}
		})
	}
	for i, m := range members {
		if m.State == tenant.DatasetCurrent {
			next <- i
		}
	}
	close(next)
	wg.Wait()
}

// offlineReason says why a file a Stat answered (info, err) for cannot be read
// now, "" when it can.
func offlineReason(info blob.Info, err error) string {
	switch {
	case err == nil && info.State == blob.Online:
		return ""
	case err == nil, errors.Is(err, blob.ErrNotOnline):
		return offlineTier
	case errors.Is(err, checkedread.ErrOtherFile), fault.KindOf(err) == fault.DataLoss:
		return offlineDamaged
	case fault.KindOf(err) == fault.NotFound:
		return offlineMissing
	case errors.Is(err, blob.ErrNoAnswer), checkedread.StorageFailed(err):
		return offlineSilent
	}
	return offlineRefused
}
