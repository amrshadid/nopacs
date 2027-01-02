// SPDX-License-Identifier: Apache-2.0

package obs

import "sort"

// FieldKind is what a log field's value is, from a closed list. A reader of
// the log (a person, a collector, a rule that masks a column) can decide how
// to treat a field from its kind alone, so a new key is written down with one
// of these before a line may carry it.
type FieldKind string

// The kinds of a log field's value.
const (
	// KindLabel is a name an administrator chose (a tenant, a storage, a
	// receiver) or an archive label of a patient, study or series, which the
	// archive made after de-identification or took from the sender.
	KindLabel FieldKind = "label"
	// KindID is an identifier the server made or read from its own records:
	// a job, a request, a key, an audit entry, a checksum.
	KindID FieldKind = "id"
	// KindCount is a whole number: a count of things, a size in bytes, a
	// sequence number, a port or a status code.
	KindCount FieldKind = "count"
	// KindDuration is a length of time.
	KindDuration FieldKind = "duration"
	// KindTime is a moment.
	KindTime FieldKind = "time"
	// KindProgramText is words the program wrote itself, from a fixed set or
	// built only from program text: never a value from a file or a person.
	KindProgramText FieldKind = "program text"
	// KindErrorText is the text of an error. It may quote a value that came
	// from a DICOM file or a person through a library's error, so a reader
	// treats it as the least trusted kind.
	KindErrorText FieldKind = "error text"
	// KindAddress is a network address, host name or application entity title
	// of a peer.
	KindAddress FieldKind = "address"
	// KindPeerUID is a unique identifier of the standard or of a vendor (a SOP
	// class) that a peer sent, kept only when it is written as one.
	KindPeerUID FieldKind = "peer uid"
	// KindPath is a path or a folder the installation was configured with, or
	// the server's own socket.
	KindPath FieldKind = "path"
	// KindBoolean is true or false.
	KindBoolean FieldKind = "boolean"
	// KindState is one word of a fixed set the program defines (a state, an
	// outcome, a kind of fault).
	KindState FieldKind = "state"
)

// Field is one attribute key a log line may carry: its name, what its value
// is and what it means. The log page of the reference is written from this
// table, and a test refuses a log call whose key is not in it.
type Field struct {
	// Key is the attribute's name in the line.
	Key string
	// Kind is what the value is.
	Kind FieldKind
	// Meaning says what the value tells a reader.
	Meaning string
}

