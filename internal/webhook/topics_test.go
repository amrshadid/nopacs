// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/api"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestTopicsChangedReachesAWebhook guards the topics_changed event on the
// real path a platform sees: a change of a series' topics in the tenant's
// database is delivered to a webhook that asked for the type, its body
// written by the server's own EventJSON and signed with the webhook's
// secret, naming the row by its archive labels and stable ids and the names
// added or removed, and nothing else of the row (no UID, no value read from
// its files); a change that changes nothing is delivered nothing.
func TestTopicsChangedReachesAWebhook(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	p := f.raw.(tenant.Pipeline)
	if _, err := testkit.GenerateTenant(f.ctx, p, testkit.TenantShape{Instances: 2, SeriesInstances: 1, Seed: 7,
		Profiles: []testkit.FileProfile{{SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: 1024, Modality: "MR"}}}); err != nil {
		t.Fatal(err)
	}
	page, err := p.ListSeries(f.ctx, tenant.SeriesFilter{}, master.Page{Limit: 10})
	if err != nil || len(page.Items) == 0 {
		t.Fatalf("the generated tenant lists %d series (%v)", len(page.Items), err)
	}
	s := page.Items[0]
	sec := f.addWebhook("mirror", tenant.EventTopicsChanged)
	path := label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
	change := func(add, remove []string) {
		t.Helper()
		if _, err := p.ChangeTopics(f.ctx, tenant.TopicChange{Path: path, Add: add, Remove: remove, By: "K1234567890a", Now: f.clock.Now()},
			f.audit(), nil); err != nil {
			t.Fatal(err)
		}
	}
	change([]string{"cohort-a", "qc.pass"}, nil)
	change([]string{"cohort-a"}, nil) // held already: no event
	change(nil, []string{"qc.pass"})
	cfg := f.config()
	cfg.EventJSON = api.EventJSON
	sup := f.start(cfg)
	f.waitFor(sup, "two deliveries", func() bool { return len(f.ep.deliveries()) >= 2 })
	got := f.ep.deliveries()
	if len(got) != 2 {
		t.Fatalf("%d deliveries, want 2: a change that changed nothing was delivered", len(got))
	}
	type payload struct {
		Level        string   `json:"level"`
		PatientLabel string   `json:"patientLabel"`
		StudyLabel   string   `json:"studyLabel"`
		SeriesLabel  string   `json:"seriesLabel"`
		PatientID    string   `json:"patientId"`
		StudyID      string   `json:"studyId"`
		SeriesID     string   `json:"seriesId"`
		Added        []string `json:"added"`
		Removed      []string `json:"removed"`
	}
	for i, want := range []struct{ added, removed []string }{{[]string{"cohort-a", "qc.pass"}, nil}, {nil, []string{"qc.pass"}}} {
		d := got[i]
		ts, err := strconv.ParseInt(d.timestamp, 10, 64)
		if err != nil || d.signature != sec.Sign(d.id, ts, d.body) {
			t.Errorf("delivery %d: the signature %q does not verify", i, d.signature)
		}
		var doc struct {
			Type string `json:"type"`
			Data struct {
				Event struct {
					Type          string          `json:"type"`
					TopicsChanged json.RawMessage `json:"topicsChanged"`
				} `json:"event"`
			} `json:"data"`
		}
		if err := json.Unmarshal(d.body, &doc); err != nil || doc.Type != "nopacs.topics_changed" || doc.Data.Event.Type != "EVENT_TYPE_TOPICS_CHANGED" {
			t.Fatalf("delivery %d: %s (%v)", i, d.body, err)
		}
		var e payload
		if err := json.Unmarshal(doc.Data.Event.TopicsChanged, &e); err != nil {
			t.Fatalf("delivery %d: %s (%v)", i, d.body, err)
		}
		if e.Level != "TOPIC_LEVEL_SERIES" || e.PatientLabel != s.PatientLabel || e.StudyLabel != s.StudyLabel || e.SeriesLabel != s.Label ||
			e.PatientID != s.PatientID || e.StudyID != s.StudyID || e.SeriesID != s.ID || !slices.Equal(e.Added, want.added) || !slices.Equal(e.Removed, want.removed) {
			t.Errorf("delivery %d carries %+v, want the series %+v with added %v and removed %v", i, e, s, want.added, want.removed)
		}
		var inner map[string]json.RawMessage
		if err := json.Unmarshal(doc.Data.Event.TopicsChanged, &inner); err != nil {
			t.Fatal(err)
		}
		for k := range inner {
			if !slices.Contains([]string{"level", "patientLabel", "studyLabel", "seriesLabel", "patientId", "studyId", "seriesId", "added", "removed"}, k) {
				t.Errorf("delivery %d carries the field %q beside the labels, ids and names", i, k)
			}
		}
		if strings.Contains(string(d.body), s.SeriesUID) {
			t.Errorf("delivery %d carries the series' UID: %s", i, d.body)
		}
	}
}
