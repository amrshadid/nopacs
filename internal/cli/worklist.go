package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// newWorklist builds the worklist noun.
func (a *app) newWorklist() *cobra.Command {
	return group("worklist", "Add, change, cancel, show and list a tenant's scheduled procedure steps",
		`The worklist is the procedure steps scheduled on a tenant's modalities, which a
DIMSE receiver whose worklist block turns it on answers by Modality Worklist
C-FIND (receiver update --wl-find). A platform writes each step as its order is
placed: the attributes of PS3.4 Table K.6-1 as DICOM JSON, with one Scheduled
Procedure Step Sequence item naming the modality, the scheduled stations, the
start date and time and the SPS ID.

A step holds the order's values as its system holds them, never
de-identified, since the modality writes them into its images: the archive
keeps them sealed, answers them to an operator alone (worklist show), never to
a masked key, and removes them worklist.keep after the study arrives, its MPPS
ends or the step is canceled, or worklist.expire after its scheduled start.

Adding, changing and canceling need writer on the tenant; listing needs
reader; showing a step's values needs operator.`,
		a.newWorklistCreate(), a.newWorklistUpdate(), a.newWorklistCancel(), a.newWorklistShow(), a.newWorklistList())
}

// readStep reads a step's DICOM JSON from a file, or from standard input
// for "-", within the bound of a step.
func (a *app) readStep(from string) (string, error) {
	if from == "" {
		return "", fault.New(fault.Invalid, "--file names the step's DICOM JSON, or - for standard input")
	}
	var r io.Reader
	if from == "-" {
		if a.env.Stdin == nil {
			return "", fault.New(fault.Invalid, "--file - has no standard input to read")
		}
		r = a.env.Stdin
	} else {
		f, err := os.Open(from) // #nosec G304 -- the person names the step to read.
		if err != nil {
			return "", fault.Wrap(fault.Invalid, err, "cannot read --file "+from)
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	b, err := io.ReadAll(io.LimitReader(r, tenant.MaxWorklistStepBytes+1))
	if err != nil {
		return "", fault.Wrap(fault.Invalid, err, "cannot read --file "+from)
	}
	if len(b) > tenant.MaxWorklistStepBytes {
		return "", fault.New(fault.Invalid, "a step is at most 32 KiB of DICOM JSON")
	}
	return string(b), nil
}

// stepLine describes a step without its values.
func stepLine(s *v1.WorklistStep) string {
	return fmt.Sprintf("step %s %s, %s on %s", output.Clean(s.GetId()), stepStatusWord(s.GetStatus()), output.Clean(s.GetModality()),
		stationsText(s.GetStationAeTitles()))
}

// stepStatusWord is a step's status in words.
func stepStatusWord(s v1.WorklistStepStatus) string { return output.StepStatus(s) }

// stationsText lists a step's stations, "no station" for none.
func stationsText(list []string) string { return output.Stations(list) }

// newWorklistCreate builds "worklist create".
func (a *app) newWorklistCreate() *cobra.Command {
	var file, idempotencyKey string
	var existsOk bool
	cmd := &cobra.Command{
		Use:   "create <tenant> --file STEP.json [--idempotency-key KEY]",
		Short: "Add a scheduled procedure step to a tenant's worklist",
		Long: `Add a step from its DICOM JSON. A step that names no Study Instance UID is
given one, printed, which the modality writes into its images and which the
archive finds the arrived study by; one with no Referenced Study Sequence is
given a reference to it. Nothing of the step's values is printed but that UID.

--idempotency-key makes a retry safe: run again with the same key within a day, and
the command answers the step the first run made instead of making a second one
for the same order. The key is kept in the audit log, so it is never a value of
the order such as its accession number.

--exists-ok makes a run again safe without a key: an open step of the tenant
(scheduled or in progress) with the Study Instance UID the file names and the
same attributes is answered, and none is made (exit 0); one with other
attributes exits 8. A step canceled, discontinued or completed is not matched,
so the order is placed again. The file must name the
Study Instance UID, which is what finds the step again.`,
		Example: "  nopacs worklist create lab1 --file step.json\n  order-feed | nopacs worklist create lab1 --file - --idempotency-key order-8841-try",
		Args:    exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			attrs, err := a.readStep(file)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			if existsOk {
				have, err := sameStep(ctx, c, cmd, args[0], attrs)
				if err != nil {
					return err
				}
				if have != nil {
					return messageOut(a, &v1.CreateStepResponse{Step: have, StudyInstanceUid: have.GetStudyInstanceUid()}, func(w io.Writer) error {
						_, err := fmt.Fprintf(w, "%s exists; Study Instance UID %s\n", stepLine(have), output.Clean(have.GetStudyInstanceUid()))
						return err
					})
				}
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreateStepResponse, error) {
				return c.Worklist.CreateStep(ctx, &v1.CreateStepRequest{Tenant: args[0], Attributes: attrs, IdempotencyKey: idempotencyKey})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%s made; Study Instance UID %s\n", stepLine(res.GetStep()), output.Clean(res.GetStudyInstanceUid()))
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&file, "file", "", "the step's DICOM JSON (PS3.18 F.2), a file or - for standard input")
	addIdempotencyKeyFlagWithAlias(cmd, &idempotencyKey)
	cmd.Flags().BoolVar(&existsOk, "exists-ok", false, "when a step of the tenant has the Study Instance UID the file names and the same attributes, answer it, make none and exit 0; when its attributes differ, exit 8")
	return cmd
}

// studyUIDTag is Study Instance UID (0020,000D), as DICOM JSON keys it.
const studyUIDTag = "0020000D"

// referencedStudyTag is Referenced Study Sequence (0008,1110), which the
// server adds to a step that has none.
const referencedStudyTag = "00081110"

// sameStep returns the tenant's step for the Study Instance UID the step's
// DICOM JSON names, when one has these attributes, or nil when none has
// the UID; a step with the UID and other attributes is a conflict (exit
// 8). A step has no name of its own, only an id the server gives, so its
// Study Instance UID, which the order fixes, is what a step made again is
// known by; a file that names none cannot be found again and is refused.
// Each step is read whole (its attributes are answered by GetStep alone),
// so this reads every step of the tenant once.
func sameStep(ctx context.Context, c *client.Client, cmd *cobra.Command, tenantName, attrs string) (*v1.WorklistStep, error) {
	asked, uid, err := stepAttributes(attrs)
	if err != nil {
		return nil, err
	}
	if uid == "" {
		return nil, fault.New(fault.Invalid, "--exists-ok needs the step to name its Study Instance UID (0020000D), which is what finds it again")
	}
	token := ""
	for {
		page, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListStepsResponse, error) {
			return c.Worklist.ListSteps(ctx, &v1.ListStepsRequest{Tenant: tenantName, PageSize: maxPageSize, PageToken: token})
		})
		if err != nil {
			return nil, err
		}
		for _, s := range page.GetSteps() {
			if !stepOpen(s.GetStatus()) {
				// A step canceled, discontinued or completed is an order
				// ended: the same order placed again is a new step.
				continue
			}
			got, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetStepResponse, error) {
				return c.Worklist.GetStep(ctx, &v1.GetStepRequest{Tenant: tenantName, Id: s.GetId()})
			})
			if err != nil {
				return nil, err
			}
			step := got.GetStep()
			if step.GetStudyInstanceUid() != uid {
				continue
			}
			have, _, err := stepAttributes(step.GetAttributes())
			if err != nil {
				return nil, err
			}
			if _, ok := asked[referencedStudyTag]; !ok {
				delete(have, referencedStudyTag)
			}
			if !reflect.DeepEqual(asked, have) {
				return nil, fault.New(fault.Conflict, fmt.Sprintf("%s: already exists with other values: attributes of step %s", what(cmd), output.Clean(step.GetId())))
			}
			return step, nil
		}
		if token = page.GetNextPageToken(); token == "" {
			return nil, nil
		}
	}
}

