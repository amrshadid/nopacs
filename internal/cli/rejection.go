// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// Every name of a rejection's state and of a target's outcome starts with
// one of these.
const (
	rejectionStatePrefix   = "REJECTION_STATE_"
	rejectionOutcomePrefix = "REJECTION_OUTCOME_"
)

// newRejection builds the rejection noun.
func (a *app) newRejection() *cobra.Command {
	return group("rejection", "Follow the rejection notes a sender sent, and undo one",
		`A rejection note is a Key Object Selection document a modality or a PACS
sends to say that instances it sent before are wrong (IHE IOCM): of poor
quality, a patient safety risk, sent for the wrong worklist entry, or past
their retention. A receiver applies the notes only of the callers its
rejection policy lists (nopacs receiver update --rejection-caller), and only of
the titles it names; every other note is archived as an ordinary document.

An applied note hides the instances it names in its own study through
ordinary delete corrections, one per series (or per instance when the note
names part of a series), each kept as a correction with the note as its
origin. The note's own instance is archived as evidence; a note past
retention also deletes itself. A note of the title "withdrawn" undoes the
earlier rejections of the instances it names.

Every command takes the tenant first. Listing and showing need the reader
role; undoing needs writer. A masked key sees no rejection.`,
		a.newRejectionList(), a.newRejectionShow(), a.newRejectionUndo())
}

// rejectionCountsText writes a rejection's targets by outcome, "outcome N"
// each, in the order the server gave them.
func rejectionCountsText(r *v1.Rejection) string {
	parts := make([]string, 0, len(r.GetCounts()))
	for _, c := range r.GetCounts() {
		parts = append(parts, enumWord(c.GetOutcome().String(), rejectionOutcomePrefix)+" "+strconv.FormatInt(c.GetCount(), 10))
	}
	return output.Dash(strings.Join(parts, ", "))
}

// rejectionDetailsOf lists one rejection as labeled values.
func (a *app) rejectionDetailsOf(r *v1.Rejection) []output.Pair {
	caller := r.GetCallerAeTitle()
	if r.GetCallerKeyId() != "" {
		caller = "key " + r.GetCallerKeyId()
	}
	pairs := []output.Pair{
		{Label: "ID", Value: r.GetId()},
		{Label: "Title", Value: rejectionTitleText[r.GetTitle()]},
		{Label: "State", Value: enumWord(r.GetState().String(), rejectionStatePrefix)},
		{Label: "Note instance", Value: output.Clean(r.GetNoteInstanceUid())},
		{Label: "Receiver", Value: output.Clean(r.GetReceiver())},
		{Label: "Caller", Value: output.Dash(output.Clean(caller)) + " " + output.Clean(r.GetCallerAddress())},
		{Label: "Received", Value: a.when(r.GetReceived())},
		{Label: "Changed", Value: a.whenOr(r.GetChanged(), "-")},
		{Label: "Targets", Value: rejectionCountsText(r)},
		{Label: "Corrections", Value: output.Dash(strings.Join(r.GetCorrectionIds(), ", "))},
	}
	if cert := r.GetCallerCertificateSha256(); cert != "" {
		// After the caller it names: the digest a policy matches as
		// TITLE+sha256:DIGEST.
		pairs = slices.Insert(pairs, 6, output.Pair{Label: "Certificate", Value: "sha256:" + output.Clean(cert)})
	}
	if r.GetIgnoredReason() != "" {
		pairs = append(pairs, output.Pair{Label: "Why", Value: output.Clean(r.GetIgnoredReason())})
	}
	return pairs
}

