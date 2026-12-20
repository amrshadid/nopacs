// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/auditmsg"
	"github.com/amrshadid/nopacs/internal/cli/auditexport"
	"github.com/amrshadid/nopacs/internal/cli/newfile"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// logText names the log a scope reads, for a person.
func logText(tenant string) string {
	if tenant == "" {
		return "the installation's audit log"
	}
	return "the audit log of tenant " + output.Clean(tenant)
}

// problemKey identifies a problem, so one a later call of a verification
// in several calls finds again (the anchors and the values kept outside are
// checked by each call) is shown once.
type problemKey struct {
	kind   v1.AuditVerifyProblemKind
	seq    int64
	detail string
}

// newAuditVerify builds "audit verify".
func (a *app) newAuditVerify() *cobra.Command {
	var tenant, expectDigest string
	var from, to, expectSeq int64
	cmd := &cobra.Command{
		Use:   "verify [--tenant NAME] [--from-seq SEQ] [--to-seq SEQ] [--expect-seq N] [--expect-digest HEX]",
		Short: "Recompute an audit log's hash chain and check its signed checkpoints",
		Long: `Have the server recompute the hash chain of the installation's audit log, or
with --tenant of that tenant's, check each signed checkpoint against it with the
public keys derived from the installation key file, and check the anchors the
other logs keep of it. The server verifies at most a million entries or ten
thousand checkpoints a call, and stops early when its deadline is near; the
command calls again from where the last call stopped until the range is done. Entries are named by their seq, their place in the chain, from 1.

--expect-seq and --expect-digest are values kept outside the installation from
an earlier export or verification: the last sealed seq, and a checkpoint's
digest. A log taken back with its database is consistent and passes everything
else; only these show it.

A log with a problem is a result, not an error: each problem is listed with
its kind and seq, and the command exits 1 so a script sees it.`,
		Example: `  nopacs audit verify
  nopacs audit verify --tenant lab1 --expect-seq 120344
  nopacs audit verify --from-seq 5000 --to-seq 9000 --json`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			tenant, err := a.defaultTenant(cmd, tenant)
			if err != nil {
				return err
			}
			req := &v1.VerifyAuditRequest{Scope: optionalScope(tenant), FromSeq: from}
			if cmd.Flags().Changed("to-seq") {
				req.ToSeq = &to
			}
			if cmd.Flags().Changed("expect-seq") {
				req.ExpectedMinSeq = &expectSeq
			}
			if expectDigest != "" {
				d, err := hex.DecodeString(expectDigest)
				if err != nil || len(d) != 32 {
					return fault.New(fault.Invalid, "--expect-digest is a checkpoint's digest: 64 hexadecimal digits")
				}
				req.ExpectedCheckpointDigest = d
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			total := &v1.VerifyAuditResponse{Intact: true}
			seen := map[problemKey]bool{}
			for {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.VerifyAuditResponse, error) {
					return c.AuditSeal.VerifyAudit(ctx, req)
				})
				if err != nil {
					return err
				}
				total.Intact = total.Intact && res.GetIntact()
				total.EntriesChecked += res.GetEntriesChecked()
				total.CheckpointsChecked += res.GetCheckpointsChecked()
				total.UnsealedEntries, total.LastCheckpoint = res.GetUnsealedEntries(), res.GetLastCheckpoint()
				for _, p := range res.GetProblems() {
					k := problemKey{p.GetKind(), p.GetSeq(), p.GetDetail()}
					if !seen[k] && len(total.Problems) < 1000 {
						seen[k] = true
						total.Problems = append(total.Problems, p)
					}
				}
				next := res.GetNextSeq()
				if next == 0 {
					break
				}
				if next <= req.GetFromSeq() {
					return fault.New(fault.Internal, "the server answered a next seq that does not go forward")
				}
				req.FromSeq = next
			}
			if err := messageOut(a, total, func(w io.Writer) error { return a.verifyTable(w, tenant, total) }); err != nil {
				return err
			}
			if !total.GetIntact() {
				return fault.New(fault.Internal, fmt.Sprintf("%s did not verify: %d problems", logText(tenant), len(total.GetProblems())))
			}
			return nil
		}),
	}
	cmd.Flags().StringVar(&tenant, "tenant", "", "verify this tenant's log (default: the installation's log)")
	addInstallationFlag(cmd)
	cmd.Flags().Int64Var(&from, "from-seq", 0, "the first seq to verify; moved back to the start of the checkpoint that covers it (default: the first)")
	cmd.Flags().Int64Var(&to, "to-seq", 0, "the last seq to verify (default: the last sealed entry)")
	cmd.Flags().Int64Var(&expectSeq, "expect-seq", 0, "a seq the log is known to have reached, kept outside the installation")
	cmd.Flags().StringVar(&expectDigest, "expect-digest", "", "the digest of a checkpoint known to be in the log, in hexadecimal, kept outside the installation")
	a.renameFlags(cmd, "from", "from-seq", "to", "to-seq")
	return cmd
}

