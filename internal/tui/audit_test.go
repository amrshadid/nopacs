// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// readExceptions are the methods whose kind in the audit table differs from
// the API's NO_SIDE_EFFECTS mark, each with why.
var readExceptions = map[string]string{
	// It changes nothing the archive keeps, but it writes a whole copy of the
	// installation out: a person looking for what happened wants to see it.
	"BackupService/CreateBackup": "a backup is shown among the changes",
	// Reads the API does not mark NO_SIDE_EFFECTS.
	"TransferService/GetTransfer":           "a read",
	"TransferService/ListTransfers":         "a read",
	"TransferService/GetTransferProvenance": "a read",
}

// serverMethods are the methods the server records for HTTP routes, DICOM
// queries from a node and the steps it takes by itself, by the names it
// writes them under.
var serverMethods = []string{
	"GET /metrics", "GET /tenants/{tenant}/instances/{patient}/{study}/{series}/{instance}", "GET /tenants/{tenant}/export",
	"GET /tenants/{tenant}/dicom-web/{rest...}", "POST /tenants/{tenant}/dicom-web/{rest...}", "GET /study-links/{tenant}/{token}/dicom-web/{rest...}",
	"GET /tenants/{tenant}/wado", "GET /study-links/{tenant}/{token}/wado",
	"dimse.CFind", "dimse.CMove", "dimse.CGet", "dimse.NCreate", "dimse.NSet", "dimse.NAction", "dimse.NEventReport", "dimse.Associate",
	"dimse.Rejection", "stow.Rejection", "correction.rejection", "correction.rejection_withdrawn", "correction.rejection_narrowed",
	"scrub.schedule", "backup.schedule", "backup.remove", "backup.found", "reception.ended", "reception.files_dropped", "prepared.end", "server/started", "server/stopped", "scrub.request", "correction.profile_rerun", "correction.delete_batch", "transfer.delete_source", "send.masked_stopped",
	"retention.dispose", "hold.adopt", "storage.switch", "repair.object", "repair.automatic", "search.backfill_automatic", "AuditRetention",
	"access.AuditWriter", "nopacs init", "nopacs tenant import", "nopacs backup restore", "nopacs-server key rotate",
	"nopacs backup restore --reconcile-only", "nopacs.registry/CreateTenantStarted", "nopacs.registry/CreateTenantDiscarded", "nopacs.registry/SetTenantState",
}

// TestEveryAPIMethodHasPlainWords guards the audit table against the API: each
// method of every service has words, and is a read exactly when the API marks
// it NO_SIDE_EFFECTS, but for the exceptions named; and no API entry of the
// table names a method the API does not have.
func TestEveryAPIMethodHasPlainWords(t *testing.T) {
	api := map[string]bool{}
	protoregistry.GlobalFiles.RangeFilesByPackage("nopacs.v1", func(fd protoreflect.FileDescriptor) bool {
		for i := range fd.Services().Len() {
			sd := fd.Services().Get(i)
			for j := range sd.Methods().Len() {
				md := sd.Methods().Get(j)
				name := string(sd.Name()) + "/" + string(md.Name())
				opts, _ := md.Options().(*descriptorpb.MethodOptions)
				api[name] = opts.GetIdempotencyLevel() == descriptorpb.MethodOptions_NO_SIDE_EFFECTS
			}
		}
		return true
	})
	if len(api) < 100 {
		t.Fatalf("found %d API methods; the generated package is not registered", len(api))
	}
	for name, read := range api {
		w, ok := auditMethods[name]
		if !ok {
			t.Errorf("%s has no plain words in auditMethods", name)
			continue
		}
		if _, ex := readExceptions[name]; !ex && w.read != read {
			t.Errorf("%s: the table says read=%v, the API says NO_SIDE_EFFECTS=%v", name, w.read, read)
		}
	}
	server := map[string]bool{}
	for _, m := range serverMethods {
		server[m] = true
	}
	for name := range auditMethods {
		if _, inAPI := api[name]; !inAPI && !server[name] {
			t.Errorf("auditMethods names %q, which is neither an API method nor one the server records", name)
		}
	}
}

