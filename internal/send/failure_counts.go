// SPDX-License-Identifier: Apache-2.0

package send

import (
	"slices"
	"strings"
	"sync"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// maxFailureCodes bounds the codes counted. The codes are a closed list of
// the contract's, far fewer than this; the bound only keeps a code made up by
// a bug from growing the metric's series.
const maxFailureCodes = 64

// FailureCount is how many instances failed with one code since the process
// started.
type FailureCount struct {
	// Code is the failure's code, as the contract writes it in lowercase.
	Code string
	// Instances is the count.
	Instances uint64
}

// failureTally counts the instances a send refused or sent with a warning,
// by code, for every sender of every tenant.
var failureTally struct {
	mu     sync.Mutex
	counts map[tenant.JobFailureCode]uint64
}

// countFailure counts one instance that failed with code.
func countFailure(code tenant.JobFailureCode) {
	failureTally.mu.Lock()
	defer failureTally.mu.Unlock()
	if failureTally.counts == nil {
		failureTally.counts = map[tenant.JobFailureCode]uint64{}
	}
	if _, known := failureTally.counts[code]; !known && len(failureTally.counts) >= maxFailureCodes {
		return
	}
	failureTally.counts[code]++
}

// FailureCounts returns the instances that failed to send, by code, those
// with a count only, in order of code. A refusal by the peer, an instance
// whose bytes are damaged on the storage and one the peer does not accept
// each count under their own code, so a spike of one kind shows on its own.
func FailureCounts() []FailureCount {
	failureTally.mu.Lock()
	defer failureTally.mu.Unlock()
	out := make([]FailureCount, 0, len(failureTally.counts))
	for code, n := range failureTally.counts {
		out = append(out, FailureCount{Code: string(code), Instances: n})
	}
	slices.SortFunc(out, func(a, b FailureCount) int { return strings.Compare(a.Code, b.Code) })
	return out
}
