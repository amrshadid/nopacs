// SPDX-License-Identifier: Apache-2.0

package settings

// Form is the form a setting's value takes, so a program can offer a field
// fitted to it: a yes or no for a bool, a list of choices, a range shown
// beside a period, a size or a count. The value itself is still text, and
// the setting's own Validate is the rule.
type Form int

// The forms.
const (
	// FormText is any other text, such as a profile version.
	FormText Form = iota + 1
	// FormDuration is a period, a whole number and a unit (ParseDuration).
	FormDuration
	// FormSize is a number of bytes, or a number and a unit (ParseSize).
	FormSize
	// FormCount is a whole number.
	FormCount
	// FormBool is "true" or "false".
	FormBool
	// FormPercent is a whole percentage, such as "90%".
	FormPercent
	// FormChoice is one of the Choices.
	FormChoice
	// FormList is items separated by commas.
	FormList
	// FormLines is one item per line.
	FormLines
	// FormNetworks is address ranges separated by commas, each an address
	// or address/bits.
	FormNetworks
)

// String names the form as the API's SettingForm writes it, lowercase.
func (f Form) String() string {
	switch f {
	case FormText:
		return "text"
	case FormDuration:
		return "duration"
	case FormSize:
		return "size"
	case FormCount:
		return "count"
	case FormBool:
		return "bool"
	case FormPercent:
		return "percent"
	case FormChoice:
		return "choice"
	case FormList:
		return "list"
	case FormLines:
		return "lines"
	case FormNetworks:
		return "networks"
	}
	return "unknown"
}

// meta is what the built-in settings say of themselves for a person
// choosing a value: the form, the range or choices, the value outside the
// range that turns the setting off and what it then means, and a line of
// what the setting does. Each Definition of Builtin takes its own; a
// setting without one is refused by the table's test, so a setting cannot
// be added without saying what it is.
type meta struct {
	form     Form
	min, max string
	choices  []string
	off      string
	offMeans string
	meaning  string
}

