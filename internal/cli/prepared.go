// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// preparedHelp is what a prepared record is, on the pages of its commands.
const preparedHelp = `A prepared patient or study is made before any of its files arrive: a label and
a stable id set aside, so a platform knows where the images will be. A prepared
study is found by its Study Instance UID. Files with it that arrive at a
receiver with --accept-given-labels are archived under the prepared labels, and
the patient and the study have the prepared ids; a receiver without it holds
them. The series' labels are the naming rule's, as always.

Until its first file is archived a prepared record is in no catalog: it is not
in "catalog", not found by DICOMweb or C-FIND, and only "prepared" lists it. A
series cannot be prepared.

A label is written into storage keys, lists, events and webhooks as it is
given, so never use a patient's name, identifier or birth date. A Study
Instance UID you give is kept as keyed digests and never shown again.`

// newPrepared builds "prepared".
func (a *app) newPrepared() *cobra.Command {
	return group("prepared", "Prepare a patient or a study before its files arrive",
		preparedHelp,
		a.newPreparedPatient(), a.newPreparedStudy())
}

// newPreparedPatient builds "prepared patient".
func (a *app) newPreparedPatient() *cobra.Command {
	return group("patient", "Prepare, list, change and remove patients that wait for their files",
		`A prepared patient is a label and a patient id set aside before any file. A
study can be prepared under it ("prepared study create" makes it itself when
there is none), and files the naming rule puts under its label are archived with
its id.

`+preparedHelp,
		a.newPreparedPatientCreate(), a.newPreparedPatientShow(), a.newPreparedPatientList(), a.newPreparedPatientUpdate(), a.newPreparedPatientRemove())
}

// newPreparedStudy builds "prepared study".
func (a *app) newPreparedStudy() *cobra.Command {
	return group("study", "Prepare, list, change and remove studies that wait for their files",
		preparedHelp,
		a.newPreparedStudyCreate(), a.newPreparedStudyShow(), a.newPreparedStudyList(), a.newPreparedStudyUpdate(), a.newPreparedStudyRemove())
}

// expiresHelp is the --expires flag's help.
const expiresHelp = "remove it if nothing arrived within this long from now, such as 30d, from 1d to 3650d (default: the tenant's setting prepared.expire)"

// expiry reads --expires into the time from now it stands for, nil when it
// was not given.
func (a *app) expiry(cmd *cobra.Command, value string) (*timestamppb.Timestamp, error) {
	if !cmd.Flags().Changed("expires") {
		return nil, nil
	}
	d, err := spanFlag("expires", value, false)
	if err != nil {
		return nil, err
	}
	return timestamppb.New(a.env.Now().Add(d)), nil
}

// preparedPatientDetails lists one prepared patient as labeled values.
func (a *app) preparedPatientDetails(p *v1.PreparedPatient) []output.Pair {
	pairs := []output.Pair{
		{Label: "ID", Value: output.Clean(p.GetId())},
		{Label: "Patient", Value: output.Clean(p.GetLabel())},
		{Label: "State", Value: output.PreparedState(p.GetState()) + ": " + output.PreparedStateNote(p.GetState(), p.GetCause())},
		{Label: "Made", Value: a.when(p.GetCreateTime())},
		{Label: "Removed if nothing arrives", Value: a.when(p.GetExpireTime())},
	}
	if p.GetFillTime() != nil {
		pairs = append(pairs, output.Pair{Label: "Filled", Value: a.when(p.GetFillTime())})
	}
	return append(pairs, a.verboseOnly("Etag", p.GetEtag())...)
}

// preparedStudyDetails lists one prepared study as labeled values.
func (a *app) preparedStudyDetails(s *v1.PreparedStudy) []output.Pair {
	pairs := []output.Pair{
		{Label: "ID", Value: output.Clean(s.GetId())},
		{Label: "Patient", Value: output.Clean(s.GetPatientLabel())},
	}
	// A masked key is told no patient id: the patient may be another's.
	if s.GetPatientId() != "" {
		pairs = append(pairs, output.Pair{Label: "Patient id", Value: output.Clean(s.GetPatientId())})
	}
	pairs = append(pairs,
		output.Pair{Label: "Study", Value: output.Clean(output.PreparedStudyLabel(s.GetStudyLabel()))},
		output.Pair{Label: "State", Value: output.PreparedState(s.GetState()) + ": " + output.PreparedStateNote(s.GetState(), s.GetCause())},
		output.Pair{Label: "Study UID", Value: output.PreparedUID(s.GetUidGiven()) + ", not shown"},
		output.Pair{Label: "Made", Value: a.when(s.GetCreateTime())},
		output.Pair{Label: "Removed if nothing arrives", Value: a.when(s.GetExpireTime())})
	if s.GetFillTime() != nil {
		pairs = append(pairs, output.Pair{Label: "Filled", Value: a.when(s.GetFillTime())})
	}
	return append(pairs, a.verboseOnly("Etag", s.GetEtag())...)
}