// fields is the registry, kept sorted by key (a test refuses it unsorted). Two keys that mean the same thing
// are one key; a key that means two things is two.
var fields = []Field{
	{"abandoned", KindCount, "How many calls or requests were given up on at shutdown because they did not end in time."},
	{"address", KindAddress, "The network address a listener opened or a caller came from."},
	{"age_passed", KindBoolean, "Whether the oldest held item passed its age warning."},
	{"already_good", KindCount, "Objects a repair job found already good."},
	{"anchored_log", KindLabel, "The audit log whose checkpoint the other log keeps."},
	{"associations_refused", KindCount, "Associations refused while a storage switch paused writes."},
	{"attempt", KindCount, "How many times a step has been tried."},
	{"attempts", KindCount, "How many times a request has been tried."},
	{"attribute", KindLabel, "The keyword of an extra search attribute, or of the attribute a lookup was asked for."},
	{"audit_dropped", KindCount, "Audit entries of reads and refusals dropped during the server's life. An entry of repeated reads counts as all of them."},
	{"audit_dropped_records", KindCount, "Audit entries of allowed requests dropped because their queue was full or the server was closing. An entry of repeated reads counts as all of them."},
	{"audit_dropped_refusals", KindCount, "Audit entries of refusals dropped under load."},
	{"audit_dropped_writes", KindCount, "Audit entries the audit writer gave up on: the log did not answer, or the close deadline passed. An entry of repeated reads counts as all of them."},
	{"audit_entries", KindCount, "Audit entries still held when the audit writer's close deadline passed. An entry of repeated reads counts as all of them."},
	{"audit_failed", KindCount, "Audit entries a log refused, or that were not valid. An entry of repeated reads counts as all of them."},
	{"audit_id", KindID, "The identifier of an audit entry."},
	{"audit_written", KindCount, "Audit entries written during the server's life."},
	{"backup_file", KindID, "The name of a backup's file in the backup directory or bucket, which holds the installation's id and the time; never its directory or bucket."},
	{"backup_run", KindID, "The identifier of a backup's run into the backup directory or bucket: made from the time a scheduled one was due, or one of its own for a backup asked for."},
	{"bytes", KindCount, "The encoded size of a message, or the size of a scheduled backup, in bytes."},
	{"bytes_passed", KindBoolean, "Whether the bytes held passed their warning size."},
	{"caller", KindID, "Who made a request: the local operator or a key (local:USER or key:ID)."},
	{"calling_ae", KindAddress, "The application entity title a DICOM caller gave."},
	{"cause", KindErrorText, "The text of the error that ended a connection."},
	{"cert_file", KindPath, "The configured TLS certificate file."},
	{"checked", KindCount, "Series checked by a pass over the archive."},
	{"checkpoints", KindCount, "Audit checkpoints pruned by the audit retention."},
	{"clock_step", KindDuration, "How far the server's clock jumped."},
	{"code", KindState, "A short code word: an API status code of a request, or the code of a failure found."},
	{"correction", KindID, "The identifier of a correction."},
	{"corrections", KindCount, "How many corrections a step touched."},
	{"count", KindCount, "How many events or items a step handled."},
	{"destination", KindProgramText, "The log destination a line was lost from: file or syslog."},
	{"detail", KindErrorText, "A further reason: a fault detail from a peer, an object, or a program phrase."},
	{"digest", KindID, "The checksum of an audit checkpoint."},
	{"directory", KindProgramText, "How the local socket's folder is kept private."},
	{"disagreeing", KindCount, "Series whose stored metadata disagrees with the archive and was left as it is."},
	{"dropped", KindCount, "Lines, notices or entries dropped since the last report."},
	{"dropped_before", KindCount, "Notices dropped before the server stopped."},
	{"dropped_total", KindCount, "Entries dropped since the server started."},
	{"duration_ms", KindDuration, "How long a request took, in milliseconds."},
	{"edit", KindID, "The identifier of an edit of a correction."},
	{"ended", KindCount, "Requests that were ended."},
	{"entries", KindCount, "How many audit entries a step moved or dropped."},
	{"equal", KindBoolean, "Whether a rebuilt catalog equals the one in use."},
	{"error", KindErrorText, "The text of an error."},
	{"event", KindState, "The kind of an access event."},
	{"failure", KindState, "Why a caller was turned away."},
	{"failures", KindCount, "Failed deliveries of a webhook in a row."},
	{"fault", KindState, "The kind of failure a peer or a storage showed."},
	{"file", KindID, "The identifier of a quarantined file, or of a file in the incoming area."},
	{"files", KindCount, "How many files a step held, tried or needs."},
	{"files_needed", KindCount, "Open files every tenant's database could need at once."},
	{"files_per_tenant", KindCount, "Open files the busiest tenant's database could need."},
	{"finding", KindID, "The identifier of a finding of a scrub."},
	{"findings", KindCount, "How many findings were cleared."},
	{"found", KindState, "What a scrub found: the name of the difference."},
	{"from_seq", KindCount, "The first sequence number of a checkpointed audit range."},
	{"gave_up", KindBoolean, "Whether a repair job gave up."},
	{"have", KindBoolean, "Whether earlier settings are held and kept."},
	{"held", KindBoolean, "Whether a hold stopped the work, or how many files a profile held back."},
	{"held_to_seq", KindCount, "The last sequence number the other log holds a checkpoint for."},
	{"hold", KindID, "The identifier of a hold."},
	{"http_status", KindCount, "The HTTP status a request was answered with."},
	{"import_unit", KindID, "The identifier of a unit of an import."},
	{"import_waits", KindCount, "Files of the incoming area whose rows the database had lost, kept until their import job hands them in again."},
	{"in", KindProgramText, "The part of the program where a panic was recovered."},
	{"instances", KindCount, "How many instances a step handled."},
	{"job", KindID, "The identifier of a job."},
	{"jobs", KindCount, "How many jobs a step touched."},
	{"key_file", KindPath, "The configured TLS private key file."},
	{"key_id", KindID, "The identifier of a key, never its secret."},
	{"key_version", KindCount, "The version of the installation key a record was sealed with."},
	{"kind", KindState, "The kind of what the line is about: the kind of an error, a finding or a step."},
	{"lease", KindDuration, "A configured lease length."},
	{"left_out", KindCount, "Instances left out of a rebuilt catalog."},
	{"library_text", KindErrorText, "A line the DICOM library logged: its own message and attributes, as text. It may quote a value read from a file."},
	{"limit", KindCount, "A limit that was reached or is too low."},
	{"log", KindLabel, "The audit log a checkpoint pass works on."},
	{"lookups", KindCount, "Lookups a request answered."},
	{"manifest_written", KindBoolean, "Whether a series' metadata file was rewritten."},
	{"marks", KindCount, "Marks of a key's last use still held at close."},
	{"masked", KindBoolean, "Whether a key request asked for a masked key."},
	{"max_connections", KindCount, "The most network connections the server holds."},
	{"message", KindErrorText, "An error's message without its kind."},
	{"method", KindProgramText, "The API method or route a request called."},
	{"missing", KindCount, "Files the incoming area expected and did not find."},
	{"no_good_copy", KindCount, "Objects a repair job found no good copy of."},
	{"not_told", KindCount, "Notices not yet told to the installation's feed."},
	{"note", KindProgramText, "A fixed sentence that explains the line."},
	{"number", KindCount, "The number an extra search attribute holds."},
	{"objects", KindCount, "Objects a step removed or checked."},
	{"ord", KindCount, "The place of a member in a download package."},
	{"outcome", KindState, "How an audit entry or an object's repair ended."},
	{"package", KindID, "The identifier of a download package."},
	{"panic", KindErrorText, "The value a recovered panic carried."},
	{"panic_type", KindProgramText, "The Go type of a recovered panic's value."},
	{"part", KindProgramText, "Which part of the server a step closed."},
	{"pass", KindCount, "The number of the pass a step is in."},
	{"passes", KindCount, "How many passes were made."},
	{"path", KindPath, "The path of a request, or of the local socket."},
	{"patient", KindLabel, "The label of a patient in the archive."},
	{"patients", KindCount, "How many patients a lookup answered."},
	{"pause", KindDuration, "How long writes were paused."},
	{"paused_at", KindTime, "When retention was paused."},
	{"peer_check", KindProgramText, "The operating system facility the local socket uses to learn who connects."},
	{"peer_user", KindID, "The operating system user id of a local socket connection that was closed."},
	{"port", KindCount, "A TCP port a receiver listens on."},
	{"primary", KindLabel, "The storage that is the primary."},
	{"processing", KindCount, "Files of an import still being processed."},
	{"profile", KindLabel, "The name of a de-identification profile."},
	{"purge_versions_now", KindBoolean, "The storage's current setting of purging old versions."},
	{"purge_versions_recorded", KindBoolean, "The setting of purging old versions when the delete was made."},
	{"reason", KindErrorText, "Why something happened or failed: program text, or an error's text."},
	{"receiver", KindLabel, "The name of a receiver."},
	{"reception", KindID, "The identifier of a reception."},
	{"rechecked", KindCount, "Files of the incoming area checked again."},
	{"record", KindID, "The identifier of a record."},
	{"records", KindCount, "How many records a step handled."},
	{"refusal", KindState, "Why a storage switch was refused."},
	{"refused", KindCount, "Files a receiver refused."},
	{"rejection", KindID, "The identifier of a rejection."},
	{"remote", KindAddress, "The network address of a caller."},
	{"removed", KindCount, "Files or objects removed."},
	{"renamed", KindCount, "Files renamed."},
	{"repaired", KindCount, "Objects a repair job put right."},
	{"replica", KindLabel, "The name of a replica."},
	{"request_id", KindID, "The identifier of a request, the same one the caller is given."},
	{"requests_cut_short", KindCount, "Requests cut short when a receiver stopped."},
	{"retry", KindCount, "Objects a repair job will try again."},
	{"retry_at", KindTime, "When a step is tried again."},
	{"retry_in", KindDuration, "How long until a step is tried again."},
	{"role", KindState, "The role a key holds."},
	{"root", KindPath, "The configured folder an import reads."},
	{"rule", KindLabel, "The name of a rule: an access rule or a retention rule."},
	{"segment_fault", KindState, "How an entry's name breaks the rule of a path segment."},
	{"sender", KindLabel, "The name of a sender."},
	{"series", KindLabel, "The label of a series in the archive."},
	{"series_done", KindCount, "Series a pass finished."},
	{"series_drained", KindCount, "Series drained while a storage switch ran."},
	{"series_filled", KindCount, "Series whose header values were filled in."},
	{"signal", KindState, "The operating system signal that stops the server."},
	{"sop_classes", KindPeerUID, "The SOP classes a caller turned away for having no acceptable context proposed, the first 16, separated by commas; empty for any other failure."},
	{"stack", KindProgramText, "The stack of a goroutine that panicked."},
	{"state", KindState, "A state: of a job, a receiver, a sender, a webhook or a backup's run into the backup directory or bucket."},
	{"status", KindCount, "The status number a node answered with."},
	{"step", KindProgramText, "The database step that failed."},
	{"storage", KindLabel, "The name of a storage."},
	{"stored", KindCount, "Files a receiver stored."},
	{"stores_cut_short", KindCount, "Stores cut short when a receiver stopped."},
	{"strangers", KindCount, "Files in the incoming area that nothing explains."},
	{"study", KindLabel, "The label of a study in the archive."},
	{"switch", KindID, "The identifier of a storage switch."},
	{"tables_differing", KindCount, "Tables that differ between a rebuilt catalog and the one in use."},
	{"taken_in", KindCount, "Files of the incoming area whose rows the database had lost, taken in again."},
	{"targets", KindCount, "Targets a rejection ended."},
	{"temp", KindCount, "Temporary files removed from the incoming area."},
	{"tenant", KindLabel, "The name of a tenant."},
	{"tenants", KindCount, "How many tenants a step touched."},
	{"tls", KindBoolean, "Whether a listener uses TLS."},
	{"to_seq", KindCount, "The last sequence number of a checkpointed audit range."},
	{"transfer_syntax", KindID, "The transfer syntax UID of a frame that could not be decoded."},
	{"try", KindCount, "The number of the try a retrieve is in."},
	{"type", KindState, "The type of an event."},
	{"unit", KindID, "The identifier of a unit of work."},
	{"units", KindCount, "How many units a step handled."},
	{"until", KindTime, "Until when an access event holds."},
	{"wait", KindDuration, "How long a step waits before it is tried again."},
	{"waiting_for_frame_tables", KindCount, "Series whose metadata waits for frame tables."},
	{"waiting_for_upgrade", KindCount, "Series whose metadata waits for the rewrite to the current form before it is given its defacing record."},
	{"webhook", KindLabel, "The name of a webhook."},
	{"work", KindProgramText, "Which background work a step is."},
	{"write", KindProgramText, "Which write of a unit a line is about."},
}

// Fields returns every attribute key a log line may carry, sorted by key. The
// caller may change the slice.
func Fields() []Field {
	return append([]Field(nil), fields...)
}

// LookupField returns the registry's entry for key.
func LookupField(key string) (Field, bool) {
	i := sort.Search(len(fields), func(i int) bool { return fields[i].Key >= key })
	if i < len(fields) && fields[i].Key == key {
		return fields[i], true
	}
	return Field{}, false
}
