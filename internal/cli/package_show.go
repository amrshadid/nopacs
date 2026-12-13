// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newPackageShow builds "dataset package show".
func (a *app) newPackageShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <tenant> <id>",
		Short: "Show one download package: where it stands, what it holds and what it left out",
		Long: `Show one download package: its state (ready, preparing, gone), whether it was
revoked or has ended, its archive and layout, the files and bytes it holds, how
many parts its link serves, when it ends, which key made it, and each reference
it left out with the reason. It never shows the link, which was printed once
when the package was made. A key sees the packages it made; an admin on the
tenant sees every package. Needs the reader role on the tenant.`,
		Example: `  nopacs dataset package show lab1 pkg_7Hq2
  nopacs dataset package show lab1 pkg_7Hq2 --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetPackageResponse, error) {
				return c.Downloads.GetPackage(ctx, &v1.GetPackageRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				if err := output.Details(w, a.style(), a.packageDetails(res.GetPackage())); err != nil {
					return err
				}
				return a.writeLeftOut(w, res.GetPackage())
			})
		}),
	}
}

// newPackageList builds "dataset package list".
func (a *app) newPackageList() *cobra.Command {
	var key, state string
	var expired bool
	var l listFlags
	cmd := &cobra.Command{
		Use:   "list <tenant> [--key-id KEY_ID] [--state ready|preparing|gone] [--expired]",
		Short: "List a tenant's download packages, newest first",
		Long: `List the download packages the caller may see, newest first: a key sees the
packages it made, an admin on the tenant every package (--key-id narrows to one
key's). A package past its end is left out unless --expired is given. Each row
says where the package stands: ready, preparing (its bytes are being written
and its link answers 503), gone (a member changed or was deleted; its link
answers 410), revoked or ended. Needs the reader role on the tenant.`,
		Example: `  nopacs dataset package list lab1
  nopacs dataset package list lab1 --state preparing
  nopacs dataset package list lab1 --expired --key-id k_4f8a21`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			want := v1.PackageState_PACKAGE_STATE_UNSPECIFIED
			switch strings.ToLower(state) {
			case "":
			case "ready":
				want = v1.PackageState_PACKAGE_STATE_READY
			case "preparing":
				want = v1.PackageState_PACKAGE_STATE_PREPARING
			case "gone":
				want = v1.PackageState_PACKAGE_STATE_GONE
			default:
				return fault.New(fault.Invalid, fmt.Sprintf("--state %q is not a state; use ready, preparing or gone", output.Clean(state)))
			}
			if key != "" {
				if err := output.CheckKeyID(key); err != nil {
					return err
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			pkgs, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.DownloadPackage, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListPackagesResponse, error) {
					return c.Downloads.ListPackages(ctx, &v1.ListPackagesRequest{Tenant: args[0], KeyId: key, State: want, IncludeExpired: expired, PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetPackages(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOutAs(a, "packages", "no download package", pkgs, more, func() error {
				now := a.env.Now()
				rows := make([][]string, 0, len(pkgs))
				for _, p := range pkgs {
					rows = append(rows, []string{output.Clean(p.GetId()), output.PackageStatus(p, now), fmt.Sprint(p.GetFiles()), output.Human(p.GetBytes()), fmt.Sprint(p.GetParts()),
						output.PackageFormat(p.GetFormat()), a.when(p.GetExpireTime()), output.Maker(output.Clean(p.GetKeyId())), output.Dash(output.Clean(p.GetDescription()))})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"ID", "STATUS", "FILES", "SIZE", "PARTS", "ARCHIVE", "ENDS", "MADE BY", "DESCRIPTION"}, rows)
				})
			})
		}),
	}
	cmd.Flags().StringVar(&key, "key-id", "", "only the packages this key (its id) made; an admin may name any key, another caller only its own")
	cmd.Flags().StringVar(&state, "state", "", "only packages in this state: ready, preparing or gone")
	cmd.Flags().BoolVar(&expired, "expired", false, "list packages past their end too")
	_ = cmd.RegisterFlagCompletionFunc("state", cobra.FixedCompletions([]string{"ready", "preparing", "gone"}, cobra.ShellCompDirectiveNoFileComp))
	l.add(cmd)
	return cmd
}

// newPackageRevoke builds "dataset package revoke".
func (a *app) newPackageRevoke() *cobra.Command {
	var f confirmFlags
	cmd := &cobra.Command{
		Use:   "revoke <tenant> <id> [--yes | --dry-run]",
		Short: "End a package's link now",
		Long: `Revoke a download package: its next request, and the next range of a fetch in
progress, is answered 410 Gone, and a transfer under way is cut within seconds.
It cannot be undone: make a new package for whoever should fetch again. Revoking
a revoked package changes nothing. A key revokes the packages it made; an admin
on the tenant, any. A terminal asks you to type the package's id again; --yes
skips the question and --dry-run says what would happen and sends nothing. Needs
the reader role on the tenant.`,
		Example: `  nopacs dataset package revoke lab1 pkg_7Hq2
  nopacs dataset package revoke lab1 pkg_7Hq2 --yes`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if ok, err := a.gate(f, "the id", args[1], "revoked", "end the link of package "+output.Clean(args[1])+" now: its next request answers 410 Gone"); err != nil || !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RevokePackageResponse, error) {
				return c.Downloads.RevokePackage(ctx, &v1.RevokePackageRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "revoked package %s at %s: its link now answers 410 Gone\n", output.Clean(res.GetPackage().GetId()), a.when(res.GetPackage().GetRevokeTime()))
				return err
			})
		}),
	}
	f.add(cmd)
	return cmd
}
