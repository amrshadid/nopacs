// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// maxCodeLine bounds the code read from a prompt: the contract takes at most 64
// characters, so a longer line is a mistake.
const maxCodeLine = 64

// claim cleans text the asker wrote, which no one has checked, and cuts it to n
// characters for a table.
func claim(s string, n int) string {
	s = output.Clean(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "..."
}

// parseRequestState reads --state: a state's name, or "all" for every state.
func parseRequestState(s string) (v1.KeyRequestState, error) {
	if strings.EqualFold(s, "all") {
		return v1.KeyRequestState_KEY_REQUEST_STATE_UNSPECIFIED, nil
	}
	return parseEnum[v1.KeyRequestState]("state", s, v1.KeyRequestState_name, "KEY_REQUEST_STATE_")
}

// newKeyRequests builds "key requests".
func (a *app) newKeyRequests() *cobra.Command {
	var l listFlags
	var tenant, state string
	cmd := &cobra.Command{
		Use:   "requests [--state pending|approved|refused|expired|all] [--tenant NAME]",
		Short: "List the key requests people made, the pending ones by default",
		Long: `List the key requests people made with "nopacs key request", oldest first. By
default only the pending ones, which wait for you; --state says another state
or "all". Only an administrator of the installation may list them, with a key
that is not masked: approving is a person's decision.

Everything in the HOLDER and WHY columns is what the asker wrote: a claim no one
has checked, shown with its control characters replaced. The code is not
listed. The asker tells it to you by phone or in a chat you trust, and it is
what ties the request to that person; type it in "key approve". A decided
request leaves the list an hour after it was decided.`,
		Example: `  nopacs key requests
  nopacs key requests --tenant lab1 --state all
  nopacs key requests --json`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			if err := l.check(); err != nil {
				return err
			}
			want, err := parseRequestState(state)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			reqs, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.KeyRequest, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListKeyRequestsResponse, error) {
					return c.Access.ListKeyRequests(ctx, &v1.ListKeyRequestsRequest{State: want, Tenant: tenant, PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetKeyRequests(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			empty := "no key requests are " + strings.ToLower(state)
			if want == v1.KeyRequestState_KEY_REQUEST_STATE_UNSPECIFIED {
				empty = "no key requests"
			}
			return listOutAs(a, "keyRequests", empty, reqs, more, func() error {
				rows := make([][]string, 0, len(reqs))
				for _, r := range reqs {
					rows = append(rows, []string{r.GetId(), output.Dash(r.GetTenant()), roleText(r.GetRole()), maskedText2(r.GetMasked()),
						claim(r.GetHolder(), 30), output.Dash(claim(r.GetJustification(), 40)), r.GetAddress(), requestStateWord(r.GetState()),
						a.when(r.GetCreateTime()), a.when(r.GetExpireTime())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"ID", "TENANT", "ROLE", "MASKED", "HOLDER (CLAIMED)", "WHY (CLAIMED)", "FROM", "STATE", "ASKED", "EXPIRES"}, rows)
				})
			})
		}),
	}
	cmd.Flags().StringVar(&state, "state", "pending", "only the requests in this state: pending, approved, refused, expired, or all")
	cmd.Flags().StringVar(&tenant, "tenant", "", "only the requests for this tenant")
	enumCompletion(cmd, "state", v1.KeyRequestState_name, "KEY_REQUEST_STATE_")
	l.add(cmd)
	return cmd
}

// maskedText2 says in a list whether a request asks for a masked key.
func maskedText2(masked bool) string {
	if masked {
		return "yes"
	}
	return "-"
}

// findRequest finds one request by its id among all the server lists.
func (a *app) findRequest(ctx context.Context, cmd *cobra.Command, c *client.Client, id string) (*v1.KeyRequest, error) {
	reqs, _, err := fetchPages(ctx, listFlags{all: true}, func(ctx context.Context, size int32, token string) ([]*v1.KeyRequest, string, error) {
		res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListKeyRequestsResponse, error) {
			return c.Access.ListKeyRequests(ctx, &v1.ListKeyRequestsRequest{PageSize: size, PageToken: token})
		})
		if err != nil {
			return nil, "", err
		}
		return res.GetKeyRequests(), res.GetNextPageToken(), nil
	})
	if err != nil {
		return nil, err
	}
	for _, r := range reqs {
		if r.GetId() == id {
			return r, nil
		}
	}
	return nil, fault.New(fault.NotFound, "no key request has the id "+output.Clean(id)+"; a decided request leaves the list an hour after it was decided (nopacs key requests --state all)")
}

