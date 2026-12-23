// SPDX-License-Identifier: Apache-2.0

package blob

import "sync/atomic"

// The kinds of storage a driver counts its failures under. They are the
// drivers' own, so the set is fixed whatever an installation names its
// storages.
const (
	// DriverDirectory is the directory driver.
	DriverDirectory = "directory"
	// DriverS3 is the S3 driver.
	DriverS3 = "s3"
)

// The classes of failure a driver counts: a storage that cannot be reached
// or refuses (Unavailable) and one that fails in a way no retry mends
// (Internal). A key that holds nothing and a call a context ended are not
// failures of the storage and are not counted.
const (
	// FailureUnavailable is a storage that did not answer, was refused or was
	// closed.
	FailureUnavailable = "unavailable"
	// FailureInternal is a storage that failed unexpectedly.
	FailureInternal = "internal"
)

// ErrorCount is how many calls of one kind of storage failed in one class
// since the process started.
type ErrorCount struct {
	// Driver is DriverDirectory or DriverS3.
	Driver string
	// Class is FailureUnavailable or FailureInternal.
	Class string
	// Calls is the count.
	Calls uint64
}

// failures counts by driver (rows) and class (columns). A fixed array of
// atomics: counting costs one add on the failure path and takes no lock.
var failures [2][2]atomic.Uint64

// CountFailure counts one failed call of the driver's storage in the class
// given; any other value is not counted, so the metric's series stay the
// fixed ones whatever a caller passes.
func CountFailure(driver, class string) {
	d, c := -1, -1
	switch driver {
	case DriverDirectory:
		d = 0
	case DriverS3:
		d = 1
	}
	switch class {
	case FailureUnavailable:
		c = 0
	case FailureInternal:
		c = 1
	}
	if d >= 0 && c >= 0 {
		failures[d][c].Add(1)
	}
}

// ErrorCounts returns every driver's and class's count, zeros included, in a
// fixed order, so a scrape always holds the same series.
func ErrorCounts() []ErrorCount {
	drivers := [2]string{DriverDirectory, DriverS3}
	classes := [2]string{FailureUnavailable, FailureInternal}
	out := make([]ErrorCount, 0, 4)
	for d := range drivers {
		for c := range classes {
			out = append(out, ErrorCount{Driver: drivers[d], Class: classes[c], Calls: failures[d][c].Load()})
		}
	}
	return out
}
