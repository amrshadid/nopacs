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
	"github.com/amrshadid/nopacs/internal/tui"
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
// commands are required, and so is a screen of the interactive program: each
// method names the place of the program's map that calls it, or says why the
// program has none. A tool of "nopacs mcp" is required too: each method
// names the tool that serves it, or the reason in its entry, or its command
// has a reason in the assistant's own table (mcpCommands), so no method is
// left without an answer to "can an assistant do this, and if not, why".
const (
	surfacesNeedScreen  = true
	surfacesNeedMCPTool = true
)

// surfaces is every method of every service of the API, by "Service.Method",
// and what serves it. TestSurfacesServeEveryMethod fails when the contract
// gains a method this table lacks, or loses one it names.
var surfaces = map[string]surface{
	// AccessService.
	"AccessService.CreateKey":     {Command: "key create", Screen: "keys/new"},
	"AccessService.GetKey":        {Command: "key show", Screen: "keys/key"},
	"AccessService.ListKeys":      {Command: "key list", Screen: "keys"},
	"AccessService.RevokeKey":     {Command: "key revoke", Screen: "keys/key/revoke", MCPTool: "manage_keys"},
	"AccessService.SetGrant":      {Command: "grant set", Screen: "tenant/grants/set", MCPTool: "manage_grants"},
	"AccessService.ListGrants":    {Command: "grant list", Screen: "tenant/grants"},
	"AccessService.UnsetGrant":    {Command: "grant unset", Screen: "tenant/grants/unset", MCPTool: "manage_grants"},
	"AccessService.WhoAmI":        {Command: "whoami", Screen: "home"},
	"AccessService.RotateKey":     {Command: "key rotate", Screen: "keys/key/renew"},
	"AccessService.ExtendKey":     {Command: "key extend", Screen: "keys/key/extend", MCPTool: "manage_keys"},
	"AccessService.SetKeyRules":   {Command: "key set", Screen: "keys/key/rules", MCPTool: "manage_keys"},
	"AccessService.ReinstateKeys": {Command: "key reinstate", Screen: "keys/key/reinstate"},
	// A person with no key has no program to open: they ask from the command
	// line, which writes the key file the program then uses.
	"AccessService.RequestKey":       {Command: "key request", Reason: "the program needs a key to open, so a person who holds none asks from the command line, which writes the key file the program then uses"},
	"AccessService.KeyRequestStatus": {Command: "key request status", Reason: "follows the pending key file of this computer, which no program can open until the request is approved"},
	"AccessService.ListKeyRequests":  {Command: "key requests", Screen: "keys/requests"},
	// Approving and refusing are a person's decisions: no tool of "nopacs mcp".
	"AccessService.ApproveKeyRequest": {Command: "key approve", Screen: "keys/requests"},
	"AccessService.RefuseKeyRequest":  {Command: "key refuse", Screen: "keys/requests"},
	// Lifting a block is a person's decision too: no tool of "nopacs mcp".
	"AccessService.ListBlocks": {Command: "key blocks", Screen: "keys/blocks", MCPTool: "read_access"},
	"AccessService.LiftBlock":  {Command: "key unblock", Screen: "keys/blocks"},
	// AuditService.
	"AuditService.ListAuditEntries": {Command: "audit list", Screen: "audit"},
	// AuditSealService.
	"AuditSealService.VerifyAudit":          {Command: "audit verify", Screen: "audit/seal", MCPTool: "verify_audit"},
	"AuditSealService.ListAuditCheckpoints": {Command: "audit checkpoints", Screen: "audit/checkpoints"},
	"AuditSealService.ExportAudit":          {Command: "audit export", Screen: "audit/export"},
	"AuditSealService.GetAuditPublicKey":    {Command: "audit public-key", Screen: "audit/keys"},
	// BackupService.
	"BackupService.CreateBackup":       {Command: "backup create", Screen: "backup"},
	"BackupService.ExportTenant":       {Command: "tenant export", Screen: "tenant/export", Reason: "the program explains the hand-off and shows the command but does not run it: the transfer key is answered once and kept by nobody, and the command writes it to a file of its own that travels apart from the export"},
	"BackupService.ListBackupRuns":     {Command: "backup runs", Screen: "backup/runs"},
	"BackupService.GetBackupBucket":    {Command: "backup bucket show", Screen: "backup/bucket"},
	"BackupService.SetBackupBucket":    {Command: "backup bucket set", Screen: "backup/bucket/set"},
	"BackupService.DeleteBackupBucket": {Command: "backup bucket delete", Screen: "backup/bucket/remove"},
	"BackupService.RunBackup":          {Command: "backup run", Screen: "backup/run"},
	// CatalogService.
	"CatalogService.ListPatients":     {Command: "catalog patients", Screen: "tenant/catalog", MCPTool: "list_patients"},
	"CatalogService.GetPatient":       {Command: "patient show", Screen: "tenant/hold/place"},
	"CatalogService.ListStudies":      {Command: "catalog studies", Screen: "tenant/patient", MCPTool: "list_studies"},
	"CatalogService.GetStudy":         {Command: "study show", Screen: "tenant/hold/place"},
	"CatalogService.ListSeries":       {Command: "catalog series", Screen: "tenant/study", MCPTool: "list_series"},
	"CatalogService.GetSeries":        {Command: "series show", Screen: "tenant/series"},
	"CatalogService.BatchGetPatients": {Command: "patient show --ids", MCPTool: "show_record", Reason: "the program reaches a patient through its lists; a read of many by id is for the ids a platform or a script kept"},
	"CatalogService.BatchGetStudies":  {Command: "study show --ids", MCPTool: "show_record", Reason: "the program reaches a study through its lists; a read of many by id is for the ids a platform or a script kept"},
	// CorrectionService.
	"CorrectionService.Delete":                 {Command: "correction delete", Screen: "tenant/correction/delete", MCPTool: "manage_corrections"},
	"CorrectionService.DeleteBatch":            {Command: "correction delete-batch", Screen: "tenant/batch"},
	"CorrectionService.ListDeleteBatchTargets": {Command: "correction batch-targets", Screen: "tenant/job/targets"},
	"CorrectionService.Relabel":                {Command: "correction relabel", Screen: "tenant/correction/relabel", MCPTool: "manage_corrections"},
	"CorrectionService.Replace":                {Command: "correction replace", Screen: "tenant/correction/replace", MCPTool: "manage_corrections"},
	"CorrectionService.Edit":                   {Command: "correction edit", Screen: "tenant/edit"},
	"CorrectionService.Move":                   {Command: "correction move", Screen: "tenant/move"},
	"CorrectionService.Merge":                  {Command: "correction merge", Screen: "tenant/move"},
	"CorrectionService.ListCorrections":        {Command: "correction list", Screen: "tenant/corrections"},
	"CorrectionService.GetCorrection":          {Command: "correction show", Screen: "tenant/correction"},
	"CorrectionService.UndoCorrection":         {Command: "correction undo", Screen: "tenant/correction/undo", MCPTool: "manage_corrections"},
	"CorrectionService.PurgeCorrection":        {Command: "correction purge", Screen: "tenant/correction/purge", MCPTool: "manage_corrections"},
	"CorrectionService.AllowArrivals":          {Command: "correction allow", Screen: "tenant/correction/allow"},
	// RejectionService.
	"RejectionService.ListRejections":     {Command: "rejection list", Screen: "tenant/rejections", MCPTool: "read_held"},
	"RejectionService.GetRejection":       {Command: "rejection show", Screen: "tenant/rejection", MCPTool: "read_held"},
	"RejectionService.UndoRejection":      {Command: "rejection undo", Screen: "tenant/rejection/undo"},
	"CorrectionService.ListScrubFindings": {Command: "job findings", Screen: "tenant/findings"},
	"CorrectionService.ResolveInstances":  {Command: "dataset check", Screen: "tenant/bag"},
	// DataService.
	"DataService.ReadFiles": {Command: "dataset download", Screen: "tenant/download", MCPTool: "download_data"},
	"DataService.MakeLinks": {Command: "series link", Screen: "tenant/series/links"},
	// DownloadService.
	"DownloadService.CreatePackage": {Command: "dataset package create", Screen: "tenant/package/new", MCPTool: "manage_packages"},
	"DownloadService.PlanPackage":   {Command: "dataset package create", Screen: "tenant/package/new", MCPTool: "manage_packages"},
	"DownloadService.GetPackage":    {Command: "dataset package show", Screen: "tenant/package", MCPTool: "manage_packages"},
	"DownloadService.ListPackages":  {Command: "dataset package list", Screen: "tenant/packages", MCPTool: "manage_packages"},
	"DownloadService.RevokePackage": {Command: "dataset package revoke", Screen: "tenant/package/revoke", MCPTool: "manage_packages"},
	// DeidService.
	"DeidService.Code":                 {Command: "deid code", Screen: "tenant/deid/code"},
	"DeidService.ImportLookupCodes":    {Command: "profile lookup import", Screen: "tenant/lookup/add"},
	"DeidService.ListLookupTables":     {Command: "profile lookup list", Screen: "tenant/lookup"},
	"DeidService.GetCoverage":          {Command: "deid coverage", Screen: "tenant/coverage"},
	"DeidService.RefreshCoverage":      {Command: "deid coverage --refresh", Screen: "tenant/coverage/refresh"},
	"DeidService.CreatePixelTemplates": {Command: "deid template create", Screen: "tenant/templates/add"},
	"DeidService.UpdatePixelTemplate":  {Command: "deid template update", Screen: "tenant/template/change"},
	"DeidService.DeletePixelTemplate":  {Command: "deid template delete", Screen: "tenant/template/remove"},
	"DeidService.ListPixelTemplates":   {Command: "deid template list", Screen: "tenant/templates"},
	// JobService.
	"JobService.CreateJob":       {Command: "job create", Screen: "tenant/receiver/import"},
	"JobService.GetJob":          {Command: "job show", Screen: "tenant/job", MCPTool: "get_job"},
	"JobService.ListJobs":        {Command: "job list", Screen: "tenant/jobs", MCPTool: "list_jobs"},
	"JobService.CancelJob":       {Command: "job cancel", Screen: "tenant/job/cancel", MCPTool: "manage_jobs"},
	"JobService.PauseJob":        {Command: "job pause", Screen: "tenant/job", MCPTool: "manage_jobs"},
	"JobService.ResumeJob":       {Command: "job resume", Screen: "tenant/job", MCPTool: "manage_jobs"},
	"JobService.RetryJob":        {Command: "job retry", Screen: "tenant/job/retry", MCPTool: "manage_jobs"},
	"JobService.ListJobFailures": {Command: "job failures", Screen: "tenant/job/failures"},
	"JobService.ListImportFiles": {Command: "job files", Screen: "tenant/job/files"},
	"JobService.ListImportUnits": {Command: "job units", Screen: "tenant/job/units"},
	"JobService.GetJobReport":    {Command: "job report", Screen: "tenant/job/report", MCPTool: "job_report"},
	// MetadataService.
	"MetadataService.GetSeriesMetadata":   {Command: "series show --metadata", Screen: "tenant/series/instances", MCPTool: "series_metadata"},
	"MetadataService.GetInstanceMetadata": {Command: "series show --instance", Screen: "tenant/series/header"},
	// MonitorService.
	"MonitorService.GetStatus": {Command: "tenant status", Screen: "tenant/status"},
	"MonitorService.Watch":     {Command: "tenant watch", Screen: "tenant/status"},
	// NodeService.
	"NodeService.CreateNode": {Command: "node create", Screen: "tenant/node/new"},
	"NodeService.GetNode":    {Command: "node show", Screen: "tenant/node"},
	"NodeService.ListNodes":  {Command: "node list", Screen: "tenant/nodes"},
	"NodeService.UpdateNode": {Command: "node update", Screen: "tenant/node/change"},
	"NodeService.DeleteNode": {Command: "node delete", Screen: "tenant/node/remove"},
	"NodeService.EchoNode":   {Command: "node echo", Screen: "tenant/node/echo", MCPTool: "manage_peers"},
	"NodeService.Query":      {Command: "node query", Screen: "tenant/node/query"},
	"NodeService.Retrieve":   {Command: "node retrieve", Screen: "tenant/node/retrieve"},
	// ProfileService.
	"ProfileService.CreateProfileVersion": {Command: "profile create", Screen: "tenant/profile/new", MCPTool: "manage_profiles"},
	"ProfileService.GetProfileVersion":    {Command: "profile show", Screen: "tenant/profile/version"},
	"ProfileService.ListProfiles":         {Command: "profile list", Screen: "tenant/profiles"},
	"ProfileService.ListProfileVersions":  {Command: "profile versions", Screen: "tenant/profile"},
	"ProfileService.ValidateProfile":      {Command: "profile validate", Screen: "tenant/profile/new", MCPTool: "manage_profiles"},
	"ProfileService.ListProfileBases":     {Command: "profile bases", Screen: "tenant/profile/version"},
	"ProfileService.TryProfile":           {Command: "profile try", Screen: "tenant/templates/add"},
	"ProfileService.ExplainProfile":       {Command: "profile explain", Screen: "tenant/profile/explain"},
	"ProfileService.DiffProfileVersions":  {Command: "profile diff", Screen: "tenant/profile/diff", MCPTool: "manage_profiles"},
	"ProfileService.DescribeProfile":      {Command: "profile describe", Screen: "tenant/profile/version", MCPTool: "manage_profiles"},
	// QuarantineService.
	"QuarantineService.ListQuarantinedFiles":   {Command: "quarantine list", Screen: "tenant/quarantine"},
	"QuarantineService.GetQuarantinedFile":     {Command: "quarantine show", Screen: "tenant/held/header"},
	"QuarantineService.ReleaseQuarantinedFile": {Command: "quarantine release", Screen: "tenant/held/release", MCPTool: "manage_quarantine"},
	"QuarantineService.RejectQuarantinedFile":  {Command: "quarantine reject", Screen: "tenant/held/reject", MCPTool: "manage_quarantine"},
	"QuarantineService.DecideQuarantinedFiles": {Command: "quarantine release --all", Screen: "tenant/template/held", MCPTool: "manage_quarantine"},
	// ReceiverService.
	"ReceiverService.CreateReceiver":     {Command: "receiver create", Screen: "tenant/receiver/add", MCPTool: "manage_receivers"},
	"ReceiverService.GetReceiver":        {Command: "receiver show", Screen: "tenant/receiver"},
	"ReceiverService.ListReceivers":      {Command: "receiver list", Screen: "tenant/receivers"},
	"ReceiverService.UpdateReceiver":     {Command: "receiver update", Screen: "tenant/receiver/change", MCPTool: "manage_receivers"},
	"ReceiverService.DeleteReceiver":     {Command: "receiver delete", Screen: "tenant/receiver/remove", MCPTool: "manage_receivers"},
	"ReceiverService.TryReceiverProfile": {Command: "receiver try-profile", Screen: "tenant/receiver/try"},
	"ReceiverService.TestNaming":         {Command: "receiver naming test", Screen: "tenant/receiver/naming"},
	"ReceiverService.ListNamingPresets":  {Command: "receiver naming presets", Screen: "tenant/receiver/naming"},
	// ReceptionService.
	"ReceptionService.ListReceptions":   {Command: "reception list", Screen: "tenant/receptions"},
	"ReceptionService.GetReception":     {Command: "reception show", Screen: "tenant/reception"},
	"ReceptionService.GetStudyIngest":   {Command: "study ingest", Screen: "tenant/ingest", MCPTool: "study_completion"},
	"ReceptionService.RetryReception":   {Command: "reception retry", Screen: "tenant/reception/retry", MCPTool: "manage_quarantine"},
	"ReceptionService.DiscardReception": {Command: "reception discard", Screen: "tenant/reception/discard", MCPTool: "manage_quarantine"},
	// ReplicaService.
	"ReplicaService.ListReplicas":    {Command: "replica list", Screen: "tenant/replicas"},
	"ReplicaService.AttachReplica":   {Command: "replica attach", Screen: "tenant/replica/attach"},
	"ReplicaService.DetachReplica":   {Command: "replica detach", Screen: "tenant/replica/detach", MCPTool: "manage_storages"},
	"ReplicaService.BackfillReplica": {Command: "replica backfill", Screen: "tenant/replica/backfill"},
	"ReplicaService.Repair":          {Command: "replica repair", Screen: "tenant/replica/repair", MCPTool: "manage_storages"},
	"ReplicaService.Recall":          {Command: "replica recall", Screen: "tenant/replica/recall", MCPTool: "manage_storages"},
	"ReplicaService.SwitchStorage":   {Command: "replica switch", Screen: "tenant/replica/switch", MCPTool: "manage_storages"},
	"ReplicaService.VerifySample":    {Command: "replica verify", Screen: "tenant/replica/verify", MCPTool: "manage_storages"},
	// RetentionService.
	"RetentionService.CreateRetentionRule": {Command: "retention rule create", Screen: "tenant/retention/add", MCPTool: "manage_retention"},
	"RetentionService.GetRetentionRule":    {Command: "retention rule show", Screen: "tenant/retention/rule"},
	"RetentionService.ListRetentionRules":  {Command: "retention rule list", Screen: "tenant/retention/rules"},
	"RetentionService.UpdateRetentionRule": {Command: "retention rule update", Screen: "tenant/retention/change", MCPTool: "manage_retention"},
	"RetentionService.DeleteRetentionRule": {Command: "retention rule delete", Screen: "tenant/retention/remove", MCPTool: "manage_retention"},
	"RetentionService.ListDueStudies":      {Command: "retention due", Screen: "tenant/retention/due"},
	"RetentionService.Dispose":             {Command: "retention dispose", Screen: "tenant/retention/dispose"},
	"RetentionService.ConfirmClock":        {Command: "retention clock --confirm", Screen: "clocks", MCPTool: "manage_retention"},
	"RetentionService.PlaceHold":           {Command: "hold place", Screen: "tenant/hold/place", MCPTool: "manage_retention"},
	"RetentionService.ReleaseHold":         {Command: "hold release", Screen: "tenant/hold/release", MCPTool: "manage_retention"},
	"RetentionService.GetHold":             {Command: "hold show", Screen: "tenant/hold"},
	"RetentionService.ListHolds":           {Command: "hold list", Screen: "tenant/holds"},
	// RouteService.
	"RouteService.CreateRuleSet":   {Command: "route create", Screen: "tenant/receiver/route/new", MCPTool: "manage_routes"},
	"RouteService.GetRuleSet":      {Command: "route get", Screen: "tenant/receiver/routes"},
	"RouteService.ListRuleSets":    {Command: "route list", Screen: "tenant/receiver/versions"},
	"RouteService.ActivateRuleSet": {Command: "route activate", Screen: "tenant/receiver/route/activate"},
	"RouteService.ExplainRoute":    {Command: "route explain", Screen: "tenant/receiver/route/explain", MCPTool: "manage_routes"},
	"RouteService.DryRunRoutes":    {Command: "route dry-run", Screen: "tenant/receiver/route/dryrun", MCPTool: "manage_routes"},
	"RouteService.GetRouteHits":    {Command: "route hits", Screen: "tenant/receiver/route/hits"},
	// SearchService.
	"SearchService.Search":                {Command: "search", Screen: "tenant/search", MCPTool: "search"},
	"SearchService.ListSearchAttributes":  {Command: "search attributes", Screen: "tenant/search", MCPTool: "search_attributes"},
	"SearchService.BackfillAttribute":     {Command: "search backfill", Screen: "tenant/search/backfill", MCPTool: "manage_jobs"},
	"SearchService.AddSearchAttribute":    {Command: "search attribute add", Screen: "tenant/search/attribute/add", Reason: "the server refuses it to every masked key, the only keys the assistant's server runs with: an added attribute widens what original values a search reaches, which is a person's decision"},
	"SearchService.RemoveSearchAttribute": {Command: "search attribute remove", Screen: "tenant/search/attribute/remove", Reason: "the server refuses it to every masked key, the only keys the assistant's server runs with: removing an added attribute changes what the tenant exposes to search, which is a person's decision"},
	"SearchService.SaveSearch":            {Command: "search save", Screen: "tenant/search/save", MCPTool: "saved_searches"},
	"SearchService.GetSavedSearch":        {Command: "search saved", Screen: "tenant/search/save", MCPTool: "saved_searches"},
	"SearchService.ListSavedSearches":     {Command: "search saved", Screen: "tenant/search/saved", MCPTool: "saved_searches"},
	"SearchService.DeleteSavedSearch":     {Command: "search unsave", Screen: "tenant/search/unsave", MCPTool: "saved_searches"},
	// TopicService.
	"TopicService.AddTopics":            {Command: "topic add", Screen: "tenant/topic/add", MCPTool: "add_topics"},
	"TopicService.RemoveTopics":         {Command: "topic remove", Screen: "tenant/topic/remove", MCPTool: "remove_topics"},
	"TopicService.GetTopics":            {Command: "topic show", Screen: "tenant/topic", MCPTool: "read_topics"},
	"TopicService.ListTopicNames":       {Command: "topic list", Screen: "tenant/topics", MCPTool: "read_topics"},
	"TopicService.ChangeTopicsBySearch": {Command: "topic change", Screen: "tenant/search/topics", MCPTool: "change_topics_by_search"},
	// SenderService.
	"SenderService.CreateSender": {Command: "sender create", Screen: "tenant/sender/add"},
	"SenderService.GetSender":    {Command: "sender show", Screen: "tenant/sender"},
	"SenderService.ListSenders":  {Command: "sender list", Screen: "tenant/senders"},
	"SenderService.UpdateSender": {Command: "sender update", Screen: "tenant/sender/change"},
	"SenderService.DeleteSender": {Command: "sender delete", Screen: "tenant/sender/remove", MCPTool: "manage_peers"},
	"SenderService.TestSender":   {Command: "sender test", Screen: "tenant/sender/test", MCPTool: "manage_peers"},
	// SettingsService.
	"SettingsService.GetSetting":             {Command: "setting get", Screen: "settings/list", MCPTool: "manage_settings"},
	"SettingsService.SetSetting":             {Command: "setting set", Screen: "settings", MCPTool: "manage_settings"},
	"SettingsService.UnsetSetting":           {Command: "setting unset", Screen: "settings", MCPTool: "manage_settings"},
	"SettingsService.ListSettings":           {Command: "setting list", Screen: "settings", MCPTool: "manage_settings"},
	"SettingsService.ListSettingDefinitions": {Command: "setting list --definitions", Screen: "settings", MCPTool: "manage_settings"},
	// DatasetService.
	"DatasetService.CreateDataset":      {Command: "dataset snapshot create", Screen: "tenant/dataset/new", MCPTool: "manage_datasets"},
	"DatasetService.GetDataset":         {Command: "dataset snapshot show", Screen: "tenant/dataset", MCPTool: "manage_datasets"},
	"DatasetService.ListDatasets":       {Command: "dataset snapshot list", Screen: "tenant/datasets", MCPTool: "manage_datasets"},
	"DatasetService.ListDatasetMembers": {Command: "dataset snapshot members", Screen: "tenant/dataset/members", MCPTool: "manage_datasets", Reason: "the screen asks ResolveDataset, which answers the same instances with what became of each"},
	"DatasetService.ResolveDataset":     {Command: "dataset snapshot resolve", Screen: "tenant/dataset/members", MCPTool: "manage_datasets"},
	"DatasetService.DeleteDataset":      {Command: "dataset snapshot delete", Screen: "tenant/dataset/delete", MCPTool: "manage_datasets"},
	// StudyLinkService.
	"StudyLinkService.CreateStudyLink": {Command: "study link create", Screen: "tenant/study-link/new", MCPTool: "manage_study_links"},
	"StudyLinkService.GetStudyLink":    {Command: "study link show", Screen: "tenant/study-link", MCPTool: "manage_study_links"},
	"StudyLinkService.ListStudyLinks":  {Command: "study link list", Screen: "tenant/study-links", MCPTool: "manage_study_links"},
	"StudyLinkService.RevokeStudyLink": {Command: "study link revoke", Screen: "tenant/study-link/revoke", MCPTool: "manage_study_links"},
	// StorageService.
	"StorageService.CreateStorage": {Command: "storage create", Screen: "tenant/storage/add"},
	"StorageService.GetStorage":    {Command: "storage show", Screen: "tenant/storage"},
	"StorageService.ListStorages":  {Command: "storage list", Screen: "tenant/storages"},
	"StorageService.UpdateStorage": {Command: "storage update", Screen: "tenant/storage/change"},
	"StorageService.DeleteStorage": {Command: "storage delete", Screen: "tenant/storage/remove", MCPTool: "manage_storages"},
	"StorageService.TestStorage":   {Command: "storage test", Screen: "tenant/storage/test", MCPTool: "manage_storages"},
	// TenantService.
	"TenantService.CreateTenant":  {Command: "tenant create", Screen: "tenants/new", MCPTool: "manage_tenants"},
	"TenantService.GetTenant":     {Command: "tenant show", Screen: "tenant"},
	"TenantService.ListTenants":   {Command: "tenant list", Screen: "tenants", MCPTool: "list_tenants"},
	"TenantService.DeleteTenant":  {Command: "tenant delete", Screen: "tenant/remove"},
	"TenantService.ReclaimTenant": {Command: "tenant reclaim", Screen: "tenant/reclaim"},
	"TenantService.RestoreTenant": {Command: "tenant restore", Reason: "it needs the removed tenant's database address, a secret that is never typed into a screen: run the command"},
	// TransferService.
	"TransferService.CreateTransfer": {Command: "transfer create", Screen: "tenant/transfer/new"},
	"TransferService.GetTransfer":    {Command: "transfer show", Screen: "tenant/transfer"},
	"TransferService.ListTransfers":  {Command: "transfer list", Screen: "tenant/transfers"},
	// Provenance is read by an instance's UID in the target, which no
	// screen of the program asks for: an instance is reached through its
	// series there, and the program's header of an instance shows what its
	// file holds, not where a transfer brought it from.
	"TransferService.GetTransferProvenance": {Command: "transfer provenance", MCPTool: "read_endpoints",
		Reason: "the program reaches an instance through its series and shows what its file holds; a lookup by SOP Instance UID of where a transfer brought it from has no screen"},
	// WebhookService.
	"WebhookService.CreateWebhook":         {Command: "webhook create", Screen: "tenant/webhook/add"},
	"WebhookService.GetWebhook":            {Command: "webhook show", Screen: "tenant/webhook"},
	"WebhookService.ListWebhooks":          {Command: "webhook list", Screen: "tenant/webhooks"},
	"WebhookService.UpdateWebhook":         {Command: "webhook update", Screen: "tenant/webhook/change"},
	"WebhookService.DeleteWebhook":         {Command: "webhook delete", Screen: "tenant/webhook/remove"},
	"WebhookService.RotateWebhookSecret":   {Command: "webhook rotate", Screen: "tenant/webhook/rotate"},
	"WebhookService.PauseWebhook":          {Command: "webhook pause", Screen: "webhooks"},
	"WebhookService.ResumeWebhook":         {Command: "webhook resume", Screen: "tenant/webhook/resume"},
	"WebhookService.SkipWebhookEvent":      {Command: "webhook skip", Screen: "tenant/webhook/skip"},
	"WebhookService.TestWebhook":           {Command: "webhook test", Screen: "tenant/webhook/test"},
	"WebhookService.ListWebhookDeliveries": {Command: "webhook deliveries", Screen: "tenant/webhook/deliveries"},
	// PreparedService.
	"PreparedService.CreatePreparedPatient": {Command: "prepared patient create", Screen: "tenant/prepared/patient/add", MCPTool: "manage_prepared"},
	"PreparedService.CreatePreparedStudy":   {Command: "prepared study create", Screen: "tenant/prepared/add", MCPTool: "manage_prepared"},
	"PreparedService.GetPreparedPatient":    {Command: "prepared patient show", Screen: "tenant/prepared/patient", MCPTool: "manage_prepared"},
	"PreparedService.GetPreparedStudy":      {Command: "prepared study show", Screen: "tenant/prepared/study", MCPTool: "manage_prepared"},
	"PreparedService.ListPreparedPatients":  {Command: "prepared patient list", Screen: "tenant/prepared/patients", MCPTool: "manage_prepared"},
	"PreparedService.ListPreparedStudies":   {Command: "prepared study list", Screen: "tenant/prepared", MCPTool: "manage_prepared"},
	"PreparedService.UpdatePreparedPatient": {Command: "prepared patient update", Screen: "tenant/prepared/patient/change", MCPTool: "manage_prepared"},
	"PreparedService.UpdatePreparedStudy":   {Command: "prepared study update", Screen: "tenant/prepared/change", MCPTool: "manage_prepared"},
	"PreparedService.RemovePreparedPatient": {Command: "prepared patient remove", Screen: "tenant/prepared/patient/remove", MCPTool: "manage_prepared"},
	"PreparedService.RemovePreparedStudy":   {Command: "prepared study remove", Screen: "tenant/prepared/remove", MCPTool: "manage_prepared"},
	// WorklistService.
	"WorklistService.CreateStep": {Command: "worklist create", Screen: "tenant/worklist/add"},
	"WorklistService.UpdateStep": {Command: "worklist update", Screen: "tenant/worklist/add"},
	"WorklistService.CancelStep": {Command: "worklist cancel", Screen: "tenant/worklist/cancel"},
	"WorklistService.GetStep":    {Command: "worklist show", Screen: "tenant/worklist/step"},
	"WorklistService.ListSteps":  {Command: "worklist list", Screen: "tenant/worklist"},
}