// rejectionOut writes one rejection: its JSON document with --json, or the
// line say writes, its details and the targets given.
func (a *app) rejectionOut(msg proto.Message, r *v1.Rejection, targets []*v1.RejectionTarget, say string) error {
	return messageOut(a, msg, func(w io.Writer) error {
		if say != "" {
			if _, err := fmt.Fprintln(w, say); err != nil {
				return err
			}
		}
		if err := output.Details(w, a.style(), a.rejectionDetailsOf(r)); err != nil {
			return err
		}
		if len(targets) == 0 {
			return nil
		}
		rows := make([][]string, 0, len(targets))
		for _, t := range targets {
			where := strings.Join(nonEmpty([]string{t.GetPatientLabel(), t.GetStudyLabel(), t.GetSeriesLabel()}), "/")
			rows = append(rows, []string{output.Clean(t.GetLevel()), output.Clean(t.GetUid()), output.Dash(output.Clean(where)),
				enumWord(t.GetOutcome().String(), rejectionOutcomePrefix), output.Dash(t.GetCorrectionId())})
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		return output.Table(w, a.style(), []string{"LEVEL", "UID", "WHERE", "OUTCOME", "CORRECTION"}, rows)
	})
}

// newRejectionList builds "rejection list".
func (a *app) newRejectionList() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:   "list <tenant>",
		Short: "List a tenant's rejection notes, newest first",
		Long: `List the rejection notes a tenant's receivers took, newest first: the
title, where each stands, and its targets by outcome.`,
		Example: `  nopacs rejection list lab1
  nopacs rejection list lab1 --json`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			items, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.Rejection, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListRejectionsResponse, error) {
					return c.Rejections.ListRejections(ctx, &v1.ListRejectionsRequest{Tenant: args[0], PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetRejections(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "rejections", items, more, func() error {
				rows := make([][]string, 0, len(items))
				for _, it := range items {
					rows = append(rows, []string{it.GetId(), rejectionTitleText[it.GetTitle()],
						enumWord(it.GetState().String(), rejectionStatePrefix), output.Clean(it.GetReceiver()),
						rejectionCountsText(it), a.when(it.GetReceived())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"ID", "TITLE", "STATE", "RECEIVER", "TARGETS", "RECEIVED"}, rows)
				})
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// newRejectionShow builds "rejection show".
func (a *app) newRejectionShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <tenant> <id>",
		Short: "Show one rejection note, with what it did to each instance it names",
		Long: `Show one rejection note: its title, who sent it, where it stands, and each
instance it names with its outcome (applied, pending, not found, in another
study, from another receiver, held, kept by a retention minimum) and the
correction that hid it.`,
		Example: `  nopacs rejection show lab1 01jd2k9w6m3x4c5v6b7n8p9q0r`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			var first *v1.GetRejectionResponse
			var targets []*v1.RejectionTarget
			token := ""
			for {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetRejectionResponse, error) {
					return c.Rejections.GetRejection(ctx, &v1.GetRejectionRequest{Tenant: args[0], Id: args[1], PageToken: token})
				})
				if err != nil {
					return err
				}
				if first == nil {
					first = res
				}
				targets = append(targets, res.GetTargets()...)
				token = res.GetNextPageToken()
				if token == "" || len(targets) >= maxShownTargets {
					break
				}
			}
			first.Targets = targets
			return a.rejectionOut(first, first.GetRejection(), targets, "")
		}),
	}
}

// maxShownTargets bounds the targets "rejection show" gathers: a note may
// name up to the tenant's rejection.max-targets, and a person reads the
// first pages; --json carries the same bound.
const maxShownTargets = 1000

// newRejectionUndo builds "rejection undo".
func (a *app) newRejectionUndo() *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "undo <tenant> <id> --reason TEXT",
		Short: "Show again what a rejection note hid, during the grace period",
		Long: `Undo every delete a rejection note made, as "correction undo" undoes one,
and mark the note undone. A note whose deletes have started to purge
cannot be undone (exit 5).`,
		Example: `  nopacs rejection undo lab1 01jd2k9w6m3x4c5v6b7n8p9q0r --reason "the modality rejected the wrong series"`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := checkReason(reason); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.UndoRejectionResponse, error) {
				return c.Rejections.UndoRejection(ctx, &v1.UndoRejectionRequest{Tenant: args[0], Id: args[1], Reason: reason})
			})
			if err != nil {
				return err
			}
			say := fmt.Sprintf("rejection %s is %s", res.GetRejection().GetId(), enumWord(res.GetRejection().GetState().String(), rejectionStatePrefix))
			return a.rejectionOut(res, res.GetRejection(), nil, say)
		}),
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why it is undone, kept with each correction (required)")
	_ = cmd.MarkFlagRequired("reason")
	return cmd
}
