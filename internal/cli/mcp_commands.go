// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"slices"
	"strings"
)

// mcpWhy is why a command of the command line has no tool in "nopacs mcp".
type mcpWhy string

// The reasons a command has no tool. Each is a fact of the command, so a
// reader of the table sees that leaving it out is a rule, not an omission.
//
// Reading is never a reason: every command that only reads has the tool that
// serves it, so an assistant can pick it by name. The closed list below is
// what TestMCPCoversEveryCommand holds the table to.
const (
	// whyStream: it follows a feed until the person stops it, which a call
	// that answers once cannot do; the entry's note names the tool that
	// answers the same state once.
	whyStream mcpWhy = "follows a stream"
	// whyDestination: it chooses where archived data or events go (a
	// storage, a sender, a node, a webhook, a send, a replica, a transfer,
	// a move), which the server refuses to every masked key: where data goes
	// is a person's decision, since an outside model reads what it is
	// answered.
	whyDestination mcpWhy = "chooses a destination"
	// whyValues: it answers or writes values that are not de-identified (a
	// code, a held header, a query's matches, an order's values), which the
	// server refuses to a masked key.
	whyValues mcpWhy = "answers or writes values"
	// whySecret: it answers a secret shown once (a new key), which would end
	// up in the assistant's conversation.
	whySecret mcpWhy = "answers a secret"
	// whyBulk: it deletes or decides in bulk, which the server refuses to a
	// masked key: how much goes at once is a person's choice.
	whyBulk mcpWhy = "acts in bulk"
	// whyMasked: the server refuses it to every masked key for a reason of
	// its own, named in the entry's note.
	whyMasked mcpWhy = "refused to masked keys"
	// whyData: it moves archived data itself (a download, a link, an export
	// to a file); the tools answer metadata only.
	whyData mcpWhy = "moves data"
	// whyLocal: it works on this computer (its files, its contexts, the
	// assistant's own server), not on the archive; the tools never read or
	// write a file of this computer.
	whyLocal mcpWhy = "works on this computer"
	// whyOperator: only the local operator may do it, never a key.
	whyOperator mcpWhy = "local operator only"
)

// mcpCover is what "nopacs mcp" has for one command of the command line:
// the tool that runs it, or why none does.
type mcpCover struct {
	// tool is the tool that runs the command; empty when why says why not.
	tool string
	// why is why no tool runs it.
	why mcpWhy
	// note says more: for a tool's command, what the server refuses a masked
	// key in it; for a reason, the reason's detail.
	note string
	// reads marks a command a tool runs that changes nothing: it runs at
	// once, without a preview and a token.
	reads bool
	// readsWithout marks a command that changes nothing unless this flag is
	// given (retention clock reads the clock's state without --confirm).
	readsWithout string
	// show is the command that reads what the command changes, run for the
	// preview, and how many of the command's arguments it takes (from the
	// first); flags names flags passed on to it.
	show      string
	showArgs  int
	showFlags []string
	// keyShow passes the first argument to show as --key-id instead.
	keyShow bool
	// document is how the command takes a document the tool's "document"
	// argument holds: "flag" as --document -, "arg" as a last argument "-".
	document string
	// serverToken is where, in the JSON of the command's own preview, the
	// server's confirm token is; the confirmed change passes it back (the
	// hidden --confirm), so it acts on exactly what the preview showed.
	serverToken string
	// serverConfirm marks a command whose two steps are the server's own
	// (--preview or --validate, then --confirm TOKEN): without --confirm it
	// answers the server's preview and no token of this program.
	serverConfirm bool
	// omit names members of the command's JSON answer the tool leaves out at
	// any depth: the paths of this computer's files, which an assistant has
	// no use for and a key file's path is not for a conversation.
	omit []string
	// refuse names flags the tool does not take of this command, each with
	// why, where the flag's name alone would not say so for every command.
	refuse map[string]string
	// local marks a command that works on this computer's own files (the
	// contexts file): it is run with the few variables that say where they
	// are and no other, and an answer that is not about the archive.
	local bool
	// tracked marks a command a tool runs at once, with no preview and no
	// token, that still writes on this computer (a request finished when it
	// was decided): its tool carries the hints of a tool that changes things.
	tracked bool
}