// TestServerMethodsAndUnknownOnes guards the methods outside the API and the
// fallback: each name the server records maps to words, and a method the
// table does not know is shown by its raw name and counted as a change.
func TestServerMethodsAndUnknownOnes(t *testing.T) {
	for _, m := range serverMethods {
		if w := methodOf(m); w.words == m {
			t.Errorf("%q falls back to its raw name", m)
		}
	}
	got := methodOf("/nopacs.v1.FutureService/DoThing")
	if got.words != "FutureService/DoThing" || got.read {
		t.Errorf("an unknown method = %+v, want its raw name as a change", got)
	}
	if got := methodOf("/nopacs.v1.MonitorService/GetStatus"); got.words != "read the status" || !got.read {
		t.Errorf("GetStatus = %+v", got)
	}
	if got := methodOf(""); got.words == "" || got.read {
		t.Errorf("an empty method = %+v", got)
	}
}

// TestAuditViewsAndRequest guards what each view asks the server for, so
// the server answers exactly what it shows: the changes without the reads,
// refusals by their outcome, everything unfiltered, and one request by its
// id.
func TestAuditViewsAndRequest(t *testing.T) {
	changes := (auditFilter{view: viewChanges}).request("")
	if !changes.GetExcludeReads() || changes.GetOutcome() != v1.AuditOutcome_AUDIT_OUTCOME_UNSPECIFIED {
		t.Errorf("the changes view asks %v", changes)
	}
	if got := (auditFilter{view: viewEverything}).request(""); got.GetExcludeReads() || got.GetOutcome() != v1.AuditOutcome_AUDIT_OUTCOME_UNSPECIFIED {
		t.Errorf("the everything view asks %v", got)
	}
	if got := (auditFilter{view: viewRefusals}).request(""); got.GetOutcome() != v1.AuditOutcome_AUDIT_OUTCOME_REFUSED || got.GetExcludeReads() {
		t.Errorf("the refusals view asks %v", got)
	}
	if got := (auditFilter{view: viewEverything, requestID: "r1"}).request(""); got.GetRequestId() != "r1" {
		t.Errorf("one request's list asks %v", got)
	}
}

// addAuditMix puts reads, a change by a key the fake knows, a refusal with
// its reason and details, and a method the table does not know in the fake,
// newest first.
func addAuditMix(f *fakeserver.Server) {
	addKeys(f, 1)
	addTenants(f, 1)
	for i := range 5 {
		f.AddAudit(&v1.AuditEntry{Id: fmt.Sprintf("s%d", i), Time: timestamp(-1), Method: "/nopacs.v1.MonitorService/GetStatus",
			Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE, LocalUserId: "501", RequestId: fmt.Sprintf("rs%d", i)})
	}
	f.AddAudit(&v1.AuditEntry{Id: "c1", Time: timestamp(-2), Method: "/nopacs.v1.AccessService/CreateKey",
		Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE, KeyId: "k00000000100", Object: "k00000000777", RequestId: "req-1", ClientAddress: "192.0.2.7:4000"})
	f.AddAudit(&v1.AuditEntry{Id: "c2", Time: timestamp(-2), Method: "/nopacs.v1.AccessService/SetGrant",
		Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE, KeyId: "k00000000100", Object: "k00000000777", RequestId: "req-1"})
	f.AddAudit(&v1.AuditEntry{Id: "r1", Time: timestamp(-3), Method: "/nopacs.v1.AccessService/RevokeKey",
		Outcome: v1.AuditOutcome_AUDIT_OUTCOME_REFUSED, KeyId: "k00000000100", RequestId: "req-2",
		Reason:  "the key lacks the admin role on the installation, which revoking another key needs, so nothing was changed",
		Details: map[string]string{"scope": "installation", "zeta": "last", "alpha": "first"}})
	f.AddAudit(&v1.AuditEntry{Id: "u1", Time: timestamp(-4), Method: "/nopacs.v1.FutureService/DoThing",
		Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE, LocalUserId: "501"})
}

// TestAuditListToggle guards the audit list's views: it opens on changes and
// refusals with the reads left out by the server, names a key by its holder,
// keeps a method it does not know, and the view key steps to everything, to
// refusals only, and back.
func TestAuditListToggle(t *testing.T) {
	for _, s := range auditSizes {
		t.Run(fmt.Sprintf("%dx%d", s.w, s.h), func(t *testing.T) { auditToggle(t, s.w, s.h) })
	}
}

