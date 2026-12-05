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

// newProfileBases builds "profile bases".
func (a *app) newProfileBases() *cobra.Command {
	return &cobra.Command{
		Use:   "bases",
		Short: "List the bases a profile document may name",
		Long: `List every base this server knows, by name: the profiles it ships, such as
annex-e/basic:2026d (PS3.15 Annex E's Basic Profile), which a document names in
its bases before its own rules. A base the server knows of but cannot expand is
listed as not available, with the reason; a document that names it is refused.
With --json each base's whole document is written too.`,
		Example: `  nopacs profile bases
  nopacs profile bases --json`,
		Args: exactArgs(0),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, _ []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListProfileBasesResponse, error) {
				return c.Profiles.ListProfileBases(ctx, &v1.ListProfileBasesRequest{})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				rows := make([][]string, 0, len(res.GetBases()))
				for _, b := range res.GetBases() {
					about := b.GetDescription()
					if !b.GetAvailable() {
						about = "not available: " + b.GetUnavailableReason()
					}
					rows = append(rows, []string{b.GetName(), yesNo(b.GetAvailable()), output.Clean(about)})
				}
				if err := output.Table(w, a.style(), []string{"NAME", "AVAILABLE", "WHAT IT DOES"}, rows); err != nil {
					return err
				}
				for _, b := range res.GetBases() {
					if b.GetAvailable() {
						_, err := fmt.Fprintf(w, "\nStart a profile from one: nopacs profile create <tenant> NAME --base %s\n", word(b.GetName()))
						return err
					}
				}
				return nil
			})
		}),
	}
}
