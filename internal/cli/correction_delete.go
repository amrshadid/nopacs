// SPDX-License-Identifier: Apache-2.0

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
	// Counts the server withheld (counts_withheld) read 0: each is said
	// withheld, never shown as a delete of nothing.
	w := p.GetCountsWithheld()
	bytes := output.Human(c.GetBytes())
	if w {
		bytes = output.Withheld
	}
	pairs := []output.Pair{
		{Label: "Target", Value: targetText(t)},
		{Label: "Patients", Value: output.Count(c.GetPatients(), w)},
		{Label: "Studies", Value: output.Count(c.GetStudies(), w)},
		{Label: "Series", Value: output.Count(c.GetSeries(), w)},
		{Label: "Instances", Value: output.Count(c.GetInstances(), w)},
		{Label: "Bytes", Value: bytes},
		{Label: "Storages", Value: output.Dash(strings.Join(p.GetStorages(), ", "))},
		{Label: "Purged after", Value: a.whenOr(p.GetPurgeTime(), "-")},
	}
	for _, sp := range p.GetStoragePurges() {
		pairs = append(pairs, output.Pair{Label: "  " + output.Clean(sp.GetStorage()),
			Value: enumWord(sp.GetExpected().String(), "OBJECT_DISPOSITION_") + " (" + output.Clean(sp.GetWhy()) + ")"})
	}
	pairs = append(pairs,
		output.Pair{Label: "Quarantined files cleared", Value: output.Count(p.GetQuarantined(), w)},
		output.Pair{Label: "Receptions cleared", Value: output.Count(p.GetReceptions(), w)},
		output.Pair{Label: "Held after purge", Value: output.Dash(output.Clean(strings.Join(p.GetHeldAfterPurge(), ", ")))})
	for _, s := range p.GetSentTo() {
		sent := sendsText(s.GetInstances(), c.GetInstances())
		if w {
			sent = "its sends " + output.Withheld
		}
		pairs = append(pairs, output.Pair{Label: "Sent to " + output.Clean(s.GetSender()),
			Value: sent + " (out of reach: ask the peer to delete them)"})
	}
	if h := p.GetHolds(); len(h) > 0 {
		pairs = append(pairs, output.Pair{Label: "Blocked by", Value: "hold " + output.Clean(strings.Join(h, ", ")) + ": the delete is refused while a hold covers the data"})
	}
	if b := p.GetBlockedByCorrections(); len(b) > 0 {
		pairs = append(pairs, output.Pair{Label: "Blocked by", Value: "correction " + output.Clean(strings.Join(b, ", ")) +
			": the delete is refused until it is purged (nopacs correction purge TENANT ID, for a committed one) or its grace period ends"})
	}
	jobs := nounCount(int64(len(p.GetJobs()))+p.GetJobsNotListed(), "job", "jobs")
	if w {
		jobs = strconv.Itoa(len(p.GetJobs())) + " listed, the rest " + output.Withheld
	}
	pairs = append(pairs, output.Pair{Label: "Jobs that would lose it", Value: jobs})
	return pairs
}

// sendsText says what was sent to a peer. The server counts sends, so an
// instance sent twice counts twice: when the count is more than the
// instances the delete covers, it says "N sends of M instances".
func sendsText(sends, instances int64) string {
	if sends > instances {
		return nounCount(sends, "send", "sends") + " of " + nounCount(instances, "instance", "instances")
	}
	return nounCount(sends, "instance", "instances")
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
server refuses it (exit 5): the command shows the new preview, deletes nothing
(at a terminal it asks again about the new one) and is run again; --yes never
repeats a refused delete by itself. The data is hidden at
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
			if err := checkCorrectionReason(reason); err != nil {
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
				err := a.deleteConfirmed(ctx, cmd, c, args[0], target, reason, confirm, override, overrideReason)
				if staleToken(err) {
					return fault.New(fault.Precondition, "nothing was deleted: the target changed since the preview that gave this token; run it again")
				}
				return err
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
				if err := messageOut(a, prev, showPreview); err != nil {
					return err
				}
				return heldRefusal(args[0], prev.GetPreview())
			}
			if !yes && !a.opts.json {
				if err := a.write(showPreview); err != nil {
					return err
				}
			}
			if !yes {
				// The preview already shows what blocks the delete; asking
				// for a confirmation of one that will be refused wastes it.
				if err := heldRefusal(args[0], prev.GetPreview()); err != nil {
					return err
				}
			}
			if err := a.confirmTyped(yes, args[1], "deleted", deleteConfirmText(targetText(target), prev.GetPreview())); err != nil {
				return err
			}
			return a.deleteWithRetry(ctx, cmd, c, args[0], target, reason, args[1], prev.GetPreview(), yes, override, overrideReason)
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
	setFieldFlags(cmd, "", fieldFlags{"override_retention": {"override-retention"}})
	_ = cmd.MarkFlagRequired("reason")
	cmd.MarkFlagsMutuallyExclusive("confirm", "preview")
	return cmd
}

// heldRefusal is the error of a delete whose preview lists what blocks it:
// holds that cover it, or corrections not yet purged. The server refuses such
// a delete (precondition, exit 5), so the command says so at the preview, with
// the command that lifts the block, and asks for no confirmation. It is nil
// when nothing blocks the data.
func heldRefusal(tenant string, p *v1.DeletePreview) error {
	if holds := p.GetHolds(); len(holds) > 0 {
		return fault.New(fault.Precondition, "nothing was deleted: a hold covers the data ("+output.Clean(strings.Join(holds, ", "))+
			"); an admin releases it with: nopacs hold release "+word(tenant)+" "+word(holds[0])+" --reason TEXT --yes")
	}
	if b := p.GetBlockedByCorrections(); len(b) > 0 {
		return fault.New(fault.Precondition, "nothing was deleted: a correction on the data is prepared or not yet purged ("+
			output.Clean(strings.Join(b, ", "))+"); an admin purges a committed one now with: nopacs correction purge "+word(tenant)+" "+word(b[0])+
			" --yes, or the delete can be made when its grace period ends")
	}
	return nil
}

// deleteConfirmText is the line a person confirms before a delete. A
// preview whose counts the server withheld says so, so a cleared count
// never reads as a delete of nothing.
func deleteConfirmText(target string, p *v1.DeletePreview) string {
	count := nounCount(p.GetCounts().GetInstances(), "instance", "instances")
	if p.GetCountsWithheld() {
		count = "its count withheld"
	}
	return fmt.Sprintf("delete %s (%s) from every read; its bytes are purged after the grace period", target, count)
}
