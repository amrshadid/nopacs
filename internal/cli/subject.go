package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newSubject builds the subject noun.
func (a *app) newSubject() *cobra.Command {
	return group("subject", "Show a subject of the archive",
		`A subject is one person or animal of a tenant, named by its label after
de-identification. "catalog subjects" lists them; "subject show" shows one with
its counts. Every command takes the tenant first and needs the reader role on
the tenant.`,
		a.newSubjectShow())
}

// newSubjectShow builds "subject show".
func (a *app) newSubjectShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <tenant> <subject|id>",
		Short: "Show one subject with its sessions, instances and size",
		Long: `Show the catalog's row of one subject: how many sessions and instances it has,
their size, when it was first archived and last changed. "catalog sessions
<tenant> <subject>" lists its sessions.`,
		Example: `  nopacs subject show lab1 sub-3f9a
  nopacs subject show lab1 sub_7k2qx4m9a3hd5w6e
  nopacs subject show lab1 sub-3f9a --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req := &v1.GetSubjectRequest{Tenant: args[0], SubjectLabel: args[1]}
			if id := refID(args[1], "subject"); id != "" {
				req.SubjectLabel, req.Id = "", id
			} else if err := label.Check(args[1]); err != nil {
				return fault.New(fault.Invalid, fmt.Sprintf("%q is not a label: %s", output.Clean(args[1]), err))
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetSubjectResponse, error) {
				return c.Catalog.GetSubject(ctx, req)
			})
			if err != nil {
				return err
			}
			s := res.GetSubject()
			return messageOut(a, res, func(w io.Writer) error {
				return output.Details(w, a.style(), []output.Pair{
					{Label: "Subject", Value: s.GetLabel()},
					{Label: "ID", Value: output.Dash(s.GetId())},
					{Label: "Sessions", Value: count(s.GetSessionCount())},
					{Label: "Instances", Value: count(s.GetInstanceCount())},
					{Label: "Size", Value: output.Human(s.GetSizeBytes())},
					{Label: "Archived", Value: a.when(s.GetArchiveTime())},
					{Label: "Updated", Value: a.when(s.GetUpdateTime())},
				})
			})
		}),
	}
}

// newSessionShow builds "session show".
func (a *app) newSessionShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <tenant> <subject>/<session>|<id>",
		Short: "Show one session with its study, scans, instances and size",
		Long: `Show the catalog's row of one session: its study's UID and date, the
modalities of its scans, how many scans and instances it has, their size, its
storage and the receiver its first file came through. A key that sees only
masked values is shown the labels and counts, the study's values withheld.
"catalog scans <tenant> <subject>/<session>" lists its scans; "session ingest"
shows how its study arrived.`,
		Example: `  nopacs session show lab1 sub-3f9a/ses-81c2
  nopacs session show lab1 sub-3f9a/ses-81c2 --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req := &v1.GetSessionRequest{Tenant: args[0], Id: refID(args[1], "session")}
			if req.Id == "" {
				var err error
				if req.SubjectLabel, req.SessionLabel, err = sessionPath(args[1]); err != nil {
					return err
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetSessionResponse, error) {
				return c.Catalog.GetSession(ctx, req)
			})
			if err != nil {
				return err
			}
			s := res.GetSession()
			withheld := s.GetValuesWithheld()
			return messageOut(a, res, func(w io.Writer) error {
				return output.Details(w, a.style(), []output.Pair{
					{Label: "Subject", Value: s.GetSubjectLabel()},
					{Label: "Session", Value: s.GetLabel()},
					{Label: "ID", Value: output.Dash(s.GetId())},
					{Label: "Subject ID", Value: output.Dash(s.GetSubjectId())},
					{Label: "Study UID", Value: output.Value(withheld, s.GetStudyInstanceUid())},
					{Label: "Study date", Value: output.Value(withheld, s.GetStudyDate())},
					{Label: "Modalities", Value: output.Value(withheld, strings.Join(s.GetModalities(), ", "))},
					{Label: "Scans", Value: count(s.GetScanCount())},
					{Label: "Instances", Value: count(s.GetInstanceCount())},
					{Label: "Size", Value: output.Human(s.GetSizeBytes())},
					{Label: "Storage", Value: output.Dash(s.GetStorage())},
					{Label: "Receiver", Value: output.Dash(s.GetReceiver())},
					{Label: "Archived", Value: a.when(s.GetArchiveTime())},
					{Label: "Updated", Value: a.when(s.GetUpdateTime())},
				})
			})
		}),
	}
}