// stepOpen reports whether a step's order is still open: scheduled, or in
// progress on a modality (PS3.4 F.7.2.1). Only an open step answers a
// create made again with --exists-ok.
func stepOpen(st v1.WorklistStepStatus) bool {
	return st == v1.WorklistStepStatus_WORKLIST_STEP_STATUS_SCHEDULED || st == v1.WorklistStepStatus_WORKLIST_STEP_STATUS_IN_PROGRESS
}

// stepAttributes reads a step's DICOM JSON (PS3.18 F.2) into its
// attributes, by tag, and its Study Instance UID.
func stepAttributes(attrs string) (map[string]any, string, error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(attrs), &m); err != nil {
		return nil, "", fault.Wrap(fault.Invalid, err, "the step is not DICOM JSON")
	}
	el, _ := m[studyUIDTag].(map[string]any)
	vals, _ := el["Value"].([]any)
	uid := ""
	if len(vals) > 0 {
		uid, _ = vals[0].(string)
	}
	return m, uid, nil
}

// newWorklistUpdate builds "worklist update".
func (a *app) newWorklistUpdate() *cobra.Command {
	var ifMatch string
	var file string
	cmd := &cobra.Command{
		Use:     "update <tenant> <step> --file STEP.json",
		Short:   "Replace a step's attributes whole",
		Long:    `Replace a scheduled step's attributes with the DICOM JSON given, under create's rules. A step completed, discontinued or canceled is changed no more.`,
		Example: "  nopacs worklist update lab1 01JD... --file step.json",
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			attrs, err := a.readStep(file)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.UpdateStepResponse, error) {
				return c.Worklist.UpdateStep(ctx, &v1.UpdateStepRequest{Etag: ifMatch, Tenant: args[0], Id: args[1], Attributes: attrs})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%s changed\n", stepLine(res.GetStep()))
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&file, "file", "", "the step's DICOM JSON, a file or - for standard input")
	addIfMatchFlag(cmd, &ifMatch)
	return cmd
}