// verifyTable writes what a verification found, for a person.
func (a *app) verifyTable(w io.Writer, tenant string, r *v1.VerifyAuditResponse) error {
	pairs := []output.Pair{
		{Label: "Log", Value: logText(tenant)},
		{Label: "Status", Value: output.AuditStatus(r)},
		{Label: "Checked", Value: nounCount(r.GetEntriesChecked(), "entry", "entries") + ", " + nounCount(r.GetCheckpointsChecked(), "checkpoint", "checkpoints")},
	}
	// Entries waiting for a seal are covered by no verification; the line
	// is only worth a person's attention when there are some.
	if n := r.GetUnsealedEntries(); n > 0 {
		pairs = append(pairs, output.Pair{Label: "Unsealed", Value: fmt.Sprintf("%d (sealed at the next pass; no verification covers them)", n)})
	}
	if lc := r.GetLastCheckpoint(); lc != nil {
		pairs = append(pairs,
			output.Pair{Label: "Last checkpoint", Value: fmt.Sprintf("seq %d to %d, %s", lc.GetFromSeq(), lc.GetToSeq(), a.when(lc.GetTime()))},
			output.Pair{Label: "Its digest", Value: hex.EncodeToString(lc.GetDigest())})
	} else {
		pairs = append(pairs, output.Pair{Label: "Last checkpoint", Value: "none: the log was never sealed"})
	}
	if err := output.Details(w, a.style(), pairs); err != nil {
		return err
	}
	if len(r.GetProblems()) == 0 {
		return nil
	}
	rows := make([][]string, 0, len(r.GetProblems()))
	for _, p := range r.GetProblems() {
		at := "-"
		if p.GetSeq() > 0 {
			at = strconv.FormatInt(p.GetSeq(), 10)
		}
		rows = append(rows, []string{output.AuditProblem(p.GetKind()), at, a.whenOr(p.GetTime(), "-"), p.GetDetail()})
	}
	if _, err := io.WriteString(w, "\n"); err != nil {
		return err
	}
	return output.Table(w, a.style(), []string{"PROBLEM", "SEQ", "TIME", "DETAIL"}, rows)
}

// newAuditCheckpoints builds "audit checkpoints".
func (a *app) newAuditCheckpoints() *cobra.Command {
	var tenant string
	var l listFlags
	cmd := &cobra.Command{
		Use:   "checkpoints [--tenant NAME]",
		Short: "List an audit log's signed checkpoints, newest first",
		Long: `List the signed checkpoints of the installation's audit log, or with --tenant
of that tenant's, newest first: the range of seq each seals, when, the version of
the installation key that signed it, whether retention pruned its entries, and
its digest, which the next checkpoint names and which can be kept outside the
installation for audit verify --expect-digest.`,
		Example: `  nopacs audit checkpoints --limit 5
  nopacs audit checkpoints --tenant lab1 --all --json`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			if err := l.check(); err != nil {
				return err
			}
			tenant, err := a.defaultTenant(cmd, tenant)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			cps, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.AuditCheckpoint, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListAuditCheckpointsResponse, error) {
					return c.AuditSeal.ListAuditCheckpoints(ctx, &v1.ListAuditCheckpointsRequest{Scope: optionalScope(tenant), PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetCheckpoints(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "checkpoints", cps, more, func() error {
				rows := make([][]string, 0, len(cps))
				for _, cp := range cps {
					pruned := "no"
					if cp.GetPruned() {
						pruned = "yes"
					}
					rows = append(rows, []string{strconv.FormatInt(cp.GetFromSeq(), 10), strconv.FormatInt(cp.GetToSeq(), 10), strconv.FormatInt(cp.GetEntries(), 10),
						a.when(cp.GetTime()), strconv.Itoa(int(cp.GetKeyVersion())), pruned, hex.EncodeToString(cp.GetDigest())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"FROM", "TO", "ENTRIES", "TIME", "KEY", "PRUNED", "DIGEST"}, rows)
				})
			})
		}),
	}
	cmd.Flags().StringVar(&tenant, "tenant", "", "list this tenant's checkpoints (default: the installation's)")
	addInstallationFlag(cmd)
	l.add(cmd)
	return cmd
}

