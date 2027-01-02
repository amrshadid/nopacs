// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// settingForms says, for each setting, what a value looks like and what it
// does. The catalog holds the name, the default and who may set it; the forms
// are prose the catalog has no field for. renderSettings refuses a catalog
// setting with no text here, and a text here for no setting, so a setting
// cannot be added or removed without this page being looked at.
var settingForms = map[string]string{
	"access.allowed-networks":        "Networks separated by commas, each an address or `address/bits`. A request from outside them is refused. Empty: every network.",
	"access.block-time":              "A period. How long an address or key that failed twice the limit is blocked.",
	"access.denied-networks":         "Networks separated by commas, each an address or `address/bits`. A request from one is refused before its key is read.",
	"access.failure-limit":           "Failed calls an address or a key may make in the window before its refusals are held one second; at twice as many it is blocked.",
	"access.failure-window":          "A period. The window the failure limit counts in.",
	"access.forwarded-header":        "`x-forwarded-for` or `forwarded` (RFC 7239): the one header a trusted proxy's client address is read from.",
	"access.tenant-networks":         "Networks, as above. Every key used on the tenant must come from one. Empty: every network.",
	"access.trusted-proxies":         "Networks, as above. From one of them, the client named in the forwarded header is the caller. Empty: no forwarded address is believed.",
	"api.cors-origins":               "Origins, one per line, as a browser writes them (`https://app.example.org`), or `*` alone for any. Empty: no page in a browser may read an answer.",
	"audit.retention":                "`0`, or a period. Whole sealed checkpoints older than it lose their entries at the next pass; every checkpoint stays. Export the log first: what is pruned is gone.",
	"audit.seal-interval":            "A period. How often the server seals every audit log, and once more when it stops.",
	"audit.reads":                    "`counted` or `durable`. How the entries of reads, and of changes that failed, reach the audit writer: `counted` hands each over without waiting, and under overload drops, counts, logs and meters it (`nopacs_audit_entries_dropped_*`); `durable` makes the request wait until its entry is queued, so none is dropped for a full queue and requests slow to the pace the audit log takes. With either, a read that repeats the one before it may be [counted, not written](../concepts/security.md#audit-and-sealing): its count is in memory for up to an hour, and is lost if the server is killed. Refusals stay droppable either way: they are never waited for, and are dropped and counted when the queue is full. The wait for an allowed entry ends when its request ends, the entry then counted as dropped. Read within five seconds of a change.",
	"backup.directory":               "Empty for none, or the absolute path of a directory on the server, apart from the data directory, the key file, and every storage and import root. Where the server writes the backups it makes by itself; its last directory is made when it is missing, the ones above it are not. Refused while a backup bucket is set (`nopacs backup bucket`): the backups go to one place. A restore removes it, as a copy would remove the backups of the installation it was made from. Shown only to an admin on the installation. Refused to a masked key.",
	"backup.interval":                "`0` for never, or a whole number of days. How often the server makes a backup of the whole installation by itself, into `backup.directory` or the backup bucket (`nopacs backup bucket set`), which is set first. A restore sets it to `0`. Refused to a masked key.",
	"backup.keep":                    "A whole number. How many whole backups the server keeps in `backup.directory` or the backup bucket, of its scheduled ones, and as many again of those asked for (`nopacs backup run`); an older one is removed only once a newer one was read back and proven whole. Refused to a masked key.",
	"backup.max-duration":            "A period. The longest a backup over the API may run, read when it starts; past it the backup stops, without its summary. Meanwhile it holds a read transaction open, no audit log is sealed and no export runs.",
	"backup.time":                    "`HH:MM`, from `00:00` to `23:59`. The time of day a scheduled backup starts, in `backup.zone`. On the day clocks go forward past it, the backup starts as much later as they moved; on the day they go back over it, at the first of the two. Refused to a masked key.",
	"backup.zone":                    "The name of a time zone in the IANA database, such as `UTC` or `Europe/Paris`. The zone `backup.time` is read in. Refused to a masked key.",
	"correction.batch-max":           "A whole number. The most patients, studies or series one batch delete names (`nopacs correction delete-batch`).",
	"deid.change-trial-studies":      "A whole number from 1 to 200. How many of a receiver's newest studies a profile version is tried over (`nopacs receiver try-profile`) before the receiver is pointed at it; the trial reads the first file of each of their series.",
	"deid.list-cache-bytes":          "A size. The most bytes the compiled text lists of stored profile versions are kept in, their automata included; the least recently used are dropped past it and built again when next needed.",
	"deid.memory":                    "A size. The most bytes the server's de-identification work holds in memory at once, across every tenant; work that does not fit waits for room.",
	"deid.pixel-limit":               "A size. The most bytes of a decoded image that de-identification works on; a larger image is quarantined with its bytes kept.",
	"deface":                         "`off`, `on` or `required`. Whether the face and ears of the head MR and CT series a tenant archives are filled with the background at reception: `on` archives a series that cannot be defaced as it came, with the reason; `required` holds it (`deface_failed`), and a scout image that may show a face. A receiver's `--deface` takes its place; only an admin of the installation sets it, or turns a receiver below `required` ([defacing](../use/defacing.md)).",
	"deface.masked-pictures":         "`true` or `false`. Whether a masked key may be given the pictures (rendered and thumbnail resources, the MCP image tools) and the pixels (a retrieve, frames, bulk data, a download, a link, a package) of MR and CT images whose Body Part Examined names the head or neck, a part scanned with the head in view (`CSPINE`, `SPINE`, `WHOLEBODY`), or no part, or whose series may hold a head by its defacing record, and of renderings of the head, whose record holds no defacing (code 113102); `false` refuses them, since such an image shows the face. Only an admin of the installation sets it, never a masked key ([pictures for masked keys](../use/defacing.md#pictures-for-masked-keys)).",
	"mask":                           "`off` or `on`. Whether a masked key is shown what the tenant's mask keeps of the series archived as received (`on`), and may search them, or is answered as with `off`: those rows left out of its searches and their values withheld in the catalog. A series a profile de-identified at reception is answered as it is either way ([the tenant's mask](../use/searching.md#the-tenants-mask)).",
	"mask.keep":                      "Boxes separated by commas, each `full-dates`, `modified-dates`, `patient-characteristics`, `device-identity` or `descriptors`: the options of PS3.15 Table E.1-1 whose kept values the mask shows a masked key beside what the Basic Profile keeps. `full-dates` and `modified-dates` exclude each other; `descriptors` shows nothing more in this version: descriptions stay withheld, since only a profile at reception cleans free text. Empty: the Basic Profile's alone.",
	"mask.exact-lookup":              "`true` or `false`. Whether a masked key may look a patient up by its whole identifier (`PatientID == \"...\"` alone) under the mask, answered with labels only and recorded as such in the tenant's log.",
	"mask.send-to":                   "Sender names of the tenant separated by commas, at most 32, such as `research,registry`. The senders a masked key may make a send job to, one or a batch; a send to any other, or to a listed sender marked allow-identified, is refused to it. What such a sender sends is what it sends for anyone: the instances archived de-identified. Empty: a masked key sends nowhere. Set on a tenant only, and refused to a masked key.",
	"mask.searches-per-hour":         "A count from 1 to 100000. How many searches with a condition one masked key may make of the tenant in an hour under the mask; past it, a search is refused until the hour turns.",
	"delete.grace":                   "A period. How long a delete's bytes stay on the storage, unserved and undoable, before the server purges them; fixed for each delete when it is made.",
	"events.retention":               "A period. How long a tenant's events are kept.",
	"import.allowed-roots":           "Root names separated by commas, each a name from `import.roots`. The roots a tenant's import receivers may read. Empty: none.",
	"import.max-dir-entries":         "A whole number. The most names of one directory an import holds in memory at once: a wider directory is read a page of that many names at a time, one more pass over it for each page. A `dicomdir` layout still reads the medium's directories whole, at most this many names each.",
	"import.max-units":               "A whole number. The most import units one tenant works at once.",
	"import.roots":                   "One `name=path` per line. The directories an import may read. Empty: no import can read anything.",
	"import.server-max-units":        "A whole number. The most import units of every tenant together that the server works at once.",
	"incoming.limit":                 "A size, such as `200GiB`. The most bytes a tenant may hold in the incoming area; `0` means no limit of the tenant's own.",
	"job.failures-kept":              "A whole number. How many refused instances (and instances sent with a warning) a job lists; the rest are counted, not listed.",
	"job.send-batch-max":             "A whole number. The most targets one batch send (`job create --file` or `--from-search`) names; each target is one send job, all made in one transaction.",
	"key.default-lifetime":           "A period. How long a key made with no expiry works.",
	"key.expiry-warning":             "A period. A key expiring within it is listed in the status of every tenant and reported in the server's log once a day.",
	"key.max-lifetime":               "A period. No key is made or rotated to live longer; while it is below 3650d a key cannot be made never to expire, and the successor of one made earlier ends this long after its rotation.",
	"key.request.lifetime":           "A period. How long a key request waits for an admin's decision; past it the request expires and gives no key.",
	"key.request.open":               "A whole number. The most key requests waiting for a decision on every tenant together; one more is refused, answered as a tenant that takes no requests.",
	"key.request.open-per-tenant":    "A whole number. The most key requests waiting for a decision on one tenant; one more is refused, answered as a tenant that takes no requests.",
	"key.request.per-address":        "A whole number. The most key requests one address (an IPv6 address by its /64) makes in an hour; more are refused until the hour has passed.",
	"key.request.tenants":            "Tenant names separated by commas. The tenants a person who holds no key may ask a key on (`nopacs key request`); an admin on the installation approves each request with the code its asker reads out. Empty: key requests are off, and both of their calls answer as any call without a key. Refused to a masked key.",
	"quarantine.warn-age":            "A period. Past it, the oldest file held in quarantine makes the tenant's status warn.",
	"quarantine.warn-bytes":          "A size; `0` for no warning. Past it, the bytes held in quarantine make the tenant's status warn.",
	"quota.bytes":                    "Empty for no bound, or a size of at least one byte. The most bytes of instance files the tenant may hold on its storages, counted from each file's record to its purge; at it, new files are refused as a temporary failure (DIMSE A700H, STOW-RS 507, an import waits) and what was received is archived.",
	"quota.instances":                "Empty for no bound, or a whole number of at least 1. The most instance files the tenant may hold on its storages, each revision its own file, counted as `quota.bytes` is.",
	"quota.warn":                     "A whole percentage. Past this share of a quota's bound the server writes one `QUOTA` event and the tenant's status warns; looked at every minute.",
	"recall.wait":                    "A period. How long a recall may stay requested or in progress; past it the server records it failed (\"the storage did not bring the object back within recall.wait\") and asks the store nothing more. Read at each pass of the recall worker.",
	"replica.lag-alert":              "A period. When a replica's oldest series not in step has waited longer, the server writes one `REPLICA_BEHIND` event, and one more (`recovered`) when the replica is back under it. Looked at every minute.",
	"replica.rate":                   "`0` for no bound, or a size, put each second. The most bytes a second the replicator puts on one replica, shared by every copy to it at once; a put's time limit grows with the time the bound makes it take. Read at each claim of series to copy.",
	"replica.repair":                 "`manual` or `auto`. Whether a primary's object a scrub found damaged or missing is repaired from a replica by a person's `nopacs replica repair`, or by the server by itself after the scrub.",
	"replica.repair-lease":           "A period. How long a repair's claim holds its unit, which bounds one put of an object. A lease too short to put the largest file a receiver of the tenant accepts at 100 MiB a second is refused, logged, and no repair runs until it is lengthened.",
	"retention.max-clock-step":       "A period. How far forward the server's clock may move between two checks before retention pauses until an admin confirms the time.",
	"retention.max-per-pass":         "A whole number. The most studies one daily pass of a delete rule disposes of.",
	"retention.shorten-notice":       "A period. A change of rules that would make data due sooner, or keep it less, takes effect no sooner than this after it is made.",
	"server.public-url":              "Empty, or an absolute `http` or `https` URL with no query, such as `https://archive.example.org` (a path prefix is kept). The scheme and host the Retrieve URL and BulkDataURI of a DICOMweb answer name, for a server behind a reverse proxy that changes either. Empty: the scheme and host of each request. The program's panels that say what a peer must set (a receiver's host, a node's destination) name this address when it is set. A webhook of the FHIR format names the tenant's DICOMweb root under it as the study's endpoint; empty, none is named.",
	"read.per-caller":                "A whole number. The most reads of archived bytes one caller (a key, or the local operator) holds open at once; a read past it is refused (a DICOMweb read first waits up to 10 seconds for one to end).",
	"read.per-server":                "A whole number. The most reads the server holds open at once; it may not be below `read.per-caller`.",
	"qr.max-matches":                 "A whole number. The most matches a C-FIND a DIMSE receiver answers sends, after which it ends out of resources (A700) asking to narrow the query; and the most instances a C-MOVE or C-GET plans, past which it is refused the same way before anything is sent.",
	"qr.max-retrieves":               "A whole number. The most C-MOVE and C-GET operations one DIMSE receiver of the tenant runs at once; one more is refused out of resources (A702) and asked again by its requestor.",
	"transcode.max-bytes":            "A size. The largest instance, its stored bytes or its pixels decoded (Rows x Columns x Samples per Pixel x Bits Allocated x Number of Frames) whichever is larger, that is decoded or re-encoded for a peer that accepted no context of its stored syntax: by a sender, a C-MOVE, a C-GET or a DICOMweb read. Such an instance is held whole in memory while it is converted; a larger one fails alone, listed with why, and is never sent as stored in its place.",
	"transcode.max-concurrent":       "Empty for the number of CPUs of the server, or a whole number from 1 to 1024. The most instances the server holds decoded at once, every send, retrieve and read together; a conversion waits for a place and never takes memory past it.",
	"qr.caller-associations":         "A whole number from 1 to 64. The most Query/Retrieve associations one caller, by its address, holds open on a DIMSE receiver of the tenant while it is served; an operation past it is refused out of resources (A700 for a C-FIND, A702 for a retrieve), audited and reported by the event qr_refused.",
	"commitment.timeout":             "A period. How long a storage commitment request a DIMSE receiver of the tenant took waits for its instances to be archived; when it passes, every instance not held whole is reported failed (0112H, or 0110H for one held but damaged or not yet on every replica a protected block waits for), and the report is sent.",
	"download.link-lifetime":         "A period. The longest a download link of the tenant lives, and the life of one made without its own; no link lives past 15 minutes whatever is set.",
	"download.package-lifetime":      "A period. The longest a download package of the tenant lives, and the life of one made without its own; no package lives past 30 days whatever is set. A package's link is checked in the database at every request, so revoking the package ends it at once.",
	"download.package-bytes":         "A size. The most bytes of instances one download package of the tenant may hold; a request for a set of more is refused before any package is made.",
	"download.packages-per-key":      "A whole number. The most download packages one key may hold at once, those past their end not counted; a request past it is refused until one ends or is revoked.",
	"download.prepared-bytes":        "A size; 0 allows none. The most bytes the converted copies of the tenant's download packages served in another transfer syntax hold on its storages at once, those of ended packages not yet removed counted; a package whose conversion would pass it ends, with that reason, and its converted bytes are removed. A conversion also waits while the storage it writes to is below storage.reserve.",
	"dataset.members":                "A whole number. The most instances one dataset snapshot of the tenant may hold; a request for more is refused before anything is written, saying how many it would hold. On SQLite, which has one writer, making a snapshot holds every other write of the tenant back until it ends: about 4 seconds for 200,000 instances on an Apple silicon laptop under load.",
	"dataset.snapshots":              "A whole number. The most dataset snapshots the tenant may hold at once; a request past it is refused until one is deleted.",
	"study-link.enabled":             "`true` or `false`. Whether keys of the tenant may make study links, which let a person without a key read one study, and whether the links made open their studies. Off until an admin turns it on. Turned off, none is made and every link made before stops answering, at its next request and within 15 seconds in the middle of an answer; turned on again, those that have not ended answer again.",
	"study-link.lifetime":            "A period. The longest a study link of the tenant opens its study, and the life of one made without its own; no link lives past 30 days whatever is set. A link and the key that made it are read in the database at every request, so revoking either ends it at once.",
	"study-link.per-key":             "A whole number. The most open study links one key may hold at once, those revoked or past their end not counted; a request past it is refused until one ends or is revoked.",
	"download.direct":                "`true` or `false`. Whether a fetch of a download link of the tenant may be redirected to a signed URL of the instance's own storage (an S3 storage), for a whole instance archived de-identified; such a fetch loses the server's check of the bytes as they are sent, the turn to a replica, the bound of open reads and the end of the transfer when the key is revoked.",
	"qr.caller-finds-per-minute":     "A whole number from 1 to 10000. The most C-FINDs one caller, by its address, makes of a DIMSE receiver of the tenant in a minute; one more is refused out of resources (A700), audited and reported by the event qr_refused.",
	"worklist.keep":                  "A period. How long a scheduled procedure step of the tenant's worklist is kept after its study's first reception settles, its MPPS ends, or it is canceled; it is then removed, its sealed values with it, with the event worklist_step_removed.",
	"worklist.expire":                "A period. How long a step that was never performed is kept after its scheduled start before it is removed.",
	"worklist.max-matches":           "A whole number from 1 to 10000. The most steps one Modality Worklist C-FIND a DIMSE receiver of the tenant answers; past it the query ends out of resources (A700) asking to narrow it.",
	"worklist.charset":               "One of `ISO_IR 192` (UTF-8), `ISO_IR 100` and the other single-byte sets of PS3.3 C.12.1.1.2. The Specific Character Set worklist answers are written in; an answer whose names the set cannot hold is written in UTF-8 instead.",
	"mpps.keep":                      "A period. How long the record of a Modality Performed Procedure Step (its status, counts and archived UIDs) is kept after it ends, or after it was made for one that never ends.",
	"prepared.expire":                "A period. How long a patient or study prepared before its files arrive waits for the first of them; past it the record is removed and its labels are free again. A record already made keeps the expiry it was made with.",
	"prepared.max-waiting":           "A whole number from 1 to 1000000. The most prepared studies, and the most prepared patients, the tenant holds waiting for their files at once; one more is refused until files arrive for one, it expires or it is removed.",
	"receiver.allow-as-received":     "`true` or `false`. Whether a receiver of the tenant may archive what it receives without de-identifying it.",
	"receiver.bind-addresses":        "IP addresses separated by commas; the first is the default. Empty: listen on every address.",
	"receiver.header-limit":          "A size. The most memory a file's header may take, counted with a fixed cost for each element and item beside the values (about half a million elements by default, a header of many short elements counting many times its bytes; a binary value left in the file counts for its element only); a larger one is quarantined with its bytes kept, unless its outline (the top level and the first item of each sequence) fits and its receiver neither de-identifies nor routes, when it is archived.",
	"receiver.start-limit":           "A period. The longest a tenant's reception pipeline may take to start, which reconciles the incoming area with the database after a stop or a crash; a start that passes it is cut and tried again from its beginning, and the tenant's receivers refuse files as a temporary failure meanwhile, so nothing is lost.",
	"rejection.max-targets":          "A whole number. The most instances one rejection note (IHE IOCM) may name and still be applied; a longer note is archived as a document and its rejection is ignored, so a flood of references from a listed caller never becomes one unbounded delete.",
	"receiver.ports":                 "Ports and ranges separated by commas, such as `11112,11120-11129`. The ports a tenant's DIMSE receivers may use. Empty: no DIMSE receiver.",
	"scrub.archive-sample":           "A whole percentage. The share of the objects online on a storage of the archive tier whose bytes a scrub reads; the rest, and every object not online, are checked by presence only (size, and the store's own SHA-256 where it keeps one). A scrub never asks for a recall. Read at the start of each unit of a scrub.",
	"scrub.interval":                 "`0` for never, or a period. How often the server checks each of a tenant's storages by itself.",
	"scrub.rate":                     "A size, read each second. The most bytes a second a scrub reads from one storage.",
	"search.facet-rows":              "A whole number of rows. The most rows a search counts to answer how many match, or reads to give a facet: a count of a search that matches more answers \"at least\" this many, and a facet of one is refused. Narrow the search, or raise the bound at the cost of a slower count and facet.",
	"search.sort-rows":               "A whole number of rows. The most rows a search with an order may match when the database must sort them (any order but one field read from its index, with no condition or one comparing only that field): the first page of a search that matches more is refused. Narrow the search, sort by the field the condition names, or raise the bound at the cost of slower pages.",
	"sender.allow-plain-http":        "`true` or `false`. Whether a STOW-RS sender's URL may be plain http.",
	"sender.destinations":            "One line per destination: a host name, an address or a range, then optionally `ports=...` and the flags `private-address` and `link-local`. Empty: no sender can be added. The long form is on the settings page.",
	"deid.base-profile":              "Empty for none, or a profile version of the tenant as `name@version`, such as `research@2`. The tenant's base: the profile of every receiver that de-identifies, of every archive rule and of every destination of a rule set must be at least as strict as it (a rule that keeps what the base removes is refused with the loosening listed), and a reception runs the receiver's profile stacked over it. Refused to a masked key. `nopacs profile describe --effective` shows each element's winning layer.",
	"sender.max-associations":        "A whole number. The most associations (STOW-RS requests) all senders of all tenants hold open at once.",
	"sender.tenant-max-associations": "A whole number. The most associations one tenant's senders hold open at once.",
	"storage.directory-roots":        "One `name=path` per line. The roots directory storages may lie under. Empty: no directory storage.",
	"storage.reserve":                "One or two sizes or percentages, comma-separated, such as `10%,10GiB`; the larger applies. The free space kept on every disk or store data is written to.",
	"storage.s3-endpoints":           "One URL per line, optionally followed by `plain-http` and `private-address`. Empty: no S3 storage.",
	"webhook.allow-plain-http":       "`true` or `false`. Whether a webhook's URL may be plain http.",
	"webhook.destinations":           "One line per destination, in the form of `sender.destinations`: where a tenant's webhooks may deliver. Empty: no webhook can be made.",
	"retrieve.max-study-bytes":       "A size, such as `16GiB`. The most bytes a retrieve reads from a DICOMweb node for one study; a study larger fails with that reason.",
	"transfer.wait":                  "A period. How long a transfer between tenants may wait on refusals that pass by themselves (the target's receiver busy or over its quota, a tenant not ready); past it the transfer's job ends failed and the patient is free again.",
}

