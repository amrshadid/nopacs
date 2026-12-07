// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestJobDetailsOfRowsHaveNoSize guards the details of a change of topics by
// search: its counts are rows, so each line is the number alone, while a
// send job's lines keep the byte size beside the count.
func TestJobDetailsOfRowsHaveNoSize(t *testing.T) {
	a := &app{}
	counts := &v1.JobCounts{Instances: 2, Bytes: 5000, InstancesSent: 1, BytesSent: 3000, Series: 2, SeriesDone: 1}
	value := func(j *v1.Job, label string) string {
		for _, p := range a.jobDetails(j) {
			if p.Label == label {
				return p.Value
			}
		}
		t.Fatalf("job details have no %q line", label)
		return ""
	}
	rows := &v1.Job{Id: "tb1", Counts: counts, Kind: &v1.Job_TopicsBatch{TopicsBatch: &v1.TopicsBatchJob{Level: "series"}}}
	if got := value(rows, "Rows"); got != "2" {
		t.Errorf("Rows line is %q, want 2", got)
	}
	if got := value(rows, "Changed"); got != "1" {
		t.Errorf("Changed line is %q, want 1", got)
	}
	send := &v1.Job{Id: "s1", Counts: counts, Kind: &v1.Job_Send{Send: &v1.SendJob{Sender: "pacs"}}}
	if got := value(send, "Instances"); got == "2" || !strings.HasPrefix(got, "2, ") {
		t.Errorf("a send job's Instances line lost its size: %q", got)
	}
}
