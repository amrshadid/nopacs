// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestImportDropsTheSettingsTheInstallationDecides guards a tenant handed to
// another installation: its overrides of settings an installation decides
// (receiver.ports and deid.pixel-limit, which only an admin of the
// installation sets on a tenant, and sender.destinations, which no tenant
// may hold), nor one this version does not know (future.setting, which a
// later version could give effect to after an upgrade), each named in the
// import's report and its master audit entry and dropped with an entry of
// its own in the tenant's log; a setting the tenant's own admin sets
// (commitment.timeout) stays.
func TestImportDropsTheSettingsTheInstallationDecides(t *testing.T) {
	r := newRig(t, false)
	for name, value := range map[string]string{
		settings.ReceiverPorts: "12291", settings.DeidPixelLimit: "2GiB", settings.SenderDestinations: "10.0.0.0/8",
		settings.CommitmentTimeout: "30m", "future.setting": "on",
	} {
		if err := r.st.SetSetting(r.ctx, name, value, r.masterAudit(), nil); err != nil {
			t.Fatal(err)
		}
	}
	path, _, key := r.export()
	tg := newTarget(t, r)
	rep, err := tg.importInto(r, path, key, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{settings.DeidPixelLimit, "future.setting", settings.ReceiverPorts, settings.SenderDestinations}
	if !slices.Equal(rep.DroppedSettings, want) {
		t.Fatalf("the import dropped %v, want %v", rep.DroppedSettings, want)
	}
	entries, _, err := tg.m.ListAudit(r.ctx, master.AuditFilter{TenantName: "lab"}, master.Page{Limit: 10})
	if err != nil || len(entries) != 1 || entries[0].Details["settings_dropped"] != strings.Join(want, ",") {
		t.Fatalf("the import's audit entry: %+v %v", entries, err)
	}
	row, err := tg.m.TenantByName(r.ctx, "lab")
	if err != nil {
		t.Fatal(err)
	}
	st, err := OpenTenant(r.ctx, tg.keys, tg.dataDir, row)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	for _, name := range want {
		if v, err := st.Setting(r.ctx, name); fault.KindOf(err) != fault.NotFound {
			t.Errorf("%s is %q on the imported tenant (%v), want no value of its own", name, v, err)
		}
	}
	if v, err := st.Setting(r.ctx, settings.CommitmentTimeout); err != nil || v != "30m" {
		t.Errorf("commitment.timeout is %q (%v), want the tenant's own 30m kept", v, err)
	}
	log, _, err := st.ListAudit(r.ctx, master.AuditFilter{}, master.Page{Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	dropped := map[string]bool{}
	for _, e := range log {
		if e.Method == ImportMethod && e.Details["from_installation"] == r.id && strings.Contains(e.Reason, "is dropped") {
			dropped[e.Object] = true
			if e.Object == "future.setting" && !strings.HasSuffix(e.Reason, "this installation's version does not know it") {
				t.Errorf("the entry of the unknown setting says %q", e.Reason)
			}
		}
	}
	for _, name := range want {
		if !dropped[name] {
			t.Errorf("the tenant's log has no entry of %s dropped", name)
		}
	}
}

// TestImportKeepsWhatEachCallerMayDo guards the Query/Retrieve block of a tenant
// handed to another installation: each caller's own destinations, an empty list,
// which is no destination, its limit of associations, and the title a C-MOVE
// calls as come with the receiver, since one lost would give a caller more on
// the new installation than it had.
func TestImportKeepsWhatEachCallerMayDo(t *testing.T) {
	r := newRig(t, false)
	now := time.Now()
	if _, err := r.st.(tenant.Sending).CreateSender(r.ctx, tenant.Sender{Name: "viewer", Type: tenant.SenderDIMSE, Enabled: true,
		DIMSE: tenant.DIMSESender{Host: "192.0.2.9", Port: 104, CalledAETitle: "VIEWER", CallingAETitle: "ARCHIVE"}}, now, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	rule := func(ae string) tenant.CallerRule {
		return tenant.CallerRule{CallingAETitle: ae, AddressRange: "192.0.2.0/24"}
	}
	want := &tenant.QueryRetrieve{Move: true, StudyRoot: true, MoveAsCalled: true, Destinations: []string{"viewer"}, Callers: []tenant.QRCaller{
		{CallerRule: rule("ONE"), Destinations: &tenant.QRCallerDestinations{Senders: []string{"viewer"}}, MaxAssociations: 2},
		{CallerRule: rule("NONE"), Destinations: &tenant.QRCallerDestinations{}}, {CallerRule: rule("ALL")}}}
	if _, err := r.p.CreateReceiver(r.ctx, tenant.Receiver{Name: "qr", Type: tenant.ReceiverDIMSE, Storage: "main",
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes,
		DIMSE: tenant.DIMSEReceiver{Port: 11113, AETitle: "QR", QueryRetrieve: want}}, now, r.audit(), nil); err != nil {
		t.Fatal(err)
	}
	path, _, key := r.export()
	tg := newTarget(t, r)
	if _, err := tg.importInto(r, path, key, false); err != nil {
		t.Fatal(err)
	}
	row, err := tg.m.TenantByName(r.ctx, "lab")
	if err != nil {
		t.Fatal(err)
	}
	st, err := OpenTenant(r.ctx, tg.keys, tg.dataDir, row)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	got, err := st.(tenant.Pipeline).Receiver(r.ctx, "qr")
	if err != nil || !want.Equal(got.DIMSE.QueryRetrieve) {
		t.Errorf("the imported receiver's block is %+v, %v; want %+v", got.DIMSE.QueryRetrieve, err, want)
	}
}

// TestImportRefusalNamesTheImport guards the words of an import's refusal: a
// file the transfer key does not open, refused by the encrypted file's
// reader, and a tenant the installation already holds, are told as the
// tenant import's ("tenant import: ...", the export and its transfer key),
// never as a backup's, with their kind kept.
func TestImportRefusalNamesTheImport(t *testing.T) {
	r := newRig(t, false)
	path, _, key := r.export()
	tg := newTarget(t, r)
	other, _, err := secret.NewTransferKey()
	if err != nil {
		t.Fatal(err)
	}
	_, err = tg.importInto(r, path, other, false)
	if msg := fault.Message(err); fault.KindOf(err) != fault.Invalid ||
		msg != "tenant import: the export does not open: it was changed, cut short or extended, or it was made with another transfer key" {
		t.Errorf("another transfer key: %q (%v)", msg, fault.KindOf(err))
	}
	if _, err := tg.importInto(r, path, key, false); err != nil {
		t.Fatal(err)
	}
	_, err = tg.importInto(r, path, key, false)
	if msg := fault.Message(err); fault.KindOf(err) != fault.Conflict || msg != "tenant import: this installation already has a tenant named lab" {
		t.Errorf("a tenant held already: %q (%v)", msg, fault.KindOf(err))
	}
}

// TestImportRefusesAMalformedSourceID guards the import against an export
// whose source installation id is not one: refused before anything is
// written, so a long id never stops an unverified import half way at an
// audit entry it does not fit.
func TestImportRefusesAMalformedSourceID(t *testing.T) {
	r := newRig(t, false)
	path := filepath.Join(filepath.Dir(r.dataDir), "lab.export")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) // #nosec G304 -- the test's own directory.
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := ExportTenant(r.ctx, ExportConfig{Installation: strings.Repeat("x", 2000), Keys: r.keys, Tenant: "lab", TenantID: tenantID,
		Driver: master.SQLiteDriver, DB: r.st.(snapshot.Database), Store: r.st, Owners: r.ownerCheck(), Out: f})
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	tg := newTarget(t, r)
	_, err = ImportTenant(r.ctx, ImportConfig{File: path, TransferKey: key, Keys: tg.keys, Installation: tg.id, Master: tg.m, DataDir: tg.dataDir,
		RebuildTimeout: time.Minute, UnverifiedSource: true})
	if msg := fault.Message(err); fault.KindOf(err) != fault.Invalid || !strings.HasPrefix(msg, "tenant import: the export names its source installation by something that is not an installation id") {
		t.Fatalf("an export from a 2000-byte installation id: %q (%v)", msg, fault.KindOf(err))
	}
	if _, err := tg.m.TenantByName(r.ctx, "lab"); fault.KindOf(err) != fault.NotFound {
		t.Errorf("the refused import left a tenant: %v", err)
	}
	db, err := (driver.SQLiteTenants{DataDir: tg.dataDir}).Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(db); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused import wrote the tenant's database %s (%v)", db, err)
	}
}

// TestDroppedDetailFitsTheAuditEntry guards the import's last step against
// an export holding many settings: the names it dropped are cut, on a
// name's boundary, to fit an audit detail, saying how many more there were.
func TestDroppedDetailFitsTheAuditEntry(t *testing.T) {
	if got := droppedDetail([]string{"a.b", "c.d"}); got != "a.b,c.d" {
		t.Errorf("two names: %q", got)
	}
	var names []string
	for i := range 40 {
		names = append(names, "future.setting-"+strconv.Itoa(i))
	}
	got := droppedDetail(names)
	if len(got) > master.MaxAuditDetailValueLength || !strings.HasPrefix(got, "future.setting-0,future.setting-1,") || !strings.HasSuffix(got, " more") {
		t.Errorf("forty names: %q (%d bytes)", got, len(got))
	}
	if strings.Count(got, ",")+mustMore(t, got) != 40 {
		t.Errorf("forty names: %q does not account for all forty", got)
	}
}

// mustMore returns the count in the "+N more" that ends s.
func mustMore(t *testing.T, s string) int {
	t.Helper()
	i := strings.LastIndex(s, "+")
	n, err := strconv.Atoi(strings.TrimSuffix(s[i+1:], " more"))
	if err != nil {
		t.Fatalf("%q ends in no count: %v", s, err)
	}
	return n
}