// newAuditPublicKey builds "audit public-key".
func (a *app) newAuditPublicKey() *cobra.Command {
	var installation string
	var version int32
	cmd := &cobra.Command{
		Use:   "public-key [--version N [--installation ID]]",
		Short: "Write the public key that checks the audit logs' signatures, as PEM",
		Long: `Write the public key that checks the signatures of the installation's audit
checkpoints, as a PEM file openssl reads, so it is kept outside the installation.
Someone who can rewrite every database and holds the key file can sign a
rewritten log again; a public key copied elsewhere while the log was young is
what shows that. Keep one per version of the installation key.

Without --version it writes the key that signs now. --version N writes that
version's. --installation names the installation whose key it is: once a
tenant import exists, that of an installation a tenant was brought from; today
the server holds only its own installation's keys, and another id is not
found. --json lists every key with its installation and version. Any caller
the server authenticates may read the keys: they check a signature and cannot
make one.`,
		Example: `  nopacs audit public-key
  nopacs audit public-key --version 1
  nopacs audit public-key --json`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("installation") && !cmd.Flags().Changed("version") {
				return fault.New(fault.Invalid, "--installation names a key together with --version")
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetAuditPublicKeyResponse, error) {
				return c.AuditSeal.GetAuditPublicKey(ctx, &v1.GetAuditPublicKeyRequest{})
			})
			if err != nil {
				return err
			}
			// The server answers the keys of every installation it holds; an
			// installation none of them names is not found, with --json too,
			// rather than a list a script takes for an answer.
			if installation != "" && !slices.ContainsFunc(res.GetPublicKeys(), func(k *v1.AuditPublicKey) bool { return k.GetInstallationId() == installation }) {
				return fault.New(fault.NotFound, fmt.Sprintf("the server holds no audit public key of installation %s", output.Clean(installation)))
			}
			if a.opts.json {
				return messageOut(a, res, nil)
			}
			if installation == "" {
				installation = res.GetInstallationId()
			}
			var pick *v1.AuditPublicKey
			for _, k := range res.GetPublicKeys() {
				switch {
				case cmd.Flags().Changed("version"):
					if k.GetKeyVersion() == version && k.GetInstallationId() == installation {
						pick = k
					}
				case k.GetCurrent():
					pick = k
				}
			}
			if pick == nil {
				return fault.New(fault.NotFound, fmt.Sprintf("the server holds no audit public key of version %d of installation %s", version, output.Clean(installation)))
			}
			return a.write(func(w io.Writer) error {
				_, err := io.WriteString(w, pick.GetPublicKeyPem())
				return err
			})
		}),
	}
	cmd.Flags().Int32Var(&version, "version", 0, "the version of the installation key whose public key to write (default: the one that signs now)")
	cmd.Flags().StringVar(&installation, "installation", "", "the installation whose key it is, once a tenant import brings another's (default: this one)")
	return cmd
}