// mcpCommands is every command of the command line, by its path without the
// program's name, and what the assistant has for it. TestMCPCoversEveryCommand
// fails when a command of the tree is not here, or when an entry names a
// command the tree lacks, so a new command is never left out unseen.
var mcpCommands = map[string]mcpCover{
	// Settings.
	"setting get":    {tool: toolSettings, reads: true},
	"setting list":   {tool: toolSettings, reads: true},
	"setting set":    {tool: toolSettings, show: "setting get", showArgs: 1, showFlags: []string{"tenant"}, note: "settings of quotas, the base profile, archiving as received, the worklist's retention, network trust and key lifetimes, destinations and plain transport, the audit and events' retention, and the safeguards of retention, trials and scrubs are refused to masked keys"},
	"setting unset":  {tool: toolSettings, show: "setting get", showArgs: 1, showFlags: []string{"tenant"}},
	"setting add":    {tool: toolSettings, show: "setting get", showArgs: 1, showFlags: []string{"tenant"}, note: "settings of quotas, the base profile, archiving as received, the worklist's retention, network trust and key lifetimes, destinations and plain transport, the audit and events' retention, and the safeguards of retention, trials and scrubs are refused to masked keys"},
	"setting remove": {tool: toolSettings, show: "setting get", showArgs: 1, showFlags: []string{"tenant"}, note: "settings of quotas, the base profile, archiving as received, the worklist's retention, network trust and key lifetimes, destinations and plain transport, the audit and events' retention, and the safeguards of retention, trials and scrubs are refused to masked keys"},

	// Tenants.
	"tenant create":  {tool: toolTenants, note: "needs admin on the installation"},
	"tenant delete":  {why: whyMasked, note: "removing a tenant stops a whole archive and takes its keys' grants: a person's decision"},
	"tenant restore": {why: whyMasked, note: "bringing a removed tenant back serves a whole archive again: a person's decision"},
	"tenant reclaim": {why: whyOperator, note: "taking a tenant back is the host's operator's alone"},
	"tenant export":  {why: whyLocal, note: "writes the tenant and its key to files on this computer, with every original value"},
	"tenant list":    {tool: "list_tenants", reads: true},
	"tenant show":    {tool: toolReadTenant, reads: true},
	"tenant status":  {tool: toolReadTenant, reads: true},

	// Keys and grants.
	"key extend":         {tool: toolKeys, show: "key show", showArgs: 1, note: maskedKeysNote},
	"key revoke":         {tool: toolKeys, show: "key show", showArgs: 1, note: maskedKeysNote + " (it may revoke itself)"},
	"key set":            {tool: toolKeys, show: "key show", showArgs: 1, note: maskedKeysNote},
	"key create":         {why: whySecret, note: "a new key is shown once, to whoever made it"},
	"key rotate":         {why: whySecret, note: "the successor key is shown once, to whoever rotated it"},
	"key reinstate":      {why: whyOperator, note: "keys suspended by a restore are reinstated by the local operator only"},
	"key request":        {why: whyLocal, note: "the asker holds no key yet: it writes a key file on this computer and waits for an administrator's decision"},
	"key request status": {tool: toolKeyRequestStatus, reads: true, tracked: true, local: true, omit: []string{"keyFile"}, note: "when an administrator has decided, the command also finishes the request on this computer, as it does for a person: the key file's context is made ready, or removed when refused or expired"},
	"key requests":       {why: whyMasked, note: "listed to a person, an installation's administrator, never to a masked key"},
	"key approve":        {why: whyMasked, note: "approving is a person's decision, made with the code the asker tells them"},
	"key refuse":         {why: whyMasked, note: "refusing is a person's decision"},
	"key blocks":         {tool: toolReadAccess, reads: true},
	"key unblock":        {why: whyMasked, note: "lifting a block undoes a guard against guessing keys: a person's decision"},
	"key list":           {tool: toolReadAccess, reads: true},
	"key show":           {tool: toolReadAccess, reads: true},
	"grant set":          {tool: toolGrants, show: "grant list", keyShow: true, note: maskedKeysNote + ", and never gives admin"},
	"grant unset":        {tool: toolGrants, show: "grant list", keyShow: true, note: maskedKeysNote},
	"grant list":         {tool: toolReadAccess, reads: true},

	// Storages, replicas and the copies of the archive.
	"storage delete":   {tool: toolStorages, show: "storage show", showArgs: 2},
	"storage test":     {tool: toolStorages, reads: true},
	"replica detach":   {tool: toolStorages},
	"replica verify":   {tool: toolStorages, reads: true},
	"replica repair":   {tool: toolStorages},
	"replica switch":   {tool: toolStorages, serverConfirm: true},
	"replica recall":   {tool: toolStorages, serverToken: "confirm"},
	"storage create":   {why: whyDestination, note: "a storage decides where the archive's bytes are written"},
	"storage update":   {why: whyDestination, note: "a storage's place decides where the archive's bytes are written"},
	"replica attach":   {why: whyDestination, note: "a replica decides where copies of the archive's bytes go"},
	"replica backfill": {why: whyDestination, note: "fills the replica named with the archive's bytes"},
	"storage list":     {tool: toolReadStorage, reads: true},
	"storage show":     {tool: toolReadStorage, reads: true},
	"storage status":   {tool: toolReadStorage, reads: true},
	"replica list":     {tool: toolReadStorage, reads: true},

	// Receivers.
	"receiver create":         {tool: toolReceivers, note: receiverMaskedNote},
	"receiver update":         {tool: toolReceivers, show: "receiver show", showArgs: 2, note: receiverMaskedNote},
	"receiver delete":         {tool: toolReceivers, show: "receiver show", showArgs: 2},
	"receiver try-profile":    {why: whyMasked, note: "a trial on a receiver reads its archived files' values and records what lets its profile change"},
	"receiver list":           {tool: toolReadEndpoints, reads: true},
	"receiver show":           {tool: toolReadEndpoints, reads: true},
	"receiver naming test":    {why: whyLocal, note: "names files of this computer or values given; a masked key is never shown the parts it took out"},
	"receiver naming presets": {tool: toolReadEndpoints, reads: true},

	// Senders and nodes: the archive's peers.
	"sender delete": {tool: toolPeers, show: "sender show", showArgs: 2},
	"sender test":   {tool: toolPeers, reads: true},
	"node echo":     {tool: toolPeers, reads: true},
	"sender create": {why: whyDestination, note: "a sender names where data is sent"},
	"sender update": {why: whyDestination, note: "a sender names where data is sent"},
	"node create":   {why: whyDestination, note: "a node names where connections go and where pulled data lands"},
	"node update":   {why: whyDestination, note: "a node names where connections go and where pulled data lands"},
	"node delete":   {why: whyDestination, note: "a node names where connections go and where pulled data lands"},
	"sender list":   {tool: toolReadEndpoints, reads: true},
	"sender show":   {tool: toolReadEndpoints, reads: true},
	"node list":     {tool: toolReadEndpoints, reads: true},
	"node show":     {tool: toolReadEndpoints, reads: true},

	// Webhooks: every change decides what a platform receives and when.
	"webhook create":     {why: whyDestination, note: "where the archive's events go"},
	"webhook update":     {why: whyDestination, note: "where the archive's events go"},
	"webhook delete":     {why: whyDestination, note: "what a platform receives"},
	"webhook rotate":     {why: whyDestination, note: "what a platform receives"},
	"webhook pause":      {why: whyDestination, note: "when a platform receives"},
	"webhook resume":     {why: whyDestination, note: "when a platform receives"},
	"webhook skip":       {why: whyDestination, note: "what a platform receives"},
	"webhook test":       {why: whyDestination, note: "sends to the platform"},
	"webhook list":       {tool: toolReadEndpoints, reads: true},
	"webhook show":       {tool: toolReadEndpoints, reads: true},
	"webhook deliveries": {tool: toolReadEndpoints, reads: true},

	// Profiles and pixel templates.
	"profile create":          {tool: toolProfiles, document: "flag", note: profileMaskedNote},
	"profile validate":        {tool: toolProfiles, reads: true, document: "flag"},
	"profile edit":            {why: whyLocal, note: "opens an editor on this computer; an assistant changes a profile with profile create"},
	"profile describe":        {tool: toolProfiles, reads: true, document: "flag"},
	"profile diff":            {tool: toolProfiles, reads: true},
	"profile try":             {why: whyLocal, note: "tries files of this computer; a masked key may try only files it sends, and is refused held files"},
	"profile explain":         {why: whyLocal, note: "explains a file of this computer; a masked key is refused held files"},
	"profile lookup import":   {why: whyValues, note: "joins original values to their codes"},
	"profile bases":           {tool: toolReadProfiles, reads: true},
	"profile show":            {tool: toolReadProfiles, reads: true},
	"profile list":            {tool: toolReadProfiles, reads: true},
	"profile versions":        {tool: toolReadProfiles, reads: true},
	"profile export":          {tool: toolReadProfiles, reads: true, note: profileMaskedNote},
	"profile lookup list":     {tool: toolReadProfiles, reads: true},
	"deid template create":    {why: whyMasked, note: "pixel templates decide which parts of an image are filled"},
	"deid template import":    {why: whyMasked, note: "pixel templates decide which parts of an image are filled"},
	"deid template update":    {why: whyMasked, note: "pixel templates decide which parts of an image are filled"},
	"deid template delete":    {why: whyMasked, note: "pixel templates decide which parts of an image are filled"},
	"deid template list":      {tool: toolReadProfiles, reads: true},
	"deid code":               {why: whyValues, note: "answers the code of an original value"},
	"deid rerun":              {why: whyMasked, note: "rewrites what the archive's files say, in bulk"},
	"deid coverage":           {tool: toolReadProfiles, reads: true, refuse: map[string]string{"refresh": "it makes a job and waits for it: manage_jobs starts jobs, each previewed and confirmed"}},
	"deid check":              {tool: toolJobs},
	"deid dry-run":            {tool: toolJobs},
	"route create":            {tool: toolRoutes, document: "arg", note: "a rule set with a forward rule chooses where data goes, and --activate with --force runs a profile past its trial: both are refused to masked keys; a version with discard rules is made and tried here, and activated by the person"},
	"route dry-run":           {tool: toolRoutes, reads: true},
	"route explain":           {tool: toolRoutes, reads: true, note: "--show-values is refused to masked keys"},
	"route activate":          {why: whyDestination, note: "activating a version of a rule set may start forwards"},
	"route get":               {tool: toolReadRoutes, reads: true},
	"route hits":              {tool: toolReadRoutes, reads: true},
	"route list":              {tool: toolReadRoutes, reads: true},
	"route export":            {tool: toolReadRoutes, reads: true},
	"search backfill":         {tool: toolJobs},
	"search":                  {tool: "search", reads: true},
	"search attributes":       {tool: "search_attributes", reads: true},
	"search save":             {tool: toolSavedSearches, note: "a saved search is private to this key unless flags.shared is set, which needs the writer role; a run is always under the key that runs it; the condition and description of a search a masked key did not write are withheld from it"},
	"search attribute add":    {why: whyMasked, note: "an added attribute makes a header value searchable for every unmasked key of the tenant, which widens what original values a search reaches: a person's decision"},
	"search attribute remove": {why: whyMasked, note: "removing an added attribute changes what the tenant exposes to search: a person's decision, as its adding was"},
	"search saved":            {tool: toolSavedSearches, reads: true, note: "a masked key is not answered the condition of a search no masked key wrote: queryWithheld and descriptionWithheld are true and query and description are empty; it may still run it with the search tool's saved_search"},
	"search unsave":           {tool: toolSavedSearches, show: "search saved", showArgs: 2, note: "your own private search, or a shared one with the writer role"},
	// Prepared patients and studies.
	"prepared patient create":  {tool: toolPrepared},
	"prepared patient show":    {tool: toolPrepared, reads: true},
	"prepared patient list":    {tool: toolPrepared, reads: true},
	"prepared patient update":  {tool: toolPrepared, show: "prepared patient show", showArgs: 2},
	"prepared patient remove":  {tool: toolPrepared, show: "prepared patient show", showArgs: 2},
	"prepared study create":    {tool: toolPrepared, note: preparedStudyMaskedNote, refuse: map[string]string{"study-uid": "a Study Instance UID is not given through an assistant, where it would be shown in the conversation: leave it out and the server makes one and answers it; a masked key gives none of its own"}},
	"prepared study show":      {tool: toolPrepared, reads: true},
	"prepared study list":      {tool: toolPrepared, reads: true},
	"prepared study update":    {tool: toolPrepared, show: "prepared study show", showArgs: 2},
	"prepared study remove":    {tool: toolPrepared, show: "prepared study show", showArgs: 2},
	"topic add":                {tool: toolAddTopics, show: "topic show", showArgs: 2, note: topicMaskedNote},
	"topic remove":             {tool: toolRemoveTopics, show: "topic show", showArgs: 2, note: topicMaskedNote},
	"topic change":             {tool: toolChangeTopicsBySearch, note: topicMaskedNote},
	"topic show":               {tool: toolReadTopics, reads: true},
	"topic list":               {tool: toolReadTopics, reads: true},
	"audit verify":             {tool: toolAudit, reads: true},
	"audit list":               {tool: toolReadAudit, reads: true},
	"audit checkpoints":        {tool: toolReadAudit, reads: true},
	"audit public-key":         {tool: toolReadAudit, reads: true},
	"audit export":             {why: whyLocal, note: "writes the audit log to a file on this computer"},
	"retention rule create":    {tool: toolRetention},
	"retention rule update":    {tool: toolRetention, show: "retention rule show", showArgs: 2},
	"retention rule delete":    {tool: toolRetention, show: "retention rule show", showArgs: 2},
	"retention clock":          {tool: toolRetention, readsWithout: "confirm"},
	"retention dispose":        {why: whyBulk, note: "deletes every study a rule makes due, or many named at once"},
	"hold place":               {tool: toolRetention},
	"hold release":             {tool: toolRetention, show: "hold show", showArgs: 2},
	"retention rule list":      {tool: toolReadRetention, reads: true},
	"retention rule show":      {tool: toolReadRetention, reads: true},
	"retention due":            {tool: toolReadRetention, reads: true},
	"hold list":                {tool: toolReadRetention, reads: true},
	"hold show":                {tool: toolReadRetention, reads: true},
	"quarantine release":       {tool: toolQuarantine, show: "quarantine show", showArgs: 2, note: "--all decides in bulk, and --profile chooses what de-identifies the file: both are refused to masked keys"},
	"quarantine reject":        {tool: toolQuarantine, show: "quarantine show", showArgs: 2, note: "--all decides in bulk and is refused to masked keys"},
	"reception retry":          {tool: toolQuarantine, show: "reception show", showArgs: 2},
	"reception discard":        {tool: toolQuarantine, show: "reception show", showArgs: 2},
	"quarantine list":          {tool: toolReadHeld, reads: true},
	"quarantine show":          {tool: toolReadHeld, reads: true},
	"reception list":           {tool: toolReadHeld, reads: true},
	"reception show":           {tool: toolReadHeld, reads: true},
	"correction delete":        {tool: toolCorrections, serverToken: "preview.confirm"},
	"correction relabel":       {tool: toolCorrections},
	"correction replace":       {tool: toolCorrections},
	"correction undo":          {tool: toolCorrections, show: "correction show", showArgs: 2},
	"correction purge":         {tool: toolCorrections, show: "correction show", showArgs: 2},
	"correction allow":         {why: whyMasked, note: "lets data a delete holds, often withdrawn by consent, arrive again: a person's decision"},
	"correction delete-batch":  {why: whyBulk, note: "deletes many targets at once"},
	"correction edit":          {why: whyValues, note: "writes values into archived files"},
	"correction move":          {why: whyDestination, note: "chooses which patient a study is filed under"},
	"correction merge":         {why: whyDestination, note: "chooses which patient a patient's data is filed under"},
	"correction list":          {tool: toolReadHeld, reads: true},
	"correction show":          {tool: toolReadHeld, reads: true},
	"correction batch-targets": {tool: toolReadHeld, reads: true},
	"rejection list":           {tool: toolReadHeld, reads: true, note: "a masked key is answered that no rejection exists: which instances a sender rejected is a trail of the original data"},
	"rejection show":           {tool: toolReadHeld, reads: true, note: "a masked key is answered that no rejection exists: which instances a sender rejected is a trail of the original data"},
	"rejection undo":           {why: whyMasked, note: "a rejection, which instances a sender rejected, does not exist for a masked key"},
	"job cancel":               {tool: toolJobs, show: "job show", showArgs: 2},
	"job pause":                {tool: toolJobs, show: "job show", showArgs: 2},
	"job resume":               {tool: toolJobs, show: "job show", showArgs: 2, note: "resuming a batch delete is refused to masked keys"},
	"job retry":                {tool: toolJobs, show: "job show", showArgs: 2},
	"job scrub":                {tool: toolJobs},
	"job rebuild":              {tool: toolJobs},
	"job import":               {tool: toolJobs},
	"job create":               {tool: toolSendData, note: "to a sender the tenant lists for masked keys in its setting mask.send-to, through send_data: previewed, confirmed and asked of the person where the client can ask; every other destination is refused"},
	"job list":                 {tool: "list_jobs", reads: true},
	"job show":                 {tool: "get_job", reads: true},
	"job report":               {tool: "job_report", reads: true},
	"job failures":             {tool: toolJobDetails, reads: true},
	"job files":                {tool: toolJobDetails, reads: true},
	"job units":                {tool: toolJobDetails, reads: true},
	"job finding":              {tool: toolJobDetails, reads: true},
	"job findings":             {tool: toolJobDetails, reads: true},
	"job watch":                {why: whyStream, note: "get_job answers the state it follows, once"},
	"transfer create":          {why: whyDestination, note: "chooses which tenant archived data goes to"},
	"transfer list":            {tool: toolReadEndpoints, reads: true},
	"transfer show":            {tool: toolReadEndpoints, reads: true},
	"transfer provenance":      {tool: toolReadEndpoints, reads: true},
	"node retrieve":            {why: whyValues, note: "selects studies by their original identifiers on another node"},
	"node query":               {why: whyValues, note: "answers another node's original values"},
	"worklist create":          {why: whyValues, note: "sends an order's original values in"},
	"worklist update":          {why: whyValues, note: "sends an order's original values in"},
	"worklist cancel":          {why: whyValues, note: "acts on an order known by its original values"},
	"worklist list":            {tool: toolReadEndpoints, reads: true},
	"worklist show":            {tool: toolReadEndpoints, reads: true},
	"dataset download":         {tool: toolDownloadData, note: "into a new subfolder of the folder the person started the server with, through download_data: previewed and confirmed, bounded to 2,000 files and 1 GiB a call, and only what the key may read"},
	"dataset package create":   {tool: toolPackages, note: "the link is written to a private file and the answer names it, never the link: a masked key's package holds only instances archived de-identified, and a path template naming an identifying attribute is refused"},
	"dataset package revoke":   {tool: toolPackages, show: "dataset package show", showArgs: 2},
	"dataset package show":     {tool: toolPackages, reads: true},
	"dataset package list":     {tool: toolPackages, reads: true},
	"dataset snapshot create":  {tool: toolDatasets, note: "a masked key's snapshot holds only the instances it may read; a UID it may read nothing under is refused as not found"},
	"dataset snapshot delete":  {tool: toolDatasets, show: "dataset snapshot show", showArgs: 2},
	"dataset snapshot show":    {tool: toolDatasets, reads: true, note: "totals, digest and description are withheld while the key may not read every instance"},
	"dataset snapshot list":    {tool: toolDatasets, reads: true},
	"dataset snapshot members": {tool: toolDatasets, reads: true},
	"dataset snapshot resolve": {tool: toolDatasets, reads: true, note: "give the flag counts for a large snapshot: it answers how many are in each state, not which"},
	"upload":                   {why: whyData, note: "it reads files on this computer and chooses what enters the archive: a person's decision, but for a disc or plain DICOM files inside the folder the person started the server with, which dicomdir_tree and upload_selection (a disc, by selection) and upload_files (a folder of files) read and upload"},
	"series link":              {why: whyData, note: "a link hands archived data to whoever holds it"},
	"search export":            {why: whyData, note: "export_search answers the same rows"},
	"dataset check":            {why: whyLocal, note: "reads a manifest on this computer"},
	"backup create":            {why: whyLocal, note: "writes a backup to a file on this computer"},
	"backup run":               {why: whyMasked, note: "the server refuses a masked key: a backup is of every tenant, original values with it, and its answer names a directory on the server or a bucket"},
	"backup runs":              {why: whyMasked, note: "listed to an installation's administrator, never to a masked key: the runs name a directory on the server or a bucket"},
	"backup bucket show":       {why: whyMasked, note: "the server refuses a masked key: the bucket holds every tenant, original values with it"},
	"backup bucket set":        {why: whyDestination, note: "the bucket decides where a copy of every tenant's databases is written"},
	"backup bucket test":       {why: whyMasked, note: "the server refuses a masked key: the bucket holds every tenant, original values with it"},
	"backup bucket delete":     {why: whyMasked, note: "the server refuses a masked key: the bucket holds every tenant, original values with it"},
	"catalog patients":         {tool: "list_patients", reads: true},
	"catalog studies":          {tool: "list_studies", reads: true},
	"catalog series":           {tool: "list_series", reads: true},
	"patient show":             {tool: toolShowRecord, reads: true},
	"study show":               {tool: toolShowRecord, reads: true},
	"study ingest":             {tool: "study_completion", reads: true},
	"study link create":        {tool: toolStudyLinks, show: "study show", showArgs: 2, note: "the link is written to a private file and the answer names it, never the link: a masked key's link shows only what that key may see; the tenant's study-link.enabled must be true, which a person sets"},
	"study link revoke":        {tool: toolStudyLinks, show: "study link show", showArgs: 2},
	"study link show":          {tool: toolStudyLinks, reads: true},
	"study link list":          {tool: toolStudyLinks, reads: true},
	"series show":              {tool: toolShowRecord, reads: true, note: "series_metadata answers the header of the series' instances: series show --metadata"},
	"tenant watch":             {why: whyStream, note: "read_tenant answers the state it follows, once (tenant status)"},
	"health":                   {tool: toolReadTenant, reads: true},
	"whoami":                   {tool: toolReadAccess, reads: true},
	"version":                  {tool: toolReadTenant, reads: true},
	"licenses":                 {why: whyLocal, note: "prints the licenses of this program's own parts and holds nothing of the archive: the person runs it"},
	"agent-guide":              {tool: "agent_guide", reads: true},
	"mcp":                      {why: whyLocal, note: "this server itself"},
	"mcp config":               {why: whyLocal, note: "prints the entry that starts this program, with its path"},
	"mcp rotate-key":           {why: whyLocal, note: "adds a version to the HTTPS gateway's own key file on this computer, with the gateway stopped: the person runs it"},
	"context add":              {why: whyLocal, note: "saves a server's address and the path of a key file: a key's file is the person's to name"},
	"context list":             {tool: toolContexts, reads: true, local: true, omit: contextPathMembers, refuse: map[string]string{"check": "it reads every saved context's key file and calls each server with it: the person runs nopacs context list --check themselves"}},
	"context show":             {tool: toolContexts, reads: true, local: true, omit: contextPathMembers},
	"context use":              {tool: toolContexts, show: "context show", showArgs: 1, local: true, omit: contextPathMembers, note: "it changes the context this person's commands use from now on, not the one this server runs under"},
	"context remove":           {why: whyLocal, note: "removes a saved server and key from the person's file: theirs to decide"},
}

