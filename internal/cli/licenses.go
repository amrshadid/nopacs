// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/notices"
)

// newLicenses builds "nopacs licenses". It asks nothing of the server: the
// text is compiled into the program, because the licenses of what the
// program links require their notices to accompany it.
func (a *app) newLicenses() *cobra.Command {
	return &cobra.Command{
		Use:   "licenses",
		Short: "Print the third-party licenses of this program",
		Long: `Print the license of Go and of every module this program is built from, in
full, as their terms require to accompany the program, and the notice of the
head template the server's defacing uses. nopacs itself is under the Apache
License, Version 2.0. It does not contact a server. With --json the answer is
one document whose "text" is the same text.`,
		Example: `  nopacs licenses`,
		Args:    noArgs,
		RunE: a.run(func(_ context.Context, _ *cobra.Command, _ []string) error {
			return a.write(func(w io.Writer) error {
				if a.opts.json {
					return output.JSONValue(w, struct {
						Text string `json:"text"`
					}{notices.Text()})
				}
				_, err := io.WriteString(w, notices.Text())
				return err
			})
		}),
	}
}