// showClaims writes a request as the approver sees it, with what the asker
// wrote labeled as their claim.
func (a *app) showClaims(w io.Writer, r *v1.KeyRequest) error {
	return output.Details(w, a.style(), []output.Pair{
		{Label: "Request", Value: r.GetId()},
		{Label: "Tenant", Value: output.Dash(r.GetTenant())},
		{Label: "Role asked", Value: roleText(r.GetRole())},
		{Label: "Masked", Value: maskedText2(r.GetMasked())},
		{Label: "Holder (the asker's claim)", Value: output.Clean(r.GetHolder())},
		{Label: "Why (the asker's claim)", Value: output.Dash(output.Clean(r.GetJustification()))},
		{Label: "Asked from", Value: output.Clean(r.GetAddress()) + " (the address the server saw)"},
		{Label: "Asked at", Value: a.when(r.GetCreateTime())},
		{Label: "Expires", Value: a.when(r.GetExpireTime())},
	})
}

// readCode asks for the code on a terminal: the person typed nothing that is a
// secret, and the answer is shown as it is typed.
func (a *app) readCode() (string, error) {
	if a.env.Stdin == nil || !a.terminal() {
		return "", fault.New(fault.Invalid, "--code is required without a terminal: it is the code the asker told you by phone or in a chat you trust")
	}
	_, _ = fmt.Fprint(a.env.Stderr, "Code the asker told you: ")
	line, err := bufio.NewReader(io.LimitReader(a.env.Stdin, maxCodeLine+2)).ReadString('\n')
	if err != nil && line == "" {
		return "", fault.New(fault.Invalid, "no code was typed, so nothing was approved")
	}
	code := strings.TrimSpace(line)
	if code == "" || len(code) > maxCodeLine {
		return "", fault.New(fault.Invalid, "no code was typed, so nothing was approved")
	}
	return code, nil
}

// newKeyApprove builds "key approve".
func (a *app) newKeyApprove() *cobra.Command {
	var code, role, expires, holder string
	var masked bool
	var rules ruleFlags
	cmd := &cobra.Command{
		Use:   "approve <id> [--code CODE] [--role ROLE] [--expires 90d] [--holder TEXT] [--masked] [--network CIDR]... [--client-cert FILE | --client-cert-sha256 HEX]",
		Short: "Approve a key request with the code its asker told you",
		Long: `Approve a pending key request: the key the asker made on their computer then
works for them, with one grant on the request's tenant. The key's secret never
reaches you or the server; it stays in the asker's key file.

Before it asks for the code, it shows the request: the tenant, the role asked,
and what the asker wrote (holder, reason), labeled as their claim, since no one
has checked it. The code is what ties the request to a person: the asker tells it
to you by phone or in a chat you trust, and you type it here, on the prompt
(or --code). Never approve with a code read from a ticket or a message you
cannot trust to come from the asker: five wrong codes refuse the request.

You may give a lower role than the one asked, replace the holder, shorten the
key's life (--expires; default the installation's key.default-lifetime), narrow
the networks it may be used from, or make it masked; never a higher role, and a
masked request always gives a masked key. Only an administrator of the
installation, with a key that is not masked, may approve. An approved key is a
key like any other: "key revoke", "key extend" and "key rotate" act on it.

Without --role the role asked is given. An unmasked key sees original patient
values: for an AI agent or another outside service, approve only a masked
request, or add --masked.`,
		Example: `  nopacs key approve q8Zp2QvXn5Rt
  nopacs key approve q8Zp2QvXn5Rt --code BCDF-GHJK --role reader --expires 30d
  nopacs key approve q8Zp2QvXn5Rt --code BCDF-GHJK --masked --expires 7d`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkKeyID(id); err != nil {
				return err
			}
			req := &v1.ApproveKeyRequestRequest{Id: id, Masked: masked, Holder: holder}
			var err error
			if cmd.Flags().Changed("role") {
				if req.Role, err = parseRole(role); err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("expires") {
				d, err := spanFlag("expires", expires, false)
				if err != nil {
					return err
				}
				req.ExpireAfter = durationpb.New(d)
			}
			if req.Networks, req.ClientCertSha256, err = rules.read(a); err != nil {
				return err
			}
			if a.opts.json && code == "" {
				return fault.New(fault.Invalid, "--code is required with --json: it is the code the asker told you")
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			if !a.opts.json {
				if err := a.reviewRequest(ctx, cmd, c, id, masked); err != nil {
					return err
				}
			}
			if code == "" {
				if code, err = a.readCode(); err != nil {
					return err
				}
			}
			req.Code = code
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ApproveKeyRequestResponse, error) {
				return c.Access.ApproveKeyRequest(ctx, req)
			})
			if err != nil {
				return err
			}
			err = messageOut(a, res, func(w io.Writer) error {
				k := res.GetKey()
				if _, err := fmt.Fprintf(w, "Approved: key %s now works for its asker.\n\n", output.Clean(keyLabel(k))); err != nil {
					return err
				}
				return a.keyDetailsFull(w, k, true, nil)
			})
			if err == nil {
				a.next("tell the asker: nopacs key request status finishes the request on their computer; nopacs grant list " + word(res.GetKey().GetId()) + " shows what the key may do")
			}
			return err
		}),
	}
	cmd.Flags().StringVar(&code, "code", "", "the code the asker told you, such as BCDF-GHJK (default: asked on a terminal)")
	cmd.Flags().StringVar(&role, "role", "", "give this role instead of the one asked, never a higher one: reader, writer or operator")
	cmd.Flags().StringVar(&expires, "expires", "", "how long the key works: a number and s, m, h, d or w, such as 30d (default: the installation's setting key.default-lifetime)")
	cmd.Flags().StringVar(&holder, "holder", "", "replace the holder the asker gave, at most 256 bytes")
	cmd.Flags().BoolVar(&masked, "masked", false, "make the key masked though it was not asked so: never answered an original value")
	rules.add(cmd)
	return cmd
}

