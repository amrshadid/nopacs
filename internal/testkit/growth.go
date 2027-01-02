// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// GrowthOperation is one operation whose cost must not follow the number of
// rows a tenant holds. A statement or a storage request for each row is
// unseen in a tenant of ten rows and takes minutes in one of a million, and
// a test of the answer alone passes with it.
type GrowthOperation struct {
	// Name says what runs; a failure begins with it.
	Name string
	// Rows says what there are n of: rows the answer does not hold, or, with
	// a Rise, those it does.
	Rows string
	// Statements and Requests are what one run costs at n, stated so that a
	// rise that does not follow n is seen too.
	Statements, Requests int
	// Rise is what one run costs more at 4n, when it does.
	Rise GrowthRise
	// Before, when not nil, runs uncounted before every run.
	Before func(ctx context.Context) error
	// Run is the operation. It must leave nothing running: a statement sent
	// after it returns is counted with the next run, or not at all.
	Run func(ctx context.Context) error
	// Beside are parts of the statements whose number a timer decides, not
	// the operation: what its workers send to look for work, or to read again
	// something kept for a while. A statement that holds one is left out of the
	// count. What is left must be the same at every run, so Run returns only
	// when the workers have sent the last of it.
	Beside []string
}

// GrowthRise is how many more statements and requests an operation costs at
// 4n than at n, exactly, and why that is right or, for a growth known and
// not fixed yet, what causes it.
type GrowthRise struct {
	Statements, Requests int
	// Why says which page or batch the rise comes from, or the cause of a
	// growth known.
	Why string
	// Known says the rise is a growth that should not be: it is listed so
	// that the guard holds everything else, and a fix of it fails the guard
	// until the entry is taken out.
	Known bool
}

// GrowthCost is what one run of an operation cost.
type GrowthCost struct {
	Statements []string
	Requests   int
}

// GrowthResult is what an operation cost at n and at 4n.
type GrowthResult struct {
	GrowthOperation
	Small, Large GrowthCost
}

// GrowthCounters are what the operations are counted by; Requests is nil
// where no operation reaches a storage.
type GrowthCounters struct {
	Statements *Statements
	Requests   *StorageRequests
}

// growthRuns is how many runs of each operation are counted at each size,
// after one that is not: the first prepares statements and fills what is
// kept between calls.
const growthRuns = 3

// MeasureGrowth runs every operation, calls grow, which takes the tenant
// from n rows to 4n, and runs every operation again. It fails tb when an
// operation fails or does not cost the same each time; what the counts mean
// is the caller's to say (GrowthResult.Problem).
func MeasureGrowth(ctx context.Context, tb testing.TB, c GrowthCounters, grow func(), operations []GrowthOperation) []GrowthResult {
	tb.Helper()
	out := make([]GrowthResult, len(operations))
	for i, op := range operations {
		out[i] = GrowthResult{GrowthOperation: op, Small: c.measure(ctx, tb, op, "n")}
	}
	grow()
	for i, op := range operations {
		out[i].Large = c.measure(ctx, tb, op, "4n")
	}
	return out
}

// measure returns what op costs now.
func (c GrowthCounters) measure(ctx context.Context, tb testing.TB, op GrowthOperation, size string) GrowthCost {
	tb.Helper()
	var first GrowthCost
	for i := range growthRuns + 1 {
		if op.Before != nil {
			if err := op.Before(ctx); err != nil {
				tb.Fatalf("%s at %s: its preparation: %v", op.Name, size, err)
			}
		}
		var before int64
		if c.Requests != nil {
			before = c.Requests.All.Load()
		}
		c.Statements.Take()
		if err := op.Run(ctx); err != nil {
			tb.Fatalf("%s at %s: %v", op.Name, size, err)
		}
		cost := GrowthCost{Statements: slices.DeleteFunc(c.Statements.Take(), func(s string) bool {
			return slices.ContainsFunc(op.Beside, func(part string) bool { return strings.Contains(s, part) })
		})}
		if c.Requests != nil {
			cost.Requests = int(c.Requests.All.Load() - before)
		}
		switch {
		case i == 0: // Not counted.
		case i == 1:
			first = cost
		case len(cost.Statements) != len(first.Statements) || cost.Requests != first.Requests:
			tb.Fatalf("%s at %s is not steady: %d statements and %d storage requests in its first counted run, %d and %d in run %d, so "+
				"something beside it was counted, or ended after it; what changed:\n%s",
				op.Name, size, len(first.Statements), first.Requests, len(cost.Statements), cost.Requests, i,
				statementsChanged(first.Statements, cost.Statements))
		}
	}
	return first
}

