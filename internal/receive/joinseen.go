// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"sync"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// joinSeenReceptions bounds the receptions whose vouched frames of
// reference a pipeline keeps (joinSeen): the receptions its workers join
// files of at once, with room to spare. A reception dropped sooner is only
// read again.
const joinSeenReceptions = 16

// joinSeenSeriesMax bounds the series one reception keeps (joinSeen), for
// a reception that joins files to many studies; past it, a series not yet
// kept is not kept, and is only read again.
const joinSeenSeriesMax = 1024

// joinSeenSeries is one series' metadata as a reception vouched for it:
// the digest of its manifest then, which changes each time the series is
// archived again, so a series that took files meanwhile is vouched for
// anew, and the Frame of Reference UID its first line names.
type joinSeenSeries struct {
	manifest tenant.SHA256
	frame    string
}

// joinSeen keeps, for each of the last joinSeenReceptions receptions, the
// Frame of Reference UID of each archived series whose metadata file was
// vouched for while it joined files (joinRead; "" for a series whose file
// names none), so each other series of a joined study is hashed once a
// reception, not once a file. One entry a series row, replaced when its
// manifest changes: a reception keeps at most as many as the series a
// joined study's lookup reads (maxJoinSeries) for each study it joins, and
// never more than joinSeenSeriesMax.
// Nothing of a study's values is kept: the series a file takes them from
// is vouched for on every read. The zero value is ready to use.
type joinSeen struct {
	mu    sync.Mutex
	order []string
	by    map[string]map[string]joinSeenSeries
}

// frame returns the Frame of Reference UID kept for s in the reception of
// id, and whether one is kept for s's manifest as it is now.
func (j *joinSeen) frame(id string, s tenant.CatalogSeries) (string, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	v, ok := j.by[id][s.ID]
	if !ok || v.manifest != s.ManifestSHA256 {
		return "", false
	}
	return v.frame, true
}

// keep records frame as the Frame of Reference UID of s, vouched for in
// the reception of id, in place of what was kept for s before, dropping
// the oldest reception past the bound; a series not yet kept is not kept
// once the reception keeps joinSeenSeriesMax.
func (j *joinSeen) keep(id string, s tenant.CatalogSeries, frame string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.by == nil {
		j.by = map[string]map[string]joinSeenSeries{}
	}
	m, ok := j.by[id]
	if !ok {
		if len(j.order) == joinSeenReceptions {
			delete(j.by, j.order[0])
			j.order = j.order[1:]
		}
		m = map[string]joinSeenSeries{}
		j.by[id], j.order = m, append(j.order, id)
	}
	if _, kept := m[s.ID]; !kept && len(m) >= joinSeenSeriesMax {
		return
	}
	m[s.ID] = joinSeenSeries{manifest: s.ManifestSHA256, frame: frame}
}
