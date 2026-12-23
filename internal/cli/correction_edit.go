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
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// editAttributeText writes what one change does to one instance.
func editAttributeText(a *v1.EditPreviewAttribute, show bool) string {
	now := "absent"
	switch {
	case !a.GetKnown():
		now = "not known"
	case a.GetPresent() && show:
		now = strconv.Quote(output.Clean(a.GetOldValue()))
	case a.GetPresent():
		now = "present"
	}
	if a.GetRemove() {
		return now + " -> removed"
	}
	return now + " -> " + strconv.Quote(output.Clean(a.GetNewValue()))
}

// writeEditPreview writes what an edit would change: its target, its storages
// as labeled values, then each instance with its attributes,
// each attribute by its name and tag. The token is not shown: no flag of the
// command takes it, and the command carries it itself (--json has it). The labels of the head and those of an
// instance's attributes are aligned apart, so a long instance path never
// widens the short labels above it.
func writeEditPreview(w io.Writer, style output.Style, t *v1.CorrectionTarget, p *v1.EditPreview, show bool) error {
	head := []output.Pair{
		{Label: "Target", Value: targetText(t)},
		{Label: "Instances", Value: strconv.Itoa(len(p.GetInstances()))},
		{Label: "Storages", Value: output.Dash(output.Clean(strings.Join(p.GetStorages(), ", ")))},
	}
	if err := output.Details(w, style, head); err != nil {
		return err
	}
	for _, warn := range p.GetWarnings() {
		if _, err := fmt.Fprintf(w, "\n%s %s\n", style.Bold("Refused:"), output.Clean(warn)); err != nil {
			return err
		}
	}
	for _, in := range p.GetInstances() {
		where := output.Clean(in.GetPatientLabel()+"/"+in.GetStudyLabel()+"/"+in.GetSeriesLabel()) + " " + output.Clean(in.GetInstanceId())
		if _, err := fmt.Fprintf(w, "\n%s, revision %d\n", where, in.GetRevision()); err != nil {
			return err
		}
		pairs := make([]output.Pair, 0, len(in.GetAttributes()))
		for _, a := range in.GetAttributes() {
			pairs = append(pairs, output.Pair{Label: output.Clean(attributeName(a.GetAttribute())), Value: editAttributeText(a, show)})
		}
		if err := output.Details(w, style, pairs); err != nil {
			return err
		}
	}
	return nil
}

// newCorrectionEdit builds "correction edit".
func (a *app) newCorrectionEdit() *cobra.Command {
	var reason, instance string
	var set, remove []string
	var preview, showValues bool
	cmd := &cobra.Command{
		Use:   "edit <tenant> <patient>[/<study>[/<series>]] [--instance UID] (--set Tag=Value | --remove Tag)... --reason TEXT [--preview] [--show-values]",
		Short: "Set, change or remove header values of archived instances",
		Long: `Set, change or remove named attributes of every instance of a patient, a
study, a series or, with --instance, one instance of a series. Each instance gets
a later revision written by the DICOM library; the revision it supersedes stays,
unserved, until the correction is purged after the grace period, and "correction
undo" takes the edit back until then.

An attribute is named by its keyword (SeriesDescription) or its tag as
gggg,eeee; a value is printable ASCII, several values separated by a backslash.
Refused: the Study, Series and SOP Instance UIDs, the SOP Class UID, the
Specific Character Set, the Study Date, Pixel Data and what lays out its bytes,
private attributes, binary VRs, and a value that does not fit its VR. Each new
revision is judged by the tenant's profile and its de-identification check
before it is written: an attribute the profile takes out is refused, and so is a
value that puts back one the profile removed. The check cannot tell a real name
typed into an attribute the profile keeps: type no identifier.

The command first asks the server for a preview: every instance and attribute,
values hidden unless --show-values (recorded in the audit log). When the
de-identification check would refuse the edit, the preview says so in a Refused
line that names the attribute and the profile's rule, and the command stops
with exit 5 and changes nothing. --preview shows the preview and stops; without
it the command shows it and edits with its token, which holds only while the
target is unchanged. An edit the server abandons anyway (the target changed, a
storage failed) is printed with its reason and ends with exit 5. A masked key is
refused.`,
		Example: `  nopacs correction edit lab1 pat-3f9a/stu-81c2/ser-7 --set SeriesDescription="T1 axial" --reason "series named wrongly at the scanner" --preview
  nopacs correction edit lab1 pat-3f9a/stu-81c2 --set BodyPartExamined=HEAD --reason "body part typed wrongly at the scanner"
  nopacs correction edit lab1 pat-3f9a --set 0020,0011=12 --reason "series number typed wrongly" --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := checkCorrectionReason(reason); err != nil {
				return err
			}
			changes, err := output.EditChanges(set, remove, "--set", "--remove")
			if err != nil {
				return err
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
			req := &v1.EditRequest{Tenant: args[0], Target: target, Changes: changes, Reason: reason, ValidateOnly: true, ShowValues: showValues}
			prev, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.EditResponse, error) { return c.Corrections.Edit(ctx, req) })
			if err != nil {
				return err
			}
			showPreview := func(w io.Writer) error {
				return writeEditPreview(w, a.style(), target, prev.GetPreview(), showValues)
			}
			if preview {
				return messageOut(a, prev, showPreview)
			}
			if !a.opts.json {
				if err := a.write(showPreview); err != nil {
					return err
				}
			}
			if w := prev.GetPreview().GetWarnings(); len(w) > 0 {
				// The server would refuse the edit and record it abandoned: stop
				// here, with its sentence, and change nothing.
				return fault.New(fault.Precondition, "the de-identification check would refuse this edit, so nothing was changed: "+output.Clean(w[0]))
			}
			edit := &v1.EditRequest{Tenant: args[0], Target: target, Changes: changes, Reason: reason, Confirm: prev.GetPreview().GetConfirm()}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.EditResponse, error) { return c.Corrections.Edit(ctx, edit) })
			if err != nil {
				return err
			}
			cor := res.GetCorrection()
			say := fmt.Sprintf("edit %s of %s is %s", cor.GetId(), targetText(target), enumWord(cor.GetState().String(), correctionStatePrefix))
			if cor.GetState() == v1.CorrectionState_CORRECTION_STATE_COMMITTED {
				say += fmt.Sprintf("; undo with: nopacs correction undo %s %s --reason TEXT", output.Clean(args[0]), cor.GetId())
			}
			if err := a.correctionOut(res, cor, say); err != nil {
				return err
			}
			return abandonedError("edit "+cor.GetId(), cor)
		}),
	}
	cmd.Flags().StringArrayVar(&set, "set", nil, "Tag=Value to set or change, by keyword or gggg,eeee (repeatable)")
	cmd.Flags().StringArrayVar(&remove, "remove", nil, "Tag to remove, by keyword or gggg,eeee (repeatable)")
	cmd.Flags().StringVar(&instance, "instance", "", "edit only this instance of the series, by its id")
	cmd.Flags().StringVar(&reason, "reason", "", "why, in your own words, kept with the correction (required)")
	cmd.Flags().BoolVar(&preview, "preview", false, "show what the edit would change, and change nothing")
	cmd.Flags().BoolVar(&showValues, "show-values", false, "show each attribute's value now in the preview (recorded in the audit log)")
	_ = cmd.MarkFlagRequired("reason")
	return cmd
}
