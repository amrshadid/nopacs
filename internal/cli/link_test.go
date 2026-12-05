// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// TestLinkCommand guards "link": every page of a series' links is asked for
// and printed whole, joined to the server's address, and the links are
// said to end when the earliest page's do, never the last's: each page is
// made when it is asked for, so a later one ends later.
func TestLinkCommand(t *testing.T) {
	r := newNetworkRig(t)
	r.must("tenant", "create", "lab1")
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-l", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 3, ArchiveTime: timestamppb.New(fixedNow)},
		inst("1.2.3.7.1", 10), inst("1.2.3.7.2", 20), inst("1.2.3.7.3", 30))
	r.fake.LinkPage = 1
	var calls atomic.Int64
	r.fake.Now = func() time.Time { return fixedNow.Add(time.Duration(calls.Add(1)) * time.Hour) }

	got := r.run("series", "link", "lab1", "pat-l/stu-1/ser-1", "--json")
	if got.code != 0 {
		t.Fatalf("link --json: %+v", got)
	}
	var doc struct {
		Links []struct {
			InstanceID string `json:"instanceId"`
			URL        string `json:"url"`
		} `json:"links"`
		ExpireTime string `json:"expireTime"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &doc); err != nil {
		t.Fatal(err)
	}
	base := r.env["NOPACS_SERVER"]
	if len(doc.Links) != 3 {
		t.Fatalf("%d links, want one for each of the three instances over three pages", len(doc.Links))
	}
	for _, l := range doc.Links {
		if !strings.HasPrefix(l.URL, base+"/tenants/lab1/instances/pat-l/stu-1/ser-1/"+l.InstanceID+"?link=") {
			t.Errorf("link %s: not joined to %s", l.URL, base)
		}
	}
	first := fixedNow.Add(time.Duration(calls.Load()-2) * time.Hour).Add(15 * time.Minute)
	if want := output.Time(timestamppb.New(first), zone); doc.ExpireTime != want {
		t.Errorf("the links end at %s, want the earliest page's %s", doc.ExpireTime, want)
	}

	text := r.run("series", "link", "lab1", "pat-l/stu-1/ser-1", "--instance", "1.2.3.7.2")
	if text.code != 0 || !strings.Contains(text.stdout, "1.2.3.7.2") || strings.Contains(text.stdout, "1.2.3.7.1") || !strings.Contains(text.stdout, "1 links, ending ") {
		t.Errorf("link --instance: %+v", text)
	}
}