// reviewRequest shows the request to approve, with the asker's words as
// claims, and refuses one that is not pending without asking for a code.
func (a *app) reviewRequest(ctx context.Context, cmd *cobra.Command, c *client.Client, id string, makeMasked bool) error {
	r, err := a.findRequest(ctx, cmd, c, id)
	if err != nil {
		return err
	}
	if err := a.write(func(w io.Writer) error { return a.showClaims(w, r) }); err != nil {
		return err
	}
	if r.GetState() != v1.KeyRequestState_KEY_REQUEST_STATE_PENDING {
		return fault.New(fault.Precondition, "request "+output.Clean(id)+" is "+requestStateWord(r.GetState())+", not pending: nothing to approve")
	}
	if !r.GetMasked() && !makeMasked {
		a.line("warning: this key will see original patient values, as it is not masked; for an AI agent or another outside service, give --masked")
	}
	return nil
}

// newKeyRefuse builds "key refuse".
func (a *app) newKeyRefuse() *cobra.Command {
	var reason, tenant string
	var allPending bool
	var cf confirmFlags
	cmd := &cobra.Command{
		Use:   "refuse (<id> | --all-pending [--tenant NAME]) --reason TEXT [--yes | --dry-run]",
		Short: "Refuse a key request, or every pending one, with a reason its asker is shown",
		Long: `Refuse a pending key request. Its asker is shown the reason when they follow the
request, and their key file and context are removed. It is also how to clear a
flood of requests: --all-pending refuses every pending request, or those for
--tenant. Only an administrator of the installation, with a key that is not
masked, may refuse.

The reason is the answer to a person: say why, in words they can act on. It is
kept in the audit log. A request that was already decided is refused to be
decided again (exit 5). With --all-pending a terminal asks for the word
"refuse" to be typed; --yes skips it and, without a terminal, is required;
--dry-run says what would be refused and sends nothing.`,
		Example: `  nopacs key refuse q8Zp2QvXn5Rt --reason "ask your lab manager for a reader key on lab2"
  nopacs key refuse --all-pending --tenant lab1 --reason "requests are closed for now" --yes`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			id := ""
			if len(args) == 1 {
				id = args[0]
				if err := checkKeyID(id); err != nil {
					return err
				}
			}
			switch {
			case id != "" && allPending:
				return fault.New(fault.Invalid, "give a request's id or --all-pending, not both")
			case id == "" && !allPending:
				return fault.New(fault.Invalid, "give the id of the request to refuse, or --all-pending")
			case tenant != "" && !allPending:
				return fault.New(fault.Invalid, "--tenant goes with --all-pending: it narrows which requests are refused")
			}
			if err := checkReason(reason); err != nil {
				return err
			}
			if len(reason) > maxRequestWhy {
				return fault.New(fault.Invalid, "--reason is at most 500 bytes")
			}
			if allPending {
				scope := "every pending key request"
				if tenant != "" {
					scope += " for tenant " + tenant
				}
				if ok, err := a.gate(cf, "the word", "refuse", "refused", "refuse "+scope); !ok {
					return err
				}
			} else if cf.yes || cf.dryRun {
				return fault.New(fault.Invalid, "--yes and --dry-run are for --all-pending; refusing one request asks for nothing")
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RefuseKeyRequestResponse, error) {
				return c.Access.RefuseKeyRequest(ctx, &v1.RefuseKeyRequestRequest{Id: id, AllPending: allPending, Tenant: tenant, Reason: reason})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				if allPending {
					_, err := fmt.Fprintf(w, "Refused %d pending key requests.\n", res.GetRefused())
					return err
				}
				_, err := fmt.Fprintf(w, "Refused key request %s.\n", output.Clean(id))
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why, as the asker is shown it: 1 to 500 bytes (required)")
	cmd.Flags().BoolVar(&allPending, "all-pending", false, "refuse every pending request instead of one")
	cmd.Flags().StringVar(&tenant, "tenant", "", "with --all-pending, only the requests for this tenant")
	_ = cmd.MarkFlagRequired("reason")
	cf.add(cmd)
	return cmd
}
