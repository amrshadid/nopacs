// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newAudit builds the audit noun.
func (a *app) newAudit() *cobra.Command {
	return group("audit", "Read, verify and export the audit log",
		`Every request to the API writes one entry to an audit log, refused requests
included. What concerns the installation is in the installation's log; what
concerns a tenant is in that tenant's. Reading a log needs the admin role on its
scope, and the reading is itself recorded.

The server seals every log every audit.seal-interval: each entry gets its seq,
its place in a hash chain, and each pass ends in a checkpoint signed with a key
derived from the installation key file. verify checks the chain and the
signatures, checkpoints lists them, export writes a log with what checks it
outside the server, and public-key writes the key that checks the signatures,
to keep outside the installation.`,
		a.newAuditList(), a.newAuditVerify(), a.newAuditCheckpoints(), a.newAuditExport(), a.newAuditPublicKey())
}

// methodText shortens a method's full name to "TenantService/CreateTenant".
func methodText(m string) string { return output.Method(m) }

// whoText says who made a request.
func whoText(e *v1.AuditEntry) string { return output.Who(e) }

// newAuditList builds "audit list".
func (a *app) newAuditList() *cobra.Command {
	var tenant, keyID, outcome, since, until, requestID, object, method string
	var excludeReads bool
	var l listFlags
	cmd := &cobra.Command{
		Use:   "list [--tenant NAME] [--key-id ID] [--outcome done|refused|failed] [--since TIME] [--until TIME] [--exclude-reads] [--request-id ID] [--object PATIENT[/STUDY[/SERIES]]] [--method NAME]",
		Short: "List audit entries, newest first",
		Long: `List the entries of the installation's audit log, or with --tenant of that
tenant's, newest first, optionally only those of one key (--key-id takes the key's
public id), one outcome, a span of time, or one request (--request-id, the id an
error or the Nopacs-Request-Id header names). --exclude-reads leaves out the
reads that succeeded, so what is left is every change, refusal and failure.
The CLIENT RUN column is the run the caller said the request belongs to (the
header Nopacs-Client-Run, which nopacs mcp --client-run sends): the caller's
own claim, never checked, so it helps find a run's entries and proves nothing
of who made them; WHO does.
The SEALED column says whether a signed checkpoint covers the entry yet.

Who read or changed one patient, study or series: --object takes its labels,
PATIENT, PATIENT/STUDY or PATIENT/STUDY/SERIES, and keeps the entries about it
or anything under it, by whole labels (pat-1 never matches pat-10). Those
entries are in the tenant's log, so --object needs --tenant (or a context's
tenant). An entry records the labels a request named, or for a DICOMweb read
the labels of the study or series it found for the UIDs; a request that named
a catalog id records the id, and a search records no object, so neither is
matched. A storage, receiver or sender is recorded by its bare name, so a
patient label equal to one of those names also lists that thing's entries;
the METHOD column tells them apart. --method keeps one method's entries: its
full name, as --json shows it, or the short form Service/Method, such as
DataService/ReadFiles.

A TIME is a date (2026-11-17, midnight in your zone), a time with its offset
(2026-11-17T09:30:00+03:00) or an age (24h, 7d: that long before now). --since
is inclusive and --until is exclusive. Times in the table are shown in your
zone with the offset.`,
		Example: `  nopacs audit list --since 24h --exclude-reads
  nopacs audit list --tenant lab1 --object pat-0001/st-0002
  nopacs audit list --tenant lab1 --object pat-0001 --method DataService/ReadFiles
  nopacs audit list --request-id 01JDX0Z6Q7
  nopacs audit list --outcome refused --since 2026-11-01
  nopacs audit list --tenant lab1 --key-id k8Zp2QvXn5Rt --json`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			if err := l.check(); err != nil {
				return err
			}
			tenant, err := a.defaultTenant(cmd, tenant)
			if err != nil {
				return err
			}
			if object != "" && tenant == "" {
				return fault.New(fault.Invalid, "--object names a patient, study or series, whose entries are in its tenant's log: give --tenant")
			}
			req := &v1.ListAuditEntriesRequest{Scope: optionalScope(tenant), KeyId: keyID, ExcludeReads: excludeReads, RequestId: requestID,
				ObjectPrefix: object, Method: method}
			if cmd.Flags().Changed("key-id") {
				if err := checkKeyID(keyID); err != nil {
					return err
				}
			}
			if outcome != "" {
				o, err := parseOutcome(outcome)
				if err != nil {
					return err
				}
				req.Outcome = o
			}
			if req.StartTime, req.EndTime, err = a.timeRange(since, until); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			entries, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.AuditEntry, string, error) {
				page := &v1.ListAuditEntriesRequest{
					Scope: req.GetScope(), KeyId: req.GetKeyId(), Outcome: req.GetOutcome(),
					StartTime: req.GetStartTime(), EndTime: req.GetEndTime(), PageSize: size, PageToken: token,
					ExcludeReads: req.GetExcludeReads(), RequestId: req.GetRequestId(),
					ObjectPrefix: req.GetObjectPrefix(), Method: req.GetMethod(),
				}
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListAuditEntriesResponse, error) {
					return c.Audit.ListAuditEntries(ctx, page)
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetEntries(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "entries", entries, more, func() error {
				rows := make([][]string, 0, len(entries))
				for _, e := range entries {
					sealed := "no"
					if e.GetSealed() {
						sealed = "yes"
					}
					rows = append(rows, []string{a.when(e.GetTime()), whoText(e), methodText(e.GetMethod()), output.Dash(e.GetTenant()), output.Dash(e.GetObject()), outcomeText(e.GetOutcome()), e.GetRequestId(), output.Dash(output.Clean(e.GetClientRun())), sealed, output.Dash(e.GetReason())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"TIME", "WHO", "METHOD", "TENANT", "OBJECT", "OUTCOME", "REQUEST ID", "CLIENT RUN", "SEALED", "REASON"}, rows)
				})
			})
		}),
	}
	cmd.Flags().StringVar(&tenant, "tenant", "", "read this tenant's log (default: the installation's log)")
	addInstallationFlag(cmd)
	cmd.Flags().StringVar(&keyID, "key-id", "", "only entries of requests that carried the key with this id (the key's public id, never the key itself)")
	cmd.Flags().StringVar(&outcome, "outcome", "", "only entries with this outcome: done, refused or failed")
	cmd.Flags().StringVar(&since, "since", "", "only entries at or after this time: a date, a time with its offset, or an age (a number and s, m, h, d or w) such as 24h")
	cmd.Flags().StringVar(&until, "until", "", "only entries before this time, written like --since")
	cmd.Flags().BoolVar(&excludeReads, "exclude-reads", false, "leave out the reads that succeeded: show every change, refusal and failure")
	cmd.Flags().StringVar(&requestID, "request-id", "", "only the entries of the request with this id")
	cmd.Flags().StringVar(&object, "object", "", "only the entries about this patient, study or series and what is under it: PATIENT, PATIENT/STUDY or PATIENT/STUDY/SERIES, by labels (needs --tenant)")
	cmd.Flags().StringVar(&method, "method", "", "only the entries of this method: its full name, or Service/Method such as DataService/ReadFiles")
	_ = cmd.RegisterFlagCompletionFunc("outcome", cobra.FixedCompletions([]string{"done", "refused", "failed"}, cobra.ShellCompDirectiveNoFileComp))
	l.add(cmd)
	return cmd
}
