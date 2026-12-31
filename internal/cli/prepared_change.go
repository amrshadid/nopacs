// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the commands that change or remove a prepared patient or study;
// prepared.go has those that make and read one.

// preparedChange is what an update of either record was asked for: the mask
// of the fields given.
func preparedChange(cmd *cobra.Command, labelFlag, labelPath string) (*fieldmaskpb.FieldMask, error) {
	mask := &fieldmaskpb.FieldMask{}
	if cmd.Flags().Changed(labelFlag) {
		mask.Paths = append(mask.Paths, labelPath)
	}
	if cmd.Flags().Changed("expires") {
		mask.Paths = append(mask.Paths, "expire_time")
	}
	if len(mask.Paths) == 0 {
		return nil, fault.New(fault.Invalid, "nothing to change: give --"+labelFlag+" or --expires")
	}
	return mask, nil
}

// newPreparedPatientUpdate builds "prepared patient update".
func (a *app) newPreparedPatientUpdate() *cobra.Command {
	var label, expires, ifMatch string
	cmd := &cobra.Command{
		Use:     "update <tenant> <id> [--label LABEL] [--expires 90d]",
		Aliases: []string{"set"},
		Short:   "Change the label or the expiry of a waiting prepared patient",
		Long: `Change the label or the expiry of a prepared patient that still waits for its
files. Its id stays, and a new label is that of every study waiting under it. The
expiry cannot be before one of theirs. A patient of the catalog is relabeled
with "correction relabel" instead.

The change is made on the record as it is read just before. --if-match takes the
etag a "show --verbose" printed instead, and refuses the change (exit 5) when
another came since. Needs the writer role on the tenant.`,
		Example: `  nopacs prepared patient update lab1 pat_aaaaaaaaaaaaaaaa --label S-010
  nopacs prepared patient update lab1 pat_aaaaaaaaaaaaaaaa --expires 60d`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			mask, err := preparedChange(cmd, "label", "label")
			if err != nil {
				return err
			}
			end, err := a.expiry(cmd, expires)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			etag := ifMatch
			if etag == "" {
				got, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetPreparedPatientResponse, error) {
					return c.Prepared.GetPreparedPatient(ctx, &v1.GetPreparedPatientRequest{Tenant: args[0], Id: args[1]})
				})
				if err != nil {
					return err
				}
				etag = got.GetPatient().GetEtag()
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.UpdatePreparedPatientResponse, error) {
				return c.Prepared.UpdatePreparedPatient(ctx, &v1.UpdatePreparedPatientRequest{Tenant: args[0], Id: args[1], Label: label, ExpireTime: end, UpdateMask: mask, Etag: etag})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				return output.Details(w, a.style(), a.preparedPatientDetails(res.GetPatient()))
			})
		}),
	}
	setFieldFlags(cmd, "", fieldFlags{"label": {"label"}, "expire_time": {"expires"}})
	cmd.Flags().StringVar(&label, "label", "", "the new label; never a patient's name, identifier or birth date")
	cmd.Flags().StringVar(&expires, "expires", "", expiresHelp)
	addIfMatchFlag(cmd, &ifMatch)
	return cmd
}

// newPreparedStudyUpdate builds "prepared study update".
func (a *app) newPreparedStudyUpdate() *cobra.Command {
	var label, expires, ifMatch string
	cmd := &cobra.Command{
		Use:     "update <tenant> <id> [--label LABEL] [--expires 90d]",
		Aliases: []string{"set"},
		Short:   "Change the label or the expiry of a waiting prepared study",
		Long: `Change the label or the expiry of a prepared study that still waits for its
files. Its id, its Study Instance UID and its patient stay: remove it and
prepare another for those. A label is given or replaced, never taken back. An
expiry later than its patient's moves the patient's too.

The change is made on the record as it is read just before. --if-match takes the
etag a "show --verbose" printed instead, and refuses the change (exit 5) when
another came since. Needs the writer role on the tenant.`,
		Example: `  nopacs prepared study update lab1 stu_aaaaaaaaaaaaaaaa --label S-001-MR2
  nopacs prepared study update lab1 stu_aaaaaaaaaaaaaaaa --expires 60d`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			mask, err := preparedChange(cmd, "label", "study_label")
			if err != nil {
				return err
			}
			end, err := a.expiry(cmd, expires)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			etag := ifMatch
			if etag == "" {
				got, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetPreparedStudyResponse, error) {
					return c.Prepared.GetPreparedStudy(ctx, &v1.GetPreparedStudyRequest{Tenant: args[0], Id: args[1]})
				})
				if err != nil {
					return err
				}
				etag = got.GetStudy().GetEtag()
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.UpdatePreparedStudyResponse, error) {
				return c.Prepared.UpdatePreparedStudy(ctx, &v1.UpdatePreparedStudyRequest{Tenant: args[0], Id: args[1], StudyLabel: label, ExpireTime: end, UpdateMask: mask, Etag: etag})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				return output.Details(w, a.style(), a.preparedStudyDetails(res.GetStudy()))
			})
		}),
	}
	setFieldFlags(cmd, "", fieldFlags{"study_label": {"label"}, "expire_time": {"expires"}})
	cmd.Flags().StringVar(&label, "label", "", "the study's new label; never a patient's name, identifier or birth date")
	cmd.Flags().StringVar(&expires, "expires", "", expiresHelp)
	addIfMatchFlag(cmd, &ifMatch)
	return cmd
}