// auditToggle is TestAuditListToggle at one size.
func auditToggle(t *testing.T, w, h int) {
	t.Helper()
	r := newRig(t, w, h, addAuditMix)
	r.key("4")
	r.expect("Audit log of the installation · changes and refusals  [4 rows]", "made a key", "gave a key a role",
		"revoked a key", "refused", "FutureService/DoThing", "holder 0", "WHO", "WHAT",
		"changes and refusals: 4 shown; the server leaves the reads out")
	r.key("tab")
	r.expect("Actions on", "show everything")
	r.key("esc")
	r.refuse("read the status")
	r.key("s")
	r.expect("Audit log of the installation · everything  [9 rows]", "read the status", "made a key")
	r.key("tab")
	r.expect("show refusals only")
	r.key("esc")
	r.key("s")
	r.expect("Audit log of the installation · refusals only  [1 row]", "revoked a key")
	r.refuse("made a key", "read the status")
	r.key("s")
	r.expect("· changes and refusals  [4 rows]")
	r.key("?")
	r.expect("shows the next view")
}

// TestAuditListReadsOnePage guards the reading: the server leaves the reads
// out, so a change behind a thousand reads is the first row of one call,
// and a log of changes is read one page at a time.
func TestAuditListReadsOnePage(t *testing.T) {
	r := newRig(t, 80, 24, func(f *fakeserver.Server) {
		for i := range 1200 {
			f.AddAudit(&v1.AuditEntry{Id: fmt.Sprintf("s%04d", i), Time: timestamp(-1), Method: "/nopacs.v1.MonitorService/GetStatus",
				Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE, LocalUserId: "501"})
		}
		f.AddAudit(&v1.AuditEntry{Id: "old", Time: timestamp(-2), Method: "/nopacs.v1.SettingsService/SetSetting",
			Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE, LocalUserId: "501", Object: "key.default-lifetime"})
	})
	r.key("4")
	if got := r.calls("ListAuditEntries"); got != 1 {
		t.Errorf("the first read asked for %d pages, want 1", got)
	}
	r.expect("set a setting", "1 shown", "whole log")
	r.refuse("read the status")

	r = newRig(t, 80, 24, func(f *fakeserver.Server) {
		for i := range 300 {
			f.AddAudit(&v1.AuditEntry{Id: fmt.Sprintf("c%04d", i), Time: timestamp(-1), Method: "/nopacs.v1.SettingsService/SetSetting",
				Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE, LocalUserId: "501"})
		}
	})
	r.key("4")
	if got := r.calls("ListAuditEntries"); got != 1 {
		t.Errorf("a log of changes was read in %d pages, want 1", got)
	}
	r.expect("[100+ rows]")
}

// auditSizes are the terminals the entry's panels are drawn at.
var auditSizes = []struct{ w, h int }{{80, 24}, {100, 30}, {140, 40}}

// TestAuditDetailPanels guards an entry's screen: panels of what happened in
// words with the raw method, who by holder and key, where, the outcome with
// its reason whole and wrapped, every detail on its own row, nothing empty
// shown as a dash, and the keys that open the key, the tenant, the request's
// entries and the key's.
func TestAuditDetailPanels(t *testing.T) {
	for _, s := range auditSizes {
		t.Run(fmt.Sprintf("%dx%d", s.w, s.h), func(t *testing.T) {
			r := newRig(t, s.w, s.h, addAuditMix)
			r.key("4", "s", "s")
			r.expect("revoked a key")
			r.key("enter")
			r.expect("Audit entry r1", "What happened", "revoked a key", "AccessService/RevokeKey", "a refusal of a change",
				"Who", "holder 0", "k00000000100", "Where", "Scope", "installation", "Outcome", "● refused", "Reason",
				"Details", "alpha", "first")
			// The actions stand under the panels, reached by the arrows,
			// which scroll them into view on a short terminal.
			r.key("down")
			r.expect("zeta", "last", "this request's entries")
			// The reason is wrapped at spaces: every word of it is on the
			// screen whole.
			for _, word := range strings.Fields("the key lacks the admin role on the installation, which revoking another key needs, so nothing was changed") {
				r.expect(word)
			}
			// What the entry does not hold is left out, not drawn as a dash.
			r.refuse("From", " -  ", "Object", "Tenant")
			// The scope stands in Where, not again among the details.
			if n := strings.Count(r.screen(), "installation"); n < 1 {
				t.Errorf("the scope is not shown")
			}
			r.key("e")
			r.expect("key k00000000100", "· everything", "made a key", "gave a key a role", "revoked a key")
			r.refuse("read the status")
			r.key("esc", "r")
			r.expect("request req-2", "revoked a key")
			r.refuse("made a key")
			r.key("esc", "o")
			r.expect("Key k00000000100", "holder 0")
		})
	}
}

