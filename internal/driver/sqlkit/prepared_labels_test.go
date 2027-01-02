// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// labelRow is a row of text columns.
type labelRow []string

// Scan implements Row.
func (r labelRow) Scan(dest ...any) error {
	for i, d := range dest {
		*d.(*string) = r[i]
	}
	return nil
}

// countingTx answers the n studies waiting under any patient and counts the
// statements run.
type countingTx struct {
	SendingTx
	n, run int
}

// Query implements SendingTx.
func (t *countingTx) Query(_ context.Context, query string, _ []any, scan func(Row) error) error {
	t.run++
	if !strings.Contains(query, "FROM prepared_studies") {
		return nil
	}
	for i := range t.n {
		if err := scan(labelRow{fmt.Sprintf("id-%d", i), fmt.Sprintf("stu-%d", i)}); err != nil {
			return err
		}
	}
	return nil
}

// QueryRow implements SendingTx.
func (t *countingTx) QueryRow(context.Context, string, []any, ...any) (bool, error) {
	t.run++
	return false, nil
}

// TestAMergeReadsWhatWaitsOnce guards what the look for taken labels costs a
// merge, which makes it in a write transaction: as many statements for a
// thousand studies waiting under each patient as for one, and every label
// both have is found.
func TestAMergeReadsWhatWaitsOnce(t *testing.T) {
	statements := func(n int) int {
		t.Helper()
		tx, ctx := &countingTx{n: n}, context.Background()
		waiting, err := waitingUnder(ctx, tx, "pat-02")
		if err != nil {
			t.Fatal(err)
		}
		// The studies that move, whose labels are free there.
		ids, labels := make([]int64, n), make([]string, n)
		for i := range n {
			ids[i], labels[i] = int64(i), fmt.Sprintf("moved-%d", i)
		}
		if got, err := preparedClashes(ctx, tx, waiting, ids, labels); err != nil || len(got) != 0 {
			t.Fatalf("of %d studies that move %d clash (%v), want none", n, len(got), err)
		}
		got, err := followingClashes(ctx, tx, "pat-01", moveDest{label: "pat-02"}, waiting)
		if err != nil || len(got) != n {
			t.Fatalf("of %d labels both patients have %d are found (%v)", n, len(got), err)
		}
		return tx.run
	}
	if one, many := statements(1), statements(1000); one != many || many > 4 {
		t.Errorf("one study waiting takes %d statements and a thousand take %d, want as many, 4 at most", one, many)
	}
}
