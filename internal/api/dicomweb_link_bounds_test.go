// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http"
	"sync"
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
)

// TestStudyLinksLeaveTheirKeyItsReads guards a platform's own reads against the
// holders of the links its key made: with two links holding as many reads open
// as the key itself may (checkedread.MaxOpenReads), each link's next read is
// refused with 429, and the key reads as if there were no link.
func TestStudyLinksLeaveTheirKeyItsReads(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	api.SetReadWait(f.s.h, -1)
	links := []*v1.CreateStudyLinkResponse{f.made(t, nil), f.made(t, nil)}
	const each = api.MaxOpenReads / 2
	held, release := make(chan struct{}, 2*each), make(chan struct{})
	api.SetBeforeLinkCheck(f.s.h, func() {
		held <- struct{}{}
		<-release
	})
	var wg sync.WaitGroup
	for _, res := range links {
		for i := range each {
			fm := formsOf(res)[i%2]
			wg.Go(func() {
				if a := f.ask(t, fm, "studies"); a.status != http.StatusOK {
					t.Errorf("a link's read within its bound: %d %q", a.status, clipBody(a.body))
				}
			})
		}
	}
	for i := range 2 * each {
		select {
		case <-held:
		case <-time.After(30 * time.Second):
			t.Fatalf("%d of the links' reads are held open, want %d", i, 2*each)
		}
	}
	if a := f.get(t, "studies"); a.status != http.StatusOK {
		t.Errorf("the key's own read beside its links': %d %q", a.status, clipBody(a.body))
	}
	for _, res := range links {
		if a := f.ask(t, formsOf(res)[0], "studies"); a.status != http.StatusTooManyRequests {
			t.Errorf("a link's read past its bound: %d %q", a.status, clipBody(a.body))
		}
	}
	close(release)
	wg.Wait()
}