// Problem returns what is wrong with the operation's cost, or "". With
// exact the cost at n and the rise must be the ones stated; without it only
// a rise above the one stated is a problem, for a database whose numbers the
// table does not state.
func (r GrowthResult) Problem(exact bool) string {
	statements := len(r.Large.Statements) - len(r.Small.Statements)
	requests := r.Large.Requests - r.Small.Requests
	cost := fmt.Sprintf("%s: %d statements at n and %d at 4n, %d storage requests at n and %d at 4n (n is %s)", r.Name,
		len(r.Small.Statements), len(r.Large.Statements), r.Small.Requests, r.Large.Requests, r.Rows)
	switch {
	case statements > r.Rise.Statements || requests > r.Rise.Requests:
		return fmt.Sprintf("%s: its cost grows with the rows, by %d statements and %d requests where its entry allows %d and %d; what grew:\n%s",
			cost, statements, requests, r.Rise.Statements, r.Rise.Requests, statementsChanged(r.Small.Statements, r.Large.Statements))
	case !exact:
		return ""
	case statements < r.Rise.Statements || requests != r.Rise.Requests:
		return fmt.Sprintf("%s: its entry states a rise of %d statements and %d requests (%s), which is no longer so: correct the entry, or take the rise out; what changed:\n%s",
			cost, r.Rise.Statements, r.Rise.Requests, r.Rise.Why, statementsChanged(r.Small.Statements, r.Large.Statements))
	case len(r.Small.Statements) != r.Statements || r.Small.Requests != r.Requests:
		return fmt.Sprintf("%s: its entry states %d statements and %d requests: when the change is meant, state the new cost; it ran:\n%s",
			cost, r.Statements, r.Requests, statementsChanged(nil, r.Small.Statements))
	}
	return ""
}

// GrowthTable returns the results as lines of a table, for a test's log.
func GrowthTable(results []GrowthResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-52s %16s %16s  %s\n", "operation", "statements n/4n", "requests n/4n", "n is")
	for _, r := range results {
		rise := ""
		if r.Rise.Why != "" {
			rise = "; rises: " + r.Rise.Why
		}
		fmt.Fprintf(&b, "%-52s %16s %16s  %s%s\n", r.Name, fmt.Sprintf("%d/%d", len(r.Small.Statements), len(r.Large.Statements)),
			fmt.Sprintf("%d/%d", r.Small.Requests, r.Large.Requests), r.Rows, rise)
	}
	return b.String()
}

// statementsChanged lists the statements b holds more often than a, each
// with how many more, the most first, and then those it holds less often.
func statementsChanged(a, b []string) string {
	out := statementsAdded(a, b, "more") + statementsAdded(b, a, "fewer")
	if out == "" {
		return "  no statement\n"
	}
	return out
}

// statementsAdded lists the statements b holds more often than a, each with
// how many, called word, the most first.
func statementsAdded(a, b []string, word string) string {
	more := map[string]int{}
	for _, s := range b {
		more[s]++
	}
	for _, s := range a {
		more[s]--
	}
	var texts []string
	for s, n := range more {
		if n > 0 {
			texts = append(texts, s)
		}
	}
	slices.SortFunc(texts, func(x, y string) int { return cmp.Or(more[y]-more[x], strings.Compare(x, y)) })
	var out strings.Builder
	const shown, width = 200, 240
	for i, s := range texts {
		if i == shown {
			fmt.Fprintf(&out, "  and %d other statements, %s\n", len(texts)-shown, word)
			break
		}
		if r := []rune(s); len(r) > width {
			s = string(r[:width]) + "..."
		}
		fmt.Fprintf(&out, "  %d %s: %s\n", more[texts[i]], word, s)
	}
	return out.String()
}
