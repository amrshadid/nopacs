// SPDX-License-Identifier: Apache-2.0

package tui

// The topics of the help pages, one per feature. A list is made with the topic
// of its page (newList takes it), and every other screen type names its own or
// inherits the nearest one below it in the stack. A topic without a page, or a
// page with a part missing, fails a test, so a screen cannot ship without
// help.
const (
	topicProgram       topic = "program"
	topicHome          topic = "home"
	topicTenants       topic = "tenants"
	topicTenant        topic = "tenant"
	topicStatus        topic = "status"
	topicCatalog       topic = "catalog"
	topicBatch         topic = "batch"
	topicCoverage      topic = "coverage"
	topicTemplates     topic = "templates"
	topicLookup        topic = "lookup"
	topicAudit         topic = "audit"
	topicFindings      topic = "findings"
	topicProfiles      topic = "profiles"
	topicRoutes        topic = "routes"
	topicRuleSets      topic = "rulesets"
	topicContexts      topic = "contexts"
	topicCorrections   topic = "corrections"
	topicGrants        topic = "grants"
	topicKeys          topic = "keys"
	topicReplicas      topic = "replicas"
	topicRecall        topic = "recall"
	topicSearch        topic = "search"
	topicSearchAttrs   topic = "searchattrs"
	topicSavedSearches topic = "savedsearches"
	topicTopics        topic = "topics"
	topicRetention     topic = "retention"
	topicClocks        topic = "clocks"
	topicHolds         topic = "holds"
	topicSettings      topic = "settings"
	topicTenantSetting topic = "tenantsettings"
	topicTransfers     topic = "transfers"
	topicSenders       topic = "senders"
	topicJobs          topic = "jobs"
	topicStorages      topic = "storages"
	topicReceivers     topic = "receivers"
	topicReceptions    topic = "receptions"
	topicQuarantine    topic = "quarantine"
	topicNodes         topic = "nodes"
	topicQuery         topic = "query"
	topicRetrieve      topic = "retrieve"
	topicDownload      topic = "download"
	topicUpload        topic = "upload"
	topicSwitch        topic = "switch"
	topicBackup        topic = "backup"
)
