// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Report is what a restore did and what it could not bring back.
type Report struct {
	// Installation is the restored installation's id.
	Installation string
	// ReconcileOnly says no backup was loaded: the databases are those the
	// site restored by its own point-in-time recovery, each reconciled from
	// the newest rows it holds (ReconcileOnly). BackupTime is then zero.
	ReconcileOnly bool
	// Stopped says the run ended in an error, set by whoever prints the
	// report of a failed run: Print then says it did not finish and what it
	// had done, never that the installation was restored, so an operator
	// who reads the report and not the last line does not start a server
	// on a data directory the restore left half written.
	Stopped bool
	// BackupTime is when the backup was made.
	BackupTime time.Time
	// Sections are the databases restored, the master first.
	Sections []Section
	// Relocated are the places the run read at a copy given instead of the
	// place the databases named (Relocation), in the order given.
	Relocated []Relocated
	// KeysSuspended counts the keys suspended.
	KeysSuspended int64
	// ScheduleOff is the backup.interval the run set to 0; "0" when it was 0
	// already and backup.directory is set, as after an earlier restore; ""
	// when neither was set (stopSchedule).
	ScheduleOff string
	// Tenants are each tenant's reconcile, in order of name.
	Tenants []TenantResult
}

// TenantResult is one tenant's reconcile.
type TenantResult struct {
	// Tenant is its name.
	Tenant string
	// Stopped says the run stopped on this tenant: what the result holds is
	// what had been done when it stopped, and the run's error says why. A
	// report printed never says such a tenant was reconciled or fenced.
	Stopped bool
	// Fenced is why the tenant was not reconciled: an owner record on one
	// of its storages names another installation, which writes it now. A
	// restore and a reconcile in place leave such a tenant fenced (read
	// only, serving no data) in the master, its storages as they were;
	// empty for a tenant reconciled.
	Fenced string
	// QuarantineMarked counts the quarantined files held whose bytes were
	// kept, marked incoming lost (tenant.Restoring.MarkQuarantineLost).
	QuarantineMarked int64
	// StudyLinksEnded and PackageLinksEnded count the open links revoked,
	// since one revoked after the recovery point would open again
	// (tenant.Restoring.EndOpenLinks).
	StudyLinksEnded, PackageLinksEnded int64
	// Owners are the owner generations taken, by storage.
	Owners []Owner
	// Added, Moved, Disagreed and Series count the correction records
	// adopted (tenant.Adopted); Records counts every record read.
	Added, Moved, Disagreed, Series, Records int
	// Held counts the deletes the backup holds committed that the restore
	// kept, each now unresolved until an admin confirms it
	// (tenant.Restoring.HoldCommittedDeletes).
	Held int64
	// Disagreements are the ids of the first records that disagree with the
	// backup's rows (at most maxDisagreements).
	Disagreements []string
	// Unauthenticated counts the records whose MAC is missing or does not
	// verify under the key file for the tenant: each was treated as if it
	// were not there, neither adopted nor applied by the rebuild. It is
	// counted in Records.
	Unauthenticated int
	// UnauthenticatedIDs are the operation ids, by their keys, of the first
	// of them (at most maxDisagreements).
	UnauthenticatedIDs []string
	// Rebuild is the rebuild job that made the catalog again, and Tallies
	// what it counted.
	Rebuild tenant.Job
	Tallies []tenant.JobTally
	// Relinked counts the rows a delete in its grace period hid that were
	// pointed at their parents' new ids (tenant.Restoring.RelinkHidden).
	Relinked int64
	// HoldsAdopted are the ids of the holds made active again from their
	// records found active on the storages with no row: holds placed after
	// the recovery point (holds.Adopt).
	HoldsAdopted []string
	// HoldsRefused counts the hold records that make no hold: their MAC
	// does not verify for the tenant under the key file, or they are not in
	// their form; HoldsRefusedRecords names the first of them (at most
	// maxDisagreements), as "<storage>: <key>".
	HoldsRefused        int
	HoldsRefusedRecords []string
	// HoldsRewritten counts, on an import, the hold records written again
	// on the tenant's storages under this installation's key (rewriteHolds).
	HoldsRewritten int
	// Loss is what could not be brought back.
	Loss TenantLoss
	// Credentials are the TLS files its receivers and senders name that the
	// data directory restored into lacks: a backup holds none of them.
	Credentials []Credential
	// IdentifyingRules are the naming rules that put a value identifying a
	// person into labels (identifyingRules). A restore brings a rule back
	// without judging it again.
	IdentifyingRules []IdentifyingRule
	// Objects is what the check of every object the rebuilt catalog names
	// found on the storages (checkObjects).
	Objects ObjectCheck
}