// settingBounds holds, for a setting with a range, four values: one just
// below the least it accepts, the least, the most, and one just above. The
// page prints the two inside values; the test checks all four against the
// setting's own rule, so the page cannot print a bound the program does not
// hold. An empty first or last value means there is nothing below or above.
var settingBounds = map[string][4]string{
	"mask.searches-per-hour":         {"0", "1", "100000", "100001"},
	"access.block-time":              {"0s", "1s", "7d", "8d"},
	"access.failure-limit":           {"0", "1", "10000", "10001"},
	"access.failure-window":          {"0s", "1s", "24h", "25h"},
	"audit.retention":                {"89d", "90d", "36500d", "36501d"},
	"audit.seal-interval":            {"59s", "1m", "1d", "25h"},
	"backup.interval":                {"23h", "1d", "365d", "366d"},
	"backup.keep":                    {"0", "1", "1000", "1001"},
	"backup.max-duration":            {"59s", "1m", "7d", "8d"},
	"correction.batch-max":           {"0", "1", "10000", "10001"},
	"deid.change-trial-studies":      {"0", "1", "200", "201"},
	"deid.list-cache-bytes":          {"63MiB", "64MiB", "16GiB", "17GiB"},
	"deid.memory":                    {"255MiB", "256MiB", "64GiB", "65GiB"},
	"deid.pixel-limit":               {"1023KiB", "1MiB", "64GiB", "65GiB"},
	"delete.grace":                   {"", "0d", "90d", "91d"},
	"events.retention":               {"23h", "1d", "3650d", "3651d"},
	"import.max-dir-entries":         {"999", "1000", "10000000", "10000001"},
	"import.max-units":               {"0", "1", "64", "65"},
	"import.server-max-units":        {"0", "1", "256", "257"},
	"job.failures-kept":              {"99", "100", "1000000", "1000001"},
	"job.send-batch-max":             {"0", "1", "100000", "100001"},
	"key.default-lifetime":           {"59m", "1h", "3650d", "3651d"},
	"key.expiry-warning":             {"59m", "1h", "365d", "366d"},
	"key.max-lifetime":               {"59m", "1h", "3650d", "3651d"},
	"key.request.lifetime":           {"59m", "1h", "7d", "8d"},
	"key.request.open":               {"0", "1", "100000", "100001"},
	"key.request.open-per-tenant":    {"0", "1", "100000", "100001"},
	"key.request.per-address":        {"0", "1", "1000", "1001"},
	"quarantine.warn-age":            {"23h", "1d", "3650d", "3651d"},
	"read.per-caller":                {"0", "1", "1024", "1025"},
	"read.per-server":                {"15", "16", "65536", "65537"},
	"receiver.header-limit":          {"1023KiB", "1MiB", "4GiB", "5GiB"},
	"receiver.start-limit":           {"59s", "1m", "24h", "25h"},
	"recall.wait":                    {"59m", "1h", "30d", "31d"},
	"rejection.max-targets":          {"0", "1", "100000", "100001"},
	"replica.lag-alert":              {"59s", "1m", "30d", "31d"},
	"replica.rate":                   {"1023KiB", "1MiB", "10GiB", "11GiB"},
	"replica.repair-lease":           {"29s", "30s", "1h", "61m"},
	"retention.max-clock-step":       {"59m", "1h", "30d", "31d"},
	"quota.instances":                {"0", "1", "4611686018427387904", "4611686018427387905"},
	"quota.warn":                     {"0%", "1%", "100%", "101%"},
	"retention.max-per-pass":         {"0", "1", "100000", "100001"},
	"retention.shorten-notice":       {"23h", "1d", "365d", "366d"},
	"scrub.archive-sample":           {"", "0%", "100%", "101%"},
	"scrub.interval":                 {"23h", "1d", "3650d", "3651d"},
	"scrub.rate":                     {"1023KiB", "1MiB", "64GiB", "65GiB"},
	"search.facet-rows":              {"999", "1000", "100000000", "100000001"},
	"search.sort-rows":               {"999", "1000", "10000000", "10000001"},
	"qr.max-matches":                 {"99", "100", "1000000", "1000001"},
	"qr.max-retrieves":               {"0", "1", "64", "65"},
	"transcode.max-bytes":            {"1023KiB", "1MiB", "64GiB", "65GiB"},
	"transcode.max-concurrent":       {"0", "1", "1024", "1025"},
	"qr.caller-associations":         {"0", "1", "64", "65"},
	"qr.caller-finds-per-minute":     {"0", "1", "10000", "10001"},
	"commitment.timeout":             {"59s", "1m", "7d", "8d"},
	"download.link-lifetime":         {"59s", "1m", "15m", "16m"},
	"download.package-lifetime":      {"59s", "1m", "30d", "31d"},
	"download.package-bytes":         {"1023KiB", "1MiB", "1PiB", "1025TiB"},
	"download.packages-per-key":      {"0", "1", "10000", "10001"},
	"download.prepared-bytes":        {"-1", "0", "1PiB", "1025TiB"},
	"dataset.members":                {"0", "1", "1000000", "1000001"},
	"dataset.snapshots":              {"0", "1", "100000", "100001"},
	"study-link.lifetime":            {"59s", "1m", "30d", "31d"},
	"study-link.per-key":             {"0", "1", "10000", "10001"},
	"worklist.keep":                  {"59m", "1h", "30d", "31d"},
	"worklist.expire":                {"23h", "1d", "90d", "91d"},
	"worklist.max-matches":           {"0", "1", "10000", "10001"},
	"mpps.keep":                      {"23h", "1d", "365d", "366d"},
	"prepared.expire":                {"23h", "1d", "3650d", "3651d"},
	"prepared.max-waiting":           {"0", "1", "1000000", "1000001"},
	"sender.max-associations":        {"0", "1", "1024", "1025"},
	"sender.tenant-max-associations": {"0", "1", "1024", "1025"},
	"retrieve.max-study-bytes":       {"1023KiB", "1MiB", "1TiB", "1025GiB"},
	"transfer.wait":                  {"59m", "1h", "30d", "31d"},
}