// newAuditExport builds "audit export"; the file and its lines are written
// by auditexport, which the interactive program writes through too.
func (a *app) newAuditExport() *cobra.Command {
	var tenant, out, format, split string
	var from, to int64
	cmd := &cobra.Command{
		Use:   "export [--tenant NAME] [--from-seq SEQ] [--to-seq SEQ] [--format jsonl|dicom] [--out FILE | --split DIR]",
		Short: "Export an audit log's sealed entries and checkpoints as JSON lines, or as DICOM audit messages",
		Long: `Export the sealed entries of the installation's audit log, or with --tenant of
that tenant's, with what checks them without the server: first a header (the
installation, the log, the public keys, the anchors and the chain value before
the first entry), then each entry with its seq, its encoded form and the chain
value after it, each signed checkpoint after the last entry it covers. One JSON
object a line, the messages of the API's ExportAudit as protobuf JSON. Entries
not sealed yet are not exported.

The file is checked with hashlib and openssl alone, for example by
scripts/prove/audit_verify.py, with the public key kept outside the
installation (audit public-key), never with the key in the file.

A range is of seq, never of time, and starts at the beginning of the checkpoint
that covers --from-seq. With --out the file is written to a new temporary beside
FILE (.FILE.<random>.part, readable by its owner alone) and given the name
FILE when the export is whole; an existing FILE is never replaced, one that
appears while the export is written included, and the command says what it
exported. Without --out the lines go to standard output.

Export before setting audit.retention: what retention prunes is gone.

--format dicom writes each exported entry that has one as an AuditMessage of
DICOM PS3.15 A.5 (XML), one message a line, for a system that reads DICOM audit
messages; --split DIR writes each message to a file of its own in the new or
empty directory DIR, named for its entry's seq. Each message carries its entry's
seq and the digest of the checkpoint that seals it, so it is traced to the
sealed log; the JSON lines stay the evidence. The patient and the study are
named by their labels in the archive, and the study by its Study Instance UID
when the key may read it; a key by its id and, when it may be read, its holder;
a query by its keys, never its values. An entry with no DICOM message (a hold,
a webhook delivery, an event watch, ...) is counted by its method in what the
command says, and is only in the JSON lines.`,
		Example: `  nopacs audit export --out audit.jsonl
  nopacs audit export --tenant lab1 --from-seq 120001 --out lab1-audit.jsonl
  nopacs audit export --to-seq 5000
  nopacs audit export --format dicom --out audit-messages.xml
  nopacs audit export --format dicom --split audit-messages`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			f, err := auditexport.ParseFormat(format)
			if err != nil {
				return err
			}
			if split != "" && f != auditexport.FormatDICOM {
				return fault.New(fault.Invalid, "--split writes DICOM audit messages: it goes with --format dicom")
			}
			if split != "" && out != "" {
				return fault.New(fault.Invalid, "--split writes a file for each message into a directory: give it or --out, not both")
			}
			toStdout := (out == "" || out == "-") && split == ""
			if toStdout && a.opts.json {
				return fault.New(fault.Invalid, "--json describes the file --out wrote; the export itself is JSON lines on standard output")
			}
			tenant, err := a.defaultTenant(cmd, tenant)
			if err != nil {
				return err
			}
			req := &v1.ExportAuditRequest{Scope: optionalScope(tenant), FromSeq: from}
			if cmd.Flags().Changed("to-seq") {
				req.ToSeq = &to
			}
			if !toStdout && split == "" {
				// Before the server is reached: a file that is there is
				// refused at once, not after the client is made.
				if err := newfile.Absent(out, "export"); err != nil {
					return err
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var sum auditexport.Summary
			switch {
			case toStdout && f == auditexport.FormatDICOM:
				_, err = auditexport.DICOM(ctx, c, req, a.env.Stdout)
				return err
			case toStdout:
				_, err = auditexport.Stream(ctx, c, req, a.env.Stdout)
				return err
			case split != "":
				sum, err = auditexport.DICOMSplit(ctx, c, req, split)
			case f == auditexport.FormatDICOM:
				sum, err = auditexport.DICOMFile(ctx, c, req, out)
			default:
				sum, err = auditexport.ToFile(ctx, c, req, out)
			}
			if err != nil {
				return err
			}
			sum.Tenant = tenant
			if a.opts.json {
				return a.write(func(w io.Writer) error { return output.JSONValue(w, sum) })
			}
			last := "none: nothing was sealed in the range"
			if sum.LastDigest != "" {
				last = sum.LastDigest + " (keep it outside the installation, for audit verify --expect-digest)"
			}
			where := output.Pair{Label: "File", Value: out}
			if split != "" {
				where = output.Pair{Label: "Directory", Value: split}
			}
			pairs := []output.Pair{
				where,
				{Label: "Log", Value: logText(tenant) + " (" + sum.Log + "), installation " + sum.InstallationID},
				{Label: "Exported", Value: fmt.Sprintf("seq %d to %d: %d entries, %d checkpoints (%d pruned)", sum.FromSeq, sum.ToSeq, sum.Entries, sum.Checkpoints, sum.Pruned)},
			}
			if f == auditexport.FormatDICOM {
				pairs = append(pairs, dicomPairs(sum)...)
			}
			pairs = append(pairs, output.Pair{Label: "Last digest", Value: last})
			return a.write(func(w io.Writer) error { return output.Details(w, a.style(), pairs) })
		}),
	}
	cmd.Flags().StringVar(&tenant, "tenant", "", "export this tenant's log (default: the installation's log)")
	addInstallationFlag(cmd)
	cmd.Flags().Int64Var(&from, "from-seq", 0, "the first seq to export; moved back to the start of the checkpoint that covers it (default: the first kept)")
	cmd.Flags().Int64Var(&to, "to-seq", 0, "the last seq to export; the export ends with the checkpoint that covers it (default: the last sealed entry)")
	cmd.Flags().StringVar(&out, "out", "", "write the export to this file, never replacing one (default: standard output)")
	_ = cmd.MarkFlagFilename("out")
	cmd.Flags().StringVar(&format, "format", string(auditexport.FormatJSONL), "jsonl: the sealed entries as JSON lines (the evidence); dicom: DICOM audit messages (PS3.15 A.5), XML, one a line")
	_ = cmd.RegisterFlagCompletionFunc("format", cobra.FixedCompletions([]string{"jsonl", "dicom"}, cobra.ShellCompDirectiveNoFileComp))
	cmd.Flags().StringVar(&split, "split", "", "with --format dicom, write each message to a file of its own in this new or empty directory")
	_ = cmd.MarkFlagDirname("split")
	a.renameFlags(cmd, "from", "from-seq", "to", "to-seq")
	return cmd
}