// metas holds the meta of every built-in setting, by name.
var metas = map[string]meta{
	"access.allowed-networks":        {form: FormNetworks, meaning: "the networks requests may come from; empty is every network"},
	"access.block-time":              {form: FormDuration, min: "1s", max: "7d", meaning: "how long an address or key that kept failing is blocked"},
	"access.denied-networks":         {form: FormNetworks, meaning: "the networks every request from is refused before its key is read"},
	"access.failure-limit":           {form: FormCount, min: "1", max: "10000", meaning: "the failed calls in the window before refusals are slowed, twice as many before a block"},
	"access.failure-window":          {form: FormDuration, min: "1s", max: "24h", meaning: "the window the failure limit counts in"},
	"access.forwarded-header":        {form: FormChoice, choices: []string{"x-forwarded-for", "forwarded"}, meaning: "the one header a trusted proxy's client address is read from"},
	"access.tenant-networks":         {form: FormNetworks, meaning: "the networks every key used on the tenant must come from; empty is every network"},
	"access.trusted-proxies":         {form: FormNetworks, meaning: "the proxies whose forwarded client address is believed"},
	"api.cors-origins":               {form: FormLines, meaning: "the browser origins that may read the API's answers"},
	"audit.retention":                {form: FormDuration, min: "90d", max: "36500d", off: "0", offMeans: "every entry is kept", meaning: "how old sealed audit entries get before they are pruned"},
	"audit.seal-interval":            {form: FormDuration, min: "1m", max: "1d", meaning: "how often every audit log is sealed"},
	"audit.reads":                    {form: FormChoice, choices: []string{AuditReadsCounted, AuditReadsDurable}, meaning: "whether a read waits for its audit entry to be queued, or the entry is dropped and counted when the queue is full"},
	"backup.directory":               {form: FormText, off: "", offMeans: "no directory; backups go to the backup bucket, or nowhere", meaning: "the directory on the server scheduled backups are written in"},
	"backup.interval":                {form: FormDuration, min: "1d", max: "365d", off: "0", offMeans: "never", meaning: "how often the server makes a backup by itself, in whole days"},
	"backup.keep":                    {form: FormCount, min: "1", max: "1000", meaning: "how many whole backups the server keeps of its scheduled ones, and as many again of those asked for"},
	"backup.max-duration":            {form: FormDuration, min: "1m", max: "7d", meaning: "the longest a backup over the API may run"},
	"backup.time":                    {form: FormText, meaning: "the time of day a scheduled backup starts, HH:MM"},
	"backup.zone":                    {form: FormText, meaning: "the time zone the scheduled backup's time is read in, such as Europe/Paris"},
	"correction.batch-max":           {form: FormCount, min: "1", max: "10000", meaning: "the most patients, studies or series one batch delete names"},
	"deface":                         {form: FormChoice, choices: DefaceModes, meaning: "whether the face and ears of head MR and CT series are removed at reception, and whether a series that cannot be is held"},
	"deface.masked-pictures":         {form: FormBool, meaning: "whether a masked key may be given the pictures and pixels of head MR and CT images not recorded as defaced"},
	"deid.base-profile":              {form: FormText, off: "", offMeans: "no base", meaning: "the profile every receiver and route must be at least as strict as"},
	"deid.change-trial-studies":      {form: FormCount, min: "1", max: "200", meaning: "how many recent studies a new profile version is tried over"},
	"deid.list-cache-bytes":          {form: FormSize, min: "64MiB", max: "16GiB", meaning: "the memory the compiled text lists of profiles are kept in"},
	"deid.memory":                    {form: FormSize, min: "256MiB", max: "64GiB", meaning: "the memory de-identification work holds at once, across every tenant"},
	"deid.pixel-limit":               {form: FormSize, min: "1MiB", max: "64GiB", meaning: "the largest decoded image de-identification works on"},
	"delete.grace":                   {form: FormDuration, min: "0d", max: "90d", meaning: "how long a deleted file's bytes stay, undoable, before they are purged"},
	"events.retention":               {form: FormDuration, min: "1d", max: "3650d", meaning: "how long the tenant's events are kept"},
	"import.allowed-roots":           {form: FormList, meaning: "the import roots this tenant's imports may read"},
	"import.max-dir-entries":         {form: FormCount, min: "1000", max: "10000000", meaning: "the most names of one directory an import holds at once, a page of a wider one"},
	"import.max-units":               {form: FormCount, min: "1", max: "64", meaning: "how many import units one tenant works at once"},
	"import.roots":                   {form: FormLines, meaning: "the directories an import may read, one name=path per line"},
	"import.server-max-units":        {form: FormCount, min: "1", max: "256", meaning: "how many import units of every tenant the server works at once"},
	"incoming.limit":                 {form: FormSize, off: "0", offMeans: "no limit of the tenant's own", meaning: "the most unarchived data a tenant may hold in the incoming area"},
	"job.failures-kept":              {form: FormCount, min: "100", max: "1000000", meaning: "how many refused instances a job lists"},
	"job.send-batch-max":             {form: FormCount, min: "1", max: "100000", meaning: "the most targets one batch send names"},
	"key.default-lifetime":           {form: FormDuration, min: "1h", max: "3650d", meaning: "how long a key made with no expiry works"},
	"key.expiry-warning":             {form: FormDuration, min: "1h", max: "365d", meaning: "how soon before its expiry a key is listed in the status"},
	"key.max-lifetime":               {form: FormDuration, min: "1h", max: "3650d", meaning: "the longest any key is made or rotated to live"},
	"key.request.lifetime":           {form: FormDuration, min: "1h", max: "7d", meaning: "how long a key request waits for a decision before it expires"},
	"key.request.open":               {form: FormCount, min: "1", max: "100000", meaning: "the most key requests waiting for a decision in all"},
	"key.request.open-per-tenant":    {form: FormCount, min: "1", max: "100000", meaning: "the most key requests waiting for a decision on one tenant"},
	"key.request.per-address":        {form: FormCount, min: "1", max: "1000", meaning: "the most key requests one address makes in an hour"},
	"key.request.tenants":            {form: FormList, meaning: "the tenants a person without a key may ask a key on; empty turns key requests off"},
	"commitment.timeout":             {form: FormDuration, min: "1m", max: "7d", meaning: "how long a storage commitment request waits for its instances to be archived before the rest are reported failed"},
	"download.link-lifetime":         {form: FormDuration, min: "1m", max: "15m", meaning: "the longest a download link lives, and the life of one made without its own"},
	"download.direct":                {form: FormBool, meaning: "whether a download link may be redirected to its storage's own signed URL, losing the server's checks of the bytes"},
	"download.package-lifetime":      {form: FormDuration, min: "1m", max: "30d", meaning: "the longest a download package's link lives, and the life of one made without its own"},
	"download.package-bytes":         {form: FormSize, min: "1MiB", max: "1PiB", meaning: "the most bytes of instances one download package may hold"},
	"download.packages-per-key":      {form: FormCount, min: "1", max: "10000", meaning: "the most download packages one key holds at once"},
	"download.prepared-bytes":        {form: FormSize, min: "0", max: "1PiB", meaning: "the most bytes the converted copies of download packages in another transfer syntax hold at once"},
	"dataset.members":                {form: FormCount, min: "1", max: "1000000", meaning: "the most instances one dataset snapshot holds"},
	"dataset.snapshots":              {form: FormCount, min: "1", max: "100000", meaning: "the most dataset snapshots the tenant holds at once"},
	"study-link.enabled":             {form: FormBool, meaning: "whether a key may make links that let a person without a key read one study, and whether those made answer; off until someone turns it on"},
	"study-link.lifetime":            {form: FormDuration, min: "1m", max: "30d", meaning: "the longest a study link opens its study, and the life of one made without its own"},
	"study-link.per-key":             {form: FormCount, min: "1", max: "10000", meaning: "the most open study links one key holds at once"},
	"worklist.keep":                  {form: FormDuration, min: "1h", max: "30d", meaning: "how long a worklist step is kept after its study arrives, its MPPS ends or it is canceled"},
	"worklist.expire":                {form: FormDuration, min: "1d", max: "90d", meaning: "how long a worklist step never performed is kept after its scheduled start"},
	"worklist.max-matches":           {form: FormCount, min: "1", max: "10000", meaning: "the most steps one worklist query answers"},
	"worklist.charset":               {form: FormChoice, choices: WorklistCharsets, meaning: "the character set worklist answers are written in"},
	"mask":                           {form: FormChoice, choices: MaskModes, meaning: "whether a masked key is shown what PS3.15 Table E.1-1 keeps of a series archived as received, and may search it, rather than nothing"},
	"mask.exact-lookup":              {form: FormBool, meaning: "whether a masked key may find a series archived as received by the whole of a Patient ID it gives, told only which rows match"},
	"mask.keep":                      {form: FormList, choices: MaskBoxes, meaning: "the options of PS3.15 E.3 the mask shows more by: descriptors, full-dates or modified-dates, patient-characteristics, device-identity"},
	"mask.searches-per-hour":         {form: FormCount, min: "1", max: "100000", meaning: "the most searches with a condition one masked key makes through the mask in an hour"},
	"mask.send-to":                   {form: FormList, meaning: "the senders of this tenant a masked key may make a send job to; empty lets it send nowhere"},
	"mpps.keep":                      {form: FormDuration, min: "1d", max: "365d", meaning: "how long the record of a performed procedure step is kept"},
	"prepared.expire":                {form: FormDuration, min: "1d", max: "3650d", meaning: "how long a prepared patient or study waits for its first files before it is removed"},
	"prepared.max-waiting":           {form: FormCount, min: "1", max: "1000000", meaning: "the most prepared studies, and the most prepared patients, waiting for their files at once"},
	"qr.caller-associations":         {form: FormCount, min: "1", max: "64", meaning: "the most Query/Retrieve associations one caller holds open"},
	"qr.caller-finds-per-minute":     {form: FormCount, min: "1", max: "10000", meaning: "the most C-FINDs one caller makes in a minute"},
	"qr.max-matches":                 {form: FormCount, min: "100", max: "1000000", meaning: "the most matches a C-FIND answers, and instances a retrieve plans"},
	"qr.max-retrieves":               {form: FormCount, min: "1", max: "64", meaning: "the most C-MOVE and C-GET operations one receiver runs at once"},
	"transcode.max-bytes":            {form: FormSize, min: "1MiB", max: "64GiB", meaning: "the largest instance, its pixels decoded counted, that is decoded or re-encoded for a peer that does not take its stored syntax"},
	"transcode.max-concurrent":       {form: FormCount, min: "1", max: "1024", off: "", offMeans: "the number of CPUs", meaning: "the most instances held decoded at once, by every send, C-GET and DICOMweb read together (a C-MOVE takes none)"},
	"quarantine.warn-age":            {form: FormDuration, min: "1d", max: "3650d", meaning: "how old a held file may get before the status warns"},
	"quarantine.warn-bytes":          {form: FormSize, off: "0", offMeans: "no warning", meaning: "how much held data the status tolerates before it warns"},
	"quota.bytes":                    {form: FormSize, off: "", offMeans: "no bound", meaning: "the most bytes of files the tenant may hold"},
	"quota.instances":                {form: FormCount, min: "1", max: "4611686018427387904", off: "", offMeans: "no bound", meaning: "the most files the tenant may hold"},
	"quota.warn":                     {form: FormPercent, min: "1%", max: "100%", meaning: "the share of a quota at which the status warns"},
	"server.public-url":              {form: FormText, off: "", offMeans: "each link names the address the client called", meaning: "the address clients reach the server at, which DICOMweb Retrieve URLs and BulkDataURIs, and the endpoint of a FHIR webhook's ImagingStudy, name"},
	"read.per-caller":                {form: FormCount, min: "1", max: "1024", meaning: "the most reads of archived bytes one caller holds open"},
	"read.per-server":                {form: FormCount, min: "16", max: "65536", meaning: "the most reads of archived bytes the server holds open"},
	"recall.wait":                    {form: FormDuration, min: "1h", max: "30d", meaning: "how long a recall from an archive tier may take"},
	"receiver.allow-as-received":     {form: FormBool, meaning: "whether a receiver may archive what it gets without de-identifying it"},
	"receiver.bind-addresses":        {form: FormList, meaning: "the addresses receivers may listen on; the first is the default"},
	"receiver.header-limit":          {form: FormSize, min: "1MiB", max: "4GiB", meaning: "the most memory a received file's header may take"},
	"receiver.ports":                 {form: FormList, meaning: "the ports this tenant's DICOM receivers may use"},
	"receiver.start-limit":           {form: FormDuration, min: "1m", max: "24h", meaning: "the longest the reception pipeline may take to start"},
	"rejection.max-targets":          {form: FormCount, min: "1", max: "100000", meaning: "the most instances a rejection note may name and still be applied"},
	"replica.lag-alert":              {form: FormDuration, min: "1m", max: "30d", meaning: "how far behind a replica may fall before an alert"},
	"replica.rate":                   {form: FormSize, min: "1MiB", max: "10GiB", off: "0", offMeans: "no bound", meaning: "the most bytes a second the replicator puts on one replica"},
	"replica.repair":                 {form: FormChoice, choices: []string{"manual", "auto"}, meaning: "whether damaged objects are repaired from a replica by themselves"},
	"replica.repair-lease":           {form: FormDuration, min: "30s", max: "1h", meaning: "how long a repair's claim holds its unit"},
	"retrieve.max-study-bytes":       {form: FormSize, min: "1MiB", max: "1TiB", meaning: "the most bytes one retrieve of a study from a node reads"},
	"retention.max-clock-step":       {form: FormDuration, min: "1h", max: "30d", meaning: "how far the clock may jump forward before retention pauses"},
	"retention.max-per-pass":         {form: FormCount, min: "1", max: "100000", meaning: "the most studies one daily pass disposes of"},
	"retention.shorten-notice":       {form: FormDuration, min: "1d", max: "365d", meaning: "how long before a change that makes data due sooner takes effect"},
	"scrub.archive-sample":           {form: FormPercent, min: "0%", max: "100%", meaning: "the share of archive-tier objects a scrub reads"},
	"scrub.interval":                 {form: FormDuration, min: "1d", max: "3650d", off: "0", offMeans: "never", meaning: "how often each storage is checked against the catalog"},
	"scrub.rate":                     {form: FormSize, min: "1MiB", max: "64GiB", meaning: "the most bytes a second a scrub reads from one storage"},
	"search.facet-rows":              {form: FormCount, min: "1000", max: "100000000", meaning: "the most rows a search counts to answer how many match"},
	"search.sort-rows":               {form: FormCount, min: "1000", max: "10000000", meaning: "the most rows a search the database must sort may match"},
	"sender.allow-plain-http":        {form: FormBool, meaning: "whether a STOW-RS sender's URL may be plain http"},
	"sender.destinations":            {form: FormLines, meaning: "where senders may send, one destination per line"},
	"sender.max-associations":        {form: FormCount, min: "1", max: "1024", meaning: "the most associations every sender of every tenant holds open"},
	"sender.tenant-max-associations": {form: FormCount, min: "1", max: "1024", meaning: "the most associations one tenant's senders hold open"},
	"storage.directory-roots":        {form: FormLines, meaning: "the roots directory storages may lie under, one name=path per line"},
	"storage.reserve":                {form: FormText, meaning: "the free space kept on every disk or store, as sizes or percentages"},
	"storage.s3-endpoints":           {form: FormLines, meaning: "the endpoints S3 storages may use, one per line"},
	"transfer.wait":                  {form: FormDuration, min: "1h", max: "30d", meaning: "how long a transfer to another tenant may wait on refusals"},
	"webhook.allow-plain-http":       {form: FormBool, meaning: "whether a webhook's URL may be plain http"},
	"webhook.destinations":           {form: FormLines, meaning: "where webhooks may deliver, one destination per line"},
}

// withMeta returns defs with each one's meta filled in from metas.
func withMeta(defs []Definition) []Definition {
	for i, d := range defs {
		m, ok := metas[d.Name]
		if !ok {
			continue
		}
		defs[i].Form, defs[i].Min, defs[i].Max, defs[i].Meaning = m.form, m.min, m.max, m.meaning
		defs[i].Choices = append([]string(nil), m.choices...)
		defs[i].Off, defs[i].OffMeans = m.off, m.offMeans
	}
	return defs
}