// scopeOf says where a setting may hold a value.
func scopeOf(d settings.Definition) string {
	switch {
	case d.TenantOnly:
		return "each tenant; no installation value"
	case d.TenantOverride && d.TenantSetByInstallation:
		return "the installation (every tenant's default) and each tenant"
	case d.TenantOverride:
		return "the installation, which each tenant may override"
	}
	return "the installation only"
}

// whoOf says who may set a setting.
func whoOf(d settings.Definition) string {
	if d.TenantOnly && !d.TenantSetByInstallation {
		return "the tenant's admin"
	}
	if d.TenantOverride && !d.TenantSetByInstallation {
		return "admin on the installation; the tenant's admin for the tenant's value"
	}
	return "admin on the installation"
}

// renderSettings writes the settings table from the built-in catalog.
func renderSettings(string) (string, error) {
	defs := settings.Builtin()
	slices.SortFunc(defs, func(a, b settings.Definition) int { return strings.Compare(a.Name, b.Name) })
	known := map[string]bool{}
	var b strings.Builder
	b.WriteString("Every setting the server knows, with its default, where it may hold a value, who may set it and\n" +
		"whether a change needs a restart. A setting is read with `nopacs setting get` or `list` and changed\n" +
		"with `nopacs setting set` and `unset` (`--tenant NAME` for a tenant's value). A period is a whole number\n" +
		"followed by `s`, `m`, `h`, `d` or `w` (a week), the same form every flag of the command line takes;\n" +
		"a size is a whole number of bytes, or a number followed by `KiB`, `MiB`,\n" +
		"`GiB`, `TiB` or `PiB`.\n\n" +
		"None of these needs a restart: each is read from the database when it is used, or kept for a few seconds.\n" +
		"When a change is seen, setting by setting, is on [the settings page](../operate/settings.md#which-changes-take-effect-without-a-restart).\n" +
		"The server's own flags and files (`--listen`, the key file, the data directory) are read once, at start.\n\n")
	b.WriteString("| Setting | Default | Holds a value for | Who may set it | Range | What it is | Restart |\n|---|---|---|---|---|---|---|\n")
	for _, d := range defs {
		known[d.Name] = true
		form, ok := settingForms[d.Name]
		if !ok {
			return "", fmt.Errorf("the setting %s has no text in settingForms", d.Name)
		}
		def := "empty"
		if d.Default != "" {
			def = "`" + d.Default + "`"
		}
		// The range is the catalog's own (settings.Definition.Min and Max);
		// settingBounds holds the values just outside it, which the test
		// checks against the setting's rule, so both must agree.
		rng := "-"
		r, ok := settingBounds[d.Name]
		switch {
		case ok != (d.Min != "" || d.Max != ""):
			return "", fmt.Errorf("the setting %s has a range in the catalog or in settingBounds, not in both", d.Name)
		case ok && (r[1] != d.Min || r[2] != d.Max):
			return "", fmt.Errorf("settingBounds gives %s the range %s to %s; the catalog says %s to %s", d.Name, r[1], r[2], d.Min, d.Max)
		case ok:
			rng = "`" + d.Min + "` to `" + d.Max + "`"
			if d.OffMeans != "" && d.Off != "" {
				rng = "`" + d.Off + "`, or " + rng
			}
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s | %s | no |\n", d.Name, def, cell(scopeOf(d)), cell(whoOf(d)), rng, cell(form))
	}
	for name := range settingForms {
		if !known[name] {
			return "", fmt.Errorf("settingForms has text for %s, which the catalog does not hold", name)
		}
	}
	for name := range settingBounds {
		if !known[name] {
			return "", fmt.Errorf("settingBounds has a range for %s, which the catalog does not hold", name)
		}
	}
	return b.String(), nil
}