// dicomPairs say what an export in DICOM's audit message format made of the
// entries: how many messages, the entries each kind of method gave, and those
// that have no message, counted by method, which are only in the JSON lines.
func dicomPairs(s auditexport.Summary) []output.Pair {
	out := []output.Pair{{Label: "Messages", Value: fmt.Sprintf("%d written, for %d of %d entries", s.Messages, sumCounts(s.Mapped), s.Entries)}}
	if len(s.Mapped) > 0 {
		out = append(out, output.Pair{Label: "By method", Value: countsText(s.Mapped)})
	}
	if len(s.Unmapped) > 0 {
		out = append(out, output.Pair{Label: "No message", Value: countsText(s.Unmapped) + " (only in the JSON lines)"})
	}
	if s.StudyFallbacks > 0 {
		out = append(out, output.Pair{Label: "Study labels", Value: fmt.Sprintf("%d messages name a study by its label: its Study Instance UID could not be read with this key", s.StudyFallbacks)})
	}
	if s.HolderFallbacks > 0 {
		out = append(out, output.Pair{Label: "Key holders", Value: fmt.Sprintf("%d messages name a key by its id only: its holder could not be read with this key", s.HolderFallbacks)})
	}
	return out
}

// sumCounts adds the counts of a map.
func sumCounts(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

// countsText lists a count map by method, in order: "Method 3, Other 1".
func countsText(m map[string]int) string {
	parts := make([]string, 0, len(m))
	for _, k := range auditmsg.Methods(m) {
		parts = append(parts, fmt.Sprintf("%s %d", output.Clean(k), m[k]))
	}
	return strings.Join(parts, ", ")
}
