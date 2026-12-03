package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// previewDetails lists what a delete would remove as labeled values.
func (a *app) previewDetails(t *v1.CorrectionTarget, p *v1.DeletePreview) []output.Pair {
	c := p.GetCounts()
	pairs := []output.Pair{
		{Label: "Target", Value: targetText(t)},
		{Label: "Patients", Value: strconv.FormatInt(c.GetPatients(), 10)},
		{Label: "Studies", Value: strconv.FormatInt(c.GetStudies(), 10)},
		{Label: "Series", Value: strconv.FormatInt(c.GetSeries(), 10)},
		{Label: "Instances", Value: strconv.FormatInt(c.GetInstances(), 10)},
		{Label: "Bytes", Value: output.Bytes(c.GetBytes())},
		{Label: "Storages", Value: output.Dash(strings.Join(p.GetStorages(), ", "))},
		{Label: "Purged after", Value: a.whenOr(p.GetPurgeTime(), "-")},
	}
	for _, sp := range p.GetStoragePurges() {
		pairs = append(pairs, output.Pair{Label: "  " + output.Clean(sp.GetStorage()),
			Value: enumWord(sp.GetExpected().String(), "OBJECT_DISPOSITION_") + " (" + output.Clean(sp.GetWhy()) + ")"})
	}
	pairs = append(pairs,
		output.Pair{Label: "Quarantined files cleared", Value: strconv.FormatInt(p.GetQuarantined(), 10)},
		output.Pair{Label: "Receptions cleared", Value: strconv.FormatInt(p.GetReceptions(), 10)},
		output.Pair{Label: "Held after purge", Value: output.Dash(output.Clean(strings.Join(p.GetHeldAfterPurge(), ", ")))})
	for _, s := range p.GetSentTo() {
		pairs = append(pairs, output.Pair{Label: "Sent to " + output.Clean(s.GetSender()),
			Value: strconv.FormatInt(s.GetInstances(), 10) + " instances (out of reach: ask the peer to delete them)"})
	}
	jobs := strconv.Itoa(len(p.GetJobs()) + int(p.GetJobsNotListed()))
	pairs = append(pairs, output.Pair{Label: "Jobs that meet it", Value: jobs + " (of " + strconv.FormatInt(p.GetTenantJobs(), 10) + " not ended in the tenant)"})
	return pairs
}

// deleteConfirmed makes the delete a preview's token confirms and writes it.
func (a *app) deleteConfirmed(ctx context.Context, cmd *cobra.Command, c *client.Client, tenantName string, target *v1.CorrectionTarget,
	reason, confirm string, override bool, overrideReason string) error {
	res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DeleteResponse, error) {
		return c.Corrections.Delete(ctx, &v1.DeleteRequest{Tenant: tenantName, Target: target, Reason: reason, Confirm: confirm,
			OverrideRetention: override, OverrideReason: overrideReason})
	})
	if err != nil {
		return err
	}
	cor := res.GetCorrection()
	return messageOut(a, res, func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "deleted %s: correction %s; its bytes are purged after %s; undo with: nopacs correction undo %s %s --reason TEXT\n",
			targetText(target), cor.GetId(), a.whenOr(cor.GetPurgeTime(), "-"), output.Clean(tenantName), cor.GetId())
		return err
	})
}