// newPreparedPatientCreate builds "prepared patient create".
func (a *app) newPreparedPatientCreate() *cobra.Command {
	var expires, key string
	cmd := &cobra.Command{
		Use:   "create <tenant> <patient> [--expires 90d] [--idempotency-key KEY]",
		Short: "Prepare a patient: set a label and a patient id aside",
		Long: `Prepare a patient of a tenant under a label. Its id is the one its row of the
catalog will have. A study is prepared under it with "prepared study create",
which makes the patient itself when there is none, so this is needed only to
have the patient's id before a study is known.

The label is refused when the tenant already has an archived or a prepared
patient of it, whatever the case of its letters. Needs the writer role on the
tenant.`,
		Example: `  nopacs prepared patient create lab1 S-001
  nopacs prepared patient create lab1 S-002 --expires 30d`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			end, err := a.expiry(cmd, expires)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreatePreparedPatientResponse, error) {
				return c.Prepared.CreatePreparedPatient(ctx, &v1.CreatePreparedPatientRequest{Tenant: args[0], Label: args[1], ExpireTime: end, IdempotencyKey: key})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				if _, err := fmt.Fprintf(w, "prepared patient %s: %s\n", output.Clean(res.GetPatient().GetId()), output.Clean(res.GetPatient().GetLabel())); err != nil {
					return err
				}
				return output.Details(w, a.style(), a.preparedPatientDetails(res.GetPatient()))
			})
		}),
	}
	cmd.Flags().StringVar(&expires, "expires", "", expiresHelp)
	addIdempotencyKeyFlag(cmd, &key)
	setFieldFlags(cmd, "", fieldFlags{"expire_time": {"expires"}})
	return cmd
}

// newPreparedStudyCreate builds "prepared study create".
func (a *app) newPreparedStudyCreate() *cobra.Command {
	var uid, expires, key string
	cmd := &cobra.Command{
		Use:   "create <tenant> <patient>[/<study>] [--study-uid UID] [--expires 90d] [--idempotency-key KEY]",
		Short: "Prepare a study, and print the Study Instance UID to write into its files",
		Long: `Prepare a study of a tenant under a patient's label, and its patient when the
tenant has none of the label. With no study label the naming rule makes it when
the files arrive.

With no --study-uid the server makes a Study Instance UID and this command
prints it, once: use it at the modality or in the software that writes the
files. The same command with its --idempotency-key, run again within a day,
prints it again; no other command shows it. --expires counts from the moment the
command runs, so with it a second run is another request and is refused: leave
it out of a command you may need to repeat.

With --study-uid give the UID the files will carry, as they are sent, before any
de-identification. It is kept as keyed digests and never shown again. A UID
typed on a command line stays in the shell's history and in the list of
processes: give --study-uid - to read it from standard input instead.

A receiver of the tenant must have --accept-given-labels, or the study is
refused: turn it on with "receiver update". Needs the writer role on the tenant;
a masked key gives no UID of its own.`,
		Example: `  nopacs prepared study create lab1 S-001/S-001-MR1
  nopacs prepared study create lab1 S-002 --expires 30d
  nopacs prepared study create lab1 S-003/S-003-CT1 --study-uid 2.25.1234567890
  nopacs prepared study create lab1 S-004 --study-uid -`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			parts, err := splitRef(args[1], 1, 2, "a study to prepare: use <patient> or <patient>/<study>")
			if err != nil {
				return err
			}
			end, err := a.expiry(cmd, expires)
			if err != nil {
				return err
			}
			if uid, err = a.studyUIDFlag(cmd, uid); err != nil {
				return err
			}
			req := &v1.CreatePreparedStudyRequest{Tenant: args[0], PatientLabel: parts[0], StudyInstanceUid: uid, ExpireTime: end, IdempotencyKey: key}
			if len(parts) == 2 {
				req.StudyLabel = parts[1]
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreatePreparedStudyResponse, error) {
				return c.Prepared.CreatePreparedStudy(ctx, req)
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return a.writePreparedStudy(w, res) })
		}),
	}
	setFieldFlags(cmd, "", fieldFlags{"study_instance_uid": {"study-uid"}, "expire_time": {"expires"}})
	cmd.Flags().StringVar(&uid, "study-uid", "", "the Study Instance UID the files will carry, or - to read it from standard input (default: the server makes one and it is printed)")
	cmd.Flags().StringVar(&expires, "expires", "", expiresHelp)
	addIdempotencyKeyFlag(cmd, &key)
	return cmd
}

