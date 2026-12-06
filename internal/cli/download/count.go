// SPDX-License-Identifier: Apache-2.0

package download

import (
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// Plan is what a set holds, made from the listing alone: no file's bytes are
// read to make it, so it is shown before the first byte is fetched.
type Plan struct {
	// Patients, Studies and Series count the distinct patients, studies and
	// series the set's files are in.
	Patients, Studies, Series int64
	// Files and Bytes are every file of the set and their total length.
	Files, Bytes int64
	// WholeFiles and WholeBytes are the files of the set already whole on
	// disk, which are not fetched again.
	WholeFiles, WholeBytes int64
	// ExcludedFiles and ExcludedBytes are the files the references name that
	// an exclusion took out.
	ExcludedFiles, ExcludedBytes int64
	// Frozen says the set is a search's, frozen at FrozenAt; RemovedFiles
	// and ChangedFiles count the files of a frozen set resumed after the
	// archive changed: no longer held, and held with another SHA-256.
	Frozen                     bool
	FrozenAt                   time.Time
	RemovedFiles, ChangedFiles int64
	// Unmatched are the exclusions that took nothing out, as written: most
	// often a mistyped label, so they are said rather than passed over.
	Unmatched []string
}

// count makes the plan as the listing goes, and holds the exclusions. The
// listing runs on one goroutine, but the caller holds run.mu around each
// call, so a progress report never reads it half changed.
type count struct {
	excludes [][]string
	hits     []bool
	excluded map[string]bool
	patients map[string]bool
	studies  map[string]bool
	series   map[string]bool
	plan     Plan
}

// newCount returns the count of a set with the exclusions given.
func newCount(excludes [][]string) *count {
	return &count{excludes: excludes, hits: make([]bool, len(excludes)), excluded: map[string]bool{},
		patients: map[string]bool{}, studies: map[string]bool{}, series: map[string]bool{}}
}

// parts are the four names of an announced file.
func parts(f *v1.ArchivedFile) [4]string {
	return [4]string{f.GetPatientLabel(), f.GetStudyLabel(), f.GetSeriesLabel(), f.GetInstanceId()}
}

// takenOut says whether an exclusion names the file at rel, noting each
// exclusion that does, and counts the file once as excluded.
func (c *count) takenOut(f *v1.ArchivedFile, rel string) bool {
	p := parts(f)
	hit := false
	for i, ex := range c.excludes {
		if covers(ex, p) {
			c.hits[i], hit = true, true
		}
	}
	if hit && !c.excluded[rel] {
		c.excluded[rel] = true
		c.plan.ExcludedFiles++
		c.plan.ExcludedBytes += f.GetLength()
	}
	return hit
}

// add counts a file of the set.
func (c *count) add(f *v1.ArchivedFile) {
	p := parts(f)
	c.patients[p[0]] = true
	c.studies[p[0]+"/"+p[1]] = true
	c.series[p[0]+"/"+p[1]+"/"+p[2]] = true
	c.plan.Files++
	c.plan.Bytes += f.GetLength()
}

// whole counts a file of the set already whole on disk.
func (c *count) whole(f *v1.ArchivedFile) {
	c.plan.WholeFiles++
	c.plan.WholeBytes += f.GetLength()
}

// result is the plan as counted.
func (c *count) result() Plan {
	p := c.plan
	p.Patients, p.Studies, p.Series = int64(len(c.patients)), int64(len(c.studies)), int64(len(c.series))
	p.Unmatched = nil
	for i, ex := range c.excludes {
		if !c.hits[i] {
			p.Unmatched = append(p.Unmatched, refText(ex))
		}
	}
	return p
}

// plan is what the set holds, as listed.
func (r *run) plan() Plan {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count.result()
}
