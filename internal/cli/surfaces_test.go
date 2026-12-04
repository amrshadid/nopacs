// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	_ "github.com/amrshadid/nopacs/gen/nopacs/v1" // registers the contract's files, whose services are listed.
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// surface is what serves one method of the API to a person or an
// assistant: the command of the command line that calls it, the screen of
// the interactive program that does, and the tool of "nopacs mcp" that
// does, or why one of them has none.
type surface struct {
	// Command is the command's path without the program's name, and a flag
	// when the method is served only with it ("setting list --definitions").
	Command string
	// Screen is the interactive program's screen that calls the method.
	Screen string
	// MCPTool is the tool of "nopacs mcp" that serves the method.
	MCPTool string
	// Reason says why a surface is left empty; a method with no command, or
	// with no screen or tool once those are required, needs one.
	Reason string
}

// Which surfaces every method must name, or give a reason for. The
// commands are required now, and so is the tool of a command an assistant
// runs; a screen is checked whenever an entry names one. When these turn
// true, a screen and a tool become required for every method, so the
// table stays the one list of what serves each method.
const (
	surfacesNeedScreen  = false
	surfacesNeedMCPTool = false
)

// surfaces is every method of every service of the API, by "Service.Method",
// and what serves it. TestSurfacesServeEveryMethod fails when the contract
// gains a method this table lacks, or loses one it names.
var surfaces = map[string]surface{
	// AccessService.
	"AccessService.CreateKey":     {Command: "key create"},
	"AccessService.GetKey":        {Command: "key show"},
	"AccessService.ListKeys":      {Command: "key list"},
	"AccessService.RevokeKey":     {Command: "key revoke", MCPTool: "manage_keys"},
	"AccessService.SetGrant":      {Command: "grant set", MCPTool: "manage_grants"},
	"AccessService.ListGrants":    {Command: "grant list"},
	"AccessService.UnsetGrant":    {Command: "grant unset", MCPTool: "manage_grants"},
	"AccessService.WhoAmI":        {Command: "whoami"},
	"AccessService.RotateKey":     {Command: "key rotate"},
	"AccessService.ExtendKey":     {Command: "key extend", MCPTool: "manage_keys"},
	"AccessService.SetKeyRules":   {Command: "key set", MCPTool: "manage_keys"},
	"AccessService.ReinstateKeys": {Command: "key reinstate"},
	// AuditService.
	"AuditService.ListAuditEntries": {Command: "audit list"},
	// AuditSealService.
	"AuditSealService.VerifyAudit":          {Command: "audit verify", MCPTool: "verify_audit"},
	"AuditSealService.ListAuditCheckpoints": {Command: "audit checkpoints"},
	"AuditSealService.ExportAudit":          {Command: "audit export"},
	"AuditSealService.GetAuditPublicKey":    {Command: "audit public-key"},
	// BackupService.
	"BackupService.CreateBackup": {Command: "backup create"},
	"BackupService.ExportTenant": {Command: "tenant export"},
	// CatalogService.
	"CatalogService.ListPatients": {Command: "catalog patients", MCPTool: "list_patients"},
	"CatalogService.GetPatient":   {Command: "patient show"},
	"CatalogService.ListStudies":  {Command: "catalog studies", MCPTool: "list_studies"},
	"CatalogService.GetStudy":     {Command: "study show"},
	"CatalogService.ListSeries":   {Command: "catalog series", MCPTool: "list_series"},
	"CatalogService.GetSeries":    {Command: "series show"},
	// CorrectionService.
	"CorrectionService.Delete":                 {Command: "correction delete", MCPTool: "manage_corrections"},
	"CorrectionService.DeleteBatch":            {Command: "correction delete-batch"},
	"CorrectionService.ListDeleteBatchTargets": {Command: "correction batch-targets"},
	"CorrectionService.Relabel":                {Command: "correction relabel", MCPTool: "manage_corrections"},
	"CorrectionService.Replace":                {Command: "correction replace", MCPTool: "manage_corrections"},
	"CorrectionService.Edit":                   {Command: "correction edit"},
	"CorrectionService.Move":                   {Command: "correction move"},
	"CorrectionService.Merge":                  {Command: "correction merge"},
	"CorrectionService.ListCorrections":        {Command: "correction list"},
	"CorrectionService.GetCorrection":          {Command: "correction show"},
	"CorrectionService.UndoCorrection":         {Command: "correction undo", MCPTool: "manage_corrections"},
	"CorrectionService.PurgeCorrection":        {Command: "correction purge", MCPTool: "manage_corrections"},
	"CorrectionService.AllowArrivals":          {Command: "correction allow"},
	"CorrectionService.ListScrubFindings":      {Command: "job findings"},
	"CorrectionService.ResolveInstances":       {Command: "dataset check"},
	// DataService.
	"DataService.ReadFiles": {Command: "dataset download"},
	"DataService.MakeLinks": {Command: "series link"},
	// DeidService.
	"DeidService.Code":                 {Command: "deid code"},
	"DeidService.ImportLookupCodes":    {Command: "profile lookup import"},
	"DeidService.ListLookupTables":     {Command: "profile lookup list"},
	"DeidService.GetCoverage":          {Command: "deid coverage"},
	"DeidService.RefreshCoverage":      {Command: "deid coverage --refresh"},
	"DeidService.CreatePixelTemplates": {Command: "deid template create"},
	"DeidService.UpdatePixelTemplate":  {Command: "deid template update"},
	"DeidService.DeletePixelTemplate":  {Command: "deid template delete"},
	"DeidService.ListPixelTemplates":   {Command: "deid template list"},
	// JobService.
	"JobService.CreateJob":       {Command: "job create"},
	"JobService.GetJob":          {Command: "job show", MCPTool: "get_job"},
	"JobService.ListJobs":        {Command: "job list", MCPTool: "list_jobs"},
	"JobService.CancelJob":       {Command: "job cancel", MCPTool: "manage_jobs"},
	"JobService.PauseJob":        {Command: "job pause", MCPTool: "manage_jobs"},
	"JobService.ResumeJob":       {Command: "job resume", MCPTool: "manage_jobs"},
	"JobService.RetryJob":        {Command: "job retry", MCPTool: "manage_jobs"},
	"JobService.ListJobFailures": {Command: "job failures"},
	"JobService.ListImportFiles": {Command: "job files"},
	"JobService.ListImportUnits": {Command: "job units"},
	"JobService.GetJobReport":    {Command: "job report", MCPTool: "job_report"},
	// MetadataService.
	"MetadataService.GetSeriesMetadata":   {Command: "series show", MCPTool: "series_metadata"},
	"MetadataService.GetInstanceMetadata": {Command: "series show --instance"},
	// MonitorService.
	"MonitorService.GetStatus": {Command: "tenant status"},
	"MonitorService.Watch":     {Command: "tenant watch"},
	// NodeService.
	"NodeService.CreateNode": {Command: "node create"},
	"NodeService.GetNode":    {Command: "node show"},
	"NodeService.ListNodes":  {Command: "node list"},
	"NodeService.UpdateNode": {Command: "node update"},
	"NodeService.DeleteNode": {Command: "node delete"},
	"NodeService.EchoNode":   {Command: "node echo", MCPTool: "manage_peers"},
	"NodeService.Query":      {Command: "node query"},
	"NodeService.Retrieve":   {Command: "node retrieve"},
	// ProfileService.
	"ProfileService.CreateProfileVersion": {Command: "profile create", MCPTool: "manage_profiles"},
	"ProfileService.GetProfileVersion":    {Command: "profile show"},
	"ProfileService.ListProfiles":         {Command: "profile list"},
	"ProfileService.ListProfileVersions":  {Command: "profile versions"},
	"ProfileService.ValidateProfile":      {Command: "profile validate", MCPTool: "manage_profiles"},
	"ProfileService.ListProfileBases":     {Command: "profile bases"},
	"ProfileService.TryProfile":           {Command: "profile try"},
	"ProfileService.ExplainProfile":       {Command: "profile explain"},
	"ProfileService.DiffProfileVersions":  {Command: "profile diff", MCPTool: "manage_profiles"},
	"ProfileService.DescribeProfile":      {Command: "profile describe", MCPTool: "manage_profiles"},
	// QuarantineService.
	"QuarantineService.ListQuarantinedFiles":   {Command: "quarantine list"},
	"QuarantineService.GetQuarantinedFile":     {Command: "quarantine show"},
	"QuarantineService.ReleaseQuarantinedFile": {Command: "quarantine release", MCPTool: "manage_quarantine"},
	"QuarantineService.RejectQuarantinedFile":  {Command: "quarantine reject", MCPTool: "manage_quarantine"},
	"QuarantineService.DecideQuarantinedFiles": {Command: "quarantine release --all", MCPTool: "manage_quarantine"},
	// ReceiverService.
	"ReceiverService.CreateReceiver":     {Command: "receiver create", MCPTool: "manage_receivers"},
	"ReceiverService.GetReceiver":        {Command: "receiver show"},
	"ReceiverService.ListReceivers":      {Command: "receiver list"},
	"ReceiverService.UpdateReceiver":     {Command: "receiver update", MCPTool: "manage_receivers"},
	"ReceiverService.DeleteReceiver":     {Command: "receiver delete", MCPTool: "manage_receivers"},
	"ReceiverService.TryReceiverProfile": {Command: "receiver try-profile"},
	// ReceptionService.
	"ReceptionService.ListReceptions":   {Command: "reception list"},
	"ReceptionService.GetReception":     {Command: "reception show"},
	"ReceptionService.GetStudyIngest":   {Command: "study ingest", MCPTool: "study_completion"},
	"ReceptionService.RetryReception":   {Command: "reception retry", MCPTool: "manage_quarantine"},
	"ReceptionService.DiscardReception": {Command: "reception discard", MCPTool: "manage_quarantine"},
	// ReplicaService.
	"ReplicaService.ListReplicas":    {Command: "replica list"},
	"ReplicaService.AttachReplica":   {Command: "replica attach"},
	"ReplicaService.DetachReplica":   {Command: "replica detach", MCPTool: "manage_storages"},
	"ReplicaService.BackfillReplica": {Command: "replica backfill"},
	"ReplicaService.Repair":          {Command: "replica repair", MCPTool: "manage_storages"},
	"ReplicaService.Recall":          {Command: "replica recall", MCPTool: "manage_storages"},
	"ReplicaService.SwitchStorage":   {Command: "replica switch", MCPTool: "manage_storages"},
	"ReplicaService.VerifySample":    {Command: "replica verify", MCPTool: "manage_storages"},
	// RetentionService.
	"RetentionService.CreateRetentionRule": {Command: "retention rule create", MCPTool: "manage_retention"},
	"RetentionService.GetRetentionRule":    {Command: "retention rule show"},
	"RetentionService.ListRetentionRules":  {Command: "retention rule list"},
	"RetentionService.UpdateRetentionRule": {Command: "retention rule update", MCPTool: "manage_retention"},
	"RetentionService.DeleteRetentionRule": {Command: "retention rule delete", MCPTool: "manage_retention"},
	"RetentionService.ListDueStudies":      {Command: "retention due"},
	"RetentionService.Dispose":             {Command: "retention dispose", MCPTool: "manage_retention"},
	"RetentionService.ConfirmClock":        {Command: "retention clock --confirm", MCPTool: "manage_retention"},
	"RetentionService.PlaceHold":           {Command: "hold place", MCPTool: "manage_retention"},
	"RetentionService.ReleaseHold":         {Command: "hold release", MCPTool: "manage_retention"},
	"RetentionService.GetHold":             {Command: "hold show"},
	"RetentionService.ListHolds":           {Command: "hold list"},
	// RouteService.
	"RouteService.CreateRuleSet":   {Command: "route create", MCPTool: "manage_routes"},
	"RouteService.GetRuleSet":      {Command: "route get"},
	"RouteService.ListRuleSets":    {Command: "route list"},
	"RouteService.ActivateRuleSet": {Command: "route activate"},
	"RouteService.ExplainRoute":    {Command: "route explain", MCPTool: "manage_routes"},
	"RouteService.DryRunRoutes":    {Command: "route dry-run", MCPTool: "manage_routes"},
	"RouteService.GetRouteHits":    {Command: "route hits"},
	// SearchService.
	"SearchService.Search":               {Command: "search", MCPTool: "search"},
	"SearchService.ListSearchAttributes": {Command: "search attributes", MCPTool: "search_attributes"},
	"SearchService.BackfillAttribute":    {Command: "search backfill", MCPTool: "manage_jobs"},
	// SenderService.
	"SenderService.CreateSender": {Command: "sender create"},
	"SenderService.GetSender":    {Command: "sender show"},
	"SenderService.ListSenders":  {Command: "sender list"},
	"SenderService.UpdateSender": {Command: "sender update"},
	"SenderService.DeleteSender": {Command: "sender delete", MCPTool: "manage_peers"},
	"SenderService.TestSender":   {Command: "sender test", MCPTool: "manage_peers"},
	// SettingsService.
	"SettingsService.GetSetting":             {Command: "setting get", MCPTool: "manage_settings"},
	"SettingsService.SetSetting":             {Command: "setting set", MCPTool: "manage_settings"},
	"SettingsService.UnsetSetting":           {Command: "setting unset", MCPTool: "manage_settings"},
	"SettingsService.ListSettings":           {Command: "setting list", MCPTool: "manage_settings"},
	"SettingsService.ListSettingDefinitions": {Command: "setting list --definitions", MCPTool: "manage_settings"},
	// StorageService.
	"StorageService.CreateStorage": {Command: "storage create"},
	"StorageService.GetStorage":    {Command: "storage show"},
	"StorageService.ListStorages":  {Command: "storage list"},
	"StorageService.UpdateStorage": {Command: "storage update"},
	"StorageService.DeleteStorage": {Command: "storage delete", MCPTool: "manage_storages"},
	"StorageService.TestStorage":   {Command: "storage test", MCPTool: "manage_storages"},
	// TenantService.
	"TenantService.CreateTenant":  {Command: "tenant create", MCPTool: "manage_tenants"},
	"TenantService.GetTenant":     {Command: "tenant show"},
	"TenantService.ListTenants":   {Command: "tenant list", MCPTool: "list_tenants"},
	"TenantService.DeleteTenant":  {Command: "tenant delete"},
	"TenantService.ReclaimTenant": {Command: "tenant reclaim"},
	// TransferService.
	"TransferService.CreateTransfer": {Command: "transfer create"},
	"TransferService.GetTransfer":    {Command: "transfer show"},
	"TransferService.ListTransfers":  {Command: "transfer list"},
	// WebhookService.
	"WebhookService.CreateWebhook":         {Command: "webhook create"},
	"WebhookService.GetWebhook":            {Command: "webhook show"},
	"WebhookService.ListWebhooks":          {Command: "webhook list"},
	"WebhookService.UpdateWebhook":         {Command: "webhook update"},
	"WebhookService.DeleteWebhook":         {Command: "webhook delete"},
	"WebhookService.RotateWebhookSecret":   {Command: "webhook rotate"},
	"WebhookService.PauseWebhook":          {Command: "webhook pause"},
	"WebhookService.ResumeWebhook":         {Command: "webhook resume"},
	"WebhookService.SkipWebhookEvent":      {Command: "webhook skip"},
	"WebhookService.TestWebhook":           {Command: "webhook test"},
	"WebhookService.ListWebhookDeliveries": {Command: "webhook deliveries"},
	// WorklistService.
	"WorklistService.CreateStep": {Command: "worklist create"},
	"WorklistService.UpdateStep": {Command: "worklist update"},
	"WorklistService.CancelStep": {Command: "worklist cancel"},
	"WorklistService.GetStep":    {Command: "worklist show"},
	"WorklistService.ListSteps":  {Command: "worklist list"},
}