// TestSurfacesServeEveryMethod guards that no method of the API is left
// without a way to reach it unseen: every method of every service the
// contract registers has an entry and no entry names a method the contract
// lacks; each entry names a command or says why it has none; a command named
// is one of the tree, with the flag named, and the command line's code calls
// the method; a tool named is one "nopacs mcp" lists, and the tool its
// command runs under; a screen named is not blank; and a method with no tool
// has a reason, its own or the one its command has in the assistant's table.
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
	screens := map[string]tui.Place{}
	for _, p := range tui.Places() {
		screens[p.ID] = p
	}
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
			// A command that names a flag may be served by another tool for
			// that flag (series show reads a series' row, and with --metadata
			// its header, which series_metadata answers).
			path, _, hasFlag := strings.Cut(s.Command, " --")
			if c, ok := mcpCommands[path]; ok && c.tool != "" && c.tool != s.MCPTool && !hasFlag {
				t.Errorf("%s: names the tool %q, but %q runs under %q", m, s.MCPTool, path, c.tool)
			}
		}
		// A command an assistant runs through a tool is served by that tool
		// when the entry names none, so the assistant's own table is the one
		// place that says which.
		path, _, _ := strings.Cut(s.Command, " --")
		if s.Screen != "" && strings.TrimSpace(s.Screen) != s.Screen {
			t.Errorf("%s: the screen %q has spaces around it", m, s.Screen)
		}
		if s.Screen != "" {
			p, ok := screens[s.Screen]
			switch {
			case !ok:
				t.Errorf("%s: the screen %q is not a place of the interactive program", m, s.Screen)
			case !slices.Contains(p.Methods, m) && s.Reason == "":
				t.Errorf("%s: the screen %q does not call it, and no reason says what it does instead", m, s.Screen)
			}
		}
		if surfacesNeedScreen && s.Screen == "" && s.Reason == "" {
			t.Errorf("%s: no screen serves it and no reason says why", m)
		}
		// With no tool, the assistant's own table says why none runs the
		// command, so the reason is stated once, there.
		if surfacesNeedMCPTool && s.MCPTool == "" && s.Reason == "" {
			if c, ok := mcpCommands[path]; !ok || (c.tool == "") == (c.why == "") {
				t.Errorf("%s: no tool serves it and no reason says why (the table's, or the why of %q in mcpCommands)", m, path)
			}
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
