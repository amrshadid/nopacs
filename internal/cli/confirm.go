// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/amrshadid/nopacs/internal/cli/output"
)

// The one model of a command that removes or skips something a person cannot
// take back: --yes always means "do not ask for the name to be typed", and
// --dry-run always means "say what would happen and send nothing". Without
// either, a terminal asks for the name to be typed again and goes on only for
// the same text; a script, which has no terminal, is refused with exit 2 and
// nothing is sent, so a forgotten --yes never acts and never hangs.

// confirmFlags are a command's --yes and --dry-run.
type confirmFlags struct {
	yes, dryRun bool
}

// add declares the two flags on cmd, which cannot be given together.
func (f *confirmFlags) add(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&f.yes, "yes", false, "do not ask for the name to be typed again")
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "say what the command would do and send nothing")
	cmd.MarkFlagsMutuallyExclusive("yes", "dry-run")
}

// gate is the guard of such a command: with --dry-run it writes what the
// command would do and answers false, and nothing is to be sent; otherwise
// it is confirmTypedNamed, asking for what ("the name of webhook") to be
// typed as id, and answers true when the command is to go on. effect says
// what the command would do; done is its past participle ("removed").
func (a *app) gate(f confirmFlags, what, id, done, effect string) (bool, error) {
	if f.dryRun {
		return false, a.write(func(w io.Writer) error {
			_, err := fmt.Fprintf(w, "dry run: this would %s; nothing was sent\n", output.Clean(effect))
			return err
		})
	}
	if err := a.confirmTypedNamed(f.yes, what, id, done, effect); err != nil {
		return false, err
	}
	return true, nil
}