// contextPathMembers are the members of a context's JSON that hold a path of
// this computer: the key's file, the authorities' and the client certificate's.
// An assistant has no use for them and a key file's path is not for a
// conversation.
var contextPathMembers = []string{"keyFile", "caFile", "tlsClientCert", "tlsClientKey", "file"}

// Notes repeated by more than one entry.
const (
	preparedStudyMaskedNote = "a masked key is answered one refusal for every label or UID it cannot have, and is not told the id of a study's patient"
	receiverMaskedNote      = "forwarding (--forward-to), a Query/Retrieve, worklist or storage commitment block and a client CA file choose who receives or reads data; --as-received, a receiver without --profile, and --force past a profile's trial let identified data in: all are refused to masked keys, which may point a receiver only at a profile version a person's trial passed; --any-caller opens the receiver to every caller that reaches its port; turning --accept-given-labels on is a person's decision, refused to masked keys"
	maskedKeysNote          = "a masked key changes only other masked keys"
	topicMaskedNote         = "a masked key may change the topics of the rows it may see; a row archived as received is answered not found to it. A topic grants nothing and no rule reads it"
	profileMaskedNote       = "a document with text lists is refused to masked keys, which are never answered list terms"
)

// mcpActions returns the commands a tool runs, sorted.
func mcpActions(tool string) []string {
	var out []string
	for path, c := range mcpCommands {
		if c.tool == tool {
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return out
}

// mcpRefusedList writes, for a tool's description, the commands of its
// nouns that it does not run and why, so the assistant knows what to leave
// to a person.
func mcpRefusedList(nouns ...string) string {
	var lines []string
	for path, c := range mcpCommands {
		if c.tool != "" {
			continue
		}
		noun, _, _ := strings.Cut(path, " ")
		for _, n := range nouns {
			if noun == n {
				line := path + " (" + string(c.why)
				if c.note != "" {
					line += ": " + c.note
				}
				lines = append(lines, line+")")
			}
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "; ")
}

// MCPCommandLine says how the AI assistant reaches a command of the command
// line, by its path ("job show"): the tool that runs it, or, when none does,
// the reason. found is false for a path that is not a command. The generated
// command reference prints it beside each command.
func MCPCommandLine(path string) (tool, reason string, found bool) {
	c, ok := mcpCommands[path]
	if !ok {
		return "", "", false
	}
	return c.tool, string(c.why), true
}
