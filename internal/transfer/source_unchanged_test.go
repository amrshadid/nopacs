// SPDX-License-Identifier: Apache-2.0

package transfer

import (
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// heldRow is one instance of a comparedSource, on either side.
type heldRow struct {
	series string
	uid    string
	sum    byte
}

// inOrder sorts rows as both sides of the store answer them.
func inOrder(rows []heldRow) []heldRow {
	slices.SortFunc(rows, func(a, b heldRow) int { return cmp.Or(cmp.Compare(a.series, b.series), cmp.Compare(a.uid, b.uid)) })
	return rows
}

// comparedSource is a source whose confirmed items and catalog are given, in
// one study, and which answers at most three rows a page whatever it is asked
// for, so every comparison crosses pages.
type comparedSource struct {
	Source
	items, held []heldRow
	// afterPage, when set, is called after each page of instances is read.
	afterPage func(series string)
}

const comparedPage = 3

func (s *comparedSource) TransferJob(context.Context, string) (tenant.TransferJob, error) {
	return tenant.TransferJob{Items: tenant.TransferItemCounts{Confirmed: int64(len(s.items))}}, nil
}

func (s *comparedSource) TransferItems(_ context.Context, _ string, _ tenant.TransferItemState, after tenant.TransferItemKey, limit int) ([]tenant.TransferItem, error) {
	var out []tenant.TransferItem
	for _, r := range s.items {
		if r.series < after.Path.Series || r.series == after.Path.Series && r.uid <= after.SOPInstanceUID {
			continue
		}
		if len(out) == min(limit, comparedPage) {
			break
		}
		out = append(out, tenant.TransferItem{Path: comparedPath(r.series), SOPInstanceUID: r.uid, SHA256: tenant.SHA256{r.sum}})
	}
	return out, nil
}

func (s *comparedSource) ListSeries(context.Context, tenant.SeriesFilter, master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
	var out tenant.CatalogPage[tenant.CatalogSeries]
	for _, r := range s.held {
		p := comparedPath(r.series)
		if n := len(out.Items); n == 0 || out.Items[n-1].Label != r.series {
			out.Items = append(out.Items, tenant.CatalogSeries{PatientLabel: p.Patient, StudyLabel: p.Study, Label: p.Series})
		}
		// The manifest's checksum moves with every instance and checksum.
		sc := &out.Items[len(out.Items)-1]
		sc.Instances++
		for i := range len(r.uid) {
			sc.ManifestSHA256[i%31] = sc.ManifestSHA256[i%31]*31 + r.uid[i]
		}
		sc.ManifestSHA256[31] = sc.ManifestSHA256[31]*31 + r.sum
	}
	return out, nil
}

func (s *comparedSource) ListHeldInstances(_ context.Context, p label.Path, page master.Page) ([]tenant.SeriesInstance, string, error) {
	var out []tenant.SeriesInstance
	next := ""
	for _, r := range s.held {
		if r.series != p.Series || r.uid <= page.Cursor {
			continue
		}
		if len(out) == comparedPage {
			next = out[len(out)-1].SOPInstanceUID
			break
		}
		out = append(out, tenant.SeriesInstance{SOPInstanceUID: r.uid, ArchivedSHA256: tenant.SHA256{r.sum}})
	}
	if s.afterPage != nil {
		s.afterPage(p.Series)
	}
	return out, next, nil
}

// comparedPath is the path of a series of a comparedSource.
func comparedPath(series string) label.Path {
	return label.Path{Patient: "pat-01", Study: "stu-1", Series: series}
}

// compared runs the comparison over src.
func compared(t testing.TB, src Source) sourceCoverage {
	t.Helper()
	r := &Runner{cfg: Config{Source: src}}
	cov, err := r.coverage(context.Background(), tenant.TransferJob{Job: tenant.Job{ID: "job-1",
		Target: tenant.JobTarget{PatientLabel: "pat-01", StudyLabel: "stu-1"}}})
	if err != nil {
		t.Fatalf("coverage: %v", err)
	}
	return cov
}

// threeSeries are the rows of three series of 7, 3 and 1 instances: one that
// ends inside a page, one that fills a page exactly and one of a single row.
func threeSeries() []heldRow {
	var out []heldRow
	for s, n := range []int{7, 3, 1} {
		for i := range n {
			out = append(out, heldRow{series: "ser-" + string(rune('a'+s)), uid: "1.2." + strconv.Itoa(s) + "." + strconv.Itoa(i), sum: byte(10*s + i)})
		}
	}
	return out
}

// TestCoverageSeesEveryDifference guards the check a move's delete of its
// source rests on: the source must hold exactly the instances the job
// confirmed, each in its series with its checksum. One missing, added,
// changed or filed under another series, at any place of a page, is seen; so
// are several at once whose numbers balance, compared with a plain set over
// many random changes.
func TestCoverageSeesEveryDifference(t *testing.T) {
	cov := compared(t, &comparedSource{items: threeSeries(), held: threeSeries()})
	if !cov.same || !cov.settled || cov.instances != 11 || cov.seriesList != 3 {
		t.Fatalf("a source that holds what was copied compares as %+v, want the same 11 instances in 3 series", cov)
	}
	want := func(what string, held []heldRow) {
		t.Helper()
		if cov := compared(t, &comparedSource{items: threeSeries(), held: inOrder(held)}); cov.same {
			t.Errorf("%s: the source compares as what was copied: %+v", what, cov)
		}
	}
	for i, row := range threeSeries() {
		want(fmt.Sprintf("instance %d gone", i), slices.Delete(threeSeries(), i, i+1))
		changed := threeSeries()
		changed[i].sum ^= 0x80
		want(fmt.Sprintf("instance %d replaced", i), changed)
		want(fmt.Sprintf("an instance arrived after instance %d", i), append(threeSeries(), heldRow{series: row.series, uid: row.uid + ".5"}))
		moved := threeSeries()
		moved[i].series = "ser-z"
		want(fmt.Sprintf("instance %d under another series", i), moved)
	}
	relabeled := threeSeries()
	for i := range relabeled {
		if relabeled[i].series == "ser-b" {
			relabeled[i].series = "ser-bb"
		}
	}
	want("a series relabeled", relabeled)
	want("nothing held", nil)

	rng := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- a test's repeatable choice of changes.
	for range 2000 {
		held := threeSeries()
		for range rng.IntN(3) {
			i := rng.IntN(len(held))
			switch rng.IntN(4) {
			case 0:
				held = slices.Delete(held, i, i+1)
			case 1:
				held[i].sum = []byte{0, 1, 2}[rng.IntN(3)]
			case 2:
				held = append(held, heldRow{series: held[i].series, uid: "1.2.9." + strconv.Itoa(len(held)), sum: held[i].sum})
			case 3:
				held[i].series = "ser-" + []string{"a", "b", "c", "d"}[rng.IntN(4)]
			}
		}
		inOrder(held)
		if cov, want := compared(t, &comparedSource{items: threeSeries(), held: held}), slices.Equal(held, threeSeries()); cov.same != want {
			t.Fatalf("the source holding %v compares as the same: %v, want %v", held, cov.same, want)
		}
	}
}

// TestCoverageSeesAChangeBehindIt guards the comparison against a source that
// changes while it is read: an instance replaced, or arrived, in a series
// already compared leaves the comparison not settled, so the source is not
// deleted on what was read before the change.
func TestCoverageSeesAChangeBehindIt(t *testing.T) {
	for what, change := range map[string]func(*comparedSource){
		"replaced": func(s *comparedSource) { s.held[0].sum++ },
		"arrived":  func(s *comparedSource) { s.held = inOrder(append(s.held, heldRow{series: "ser-a", uid: "1.2.0.05"})) },
	} {
		src := &comparedSource{items: threeSeries(), held: threeSeries()}
		src.afterPage = func(series string) {
			if series == "ser-c" {
				src.afterPage = nil
				change(src)
			}
		}
		if cov := compared(t, src); cov.settled {
			t.Errorf("an instance %s in a series already compared: %+v, want not settled", what, cov)
		}
		if cov := compared(t, src); cov.same || !cov.settled {
			t.Errorf("an instance %s, compared again: %+v, want settled and not the same", what, cov)
		}
	}
}

// changingSource is the rig's source, one of whose series' rows moves once:
// its first listing at the delete's check answers another update time than
// every later one, as a series given a file meanwhile does.
type changingSource struct {
	*source
	deleting bool
	changed  int
}

func (s *changingSource) StartTransferStep(ctx context.Context, id string, to tenant.TransferStep, now time.Time) (tenant.TransferJob, error) {
	s.deleting = s.deleting || to == tenant.TransferDeleting
	return s.source.StartTransferStep(ctx, id, to, now)
}

func (s *changingSource) ListSeries(ctx context.Context, f tenant.SeriesFilter, p master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
	out, err := s.source.ListSeries(ctx, f, p)
	if s.deleting && s.changed == 0 && len(out.Items) > 0 {
		s.changed++
		out.Items[0].Updated = out.Items[0].Updated.Add(-time.Second)
	}
	return out, err
}

// TestMoveComparesAgainASourceThatChanged guards what a move does with a
// source that changed while it was compared: the pass asks for no delete and
// waits, and the next pass, which finds the source at rest and as it was
// copied, deletes it and ends done.
func TestMoveComparesAgainASourceThatChanged(t *testing.T) {
	r := newRig(t, false)
	src := &changingSource{source: r.src}
	r.cfg.Source = src
	id := r.queue("stu-1", true)
	run := r.runner()
	res, err := run.Run(r.src.ctx, id)
	if err != nil || !res.Waiting || res.Step != tenant.TransferDeleting || src.changed != 1 || r.deleter.previews.Load() != 0 {
		t.Fatalf("the pass that met the change: %+v, %v (changed %d, previews %d), want waiting at its delete with none asked", res, err,
			src.changed, r.deleter.previews.Load())
	}
	if tj := r.runUntilEnded(id); tj.Job.State != tenant.JobDone || r.deleter.deletes.Load() != 1 {
		t.Fatalf("the move ended %+v (deletes %d), want done with one delete", tj, r.deleter.deletes.Load())
	}
}

// largeSource is a source of one series of n instances, each row made when it
// is read, so what is alive is what the reader keeps. It measures the memory
// alive at its last page of instances.
type largeSource struct {
	Source
	n    int
	live uint64
}

// row returns the UID and the checksum of the instance i.
func (*largeSource) row(i int) (string, tenant.SHA256) {
	var sum tenant.SHA256
	binary.BigEndian.PutUint64(sum[:], uint64(i)) //nolint:gosec // G115: a small index.
	return fmt.Sprintf("1.2.826.0.1.3680043.2.1125.%012d", i), sum
}

// from returns the index of the row after uid.
func (*largeSource) from(uid string) int {
	if uid == "" {
		return 0
	}
	i, _ := strconv.Atoi(uid[len(uid)-12:])
	return i + 1
}

func (s *largeSource) TransferJob(context.Context, string) (tenant.TransferJob, error) {
	return tenant.TransferJob{Items: tenant.TransferItemCounts{Confirmed: int64(s.n)}}, nil
}

func (s *largeSource) TransferItems(_ context.Context, _ string, _ tenant.TransferItemState, after tenant.TransferItemKey, limit int) ([]tenant.TransferItem, error) {
	var out []tenant.TransferItem
	for i := s.from(after.SOPInstanceUID); i < s.n && len(out) < limit; i++ {
		uid, sum := s.row(i)
		out = append(out, tenant.TransferItem{Path: comparedPath("ser-a"), SOPInstanceUID: uid, SHA256: sum})
	}
	return out, nil
}

func (s *largeSource) ListSeries(context.Context, tenant.SeriesFilter, master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
	p := comparedPath("ser-a")
	return tenant.CatalogPage[tenant.CatalogSeries]{Items: []tenant.CatalogSeries{{PatientLabel: p.Patient, StudyLabel: p.Study, Label: p.Series,
		Instances: int64(s.n)}}}, nil
}

func (s *largeSource) ListHeldInstances(_ context.Context, _ label.Path, page master.Page) ([]tenant.SeriesInstance, string, error) {
	var out []tenant.SeriesInstance
	i := s.from(page.Cursor)
	for ; i < s.n && len(out) < page.Limit; i++ {
		uid, sum := s.row(i)
		out = append(out, tenant.SeriesInstance{SOPInstanceUID: uid, ArchivedSHA256: sum})
	}
	if i < s.n {
		return out, out[len(out)-1].SOPInstanceUID, nil
	}
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	s.live = m.HeapAlloc
	return out, "", nil
}

// TestCoverageHoldsPagesOnly guards the memory of a move's check of its
// source, which must not grow with the source: at the last page of 40,000
// instances no more is alive than at the last page of 4,000, but for a
// margin a quarter of what one entry an instance would take.
func TestCoverageHoldsPagesOnly(t *testing.T) {
	alive := func(n int) uint64 {
		src := &largeSource{n: n}
		if cov := compared(t, src); !cov.same || cov.instances != int64(n) {
			t.Fatalf("%d instances compare as %+v, want all the same", n, cov)
		}
		return src.live
	}
	alive(4000) // what a first run allocates for good is not counted
	small, large := alive(4000), alive(40000)
	const margin = 1 << 20
	if large > small+margin {
		t.Errorf("the check holds %d bytes at 40,000 instances and %d at 4,000, want no growth past %d", large, small, margin)
	}
	t.Logf("alive at the last page: %d bytes at 4,000 instances, %d at 40,000", small, large)
}
