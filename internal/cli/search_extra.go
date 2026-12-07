// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// extraAttributeHelp is what "search attribute" says of an extra attribute,
// shared by its two commands.
const extraAttributeHelp = `An extra attribute is a public DICOM attribute outside the built-in list that
a tenant makes searchable: a condition may then name it (EchoTrainLength,
ContrastBolusAgent) like any other. It is read from each series' file with
the lowest SOP Instance UID, so it holds one answer for a series, and a job
fills it for the series archived before it was added: until the job has
ended the attribute is "building" in "search attributes" and a search that
names it is refused. A tenant holds at most 32. It is matched exactly and
without regard to case; "contains" and "like" with a leading wildcard are
refused on it. Adding and removing need the admin role on the tenant and are
refused to every masked key: an added attribute makes a header value
searchable for every key of the tenant that is not masked, which a person
decides. Follow the job with "job show" or "job follow".`

// newSearchAttribute builds "search attribute", the parent of the add and
// the removal of an extra attribute.
func (a *app) newSearchAttribute() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "attribute",
		Short: "Add or remove an extra search attribute of a tenant",
		Long: `Add a DICOM attribute to a tenant's search, or remove one added before.

` + extraAttributeHelp,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(a.newSearchAttributeAdd())
	cmd.AddCommand(a.newSearchAttributeRemove())
	return cmd
}

// newSearchAttributeAdd builds "search attribute add".
func (a *app) newSearchAttributeAdd() *cobra.Command {
	var wait bool
	cmd := &cobra.Command{
		Use:   "add <tenant> <keyword-or-tag> [--wait]",
		Short: "Make a DICOM attribute searchable for a tenant",
		Long: `Add an extra attribute to the tenant's search. <keyword-or-tag> is its DICOM
keyword (ContrastBolusAgent) or its tag ((0018,0010)). It must be a public
attribute of the data dictionary that is not a sequence, not binary or bulk
data (pixel data, overlays, unknown VRs), not private, and not one the search
holds already; the answer names the kind it is searched as (text, code,
number, date, time, date and time, UID, person name). A tenant holding series
gets a search backfill job that reads them: the answer shows it. A tenant
holding none has the attribute ready at once, with no job.

` + extraAttributeHelp + `

With --wait the command follows the job, as "job watch" does, with its exit
codes. Exit 5 while another search backfill has not ended.`,
		Example: `  nopacs search attribute add lab1 ContrastBolusAgent
  nopacs search attribute add lab1 '(0018,0010)' --wait
  nopacs search attribute add lab1 ContrastBolusAgent --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			cursor := ""
			if wait {
				if cursor, err = a.feedCursor(ctx, c, cmd, args[0]); err != nil {
					return err
				}
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.AddSearchAttributeResponse, error) {
				return c.Search.AddSearchAttribute(ctx, &v1.AddSearchAttributeRequest{Tenant: args[0], Attribute: args[1]})
			})
			if err != nil {
				return err
			}
			if wait && res.GetJob() != nil {
				return a.followJob(ctx, c, cmd, args[0], res.GetJob().GetId(), cursor)
			}
			return messageOut(a, res, func(w io.Writer) error {
				x := res.GetAttribute()
				if res.GetJob() == nil {
					_, err := fmt.Fprintf(w, "%s: %s, ready to search; the tenant holds no series to fill\n", output.Clean(x.GetField()), output.Clean(x.GetKind()))
					return err
				}
				if _, err := fmt.Fprintf(w, "%s: %s, read from each series' lowest-UID file; filling it with job %s (nopacs job show %s %s)\n",
					output.Clean(x.GetField()), output.Clean(x.GetKind()), output.Clean(res.GetJob().GetId()), output.Clean(args[0]), output.Clean(res.GetJob().GetId())); err != nil {
					return err
				}
				return a.jobOut(w, res.GetJob())
			})
		}),
	}
	cmd.Flags().BoolVar(&wait, "wait", false, `follow the job until it ends, as "job watch" does, with its exit codes`)
	return cmd
}

// newSearchAttributeRemove builds "search attribute remove".
func (a *app) newSearchAttributeRemove() *cobra.Command {
	var yes, wait bool
	cmd := &cobra.Command{
		Use:   "remove <tenant> <keyword> [--yes] [--wait]",
		Short: "Remove an extra search attribute of a tenant",
		Long: `Remove an extra attribute from the tenant's search. A search that names it is
refused at once; a search backfill job then deletes its values in pages and
the attribute itself, and its place is free for another when the job has
ended. The attribute can be added again afterwards, and filled again by a
new job. An attribute that is not an extra one (a built-in attribute, a
catalog field) is not found. It asks you to type the keyword again unless
--yes is given.

` + extraAttributeHelp + `

With --wait the command follows the job, as "job watch" does, with its exit
codes.`,
		Example: `  nopacs search attribute remove lab1 ContrastBolusAgent
  nopacs search attribute remove lab1 ContrastBolusAgent --yes
  nopacs search attribute remove lab1 ContrastBolusAgent --yes --wait`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := a.confirmTypedNamed(yes, "the keyword", args[1], "removed",
				"remove the extra search attribute "+args[1]+" of tenant "+args[0]+": searches naming it are refused at once and a job deletes its values"); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			cursor := ""
			if wait {
				if cursor, err = a.feedCursor(ctx, c, cmd, args[0]); err != nil {
					return err
				}
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RemoveSearchAttributeResponse, error) {
				return c.Search.RemoveSearchAttribute(ctx, &v1.RemoveSearchAttributeRequest{Tenant: args[0], Attribute: args[1]})
			})
			if err != nil {
				return err
			}
			if wait {
				return a.followJob(ctx, c, cmd, args[0], res.GetJob().GetId(), cursor)
			}
			return messageOut(a, res, func(w io.Writer) error {
				if _, err := fmt.Fprintf(w, "%s: removing; job %s deletes its values (nopacs job show %s %s)\n",
					output.Clean(args[1]), output.Clean(res.GetJob().GetId()), output.Clean(args[0]), output.Clean(res.GetJob().GetId())); err != nil {
					return err
				}
				return a.jobOut(w, res.GetJob())
			})
		}),
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "remove without asking for the keyword to be typed again")
	cmd.Flags().BoolVar(&wait, "wait", false, `follow the job until it ends, as "job watch" does, with its exit codes`)
	return cmd
}