// preparedRemoveFlags are the flags of the two removals.
type preparedRemoveFlags struct {
	reason string
	confirmFlags
}

// add declares --reason, --yes and --dry-run.
func (f *preparedRemoveFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.reason, "reason", "", "why, for the audit log, in words that hold no patient's value")
	f.confirmFlags.add(cmd)
}

// removePrepared guards and runs a removal of either record: what is the
// noun said, and remove makes the call.
func (a *app) removePrepared(ctx context.Context, cmd *cobra.Command, f *preparedRemoveFlags, what, id string, remove func(context.Context, *client.Client) error) error {
	if err := checkReason(f.reason); err != nil {
		return err
	}
	effect := "remove the " + what + " " + output.Clean(id) + ": its labels are free again, and files that arrive later are named by the naming rule"
	if ok, err := a.gate(f.confirmFlags, "the id", id, "removed", effect); err != nil || !ok {
		return err
	}
	c, closeClient, err := a.open(cmd)
	if err != nil {
		return err
	}
	defer closeClient()
	if err := remove(ctx, c); err != nil {
		return err
	}
	if a.opts.json {
		return a.write(func(w io.Writer) error {
			return output.JSONValue(w, struct {
				ID      string `json:"id"`
				Removed bool   `json:"removed"`
			}{id, true})
		})
	}
	return a.write(func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "removed the %s %s\n", what, output.Clean(id))
		return err
	})
}

// newPreparedPatientRemove builds "prepared patient remove".
func (a *app) newPreparedPatientRemove() *cobra.Command {
	var f preparedRemoveFlags
	cmd := &cobra.Command{
		Use:     "remove <tenant> <id> --reason TEXT [--yes | --dry-run]",
		Aliases: []string{"delete"},
		Short:   "Remove a waiting prepared patient: its label is free again",
		Long: `Remove a prepared patient that still waits. Its label is free again, and files
that arrive later are named by the naming rule. One under which a study waits is
refused: remove the study first. A terminal asks you to type the id again; --yes
skips the question and --dry-run says what would happen and sends nothing. Needs
the writer role on the tenant.`,
		Example: `  nopacs prepared patient remove lab1 pat_aaaaaaaaaaaaaaaa --reason "made by mistake" --dry-run
  nopacs prepared patient remove lab1 pat_aaaaaaaaaaaaaaaa --reason "made by mistake" --yes`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			return a.removePrepared(ctx, cmd, &f, "prepared patient", args[1], func(ctx context.Context, c *client.Client) error {
				_, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RemovePreparedPatientResponse, error) {
					return c.Prepared.RemovePreparedPatient(ctx, &v1.RemovePreparedPatientRequest{Tenant: args[0], Id: args[1], Reason: f.reason})
				})
				return err
			})
		}),
	}
	f.add(cmd)
	return cmd
}

// newPreparedStudyRemove builds "prepared study remove".
func (a *app) newPreparedStudyRemove() *cobra.Command {
	var f preparedRemoveFlags
	cmd := &cobra.Command{
		Use:     "remove <tenant> <id> --reason TEXT [--yes | --dry-run]",
		Aliases: []string{"delete"},
		Short:   "Remove a waiting prepared study: its labels and UID are free again",
		Long: `Remove a prepared study that still waits. Its labels and its Study Instance UID
are free again; the patient prepared with it stays. A terminal asks you to type
the id again; --yes skips the question and --dry-run says what would happen and
sends nothing. Needs the writer role on the tenant.`,
		Example: `  nopacs prepared study remove lab1 stu_aaaaaaaaaaaaaaaa --reason "exam canceled" --dry-run
  nopacs prepared study remove lab1 stu_aaaaaaaaaaaaaaaa --reason "exam canceled" --yes`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			return a.removePrepared(ctx, cmd, &f, "prepared study", args[1], func(ctx context.Context, c *client.Client) error {
				_, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RemovePreparedStudyResponse, error) {
					return c.Prepared.RemovePreparedStudy(ctx, &v1.RemovePreparedStudyRequest{Tenant: args[0], Id: args[1], Reason: f.reason})
				})
				return err
			})
		}),
	}
	f.add(cmd)
	return cmd
}