// newWorklistCancel builds "worklist cancel".
func (a *app) newWorklistCancel() *cobra.Command {
	return &cobra.Command{
		Use:     "cancel <tenant> <step>",
		Short:   "Cancel a step: no modality is answered it again",
		Long:    `Cancel a step. It is answered to no modality, and removed worklist.keep later with its values. A step canceled already is shown as it is.`,
		Example: "  nopacs worklist cancel lab1 01JD...",
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CancelStepResponse, error) {
				return c.Worklist.CancelStep(ctx, &v1.CancelStepRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "%s\n", stepLine(res.GetStep()))
				return err
			})
		}),
	}
}

// newWorklistShow builds "worklist show".
func (a *app) newWorklistShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <tenant> <step>",
		Short: "Show one step with its values (operator, never a masked key)",
		Long: `Show one step: its status, modality, stations and times, and its values, the
order's originals: its Study Instance UID, scheduled start and attributes as
DICOM JSON. Needs operator on the tenant and is refused to a masked key; the
read is audited.`,
		Example: "  nopacs worklist show lab1 01JD...",
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetStepResponse, error) {
				return c.Worklist.GetStep(ctx, &v1.GetStepRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			s := res.GetStep()
			return messageOut(a, res, func(w io.Writer) error {
				pairs := []output.Pair{{Label: "Step", Value: output.Clean(s.GetId())}, {Label: "Status", Value: stepStatusWord(s.GetStatus())},
					{Label: "Modality", Value: output.Clean(s.GetModality())}, {Label: "Stations", Value: stationsText(s.GetStationAeTitles())},
					{Label: "Scheduled", Value: output.Clean(s.GetScheduledStartDate() + " " + s.GetScheduledStartTime())},
					{Label: "Study Instance UID", Value: output.Clean(s.GetStudyInstanceUid())},
					{Label: "Arrived", Value: strconv.FormatBool(s.GetArrived())},
					{Label: "Etag", Value: output.Dash(s.GetEtag())},
					{Label: "Removed at", Value: s.GetRemoveTime().AsTime().Format("2006-01-02 15:04:05Z07:00")}}
				if err := output.Details(w, a.style(), pairs); err != nil {
					return err
				}
				_, err := fmt.Fprintf(w, "%s\n", output.Clean(s.GetAttributes()))
				return err
			})
		}),
	}
}

// newWorklistList builds "worklist list".
func (a *app) newWorklistList() *cobra.Command {
	var l listFlags
	var status string
	cmd := &cobra.Command{
		Use:     "list <tenant>",
		Short:   "List a tenant's steps, without their values",
		Long:    `List a tenant's steps by id, each with its status, modality and stations, never a value of its order; and how many steps are at each status.`,
		Example: "  nopacs worklist list lab1\n  nopacs worklist list lab1 --status scheduled",
		Args:    exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			st := v1.WorklistStepStatus_WORKLIST_STEP_STATUS_UNSPECIFIED
			if status != "" {
				v, ok := v1.WorklistStepStatus_value["WORKLIST_STEP_STATUS_"+strings.ToUpper(strings.ReplaceAll(status, "-", "_"))]
				if !ok || v == 0 {
					return fault.New(fault.Invalid, "--status is scheduled, in-progress, completed, discontinued or canceled")
				}
				st = v1.WorklistStepStatus(v)
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var counts []*v1.WorklistStatusCount
			steps, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.WorklistStep, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListStepsResponse, error) {
					return c.Worklist.ListSteps(ctx, &v1.ListStepsRequest{Tenant: args[0], Status: st, PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				counts = res.GetCounts()
				return res.GetSteps(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "steps", steps, more, func() error {
				rows := make([][]string, 0, len(steps))
				for _, s := range steps {
					rows = append(rows, []string{output.Clean(s.GetId()), stepStatusWord(s.GetStatus()), output.Clean(s.GetModality()),
						stationsText(s.GetStationAeTitles()), strconv.FormatBool(s.GetArrived())})
				}
				return a.write(func(w io.Writer) error {
					if err := output.Table(w, a.style(), []string{"STEP", "STATUS", "MODALITY", "STATIONS", "ARRIVED"}, rows); err != nil {
						return err
					}
					parts := make([]string, 0, len(counts))
					for _, c := range counts {
						parts = append(parts, fmt.Sprintf("%d %s", c.GetSteps(), stepStatusWord(c.GetStatus())))
					}
					if len(parts) > 0 {
						_, err := fmt.Fprintf(w, "steps of the tenant: %s\n", strings.Join(parts, ", "))
						return err
					}
					return nil
				})
			})
		}),
	}
	l.add(cmd)
	cmd.Flags().StringVar(&status, "status", "", "only the steps at this status: scheduled, in-progress, completed, discontinued or canceled")
	return cmd
}