// TestSurfacesServeEveryMethod guards that no method of the API is left
// without a way to reach it unseen: every method of every service the
// contract registers has an entry and no entry names a method the contract
// lacks; each entry names a command or says why it has none; a command named
// is one of the tree, with the flag named, and the command line's code calls
// the method; a tool named is one "nopacs mcp" lists, and the tool its
// command runs under; a screen named is not blank.
func TestSurfacesServeEveryMethod(t *testing.T) {
	methods := contractMethods(t)
	if len(methods) < 150 {
		t.Fatalf("only %d methods found; the walk of the contract is wrong", len(methods))
	}
	for _, m := range methods {
		if _, ok := surfaces[m]; !ok {
			t.Errorf("the method %s has no entry in surfaces: name the command that serves it, or why none does", m)
		}
	}
	for m := range surfaces {
		if !slices.Contains(methods, m) {
			t.Errorf("surfaces names %s, which is not a method of the contract", m)
		}
	}

	root := Command(Env{})
	tools := map[string]bool{}
	for _, tool := range (&mcpTools{root: root}).list() {
		tools[tool.Name] = true
	}
	calls := cliCalls(t)
	for m, s := range surfaces {
		switch {
		case s.Command == "" && s.Reason == "":
			t.Errorf("%s: no command serves it and no reason says why", m)
		case s.Command != "":
			checkSurfaceCommand(t, root, m, s.Command)
			if !calls[m] {
				t.Errorf("%s: served by %q, but the command line's code never calls it", m, s.Command)
			}
		}
		if s.MCPTool != "" {
			if !tools[s.MCPTool] {
				t.Errorf("%s: the tool %q is not one nopacs mcp lists", m, s.MCPTool)
			}
			path, _, _ := strings.Cut(s.Command, " --")
			if c, ok := mcpCommands[path]; ok && c.tool != "" && c.tool != s.MCPTool {
				t.Errorf("%s: names the tool %q, but %q runs under %q", m, s.MCPTool, path, c.tool)
			}
		}
		// A command an assistant runs through a tool names that tool here
		// too, so the table and the assistant's own table never disagree.
		path, _, _ := strings.Cut(s.Command, " --")
		if c, ok := mcpCommands[path]; ok && c.tool != "" && s.MCPTool == "" {
			t.Errorf("%s: %q runs under the tool %q, which the entry does not name", m, path, c.tool)
		}
		if s.Screen != "" && strings.TrimSpace(s.Screen) != s.Screen {
			t.Errorf("%s: the screen %q has spaces around it", m, s.Screen)
		}
		if surfacesNeedScreen && s.Screen == "" && s.Reason == "" {
			t.Errorf("%s: no screen serves it and no reason says why", m)
		}
		if surfacesNeedMCPTool && s.MCPTool == "" && s.Reason == "" {
			t.Errorf("%s: no tool serves it and no reason says why", m)
		}
	}
}

