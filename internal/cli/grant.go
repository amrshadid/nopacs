// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newGrant builds the grant noun.
func (a *app) newGrant() *cobra.Command {
	return group("grant", "Give a key a role on a tenant or on the installation, and take it back",
		`A grant gives one key one role on one scope: a tenant, or the installation. A
key holds at most one grant per scope. The writer role is not given on the
installation. Setting, changing and removing a grant need the admin role on the
installation, or on the tenant the grant is on: a tenant's admin gives its own
tenant's grants at reader, writer or operator, and never on its own key, never
on a key that is admin there, and never the admin role itself. The server
decides each case and says why when it refuses.

`+rolesText+`
A key made with no role can do nothing until a grant gives it one.`,
		a.newGrantSet(), a.newGrantList(), a.newGrantUnset())
}

// grantRoles are the role names the completion offers.
var grantRoles = []string{"reader", "writer", "operator", "admin"}

// newGrantSet builds "grant set".
func (a *app) newGrantSet() *cobra.Command {
	var role string
	var sc scopeFlags
	cmd := &cobra.Command{
		Use:   "set <key-id> --role ROLE (--tenant NAME | --installation)",
		Short: "Set a key's role on a scope",
		Long: `Set the role of a key on a tenant or on the installation. When the key already
holds a role there, it is replaced in one step, so there is no moment without
access. The answer says what the role was before. A revoked key cannot be given
a grant.`,
		Example: `  nopacs grant set k8Zp2QvXn5Rt --role reader --tenant lab1
  nopacs grant set k8Zp2QvXn5Rt --role admin --installation`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := checkKeyID(args[0]); err != nil {
				return err
			}
			r, err := parseRole(role)
			if err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.SetGrantResponse, error) {
				return c.Access.SetGrant(ctx, &v1.SetGrantRequest{KeyId: args[0], Scope: sc.scope(), Role: r})
			})
			if err != nil {
				return err
			}
			if err := messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "key %s now holds %s on %s (before: %s)\n", output.Clean(args[0]), roleText(res.GetGrant().GetRole()), output.Clean(scopeText(res.GetGrant().GetScope())), roleBefore(res.GetPreviousRole()))
				return err
			}); err != nil {
				return err
			}
			a.next(nextAfterGrant())
			return nil
		}),
	}
	cmd.Flags().StringVar(&role, "role", "", "the role to give: reader, writer, operator or admin; what each allows is in nopacs help roles (required)")
	_ = cmd.MarkFlagRequired("role")
	_ = cmd.RegisterFlagCompletionFunc("role", cobra.FixedCompletions(grantRoles, cobra.ShellCompDirectiveNoFileComp))
	sc.add(cmd, "the role acts on")
	scopeRequired(cmd)
	return cmd
}

// roleBefore words the role a grant had before a change.
func roleBefore(r v1.Role) string {
	if r == v1.Role_ROLE_UNSPECIFIED {
		return "no grant"
	}
	return roleText(r)
}

// scopeRequired makes exactly one of --tenant and --installation required.
func scopeRequired(cmd *cobra.Command) {
	cmd.MarkFlagsMutuallyExclusive("tenant", "installation")
	cmd.MarkFlagsOneRequired("tenant", "installation")
}

// newGrantList builds "grant list".
func (a *app) newGrantList() *cobra.Command {
	var keyID string
	var sc scopeFlags
	var l listFlags
	cmd := &cobra.Command{
		Use:   "list (<key-id> | --tenant NAME | --installation)",
		Short: "List the grants of one key, or the grants on one scope",
		Long: `List the grants of one key on every scope (the key's public id, never the key
itself), or the grants of every key on one scope (--tenant or --installation).
Exactly one of the three is required: there is no list of every grant at once.`,
		Example: `  nopacs grant list k8Zp2QvXn5Rt
  nopacs grant list --tenant lab1
  nopacs grant list --installation`,
		Args: rangeArgs(0, 1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			// The key is an argument, as everywhere a key is the subject;
			// --key-id is the earlier spelling.
			byKey := len(args) == 1
			if cmd.Flags().Changed("key-id") {
				if byKey {
					return fault.New(fault.Invalid, "name the key once: as the argument, not also with --key-id")
				}
				byKey = true
			} else if byKey {
				keyID = args[0]
			}
			named := 0
			for _, on := range []bool{byKey, cmd.Flags().Changed("tenant"), cmd.Flags().Changed("installation")} {
				if on {
					named++
				}
			}
			if named != 1 {
				return fault.New(fault.Invalid, "give one of a key's id, --tenant and --installation")
			}
			if byKey {
				if err := checkKeyID(keyID); err != nil {
					return err
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			grants, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.Grant, string, error) {
				req := &v1.ListGrantsRequest{PageSize: size, PageToken: token}
				if byKey {
					req.Filter = &v1.ListGrantsRequest_KeyId{KeyId: keyID}
				} else {
					req.Filter = &v1.ListGrantsRequest_Scope{Scope: sc.scope()}
				}
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListGrantsResponse, error) {
					return c.Access.ListGrants(ctx, req)
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetGrants(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "grants", grants, more, func() error {
				rows := make([][]string, 0, len(grants))
				for _, g := range grants {
					rows = append(rows, []string{g.GetKeyId(), scopeText(g.GetScope()), roleText(g.GetRole())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"KEY", "SCOPE", "ROLE"}, rows)
				})
			})
		}),
	}
	cmd.Flags().StringVar(&keyID, "key-id", "", "the key's id, as the argument names it")
	_ = cmd.Flags().MarkHidden("key-id")
	sc.add(cmd, "whose grants to list")
	cmd.MarkFlagsMutuallyExclusive("key-id", "tenant", "installation")
	l.add(cmd)
	return cmd
}

// newGrantUnset builds "grant unset".
func (a *app) newGrantUnset() *cobra.Command {
	var sc scopeFlags
	var cf confirmFlags
	cmd := &cobra.Command{
		Use:     "unset <key-id> (--tenant NAME | --installation) [--yes | --dry-run]",
		Aliases: []string{"remove"},
		Short:   "Take back a key's grant on a scope",
		Long: `Take back the grant a key holds on a tenant or on the installation. Removing a
grant the key does not hold changes nothing and succeeds, so a repeated command
does not fail.

On a terminal the command asks for the key's id to be typed again; --yes skips
the question, and without a terminal --yes is required (exit 2 otherwise,
nothing sent). --dry-run says what it would do and sends nothing.`,
		Example: `  nopacs grant unset k8Zp2QvXn5Rt --tenant lab1
  nopacs grant unset k8Zp2QvXn5Rt --tenant lab1 --yes`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := checkKeyID(args[0]); err != nil {
				return err
			}
			if ok, err := a.gate(cf, "the id", args[0], "removed",
				"take back the grant key "+args[0]+" holds on "+output.Clean(scopeText(sc.scope()))); !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.UnsetGrantResponse, error) {
				return c.Access.UnsetGrant(ctx, &v1.UnsetGrantRequest{KeyId: args[0], Scope: sc.scope()})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				was := "it held none"
				if res.GetPreviousRole() != v1.Role_ROLE_UNSPECIFIED {
					was = "it was " + roleText(res.GetPreviousRole())
				}
				_, err := fmt.Fprintf(w, "key %s holds no grant on %s (%s)\n", output.Clean(args[0]), output.Clean(scopeText(sc.scope())), was)
				return err
			})
		}),
	}
	sc.add(cmd, "the grant is on")
	scopeRequired(cmd)
	cf.add(cmd)
	return cmd
}