// studyUIDFlag is the UID --study-uid gives: empty only when the flag was not
// given, so a script's unset variable never has the server make another, and
// read from standard input for "-". No refusal holds the value.
func (a *app) studyUIDFlag(cmd *cobra.Command, value string) (string, error) {
	switch {
	case !cmd.Flags().Changed("study-uid"):
		return "", nil
	case value == "":
		return "", fault.New(fault.Invalid, "--study-uid is empty: give the UID, or leave the flag out to have the server make one")
	case value == "-":
		v, err := a.readValue()
		if err != nil {
			return "", fault.New(fault.Invalid, "--study-uid -: "+fault.Message(err))
		}
		return v, nil
	}
	return value, nil
}

// writePreparedStudy writes a study just prepared, with the UID the server
// made when it made one: the only answer that holds it.
func (a *app) writePreparedStudy(w io.Writer, res *v1.CreatePreparedStudyResponse) error {
	s := res.GetStudy()
	if _, err := fmt.Fprintf(w, "prepared study %s under patient %s\n", output.Clean(s.GetId()), output.Clean(s.GetPatientLabel())); err != nil {
		return err
	}
	if err := output.Details(w, a.style(), a.preparedStudyDetails(s)); err != nil {
		return err
	}
	if uid := res.GetStudyInstanceUid(); uid != "" {
		_, err := fmt.Fprintf(w, "\nStudy Instance UID  %s\nUse it at the modality or in the software that writes the files. It is printed once: no other command shows it.\n", output.Clean(uid))
		return err
	}
	_, err := io.WriteString(w, "\nIts files must carry the Study Instance UID you gave; it is not shown again.\n")
	return err
}

// newPreparedPatientShow builds "prepared patient show".
func (a *app) newPreparedPatientShow() *cobra.Command {
	return &cobra.Command{
		Use:     "show <tenant> <id>",
		Aliases: []string{"get"},
		Short:   "Show one prepared patient: where it stands and when it is removed",
		Long: `Show one prepared patient by its id: its label, whether it waits, is filled or
expired, and when it is removed if nothing arrives. A masked key reads only the
ones it made. Needs the reader role on the tenant.`,
		Example: `  nopacs prepared patient show lab1 pat_aaaaaaaaaaaaaaaa
  nopacs prepared patient show lab1 pat_aaaaaaaaaaaaaaaa --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetPreparedPatientResponse, error) {
				return c.Prepared.GetPreparedPatient(ctx, &v1.GetPreparedPatientRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				return output.Details(w, a.style(), a.preparedPatientDetails(res.GetPatient()))
			})
		}),
	}
}

// newPreparedStudyShow builds "prepared study show".
func (a *app) newPreparedStudyShow() *cobra.Command {
	return &cobra.Command{
		Use:     "show <tenant> <id>",
		Aliases: []string{"get"},
		Short:   "Show one prepared study: where it stands and when it is removed",
		Long: `Show one prepared study by its id: its labels, whether it waits, is filled or
expired, whether its Study Instance UID was given or made (never the UID
itself), and when it is removed if nothing arrives. A masked key reads only the
ones it made. Needs the reader role on the tenant.`,
		Example: `  nopacs prepared study show lab1 stu_aaaaaaaaaaaaaaaa
  nopacs prepared study show lab1 stu_aaaaaaaaaaaaaaaa --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetPreparedStudyResponse, error) {
				return c.Prepared.GetPreparedStudy(ctx, &v1.GetPreparedStudyRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				return output.Details(w, a.style(), a.preparedStudyDetails(res.GetStudy()))
			})
		}),
	}
}