// newCorrectionDelete builds "correction delete".
func (a *app) newCorrectionDelete() *cobra.Command {
	var reason, instance, overrideReason, confirm string
	var yes, preview, override bool
	cmd := &cobra.Command{
		Use:   "delete <tenant> <patient>[/<study>[/<series>]] [--instance UID] --reason TEXT [--preview] [--yes]",
		Short: "Delete a patient, a study, a series or one instance, after a preview",
		Long: `Delete archived data: a patient, one study of it, one series, or with
--instance one instance of a series, by its id as the catalog names it.

The command first asks the server what the delete would remove and shows it:
the counts and bytes, the storages that hold it and what each will do with a
removed object, the senders it was sent to (whose copies are out of reach), the
jobs that would meet it, the quarantined files and receptions its purge clears,
the labels arrivals stay held under, and when its bytes would be purged. Then,
without --yes, it asks for the target to be typed again on a terminal; with no
terminal it deletes nothing, shows the preview and exits 2. --preview shows the
preview and stops.

The delete carries the preview's token, so it acts on what was shown: when
anything changed since (data arrived under the target, a job was made), the
server refuses it (exit 5) and the command is run again. The data is hidden at
once; its bytes stay, unserved, until the tenant's grace period ends
(delete.grace), and "correction undo" shows it again until then.

A delete is refused while a hold covers the data (reason HELD) and while a
retention rule keeps it (reason RETENTION_MINIMUM, with the time it is kept
until). --override-retention --override-reason deletes data a rule keeps, as for
a consent withdrawn; the override is recorded with the correction and in the
audit log. Only an admin on the installation may override: a tenant's admin is
refused, since the person who wants a delete is not the one who lifts the rule
that refuses it. A hold is never overridden: release it first.`,
		Example: `  nopacs correction delete lab1 pat-3f9a --reason "consent withdrawn" --preview
  nopacs correction delete lab1 pat-3f9a/stu-81c2 --reason "wrong patient at the scanner"
  nopacs correction delete lab1 pat-3f9a --reason "consent withdrawn" --yes --json
  nopacs correction delete lab1 pat-3f9a --reason "consent withdrawn" --override-retention --override-reason "participant withdrew consent in writing" --preview`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := checkReason(reason); err != nil {
				return err
			}
			if override != (overrideReason != "") {
				return fault.New(fault.Invalid, "--override-retention and --override-reason go together: say why a rule that keeps the data is lifted")
			}
			if override {
				if err := checkReason(overrideReason); err != nil {
					return err
				}
			}
			target, err := correctionTarget(args[1], instance)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			if confirm != "" {
				// The token of a preview already shown: the delete acts on
				// exactly what it showed, or the server refuses it.
				return a.deleteConfirmed(ctx, cmd, c, args[0], target, reason, confirm, override, overrideReason)
			}
			prev, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DeleteResponse, error) {
				return c.Corrections.Delete(ctx, &v1.DeleteRequest{Tenant: args[0], Target: target, Reason: reason, ValidateOnly: true,
					OverrideRetention: override, OverrideReason: overrideReason})
			})
			if err != nil {
				return err
			}
			showPreview := func(w io.Writer) error {
				return output.Details(w, a.style(), a.previewDetails(target, prev.GetPreview()))
			}
			if preview {
				return messageOut(a, prev, showPreview)
			}
			if !yes && !a.opts.json {
				if err := a.write(showPreview); err != nil {
					return err
				}
			}
			if err := a.confirmTyped(yes, args[1], "deleted", fmt.Sprintf("delete %s (%d instances) from every read; its bytes are purged after the grace period",
				targetText(target), prev.GetPreview().GetCounts().GetInstances())); err != nil {
				return err
			}
			return a.deleteConfirmed(ctx, cmd, c, args[0], target, reason, prev.GetPreview().GetConfirm(), override, overrideReason)
		}),
	}
	// A preview's token given back: what "nopacs mcp" passes once a person
	// approved the preview it showed, so the delete is the one shown. Hidden,
	// as a person at a terminal is shown the preview by the command itself.
	cmd.Flags().StringVar(&confirm, "confirm", "", "the confirm token of a preview, to delete exactly what it showed")
	_ = cmd.Flags().MarkHidden("confirm")
	cmd.Flags().StringVar(&reason, "reason", "", "why, in your own words, kept with the correction (required)")
	cmd.Flags().StringVar(&instance, "instance", "", "delete only this instance of the series, by its id")
	cmd.Flags().BoolVar(&preview, "preview", false, "show what the delete would remove, and delete nothing")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for the target to be typed again")
	cmd.Flags().BoolVar(&override, "override-retention", false, "delete data a retention rule keeps at least until a time to come; needs --override-reason and an admin on the installation")
	cmd.Flags().StringVar(&overrideReason, "override-reason", "", "why the retention rule is lifted, in your own words, kept with the correction and in the audit entry (with --override-retention)")
	_ = cmd.MarkFlagRequired("reason")
	cmd.MarkFlagsMutuallyExclusive("confirm", "preview")
	return cmd
}
