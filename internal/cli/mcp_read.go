// SPDX-License-Identifier: Apache-2.0

package cli

// The read tools that run the command line's read commands, one tool for a
// kind of thing and a view that picks the command, never one tool for each of
// about sixty commands: an assistant chooses well among a few tools and badly
// among a hundred. Each carries the read-only hint, so a host may run it
// without asking, and each answers what its command answers with --json, as
// the "answer" of its reply.
const (
	toolShowRecord    = "show_record"
	toolJobDetails    = "job_details"
	toolReadStorage   = "read_storage"
	toolReadEndpoints = "read_endpoints"
	toolReadProfiles  = "read_profiles"
	toolReadRoutes    = "read_routes"
	toolReadAccess    = "read_access"
	toolReadAudit     = "read_audit"
	toolReadRetention = "read_retention"
	toolReadHeld      = "read_held"
	toolReadTenant    = "read_tenant"
	toolContexts      = "contexts"
	// toolKeyRequestStatus asks where a key request made on this computer
	// stands.
	toolKeyRequestStatus = "key_request_status"
)

// mcpReadIntro is how every read tool's description says to give its
// arguments: the same words, so an assistant reads them once.
const mcpReadIntro = " Give the view, then args in the order of its usage (the tenant first) and flags by name without dashes; a list answers at most 100 items unless flags.limit says fewer or flags.all is true (the answer is cut at 1 MiB either way). It changes nothing."

// mcpReadTools are the read tools, in the order listed. Every command each
// runs is a view of it (mcpCommands holds the table).
var mcpReadTools = []mcpChangeTool{
	{toolShowRecord, "Show one patient, study or series",
		"Read one row of the catalog by its labels or id: a patient, a study or a series, with its counts, sizes and state, as the command line shows it. list_patients, list_studies and list_series list many; this reads one." + mcpReadIntro,
		nil, false, true},
	{toolJobDetails, "A job's details",
		"Read the detail of one job beyond its state and report: the instances that failed, the files listed for a reason, its units of work, one finding of a scrub or all of a tenant's. get_job reads the job's state first." + mcpReadIntro,
		nil, false, true},
	{toolReadStorage, "Storages and replicas",
		"Read a tenant's storages (where the archive's bytes are kept), one storage, their fill and health, and the replicas that copy a primary." + mcpReadIntro,
		nil, false, true},
	{toolReadEndpoints, "Receivers, senders, nodes, webhooks, transfers and worklist",
		"Read where files arrive and go: a tenant's receivers and the naming presets they use, senders, nodes, webhooks and their deliveries, transfers between tenants and where a transferred instance came from, and the worklist's steps. What the server does not answer a masked key (a webhook's address, a step's values) it refuses with its reason." + mcpReadIntro,
		nil, false, true},
	{toolReadProfiles, "De-identification profiles",
		"Read a tenant's de-identification: its profiles and their versions, one version with its document, the bases a profile builds on, the lookup of codes, the pixel templates and the coverage report. A masked key is never answered a profile's text lists." + mcpReadIntro,
		nil, false, true},
	{toolReadRoutes, "Routing rule sets",
		"Read a receiver's routing: its rule sets and versions, one version as stored, how often each rule matched, and a version exported as a document." + mcpReadIntro,
		nil, false, true},
	{toolReadAccess, "Keys, grants and who this key is",
		"Read who may do what: the keys, one key, the grants of a key or a tenant, and who this key is with its grants. A key's secret is never answered." + mcpReadIntro,
		nil, false, true},
	{toolReadAudit, "The audit log",
		"Read the audit log: its entries (filtered by key, outcome, time, object or request), its checkpoints and the public key that verifies its seals. verify_audit checks the chain." + mcpReadIntro,
		nil, false, true},
	{toolReadRetention, "Retention and holds",
		"Read retention: a tenant's rules and one rule, the studies that come due, and the holds on patients and studies." + mcpReadIntro,
		nil, false, true},
	{toolReadHeld, "Held and failed data",
		"Read what the archive holds back or corrected: quarantined files and one file, receptions and one reception, corrections and one correction and a batch's targets, and rejection notes. The server answers a masked key that no rejection exists." + mcpReadIntro,
		nil, false, true},
	{toolReadTenant, "A tenant, and the server",
		"Read a tenant (show, status with its counts and health) and the server (health, version)." + mcpReadIntro,
		nil, false, true},
}

// mcpLocalTools are the tools that work on this computer's own files, never
// on the archive's: the saved contexts and a key request waiting for an
// administrator. They answer no path of this computer and no key.
var mcpLocalTools = []mcpChangeTool{
	{toolContexts, "Saved contexts of this computer",
		"List the contexts (named servers with their keys) saved on this computer, show one, check which of them are up, and make one the current context of the person's own commands. A context's key file, authorities and certificates are never answered, only the server's address and the tenant. Switching the current context changes what the person's own commands use from now on; it does not change the key this server runs under, which is fixed when it starts. Adding or removing a context is left to the person.",
		nil, false, true},
	{toolKeyRequestStatus, "Where a key request stands",
		"Ask where a key request made on this computer stands: pending (with the code the person tells an administrator, and when it expires), approved (who the key is and what it may do) or refused or expired (with the reason). When an administrator has decided, the command also finishes the request on this computer as it does for a person: the context is made ready, or removed when refused or expired. It never answers a key or the path of a key file.",
		nil, false, true},
}
