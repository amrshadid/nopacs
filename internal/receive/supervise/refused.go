// SPDX-License-Identifier: Apache-2.0

package supervise

import (
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// Refused is the caller a receiver turned away most recently because none
// of its rules lists it, while this server runs: what a person needs to
// tell a scanner sending to the wrong place from one the receiver should
// admit, or a viewer querying from where its Query/Retrieve rule does not
// reach. It holds the caller's titles and host only, never anything of a
// patient: nothing was read or answered.
type Refused struct {
	// Service is the service the caller was refused, whose rules would
	// admit it (tenant.RefusedService).
	Service tenant.RefusedService
	// CallingAETitle is the title the caller gave, empty when it was not a
	// valid AE title.
	CallingAETitle string
	// Address is the caller's host, without its port.
	Address string
	// Count is how many times that caller (its title and host) was turned
	// away from that service since it was first, while this server runs;
	// another caller, or the same refused another service, starts the
	// count again.
	Count int64
	// Last is when it was last turned away.
	Last time.Time
	// Total is how many callers this receiver turned away for not being
	// listed since the server started, whoever they were.
	Total int64
}

// refusals keeps each receiver's Refused, by tenant and receiver, apart
// from the tenants' workers so it lasts across a restart of a tenant's
// listeners. It holds one entry per receiver that has refused anyone.
type refusals struct {
	mu sync.Mutex
	by map[healthKey]Refused
}

// add counts one caller c turned away from service at receiver of
// tenantName at now.
func (r *refusals) add(tenantName, receiver string, service tenant.RefusedService, c tenant.GroupCaller, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.by == nil {
		r.by = map[healthKey]Refused{}
	}
	k := healthKey{tenantName, receiver}
	cur := r.by[k]
	if cur.Count == 0 || cur.CallingAETitle != c.CallingAETitle || cur.Address != c.Address || cur.Service != service {
		cur.CallingAETitle, cur.Address, cur.Service, cur.Count = c.CallingAETitle, c.Address, service, 0
	}
	cur.Count++
	cur.Total++
	cur.Last = now
	r.by[k] = cur
}

// forget drops what the receivers of tenantName refused: the tenant is
// gone.
func (r *refusals) forget(tenantName string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.by {
		if k.tenant == tenantName {
			delete(r.by, k)
		}
	}
}

// RefusedLately returns the caller the receiver named of the tenant named
// turned away most recently because none of its rules lists it, and
// whether it turned any away since the server started.
func (s *Supervisor) RefusedLately(tenantName, receiver string) (Refused, bool) {
	s.refused.mu.Lock()
	defer s.refused.mu.Unlock()
	r, ok := s.refused.by[healthKey{tenantName, receiver}]
	return r, ok
}
