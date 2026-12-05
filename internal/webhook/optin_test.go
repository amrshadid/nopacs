// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// writeProgress makes a receiver and a reception in the fixture's tenant
// and records two batches of files 6 seconds apart, so the second writes a
// reception_progress event; it fails the test when none was written.
func (f *fixture) writeProgress() {
	f.t.Helper()
	p, ok := f.raw.(tenant.Pipeline)
	if !ok {
		f.t.Fatal("the fixture's store keeps no pipeline")
	}
	audit := f.audit()
	if _, err := p.CreateStorage(f.ctx, tenant.Storage{Name: "main", Type: tenant.StorageDirectory,
		Directory: tenant.DirectoryStorage{Root: "data", Path: "archive"}}, f.clock.Now(), audit, nil); err != nil {
		f.t.Fatal(err)
	}
	if _, err := p.CreateReceiver(f.ctx, tenant.Receiver{Name: "scanner1", Type: tenant.ReceiverDIMSE, Storage: "main",
		DIMSE:       tenant.DIMSEReceiver{Port: 11112, AETitle: "ARCHIVE"},
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes,
	}, f.clock.Now(), f.audit(), nil); err != nil {
		f.t.Fatal(err)
	}
	start := f.clock.Now().UTC().Truncate(time.Microsecond)
	r, _, err := p.OpenReception(f.ctx, "scanner1", "2.25.1", "rc-1", start)
	if err != nil {
		f.t.Fatal(err)
	}
	for i, s := range []int{1, 7} {
		file := tenant.ReceivedFile{ReceptionID: r.ID, SOPInstanceUID: "2.25.3." + string(rune('1'+i)), SeriesUID: "2.25.2", StudyUID: r.StudyUID,
			SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: 100,
			SHA256: tenant.SHA256{byte(i + 1)}, Incoming: "rc-1/f" + string(rune('1'+i)) + ".dcm",
			Caller: tenant.Caller{CallingAETitle: "SCANNER1", CalledAETitle: "ARCHIVE", Address: "192.0.2.7:51234"}}
		if _, err := p.AddReceivedFiles(f.ctx, []tenant.ReceivedFile{file}, start.Add(time.Duration(s)*time.Second), nil); err != nil {
			f.t.Fatal(err)
		}
	}
	page, err := f.st.ReadEvents(f.ctx, "", []tenant.EventType{tenant.EventReceptionProgress}, 10)
	if err != nil || len(page.Events) != 1 {
		f.t.Fatalf("the feed holds %d progress events (%v), want 1", len(page.Events), err)
	}
}

// TestProgressReachesOnlyAWebhookThatNamesIt guards that a reception's
// progress, which comes up to every few seconds for each reception in
// progress, is sent only to a webhook that names its type: one that names
// no type, and so delivers every other type, passes it and delivers the
// event after it.
func TestProgressReachesOnlyAWebhookThatNamesIt(t *testing.T) {
	f := newFixture(t)
	f.addWebhook("every")
	f.addWebhook("named", tenant.EventReceptionProgress)
	f.writeProgress()
	after := f.space(1)
	s := f.start(f.config())
	typesTo := func(name string) []string {
		var out []string
		for _, d := range f.ep.deliveries() {
			if !strings.HasSuffix(d.uri, "/hooks/"+name) {
				continue
			}
			var body struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(d.body, &body); err != nil {
				t.Fatal(err)
			}
			out = append(out, strings.TrimPrefix(body.Type, "nopacs."))
		}
		return out
	}
	f.waitFor(s, "the webhook that names no type passing its place to the last event", func() bool {
		return f.webhook("every").Cursor == after[0] && len(typesTo("named")) == 1
	})
	for _, ty := range typesTo("every") {
		if ty == string(tenant.EventReceptionProgress) {
			t.Errorf("a webhook that names no type was sent %s; it was sent %v", ty, typesTo("every"))
		}
	}
	if got := typesTo("every"); len(got) == 0 || got[len(got)-1] != string(tenant.EventStorageSpace) {
		t.Errorf("a webhook that names no type was sent %v, want the events but the progress, ending with the storage's", got)
	}
	if got := typesTo("named"); len(got) != 1 || got[0] != string(tenant.EventReceptionProgress) {
		t.Errorf("a webhook that names the progress was sent %v, want it alone", got)
	}
}