// TestAuditDetailOfALocalUser guards an entry without a key: the local
// operator is named, the address and key rows are left out, and no key opens
// a key or lists a key's entries.
func TestAuditDetailOfALocalUser(t *testing.T) {
	r := newRig(t, 100, 30, addAuditMix)
	r.key("4", "s", "enter")
	r.expect("Audit entry s0", "read the status", "MonitorService/GetStatus", "a read", "local operator", "501", "● done",
		"the server did what was asked")
	r.refuse("o open the key", "e this key's entries", "Details", "Where")
}

// TestAuditDetailOfAnUnknownMethod guards the fallback on the entry's screen:
// the raw method is said once, as a change.
func TestAuditDetailOfAnUnknownMethod(t *testing.T) {
	r := newRig(t, 100, 30, addAuditMix)
	r.key("4", "end", "enter")
	r.expect("Audit entry u1", "Method", "FutureService/DoThing", "a change")
	if n := strings.Count(r.screen(), "FutureService/DoThing"); n != 1 {
		t.Errorf("the raw method is said %d times, want once", n)
	}
}

// TestAuditFilterByObjectAndMethod guards the audit filter's object and
// method: on a tenant's log the form asks which patient, study or series
// the entries are about and which method, the list then asks the server for
// exactly those (and shows the command that lists the same), and the
// installation's log, which holds no patient, asks for the method alone.
func TestAuditFilterByObjectAndMethod(t *testing.T) {
	got := (auditFilter{view: viewEverything, object: "pat-1/st-2", method: "DataService/ReadFiles"}).request("")
	if got.GetObjectPrefix() != "pat-1/st-2" || got.GetMethod() != "DataService/ReadFiles" {
		t.Errorf("the filter asks %v", got)
	}
	cmd := auditCommand(auditFilter{scope: tenantScope("lab1"), view: viewEverything, object: "pat-1/st-2", method: "DataService/ReadFiles"})
	if !strings.Contains(cmd, "nopacs audit list --tenant lab1 --object pat-1/st-2 --method DataService/ReadFiles") {
		t.Errorf("the list's command is %q", cmd)
	}
	r := newRig(t, 100, 30, nil)
	c := r.m.c
	tf := newAuditFilter(c, 7, auditFilter{scope: tenantScope("lab1"), object: "pat-1"}, nil).(formScreen)
	if tf.index(lblAuditObject) < 0 || tf.index(lblAuditMethod) < 0 || tf.valueOf(lblAuditObject) != "pat-1" {
		t.Fatalf("a tenant's filter has fields %v", fieldLabels(tf))
	}
	tf.fields[tf.index(lblAuditMethod)].in = tf.fields[tf.index(lblAuditMethod)].in.set("DataService/ReadFiles")
	if !strings.Contains(tf.cmdOf(tf), "--object pat-1 --method DataService/ReadFiles") {
		t.Errorf("the form's command is %q", tf.cmdOf(tf))
	}
	msg := deliveredFilter(t, tf)
	if msg.object != "pat-1" || msg.method != "DataService/ReadFiles" {
		t.Errorf("the form sent %+v", msg)
	}
	inst := newAuditFilter(c, 7, auditFilter{scope: installationScope()}, nil).(formScreen)
	if inst.index(lblAuditObject) >= 0 || inst.index(lblAuditMethod) < 0 {
		t.Errorf("the installation's filter has fields %v", fieldLabels(inst))
	}
}

// fieldLabels are the labels of a form's fields, for a failure's message.
func fieldLabels(f formScreen) []string {
	out := make([]string, 0, len(f.fields))
	for _, fld := range f.fields {
		out = append(out, fld.label)
	}
	return out
}

// deliveredFilter submits an audit filter form and returns the filterSetMsg
// it sends its list.
func deliveredFilter(t *testing.T, f formScreen) filterSetMsg {
	t.Helper()
	cmd, err := f.submit(nil, f)
	if err != nil || cmd == nil {
		t.Fatalf("submit: %v", err)
	}
	var found *filterSetMsg
	var walk func(msg tea.Msg)
	walk = func(msg tea.Msg) {
		switch m := msg.(type) {
		case tea.BatchMsg:
			for _, c := range m {
				if c != nil {
					walk(c())
				}
			}
		case deliverMsg:
			if s, ok := m.msg.(filterSetMsg); ok {
				found = &s
			}
		}
	}
	walk(cmd())
	if found == nil {
		t.Fatal("the form sent its list no filter")
	}
	return *found
}