// Print writes what the restore did and, per scope, what it could not
// bring back, in plain words for the person who ran it. Every name and id
// read from the backup or a storage is printed with its control and format
// characters replaced (output.Clean), so a crafted name cannot move the
// cursor or pass one line off as another.
func (r Report) Print(w io.Writer) error {
	var b strings.Builder
	c := output.Clean
	ts := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	// src names where the rows came from: a backup's file, or the databases
	// a site restored by its own point-in-time recovery.
	src := "the backup"
	switch {
	case r.Stopped && r.ReconcileOnly:
		fmt.Fprintf(&b, "The reconcile of installation %s with its storages did NOT finish; the reason follows this report.\n"+
			"What it had done when it stopped:\n\n", c(r.Installation))
	case r.Stopped:
		fmt.Fprintf(&b, "The restore of installation %s from a backup made at %s did NOT finish; the reason follows this report.\n"+
			"What it had done when it stopped:\n\n", c(r.Installation), ts(r.BackupTime))
	}
	if r.ReconcileOnly {
		src = "the restored database"
		if !r.Stopped {
			fmt.Fprintf(&b, "Reconciled installation %s, whose databases the site restored by its own point-in-time recovery,\n"+
				"with its storages. No backup was read: each database's recovery point is the newest rows it holds.\n\n", c(r.Installation))
		}
		b.WriteString("What the restored databases hold:\n")
		for _, s := range r.Sections {
			name := "master"
			if s.Tenant == "" {
				fmt.Fprintf(&b, "  %-24s %d tables, %d rows (schema version %d)\n", name, s.Tables, s.Rows, s.Point.SchemaVersion)
				continue
			}
			name = "tenant " + c(s.Tenant)
			fmt.Fprintf(&b, "  %-24s %d tables, %d rows (schema version %d); newest correction %s, newest reception %s\n", name, s.Tables, s.Rows,
				s.Point.SchemaVersion, orNone(c(s.Point.LastCorrection)), orNone(c(s.Point.LastReception)))
		}
	} else {
		if r.Stopped {
			b.WriteString("The databases in the backup, each as of its recovery point:\n")
		} else {
			fmt.Fprintf(&b, "Restored installation %s from a backup made at %s.\n\n", c(r.Installation), ts(r.BackupTime))
			b.WriteString("What came back, each database as of its recovery point:\n")
		}
		for _, s := range r.Sections {
			name := "master"
			if s.Tenant != "" {
				name = "tenant " + c(s.Tenant)
			}
			fmt.Fprintf(&b, "  %-24s as of %s: %d tables, %d rows (schema version %d)\n", name, ts(s.Point.SnapshotTime), s.Tables, s.Rows,
				s.Point.SchemaVersion)
		}
	}
	if len(r.Relocated) > 0 {
		b.WriteString("\nStorages read at the copies given, not where the databases named them (and read there from now on):\n")
		for _, x := range r.Relocated {
			fmt.Fprintf(&b, "  %s %s: %s (was %s)\n", x.What, c(x.Name), c(x.To), orNone(c(x.From)))
		}
	}
	since := "after the backup"
	if r.ReconcileOnly {
		since = "after the recovery point"
	}
	if r.Stopped {
		fmt.Fprintf(&b, "\nKeys: %d suspended before it stopped.\n", r.KeysSuspended)
	} else {
		fmt.Fprintf(&b, "\nKeys: all %d suspended. A key revoked, or a grant removed, %s would otherwise work\n", r.KeysSuspended, since)
		b.WriteString("again. Each stays refused until the local operator, on this machine's socket, reviews the keys\n")
		b.WriteString("(nopacs key list) and reinstates those that should work (nopacs key reinstate ID... or --all).\n")
	}
	if r.ScheduleOff == scheduleWasOff {
		b.WriteString("\nScheduled backups: OFF, though backup.directory names a directory: backup.interval was 0 already, as an earlier\n" +
			"restore or reconcile leaves it.\n")
	} else if r.ScheduleOff != "" {
		fmt.Fprintf(&b, "\nScheduled backups: turned OFF; one was made every %s. This installation has the id and the record of backups\n"+
			"of the one it was restored from: writing into the same directory, it would remove that one's backups.\n", c(r.ScheduleOff))
	}
	for _, t := range r.Tenants {
		fmt.Fprintf(&b, "\nTenant %s:\n", c(t.Tenant))
		if t.Stopped {
			// Nothing of a tenant the run stopped on is said to be done: an
			// operator reading only this part would take it for restored.
			b.WriteString("  STOPPED here; the reason follows this report. This tenant is not reconciled.\n")
			for _, o := range t.Owners {
				fmt.Fprintf(&b, "  its storage %s's owner record was already taken, at owner generation %d\n", c(o.Storage), o.Generation)
			}
			continue
		}
		if t.Fenced != "" {
			// The reason says what to do: leave the storage to the
			// installation that writes it, --take-over only for a stale claim.
			fmt.Fprintf(&b, "  NOT reconciled, and left fenced (read only, serving no data): %s.\n"+
				"    Its rows are as %s holds them; nothing was written to its storages.\n", strings.TrimSuffix(c(t.Fenced), "."), src)
			continue
		}
		for _, o := range t.Owners {
			fmt.Fprintf(&b, "  storage %s taken over at owner generation %d\n", c(o.Storage), o.Generation)
		}
		fmt.Fprintf(&b, "  correction records read: %d\n", t.Records)
		if t.Added > 0 {
			fmt.Fprintf(&b, "    %d with no row in %s: each made a correction as its record says (a delete abandoned\n"+
				"      or undone shows its data; any other holds its data hidden, and its arrivals held, unresolved until an\n"+
				"      admin undoes or purges it: a record is not trusted to have purged anything)\n", t.Added, src)
		}
		if t.Moved > 0 {
			fmt.Fprintf(&b, "    %d whose row %s holds behind its record: each row was moved to the state its record says\n"+
				"      (one prepared before its request was answered and published since is unresolved, its purge left to\n"+
				"      an admin; a delete undone since is undone, its data shown)\n", t.Moved, src)
		}
		if t.Held > 0 {
			fmt.Fprintf(&b, "  %d deletes %s holds committed are kept, each unresolved: none is purged until an admin\n"+
				"    confirms it, since an undo made %s whose record was not rewritten cannot be told\n"+
				"    apart. Review each (nopacs correction list <tenant> --kind delete); undo one that was undone\n"+
				"    (nopacs correction undo), or confirm one by purging it now (nopacs correction purge)\n", t.Held, src, since)
		}
		if t.Disagreed > 0 {
			fmt.Fprintf(&b, "    %d that disagree with %s's row: the row was kept as %s holds it, and the\n"+
				"      server writes those records again from it at its start: %s", t.Disagreed, src, src, strings.Join(cleanAll(t.Disagreements), ", "))
			if t.Disagreed > len(t.Disagreements) {
				fmt.Fprintf(&b, " and %d more", t.Disagreed-len(t.Disagreements))
			}
			b.WriteString("\n")
		}
		if t.Unauthenticated > 0 {
			fmt.Fprintf(&b, "    %d that do not verify under this key file for this tenant (no MAC, or a wrong one): each was\n"+
				"      written by someone else or changed since, and was treated as if it were not there: %s",
				t.Unauthenticated, strings.Join(cleanAll(t.UnauthenticatedIDs), ", "))
			if t.Unauthenticated > len(t.UnauthenticatedIDs) {
				fmt.Fprintf(&b, " and %d more", t.Unauthenticated-len(t.UnauthenticatedIDs))
			}
			b.WriteString("\n")
		}
		if len(t.HoldsAdopted) > 0 {
			fmt.Fprintf(&b, "  %d holds found active on the storages with no row in %s, each placed after its recovery point,\n"+
				"    are active again (their reason is not on a storage: only its digest): %s\n", len(t.HoldsAdopted), src,
				strings.Join(cleanAll(t.HoldsAdopted), ", "))
		}
		if t.HoldsRefused > 0 {
			fmt.Fprintf(&b, "  %d hold records do not verify under this key file for this tenant, or are not in their form: each\n"+
				"    makes no hold: %s", t.HoldsRefused, strings.Join(cleanAll(t.HoldsRefusedRecords), ", "))
			if t.HoldsRefused > len(t.HoldsRefusedRecords) {
				fmt.Fprintf(&b, " and %d more", t.HoldsRefused-len(t.HoldsRefusedRecords))
			}
			b.WriteString("\n")
		}
		if t.Rebuild.ID != "" {
			fmt.Fprintf(&b, "  catalog rebuilt from the storages by job %s (%s)", c(t.Rebuild.ID), c(string(t.Rebuild.State)))
			var left []string
			for _, x := range t.Tallies {
				if strings.HasPrefix(x.Key, "left_out|") || x.Key == tenant.TallyUnresolvedCorrection || x.Key == tenant.TallyUnauthenticatedCorrection {
					left = append(left, fmt.Sprintf("%s %d", c(x.Key), x.Count))
				}
			}
			if len(left) > 0 {
				fmt.Fprintf(&b, "; %s", strings.Join(left, ", "))
			}
			b.WriteString("\n")
		}
		b.WriteString(t.LinksText())
		b.WriteString(identifyingText(t.Tenant, t.IdentifyingRules))
		b.WriteString(objectsText(t.Tenant, t.Objects))
		b.WriteString("  lost:\n")
		b.WriteString("    configuration changed after its recovery point (the storages show only what corrections did)\n")
		if len(t.Loss.Receptions) == 0 {
			b.WriteString("    receptions: none was unfinished at the recovery point\n")
		}
		for _, x := range t.Loss.Receptions {
			fmt.Fprintf(&b, "    receiver %s: %d receptions unfinished, %d files (%d bytes) acknowledged and not archived;\n"+
				"      they were in incoming at the recovery point and are not taken back: the sender must send them again\n",
				c(x.Receiver), x.Receptions, x.Files, x.Bytes)
		}
		if r.ReconcileOnly {
			fmt.Fprintf(&b, "    quarantine: %d held files (%d bytes) whose bytes were in incoming; %d of them marked incoming lost,\n"+
				"      their bytes missing there or not the recorded ones; the others' are there whole and can still be released\n",
				t.Loss.QuarantineFiles, t.Loss.QuarantineBytes, t.QuarantineMarked)
		} else {
			fmt.Fprintf(&b, "    quarantine: %d held files (%d bytes) whose bytes were in incoming; their records came back,\n"+
				"      %d of them marked incoming lost\n", t.Loss.QuarantineFiles, t.Loss.QuarantineBytes, t.QuarantineMarked)
		}
		b.WriteString("    events after its recovery point; the feed begins a new history, which tells every consumer\n")
		b.WriteString(CredentialsText(t.Credentials))
	}
	switch {
	case r.Stopped:
		// Its own audit entry is written only once every tenant is reconciled.
	case r.ReconcileOnly:
		b.WriteString("\nAudit entries written after each recovery point are gone; the reconcile's own entry is in the master's log.\n")
	default:
		b.WriteString("\nAudit entries written after each recovery point are gone; the restore's own entry is in the master's log.\n")
		b.WriteString("The network listener's certificate and key are files named when the server starts, not in a backup:\n" +
			"give them again if they were in the data directory.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// LinksText returns the line that says which open links were ended, "" when
// none was open.
func (t TenantResult) LinksText() string {
	if t.StudyLinksEnded == 0 && t.PackageLinksEnded == 0 {
		return ""
	}
	return fmt.Sprintf("  links to outsiders: %d study links and %d download package links were open and are revoked, since one revoked\n"+
		"    after the recovery point would open again: make again those that are needed\n", t.StudyLinksEnded, t.PackageLinksEnded)
}

// objectsText returns the lines that say what the check of the tenant's
// objects found (ObjectCheck): each object wrong by its series' labels and
// its finding's id, never its key, which holds a SOP Instance UID as
// received.
func objectsText(tenantName string, o ObjectCheck) string {
	var b strings.Builder
	c := output.Clean
	scrub := "nopacs job scrub " + c(tenantName)
	switch {
	case o.Skipped:
		fmt.Fprintf(&b, "  objects: NOT checked (--skip-object-check): the catalog may count objects its storages no longer hold;\n"+
			"    run %s once the server runs\n", scrub)
		return b.String()
	case o.NotMade != "":
		fmt.Fprintf(&b, "  objects: not checked: %s\n", c(o.NotMade))
		return b.String()
	}
	reads := "their bytes, and the replicas' copies, are a scrub's to read: " + scrub
	if o.Scrub != "" {
		reads = "their bytes, and the replicas' copies, are read by scrub job " + c(o.Scrub) + ", queued to run when the server starts"
	}
	if o.Whole() {
		fmt.Fprintf(&b, "  objects: all %d the catalog names are on their storages at their recorded size (each asked by size\n"+
			"    on the storage its reads go to, not read; %s)\n", o.Checked, reads)
		return b.String()
	}
	fmt.Fprintf(&b, "  objects: %d checked, asked by size on the storage each one's reads go to; %d MISSING from their storages,\n"+
		"    %d NOT at their recorded size, %d NOT answered by their storage, %d the catalog counts NOT reached\n",
		o.Checked, o.Missing, o.WrongSize, o.Unanswered, o.NotChecked)
	list := func(kind string, at []ObjectAt, n int64) {
		for _, x := range at {
			fmt.Fprintf(&b, "    %-10s storage %s, series %s/%s/%s", kind, c(x.Storage), c(x.Path.Patient), c(x.Path.Study), c(x.Path.Series))
			if x.Finding != "" {
				fmt.Fprintf(&b, ", finding %s", c(x.Finding))
			}
			b.WriteString("\n")
		}
		if n > int64(len(at)) {
			fmt.Fprintf(&b, "    and %d more %s\n", n-int64(len(at)), kind)
		}
	}
	if o.Bad() > 0 {
		fmt.Fprintf(&b, "    Each missing or wrong is recorded as a scrub finding of job %s that marks its instance, so every read\n"+
			"    of it answers data loss:\n", c(o.Job))
		list("missing", o.MissingAt, o.Missing)
		list("wrong size", o.WrongSizeAt, o.WrongSize)
		fmt.Fprintf(&b, "    Every one: nopacs job findings %s. Put each object back from another copy of the storage, then run\n"+
			"    %s, which reads every object's bytes and clears what it reads good; or accept them lost.\n", c(tenantName), scrub)
	}
	if o.Unanswered > 0 {
		b.WriteString("    Not answered (the storage did not open, or did not answer for the object): nothing is known of them;\n" +
			"    in the series:\n")
		list("unanswered", o.UnansweredAt, int64(len(o.UnansweredAt)))
	}
	if o.NotChecked > 0 {
		b.WriteString("    Not reached: held, on the clock of the installation that archived them, after this machine's clock\n" +
			"    began the check (this machine's clock is behind that one's).\n")
	}
	fmt.Fprintf(&b, "    %s.\n", strings.ToUpper(reads[:1])+reads[1:])
	return b.String()
}

// CredentialsText returns the lines that name the TLS files a tenant's
// receivers and senders name that the data directory lacks, by name only,
// or "" when none is missing: a backup or an export holds none, and a
// receiver without its files does not listen, a sender cannot connect.
func CredentialsText(creds []Credential) string {
	if len(creds) == 0 {
		return ""
	}
	var b strings.Builder
	c := output.Clean
	fmt.Fprintf(&b, "  external credentials to re-enter: files kept in the data directory, never in a backup; put each in %s\n", c(creds[0].Dir))
	for _, x := range creds {
		fmt.Fprintf(&b, "    %s %s: %s\n", x.Kind, c(x.Name), strings.Join(cleanAll(x.Files), ", "))
	}
	return b.String()
}

// orNone returns s, or "none" when it is empty.
func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// cleanAll returns each of s cleaned (output.Clean).
func cleanAll(s []string) []string {
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = output.Clean(x)
	}
	return out
}
