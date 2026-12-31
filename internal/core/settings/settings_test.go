// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"errors"
	"testing"
	"time"
)

// TestBuiltin guards the built-in list: it is a valid table, the key's
// default lifetime is installation-only with a default of 90 days, and each
// setting the reception pipeline reads has the kind, the default and the
// scope the API contract gives it (storage.proto, receiver.proto,
// monitor.proto, and the walk-through's table of settings).
func TestBuiltin(t *testing.T) {
	tab := MustBuiltin()
	d, ok := tab.Lookup(KeyDefaultLifetime)
	if !ok || d.TenantOverride {
		t.Fatalf("%+v %v", d, ok)
	}
	if v, err := ParseDuration(d.Default); err != nil || v != 90*24*time.Hour {
		t.Errorf("default %q is %v, %v", d.Default, v, err)
	}
	if _, ok := tab.Lookup("no.such"); ok {
		t.Error("an unknown name is found")
	}
	want := map[string]struct {
		kind       Kind
		def        string
		tenantOnly bool
	}{
		KeyDefaultLifetime:      {InstallationOnly, "90d", false},
		StorageDirectoryRoots:   {InstallationOnly, "", false},
		StorageS3Endpoints:      {InstallationOnly, "", false},
		StorageReserve:          {InstallationOnly, "10%,10GiB", false},
		ReceiverPorts:           {SetByInstallation, "", true},
		ReceiverBindAddresses:   {InstallationOnly, "", false},
		IncomingLimit:           {SetByInstallation, "0", false},
		EventsRetention:         {Ordinary, "90d", false},
		ReceiverHeaderLimit:     {InstallationOnly, "256MiB", false},
		ReceiverStartLimit:      {SetByInstallation, "15m", false},
		ReceiverAllowAsReceived: {SetByInstallation, "false", false},
		DeidPixelLimit:          {SetByInstallation, "1GiB", false},
		DeidMemory:              {InstallationOnly, "2GiB", false},
		DeidListCacheBytes:      {InstallationOnly, "256MiB", false},
		DeidBaseProfile:         {Ordinary, "", true},
		APICORSOrigins:          {InstallationOnly, "", false},
		ServerPublicURL:         {InstallationOnly, "", false},
		AccessTrustedProxies:    {InstallationOnly, "", false},
		AccessForwardedHeader:   {InstallationOnly, "x-forwarded-for", false},
		AccessAllowedNetworks:   {InstallationOnly, "", false},
		AccessDeniedNetworks:    {InstallationOnly, "", false},
		AccessTenantNetworks:    {Ordinary, "", false},
		AccessFailureLimit:      {InstallationOnly, "10", false},
		AccessFailureWindow:     {InstallationOnly, "1m", false},
		AccessBlockTime:         {InstallationOnly, "15m", false},
		KeyMaxLifetime:          {InstallationOnly, "3650d", false},
		KeyExpiryWarning:        {InstallationOnly, "7d", false},
		KeyRequestTenants:       {InstallationOnly, "", false},
		KeyRequestPerAddress:    {InstallationOnly, "5", false},
		KeyRequestOpenPerTenant: {InstallationOnly, "20", false},
		KeyRequestOpen:          {InstallationOnly, "100", false},
		KeyRequestLifetime:      {InstallationOnly, "8h", false},

		SenderDestinations:          {InstallationOnly, "", false},
		SenderAllowPlainHTTP:        {InstallationOnly, "false", false},
		SenderMaxAssociations:       {InstallationOnly, "32", false},
		SenderTenantMaxAssociations: {SetByInstallation, "8", false},
		JobFailuresKept:             {Ordinary, "10000", false},
		JobSendBatchMax:             {SetByInstallation, "10000", false},
		DeidChangeTrialStudies:      {Ordinary, "20", false},

		AuditSealInterval: {InstallationOnly, "10m", false},
		AuditRetention:    {InstallationOnly, "0", false},
		AuditReads:        {InstallationOnly, "counted", false},

		ReadPerCaller: {InstallationOnly, "16", false},
		ReadPerServer: {InstallationOnly, "256", false},

		ScrubRate:       {Ordinary, "64MiB", false},
		ScrubInterval:   {Ordinary, "30d", false},
		SearchFacetRows: {Ordinary, "1000000", false},
		SearchSortRows:  {Ordinary, "100000", false},

		ScrubArchiveSample: {Ordinary, "0%", false},
		ReplicaLagAlert:    {Ordinary, "1h", false},
		ReplicaRate:        {Ordinary, "0", false},
		RecallWait:         {Ordinary, "48h", false},

		DeleteGrace: {Ordinary, "7d", false},

		BackupMaxDuration: {InstallationOnly, "6h", false},
		BackupInterval:    {InstallationOnly, "0", false},
		BackupTime:        {InstallationOnly, "02:00", false},
		BackupZone:        {InstallationOnly, "UTC", false},
		BackupDirectory:   {InstallationOnly, "", false},
		BackupKeep:        {InstallationOnly, "7", false},

		ImportRoots:          {InstallationOnly, "", false},
		ImportAllowedRoots:   {SetByInstallation, "", true},
		ImportMaxUnits:       {SetByInstallation, "4", false},
		ImportServerMaxUnits: {InstallationOnly, "8", false},
		ImportMaxDirEntries:  {InstallationOnly, "200000", false},

		ReplicaRepair:           {Ordinary, "manual", false},
		ReplicaRepairLease:      {Ordinary, "1m", false},
		RetentionShortenNotice:  {SetByInstallation, "30d", false},
		RetentionMaxClockStep:   {InstallationOnly, "2d", false},
		RetentionMaxPerPass:     {SetByInstallation, "1000", false},
		CorrectionBatchMax:      {SetByInstallation, "10000", false},
		QuarantineWarnAge:       {Ordinary, "30d", false},
		QuarantineWarnBytes:     {Ordinary, "0", false},
		QuotaBytes:              {SetByInstallation, "", false},
		QuotaInstances:          {SetByInstallation, "", false},
		QuotaWarn:               {Ordinary, "90%", false},
		TransferWait:            {Ordinary, "24h", false},
		RetrieveMaxStudyBytes:   {InstallationOnly, "16GiB", false},
		WebhookDestinations:     {InstallationOnly, "", false},
		WebhookAllowPlainHTTP:   {InstallationOnly, "false", false},
		QRMaxMatches:            {Ordinary, "10000", false},
		QRMaxRetrieves:          {SetByInstallation, "4", false},
		QRCallerAssociations:    {SetByInstallation, "8", false},
		QRCallerFindsPerMinute:  {SetByInstallation, "600", false},
		TranscodeMaxBytes:       {InstallationOnly, "1GiB", false},
		TranscodeMaxConcurrent:  {InstallationOnly, "", false},
		CommitmentTimeout:       {Ordinary, "1h", false},
		DownloadLinkLifetime:    {Ordinary, "15m", false},
		DownloadDirect:          {SetByInstallation, "false", false},
		DownloadPackageLifetime: {Ordinary, "7d", false},
		DownloadPackageBytes:    {Ordinary, "1TiB", false},
		DownloadPackagesPerKey:  {Ordinary, "100", false},
		DownloadPreparedBytes:   {Ordinary, "100GiB", false},
		DatasetMembers:          {Ordinary, "200000", false},
		DatasetSnapshots:        {Ordinary, "1000", false},
		StudyLinkEnabled:        {Ordinary, "false", false},
		StudyLinkLifetime:       {Ordinary, "7d", false},
		StudyLinksPerKey:        {Ordinary, "100", false},
		WorklistKeep:            {Ordinary, "3d", false},
		WorklistExpire:          {Ordinary, "7d", false},
		WorklistMaxMatches:      {Ordinary, "500", false},
		WorklistCharset:         {Ordinary, "ISO_IR 192", false},
		MPPSKeep:                {Ordinary, "30d", false},
		PreparedExpire:          {Ordinary, "180d", false},
		PreparedMaxWaiting:      {Ordinary, "10000", false},
		RejectionMaxTargets:     {Ordinary, "10000", false},
		Deface:                  {SetByInstallation, "off", false},
		DefaceMaskedPictures:    {SetByInstallation, "false", false},
		Mask:                    {Ordinary, "off", false},
		MaskKeep:                {Ordinary, "", false},
		MaskExactLookup:         {Ordinary, "false", false},
		MaskSearchesPerHour:     {Ordinary, "600", false},
		MaskSendTo:              {Ordinary, "", true},
	}
	if got := tab.Names(); len(got) != len(want) {
		t.Errorf("names %v, want the %d this test knows", got, len(want))
	}
	for name, w := range want {
		d, ok := tab.Lookup(name)
		if !ok {
			t.Errorf("%s is not built in", name)
			continue
		}
		if d.Kind() != w.kind || d.Default != w.def || d.TenantOnly != w.tenantOnly {
			t.Errorf("%s: kind %v, default %q, tenant only %v; want %v, %q, %v", name, d.Kind(), d.Default, d.TenantOnly, w.kind, w.def, w.tenantOnly)
		}
	}
}

