// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// storageUses counts what names the storage called name, as DeleteStorage
// would refuse to leave without it: the receivers whose storage it is, the
// receivers with an archive rule that names it, and the storages that are
// its replicas, each by name, and the bytes and series the catalog holds on it. The
// reads are the ones the lists answer, so a reader is told nothing a reader
// could not list. A tenant whose database keeps no event feed answers no
// archived bytes rather than an error: the count is a help, never a gate.
func storageUses(ctx context.Context, p tenant.Pipeline, st tenant.Store, name string) (*v1.StorageUses, error) {
	receivers, err := tenantReceivers(ctx, p)
	if err != nil {
		return nil, err
	}
	storages, err := tenantStorages(ctx, p)
	if err != nil {
		return nil, err
	}
	out := &v1.StorageUses{Receivers: []string{}, RoutingReceivers: []string{}, Replicas: []string{}}
	for _, r := range receivers {
		if r.Storage == name {
			out.Receivers = append(out.Receivers, r.Name)
		}
		if slices.Contains(r.Routing.Storages(), name) {
			out.RoutingReceivers = append(out.RoutingReceivers, r.Name)
		}
	}
	for _, s := range storages {
		if s.ReplicaOf == name {
			out.Replicas = append(out.Replicas, s.Name)
		}
	}
	if out.ArchivedSeries, err = p.StorageSeriesCount(ctx, name); err != nil {
		return nil, err
	}
	if feed, ok := st.(tenant.Events); ok {
		snap, err := feed.StatusSnapshot(ctx)
		if err != nil {
			return nil, err
		}
		out.ArchivedBytes = snap.StorageBytes[name]
	}
	return out, nil
}
