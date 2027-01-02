// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"context"
	"io"
	"sync/atomic"

	"github.com/amrshadid/nopacs/internal/blob"
)

// StorageRequests counts the calls made to a storage through a
// CountingStore: each is a request on a bucket.
type StorageRequests struct {
	// Reads counts the reads of an object's bytes, All every call, the reads
	// among them.
	Reads, All atomic.Int64
}

// CountingStore is a storage whose calls are counted in Requests. It offers
// the storage port alone, none of the optional interfaces of the store in it.
type CountingStore struct {
	blob.Store
	Requests *StorageRequests
}

// Put counts a write.
func (c CountingStore) Put(ctx context.Context, key string, r io.Reader) (blob.Written, error) {
	c.Requests.All.Add(1)
	return c.Store.Put(ctx, key, r)
}

// Read counts a read.
func (c CountingStore) Read(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	c.Requests.All.Add(1)
	c.Requests.Reads.Add(1)
	return c.Store.Read(ctx, key, offset, length)
}

// Stat counts a stat.
func (c CountingStore) Stat(ctx context.Context, key string) (blob.Info, error) {
	c.Requests.All.Add(1)
	return c.Store.Stat(ctx, key)
}

// List counts one page listed.
func (c CountingStore) List(ctx context.Context, opts blob.ListOptions) (blob.Page, error) {
	c.Requests.All.Add(1)
	return c.Store.List(ctx, opts)
}

// Delete counts a delete.
func (c CountingStore) Delete(ctx context.Context, key string) error {
	c.Requests.All.Add(1)
	return c.Store.Delete(ctx, key)
}

// Purge counts a purge.
func (c CountingStore) Purge(ctx context.Context, key string) ([]blob.Removal, error) {
	c.Requests.All.Add(1)
	return c.Store.Purge(ctx, key)
}

// Usage counts a question of the storage's space.
func (c CountingStore) Usage(ctx context.Context) (blob.Usage, error) {
	c.Requests.All.Add(1)
	return c.Store.Usage(ctx)
}