// preparedFilterFlags are the filters and paging of the two lists.
type preparedFilterFlags struct {
	state, patient string
	listFlags
}

// add declares --state, --patient and the paging flags.
func (f *preparedFilterFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.state, "state", "", "only those waiting, filled or expired (default: every state)")
	enumCompletion(cmd, "state", v1.PreparedState_name, "PREPARED_STATE_")
	cmd.Flags().StringVar(&f.patient, "patient", "", "only those of the patient of this label")
	f.listFlags.add(cmd)
}

// read checks the filters and returns the state asked for.
func (f *preparedFilterFlags) read() (v1.PreparedState, error) {
	if err := f.check(); err != nil {
		return 0, err
	}
	if f.state == "" {
		return v1.PreparedState_PREPARED_STATE_UNSPECIFIED, nil
	}
	return parseEnum[v1.PreparedState]("state", f.state, v1.PreparedState_name, "PREPARED_STATE_")
}

// newPreparedPatientList builds "prepared patient list".
func (a *app) newPreparedPatientList() *cobra.Command {
	var f preparedFilterFlags
	cmd := &cobra.Command{
		Use:   "list <tenant> [--state waiting|filled|expired] [--patient LABEL]",
		Short: "List a tenant's prepared patients, newest first, with their state",
		Long: `List a tenant's prepared patients, newest first: each with its id, label, state
and when it is removed if nothing arrives. A masked key sees the ones it made.
Needs the reader role on the tenant.`,
		Example: `  nopacs prepared patient list lab1
  nopacs prepared patient list lab1 --state waiting --json`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			state, err := f.read()
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			items, more, err := fetchPages(ctx, f.listFlags, func(ctx context.Context, size int32, token string) ([]*v1.PreparedPatient, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListPreparedPatientsResponse, error) {
					return c.Prepared.ListPreparedPatients(ctx, &v1.ListPreparedPatientsRequest{Tenant: args[0], State: state, PatientLabel: f.patient, PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetPatients(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOutAs(a, "patients", "no prepared patient", items, more, func() error {
				rows := make([][]string, 0, len(items))
				for _, p := range items {
					rows = append(rows, []string{output.Clean(p.GetId()), output.PreparedState(p.GetState()), output.Clean(p.GetLabel()), a.when(p.GetExpireTime())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"ID", "STATE", "PATIENT", "EXPIRES"}, rows)
				})
			})
		}),
	}
	f.add(cmd)
	return cmd
}

// newPreparedStudyList builds "prepared study list".
func (a *app) newPreparedStudyList() *cobra.Command {
	var f preparedFilterFlags
	cmd := &cobra.Command{
		Use:   "list <tenant> [--state waiting|filled|expired] [--patient LABEL]",
		Short: "List a tenant's prepared studies, newest first, with their state",
		Long: `List a tenant's prepared studies, newest first: each with its id, labels, state,
whether its Study Instance UID was given or made, and when it is removed if
nothing arrives. No UID is listed. A masked key sees the ones it made. Needs the
reader role on the tenant.`,
		Example: `  nopacs prepared study list lab1
  nopacs prepared study list lab1 --state waiting --patient S-001`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			state, err := f.read()
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			items, more, err := fetchPages(ctx, f.listFlags, func(ctx context.Context, size int32, token string) ([]*v1.PreparedStudy, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListPreparedStudiesResponse, error) {
					return c.Prepared.ListPreparedStudies(ctx, &v1.ListPreparedStudiesRequest{Tenant: args[0], State: state, PatientLabel: f.patient, PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetStudies(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOutAs(a, "studies", "no prepared study", items, more, func() error {
				rows := make([][]string, 0, len(items))
				for _, s := range items {
					rows = append(rows, []string{output.Clean(s.GetId()), output.PreparedState(s.GetState()), output.Clean(s.GetPatientLabel()),
						output.Dash(output.Clean(s.GetStudyLabel())), output.PreparedUID(s.GetUidGiven()), a.when(s.GetExpireTime())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"ID", "STATE", "PATIENT", "STUDY", "UID", "EXPIRES"}, rows)
				})
			})
		}),
	}
	f.add(cmd)
	return cmd
}