// contractMethods lists every method of every service of the contract's
// package, as "Service.Method", from the descriptors the generated code
// registers: a method added to a .proto file is listed without this test
// being told.
func contractMethods(t *testing.T) []string {
	t.Helper()
	var out []string
	protoregistry.GlobalFiles.RangeFilesByPackage("nopacs.v1", func(f protoreflect.FileDescriptor) bool {
		for i := range f.Services().Len() {
			svc := f.Services().Get(i)
			for j := range svc.Methods().Len() {
				out = append(out, string(svc.Name())+"."+string(svc.Methods().Get(j).Name()))
			}
		}
		return true
	})
	slices.Sort(out)
	return out
}

// checkSurfaceCommand holds a table's command to the tree: its path is a
// command a person can run, and the flag it names, if any, is one of its
// own.
func checkSurfaceCommand(t *testing.T, root *cobra.Command, method, command string) {
	t.Helper()
	path, flag, hasFlag := strings.Cut(command, " --")
	cmd := commandAt(root, path)
	if cmd == nil || cmd.Hidden || !slices.Contains(leafCommands(root), path) {
		t.Errorf("%s: %q is not a command a person can run", method, path)
		return
	}
	if hasFlag && cmd.Flags().Lookup(flag) == nil {
		t.Errorf("%s: %q has no flag --%s", method, path, flag)
	}
}

// cliCalls finds, in the command line's own code (this package and those
// under it, tests left out), every method it calls through a field of
// client.Client, by "Service.Method".
func cliCalls(t *testing.T) map[string]bool {
	t.Helper()
	fields := map[string]string{}
	ct := reflect.TypeFor[client.Client]()
	for i := range ct.NumField() {
		f := ct.Field(i)
		if svc, ok := strings.CutSuffix(f.Type.Name(), "Client"); ok && f.IsExported() && strings.HasSuffix(svc, "Service") {
			fields[f.Name] = svc
		}
	}
	if len(fields) < 20 {
		t.Fatalf("only %d service fields found on client.Client", len(fields))
	}
	call := regexp.MustCompile(`\.([A-Z][A-Za-z]*)\.([A-Z][A-Za-z]*)\(`)
	out := map[string]bool{}
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, err := os.ReadFile(p) //nolint:gosec // G304: a source file of this package's own tree.
		if err != nil {
			return err
		}
		for _, m := range call.FindAllStringSubmatch(string(b), -1) {
			if svc, ok := fields[m[1]]; ok {
				out[svc+"."+m[2]] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