// TestKeyLifetimeBounds guards the key lifetime's rule at each bound and one
// past it, in both units.
func TestKeyLifetimeBounds(t *testing.T) {
	d, _ := MustBuiltin().Lookup(KeyDefaultLifetime)
	for v, ok := range map[string]bool{
		"1h": true, "0h": false, "3650d": true, "3651d": false, "87600h": true, "87601h": false,
		"2160h": true, "90d": true, "60m": true, "3600s": true, "59m": false, "": false, "90": false, "d": false, "-1d": false, "1.5d": false,
		"090d": false, "90D": false, "1d1h": false, " 90d": false, "99999999999999999999d": false,
	} {
		if err := d.Validate(v); (err == nil) != ok {
			t.Errorf("%q: accepted %v, want %v (%v)", v, err == nil, ok, err)
		}
	}
}

// TestNewRefusesMistakes guards New against a table it could not serve: a bad
// or repeated name, no rule, and a default its own rule refuses.
func TestNewRefusesMistakes(t *testing.T) {
	ok := func(string) error { return nil }
	no := func(string) error { return errors.New("no") }
	for name, defs := range map[string][]Definition{
		"bad name":    {{Name: "Bad", Validate: ok}},
		"empty name":  {{Name: "", Validate: ok}},
		"long name":   {{Name: string(make([]byte, 129)), Validate: ok}},
		"twice":       {{Name: "a", Validate: ok}, {Name: "a", Validate: ok}},
		"no rule":     {{Name: "a"}},
		"bad default": {{Name: "a", Validate: no}},
		"reserved":    {{Name: ReservedPrefix + "x", Validate: ok}},
		"set by the installation without a tenant value": {{Name: "a", Validate: ok, TenantSetByInstallation: true}},
		"tenant only, with no tenant value":              {{Name: "a", Validate: ok, TenantOnly: true}},
	} {
		if _, err := New(defs...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	tab, err := New(Definition{Name: "b.two", Validate: ok}, Definition{Name: "a.one", Validate: ok, TenantOverride: true})
	if err != nil {
		t.Fatal(err)
	}
	if n := tab.Names(); len(n) != 2 || n[0] != "a.one" {
		t.Errorf("names are not in order: %v", n)
	}
}
